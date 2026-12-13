package httpdl

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime"
	"net/http"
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

// Options are a download's own settings.
type Options struct {
	// Connections is how many to open at most (default 8).
	Connections int `json:"connections,omitempty"`
	// Header is sent with every request: Referer, Cookie, User-Agent,
	// Authorization…
	Header map[string]string `json:"header,omitempty"`
	// Checksum verifies the file when it's done: "sha256:…", or a bare hex
	// digest.
	Checksum  string `json:"checksum,omitempty"`
	LimitKBps int    `json:"limitKBps,omitempty"`
}

// UserAgent is sent unless the download sets its own. Mirrors that turn
// away browsers' agents without a browser's other headers serve it.
var UserAgent = "Hayate/0.3"

// DefaultConnections is the connections a download opens unless told.
const DefaultConnections = 8

// Status is where a download is.
type Status string

const (
	StatusQueued      Status = "queued"
	StatusConnecting  Status = "connecting"
	StatusDownloading Status = "downloading"
	StatusVerifying   Status = "verifying"
	StatusDone        Status = "done"
	StatusPaused      Status = "paused"
	StatusFailed      Status = "error"
)

// sidecar is a download's progress, saved so that it resumes after a quit
// or a crash. It never claims bytes not yet on disk.
type sidecar struct {
	URL   string  `json:"url"`
	Meta  Meta    `json:"meta"`
	Name  string  `json:"name"`
	Done  []Range `json:"done"`
	Bytes map[string]int64
}

// pathState is a way out a download uses, with its own connections.
type pathState struct {
	p      netenv.Path
	client *http.Client
	url    string // the URL after redirects on this path
	meta   Meta
	bytes  atomic.Int64
	conns  int
	rate   float64 // bytes/s per connection, smoothed
	total  float64 // bytes/s of all its connections, smoothed
	fails  int
	down   bool
}

// segment is a range being fetched. end shrinks when another connection
// takes its tail.
type segment struct {
	start   int64
	pos     atomic.Int64
	end     atomic.Int64
	path    *pathState
	active  bool
	cancel  context.CancelCauseFunc
	tries   int
	rate    float64
	last    int64
	slowFor int
	retryAt time.Time
}

type result struct {
	seg *segment
	err error
}

// task is one download.
type task struct {
	d    *Downloader
	id   string
	url  string
	dir  string
	opts Options

	mu        sync.Mutex
	status    Status
	err       string
	name      string
	meta      Meta
	segs      []*segment
	paths     []*pathState
	limiter   *rate.Limiter
	cancel    context.CancelFunc
	running   bool
	finished  bool
	final     string // the finished file's path
	verified  bool
	doneBytes int64 // bytes of done segments not in segs (single stream)
	// connCap is how many connections the server took when it turned one
	// away (0: no cap), since capAt.
	connCap int
	capAt   time.Time
}

func (t *task) part() string  { return filepath.Join(t.dir, t.name+".hayate") }
func (t *task) state() string { return filepath.Join(t.d.stateDir, t.id+".json") }

// connections is how many connections the task opens.
func (t *task) connections() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.opts.Connections > 0 {
		return min(t.opts.Connections, 32)
	}
	return DefaultConnections
}

// allowed is how many connections to keep open: as many as asked, or
// fewer when the server turned more away.
func (t *task) allowed() int {
	n := t.connections()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.connCap > 0 && t.connCap < n {
		return t.connCap
	}
	t.connCap = 0
	return n
}

// done counts the bytes on disk.
func (t *task) done() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.doneBytes
	for _, s := range t.segs {
		n += s.pos.Load() - s.start
	}
	return n
}

func (t *task) setStatus(s Status, err error) {
	t.mu.Lock()
	t.status = s
	t.err = ""
	if err != nil {
		t.err = err.Error()
	}
	t.mu.Unlock()
}

