package engine

import (
	"golang.org/x/time/rate"

	"testing"

	"github.com/vaakian/hayate/internal/netenv"
	"github.com/vaakian/hayate/internal/probe"
)

func TestBuildConfigDirectAroundVPN(t *testing.T) {
	en0 := netenv.Path{Kind: netenv.PathBound, Iface: "en0", IfIndex: 11}
	d := probe.Decision{
		Peer: en0, Tracker: en0, UTP: true, IPv6: true, PortForward: true,
		Env: netenv.Env{Physical: "en0", Effective: "utun1024", VPN: netenv.VPNClash},
	}
	c := BuildConfig(DefaultSettings("/tmp"), d, "/tmp/state", nil)
	if !c.DisableTCP || c.DisableUTP || c.DisableIPv6 || c.NoDefaultPortForwarding {
		t.Fatalf("transports tcp=%v utp=%v v6=%v upnp=%v", !c.DisableTCP, !c.DisableUTP, !c.DisableIPv6, !c.NoDefaultPortForwarding)
	}
	if c.EstablishedConnsPerTorrent != 80 || c.TotalHalfOpenConns != 200 || c.DialRateLimiter.Limit() != 40 {
		t.Fatalf("direct limits %d %d %v", c.EstablishedConnsPerTorrent, c.TotalHalfOpenConns, c.DialRateLimiter.Limit())
	}
	if c.ListenPacket == nil || c.TrackerDialContext == nil || c.TrackerListenPacket == nil {
		t.Fatal("path hooks missing")
	}
}

func TestBuildConfigThroughProxy(t *testing.T) {
	px := netenv.Path{Kind: netenv.PathProxy, Proxy: "socks5://127.0.0.1:7890"}
	d := probe.Decision{Peer: px, Tracker: px, Env: netenv.Env{Physical: "en0", Effective: "en0"}}
	c := BuildConfig(DefaultSettings("/tmp"), d, "/tmp/state", nil)
	if !c.DisableUTP || !c.NoDefaultPortForwarding || !c.DisableIPv6 {
		t.Fatal("proxy should be TCP only, without UPnP or IPv6")
	}
	if c.EstablishedConnsPerTorrent != 40 || c.TrackerListenPacket != nil {
		t.Fatalf("proxy limits %d", c.EstablishedConnsPerTorrent)
	}
}

func TestLimiter(t *testing.T) {
	if l := limiter(0); l.Limit() != rate.Inf || limiter(-1).Limit() != rate.Inf {
		t.Fatal("unlimited")
	}
	l := limiter(100)
	if l.Limit() != 100*1024 || l.Burst() != 256<<10 {
		t.Fatalf("limit %v burst %d", l.Limit(), l.Burst())
	}
	// Changed in place, as the settings do while it's in use.
	setLimit(l, 0)
	if l.Limit() != rate.Inf {
		t.Fatal("not lifted")
	}
	setLimit(l, 4096)
	if l.Limit() != 4096*1024 || l.Burst() != 4096*1024 {
		t.Fatalf("limit %v burst %d", l.Limit(), l.Burst())
	}
}
