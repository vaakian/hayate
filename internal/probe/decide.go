package probe

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/vaakian/hayate/internal/netenv"
)

// Mode is how the user wants routes chosen.
type Mode string

const (
	// Auto takes the path that did best.
	Auto Mode = "auto"
	// Direct pins peers to the physical interface, around any VPN.
	Direct Mode = "direct"
	// System follows the routing table (through a VPN when it's on).
	System Mode = "system"
	// ViaProxy sends peers through the system proxy (TCP only).
	ViaProxy Mode = "proxy"
)

// Modes lists the modes in menu order.
var Modes = []Mode{Auto, Direct, System, ViaProxy}

// Decision is the route the engine runs on.
type Decision struct {
	Mode Mode
	// Peer carries peer connections, uTP and the DHT.
	Peer netenv.Path
	// Tracker carries announces and web seeds.
	Tracker netenv.Path
	UTP     bool
	IPv6    bool
	// PortForward asks the router for a port (UPnP): only worth it when
	// peers can reach our real address.
	PortForward bool
	// Why says why, for people.
	Why     string
	Env     netenv.Env
	Results []Result
	At      time.Time
}

// Key tells two decisions apart when the engine's sockets must change.
func (d Decision) Key() string {
	return fmt.Sprintf("%s|%s|%t|%t|%t", d.Peer.ID(), d.Tracker.ID(), d.UTP, d.IPv6, d.PortForward)
}

// Decide picks the route in env from the probe results.
func Decide(env netenv.Env, results []Result, mode Mode) Decision {
	d := Decision{Mode: mode, Env: env, Results: results, At: time.Now()}
	byScore := slices.Clone(results)
	slices.SortStableFunc(byScore, func(a, b Result) int { return cmp.Compare(b.Score(), a.Score()) })

	find := func(ok func(netenv.Path) bool) (Result, bool) {
		for _, r := range byScore {
			if ok(r.Path) {
				return r, true
			}
		}
		return Result{}, false
	}
	isBound := func(p netenv.Path) bool { return p.Kind == netenv.PathBound }

	var peer Result
	switch mode {
	case Direct:
		r, ok := find(isBound)
		if !ok {
			r = Result{Path: netenv.Path{Kind: netenv.PathDefault}}
			d.Why = "No physical interface to pin to; following the system route."
		} else {
			d.Why = "Pinned to " + r.Path.Iface + " as chosen."
		}
		peer = r
	case System:
		peer = Result{Path: netenv.Path{Kind: netenv.PathDefault}}
		if r, ok := find(func(p netenv.Path) bool { return p.Kind == netenv.PathDefault }); ok {
			peer = r
		}
		d.Why = "Following the system route as chosen."
	case ViaProxy:
		r, ok := find(func(p netenv.Path) bool { return p.Kind == netenv.PathProxy })
		if !ok {
			r = Result{Path: netenv.Path{Kind: netenv.PathDefault}}
			d.Why = "No system proxy is set; following the system route."
		} else {
			d.Why = "Peers go through the proxy as chosen (TCP only)."
		}
		peer = r
	default:
		d.Mode = Auto
		peer, d.Why = autoPeer(env, byScore)
	}
	d.Peer = peer.Path

	// Announce over the peer path when it reaches trackers, so trackers
	// hand out the address peers can reach; else over whatever does.
	d.Tracker = d.Peer
	if peer.Checks != nil && peer.Reach() == 0 && !peer.HTTPOK() {
		if r, ok := find(func(p netenv.Path) bool { return true }); ok && r.Score() > 0 {
			d.Tracker = r.Path
		}
	}
	d.UTP = d.Peer.UDP()
	direct := d.Peer.Kind == netenv.PathBound || (d.Peer.Kind == netenv.PathDefault && !env.Captured())
	d.PortForward = direct
	d.IPv6 = direct && env.IPv6 && (d.Peer.Kind != netenv.PathBound || d.Peer.Iface == env.Physical)
	return d
}

// autoPeer picks the peer path. A path through a VPN must beat a direct
// one clearly: through it peers see the VPN's exit, can't connect in, and
// every byte crosses the VPN's server.
func autoPeer(env netenv.Env, byScore []Result) (Result, string) {
	if len(byScore) == 0 || byScore[0].Score() == 0 {
		return Result{Path: netenv.Path{Kind: netenv.PathDefault}},
			"Nothing answered the probes; following the system route until the network changes."
	}
	best := byScore[0]
	if best.Path.Kind != netenv.PathBound {
		for _, r := range byScore[1:] {
			if r.Path.Kind == netenv.PathBound && r.Reach() >= 0.5 && r.Score() >= 0.7*best.Score() {
				return r, fmt.Sprintf("Direct via %s reaches %.0f%% of trackers and DHT routers in %s, close to the %s; direct peers can also connect in.",
					r.Path.Iface, 100*r.Reach(), r.Median().Round(time.Millisecond), best.Path)
			}
		}
	}
	// Among direct paths, keep the primary interface (the one with the
	// default route, and IPv6) unless another is clearly better.
	if best.Path.Kind == netenv.PathBound && best.Path.Iface != env.Physical {
		for _, r := range byScore[1:] {
			if r.Path.Kind == netenv.PathBound && r.Path.Iface == env.Physical && r.Score() >= 0.9*best.Score() {
				best = r
				break
			}
		}
	}
	switch best.Path.Kind {
	case netenv.PathBound:
		if env.Captured() {
			return best, fmt.Sprintf("Peers go around the VPN, straight out of %s: %.0f%% reached, %s median.",
				best.Path.Iface, 100*best.Reach(), best.Median().Round(time.Millisecond))
		}
		return best, fmt.Sprintf("Direct via %s: %.0f%% reached, %s median.",
			best.Path.Iface, 100*best.Reach(), best.Median().Round(time.Millisecond))
	case netenv.PathProxy:
		return best, "Only the proxy gets out: peers go through it over TCP."
	default:
		return best, fmt.Sprintf("The system route (%s) did best: %.0f%% reached, %s median.",
			env.Effective, 100*best.Reach(), best.Median().Round(time.Millisecond))
	}
}
