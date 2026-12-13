// Package engine runs the torrents: one anacrolix client on the route the
// probe chose, rebuilt when the network changes, with the speed tuner and
// the slow-peer culler on top.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/sys/unix"

	"golang.org/x/time/rate"

	"github.com/vaakian/hayate/internal/httpdl"
	"github.com/vaakian/hayate/internal/netenv"
	"github.com/vaakian/hayate/internal/probe"
)

// Status is where a task is.
type Status string

const (
	StatusQueued      Status = "queued" // waiting for the engine to start
	StatusMetadata    Status = "metadata"
	StatusDownloading Status = "downloading"
	StatusSeeding     Status = "seeding"
	StatusDone        Status = "done"
	StatusPaused      Status = "paused"
	StatusError       Status = "error"
	StatusConnecting  Status = "connecting" // a web download finding its server
	StatusVerifying   Status = "verifying"  // checking a finished file's checksum
)

// TaskStats is a task as the UI shows it.
type TaskStats struct {
	ID       string
	Name     string
	Dir      string
	Status   Status
	Size     int64 // bytes wanted (0 before metadata)
	Done     int64
	Down, Up float64 // bytes/s
	Uploaded int64
	Peers    int // connected
	Seeds    int // connected peers with everything
	Known    int // peers known in all
	Cap      int // the tuner's connection cap
	ETA      time.Duration
	AddedAt  time.Time
	Err      string

	// Kind is KindHTTP for a web download, whose Peers are connections.
	Kind      string
	URL       string
	Resumable bool
	Verified  bool
	File      string
}

// Progress is the share done, 0 to 1.
func (t TaskStats) Progress() float64 {
	if t.Size <= 0 {
		return 0
	}
	return float64(t.Done) / float64(t.Size)
}

// Snapshot is everything at one moment.
type Snapshot struct {
	Tasks    []TaskStats
	Down, Up float64
	Port     int
	Decision probe.Decision
	Probing  bool
	Ready    bool
	Err      string
	// History lists the routes taken, newest first.
	History []RouteEvent
}

// RouteEvent is a route the engine moved to, and why.
type RouteEvent struct {
	At      time.Time
	Network string // the environment, in a line
	Route   string // peer and tracker paths
	Why     string
	Rebuilt bool // the client was restarted on it
}

// PeerInfo is a connected peer.
type PeerInfo struct {
	Addr     string
	Client   string
	Network  string // tcp4, utp, …
	Source   string
	Down, Up float64
	Progress float64
}

// FileInfo is a file of a task.
type FileInfo struct {
	Index  int
	Path   string
	Size   int64
	Done   int64
	Wanted bool
}

// TrackerInfo is the last word of a tracker.
type TrackerInfo struct {
	URL string
	OK  bool
	Err string
	At  time.Time
}

type task struct {
	rec      TaskRecord
	t        *torrent.Torrent // nil until the client has it
	down, up Meter
	tuner    Tuner
	seen     map[string]time.Time // peers by address, when first seen
	// sessionDown, sessionUp are the byte counts of the current client.
	sessionDown, sessionUp int64
	err                    string
	trackers               map[string]TrackerInfo
	limit                  *rate.Limiter // the task's own
}

func (k *task) totalUp() int64   { return k.rec.Uploaded + k.sessionUp }
func (k *task) totalDown() int64 { return k.rec.Downloaded + k.sessionDown }

// Engine owns the client and the tasks. Its methods are safe for
// concurrent use; none runs long on the caller's thread except Close.
type Engine struct {
	store  *Store
	det    *netenv.Detector
	prober *probe.Prober
	log    *slog.Logger
	logw   io.Writer

	ctx    context.Context
	cancel context.CancelFunc
	nudge  chan struct{}

	mu        sync.Mutex
	cl        *torrent.Client
	listeners []net.Listener
	decision  probe.Decision
	envFP     string
	probing   bool
	tasks     map[string]*task
	order     []string
	storages  map[string]storage.ClientImpl
	pc        storage.PieceCompletion
	trackers  []string
	udpLits   []string // UDP trackers with IP hosts, behind fake-IP DNS
	lastErr   string
	sampledAt time.Time
	done      []string // tasks that finished since the last Finished call
	history   []RouteEvent

	// The last measurement, which Sample hands out while it's fresh.
	sampleMu sync.Mutex
	last     *Snapshot
	lastAt   time.Time
	dirty    atomic.Bool // a task was added, removed or changed since

	hd                 *httpdl.Downloader
	downLimit, upLimit *rate.Limiter // shared by everything, changed in place

	// fixed, when set, is used instead of detecting and probing (tests).
	fixed *probe.Decision
	// tweak changes each client's configuration (tests).
	tweak func(*torrent.ClientConfig)
}

