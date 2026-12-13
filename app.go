package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/httpdl"
	"github.com/vaakian/hayate/internal/search"
)

// Engine is what the interface needs of the engine; tests give a fake.
type Engine interface {
	Sample() engine.Snapshot
	Finished() []string
	AddMagnet(uri, dir string) (string, error)
	AddTorrentFile(path, dir string) (string, error)
	AddTorrentFileWith(path string, o engine.AddOptions) (string, error)
	AddTorrentURL(ctx context.Context, link, dir string) (string, error)
	AddURL(ctx context.Context, link string, o engine.AddOptions) (string, error)
	SetTaskOptions(id string, o engine.AddOptions)
	TaskOptions(id string) engine.AddOptions
	HTTPDetail(id string) (httpdl.Stats, bool)
	SetPaused(id string, paused bool)
	Remove(id string, deleteFiles bool) error
	SetFileWanted(id string, index int, wanted bool)
	Files(id string) []engine.FileInfo
	Peers(id string) []engine.PeerInfo
	Trackers(id string) []engine.TrackerInfo
	Settings() engine.Settings
	SetSettings(engine.Settings)
	Reprobe()
	HTTPClient(timeout time.Duration) *http.Client
}

// Sidebar choices besides the task filters.
const (
	pageAll         = "all"
	pageDownloading = "downloading"
	pageSeeding     = "seeding"
	pageDone        = "done"
	pagePaused      = "paused"
	pageSearch      = "search"
	pageNetwork     = "network"
)

// Detail tabs.
const (
	tabGeneral = iota
	tabPeers
	tabFiles
	tabTrackers
)

// entry is a task's place in the list: what decides which filters show
// it. It changes far less often than the task's speeds.
type entry struct {
	ID     string
	Name   string
	Status engine.Status
}

// netView is the engine's view of the network.
type netView struct {
	snap engine.Snapshot
}

func netEqual(a, b netView) bool {
	return a.snap.Decision.At.Equal(b.snap.Decision.At) && a.snap.Probing == b.snap.Probing &&
		a.snap.Ready == b.snap.Ready && a.snap.Port == b.snap.Port && a.snap.Err == b.snap.Err &&
		len(a.snap.History) == len(b.snap.History)
}

// counts are the sidebar's badges.
type counts struct{ all, downloading, seeding, done, paused int }

// app is the interface's state. Everything is read and written on the
// main thread but the engine, which is safe from any goroutine.
type app struct {
	eng Engine
	c   *ui.Context
	// bar is the room the window's controls take at the top; active
	// whether the window takes the keyboard.
	bar    ui.Reader[ui.TitleBar]
	active ui.Reader[bool]

	page     *ui.Signal[string]
	selected *ui.Signal[string]
	tab      *ui.Signal[int]
	query    *ui.Signal[string]
	entries  *ui.Signal[[]entry]
	stats    map[string]*ui.Signal[engine.TaskStats]
	down, up *ui.Signal[float64]
	net      *ui.Signal[netView]
	peers    *ui.Signal[[]engine.PeerInfo]
	files    *ui.Signal[[]engine.FileInfo]
	trackers *ui.Signal[[]engine.TrackerInfo]
	conn     *ui.Signal[httpdl.Stats]
	detailH  *ui.Signal[float32]

	adding   *ui.Signal[bool]
	addText  *ui.Signal[string]
	addOpts  *ui.Signal[bool] // the add dialog's options are open
	editing  *ui.Signal[bool] // the task options dialog
	editID   string
	removing *ui.Signal[bool]
	prefs    *ui.Signal[bool]

	searchQuery *ui.Signal[string]
	searching   *ui.Signal[bool]
	results     *ui.Signal[[]search.Result]
	searchErrs  *ui.Signal[[]search.SourceError]
	searchGen   int

	// want tells the sampler which task's details to fetch.
	wantMu sync.Mutex
	want   detailWant
	wake   chan struct{}

	// Hooks to the system, which tests replace.
	notify     func(title, body string)
	onTotals   func(down, up float64, active int)
	chooseFile func() []string
	chooseDir  func(current string) string
	reveal     func(path string)
	open       func(path string)
	openURL    func(url string)
}

type detailWant struct {
	id  string
	tab int
}

func newApp(eng Engine) *app {
	return &app{
		eng:         eng,
		page:        ui.NewSignal(pageAll),
		selected:    ui.NewSignal(""),
		tab:         ui.NewSignal(tabGeneral),
		query:       ui.NewSignal(""),
		entries:     ui.NewSignalFunc([]entry(nil), slices.Equal),
		stats:       map[string]*ui.Signal[engine.TaskStats]{},
		down:        ui.NewSignal(0.0),
		up:          ui.NewSignal(0.0),
		net:         ui.NewSignalFunc(netView{}, netEqual),
		peers:       ui.NewSignalFunc([]engine.PeerInfo(nil), nil),
		files:       ui.NewSignalFunc([]engine.FileInfo(nil), nil),
		trackers:    ui.NewSignalFunc([]engine.TrackerInfo(nil), nil),
		conn:        ui.NewSignalFunc(httpdl.Stats{}, nil),
		addOpts:     ui.NewSignal(false),
		editing:     ui.NewSignal(false),
		detailH:     ui.NewSignal(float32(260)),
		adding:      ui.NewSignal(false),
		addText:     ui.NewSignal(""),
		removing:    ui.NewSignal(false),
		prefs:       ui.NewSignal(false),
		searchQuery: ui.NewSignal(""),
		searching:   ui.NewSignal(false),
		results:     ui.NewSignalFunc([]search.Result(nil), nil),
		searchErrs:  ui.NewSignalFunc([]search.SourceError(nil), nil),
		wake:        make(chan struct{}, 1),
		notify:      func(string, string) {},
		onTotals:    func(float64, float64, int) {},
		chooseFile:  func() []string { return nil },
		chooseDir:   func(string) string { return "" },
		reveal:      func(string) {},
		open:        func(string) {},
		openURL:     func(string) {},
	}
}

