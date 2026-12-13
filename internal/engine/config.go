package engine

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
	"golang.org/x/time/rate"

	"github.com/vaakian/hayate/internal/netenv"
	"github.com/vaakian/hayate/internal/probe"
)

// Limits are the connection budgets of a route.
type Limits struct {
	// Conns is the starting number of peers per torrent; the tuner moves it
	// between MinConns and MaxConns.
	Conns, MinConns, MaxConns int
	HalfOpen, TotalHalfOpen   int
	PeersHighWater            int
	// DialsPerSecond paces new outgoing connections.
	DialsPerSecond float64
}

// LimitsFor gives generous budgets to direct paths and lean ones to paths
// through a VPN or proxy, whose servers throttle many parallel flows.
func LimitsFor(d probe.Decision) Limits {
	viaVPN := d.Peer.Kind == netenv.PathProxy || (d.Peer.Kind == netenv.PathDefault && d.Env.Captured())
	if viaVPN {
		return Limits{Conns: 40, MinConns: 20, MaxConns: 60, HalfOpen: 15, TotalHalfOpen: 40, PeersHighWater: 600, DialsPerSecond: 10}
	}
	return Limits{Conns: 80, MinConns: 30, MaxConns: 200, HalfOpen: 50, TotalHalfOpen: 200, PeersHighWater: 1500, DialsPerSecond: 40}
}

// Settings are what the user chooses.
type Settings struct {
	DownloadDir string  `json:"downloadDir"`
	ListenPort  int     `json:"listenPort"`
	MaxDownKBps int     `json:"maxDownKBps"` // 0: no limit
	MaxUpKBps   int     `json:"maxUpKBps"`   // 0: no limit
	Seed        bool    `json:"seed"`
	SeedRatio   float64 `json:"seedRatio"` // stop seeding past it; 0: never
	// ExtraTrackers adds the public tracker list to public torrents.
	ExtraTrackers bool       `json:"extraTrackers"`
	Mode          probe.Mode `json:"mode"`
	// Indexers are the user's Torznab sources (Jackett, Prowlarr).
	Indexers []Indexer `json:"indexers,omitempty"`
	// Archive searches the Internet Archive too.
	Archive bool `json:"archive"`

	// MaxActive is how many web downloads run at once.
	MaxActive int `json:"maxActive,omitempty"`
	// Connections is how many connections a web download opens.
	Connections int `json:"connections,omitempty"`
	// NoQuarantine leaves finished web downloads unmarked, so Gatekeeper
	// doesn't check them when opened.
	NoQuarantine bool `json:"noQuarantine,omitempty"`
	// SortByType files web downloads into folders by kind (Videos,
	// Documents…) under the download folder.
	SortByType bool `json:"sortByType,omitempty"`
	// WatchClipboard offers to download links copied elsewhere.
	WatchClipboard bool `json:"watchClipboard,omitempty"`
	// KeepAwake stops the Mac sleeping while something downloads.
	KeepAwake bool `json:"keepAwake"`
	// AgentsMayDelete lets AI agents delete downloaded files, not just
	// remove downloads from the list.
	AgentsMayDelete bool `json:"agentsMayDelete,omitempty"`
}

// Active is how many web downloads run at once.
func (s Settings) Active() int {
	if s.MaxActive <= 0 {
		return 3
	}
	return s.MaxActive
}

// Conns is how many connections a web download opens.
func (s Settings) Conns() int {
	if s.Connections <= 0 {
		return 8
	}
	return min(s.Connections, 32)
}

// Indexer is a Torznab endpoint.
type Indexer struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	APIKey string `json:"apiKey,omitempty"`
}

// DefaultSettings are a fresh install's.
func DefaultSettings(downloads string) Settings {
	return Settings{DownloadDir: downloads, Seed: true, SeedRatio: 2, ExtraTrackers: true, Mode: probe.Auto, Archive: true, KeepAwake: true}
}

// limiter makes a rate limiter of kbps (0: unlimited). The burst must
// hold a whole chunk, and more so a fast link isn't held back.
func limiter(kbps int) *rate.Limiter {
	l := rate.NewLimiter(rate.Inf, 0)
	setLimit(l, kbps)
	return l
}

// setLimit changes a limiter in place, so everything holding it follows.
func setLimit(l *rate.Limiter, kbps int) {
	if kbps <= 0 {
		l.SetLimit(rate.Inf)
		l.SetBurst(1 << 20)
		return
	}
	b := kbps * 1024
	l.SetBurst(max(b, 256<<10))
	l.SetLimit(rate.Limit(b))
}

