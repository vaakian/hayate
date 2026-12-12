package engine

import (
	"slices"
	"time"
)

// Tuner climbs a torrent's connection cap while more peers bring more
// speed, and backs off when they stop helping (AIMD).
type Tuner struct {
	Cap      int
	lastRate float64
	// flat counts steps without improvement at the cap.
	flat int
}

// TuneInput is what a tuning step looks at.
type TuneInput struct {
	Rate float64 // bytes/s downloaded over the last interval
	// Conns are the connected peers, Pending those known but not connected.
	Conns, Pending int
}

const (
	tuneStep    = 10
	tuneGain    = 1.03 // a raise must bring 3% more speed to count
	tuneBackoff = 0.85 // a drop of 15% undoes the last raise
)

// Step returns the new cap. It raises the cap only when the torrent is
// using nearly all of it and has peers waiting.
func (t *Tuner) Step(in TuneInput, lim Limits) int {
	if t.Cap == 0 {
		t.Cap = lim.Conns
	}
	full := in.Conns >= t.Cap*9/10 && in.Pending > 0
	switch {
	case in.Rate < t.lastRate*tuneBackoff && t.Cap > lim.MinConns:
		t.Cap -= tuneStep
		t.flat = 0
	case full && in.Rate > t.lastRate*tuneGain:
		t.Cap += tuneStep
		t.flat = 0
	case full:
		// No better, no worse: probe upward now and then.
		t.flat++
		if t.flat >= 3 {
			t.Cap += tuneStep
			t.flat = 0
		}
	}
	t.Cap = min(max(t.Cap, lim.MinConns), lim.MaxConns)
	t.lastRate = in.Rate
	return t.Cap
}

// PeerSample is a connected peer as the culler sees it.
type PeerSample struct {
	Key   string
	Rate  float64 // bytes/s we get from it
	Since time.Time
}

// CullPolicy says which peers are dead weight.
type CullPolicy struct {
	MinAge   time.Duration // never judge a peer younger than this
	Floor    float64       // bytes/s; below this a peer is slow whatever others do
	Share    float64       // ... or below this share of the median
	MaxShare float64       // drop at most this share of the peers per step
	Keep     int           // never go below this many peers
}

// DefaultCull judges peers after 45 s, dropping up to a tenth of them.
var DefaultCull = CullPolicy{MinAge: 45 * time.Second, Floor: 2 << 10, Share: 0.05, MaxShare: 0.1, Keep: 20}

// Cull picks the slowest peers to drop, to make room for others: only
// when the torrent is at its cap and has peers waiting.
func Cull(peers []PeerSample, atCap bool, pending int, now time.Time, pol CullPolicy) []string {
	if !atCap || pending == 0 || len(peers) <= pol.Keep {
		return nil
	}
	rates := make([]float64, len(peers))
	for i, p := range peers {
		rates[i] = p.Rate
	}
	slices.Sort(rates)
	median := rates[len(rates)/2]
	limit := max(pol.Floor, pol.Share*median)
	var slow []PeerSample
	for _, p := range peers {
		if now.Sub(p.Since) >= pol.MinAge && p.Rate < limit {
			slow = append(slow, p)
		}
	}
	slices.SortFunc(slow, func(a, b PeerSample) int {
		switch {
		case a.Rate < b.Rate:
			return -1
		case a.Rate > b.Rate:
			return 1
		}
		return a.Since.Compare(b.Since)
	})
	n := min(len(slow), max(1, int(pol.MaxShare*float64(len(peers)))), len(peers)-pol.Keep, pending)
	out := make([]string, 0, n)
	for _, p := range slow[:max(n, 0)] {
		out = append(out, p.Key)
	}
	return out
}

// Meter turns byte counters into a smoothed rate.
type Meter struct {
	last  int64
	at    time.Time
	rate  float64
	ready bool
}

// Add records the counter at now and returns the rate in bytes/s.
func (m *Meter) Add(total int64, now time.Time) float64 {
	if !m.ready {
		m.last, m.at, m.ready = total, now, true
		return 0
	}
	dt := now.Sub(m.at).Seconds()
	if dt <= 0 {
		return m.rate
	}
	inst := float64(total-m.last) / dt
	if inst < 0 {
		inst = 0
	}
	// Smooth over about three samples, but follow a stop at once.
	if inst == 0 && m.rate < 1024 {
		m.rate = 0
	} else {
		m.rate = 0.5*inst + 0.5*m.rate
	}
	m.last, m.at = total, now
	return m.rate
}

// Rate is the last rate.
func (m *Meter) Rate() float64 { return m.rate }