// sample is one reading of the engine, taken off the main thread.
type sample struct {
	snap     engine.Snapshot
	finished []string
	want     detailWant
	peers    []engine.PeerInfo
	files    []engine.FileInfo
	trackers []engine.TrackerInfo
	conn     httpdl.Stats
}

// read takes a sample. It runs on the sampler's goroutine.
func (a *app) read() sample {
	a.wantMu.Lock()
	w := a.want
	a.wantMu.Unlock()
	sm := sample{snap: a.eng.Sample(), finished: a.eng.Finished(), want: w}
	if w.id != "" {
		switch {
		case httpdl.IsID(w.id):
			sm.conn, _ = a.eng.HTTPDetail(w.id)
		case w.tab == tabPeers:
			sm.peers = a.eng.Peers(w.id)
		case w.tab == tabFiles:
			sm.files = a.eng.Files(w.id)
		case w.tab == tabTrackers:
			sm.trackers = a.eng.Trackers(w.id)
		}
	}
	return sm
}

// startSampler reads the engine every second, and at once when the
// details asked for change, until the view goes.
func (a *app) startSampler() {
	c := a.c
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			sm := a.read()
			c.Post(func() { a.apply(sm) })
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-a.wake:
			}
		}
	}()
}

// refresh reads the engine and applies it at once (tests).
func (a *app) refresh() { a.apply(a.read()) }

// askDetails tells the sampler which details to fetch, and to fetch them
// now.
func (a *app) askDetails(id string, tab int) {
	a.wantMu.Lock()
	a.want = detailWant{id, tab}
	a.wantMu.Unlock()
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// apply shows a sample. It runs on the main thread.
func (a *app) apply(sm sample) {
	var es []entry
	var n int
	for _, ts := range sm.snap.Tasks {
		sig, ok := a.stats[ts.ID]
		if !ok {
			sig = ui.NewSignal(ts)
			a.stats[ts.ID] = sig
		} else {
			sig.Set(ts)
		}
		es = append(es, entry{ID: ts.ID, Name: ts.Name, Status: ts.Status})
		if active(ts.Status) {
			n++
		}
	}
	for id := range a.stats {
		if !slices.ContainsFunc(es, func(e entry) bool { return e.ID == id }) {
			delete(a.stats, id)
		}
	}
	a.entries.Set(es)
	if id := a.selected.Peek(); id != "" && a.stats[id] == nil {
		a.selected.Set("")
	}
	a.down.Set(sm.snap.Down)
	a.up.Set(sm.snap.Up)
	a.net.Set(netView{sm.snap})
	cur := detailWant{a.selected.Peek(), a.tab.Peek()}
	if sm.want == cur && cur.id != "" && httpdl.IsID(cur.id) {
		a.conn.Set(sm.conn)
	} else if sm.want == cur && cur.id != "" {
		switch cur.tab {
		case tabPeers:
			a.peers.Set(sm.peers)
		case tabFiles:
			a.files.Set(sm.files)
		case tabTrackers:
			a.trackers.Set(sm.trackers)
		}
	}
	for _, name := range sm.finished {
		a.finished(name)
	}
	a.onTotals(sm.snap.Down, sm.snap.Up, n)
}

// stat returns a task's live stats.
func (a *app) stat(id string) engine.TaskStats {
	if s := a.stats[id]; s != nil {
		return s.Get()
	}
	return engine.TaskStats{}
}

// active tells whether a task is getting data.
func active(st engine.Status) bool {
	switch st {
	case engine.StatusDownloading, engine.StatusMetadata, engine.StatusConnecting, engine.StatusVerifying:
		return true
	}
	return false
}

// matches tells whether a page shows a task.
func matches(page string, st engine.Status) bool {
	switch page {
	case pageDownloading:
		return active(st) || st == engine.StatusQueued
	case pageSeeding:
		return st == engine.StatusSeeding
	case pageDone:
		return st == engine.StatusDone || st == engine.StatusSeeding
	case pagePaused:
		return st == engine.StatusPaused || st == engine.StatusError
	}
	return true
}

// shown are the IDs of the tasks the page and the query show, newest
// first.
func (a *app) shown() []string {
	page := a.page.Get()
	q := strings.ToLower(strings.TrimSpace(a.query.Get()))
	es := a.entries.Get()
	var out []string
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		if matches(page, e.Status) && (q == "" || strings.Contains(strings.ToLower(e.Name), q)) {
			out = append(out, e.ID)
		}
	}
	return out
}

func (a *app) counts() counts {
	var c counts
	for _, e := range a.entries.Get() {
		c.all++
		for page, n := range map[string]*int{pageDownloading: &c.downloading, pageSeeding: &c.seeding, pageDone: &c.done, pagePaused: &c.paused} {
			if matches(page, e.Status) {
				*n++
			}
		}
	}
	return c
}