// New makes an engine on the store. Start runs it.
func New(store *Store, logw io.Writer) *Engine {
	if logw == nil {
		logw = io.Discard
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		store:    store,
		det:      netenv.NewDetector(),
		prober:   probe.New(),
		log:      quietLogger(logw),
		logw:     logw,
		ctx:      ctx,
		cancel:   cancel,
		nudge:    make(chan struct{}, 1),
		tasks:    map[string]*task{},
		storages: map[string]storage.ClientImpl{},
		trackers: builtinTrackers,
	}
	st := store.Get().Settings
	e.downLimit, e.upLimit = limiter(st.MaxDownKBps), limiter(st.MaxUpKBps)
	e.newDownloader()
	for _, r := range store.Get().Tasks {
		if r.Kind == KindHTTP {
			continue
		}
		e.tasks[r.ID] = &task{rec: r, seen: map[string]time.Time{}, trackers: map[string]TrackerInfo{}}
		e.order = append(e.order, r.ID)
	}
	return e
}

// Start detects the network, probes it, starts the client and keeps
// watching. It returns at once.
func (e *Engine) Start() error {
	pc, err := storage.NewDefaultPieceCompletionForDir(e.store.Dir())
	if err != nil {
		return fmt.Errorf("piece completion: %w", err)
	}
	e.pc = pc
	if e.store.Get().Settings.ListenPort == 0 {
		port := 20000 + rand.IntN(40000)
		e.store.Update(func(s *State) { s.Settings.ListenPort = port })
	}
	go e.run()
	return nil
}

// Nudge asks the engine to look at the network again now, as when the
// system says it changed.
func (e *Engine) Nudge() {
	select {
	case e.nudge <- struct{}{}:
	default:
	}
}

// Reprobe probes again and applies the result even on the same network.
func (e *Engine) Reprobe() {
	e.mu.Lock()
	e.envFP = ""
	e.mu.Unlock()
	e.Nudge()
}

func (e *Engine) run() {
	go func() {
		if l := loadTrackers(e.ctx, e.store.Dir(), netenv.Path{Kind: netenv.PathDefault}); len(l) > 0 {
			e.mu.Lock()
			e.trackers = l
			e.mu.Unlock()
		}
	}()
	e.check()
	watch := time.NewTicker(5 * time.Second)
	tune := time.NewTicker(10 * time.Second)
	reprobe := time.NewTicker(30 * time.Minute)
	// Measure even when no window does: finishing and seed ratios act on
	// measurements.
	sample := time.NewTicker(time.Second)
	defer sample.Stop()
	defer watch.Stop()
	defer tune.Stop()
	defer reprobe.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-e.nudge:
			e.check()
		case <-watch.C:
			e.check()
		case <-reprobe.C:
			e.Reprobe()
		case <-tune.C:
			e.tune()
		case <-sample.C:
			e.Sample()
		}
	}
}

// check detects the network and, when it changed, probes it and moves
// the client to the new route.
func (e *Engine) check() {
	if e.fixed != nil {
		e.mu.Lock()
		started := e.cl != nil
		e.decision = *e.fixed
		e.mu.Unlock()
		if !started {
			if err := e.rebuild(*e.fixed); err != nil {
				e.setErr(err.Error())
			}
		}
		return
	}
	env, err := e.det.Detect(e.ctx)
	if err != nil {
		e.setErr("network: " + err.Error())
		return
	}
	e.mu.Lock()
	same := env.Fingerprint() == e.envFP && e.cl != nil
	e.mu.Unlock()
	if same {
		return
	}
	e.mu.Lock()
	e.probing = true
	e.mu.Unlock()
	fmt.Fprintf(e.logw, "%s network: %s\n", time.Now().Format(time.RFC3339), env.Summary())
	results := e.prober.Run(e.ctx, env.Candidates())
	d := probe.Decide(env, results, e.store.Get().Settings.Mode)
	fmt.Fprintf(e.logw, "%s route: peer=%s tracker=%s utp=%v ipv6=%v upnp=%v: %s\n",
		time.Now().Format(time.RFC3339), d.Peer, d.Tracker, d.UTP, d.IPv6, d.PortForward, d.Why)

	e.mu.Lock()
	e.probing = false
	e.envFP = env.Fingerprint()
	rebuild := e.cl == nil || d.Key() != e.decision.Key()
	e.decision = d
	ev := RouteEvent{At: d.At, Network: env.Summary(), Route: "peers " + d.Peer.String() + ", trackers " + d.Tracker.String(), Why: d.Why, Rebuilt: rebuild}
	e.history = append([]RouteEvent{ev}, e.history[:min(len(e.history), 49)]...)
	e.mu.Unlock()
	if rebuild {
		if err := e.rebuild(d); err != nil {
			e.setErr(err.Error())
		}
	}
}