// transport makes an HTTP/1.1 client on a path: under HTTP/2 every
// segment would share one TCP connection and its congestion window.
func transport(p netenv.Path, conns int) *http.Client {
	tr := &http.Transport{
		DialContext:           p.DialContext,
		MaxConnsPerHost:       conns + 2,
		MaxIdleConnsPerHost:   conns + 2,
		DisableCompression:    true,
		ResponseHeaderTimeout: 20 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		TLSClientConfig:       &tls.Config{ClientSessionCache: tls.NewLRUClientSessionCache(32)},
		Protocols:             new(http.Protocols),
	}
	tr.Protocols.SetHTTP1(true)
	if p.Kind == netenv.PathProxy {
		// The path dials the proxy itself.
		tr.Proxy = nil
	}
	return &http.Client{Transport: tr}
}

func (t *task) request(ctx context.Context, u string, from, to int64, ifRange string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range t.opts.Header {
		req.Header.Set(k, v)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", UserAgent)
	}
	req.Header.Set("Accept-Encoding", "identity")
	if to > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to-1))
	} else {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
	}
	if ifRange != "" {
		req.Header.Set("If-Range", ifRange)
	}
	return req, nil
}

// probeResult is one path's answer to the first request.
type probeResult struct {
	ps  *pathState
	err error
	at  time.Duration
}

