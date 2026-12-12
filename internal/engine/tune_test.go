package engine

import (
	"testing"
	"time"
)

var direct = Limits{Conns: 80, MinConns: 30, MaxConns: 200}

func TestTunerClimbsWhileSpeedGrows(t *testing.T) {
	var tu Tuner
	rate := 1e6
	for range 5 {
		c := tu.Step(TuneInput{Rate: rate, Conns: tu.Cap, Pending: 100}, direct)
		if tu.Cap == 0 {
			t.Fatal("no cap")
		}
		_ = c
		rate *= 1.2
	}
	if tu.Cap <= 80 {
		t.Fatalf("cap %d did not climb", tu.Cap)
	}
}

func TestTunerBacksOffWhenSpeedDrops(t *testing.T) {
	tu := Tuner{Cap: 150, lastRate: 5e6}
	if c := tu.Step(TuneInput{Rate: 3e6, Conns: 150, Pending: 10}, direct); c != 140 {
		t.Fatalf("cap %d", c)
	}
}

func TestTunerHoldsWhenNotFull(t *testing.T) {
	tu := Tuner{Cap: 80, lastRate: 1e6}
	for range 5 {
		tu.Step(TuneInput{Rate: 2e6, Conns: 20, Pending: 0}, direct)
	}
	if tu.Cap != 80 {
		t.Fatalf("cap %d", tu.Cap)
	}
}

func TestTunerStaysInBounds(t *testing.T) {
	tu := Tuner{Cap: 200, lastRate: 1}
	tu.Step(TuneInput{Rate: 1e9, Conns: 200, Pending: 5}, direct)
	if tu.Cap != 200 {
		t.Fatalf("cap %d", tu.Cap)
	}
	tu = Tuner{Cap: 30, lastRate: 1e9}
	tu.Step(TuneInput{Rate: 1, Conns: 30, Pending: 5}, direct)
	if tu.Cap != 30 {
		t.Fatalf("cap %d", tu.Cap)
	}
}

func TestCullDropsSlowOldPeers(t *testing.T) {
	now := time.Unix(1000, 0)
	old := now.Add(-time.Minute)
	var peers []PeerSample
	for i := range 40 {
		peers = append(peers, PeerSample{Key: string(rune('A' + i)), Rate: 100 << 10, Since: old})
	}
	peers[3].Rate = 0
	peers[7].Rate = 500
	peers[9].Rate = 0
	peers[9].Since = now // too young to judge
	got := Cull(peers, true, 50, now, DefaultCull)
	if len(got) != 2 || got[0] != peers[3].Key || got[1] != peers[7].Key {
		t.Fatalf("culled %q", got)
	}
	if Cull(peers, false, 50, now, DefaultCull) != nil {
		t.Fatal("culled below the cap")
	}
	if Cull(peers, true, 0, now, DefaultCull) != nil {
		t.Fatal("culled with nobody waiting")
	}
}

func TestMeter(t *testing.T) {
	var m Meter
	t0 := time.Unix(0, 0)
	m.Add(0, t0)
	if r := m.Add(1000, t0.Add(time.Second)); r != 500 {
		t.Fatalf("rate %v", r)
	}
	if r := m.Add(3000, t0.Add(2*time.Second)); r != 1250 {
		t.Fatalf("rate %v", r)
	}
}
