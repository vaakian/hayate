package httpdl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"github.com/vaakian/hayate/internal/netenv"
)

// Spec is a download to add.
type Spec struct {
	ID     string  `json:"id"`
	URL    string  `json:"url"`
	Dir    string  `json:"dir"`
	Name   string  `json:"name,omitempty"`
	Opts   Options `json:"opts"`
	Paused bool    `json:"paused,omitempty"`
}

// PathShare is how much of a download came over one way out.
type PathShare struct {
	Path  string
	Bytes int64
	Rate  float64
	Conns int
}

// SegInfo is a segment as the UI draws it.
type SegInfo struct {
	Start, Pos, End int64
	Active          bool
}

// Stats are a download's numbers right now.
type Stats struct {
	ID, URL, Name, Dir string
	Status             Status
	Err                string
	Size               int64 // -1 when unknown
	Done               int64
	Rate               float64 // bytes/s
	Conns              int
	Paths              []PathShare
	Segments           []SegInfo
	Resumable          bool
	Verified           bool
	File               string // the finished file
	Opts               Options
}

// Downloader runs HTTP(S) downloads, a few at a time.
type Downloader struct {
	// Paths lists the ways out to try, best first.
	Paths func() []netenv.Path
	// Limit is the speed limit shared with everything else; nil for none.
	Limit *rate.Limiter
	// OnTorrent is told when a URL turns out to be a .torrent file.
	OnTorrent func(id, url string)
	// Logf, when set, hears what goes wrong with connections.
	Logf func(format string, args ...any)
	// OnDone is told when a download finishes.
	OnDone func(id, file string)

	quarantine atomic.Bool
	stateDir   string
	mu         sync.Mutex
	maxActive  int
	tasks      []*task
	hosts      *hostTable
	meters     map[string]*meter
	closed     bool
}

// New makes a downloader keeping its progress files in stateDir.
func New(stateDir string) *Downloader {
	os.MkdirAll(stateDir, 0o755)
	return &Downloader{
		stateDir:  stateDir,
		maxActive: 3,
		hosts:     &hostTable{m: map[string]*hostEntry{}},
		meters:    map[string]*meter{},
	}
}

// SetQuarantine sets whether finished files are marked as downloaded from
// the internet, so Gatekeeper checks them when opened.
func (d *Downloader) SetQuarantine(on bool) { d.quarantine.Store(on) }

// NewID makes an ID for an HTTP download.
func NewID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return "h-" + hex.EncodeToString(b)
}

// IsID reports whether id names an HTTP download.
func IsID(id string) bool { return strings.HasPrefix(id, "h-") }

// SetMaxActive sets how many downloads run at once.
func (d *Downloader) SetMaxActive(n int) {
	d.mu.Lock()
	d.maxActive = max(1, n)
	d.mu.Unlock()
	d.schedule()
}

// Add adds a download, which starts when there's room.
func (d *Downloader) Add(sp Spec) (string, error) {
	u, err := url.Parse(sp.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("not an http(s) URL")
	}
	if sp.ID == "" {
		sp.ID = NewID()
	}
	t := &task{d: d, id: sp.ID, url: sp.URL, dir: sp.Dir, opts: sp.Opts, status: StatusQueued}
	if sp.Name != "" {
		t.name = Sanitize(sp.Name)
	}
	if sp.Paused {
		t.status = StatusPaused
	}
	t.setLimit(sp.Opts.LimitKBps)
	d.mu.Lock()
	if slices.ContainsFunc(d.tasks, func(o *task) bool { return o.id == sp.ID }) {
		d.mu.Unlock()
		return sp.ID, nil
	}
	d.tasks = append(d.tasks, t)
	d.meters[sp.ID] = &meter{}
	d.mu.Unlock()
	d.schedule()
	return sp.ID, nil
}

// Restore adds a download that already finished, so it shows in the list.
func (d *Downloader) Restore(sp Spec, file string) {
	t := &task{d: d, id: sp.ID, url: sp.URL, dir: sp.Dir, opts: sp.Opts, name: filepath.Base(file),
		status: StatusDone, finished: true, final: file}
	if fi, err := os.Stat(file); err == nil {
		t.meta.Size = fi.Size()
		t.doneBytes = fi.Size()
	}
	d.mu.Lock()
	d.tasks = append(d.tasks, t)
	d.meters[sp.ID] = &meter{}
	d.mu.Unlock()
}

func (t *task) setLimit(kbps int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if kbps <= 0 {
		t.limiter = nil
		return
	}
	r := rate.Limit(kbps * 1024)
	burst := max(64<<10, kbps*1024/4)
	if t.limiter == nil {
		t.limiter = rate.NewLimiter(r, burst)
		return
	}
	t.limiter.SetLimit(r)
	t.limiter.SetBurst(burst)
}

