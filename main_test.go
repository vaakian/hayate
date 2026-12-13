package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/control"
	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/httpdl"
	"github.com/vaakian/hayate/internal/netenv"
	"github.com/vaakian/hayate/internal/probe"
)

// fakeEngine plays the engine: tasks the tests set, and a record of what
// the interface asked.
type fakeEngine struct {
	mu       sync.Mutex
	snap     engine.Snapshot
	settings engine.Settings
	magnets  []string
	files    []string
	paused   map[string]bool
	removed  []string
	wanted   map[int]bool
	reprobes int
	urls     []string
	opts     []engine.AddOptions
	taskOpts map[string]engine.AddOptions
	detail   httpdl.Stats
}

func newFake() *fakeEngine {
	en0 := netenv.Path{Kind: netenv.PathBound, Iface: "en0", IfIndex: 11}
	env := netenv.Env{
		Physical: "en0", Gateway: netip.MustParseAddr("192.168.3.1"), Effective: "utun1024", VPN: netenv.VPNClash, IPv6: true,
		Ifaces: []netenv.Iface{
			{Name: "en0", IPv4: []netip.Addr{netip.MustParseAddr("192.168.3.3")}},
			{Name: "utun1024", Tunnel: true, IPv4: []netip.Addr{netip.MustParseAddr("198.18.0.1")}},
		},
	}
	res := []probe.Result{
		{Path: en0, Checks: []probe.Check{
			{Target: probe.Target{Kind: probe.UDPTracker, Addr: "tracker.opentrackr.org:1337"}, OK: true, RTT: 210 * time.Millisecond},
			{Target: probe.Target{Kind: probe.DHT, Addr: "dht.transmissionbt.com:6881"}, OK: true, RTT: 200 * time.Millisecond},
			{Target: probe.Target{Kind: probe.DHT, Addr: "router.bittorrent.com:6881"}, Err: "no answer"},
		}},
		{Path: netenv.Path{Kind: netenv.PathDefault}, Checks: []probe.Check{
			{Target: probe.Target{Kind: probe.UDPTracker, Addr: "tracker.opentrackr.org:1337"}, OK: true, RTT: 1200 * time.Millisecond},
		}},
	}
	d := probe.Decide(env, res, probe.Auto)
	return &fakeEngine{
		snap: engine.Snapshot{Ready: true, Port: 42424, Decision: d,
			History: []engine.RouteEvent{{At: d.At, Network: env.Summary(), Route: "peers direct via en0", Why: d.Why, Rebuilt: true}}},
		settings: engine.DefaultSettings("/tmp/dl"),
		paused:   map[string]bool{},
		wanted:   map[int]bool{},
		taskOpts: map[string]engine.AddOptions{},
	}
}

func (f *fakeEngine) set(tasks ...engine.TaskStats) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snap.Tasks = tasks
}

func (f *fakeEngine) Sample() engine.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap
}
func (f *fakeEngine) Finished() []string { return nil }
func (f *fakeEngine) AddMagnet(uri, dir string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.magnets = append(f.magnets, uri)
	return "id", nil
}
func (f *fakeEngine) AddTorrentFile(path, dir string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files = append(f.files, path)
	return "id", nil
}
func (f *fakeEngine) AddTorrentFileWith(path string, o engine.AddOptions) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files = append(f.files, path)
	f.opts = append(f.opts, o)
	return "id", nil
}
func (f *fakeEngine) AddTorrentURL(context.Context, string, string) (string, error) { return "id", nil }
func (f *fakeEngine) AddURL(_ context.Context, link string, o engine.AddOptions) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urls = append(f.urls, link)
	f.opts = append(f.opts, o)
	if strings.HasPrefix(link, "magnet:") {
		f.magnets = append(f.magnets, link)
	}
	return "h-1", nil
}
func (f *fakeEngine) SetTaskOptions(id string, o engine.AddOptions) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.taskOpts[id] = o
}
func (f *fakeEngine) TaskOptions(id string) engine.AddOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.taskOpts[id]
}
func (f *fakeEngine) HTTPDetail(id string) (httpdl.Stats, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.detail, f.detail.ID == id
}
func (f *fakeEngine) SetPaused(id string, p bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paused[id] = p
}
func (f *fakeEngine) Remove(id string, del bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return nil
}
func (f *fakeEngine) SetFileWanted(id string, i int, w bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wanted[i] = w
}
func (f *fakeEngine) Files(string) []engine.FileInfo {
	return []engine.FileInfo{{Index: 0, Path: "movie.mkv", Size: 2e9, Done: 1e9, Wanted: true}, {Index: 1, Path: "sample.txt", Size: 100, Wanted: true}}
}
func (f *fakeEngine) Peers(string) []engine.PeerInfo {
	return []engine.PeerInfo{{Addr: "1.2.3.4:6881", Client: "qBittorrent 5.1", Network: "utp", Source: "DHT", Down: 2e6}}
}
func (f *fakeEngine) Trackers(string) []engine.TrackerInfo {
	return []engine.TrackerInfo{{URL: "udp://tracker.opentrackr.org:1337/announce", OK: true, At: time.Unix(1e6, 0)}}
}
func (f *fakeEngine) Settings() engine.Settings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settings
}
func (f *fakeEngine) SetSettings(s engine.Settings) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings = s
}
func (f *fakeEngine) Reprobe() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reprobes++
}
func (f *fakeEngine) HTTPClient(time.Duration) *http.Client { return http.DefaultClient }