// race asks every path for the file, a quarter second apart, the best
// known first. The first to answer leads; others that serve the same file
// join it.
func (t *task) race(ctx context.Context) ([]*pathState, error) {
	cands := t.d.candidates(t.url)
	if len(cands) == 0 {
		cands = []netenv.Path{{Kind: netenv.PathDefault}}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := make(chan probeResult, len(cands))
	start := time.Now()
	for i, p := range cands {
		go func() {
			select {
			case <-time.After(time.Duration(i) * 250 * time.Millisecond):
			case <-ctx.Done():
				out <- probeResult{err: ctx.Err()}
				return
			}
			ps := &pathState{p: p, client: transport(p, t.connections())}
			req, err := t.request(ctx, t.url, 0, 0, "")
			if err != nil {
				out <- probeResult{err: err}
				return
			}
			resp, err := ps.client.Do(req)
			if err != nil {
				out <- probeResult{ps: ps, err: err}
				return
			}
			io.CopyN(io.Discard, resp.Body, 16<<10)
			resp.Body.Close()
			ps.meta, err = classify(resp)
			ps.url = resp.Request.URL.String()
			out <- probeResult{ps: ps, err: err, at: time.Since(start)}
		}()
	}
	var lead *pathState
	var others []*pathState
	var firstErr error
	var grace <-chan time.Time
	for range cands {
		var r probeResult
		select {
		case r = <-out:
		case <-grace:
			cancel()
			r = <-out
		}
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		if lead == nil {
			lead = r.ps
			// Give the others a moment to show they serve the same file.
			grace = time.After(2 * time.Second)
			continue
		}
		others = append(others, r.ps)
	}
	if lead == nil {
		if firstErr == nil {
			firstErr = errors.New("no way out reached the server")
		}
		return nil, firstErr
	}
	paths := []*pathState{lead}
	if lead.meta.Ranges {
		for _, o := range others {
			if o.meta.Ranges && o.meta.Same(lead.meta) {
				paths = append(paths, o)
			}
		}
	}
	return paths, nil
}

// run downloads until done, paused or failed.
func (t *task) run(ctx context.Context) {
	defer func() {
		t.mu.Lock()
		t.running = false
		t.mu.Unlock()
		t.d.taskStopped()
	}()
	t.setStatus(StatusConnecting, nil)
	var paths []*pathState
	var err error
	for try := 0; ; try++ {
		paths, err = t.race(ctx)
		if err == nil || ctx.Err() != nil {
			break
		}
		var se *StatusError
		if try >= 5 || (errors.As(err, &se) && se.Fatal()) {
			break
		}
		t.setStatus(StatusConnecting, err)
		select {
		case <-time.After(backoff(try, err)):
		case <-ctx.Done():
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			t.setStatus(StatusFailed, err)
		}
		return
	}
	meta := paths[0].meta
	if mt, _, _ := mime.ParseMediaType(meta.Type); mt == "application/x-bittorrent" && meta.Size >= 0 && meta.Size < 16<<20 && t.d.OnTorrent != nil {
		t.d.OnTorrent(t.id, paths[0].url)
		return
	}

	t.mu.Lock()
	t.paths = paths
	t.meta = meta
	name := t.name
	t.mu.Unlock()

	// Resume what the sidecar says is on disk, if the file is the same.
	var done []Range
	if b, err := os.ReadFile(t.state()); err == nil {
		var sc sidecar
		if json.Unmarshal(b, &sc) == nil && sc.Meta.Same(meta) && (name == "" || sc.Name == name) && sc.Name != "" {
			if _, err := os.Stat(filepath.Join(t.dir, sc.Name+".hayate")); err == nil {
				done, name = sc.Done, sc.Name
			}
		}
	}
	if name == "" {
		name = t.d.uniqueName(t.dir, meta.Name)
	}
	t.mu.Lock()
	t.name = name
	t.mu.Unlock()

	if meta.Size > 0 {
		have := int64(0)
		if fi, err := os.Stat(t.part()); err == nil {
			have = fi.Size()
		}
		if free, ok := freeBytes(t.dir); ok && free-(meta.Size-have) < 256<<20 {
			t.setStatus(StatusFailed, fmt.Errorf("not enough room: %d MB free", free>>20))
			return
		}
	}
	f, err := os.OpenFile(t.part(), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.setStatus(StatusFailed, err)
		return
	}
	defer f.Close()

	if !meta.Ranges || meta.Size <= 0 {
		t.single(ctx, f, paths[0])
		return
	}
	if fi, _ := f.Stat(); fi.Size() != meta.Size {
		if err := preallocate(f, meta.Size); err != nil {
			t.setStatus(StatusFailed, err)
			return
		}
	}
	plan := Plan(meta.Size, done, t.connections(), MinSegment)
	t.mu.Lock()
	t.segs = nil
	for _, r := range mergeRanges(done) {
		s := &segment{start: r.Start}
		s.pos.Store(r.End)
		s.end.Store(r.End)
		t.segs = append(t.segs, s)
	}
	for _, r := range plan {
		s := &segment{start: r.Start}
		s.pos.Store(r.Start)
		s.end.Store(r.End)
		t.segs = append(t.segs, s)
	}
	t.mu.Unlock()
	t.mu.Lock()
	if c := t.d.hosts.capOf(t.url); c > 0 {
		t.connCap, t.capAt = c, time.Now()
	}
	t.mu.Unlock()
	t.setStatus(StatusDownloading, nil)
	t.segmented(ctx, f)
}

func mergeRanges(rs []Range) []Range {
	rs = slices.Clone(rs)
	slices.SortFunc(rs, func(a, b Range) int { return cmp.Compare(a.Start, b.Start) })
	var out []Range
	for _, r := range rs {
		if r.Len() <= 0 {
			continue
		}
		if n := len(out); n > 0 && r.Start <= out[n-1].End {
			out[n-1].End = max(out[n-1].End, r.End)
			continue
		}
		out = append(out, r)
	}
	return out
}

// segmented runs the connections: it starts them, gives a free one the
// tail of the slowest segment, replaces slow ones and retries failed ones.
func (t *task) segmented(ctx context.Context, f *os.File) {
	results := make(chan result, 64)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastFlush := time.Now()

	start := func(s *segment, p *pathState) {
		wctx, cancel := context.WithCancelCause(ctx)
		t.mu.Lock()
		s.active, s.cancel, s.path = true, cancel, p
		s.last, s.rate = s.pos.Load(), 0
		p.conns++
		t.mu.Unlock()
		go func() { results <- result{s, t.fetch(wctx, f, s, p)} }()
	}
	active := func() int {
		c := 0
		for _, s := range t.segs {
			if s.active {
				c++
			}
		}
		return c
	}
	// fill starts connections up to n: on segments waiting, else on the
	// tail of the one with most time left.
	fill := func() {
		for n := t.allowed(); active() < n; {
			t.mu.Lock()
			var next *segment
			for _, s := range t.segs {
				if !s.active && s.pos.Load() < s.end.Load() && time.Now().After(s.retryAt) {
					next = s
					break
				}
			}
			if next == nil {
				var views []SegView
				var idx []*segment
				for _, s := range t.segs {
					if s.active {
						views = append(views, SegView{Pos: s.pos.Load(), End: s.end.Load(), Rate: s.rate})
						idx = append(idx, s)
					}
				}
				if v, at, ok := Steal(views, MinSegment); ok {
					victim := idx[v]
					old := victim.end.Load()
					victim.end.Store(at)
					next = &segment{start: at}
					next.pos.Store(at)
					next.end.Store(old)
					t.segs = append(t.segs, next)
				}
			}
			p := t.pickPath()
			t.mu.Unlock()
			if next == nil || p == nil {
				return
			}
			start(next, p)
		}
	}
	fill()
	for {
		select {
		case <-ctx.Done():
			t.drain(results)
			t.flush(f)
			return
		case r := <-results:
			t.mu.Lock()
			s := r.seg
			s.active = false
			s.path.conns--
			s.cancel(nil)
			if r.err == nil {
				s.tries = 0
			}
			t.mu.Unlock()
			if r.err != nil && ctx.Err() == nil {
				t.d.logf("%s: %s segment %d-%d: %v", t.id, s.path.p, s.pos.Load(), s.end.Load(), r.err)
				var se *StatusError
				switch {
				case errors.Is(r.err, ErrNotRange) || (errors.As(r.err, &se) && se.Fatal()):
					t.mu.Lock()
					s.path.fails += 3
					t.mu.Unlock()
				case errors.Is(r.err, errSlow):
				case errors.As(r.err, &se) && (se.Code == http.StatusTooManyRequests || se.Code == http.StatusServiceUnavailable):
					// The server takes no more connections: keep to those it
					// serves, and try more again later.
					t.mu.Lock()
					live := 0
					for _, o := range t.segs {
						if o.active {
							live++
						}
					}
					t.connCap, t.capAt = max(1, live), time.Now()
					t.d.hosts.setCap(t.url, t.connCap)
					s.tries++
					if live == 0 {
						s.path.fails++
					}
					s.retryAt = time.Now().Add(backoff(s.tries, r.err))
					t.mu.Unlock()
				default:
					t.mu.Lock()
					s.tries++
					s.path.fails++
					s.retryAt = time.Now().Add(backoff(s.tries, r.err))
					t.mu.Unlock()
				}
				t.mu.Lock()
				if s.path.fails >= 6 && len(t.paths) > 1 {
					s.path.down = true
				}
				allDown := !slices.ContainsFunc(t.paths, func(p *pathState) bool { return !p.down && p.fails < 12 })
				t.mu.Unlock()
				if allDown {
					t.drain(results)
					t.flush(f)
					t.setStatus(StatusFailed, r.err)
					return
				}
			}
			if t.complete() {
				t.drain(results)
				t.finish(f)
				return
			}
			fill()
		case <-tick.C:
			t.measure()
			t.mu.Lock()
			if t.connCap > 0 && time.Since(t.capAt) > 30*time.Second {
				t.connCap++
				t.capAt = time.Now()
			}
			t.mu.Unlock()
			if time.Since(lastFlush) > 5*time.Second {
				t.flush(f)
				lastFlush = time.Now()
			}
			fill()
		}
	}
}

// backoff is how long to wait before try n again: what the server asked
// for, else 1, 2, 4… up to 30 seconds, jittered.
func backoff(n int, err error) time.Duration {
	var se *StatusError
	if errors.As(err, &se) && se.RetryAfter > 0 {
		return se.RetryAfter
	}
	b := min(30*time.Second, time.Duration(1<<min(n, 5))*time.Second)
	return b/2 + rand.N(b/2+1)
}

// drain waits for every connection to stop.
func (t *task) drain(results chan result) {
	for {
		t.mu.Lock()
		var live []*segment
		for _, s := range t.segs {
			if s.active {
				live = append(live, s)
				s.cancel(nil)
			}
		}
		t.mu.Unlock()
		if len(live) == 0 {
			return
		}
		r := <-results
		t.mu.Lock()
		r.seg.active = false
		r.seg.path.conns--
		t.mu.Unlock()
	}
}

func (t *task) complete() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.segs {
		if s.pos.Load() < s.end.Load() {
			return false
		}
	}
	return true
}