func (e *Engine) setErr(s string) {
	e.mu.Lock()
	e.lastErr = s
	e.mu.Unlock()
	fmt.Fprintf(e.logw, "%s error: %s\n", time.Now().Format(time.RFC3339), s)
}

// rebuild closes the client and starts one on d, adding the tasks again.
// Piece completion is kept on disk, so nothing is checked anew.
func (e *Engine) rebuild(d probe.Decision) error {
	st := e.store.Get().Settings
	var lits []string
	if d.Env.FakeIP && d.Tracker.Kind == netenv.PathBound {
		e.mu.Lock()
		trs := slices.Clone(e.trackers)
		e.mu.Unlock()
		lits = literalUDPTrackers(e.ctx, d.Tracker, trs)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cl != nil {
		for _, k := range e.tasks {
			if k.t != nil {
				s := k.t.Stats()
				k.rec.Uploaded += s.BytesWrittenData.Int64()
				k.rec.Downloaded += s.BytesReadUsefulData.Int64()
				k.sessionUp, k.sessionDown = 0, 0
				k.t = nil
				e.saveCounts(k)
			}
		}
		for _, l := range e.listeners {
			l.Close()
		}
		e.listeners = nil
		e.cl.Close()
		e.cl = nil
	}
	e.udpLits = lits

	newConfig := func(port int) *torrent.ClientConfig {
		cfg := BuildConfig(st, d, e.store.Dir(), e.log)
		cfg.ListenPort = port
		cfg.DefaultStorage = e.storageFor(st.DownloadDir)
		cfg.Callbacks.StatusUpdated = append(cfg.Callbacks.StatusUpdated, e.onStatus)
		cfg.DownloadRateLimiter, cfg.UploadRateLimiter = e.downLimit, e.upLimit
		if e.tweak != nil {
			e.tweak(cfg)
		}
		return cfg
	}
	cfg := newConfig(st.ListenPort)
	cl, err := torrent.NewClient(cfg)
	if err != nil && st.ListenPort != 0 {
		// The port may be taken: take any.
		cfg = newConfig(0)
		cl, err = torrent.NewClient(cfg)
	}
	if err != nil {
		return fmt.Errorf("start client: %w", err)
	}
	e.cl = cl
	e.lastErr = ""

	// TCP on the peer path, on the port the UDP socket took.
	port := cfg.ListenPort
	if p := udpPort(cl); p != 0 {
		port = p
	}
	nets := []string{"tcp4"}
	if d.IPv6 {
		nets = append(nets, "tcp6")
	}
	for _, n := range nets {
		l, err := d.Peer.Listen(n, fmt.Sprintf(":%d", port))
		if err != nil {
			l, err = d.Peer.Listen(n, ":0")
		}
		if err != nil {
			fmt.Fprintf(e.logw, "listen %s: %v\n", n, err)
			continue
		}
		e.listeners = append(e.listeners, l)
		cl.AddListener(l)
		cl.AddDialer(torrent.NetworkDialer{Network: n, Dialer: pathDialer{d.Peer}})
	}

	for _, id := range e.order {
		e.attach(e.tasks[id])
	}
	return nil
}

// udpPort finds the port of the client's UDP socket (uTP and DHT).
func udpPort(cl *torrent.Client) int {
	for _, s := range cl.DhtServers() {
		if a, ok := s.Addr().(*net.UDPAddr); ok {
			return a.Port
		}
	}
	return cl.LocalPort()
}

func (e *Engine) onStatus(ev torrent.StatusUpdatedEvent) {
	if ev.Url == "" || ev.InfoHash == "" {
		return
	}
	ok := ev.Event == torrent.TrackerAnnounceSuccessful || ev.Event == torrent.TrackerConnected
	bad := ev.Event == torrent.TrackerAnnounceError || ev.Event == torrent.TrackerDisconnected
	if !ok && !bad {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	k := e.tasks[strings.ToLower(ev.InfoHash)]
	if k == nil {
		return
	}
	ti := TrackerInfo{URL: ev.Url, OK: ok, At: time.Now()}
	if ev.Error != nil {
		ti.Err = ev.Error.Error()
	}
	k.trackers[ev.Url] = ti
}

// storageFor returns the storage writing under dir. Memory-mapped files
// are fast on the internal disk; on external and network volumes, where a
// vanished or full disk would kill the app through a mapping, files are
// written plainly.
func (e *Engine) storageFor(dir string) storage.ClientImpl {
	if s, ok := e.storages[dir]; ok {
		return s
	}
	s := storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir:   dir,
		PieceCompletion: e.pc,
		DisableMmap:     strings.HasPrefix(dir, "/Volumes/"),
	})
	e.storages[dir] = noClose{s}
	return e.storages[dir]
}