var (
	ubuntu = engine.TaskStats{ID: "aa", Name: "ubuntu-26.04-desktop-amd64.iso", Status: engine.StatusDownloading,
		Size: 6e9, Done: 3e9, Down: 52e6, Up: 1e6, Peers: 40, Known: 300, ETA: 58 * time.Second, Dir: "/tmp/dl"}
	debian = engine.TaskStats{ID: "bb", Name: "debian-13.8.0-amd64-netinst.iso", Status: engine.StatusSeeding,
		Size: 7e8, Done: 7e8, Up: 3e5, Peers: 2, Known: 20, Dir: "/tmp/dl"}
)

func setup(t *testing.T) (*app, *fakeEngine, *ui.Tester) {
	t.Helper()
	f := newFake()
	a := newApp(f)
	tt := ui.NewTester(a.view, 1080, 720)
	t.Cleanup(tt.Close)
	a.refresh()
	tt.Frame()
	return a, f, tt
}

func checkBindings(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read outside bindings: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Errorf("static effects: %v", st)
	}
}

func TestEmptyStateAndRoute(t *testing.T) {
	_, _, tt := setup(t)
	if !tt.HasText("No downloads yet") {
		t.Fatalf("no empty state: %q", tt.Texts())
	}
	if !tt.HasText("Direct via en0 · around Clash/mihomo · port 42424") {
		t.Fatalf("route line missing: %q", tt.Texts())
	}
	checkBindings(t, tt)
}

func TestTasksShowAndFilter(t *testing.T) {
	a, f, tt := setup(t)
	f.set(ubuntu, debian)
	a.refresh()
	tt.Frame()
	for _, want := range []string{ubuntu.Name, debian.Name, "50%", "Seeding", "3.00 GB of 6.00 GB · ↓ 52.0 MB/s  ↑ 1.0 MB/s · 40/300 peers · 58 s left"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %q", want, tt.Texts())
		}
	}
	if err := tt.Click("Downloading"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(ubuntu.Name) || tt.HasText(debian.Name) {
		t.Fatalf("downloading filter: %q", tt.Texts())
	}
	// Speeds follow the engine without rebuilding the list.
	u := ubuntu
	u.Down = 80e6
	f.set(u, debian)
	a.refresh()
	tt.Frame()
	if !tt.HasText("3.00 GB of 6.00 GB · ↓ 80.0 MB/s  ↑ 1.0 MB/s · 40/300 peers · 58 s left") {
		t.Fatalf("speed not updated: %q", tt.Texts())
	}
	checkBindings(t, tt)
}

func TestDetailTabs(t *testing.T) {
	a, f, tt := setup(t)
	f.set(ubuntu)
	a.refresh()
	tt.Frame()
	a.selected.Set("aa")
	tt.Frame()
	if !tt.HasText("Connection cap") {
		t.Fatalf("general tab: %q", tt.Texts())
	}
	tt.Click("Peers")
	a.refresh()
	tt.Frame()
	if !tt.HasText("1.2.3.4:6881") || !tt.HasText("qBittorrent 5.1") {
		t.Fatalf("peers tab: %q", tt.Texts())
	}
	tt.Click("Files")
	a.refresh()
	tt.Frame()
	if !tt.HasText("movie.mkv") {
		t.Fatalf("files tab: %q", tt.Texts())
	}
	tt.Click("Trackers")
	a.refresh()
	tt.Frame()
	if !tt.HasText("udp://tracker.opentrackr.org:1337/announce") {
		t.Fatalf("trackers tab: %q", tt.Texts())
	}
	checkBindings(t, tt)
}