// pickPath chooses the path for a new connection: the one whose
// connections are fastest, trying each path at least once. Call with t.mu
// held.
func (t *task) pickPath() *pathState {
	var best *pathState
	for _, p := range t.paths {
		if p.down {
			continue
		}
		if p.conns == 0 && p.rate == 0 {
			return p
		}
		if best == nil || p.rate > best.rate {
			best = p
		}
	}
	return best
}

var (
	errSlow    = errors.New("replaced: too slow")
	errStalled = errors.New("stalled: no data for 20s")
)

// measure updates speeds and replaces connections far slower than the
// others.
func (t *task) measure() {
	t.mu.Lock()
	defer t.mu.Unlock()
	var rates []float64
	perPath := map[*pathState][]float64{}
	for _, s := range t.segs {
		pos := s.pos.Load()
		if s.active {
			inst := float64(pos - s.last)
			s.rate = 0.6*inst + 0.4*s.rate
			rates = append(rates, s.rate)
			perPath[s.path] = append(perPath[s.path], s.rate)
		}
		s.last = pos
	}
	for p, rs := range perPath {
		var sum float64
		for _, r := range rs {
			sum += r
		}
		p.rate = 0.5*(sum/float64(len(rs))) + 0.5*p.rate
		p.total = 0.5*sum + 0.5*p.total
		if sum > 0 {
			p.fails = 0
		}
	}
	for _, p := range t.paths {
		if _, ok := perPath[p]; !ok {
			p.total *= 0.5
		}
	}
	if len(rates) < 3 {
		return
	}
	slices.Sort(rates)
	median := rates[len(rates)/2]
	for _, s := range t.segs {
		if !s.active {
			continue
		}
		if s.rate < 0.2*median && s.end.Load()-s.pos.Load() >= MinSegment {
			s.slowFor++
			if s.slowFor >= 10 {
				s.slowFor = 0
				s.cancel(errSlow)
			}
		} else {
			s.slowFor = 0
		}
	}
}