// noClose hides a storage's Close from the client, which closes its
// default storage: the piece completion it would close is shared.
type noClose struct{ storage.ClientImpl }

// attach adds a task to the client. Call with e.mu held.
func (e *Engine) attach(k *task) {
	if e.cl == nil || k.t != nil {
		return
	}
	var spec *torrent.TorrentSpec
	var err error
	private := false
	if mi, ferr := metainfo.LoadFromFile(e.store.TorrentPath(k.rec.ID)); ferr == nil {
		spec, err = torrent.TorrentSpecFromMetaInfoErr(mi)
		if info, ierr := mi.UnmarshalInfo(); ierr == nil && info.Private != nil && *info.Private {
			private = true
		}
	} else if k.rec.Magnet != "" {
		spec, err = torrent.TorrentSpecFromMagnetUri(k.rec.Magnet)
	} else {
		err = errors.New("no metainfo or magnet link")
	}
	if err != nil {
		k.err = err.Error()
		return
	}
	spec.Storage = e.storageFor(k.rec.Dir)
	spec.DisallowDataDownload = k.rec.Paused
	spec.DisallowDataUpload = k.rec.Paused
	t, _, err := e.cl.AddTorrentSpec(spec)
	if err != nil {
		k.err = err.Error()
		return
	}
	k.t, k.err = t, ""
	e.applyTaskLimits(k)
	k.tuner = Tuner{}
	lim := LimitsFor(e.decision)
	k.tuner.Cap = lim.Conns
	if k.rec.Paused {
		t.SetMaxEstablishedConns(0)
	} else {
		t.SetMaxEstablishedConns(lim.Conns)
	}
	if e.store.Get().Settings.ExtraTrackers && !private {
		t.AddTrackers([][]string{e.trackers})
		if len(e.udpLits) > 0 {
			t.AddTrackers([][]string{e.udpLits})
		}
	}
	go e.whenInfo(k, t)
}