func TestAddMagnet(t *testing.T) {
	a, f, tt := setup(t)
	a.openAdd()
	tt.Frame()
	a.addText.Set("magnet:?xt=urn:btih:" + strings.Repeat("ab", 20) + "\n\n/tmp/x.torrent")
	tt.Frame()
	if err := tt.Click("Download"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(f.magnets) != 1 || len(f.files) != 1 || a.adding.Peek() {
		t.Fatalf("magnets %v files %v open %v", f.magnets, f.files, a.adding.Peek())
	}
}

func TestAddWebLinkWithOptions(t *testing.T) {
	a, f, tt := setup(t)
	a.openAdd()
	tt.Frame()
	a.addText.Set("https://example.com/a.iso\nhayate://add?url=https%3A%2F%2Fexample.com%2Fb.zip")
	a.addOpts.Set(true)
	tt.Frame()
	if !tt.HasText("Connections") || !tt.HasText("Add paused (choose a torrent's files first)") {
		t.Fatal("options not shown")
	}
	tt.Click("Download")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := len(f.urls)
		f.mu.Unlock()
		if n == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.urls) != 2 || f.urls[1] != "https://example.com/b.zip" {
		t.Fatalf("urls %v", f.urls)
	}
	if f.opts[0].HTTP.Connections != 8 {
		t.Errorf("connections %d", f.opts[0].HTTP.Connections)
	}
}

var web = engine.TaskStats{ID: "h-1", Kind: engine.KindHTTP, Name: "big.iso", Status: engine.StatusDownloading,
	Size: 4 << 30, Done: 1 << 30, Down: 30e6, Peers: 8, Dir: "/tmp/dl", URL: "https://example.com/big.iso", Resumable: true}

func TestWebTaskRowAndDetail(t *testing.T) {
	a, f, tt := setup(t)
	f.set(web)
	f.detail = httpdl.Stats{ID: "h-1", Size: 4 << 30, Status: httpdl.StatusDownloading,
		Paths:    []httpdl.PathShare{{Path: "direct via en0", Conns: 6, Rate: 25e6, Bytes: 900 << 20}, {Path: "system route", Conns: 2, Rate: 5e6, Bytes: 124 << 20}},
		Segments: []httpdl.SegInfo{{Start: 0, Pos: 1 << 29, End: 2 << 30, Active: true}, {Start: 2 << 30, Pos: 5 << 29, End: 4 << 30, Active: true}}}
	a.refresh()
	tt.Frame()
	if !tt.HasText("8 connections") {
		t.Fatalf("row: %v", tt.Texts())
	}
	a.selected.Set("h-1")
	tt.Frame()
	if !tt.HasText("https://example.com/big.iso") {
		t.Fatal("no link in general tab")
	}
	tt.Click("Connections")
	tt.Frame()
	a.refresh()
	tt.Frame()
	for _, want := range []string{"2 segments, 2 downloading now", "direct via en0", "6 connections", "system route"} {
		if !tt.HasText(want) {
			t.Errorf("no %q", want)
		}
	}
}

func TestLinks(t *testing.T) {
	got := control.Links("  https://a/x \n\nhayate://add?url=magnet%3A%3Fxt%3Durn%3Abtih%3Aab&url=https%3A%2F%2Fb%2Fy\n/tmp/z.torrent")
	want := []string{"https://a/x", "magnet:?xt=urn:btih:ab", "https://b/y", "/tmp/z.torrent"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("%q", got)
	}
	if !isLink("https://a/b.zip\nmagnet:?xt=urn:btih:ab") || isLink("hello world") || isLink("https://a b") {
		t.Fatal("isLink")
	}
	h := parseHeaders("referer: https://a/\nCookie: k=v; x=y\nbad line\n")
	if h["Referer"] != "https://a/" || h["Cookie"] != "k=v; x=y" || len(h) != 2 {
		t.Fatalf("%v", h)
	}
}