// fetch downloads a segment on a path, writing at its offset until it
// reaches the segment's end, which may move closer meanwhile.
func (t *task) fetch(ctx context.Context, f *os.File, s *segment, p *pathState) error {
	from, to := s.pos.Load(), s.end.Load()
	req, err := t.request(ctx, p.url, from, to, t.meta.Validator())
	if err != nil {
		return err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
		a, _, total, err := parseContentRange(resp.Header.Get("Content-Range"))
		if err != nil || a != from || (total >= 0 && total != t.meta.Size) {
			return ErrNotRange
		}
	case http.StatusOK:
		return ErrNotRange
	default:
		return statusError(resp)
	}
	// A stall of 20 s ends the connection; the segment goes to another.
	var lastRead atomic.Int64
	lastRead.Store(time.Now().UnixNano())
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		tk := time.NewTicker(2 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				if time.Since(time.Unix(0, lastRead.Load())) > 20*time.Second {
					s.cancel(errStalled)
					return
				}
			}
		}
	}()
	buf := make([]byte, 64<<10)
	for {
		end := s.end.Load()
		pos := s.pos.Load()
		if pos >= end {
			return nil
		}
		want := min(int64(len(buf)), end-pos)
		n, rerr := resp.Body.Read(buf[:want])
		if n > 0 {
			lastRead.Store(time.Now().UnixNano())
			if err := t.wait(ctx, n); err != nil {
				return context.Cause(ctx)
			}
			// The end may have moved while we read.
			n = int(min(int64(n), s.end.Load()-pos))
			if n <= 0 {
				return nil
			}
			if _, err := f.WriteAt(buf[:n], pos); err != nil {
				return err
			}
			s.pos.Add(int64(n))
			p.bytes.Add(int64(n))
		}
		if rerr != nil {
			if s.pos.Load() >= s.end.Load() {
				return nil
			}
			if errors.Is(rerr, io.EOF) {
				return io.ErrUnexpectedEOF
			}
			if c := context.Cause(ctx); c != nil {
				return c
			}
			return rerr
		}
	}
}

