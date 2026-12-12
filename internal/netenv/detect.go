package netenv

import (
	"context"
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Runner runs a command and returns its output. Tests replace it.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// Exec runs commands for real.
func Exec(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}

// Detector finds the environment. Its fields are what it reads the system
// with, so tests can give it canned answers.
type Detector struct {
	Run    Runner
	Ifaces func() ([]Iface, error)
	// Lookup resolves a host with the system's resolver.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
}

// NewDetector reads the real system.
func NewDetector() *Detector {
	return &Detector{
		Run:    Exec,
		Ifaces: SystemIfaces,
		Lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
	}
}

// publicProbe is an address whose route tells where public traffic goes. A
// VPN's split routes (0/1 and 128/1, or Clash's 1/8 … 128/1) catch it while
// the default route still names the physical interface.
const publicProbe = "1.1.1.1"

// fakeIPProbe is a name that a fake-IP resolver answers from 198.18.0.0/15.
const fakeIPProbe = "www.apple.com"

// Detect takes a snapshot of the environment.
func (d *Detector) Detect(ctx context.Context) (Env, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var e Env
	ifaces, err := d.Ifaces()
	if err != nil {
		return e, err
	}
	e.Ifaces = ifaces

	if out, err := d.Run(ctx, "/sbin/route", "-n", "get", publicProbe); err == nil {
		e.Effective, e.EffectiveGateway = parseRouteGet(out)
	}
	if out, err := d.Run(ctx, "/usr/sbin/netstat", "-rn", "-f", "inet"); err == nil {
		defaults, gws := parseNetstatDefaults(out)
		e.Gateways = gws
		for _, n := range defaults {
			if f, ok := e.Iface(n); ok && !f.Tunnel && len(f.IPv4) > 0 && isUplinkName(n) {
				e.Physical, e.Gateway = n, gws[n]
				break
			}
		}
	}
	if e.Physical == "" {
		if out, err := d.Run(ctx, "/sbin/route", "-n", "get", "default"); err == nil {
			e.Physical, e.Gateway = parseRouteGet(out)
		}
	}
	if e.Effective == "" {
		e.Effective, e.EffectiveGateway = e.Physical, e.Gateway
	}
	if f, ok := e.Iface(e.Effective); ok && f.Tunnel {
		e.VPN = classifyTunnel(f, e.EffectiveGateway)
	}
	for _, f := range e.Ifaces {
		if f.Tunnel && f.Name != e.Effective && len(f.IPv4) > 0 {
			e.Overlays = append(e.Overlays, f.Name)
		}
	}

	if out, err := d.Run(ctx, "/usr/sbin/scutil", "--proxy"); err == nil {
		e.Proxy = parseScutilProxy(out)
	}
	if f, ok := e.Iface(e.Physical); ok && f.HasIPv6() {
		if out, err := d.Run(ctx, "/sbin/route", "-n", "get", "-inet6", "default"); err == nil {
			iface, _ := parseRouteGet(out)
			e.IPv6 = iface != ""
		}
	}
	if d.Lookup != nil {
		lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		addrs, err := d.Lookup(lctx, fakeIPProbe)
		cancel()
		e.FakeIP = err == nil && len(addrs) > 0 && slices.ContainsFunc(addrs, IsFakeIP)
		if e.FakeIP && e.VPN == VPNNone {
			e.VPN = VPNClash
		}
	}
	return e, nil
}

// SystemIfaces lists the interfaces that are up and have an address.
func SystemIfaces() ([]Iface, error) {
	list, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []Iface
	for _, ni := range list {
		if ni.Flags&net.FlagUp == 0 || ni.Flags&net.FlagLoopback != 0 {
			continue
		}
		f := Iface{Name: ni.Name, Index: ni.Index, Tunnel: isTunnelName(ni.Name) || ni.Flags&net.FlagPointToPoint != 0}
		addrs, _ := ni.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := p.Addr().Unmap()
			switch {
			case ip.Is4():
				f.IPv4 = append(f.IPv4, ip)
			case ip.IsGlobalUnicast() && !ip.IsPrivate():
				f.IPv6 = append(f.IPv6, ip)
			}
		}
		if len(f.IPv4) > 0 || len(f.IPv6) > 0 {
			out = append(out, f)
		}
	}
	return out, nil
}

// String names the interface and its first address.
func (i Iface) String() string {
	var addrs []string
	for _, a := range i.IPv4 {
		addrs = append(addrs, a.String())
	}
	return i.Name + " (" + strings.Join(addrs, ", ") + ")"
}
