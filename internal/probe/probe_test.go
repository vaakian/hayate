package probe

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/vaakian/hayate/internal/netenv"
)

var (
	en0   = netenv.Path{Kind: netenv.PathBound, Iface: "en0", IfIndex: 11}
	en1   = netenv.Path{Kind: netenv.PathBound, Iface: "en1", IfIndex: 12}
	sys   = netenv.Path{Kind: netenv.PathDefault}
	proxy = netenv.Path{Kind: netenv.PathProxy, Proxy: "socks5://127.0.0.1:7890"}
)

// table answers each path's checks: ok share of UDP targets, and RTT.
type behaviour struct {
	reach float64
	rtt   time.Duration
	http  bool
}

func fakeChecker(t map[string]behaviour) Checker {
	return func(_ context.Context, p netenv.Path, tg Target) Check {
		b := t[p.ID()]
		c := Check{Target: tg, RTT: b.rtt}
		switch {
		case tg.Kind == HTTP:
			c.OK = b.http
		default:
			// Answer the first reach share of the UDP targets.
			idx := 0
			for i, x := range DefaultTargets {
				if x == tg {
					idx = i
				}
			}
			c.OK = float64(idx) < b.reach*10
		}
		if !c.OK {
			c.Err = errors.New("timeout").Error()
		}
		return c
	}
}

func run(t *testing.T, b map[string]behaviour, paths ...netenv.Path) []Result {
	pr := &Prober{Targets: DefaultTargets, Check: fakeChecker(b), Timeout: time.Second}
	return pr.Run(context.Background(), paths)
}

var clashEnv = netenv.Env{Physical: "en0", Effective: "utun1024", VPN: netenv.VPNClash, IPv6: true}

func TestAutoBypassesVPNWhenDirectWorks(t *testing.T) {
	res := run(t, map[string]behaviour{
		"bound:en0": {1, 40 * time.Millisecond, true},
		"bound:en1": {1, 60 * time.Millisecond, true},
		"default":   {1, 180 * time.Millisecond, true},
	}, en0, en1, sys)
	d := Decide(clashEnv, res, Auto)
	if d.Peer.ID() != "bound:en0" || d.Tracker.ID() != "bound:en0" || !d.UTP || !d.PortForward || !d.IPv6 {
		t.Fatalf("decision %+v: %s", d.Peer, d.Why)
	}
}

func TestAutoPrefersDirectWhenClose(t *testing.T) {
	res := run(t, map[string]behaviour{
		"bound:en0": {7.0 / 9, 90 * time.Millisecond, true},
		"default":   {1, 60 * time.Millisecond, true},
	}, en0, sys)
	d := Decide(clashEnv, res, Auto)
	if d.Peer.ID() != "bound:en0" {
		t.Fatalf("peer %s: %s", d.Peer, d.Why)
	}
}

func TestAutoFollowsVPNWhenDirectBlocked(t *testing.T) {
	res := run(t, map[string]behaviour{
		"bound:en0": {0, 0, false},
		"default":   {1, 120 * time.Millisecond, true},
	}, en0, sys)
	d := Decide(clashEnv, res, Auto)
	if d.Peer.ID() != "default" || d.PortForward || d.IPv6 {
		t.Fatalf("decision %+v %v %v: %s", d.Peer, d.PortForward, d.IPv6, d.Why)
	}
}

func TestAutoFallsBackToProxy(t *testing.T) {
	res := run(t, map[string]behaviour{
		"bound:en0":                     {0, 0, false},
		"proxy:socks5://127.0.0.1:7890": {0, 200 * time.Millisecond, true},
	}, en0, proxy)
	d := Decide(netenv.Env{Physical: "en0", Effective: "en0"}, res, Auto)
	if d.Peer.Kind != netenv.PathProxy || d.UTP || d.PortForward {
		t.Fatalf("decision %+v: %s", d, d.Why)
	}
}

func TestNothingAnswers(t *testing.T) {
	res := run(t, map[string]behaviour{}, en0, sys)
	d := Decide(clashEnv, res, Auto)
	if d.Peer.Kind != netenv.PathDefault {
		t.Fatalf("peer %s", d.Peer)
	}
}

func TestManualModes(t *testing.T) {
	res := run(t, map[string]behaviour{"bound:en0": {1, 10 * time.Millisecond, true}, "default": {1, 10 * time.Millisecond, true}}, en0, sys)
	if d := Decide(clashEnv, res, System); d.Peer.Kind != netenv.PathDefault {
		t.Fatal("system mode", d.Peer)
	}
	if d := Decide(clashEnv, res, Direct); d.Peer.ID() != "bound:en0" {
		t.Fatal("direct mode", d.Peer)
	}
	if d := Decide(clashEnv, res, ViaProxy); d.Peer.Kind != netenv.PathDefault {
		t.Fatal("proxy mode without a proxy", d.Peer)
	}
}

func TestDecisionKeyChangesWithPath(t *testing.T) {
	a := Decision{Peer: en0, Tracker: en0, UTP: true}
	b := Decision{Peer: en1, Tracker: en1, UTP: true}
	if a.Key() == b.Key() {
		t.Fatal("same key")
	}
}

// TestLive probes this Mac's real network: HAYATE_LIVE=1 go test -run Live -v ./internal/probe
func TestLive(t *testing.T) {
	if os.Getenv("HAYATE_LIVE") == "" {
		t.Skip("set HAYATE_LIVE=1")
	}
	env, err := netenv.NewDetector().Detect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Log(env.Summary())
	res := New().Run(context.Background(), env.Candidates())
	for _, r := range res {
		t.Logf("%-28s reach=%.0f%% median=%v http=%v score=%.1f", r.Path, 100*r.Reach(), r.Median(), r.HTTPOK(), r.Score())
		for _, c := range r.Checks {
			t.Logf("    %-12s %-45s ok=%v %v %s", c.Target.Kind, c.Target.Addr, c.OK, c.RTT.Round(time.Millisecond), c.Err)
		}
	}
	d := Decide(env, res, Auto)
	t.Logf("peer=%s tracker=%s utp=%v ipv6=%v upnp=%v\n%s", d.Peer, d.Tracker, d.UTP, d.IPv6, d.PortForward, d.Why)
	_ = netip.Addr{}
}
