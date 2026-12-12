package netenv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"

	"golang.org/x/net/proxy"
)

// PathKind is how sockets leave the Mac.
type PathKind string

const (
	// PathBound pins sockets to a physical interface, around any VPN.
	PathBound PathKind = "bound"
	// PathDefault follows the routing table: through a VPN's TUN when one
	// captures traffic.
	PathDefault PathKind = "default"
	// PathProxy goes through a SOCKS5 or HTTP proxy (TCP only).
	PathProxy PathKind = "proxy"
)

// Path is one way out. The zero value is PathDefault.
type Path struct {
	Kind    PathKind
	Iface   string
	IfIndex int
	// Proxy is socks5://host:port or http://host:port, for PathProxy.
	Proxy string
	// DNS are the servers PathBound resolves names with, so that a fake-IP
	// resolver behind a VPN is not asked.
	DNS []netip.AddrPort
}

// String names the path for people.
func (p Path) String() string {
	switch p.Kind {
	case PathBound:
		return "direct via " + p.Iface
	case PathProxy:
		return "proxy " + p.Proxy
	default:
		return "system route"
	}
}

// ID is a stable key of the path.
func (p Path) ID() string {
	switch p.Kind {
	case PathBound:
		return "bound:" + p.Iface
	case PathProxy:
		return "proxy:" + p.Proxy
	default:
		return "default"
	}
}

// UDP tells whether the path carries UDP: proxies here don't.
func (p Path) UDP() bool { return p.Kind != PathProxy }

// BoundPath makes the path pinned to f, resolving with dns.
func BoundPath(f Iface, dns []netip.AddrPort) Path {
	return Path{Kind: PathBound, Iface: f.Name, IfIndex: f.Index, DNS: dns}
}

// DefaultDNS are the resolvers a bound path asks after the gateway: public
// ones in and outside mainland China, so one answers wherever the Mac is.
var DefaultDNS = []netip.AddrPort{
	netip.MustParseAddrPort("223.5.5.5:53"),
	netip.MustParseAddrPort("119.29.29.29:53"),
	netip.MustParseAddrPort("1.1.1.1:53"),
	netip.MustParseAddrPort("8.8.8.8:53"),
}

// DNSFor lists the servers a path bound to an interface with this gateway
// asks: the router first.
func DNSFor(gw netip.Addr) []netip.AddrPort {
	var out []netip.AddrPort
	if gw.IsValid() && gw.Is4() && !IsFakeIP(gw) {
		out = append(out, netip.AddrPortFrom(gw, 53))
	}
	return append(out, DefaultDNS...)
}

func (p Path) netDialer() *net.Dialer {
	d := &net.Dialer{KeepAlive: -1}
	if p.Kind == PathBound && CanBind {
		d.Control = bindControl(p.IfIndex)
	}
	return d
}

func (p Path) listenConfig() *net.ListenConfig {
	lc := &net.ListenConfig{KeepAlive: -1}
	if p.Kind == PathBound && CanBind {
		lc.Control = bindControl(p.IfIndex)
	}
	return lc
}

// DialContext dials addr ("host:port") on the path. Host names are
// resolved with the path's resolver.
func (p Path) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if p.Kind == PathProxy {
		return p.dialProxy(ctx, network, addr)
	}
	if p.Kind == PathBound {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if _, err := netip.ParseAddr(host); err != nil {
			ips, err := p.Resolver().LookupNetIP(ctx, ipNetwork(network), host)
			if err != nil {
				return nil, err
			}
			var last error
			for _, ip := range ips {
				if IsFakeIP(ip) {
					continue
				}
				c, err := p.netDialer().DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return c, nil
				}
				last = err
			}
			if last == nil {
				last = fmt.Errorf("no address for %s", host)
			}
			return nil, last
		}
	}
	return p.netDialer().DialContext(ctx, network, addr)
}

func ipNetwork(network string) string {
	switch network {
	case "tcp4", "udp4":
		return "ip4"
	case "tcp6", "udp6":
		return "ip6"
	}
	return "ip"
}

// ListenPacket opens a UDP socket on the path. A proxy path's UDP goes the
// system's way.
func (p Path) ListenPacket(network, addr string) (net.PacketConn, error) {
	return p.listenConfig().ListenPacket(context.Background(), network, addr)
}

// Listen opens a TCP listener on the path.
func (p Path) Listen(network, addr string) (net.Listener, error) {
	return p.listenConfig().Listen(context.Background(), network, addr)
}

// Resolver resolves names on the path. A bound path asks its own servers
// over sockets bound to its interface; others use the system's resolver.
func (p Path) Resolver() *net.Resolver {
	if p.Kind != PathBound || len(p.DNS) == 0 {
		return net.DefaultResolver
	}
	servers := p.DNS
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var last error
			for _, s := range servers {
				dctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
				c, err := p.netDialer().DialContext(dctx, network, s.String())
				cancel()
				if err == nil {
					return c, nil
				}
				last = err
			}
			return nil, last
		},
	}
}

// HTTPClient makes an HTTP client whose connections take the path.
func (p Path) HTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{
		DialContext:         p.DialContext,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConnsPerHost: 4,
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

func (p Path) dialProxy(ctx context.Context, network, addr string) (net.Conn, error) {
	kind, host, ok := cutScheme(p.Proxy)
	if !ok {
		return nil, fmt.Errorf("bad proxy %q", p.Proxy)
	}
	switch kind {
	case "socks5", "socks5h":
		d, err := proxy.SOCKS5("tcp", host, nil, &net.Dialer{})
		if err != nil {
			return nil, err
		}
		cd, ok := d.(proxy.ContextDialer)
		if !ok {
			return nil, errors.New("socks5 dialer without context")
		}
		return cd.DialContext(ctx, "tcp", addr)
	case "http":
		return httpConnect(ctx, host, addr)
	}
	return nil, fmt.Errorf("unsupported proxy %q", p.Proxy)
}

func cutScheme(u string) (scheme, host string, ok bool) {
	for i := 0; i+2 < len(u); i++ {
		if u[i:i+3] == "://" {
			return u[:i], u[i+3:], true
		}
	}
	return "", "", false
}

// httpConnect opens a tunnel to addr through an HTTP proxy.
func httpConnect(ctx context.Context, proxyAddr, addr string) (net.Conn, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		c.Close()
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		c.Close()
		return nil, fmt.Errorf("proxy CONNECT: %s", resp.Status)
	}
	c.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: c, r: br}, nil
	}
	return c, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

// ProxyPath makes a path through the system proxy, SOCKS preferred, or
// false when none is set.
func (p Proxy) Path() (Path, bool) {
	switch {
	case p.SOCKS != "":
		return Path{Kind: PathProxy, Proxy: "socks5://" + p.SOCKS}, true
	case p.HTTPS != "":
		return Path{Kind: PathProxy, Proxy: "http://" + p.HTTPS}, true
	case p.HTTP != "":
		return Path{Kind: PathProxy, Proxy: "http://" + p.HTTP}, true
	}
	return Path{}, false
}

// Candidates are the paths worth probing in e: each physical interface
// bound, the system route when a VPN captures it (else it's the same as
// the first bound one), and the system proxy.
func (e Env) Candidates() []Path {
	var out []Path
	phys := e.PhysicalIfaces()
	for _, f := range phys {
		out = append(out, BoundPath(f, DNSFor(e.Gateways[f.Name])))
	}
	if !CanBind || len(phys) == 0 || e.Captured() {
		out = append(out, Path{Kind: PathDefault})
	}
	if pp, ok := e.Proxy.Path(); ok {
		out = append(out, pp)
	}
	return out
}