func (d *Downloader) find(id string) *task {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, t := range d.tasks {
		if t.id == id {
			return t
		}
	}
	return nil
}

// Has reports whether the downloader has the download.
func (d *Downloader) Has(id string) bool { return d.find(id) != nil }

// SetPaused pauses or resumes a download.
func (d *Downloader) SetPaused(id string, paused bool) {
	t := d.find(id)
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return
	}
	if paused {
		t.status = StatusPaused
		if t.cancel != nil {
			t.cancel()
		}
	} else if t.status == StatusPaused || t.status == StatusFailed {
		t.status = StatusQueued
		t.err = ""
	}
	t.mu.Unlock()
	d.schedule()
}

// SetOptions changes a download's connections and speed limit; a running
// download picks them up at once.
func (d *Downloader) SetOptions(id string, o Options) {
	t := d.find(id)
	if t == nil {
		return
	}
	t.setLimit(o.LimitKBps)
	t.mu.Lock()
	t.opts.Connections = o.Connections
	t.opts.LimitKBps = o.LimitKBps
	if o.Checksum != "" {
		t.opts.Checksum = o.Checksum
	}
	t.mu.Unlock()
}

// Remove drops a download, deleting what it wrote unless keep, and the
// finished file too if deleteFile.
func (d *Downloader) Remove(id string, deleteFile bool) {
	t := d.find(id)
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.cancel != nil {
		t.cancel()
	}
	t.status = StatusPaused
	t.mu.Unlock()
	// Wait for it to let go of the file.
	for range 100 {
		t.mu.Lock()
		r := t.running
		t.mu.Unlock()
		if !r {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	d.mu.Lock()
	d.tasks = slices.DeleteFunc(d.tasks, func(o *task) bool { return o == t })
	delete(d.meters, id)
	d.mu.Unlock()
	t.mu.Lock()
	part, final, name := t.part(), t.final, t.name
	t.mu.Unlock()
	if name != "" {
		os.Remove(part)
	}
	os.Remove(t.state())
	if deleteFile && final != "" {
		os.Remove(final)
	}
	d.schedule()
}

// schedule starts queued downloads while there's room.
func (d *Downloader) schedule() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	running := 0
	for _, t := range d.tasks {
		t.mu.Lock()
		if t.running {
			running++
		}
		t.mu.Unlock()
	}
	for _, t := range d.tasks {
		if running >= d.maxActive {
			return
		}
		t.mu.Lock()
		if t.status == StatusQueued && !t.running {
			ctx, cancel := context.WithCancel(context.Background())
			t.cancel, t.running = cancel, true
			running++
			go t.run(ctx)
		}
		t.mu.Unlock()
	}
}

func (d *Downloader) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

func (d *Downloader) taskStopped() { go d.schedule() }

func (d *Downloader) finished(t *task) {
	if d.OnDone != nil {
		d.OnDone(t.id, t.final)
	}
}

// uniqueName finds a name for a file not yet taken in dir: "a.zip", then
// "a (1).zip"…
func (d *Downloader) uniqueName(dir, name string) string {
	name = Sanitize(name)
	if name == "" {
		name = "download"
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	// The names of other downloads into dir not yet on disk as such.
	var others []string
	d.mu.Lock()
	for _, t := range d.tasks {
		t.mu.Lock()
		if t.dir == dir && t.name != "" && !t.finished {
			others = append(others, t.name)
		}
		t.mu.Unlock()
	}
	d.mu.Unlock()
	taken := func(n string) bool {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return true
		}
		if _, err := os.Stat(filepath.Join(dir, n+".hayate")); err == nil {
			return true
		}
		for _, o := range others {
			if o == n {
				return true
			}
		}
		return false
	}
	for i := 0; ; i++ {
		n := name
		if i > 0 {
			n = base + " (" + itoa(i) + ")" + ext
		}
		if !taken(n) {
			return n
		}
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

// candidates are the paths to race for a URL, the one that did best for
// its host last time first.
func (d *Downloader) candidates(u string) []netenv.Path {
	var ps []netenv.Path
	if d.Paths != nil {
		ps = d.Paths()
	}
	return d.hosts.order(hostOf(u), ps)
}

// Stats lists every download.
func (d *Downloader) Stats() []Stats {
	d.mu.Lock()
	tasks := slices.Clone(d.tasks)
	d.mu.Unlock()
	out := make([]Stats, 0, len(tasks))
	now := time.Now()
	for _, t := range tasks {
		done := t.done()
		d.mu.Lock()
		m := d.meters[t.id]
		d.mu.Unlock()
		t.mu.Lock()
		st := Stats{
			ID: t.id, URL: t.url, Name: t.name, Dir: t.dir, Status: t.status, Err: t.err,
			Size: t.meta.Size, Done: done, Resumable: t.meta.Ranges, Verified: t.verified,
			File: t.final, Opts: t.opts,
		}
		if t.meta.Size == 0 && !t.finished && t.status != StatusDone {
			st.Size = -1
		}
		if st.Name == "" {
			if pu, err := url.Parse(t.url); err == nil {
				st.Name = NameFromURL(pu)
			}
		}
		if t.running {
			for _, p := range t.paths {
				st.Paths = append(st.Paths, PathShare{Path: p.p.String(), Bytes: p.bytes.Load(), Rate: p.total, Conns: p.conns})
				st.Conns += p.conns
			}
			for _, s := range t.segs {
				st.Segments = append(st.Segments, SegInfo{Start: s.start, Pos: s.pos.Load(), End: s.end.Load(), Active: s.active})
			}
		}
		t.mu.Unlock()
		if m != nil {
			st.Rate = m.sample(now, done, st.Status == StatusDownloading)
		}
		if st.Status == StatusDone {
			st.Done = max(st.Done, st.Size)
		}
		out = append(out, st)
	}
	return out
}

// Close stops every download, saving where each got to.
func (d *Downloader) Close() {
	d.mu.Lock()
	d.closed = true
	tasks := slices.Clone(d.tasks)
	d.mu.Unlock()
	for _, t := range tasks {
		t.mu.Lock()
		if t.cancel != nil && t.running {
			t.cancel()
		}
		t.mu.Unlock()
	}
	deadline := time.Now().Add(3 * time.Second)
	for _, t := range tasks {
		for time.Now().Before(deadline) {
			t.mu.Lock()
			r := t.running
			t.mu.Unlock()
			if !r {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// meter smooths a download's speed.
type meter struct {
	at   time.Time
	last int64
	rate float64
}

func (m *meter) sample(now time.Time, done int64, active bool) float64 {
	if !active {
		m.at, m.last, m.rate = now, done, 0
		return 0
	}
	if m.at.IsZero() {
		m.at, m.last = now, done
		return 0
	}
	dt := now.Sub(m.at).Seconds()
	if dt < 0.2 {
		return m.rate
	}
	inst := float64(done-m.last) / dt
	if inst < 0 {
		inst = 0
	}
	if m.rate == 0 {
		m.rate = inst
	} else {
		m.rate = 0.5*inst + 0.5*m.rate
	}
	m.at, m.last = now, done
	return m.rate
}

// hostTable remembers which path did best for each host, for half an hour.
type hostTable struct {
	mu sync.Mutex
	m  map[string]*hostEntry
}

type hostEntry struct {
	best string
	rate float64
	bad  map[string]bool
	at   time.Time
	cap  int // connections the server took when it turned more away
}

// setCap remembers how many connections a host takes.
func (h *hostTable) setCap(u string, n int) {
	host := hostOf(u)
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.m[host]
	if e == nil || time.Since(e.at) > 30*time.Minute {
		e = &hostEntry{bad: map[string]bool{}}
		h.m[host] = e
	}
	e.at, e.cap = time.Now(), n
}

// capOf is how many connections a host took last time; 0 if it took all.
func (h *hostTable) capOf(u string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if e := h.m[hostOf(u)]; e != nil && time.Since(e.at) <= 30*time.Minute {
		return e.cap
	}
	return 0
}

func (h *hostTable) record(u, path string, rate float64, down bool) {
	host := hostOf(u)
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.m[host]
	if e == nil || time.Since(e.at) > 30*time.Minute {
		e = &hostEntry{bad: map[string]bool{}}
		h.m[host] = e
	}
	e.at = time.Now()
	if down {
		e.bad[path] = true
		return
	}
	delete(e.bad, path)
	if rate > e.rate || e.best == path {
		e.best, e.rate = path, rate
	}
}

// order puts the path that did best for host first and those that failed
// last.
func (h *hostTable) order(host string, ps []netenv.Path) []netenv.Path {
	h.mu.Lock()
	e := h.m[host]
	if e != nil && time.Since(e.at) > 30*time.Minute {
		e = nil
	}
	h.mu.Unlock()
	if e == nil {
		return ps
	}
	rank := func(p netenv.Path) int {
		switch {
		case p.ID() == e.best:
			return 0
		case e.bad[p.ID()]:
			return 2
		}
		return 1
	}
	out := slices.Clone(ps)
	slices.SortStableFunc(out, func(a, b netenv.Path) int { return rank(a) - rank(b) })
	return out
}
