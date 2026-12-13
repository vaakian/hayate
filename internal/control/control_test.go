package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaakian/hayate/internal/control/controltest"
	"github.com/vaakian/hayate/internal/engine"
)

// serve starts a server on a short socket path: macOS caps them at 104
// bytes, which test temporary folders pass.
func serve(t *testing.T, f *controltest.Fake) *Client {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hz")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	os.WriteFile(sock, []byte("stale"), 0o644) // a dead app's
	s, err := Serve(sock, f, "9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if fi, err := os.Stat(sock); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %v, %v", fi.Mode(), err)
	}
	return NewClient(sock)
}

func TestStatusAndList(t *testing.T) {
	c := serve(t, controltest.New())
	ctx := context.Background()
	st, err := c.Status(ctx)
	if err != nil || st.Version != "9.9.9" || st.Counts["seeding"] != 1 || !st.Network.Ready {
		t.Fatalf("status %+v %v", st, err)
	}
	ts, err := c.Tasks(ctx)
	if err != nil || len(ts) != 3 {
		t.Fatalf("tasks %+v %v", ts, err)
	}
	web := ts[2]
	if web.Kind != "web" || web.Path != "/tmp/dl/file.zip" || !web.Complete || web.Connections != 4 || web.Peers != 0 {
		t.Errorf("web task %+v", web)
	}
	if ts[0].Path != "/tmp/dl/ubuntu.iso" || ts[0].Progress != 0.5 || ts[0].Complete || ts[0].Peers != 7 {
		t.Errorf("torrent %+v", ts[0])
	}
	if !ts[1].Complete || ts[1].Progress != 1 {
		t.Errorf("seeding is complete: %+v", ts[1])
	}
	one, _ := c.Tasks(ctx, "abd456")
	if len(one) != 1 || one[0].Name != "debian" {
		t.Errorf("by id %+v", one)
	}
}

func TestPrefixes(t *testing.T) {
	c := serve(t, controltest.New())
	ctx := context.Background()
	d, err := c.Task(ctx, "ABC")
	if err != nil || d.ID != "abc123" {
		t.Fatalf("prefix: %+v %v", d, err)
	}
	if len(d.TopPeers) != 2 || d.TopPeers[0].Addr != "fast" {
		t.Errorf("peers fastest first: %+v", d.TopPeers)
	}
	if _, err := c.Task(ctx, "ab"); !NotFound(err) || !strings.Contains(err.Error(), "2 downloads") {
		t.Errorf("ambiguous: %v", err)
	}
	if _, err := c.Task(ctx, "zz"); !NotFound(err) {
		t.Errorf("missing: %v", err)
	}
}

