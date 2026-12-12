package engine

import (
	"os"
	"testing"
	"time"

	"github.com/vaakian/hayate/internal/probe"
)

// TestLiveDownload downloads a real torrent on this Mac's network for a
// while through the probed route:
//
//	HAYATE_LIVE_TORRENT=/path/to/x.torrent [HAYATE_LIVE_MODE=system] go test -run LiveDownload -v ./internal/engine
func TestLiveDownload(t *testing.T) {
	src := os.Getenv("HAYATE_LIVE_TORRENT")
	if src == "" {
		t.Skip("set HAYATE_LIVE_TORRENT")
	}
	st := DefaultSettings(t.TempDir())
	if m := os.Getenv("HAYATE_LIVE_MODE"); m != "" {
		st.Mode = probe.Mode(m)
	}
	store, err := OpenStore(t.TempDir(), st)
	if err != nil {
		t.Fatal(err)
	}
	e := New(store, os.Stderr)
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	id, err := e.AddTorrentFile(src, "")
	if err != nil {
		t.Fatal(err)
	}
	var peak float64
	for i := range 45 {
		time.Sleep(time.Second)
		s := e.Sample()
		for _, ts := range s.Tasks {
			if ts.ID == id {
				peak = max(peak, ts.Down)
				if i%5 == 4 {
					t.Logf("%2ds %-11s %5.1f%% ↓%6.2f MB/s peers %d/%d seeds %d cap %d route %s",
						i+1, ts.Status, 100*ts.Progress(), ts.Down/1e6, ts.Peers, ts.Known, ts.Seeds, ts.Cap, s.Decision.Peer)
				}
			}
		}
	}
	t.Logf("peak ↓ %.2f MB/s", peak/1e6)
	for _, tr := range e.Trackers(id) {
		t.Logf("tracker %v %s %s", tr.OK, tr.URL, tr.Err)
	}
}
