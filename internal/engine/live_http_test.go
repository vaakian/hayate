package engine

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vaakian/hayate/internal/probe"
)

// TestLiveWeb downloads a link through the engine on the real network and
// logs each second's speed and the ways out it uses:
//
//	HAYATE_LIVE_URL=https://… [HAYATE_LIVE_MODE=system] [HAYATE_LIVE_SECONDS=20] go test -run LiveWeb -v ./internal/engine
func TestLiveWeb(t *testing.T) {
	link := os.Getenv("HAYATE_LIVE_URL")
	if link == "" {
		t.Skip("set HAYATE_LIVE_URL")
	}
	state, downloads := t.TempDir(), t.TempDir()
	st := DefaultSettings(downloads)
	if m := os.Getenv("HAYATE_LIVE_MODE"); m != "" {
		st.Mode = probe.Mode(m)
	}
	store, _ := OpenStore(state, st)
	e := New(store, os.Stderr)
	e.Start()
	defer e.Close()
	for i := 0; i < 200 && !e.Sample().Ready; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	id, err := e.AddURL(t.Context(), link, AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	secs, err := strconv.Atoi(os.Getenv("HAYATE_LIVE_SECONDS"))
	if err != nil {
		secs = 20
	}
	start := time.Now()
	var peak float64
	defer func() { t.Logf("peak %.1f MB/s", peak/1e6) }()
	for time.Since(start) < time.Duration(secs)*time.Second {
		time.Sleep(time.Second)
		for _, ts := range e.Sample().Tasks {
			if ts.ID != id {
				continue
			}
			peak = max(peak, ts.Down)
			d, _ := e.HTTPDetail(id)
			var paths []string
			for _, p := range d.Paths {
				paths = append(paths, fmt.Sprintf("%s×%d %.1fMB/s", p.Path, p.Conns, p.Rate/1e6))
			}
			t.Logf("%3.0fs %-11s %6.1f MB/s %7.1f/%.1f MB [%s] %s", time.Since(start).Seconds(), ts.Status, ts.Down/1e6,
				float64(ts.Done)/1e6, float64(ts.Size)/1e6, strings.Join(paths, ", "), ts.Err)
			if ts.Status == StatusDone || ts.Status == StatusError {
				return
			}
		}
	}
}
