// Package controltest has a fake engine for the control API's tests and
// its clients'.
package controltest

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/httpdl"
	"github.com/vaakian/hayate/internal/search"
)

// Fake is an engine with three downloads: a torrent downloading, one
// seeding and a finished web download.
type Fake struct {
	Mu        sync.Mutex
	TaskList  []engine.TaskStats
	Added     []string
	Opts      map[string]engine.AddOptions
	PausedIDs map[string]bool
	Removed   map[string]bool
	FileList  []engine.FileInfo
	Config    engine.Settings
	Reprobes  int
}

// New makes a Fake.
func New() *Fake {
	st := engine.DefaultSettings("/tmp/dl")
	st.Indexers = []engine.Indexer{{Name: "Jackett", URL: "http://x", APIKey: "secret"}}
	return &Fake{
		Opts: map[string]engine.AddOptions{}, PausedIDs: map[string]bool{}, Removed: map[string]bool{}, Config: st,
		TaskList: []engine.TaskStats{
			{ID: "abc123", Name: "ubuntu.iso", Dir: "/tmp/dl", Status: engine.StatusDownloading, Size: 100, Done: 50, Peers: 7},
			{ID: "abd456", Name: "debian", Dir: "/tmp/dl", Status: engine.StatusSeeding, Size: 10, Done: 10},
			{ID: "h-0011aabb", Name: "file.zip", Dir: "/tmp/dl", Kind: engine.KindHTTP, Status: engine.StatusDone, Size: 5, Done: 5, File: "/tmp/dl/file.zip", Peers: 4},
		},
		FileList: []engine.FileInfo{{Index: 0, Path: "a", Wanted: true}, {Index: 1, Path: "b", Wanted: true}, {Index: 2, Path: "c", Wanted: true}},
	}
}

func (f *Fake) Sample() engine.Snapshot {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	return engine.Snapshot{Tasks: append([]engine.TaskStats(nil), f.TaskList...), Down: 1000, Ready: true}
}
func (f *Fake) Add(_ context.Context, src string, o engine.AddOptions) (string, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	switch {
	case strings.Contains(src, "exists"):
		return "abc123", engine.ErrExists
	case strings.HasPrefix(src, "bad"):
		return "", errors.New("not a link")
	}
	f.Added = append(f.Added, src)
	id := "h-new" + string(rune('0'+len(f.Added)))
	f.Opts[id] = o
	return id, nil
}
func (f *Fake) SetPaused(id string, p bool) { f.Mu.Lock(); f.PausedIDs[id] = p; f.Mu.Unlock() }
func (f *Fake) Remove(id string, del bool) error {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Removed[id] = del
	return nil
}
func (f *Fake) SetTaskOptions(id string, o engine.AddOptions) {
	f.Mu.Lock()
	f.Opts[id] = o
	f.Mu.Unlock()
}
func (f *Fake) TaskOptions(id string) engine.AddOptions {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	return f.Opts[id]
}
func (f *Fake) SetFileWanted(id string, i int, w bool) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.FileList[i].Wanted = w
}
func (f *Fake) Files(id string) []engine.FileInfo {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	if strings.HasPrefix(id, "h-") {
		return nil
	}
	return append([]engine.FileInfo(nil), f.FileList...)
}
func (f *Fake) Peers(string) []engine.PeerInfo {
	return []engine.PeerInfo{{Addr: "slow", Down: 0.5}, {Addr: "fast", Down: 0.9}}
}
func (f *Fake) Trackers(string) []engine.TrackerInfo   { return nil }
func (f *Fake) HTTPDetail(string) (httpdl.Stats, bool) { return httpdl.Stats{}, false }
func (f *Fake) Settings() engine.Settings              { f.Mu.Lock(); defer f.Mu.Unlock(); return f.Config }
func (f *Fake) SetSettings(s engine.Settings)          { f.Mu.Lock(); f.Config = s; f.Mu.Unlock() }
func (f *Fake) Reprobe()                               { f.Mu.Lock(); f.Reprobes++; f.Mu.Unlock() }
func (f *Fake) Search(context.Context, string) search.Outcome {
	return search.Outcome{
		Results: []search.Result{{Title: "one", Magnet: "magnet:?xt=urn:btih:aa", Seeders: 3}, {Title: "two", TorrentURL: "https://x/t.torrent"}},
		Failed:  []search.SourceError{{Source: "Jackett", Err: errors.New("timeout")}},
	}
}