// pathDialer adapts a path to anacrolix's dialer.
type pathDialer struct{ p netenv.Path }

func (d pathDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d.p.DialContext(ctx, network, addr)
}

// BuildConfig makes the anacrolix configuration for a decision. TCP is
// left to the engine, which listens and dials on the peer path itself:
// anacrolix's own TCP sockets can't be bound to an interface.
func BuildConfig(st Settings, d probe.Decision, dataDir string, logger *slog.Logger) *torrent.ClientConfig {
	lim := LimitsFor(d)
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dataDir
	cfg.ListenPort = st.ListenPort
	cfg.Seed = st.Seed
	cfg.Slogger = logger

	cfg.DisableTCP = true
	cfg.DisableUTP = !d.UTP
	cfg.DisableIPv6 = !d.IPv6
	cfg.NoDefaultPortForwarding = !d.PortForward

	// uTP and the DHT share this socket: put it on the peer path. A proxy
	// carries no UDP, so the DHT then goes the system's way.
	udp := d.Peer
	if !udp.UDP() {
		udp = netenv.Path{Kind: netenv.PathDefault}
	}
	cfg.ListenPacket = udp.ListenPacket
	cfg.DhtStartingNodes = func(network string) dht.StartingNodesGetter {
		return func() ([]dht.Addr, error) { return resolveBootstrap(udp, network) }
	}

	tr := d.Tracker
	dial := tr.DialContext
	if tr.Kind == netenv.PathBound && d.Env.Captured() {
		// Some trackers answer only through the VPN (blocked or poisoned
		// directly): try them that way when direct fails.
		dial = fallbackDial(tr, netenv.Path{Kind: netenv.PathDefault})
	}
	cfg.TrackerDialContext = dial
	cfg.HTTPDialContext = dial
	cfg.HTTPProxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	if tr.UDP() {
		cfg.TrackerListenPacket = tr.ListenPacket
	}

	cfg.EstablishedConnsPerTorrent = lim.Conns
	cfg.HalfOpenConnsPerTorrent = lim.HalfOpen
	cfg.TotalHalfOpenConns = lim.TotalHalfOpen
	cfg.TorrentPeersHighWater = lim.PeersHighWater
	cfg.TorrentPeersLowWater = 100
	cfg.DialRateLimiter = rate.NewLimiter(rate.Limit(lim.DialsPerSecond), int(lim.DialsPerSecond))
	cfg.NominalDialTimeout = 12 * time.Second
	cfg.MinDialTimeout = 3 * time.Second
	cfg.PieceHashersPerTorrent = max(2, runtime.NumCPU()/2)
	cfg.MaxUnverifiedBytes = 256 << 20
	cfg.DownloadRateLimiter = limiter(st.MaxDownKBps)
	cfg.UploadRateLimiter = limiter(st.MaxUpKBps)
	cfg.HTTPUserAgent = "Hayate/1"
	return cfg
}

// fallbackDial dials on first, then on second if first fails.
func fallbackDial(first, second netenv.Path) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		fctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		c, err := first.DialContext(fctx, network, addr)
		cancel()
		if err == nil || ctx.Err() != nil {
			return c, err
		}
		return second.DialContext(ctx, network, addr)
	}
}

// bootstrapNodes are the DHT routers to start from.
var bootstrapNodes = append([]string{
	"dht.transmissionbt.com:6881",
	"dht.aelitis.com:6881",
}, dht.DefaultGlobalBootstrapHostPorts...)

// resolveBootstrap resolves DHT routers with the path's resolver, so that a
// fake-IP resolver isn't asked for addresses a bound socket can't reach.
func resolveBootstrap(p netenv.Path, network string) ([]dht.Addr, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ipnet := "ip4"
	if strings.HasSuffix(network, "6") {
		ipnet = "ip6"
	}
	seen := map[string]bool{}
	var out []dht.Addr
	for _, hp := range bootstrapNodes {
		if seen[hp] {
			continue
		}
		seen[hp] = true
		host, port, err := net.SplitHostPort(hp)
		if err != nil {
			continue
		}
		ips, err := p.Resolver().LookupNetIP(ctx, ipnet, host)
		if err != nil {
			continue
		}
		for _, ip := range ips {
			if p.Kind == netenv.PathBound && netenv.IsFakeIP(ip) {
				continue
			}
			ua, err := net.ResolveUDPAddr("udp", net.JoinHostPort(ip.String(), port))
			if err == nil {
				out = append(out, dht.NewAddr(ua))
			}
		}
	}
	return out, nil
}

// quietLogger drops anacrolix's chatter below warnings.
func quietLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn}))
}
