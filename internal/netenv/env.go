// Package netenv describes the network the Mac is on: its physical
// interfaces, the route public traffic really takes (which a VPN's TUN
// device may capture with split routes the default route doesn't show),
// the system proxy, and IPv6. It also makes sockets bound to an interface,
// so peer traffic can go around a VPN.
package netenv

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Iface is a network interface that is up and has an address.
type Iface struct {
	Name  string
	Index int
	IPv4  []netip.Addr
	IPv6  []netip.Addr // global unicast only
	// Tunnel is true for utun/ipsec/ppp devices, which VPNs make.
	Tunnel bool
}

// HasIPv6 tells whether the interface has a global IPv6 address.
func (i Iface) HasIPv6() bool { return len(i.IPv6) > 0 }

// VPNKind names what made a tunnel, as far as its addresses tell.
type VPNKind string

const (
	VPNNone      VPNKind = ""
	VPNClash     VPNKind = "clash" // Clash, mihomo, Surge, Stash, sing-box: 198.18.0.0/15
	VPNTailscale VPNKind = "tailscale"
	VPNOther     VPNKind = "vpn"
)

// Proxy is the system's proxy settings (scutil --proxy).
type Proxy struct {
	HTTP  string // host:port, empty when off
	HTTPS string
	SOCKS string
}

// Any tells whether any proxy is on.
func (p Proxy) Any() bool { return p.HTTP != "" || p.HTTPS != "" || p.SOCKS != "" }

// Env is a snapshot of the network environment.
type Env struct {
	// Ifaces are the interfaces that are up, physical ones first.
	Ifaces []Iface
	// Physical is the interface the system's own default route uses, ignoring
	// tunnels: where traffic would go without a VPN.
	Physical string
	// Gateway is Physical's router.
	Gateway netip.Addr
	// Gateways are the routers of every interface with a default route.
	Gateways map[string]netip.Addr
	// Effective is the interface public IPv4 traffic actually takes.
	Effective string
	// EffectiveGateway is the next hop on Effective.
	EffectiveGateway netip.Addr
	// VPN tells what captured public traffic, when Effective is a tunnel.
	VPN VPNKind
	// Overlays are tunnels that don't capture public traffic (Tailscale
	// with no exit node).
	Overlays []string
	Proxy    Proxy
	// IPv6 is true when the physical interface has a global IPv6 address
	// and a default IPv6 route.
	IPv6 bool
	// FakeIP is true when the resolver answers public names with addresses
	// in 198.18.0.0/15: such names can only be reached through the VPN.
	FakeIP bool
}

// Captured tells whether a VPN takes public traffic away from the
// physical interface.
func (e Env) Captured() bool {
	return e.Effective != "" && e.Physical != "" && e.Effective != e.Physical
}

// Iface returns the interface named name.
func (e Env) Iface(name string) (Iface, bool) {
	i := slices.IndexFunc(e.Ifaces, func(f Iface) bool { return f.Name == name })
	if i < 0 {
		return Iface{}, false
	}
	return e.Ifaces[i], true
}

// PhysicalIfaces returns the up, non-tunnel interfaces with an IPv4
// address that can reach the internet, the default one first.
func (e Env) PhysicalIfaces() []Iface {
	var out []Iface
	for _, f := range e.Ifaces {
		if !f.Tunnel && len(f.IPv4) > 0 && isUplinkName(f.Name) {
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b Iface) int {
		switch {
		case a.Name == e.Physical:
			return -1
		case b.Name == e.Physical:
			return 1
		}
		return 0
	})
	return out
}

// Fingerprint identifies the network, so the best route found on it can be
// remembered and tried first next time.
func (e Env) Fingerprint() string {
	return fmt.Sprintf("%s|%s|%s|%s|%t|%t", e.Physical, e.Gateway, e.Effective, e.VPN, e.Proxy.Any(), e.IPv6)
}

// Summary says in a line what was found, for logs.
func (e Env) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "physical=%s gw=%s effective=%s", e.Physical, e.Gateway, e.Effective)
	if e.VPN != VPNNone {
		fmt.Fprintf(&b, " vpn=%s", e.VPN)
	}
	if e.FakeIP {
		b.WriteString(" fake-ip")
	}
	if e.Proxy.Any() {
		fmt.Fprintf(&b, " proxy=%+v", e.Proxy)
	}
	if e.IPv6 {
		b.WriteString(" ipv6")
	}
	if len(e.Overlays) > 0 {
		fmt.Fprintf(&b, " overlays=%v", e.Overlays)
	}
	return b.String()
}

// fakeIPRange is where Clash-style TUN stacks put fake addresses and
// their own gateway.
var fakeIPRange = netip.MustParsePrefix("198.18.0.0/15")

// tailscaleRange is Tailscale's CGNAT range.
var tailscaleRange = netip.MustParsePrefix("100.64.0.0/10")

// IsFakeIP tells whether a is in the range Clash-like TUN stacks use.
func IsFakeIP(a netip.Addr) bool { return fakeIPRange.Contains(a.Unmap()) }

// isTunnelName tells whether an interface name is a tunnel's on macOS.
func isTunnelName(n string) bool {
	for _, p := range []string{"utun", "ipsec", "ppp", "tun", "tap", "gif", "stf", "wg"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// isUplinkName tells whether an interface may lead to the internet:
// Ethernet, Wi-Fi and USB/Thunderbolt network adapters (en*), not AirDrop,
// low-latency WLAN, bridges of virtual machines or Apple's own links.
func isUplinkName(n string) bool {
	return strings.HasPrefix(n, "en") || strings.HasPrefix(n, "eth")
}

// classifyTunnel tells what made the tunnel with these addresses and
// gateway.
func classifyTunnel(f Iface, gw netip.Addr) VPNKind {
	if gw.IsValid() && IsFakeIP(gw) {
		return VPNClash
	}
	for _, a := range f.IPv4 {
		switch {
		case IsFakeIP(a):
			return VPNClash
		case tailscaleRange.Contains(a):
			return VPNTailscale
		}
	}
	return VPNOther
}
