// Package probe races the ways out of the Mac against real BitTorrent
// infrastructure (UDP trackers, DHT routers, an HTTP check) and decides
// which carries peers and which announces.
//
// Every check needs an answer from the far end: a VPN's TUN stack accepts
// TCP connections itself, so a TCP connect time through it says nothing.
package probe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/vaakian/hayate/internal/netenv"
)

// Kind is what a check talks to.
type Kind string

const (
	UDPTracker Kind = "udp-tracker"
	DHT        Kind = "dht"
	HTTP       Kind = "http"
)

// Target is something to check a path against.
type Target struct {
	Kind Kind
	// Addr is host:port, or a URL for HTTP.
	Addr string
}

// DefaultTargets are well-known, long-lived trackers and DHT routers, and
// an HTTP page that answers in and outside mainland China.
var DefaultTargets = []Target{
	{UDPTracker, "tracker.opentrackr.org:1337"},
	{UDPTracker, "open.stealth.si:80"},
	{UDPTracker, "tracker.torrent.eu.org:451"},
	{UDPTracker, "exodus.desync.com:6969"},
	{UDPTracker, "open.demonii.com:1337"},
	{DHT, "router.bittorrent.com:6881"},
	{DHT, "dht.transmissionbt.com:6881"},
	{DHT, "router.utorrent.com:6881"},
	{DHT, "dht.libtorrent.org:25401"},
	{DHT, "dht.aelitis.com:6881"},
	{HTTP, "http://captive.apple.com/hotspot-detect.html"},
}

// Check is the outcome of one target on one path.
type Check struct {
	Target Target
	OK     bool
	RTT    time.Duration
	Err    string
}

// Result is how a path did.
type Result struct {
	Path   netenv.Path
	Checks []Check
}

// Reach is the share of UDP checks (trackers and DHT) that answered.
func (r Result) Reach() float64 {
	n, ok := 0, 0
	for _, c := range r.Checks {
		if c.Target.Kind == HTTP {
			continue
		}
		n++
		if c.OK {
			ok++
		}
	}
	if n == 0 {
		return 0
	}
	return float64(ok) / float64(n)
}

// HTTPOK tells whether the HTTP check answered.
func (r Result) HTTPOK() bool {
	for _, c := range r.Checks {
		if c.Target.Kind == HTTP && c.OK {
			return true
		}
	}
	return false
}

// Median is the median round trip of the checks that answered (0 if none).
func (r Result) Median() time.Duration {
	var rtts []time.Duration
	for _, c := range r.Checks {
		if c.OK {
			rtts = append(rtts, c.RTT)
		}
	}
	if len(rtts) == 0 {
		return 0
	}
	slices.Sort(rtts)
	return rtts[len(rtts)/2]
}

// Score ranks paths for peer traffic: reach first, then speed. 0 means
// unusable.
func (r Result) Score() float64 {
	reach := r.Reach()
	if !r.Path.UDP() {
		// A proxy carries no UDP: judge it by HTTP alone, and below any
		// path that carries both.
		if r.HTTPOK() {
			return 10 / (1 + r.Median().Seconds())
		}
		return 0
	}
	if reach == 0 {
		return 0
	}
	ms := float64(r.Median().Milliseconds())
	return 100*reach + 50/(1+ms/100)
}

// Checker runs one check over a path. Tests give a fake one.
type Checker func(ctx context.Context, p netenv.Path, t Target) Check

// Prober probes paths.
type Prober struct {
	Targets []Target
	Check   Checker
	Timeout time.Duration
}

// New probes the real network.
func New() *Prober {
	return &Prober{Targets: DefaultTargets, Check: RealCheck, Timeout: 4 * time.Second}
}

// Run checks every path against every target at once.
func (pr *Prober) Run(ctx context.Context, paths []netenv.Path) []Result {
	ctx, cancel := context.WithTimeout(ctx, pr.Timeout)
	defer cancel()
	out := make([]Result, len(paths))
	var wg sync.WaitGroup
	for i, p := range paths {
		out[i] = Result{Path: p, Checks: make([]Check, len(pr.Targets))}
		for j, t := range pr.Targets {
			if t.Kind != HTTP && !p.UDP() {
				out[i].Checks[j] = Check{Target: t, Err: "no UDP through a proxy"}
				continue
			}
			wg.Go(func() { out[i].Checks[j] = pr.Check(ctx, p, t) })
		}
	}
	wg.Wait()
	return out
}