// whenInfo saves the metainfo of a magnet once peers sent it, and applies
// the file choices.
func (e *Engine) whenInfo(k *task, t *torrent.Torrent) {
	select {
	case <-t.GotInfo():
	case <-t.Closed():
		return
	case <-e.ctx.Done():
		return
	}
	path := e.store.TorrentPath(k.rec.ID)
	if _, err := os.Stat(path); err != nil {
		mi := t.Metainfo()
		if f, err := os.Create(path + ".tmp"); err == nil {
			werr := mi.Write(f)
			f.Close()
			if werr == nil {
				os.Rename(path+".tmp", path)
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if k.t != t {
		return
	}
	k.rec.Name = t.Name()
	e.store.Task(k.rec.ID, func(r *TaskRecord) { r.Name = k.rec.Name })
	e.applyFiles(k)
}

// applyFiles sets the files' priorities from the task's choices. Call
// with e.mu held.
func (e *Engine) applyFiles(k *task) {
	if k.t == nil || k.t.Info() == nil {
		return
	}
	for i, f := range k.t.Files() {
		if slices.Contains(k.rec.Skip, i) {
			f.SetPriority(torrent.PiecePriorityNone)
		} else {
			f.SetPriority(torrent.PiecePriorityNormal)
		}
	}
}

// AddMagnet adds a magnet link and saves into dir (the default folder when
// empty). It returns the task's ID.
func (e *Engine) AddMagnet(uri, dir string) (string, error) {
	return e.AddMagnetWith(uri, AddOptions{Dir: dir})
}

// AddMagnetWith adds a magnet link with the user's choices.
func (e *Engine) AddMagnetWith(uri string, o AddOptions) (string, error) {
	spec, err := torrent.TorrentSpecFromMagnetUri(strings.TrimSpace(uri))
	if err != nil {
		return "", fmt.Errorf("not a magnet link: %w", err)
	}
	return e.add(spec.InfoHash.HexString(), spec.DisplayName, strings.TrimSpace(uri), o)
}

// AddTorrentFile adds a .torrent file.
func (e *Engine) AddTorrentFile(path, dir string) (string, error) {
	return e.AddTorrentFileWith(path, AddOptions{Dir: dir})
}

// AddTorrentFileWith adds a .torrent file with the user's choices.
func (e *Engine) AddTorrentFileWith(path string, o AddOptions) (string, error) {
	mi, err := metainfo.LoadFromFile(path)
	if err != nil {
		return "", fmt.Errorf("not a torrent file: %w", err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return "", fmt.Errorf("not a torrent file: %w", err)
	}
	id := mi.HashInfoBytes().HexString()
	dst := e.store.TorrentPath(id)
	if _, err := os.Stat(dst); err != nil {
		f, err := os.Create(dst)
		if err != nil {
			return "", err
		}
		werr := mi.Write(f)
		f.Close()
		if werr != nil {
			return "", werr
		}
	}
	return e.add(id, info.BestName(), "", o)
}

// HTTPClient makes a client on the route trackers take, falling back to
// the system route where the direct path fails: search sources and
// torrent files may be blocked directly but reachable through a VPN.
func (e *Engine) HTTPClient(timeout time.Duration) *http.Client {
	e.mu.Lock()
	d := e.decision
	e.mu.Unlock()
	dial := d.Tracker.DialContext
	if d.Tracker.Kind == netenv.PathBound {
		dial = fallbackDial(d.Tracker, netenv.Path{Kind: netenv.PathDefault})
	}
	tr := &http.Transport{DialContext: dial, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second}
	return &http.Client{Transport: tr, Timeout: timeout}
}

// AddTorrentURL downloads a .torrent file (or follows a redirect to a
// magnet link) and adds it.
func (e *Engine) AddTorrentURL(ctx context.Context, link, dir string) (string, error) {
	return e.addTorrentURL(ctx, link, AddOptions{Dir: dir})
}

func (e *Engine) addTorrentURL(ctx context.Context, link string, o AddOptions) (string, error) {
	hc := e.HTTPClient(30 * time.Second)
	magnet := ""
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme == "magnet" {
			magnet = req.URL.String()
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	resp, err := hc.Do(req)
	if magnet != "" {
		if resp != nil {
			resp.Body.Close()
		}
		return e.AddMagnetWith(magnet, o)
	}
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.CreateTemp("", "hayate-*.torrent")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, io.LimitReader(resp.Body, 64<<20))
	f.Close()
	if err != nil {
		return "", err
	}
	return e.AddTorrentFileWith(f.Name(), o)
}

// ErrExists is returned for a torrent the engine has already.
var ErrExists = errors.New("already added")

// add adds a torrent with the user's choices, which an existing one
// keeps its own of.
func (e *Engine) add(id, name, magnet string, o AddOptions) (string, error) {
	defer e.changed()
	dir := o.Dir
	if dir == "" {
		dir = e.store.Get().Settings.DownloadDir
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.tasks[id]; ok {
		return id, ErrExists
	}
	if name == "" {
		name = id
	}
	rec := TaskRecord{ID: id, Name: name, Magnet: magnet, Dir: dir, AddedAt: time.Now(),
		Paused: o.Paused, Sequential: o.Sequential, LimitKBps: o.LimitKBps, SeedRatio: o.SeedRatio}
	k := &task{rec: rec, seen: map[string]time.Time{}, trackers: map[string]TrackerInfo{}}
	e.tasks[id] = k
	e.order = append(e.order, id)
	e.store.Update(func(s *State) { s.Tasks = append(s.Tasks, rec) })
	e.attach(k)
	return id, nil
}

// SetPaused pauses or resumes a task.
func (e *Engine) SetPaused(id string, paused bool) {
	defer e.changed()
	if httpdl.IsID(id) {
		e.hd.SetPaused(id, paused)
		e.store.Task(id, func(r *TaskRecord) { r.Paused = paused })
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	k := e.tasks[id]
	if k == nil {
		return
	}
	k.rec.Paused = paused
	if paused {
		k.rec.DoneAt = time.Time{}
	}
	e.store.Task(id, func(r *TaskRecord) { r.Paused = paused })
	if k.t == nil {
		return
	}
	if paused {
		k.t.DisallowDataDownload()
		k.t.DisallowDataUpload()
		k.t.SetMaxEstablishedConns(0)
	} else {
		k.t.AllowDataDownload()
		k.t.AllowDataUpload()
		k.t.SetMaxEstablishedConns(max(k.tuner.Cap, LimitsFor(e.decision).Conns))
	}
}

// Remove drops a task, and its files when deleteFiles.
func (e *Engine) Remove(id string, deleteFiles bool) error {
	defer e.changed()
	if httpdl.IsID(id) {
		e.removeHTTP(id, deleteFiles)
		return nil
	}
	e.mu.Lock()
	k := e.tasks[id]
	if k == nil {
		e.mu.Unlock()
		return nil
	}
	delete(e.tasks, id)
	e.order = slices.DeleteFunc(e.order, func(s string) bool { return s == id })
	t := k.t
	k.t = nil
	e.mu.Unlock()

	var top string
	if t != nil {
		if info := t.Info(); info != nil {
			top = info.BestName()
		}
		t.Drop()
	}
	e.store.Update(func(s *State) {
		s.Tasks = slices.DeleteFunc(s.Tasks, func(r TaskRecord) bool { return r.ID == id })
	})
	os.Remove(e.store.TorrentPath(id))
	if deleteFiles && top != "" {
		return removeUnder(k.rec.Dir, top)
	}
	return nil
}

// removeUnder deletes dir/name, refusing names that leave dir.
func removeUnder(dir, name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return fmt.Errorf("refusing to delete %q", name)
	}
	p := filepath.Join(dir, name)
	if filepath.Dir(p) != filepath.Clean(dir) {
		return fmt.Errorf("refusing to delete %q", p)
	}
	return os.RemoveAll(p)
}

// SetFileWanted chooses whether to download a file.
func (e *Engine) SetFileWanted(id string, index int, wanted bool) {
	defer e.changed()
	e.mu.Lock()
	defer e.mu.Unlock()
	k := e.tasks[id]
	if k == nil {
		return
	}
	k.rec.Skip = slices.DeleteFunc(k.rec.Skip, func(i int) bool { return i == index })
	if !wanted {
		k.rec.Skip = append(k.rec.Skip, index)
		slices.Sort(k.rec.Skip)
	}
	skip := slices.Clone(k.rec.Skip)
	e.store.Task(id, func(r *TaskRecord) { r.Skip = skip; r.DoneAt = time.Time{} })
	k.rec.DoneAt = time.Time{}
	e.applyFiles(k)
}

// Files lists the files of a task (none before metadata).
func (e *Engine) Files(id string) []FileInfo {
	e.mu.Lock()
	k := e.tasks[id]
	var t *torrent.Torrent
	var skip []int
	if k != nil {
		t, skip = k.t, slices.Clone(k.rec.Skip)
	}
	e.mu.Unlock()
	if t == nil || t.Info() == nil {
		return nil
	}
	files := t.Files()
	out := make([]FileInfo, len(files))
	for i, f := range files {
		out[i] = FileInfo{Index: i, Path: f.DisplayPath(), Size: f.Length(), Done: f.BytesCompleted(), Wanted: !slices.Contains(skip, i)}
	}
	return out
}

// Peers lists the connected peers of a task, fastest first.
func (e *Engine) Peers(id string) []PeerInfo {
	e.mu.Lock()
	var t *torrent.Torrent
	if k := e.tasks[id]; k != nil {
		t = k.t
	}
	e.mu.Unlock()
	if t == nil {
		return nil
	}
	n := 0
	if t.Info() != nil {
		n = t.NumPieces()
	}
	var out []PeerInfo
	for _, pc := range t.PeerConns() {
		s := pc.Stats()
		pi := PeerInfo{Network: pc.Network, Source: sourceName(pc.Discovery), Down: s.DownloadRate, Up: s.LastWriteUploadRate}
		if pc.RemoteAddr != nil {
			pi.Addr = pc.RemoteAddr.String()
		}
		if v, ok := pc.PeerClientName.Load().(string); ok {
			pi.Client = v
		}
		if n > 0 {
			pi.Progress = float64(s.RemotePieceCount) / float64(n)
		}
		out = append(out, pi)
	}
	slices.SortFunc(out, func(a, b PeerInfo) int {
		switch {
		case a.Down > b.Down:
			return -1
		case a.Down < b.Down:
			return 1
		}
		return strings.Compare(a.Addr, b.Addr)
	})
	return out
}

func sourceName(s torrent.PeerSource) string {
	switch s {
	case torrent.PeerSourceTracker:
		return "Tracker"
	case torrent.PeerSourceIncoming:
		return "Incoming"
	case torrent.PeerSourceDhtGetPeers, torrent.PeerSourceDhtAnnouncePeer:
		return "DHT"
	case torrent.PeerSourcePex:
		return "PEX"
	case torrent.PeerSourceLPD:
		return "LAN"
	case torrent.PeerSourceUtHolepunch:
		return "Holepunch"
	case torrent.PeerSourceDirect:
		return "Magnet"
	}
	return string(s)
}

// Trackers lists the trackers of a task that have answered or failed.
func (e *Engine) Trackers(id string) []TrackerInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	k := e.tasks[id]
	if k == nil {
		return nil
	}
	out := make([]TrackerInfo, 0, len(k.trackers))
	for _, t := range k.trackers {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b TrackerInfo) int {
		if a.OK != b.OK {
			if a.OK {
				return -1
			}
			return 1
		}
		return strings.Compare(a.URL, b.URL)
	})
	return out
}

// finish queues a finished task's name for Finished, keeping the last
// few when nobody asks. Call with e.mu held.
func (e *Engine) finish(name string) {
	e.done = append(e.done, name)
	if n := len(e.done); n > 20 {
		e.done = slices.Clone(e.done[n-20:])
	}
}

// Finished returns the names of tasks that finished since the last call.
func (e *Engine) Finished() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := e.done
	e.done = nil
	return d
}

// Sample is every task now. Any goroutine may call it: it measures at
// most twice a second, sooner after a change, and otherwise hands out the
// last measurement.
func (e *Engine) Sample() Snapshot {
	e.sampleMu.Lock()
	defer e.sampleMu.Unlock()
	if e.last == nil || time.Since(e.lastAt) >= 500*time.Millisecond || e.dirty.Swap(false) {
		snap := e.measure()
		e.last, e.lastAt = &snap, time.Now()
	}
	snap := *e.last
	snap.Tasks = slices.Clone(snap.Tasks)
	snap.History = slices.Clone(snap.History)
	return snap
}

// changed makes the next Sample measure.
func (e *Engine) changed() { e.dirty.Store(true) }

// measure measures every task now.
func (e *Engine) measure() Snapshot {
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.store.Get().Settings
	snap := Snapshot{Decision: e.decision, Probing: e.probing, Ready: e.cl != nil, Err: e.lastErr, History: slices.Clone(e.history)}
	if e.cl != nil {
		snap.Port = udpPort(e.cl)
	}
	for _, id := range e.order {
		k := e.tasks[id]
		ts := TaskStats{ID: id, Name: k.rec.Name, Dir: k.rec.Dir, AddedAt: k.rec.AddedAt, Err: k.err, Cap: k.tuner.Cap}
		t := k.t
		switch {
		case k.err != "":
			ts.Status = StatusError
		case t == nil:
			ts.Status = StatusQueued
		}
		if t != nil {
			s := t.Stats()
			k.sessionDown = s.BytesReadUsefulData.Int64()
			k.sessionUp = s.BytesWrittenData.Int64()
			ts.Down = k.down.Add(k.totalDown(), now)
			ts.Up = k.up.Add(k.totalUp(), now)
			ts.Peers = s.ActivePeers
			ts.Seeds = s.ConnectedSeeders
			ts.Known = s.TotalPeers
			ts.Uploaded = k.totalUp()
			if info := t.Info(); info != nil {
				ts.Name = t.Name()
				for i, f := range t.Files() {
					if !slices.Contains(k.rec.Skip, i) {
						ts.Size += f.Length()
						ts.Done += f.BytesCompleted()
					}
				}
			}
			ts.Status = e.status(k, ts, st)
			if ts.Status == StatusDownloading && ts.Down > 0 {
				ts.ETA = time.Duration(float64(ts.Size-ts.Done)/ts.Down) * time.Second
			}
		}
		if k.rec.Paused && ts.Status != StatusError {
			ts.Status = StatusPaused
		}
		snap.Down += ts.Down
		snap.Up += ts.Up
		snap.Tasks = append(snap.Tasks, ts)
	}
	e.sampledAt = now
	e.sampleHTTP(&snap)
	return snap
}

// status works out where a task is and acts on finishing. Call with e.mu
// held.
func (e *Engine) status(k *task, ts TaskStats, st Settings) Status {
	t := k.t
	if t.Info() == nil {
		return StatusMetadata
	}
	if ts.Size == 0 || ts.Done < ts.Size {
		return StatusDownloading
	}
	if k.rec.DoneAt.IsZero() {
		k.rec.DoneAt = time.Now()
		e.store.Task(k.rec.ID, func(r *TaskRecord) { r.DoneAt = k.rec.DoneAt })
		e.finish(ts.Name)
	}
	seeding := st.Seed && !k.rec.Paused
	if k.rec.SeedRatio != nil {
		st.SeedRatio = *k.rec.SeedRatio
		seeding = !k.rec.Paused && st.SeedRatio != 0
		if st.SeedRatio < 0 {
			st.SeedRatio = 0 // seed forever
		}
	}
	if seeding && st.SeedRatio > 0 && ts.Size > 0 && float64(k.totalUp())/float64(ts.Size) >= st.SeedRatio {
		seeding = false
	}
	if !seeding {
		t.DisallowDataUpload()
		t.SetMaxEstablishedConns(0)
		return StatusDone
	}
	return StatusSeeding
}

// saveCounts records a task's byte counts. Call with e.mu held.
func (e *Engine) saveCounts(k *task) {
	up, down := k.rec.Uploaded, k.rec.Downloaded
	e.store.Task(k.rec.ID, func(r *TaskRecord) { r.Uploaded, r.Downloaded = up, down })
}

// tune moves each downloading torrent's connection cap and drops its
// slowest peers when others wait. It also pauses everything when the disk
// is nearly full: memory-mapped writes to a full disk crash the app.
func (e *Engine) tune() {
	e.mu.Lock()
	defer e.mu.Unlock()
	lim := LimitsFor(e.decision)
	now := time.Now()
	for _, k := range e.tasks {
		t := k.t
		if t == nil || k.rec.Paused || t.Info() == nil || !k.rec.DoneAt.IsZero() {
			continue
		}
		if free, ok := freeBytes(k.rec.Dir); ok && free < 1<<30 {
			k.rec.Paused = true
			k.err = "Paused: less than 1 GB free on the disk."
			t.DisallowDataDownload()
			e.store.Task(k.rec.ID, func(r *TaskRecord) { r.Paused = true })
			continue
		}
		if k.rec.Sequential {
			sequential(t)
		}
		s := t.Stats()
		cap := k.tuner.Step(TuneInput{Rate: k.down.Rate(), Conns: s.ActivePeers, Pending: s.PendingPeers}, lim)
		t.SetMaxEstablishedConns(cap)

		var samples []PeerSample
		conns := map[string]*torrent.PeerConn{}
		live := map[string]bool{}
		for _, pc := range t.PeerConns() {
			if pc.RemoteAddr == nil {
				continue
			}
			key := pc.RemoteAddr.String()
			live[key] = true
			since, ok := k.seen[key]
			if !ok {
				since = now
				k.seen[key] = now
			}
			conns[key] = pc
			samples = append(samples, PeerSample{Key: key, Rate: pc.Stats().DownloadRate, Since: since})
		}
		for key := range k.seen {
			if !live[key] {
				delete(k.seen, key)
			}
		}
		for _, key := range Cull(samples, s.ActivePeers >= cap*9/10, s.PendingPeers, now, DefaultCull) {
			conns[key].Close()
		}
	}
	for _, k := range e.tasks {
		if k.t != nil {
			s := k.t.Stats()
			up, down := k.rec.Uploaded+s.BytesWrittenData.Int64(), k.rec.Downloaded+s.BytesReadUsefulData.Int64()
			e.store.Task(k.rec.ID, func(r *TaskRecord) { r.Uploaded, r.Downloaded = up, down })
		}
	}
}

// freeBytes tells how much room is left on the volume of dir.
func freeBytes(dir string) (int64, bool) {
	var s unix.Statfs_t
	if err := unix.Statfs(dir, &s); err != nil {
		return 0, false
	}
	return int64(s.Bavail) * int64(s.Bsize), true
}

// Settings returns the current settings.
func (e *Engine) Settings() Settings { return e.store.Get().Settings }

// SetSettings changes the settings. A new route mode or port moves the
// client; rate limits apply on the next start of the client.
func (e *Engine) SetSettings(s Settings) {
	old := e.store.Get().Settings
	e.store.Update(func(st *State) { st.Settings = s })
	setLimit(e.downLimit, s.MaxDownKBps)
	setLimit(e.upLimit, s.MaxUpKBps)
	e.hd.SetMaxActive(s.Active())
	e.hd.SetQuarantine(!s.NoQuarantine)
	if old.Mode != s.Mode || old.ListenPort != s.ListenPort || old.Seed != s.Seed {
		e.mu.Lock()
		e.envFP = ""
		e.decision = probe.Decision{}
		e.mu.Unlock()
		e.Nudge()
	}
}

// Close stops everything, saving what's needed to resume.
func (e *Engine) Close() {
	e.cancel()
	e.hd.Close()
	e.mu.Lock()
	cl := e.cl
	for _, k := range e.tasks {
		if k.t != nil {
			s := k.t.Stats()
			k.rec.Uploaded += s.BytesWrittenData.Int64()
			k.rec.Downloaded += s.BytesReadUsefulData.Int64()
			e.saveCounts(k)
			k.t = nil
		}
	}
	for _, l := range e.listeners {
		l.Close()
	}
	e.cl = nil
	e.mu.Unlock()
	if cl != nil {
		done := make(chan struct{})
		go func() { cl.Close(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
	// The storages share the piece completion, which is all their Close
	// closes.
	if e.pc != nil {
		e.pc.Close()
	}
	e.store.Close()
}