func TestSegmentMapLarge(t *testing.T) {
	size := int64(1073741824)
	st := httpdl.Stats{Size: size, Segments: []httpdl.SegInfo{{Start: 0, Pos: size / 4, End: size / 2}, {Start: size / 2, Pos: size/2 + size/8, End: size, Active: true}}}
	m := segmentMap(st, 120)
	done := 0
	for _, c := range m {
		if c == cellDone {
			done++
		}
	}
	if done < 43 || done > 45 {
		t.Fatalf("%d cells done, want about 45: %v", done, m)
	}
}

func TestSegmentMap(t *testing.T) {
	st := httpdl.Stats{Size: 100, Segments: []httpdl.SegInfo{{Start: 0, Pos: 50, End: 50}, {Start: 50, Pos: 60, End: 100, Active: true}}}
	m := segmentMap(st, 10)
	if m[0] != cellDone || m[4] != cellDone || m[6] != cellActive || m[9] != cellEmpty {
		t.Fatalf("%v", m)
	}
}

func TestNetworkPageShowsDetails(t *testing.T) {
	a, f, tt := setup(t)
	a.page.Set(pageNetwork)
	tt.Frame()
	for _, want := range []string{"Chosen Route", "direct via en0", "Environment", "utun1024", "198.18.0.1",
		"Probe Results", "tracker.opentrackr.org:1337", "210 ms", "no answer", "Route History"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %q", want, tt.Texts())
		}
	}
	if err := tt.Click("Probe Again"); err != nil {
		t.Fatal(err)
	}
	if f.reprobes != 1 {
		t.Fatal("no reprobe")
	}
	checkBindings(t, tt)
}

func TestSearchNeedsASource(t *testing.T) {
	a, f, tt := setup(t)
	f.settings.Archive = false
	a.page.Set(pageSearch)
	tt.Frame()
	a.searchQuery.Set("debian")
	a.runSearch()
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("Turn on a search source in Settings") {
		t.Fatalf("no toast: %q", tt.Texts())
	}
}

func TestIndexersRoundTrip(t *testing.T) {
	text := "Jackett | http://127.0.0.1:9117/api | KEY\nhttp://prowlarr:9696/1/api\nnot a url"
	ixs := parseIndexers(text)
	if len(ixs) != 2 || ixs[0].APIKey != "KEY" || ixs[1].Name != "Torznab 2" {
		t.Fatalf("%+v", ixs)
	}
	if got := parseIndexers(formatIndexers(ixs)); len(got) != 2 || got[0] != ixs[0] || got[1] != ixs[1] {
		t.Fatalf("round trip %+v", got)
	}
}

func TestFormat(t *testing.T) {
	for in, want := range map[float64]string{0: "0 KB/s", 512: "1 KB/s", 52e6: "52.0 MB/s"} {
		if got := rate(in); got != want {
			t.Errorf("rate(%v) = %q", in, got)
		}
	}
	if got := pad(trayRate(1.3e6)); got != "\u20071.3M" {
		t.Errorf("tray %q", got)
	}
	if size(6e9) != "6.00 GB" {
		t.Error(size(6e9))
	}
}

func TestAgentSettings(t *testing.T) {
	a, f, tt := setup(t)
	a.prefs.Set(true)
	tt.Frame()
	for _, label := range []string{"CLI & AI", "Let agents delete downloaded files", "Save"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if !f.Settings().AgentsMayDelete {
		t.Fatal("the switch wasn't saved")
	}
	if got := claudeCommand("/Applications/My Apps/Hayate.app/Contents/MacOS/Hayate"); got !=
		"claude mcp add --scope user hayate -- '/Applications/My Apps/Hayate.app/Contents/MacOS/Hayate' mcp" {
		t.Errorf("command %s", got)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(mcpConfig("/x/Hayate")), &cfg); err != nil || cfg.MCPServers["hayate"].Command != "/x/Hayate" || cfg.MCPServers["hayate"].Args[0] != "mcp" {
		t.Errorf("config %+v %v", cfg, err)
	}
	if shellQuote("it's") != `'it'\''s'` || shellQuote("/plain/path") != "/plain/path" {
		t.Error("shellQuote")
	}
}