func TestAdd(t *testing.T) {
	f := controltest.New()
	c := serve(t, f)
	ctx := context.Background()
	out, err := c.Add(ctx, AddRequest{
		Sources: []string{"https://a/x.iso\nhayate://add?url=https%3A%2F%2Fb%2Fy.zip", "magnet:exists", "bad thing"},
		Dir:     "/tmp/elsewhere", LimitKBps: 500, Connections: 4, Seeding: "forever", Headers: map[string]string{"Referer": "r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 4 || out[1].Source != "https://b/y.zip" || !out[2].Existing || out[2].ID != "abc123" || out[3].Error == "" {
		t.Fatalf("added %+v", out)
	}
	o := f.Opts[out[0].ID]
	if o.Dir != "/tmp/elsewhere" || o.LimitKBps != 500 || o.HTTP.Connections != 4 || *o.SeedRatio != -1 || o.HTTP.Header["Referer"] != "r" {
		t.Errorf("options %+v", o)
	}
	for _, req := range []AddRequest{
		{Sources: []string{"https://a"}, Dir: "relative"},
		{Sources: []string{"https://a", "https://b"}, Name: "one"},
		{Sources: []string{"https://a"}, Checksum: "nonsense"},
		{Sources: []string{"https://a"}, Seeding: "lots"},
		{Sources: []string{" "}},
	} {
		if _, err := c.Add(ctx, req); err == nil {
			t.Errorf("%+v accepted", req)
		}
	}
}

func TestPauseRemove(t *testing.T) {
	f := controltest.New()
	c := serve(t, f)
	ctx := context.Background()
	ids, err := c.Pause(ctx, "all")
	if err != nil || len(ids) != 3 || !f.PausedIDs["h-0011aabb"] {
		t.Fatalf("pause all %v %v", ids, err)
	}
	if ids, _ := c.Resume(ctx, "abc", "abc123"); len(ids) != 1 || f.PausedIDs["abc123"] {
		t.Errorf("resume %v", ids)
	}
	if _, err := c.Remove(ctx, true, "all"); err == nil {
		t.Error("removed all")
	}
	if _, err := c.Remove(ctx, true, "h-"); err != nil || !f.Removed["h-0011aabb"] {
		t.Errorf("remove: %v %v", err, f.Removed)
	}
}

func TestOptionsAndFiles(t *testing.T) {
	f := controltest.New()
	two := 2.0
	f.Opts["abc123"] = engine.AddOptions{Sequential: true, SeedRatio: &two, LimitKBps: 10}
	c := serve(t, f)
	ctx := context.Background()
	lim := 300
	d, err := c.SetOptions(ctx, "abc1", OptionsPatch{LimitKBps: &lim})
	if err != nil || d.Options.LimitKBps != 300 || !d.Options.Sequential || d.Options.Seeding != "2" {
		t.Fatalf("patch keeps the rest: %+v %v", d.Options, err)
	}
	none := "none"
	if d, _ = c.SetOptions(ctx, "abc1", OptionsPatch{Seeding: &none}); d.Options.Seeding != "none" {
		t.Errorf("seeding %q", d.Options.Seeding)
	}
	d, err = c.SetFiles(ctx, "abc123", FilesRequest{Only: []int{0, 2}})
	if err != nil || d.Files[0].Wanted != true || d.Files[1].Wanted || !d.Files[2].Wanted {
		t.Fatalf("only: %+v %v", d.Files, err)
	}
	d, _ = c.SetFiles(ctx, "abc123", FilesRequest{Want: []int{1}, Skip: []int{0}})
	if d.Files[0].Wanted || !d.Files[1].Wanted {
		t.Errorf("want/skip: %+v", d.Files)
	}
	if _, err := c.SetFiles(ctx, "abc123", FilesRequest{Skip: []int{9}}); err == nil {
		t.Error("index 9 accepted")
	}
	if _, err := c.SetFiles(ctx, "h-0011", FilesRequest{Skip: []int{0}}); err == nil {
		t.Error("web download has files")
	}
}

func TestSettings(t *testing.T) {
	f := controltest.New()
	c := serve(t, f)
	ctx := context.Background()
	st, err := c.Settings(ctx)
	if err != nil || st.Connections != 8 || len(st.Indexers) != 1 || st.Indexers[0] != "Jackett" {
		t.Fatalf("settings %+v %v", st, err)
	}
	down, mode := 2048, "direct"
	st, err = c.UpdateSettings(ctx, SettingsPatch{MaxDownKBps: &down, Mode: &mode})
	if err != nil || st.MaxDownKBps != 2048 || f.Config.Mode != "direct" || f.Config.Indexers[0].APIKey != "secret" {
		t.Fatalf("update %+v %v", st, err)
	}
	bad := "warp"
	if _, err := c.UpdateSettings(ctx, SettingsPatch{Mode: &bad}); err == nil {
		t.Error("mode warp accepted")
	}
	if f.Config.MaxDownKBps != 2048 {
		t.Error("a refused patch changed something")
	}
	if err := c.Reprobe(ctx); err != nil || f.Reprobes != 1 {
		t.Errorf("reprobe %v", err)
	}
}

func TestSearch(t *testing.T) {
	c := serve(t, controltest.New())
	res, err := c.Search(context.Background(), "linux", 1)
	if err != nil || len(res.Results) != 1 || res.Results[0].Link != "magnet:?xt=urn:btih:aa" || res.Failed[0].Error != "timeout" {
		t.Fatalf("search %+v %v", res, err)
	}
}

func TestNotRunning(t *testing.T) {
	c := NewClient("/tmp/hayate-nothing-here.sock")
	if _, err := c.Status(context.Background()); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("got %v", err)
	}
	if err := c.Wait(context.Background(), 300*time.Millisecond); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("wait: %v", err)
	}
}

func TestSeeding(t *testing.T) {
	for in, want := range map[string]string{"": "default", "none": "none", "forever": "forever", "1.5": "1.5", "-1": "forever"} {
		r, err := ParseSeeding(in)
		if err != nil || SeedingName(r) != want {
			t.Errorf("%q: %v %v", in, SeedingName(r), err)
		}
	}
	if _, err := ParseSeeding("-3"); err == nil {
		t.Error("-3 accepted")
	}
}