// RealCheck talks to the target over the path.
func RealCheck(ctx context.Context, p netenv.Path, t Target) (c Check) {
	c.Target = t
	start := time.Now()
	var err error
	switch t.Kind {
	case UDPTracker:
		err = udpTrackerConnect(ctx, p, t.Addr)
	case DHT:
		err = dhtPing(ctx, p, t.Addr)
	case HTTP:
		err = httpCheck(ctx, p, t.Addr)
	default:
		err = fmt.Errorf("unknown check %q", t.Kind)
	}
	c.RTT = time.Since(start)
	if err != nil {
		c.Err = err.Error()
		return
	}
	c.OK = true
	return
}

// resolveUDP resolves host:port to an IPv4 UDP address on the path,
// refusing fake IPs on a bound path, which only the VPN can reach.
func resolveUDP(ctx context.Context, p netenv.Path, hostport string) (*net.UDPAddr, error) {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return nil, err
	}
	ips, err := p.Resolver().LookupNetIP(ctx, "ip4", host)
	if err != nil {
		return nil, err
	}
	pn, err := net.LookupPort("udp", port)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if p.Kind == netenv.PathBound && netenv.IsFakeIP(ip) {
			continue
		}
		return net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, uint16(pn))), nil
	}
	return nil, fmt.Errorf("no usable address for %s", host)
}

// exchange sends req to addr from a socket on the path and returns the
// first answer accept likes.
func exchange(ctx context.Context, p netenv.Path, addr *net.UDPAddr, req []byte, accept func([]byte) bool) error {
	pc, err := p.ListenPacket("udp4", ":0")
	if err != nil {
		return err
	}
	defer pc.Close()
	stop := context.AfterFunc(ctx, func() { pc.SetDeadline(time.Now()) })
	defer stop()
	buf := make([]byte, 2048)
	// Resend once in case the first datagram is lost.
	for try := 0; try < 2; try++ {
		if _, err := pc.WriteTo(req, addr); err != nil {
			return err
		}
		pc.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
		for {
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				break
			}
			if accept(buf[:n]) {
				return nil
			}
		}
	}
	return errors.New("no answer")
}

// udpTrackerConnect does the connect step of BEP 15.
func udpTrackerConnect(ctx context.Context, p netenv.Path, hostport string) error {
	addr, err := resolveUDP(ctx, p, hostport)
	if err != nil {
		return err
	}
	req := make([]byte, 16)
	binary.BigEndian.PutUint64(req[0:], 0x41727101980)
	binary.BigEndian.PutUint32(req[8:], 0) // connect
	rand.Read(req[12:16])
	return exchange(ctx, p, addr, req, func(b []byte) bool {
		return len(b) >= 16 && binary.BigEndian.Uint32(b[0:]) == 0 && bytes.Equal(b[4:8], req[12:16])
	})
}

// dhtPing sends a KRPC ping (BEP 5).
func dhtPing(ctx context.Context, p netenv.Path, hostport string) error {
	addr, err := resolveUDP(ctx, p, hostport)
	if err != nil {
		return err
	}
	id := make([]byte, 20)
	rand.Read(id)
	tx := make([]byte, 2)
	rand.Read(tx)
	var req bytes.Buffer
	fmt.Fprintf(&req, "d1:ad2:id20:%se1:q4:ping1:t2:%s1:y1:qe", id, tx)
	want := append([]byte("1:t2:"), tx...)
	return exchange(ctx, p, addr, req.Bytes(), func(b []byte) bool {
		return bytes.Contains(b, want) && bytes.Contains(b, []byte("1:y1:r"))
	})
}

func httpCheck(ctx context.Context, p netenv.Path, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	cl := p.HTTPClient(0)
	defer cl.CloseIdleConnections()
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