// wait takes n bytes from the speed limits.
func (t *task) wait(ctx context.Context, n int) error {
	t.mu.Lock()
	own := t.limiter
	t.mu.Unlock()
	for _, l := range []*rate.Limiter{t.d.Limit, own} {
		if l == nil || l.Limit() == rate.Inf {
			continue
		}
		for n > 0 {
			k := min(n, max(l.Burst(), 1))
			if err := l.WaitN(ctx, k); err != nil {
				return err
			}
			n -= k
		}
	}
	return nil
}

// single downloads from a server without ranges, from the start, on one
// connection.
func (t *task) single(ctx context.Context, f *os.File, p *pathState) {
	f.Truncate(0)
	t.mu.Lock()
	t.segs = nil
	s := &segment{start: 0, path: p, active: true}
	s.end.Store(1<<62 - 1)
	t.segs = []*segment{s}
	t.mu.Unlock()
	t.setStatus(StatusDownloading, nil)
	req, err := t.request(ctx, p.url, 0, 0, "")
	if err != nil {
		t.setStatus(StatusFailed, err)
		return
	}
	req.Header.Del("Range")
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			t.setStatus(StatusFailed, err)
		}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.setStatus(StatusFailed, statusError(resp))
		return
	}
	buf := make([]byte, 64<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if err := t.wait(ctx, n); err != nil {
				return
			}
			if _, err := f.WriteAt(buf[:n], s.pos.Load()); err != nil {
				t.setStatus(StatusFailed, err)
				return
			}
			s.pos.Add(int64(n))
			p.bytes.Add(int64(n))
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			if ctx.Err() == nil {
				t.setStatus(StatusFailed, rerr)
			}
			return
		}
	}
	if resp.ContentLength >= 0 && s.pos.Load() != resp.ContentLength {
		t.setStatus(StatusFailed, io.ErrUnexpectedEOF)
		return
	}
	t.mu.Lock()
	s.end.Store(s.pos.Load())
	s.active = false
	t.meta.Size = s.pos.Load()
	t.mu.Unlock()
	t.finish(f)
}

// flush saves the progress: the data first, then what it covers.
func (t *task) flush(f *os.File) {
	t.mu.Lock()
	if !t.meta.Ranges {
		t.mu.Unlock()
		return
	}
	var done []Range
	for _, s := range t.segs {
		if p := s.pos.Load(); p > s.start {
			done = append(done, Range{s.start, p})
		}
	}
	sc := sidecar{URL: t.url, Meta: t.meta, Name: t.name, Done: mergeRanges(done), Bytes: map[string]int64{}}
	for _, p := range t.paths {
		sc.Bytes[p.p.ID()] = p.bytes.Load()
	}
	t.mu.Unlock()
	if f.Sync() != nil {
		return
	}
	b, _ := json.Marshal(sc)
	tmp := t.state() + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, t.state())
	}
}

// finish verifies the file, gives it its name and marks it as from the
// internet.
func (t *task) finish(f *os.File) {
	f.Sync()
	t.mu.Lock()
	sum := t.opts.Checksum
	t.mu.Unlock()
	if sum != "" {
		t.setStatus(StatusVerifying, nil)
		if err := verify(t.part(), sum); err != nil {
			t.setStatus(StatusFailed, err)
			return
		}
		t.mu.Lock()
		t.verified = true
		t.mu.Unlock()
	}
	final := filepath.Join(t.dir, t.name)
	if _, err := os.Stat(final); err == nil {
		final = filepath.Join(t.dir, t.d.uniqueName(t.dir, t.name))
	}
	if err := os.Rename(t.part(), final); err != nil {
		t.setStatus(StatusFailed, err)
		return
	}
	if t.d.quarantine.Load() {
		quarantine(final)
	}
	os.Remove(t.state())
	t.mu.Lock()
	t.final = final
	t.name = filepath.Base(final)
	t.finished = true
	for _, p := range t.paths {
		t.d.hosts.record(t.url, p.p.ID(), p.rate, p.down)
	}
	t.mu.Unlock()
	t.setStatus(StatusDone, nil)
	t.d.finished(t)
}

// hostOf is the host a URL names.
func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil {
		return strings.ToLower(p.Host)
	}
	return u
}
