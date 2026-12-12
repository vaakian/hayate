package httpdl

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func blob(n int) []byte {
	b := make([]byte, n)
	r := rand.NewChaCha8([32]byte{1})
	r.Read(b)
	return b
}

// server serves data with ranges, slowly if delay is set, and counts
// requests.
type server struct {
	data     []byte
	noRange  bool
	etag     atomic.Value
	reqs     atomic.Int32
	fail     atomic.Int32 // the next requests to answer 503
	chunk    int
	delay    time.Duration
	dropAt   int64 // close a ranged response after this many bytes once
	dropped  atomic.Bool
	disposit string
	ranged   atomic.Int32
	served   atomic.Int64
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.reqs.Add(1)
	if s.fail.Load() > 0 {
		s.fail.Add(-1)
		w.Header().Set("Retry-After", "0")
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	if et, _ := s.etag.Load().(string); et != "" {
		w.Header().Set("ETag", et)
	}
	if s.disposit != "" {
		w.Header().Set("Content-Disposition", s.disposit)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	from, to := int64(0), int64(len(s.data))
	status := http.StatusOK
	if rg := r.Header.Get("Range"); rg != "" && !s.noRange {
		ir := r.Header.Get("If-Range")
		et, _ := s.etag.Load().(string)
		if ir == "" || ir == et {
			spec := strings.TrimPrefix(rg, "bytes=")
			a, b, _ := strings.Cut(spec, "-")
			from, _ = strconv.ParseInt(a, 10, 64)
			if b != "" {
				e, _ := strconv.ParseInt(b, 10, 64)
				to = e + 1
			}
			status = http.StatusPartialContent
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to-1, len(s.data)))
			s.ranged.Add(1)
		}
	}
	w.Header().Set("Content-Length", strconv.FormatInt(to-from, 10))
	w.WriteHeader(status)
	chunk := s.chunk
	if chunk == 0 {
		chunk = 256 << 10
	}
	sent := int64(0)
	for p := from; p < to; p += int64(chunk) {
		e := min(to, p+int64(chunk))
		if _, err := w.Write(s.data[p:e]); err != nil {
			return
		}
		sent += e - p
		s.served.Add(e - p)
		if s.dropAt > 0 && status == http.StatusPartialContent && sent >= s.dropAt && s.dropped.CompareAndSwap(false, true) {
			panic(http.ErrAbortHandler)
		}
		if s.delay > 0 {
			w.(http.Flusher).Flush()
			time.Sleep(s.delay)
		}
	}
}

// swap serves whichever server is current, so a test can change the file
// without racing handlers still running.
type swap struct{ cur atomic.Pointer[server] }

func (w *swap) ServeHTTP(rw http.ResponseWriter, r *http.Request) { w.cur.Load().ServeHTTP(rw, r) }

func wait(t *testing.T, d *Downloader, id string, want Status) Stats {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range d.Stats() {
			if s.ID == id && s.Status == want {
				return s
			}
			if s.ID == id && s.Status == StatusFailed && want != StatusFailed {
				t.Fatalf("download failed: %s", s.Err)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, s := range d.Stats() {
		if s.ID == id {
			t.Fatalf("status %s (%s), want %s", s.Status, s.Err, want)
		}
	}
	t.Fatalf("no download %s", id)
	return Stats{}
}

// waitDone waits until a download has n bytes.
func waitDone(t *testing.T, d *Downloader, id string, n int64) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range d.Stats() {
			if s.ID == id && s.Done >= n {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never reached %d bytes", n)
}

func check(t *testing.T, file string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("file differs: %d bytes, want %d", len(got), len(want))
	}
}

func TestSegmented(t *testing.T) {
	s := &server{data: blob(20 << 20)}
	s.etag.Store(`"v1"`)
	ts := httptest.NewServer(s)
	defer ts.Close()
	dir := t.TempDir()
	d := New(t.TempDir())
	defer d.Close()
	id, err := d.Add(Spec{URL: ts.URL + "/files/big.bin?x=1", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	st := wait(t, d, id, StatusDone)
	if st.Name != "big.bin" {
		t.Errorf("name %q", st.Name)
	}
	check(t, filepath.Join(dir, "big.bin"), s.data)
	if s.ranged.Load() < 4 {
		t.Errorf("only %d ranged requests", s.ranged.Load())
	}
	if _, err := os.Stat(filepath.Join(dir, "big.bin.hayate")); !os.IsNotExist(err) {
		t.Error("part file left behind")
	}
}

func TestNoRanges(t *testing.T) {
	s := &server{data: blob(3<<20 + 17), noRange: true, disposit: `attachment; filename="report final.pdf"`}
	ts := httptest.NewServer(s)
	defer ts.Close()
	dir := t.TempDir()
	d := New(t.TempDir())
	defer d.Close()
	id, _ := d.Add(Spec{URL: ts.URL + "/dl?id=3", Dir: dir})
	st := wait(t, d, id, StatusDone)
	if st.Resumable {
		t.Error("resumable without ranges")
	}
	check(t, filepath.Join(dir, "report final.pdf"), s.data)
}

func TestRetriesAndDrops(t *testing.T) {
	s := &server{data: blob(8 << 20), dropAt: 1 << 20}
	s.etag.Store(`"v1"`)
	ts := httptest.NewServer(s)
	defer ts.Close()
	dir := t.TempDir()
	d := New(t.TempDir())
	defer d.Close()
	s.fail.Store(2)
	id, _ := d.Add(Spec{URL: ts.URL + "/a.iso", Dir: dir, Opts: Options{Connections: 4}})
	wait(t, d, id, StatusDone)
	check(t, filepath.Join(dir, "a.iso"), s.data)
	if !s.dropped.Load() {
		t.Error("no drop happened")
	}
}

func TestPauseResume(t *testing.T) {
	s := &server{data: blob(12 << 20), chunk: 64 << 10, delay: 30 * time.Millisecond}
	s.etag.Store(`"v1"`)
	sw := &swap{}
	sw.cur.Store(s)
	ts := httptest.NewServer(sw)
	defer ts.Close()
	dir, state := t.TempDir(), t.TempDir()
	d := New(state)
	id, _ := d.Add(Spec{URL: ts.URL + "/b.bin", Dir: dir, Opts: Options{Connections: 4}})
	waitDone(t, d, id, 3<<20)
	d.SetPaused(id, true)
	st := wait(t, d, id, StatusPaused)
	time.Sleep(100 * time.Millisecond)
	if st.Done == 0 || st.Done >= int64(len(s.data)) {
		t.Fatalf("done %d before pause", st.Done)
	}
	d.Close()

	// A new downloader (as after a relaunch) picks up from the sidecar.
	s2 := &server{data: s.data}
	s2.etag.Store(`"v1"`)
	sw.cur.Store(s2)
	d2 := New(state)
	defer d2.Close()
	d2.Add(Spec{ID: id, URL: ts.URL + "/b.bin", Dir: dir, Name: "b.bin", Opts: Options{Connections: 4}})
	wait(t, d2, id, StatusDone)
	check(t, filepath.Join(dir, "b.bin"), s.data)
	if s2.served.Load() >= int64(len(s.data))-st.Done+(1<<20) {
		t.Errorf("served %d after resume, %d were left", s2.served.Load(), int64(len(s.data))-st.Done)
	}
}

func TestChangedFileRestarts(t *testing.T) {
	s := &server{data: blob(6 << 20), chunk: 64 << 10, delay: 30 * time.Millisecond}
	s.etag.Store(`"v1"`)
	sw := &swap{}
	sw.cur.Store(s)
	ts := httptest.NewServer(sw)
	defer ts.Close()
	dir, state := t.TempDir(), t.TempDir()
	d := New(state)
	id, _ := d.Add(Spec{URL: ts.URL + "/c.bin", Dir: dir})
	waitDone(t, d, id, 1<<20)
	d.SetPaused(id, true)
	wait(t, d, id, StatusPaused)
	d.Close()

	s = &server{data: blob(6<<20 + 5)}
	copy(s.data, bytes.Repeat([]byte{7}, 1<<20))
	s.etag.Store(`"v2"`)
	sw.cur.Store(s)
	d2 := New(state)
	defer d2.Close()
	d2.Add(Spec{ID: id, URL: ts.URL + "/c.bin", Dir: dir, Name: "c.bin"})
	wait(t, d2, id, StatusDone)
	check(t, filepath.Join(dir, "c.bin"), s.data)
}

func TestChecksum(t *testing.T) {
	s := &server{data: blob(2 << 20)}
	ts := httptest.NewServer(s)
	defer ts.Close()
	sum := sha256.Sum256(s.data)
	dir := t.TempDir()
	d := New(t.TempDir())
	defer d.Close()
	good, _ := d.Add(Spec{URL: ts.URL + "/ok.bin", Dir: dir, Opts: Options{Checksum: "sha256:" + hex.EncodeToString(sum[:])}})
	if st := wait(t, d, good, StatusDone); !st.Verified {
		t.Error("not verified")
	}
	bad, _ := d.Add(Spec{URL: ts.URL + "/bad.bin", Dir: dir, Opts: Options{Checksum: strings.Repeat("0", 64)}})
	st := wait(t, d, bad, StatusFailed)
	if !strings.Contains(st.Err, "checksum") {
		t.Errorf("error %q", st.Err)
	}
}

func TestFatalStatus(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	defer ts.Close()
	d := New(t.TempDir())
	defer d.Close()
	id, _ := d.Add(Spec{URL: ts.URL + "/gone", Dir: t.TempDir()})
	st := wait(t, d, id, StatusFailed)
	if !strings.Contains(st.Err, "404") {
		t.Errorf("error %q", st.Err)
	}
}

func TestQueueAndNames(t *testing.T) {
	s := &server{data: blob(1 << 20), chunk: 64 << 10, delay: 20 * time.Millisecond}
	ts := httptest.NewServer(s)
	defer ts.Close()
	dir := t.TempDir()
	d := New(t.TempDir())
	defer d.Close()
	d.SetMaxActive(1)
	a, _ := d.Add(Spec{URL: ts.URL + "/same.zip", Dir: dir})
	b, _ := d.Add(Spec{URL: ts.URL + "/same.zip", Dir: dir})
	time.Sleep(100 * time.Millisecond)
	running := 0
	for _, st := range d.Stats() {
		if st.Status == StatusConnecting || st.Status == StatusDownloading {
			running++
		}
	}
	if running != 1 {
		t.Errorf("%d running with room for 1", running)
	}
	wait(t, d, a, StatusDone)
	wait(t, d, b, StatusDone)
	check(t, filepath.Join(dir, "same.zip"), s.data)
	check(t, filepath.Join(dir, "same (1).zip"), s.data)
}

func TestSpeedLimit(t *testing.T) {
	s := &server{data: blob(3 << 20)}
	ts := httptest.NewServer(s)
	defer ts.Close()
	d := New(t.TempDir())
	defer d.Close()
	d.Limit = rate.NewLimiter(rate.Limit(2<<20), 256<<10) // 2 MB/s
	start := time.Now()
	id, _ := d.Add(Spec{URL: ts.URL + "/l.bin", Dir: t.TempDir()})
	wait(t, d, id, StatusDone)
	if el := time.Since(start); el < 1200*time.Millisecond {
		t.Errorf("3 MB at 2 MB/s took %v", el)
	}
}

func TestRemoveDeletesPart(t *testing.T) {
	s := &server{data: blob(8 << 20), chunk: 64 << 10, delay: 10 * time.Millisecond}
	ts := httptest.NewServer(s)
	defer ts.Close()
	dir := t.TempDir()
	d := New(t.TempDir())
	defer d.Close()
	id, _ := d.Add(Spec{URL: ts.URL + "/r.bin", Dir: dir})
	wait(t, d, id, StatusDownloading)
	d.Remove(id, true)
	if d.Has(id) {
		t.Fatal("still there")
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 0 {
		t.Errorf("left %v", ents)
	}
}

// capped turns away more than max requests at once with 429, as servers
// limiting connections per address do.
type capped struct {
	*server
	max    int32
	now    atomic.Int32
	turned atomic.Int32
}

func (c *capped) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.now.Add(1) > c.max {
		c.now.Add(-1)
		c.turned.Add(1)
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return
	}
	defer c.now.Add(-1)
	c.server.ServeHTTP(w, r)
}

func TestServerConnectionCap(t *testing.T) {
	s := &server{data: blob(8 << 20), chunk: 64 << 10, delay: 3 * time.Millisecond}
	c := &capped{server: s, max: 2}
	ts := httptest.NewServer(c)
	defer ts.Close()
	dir := t.TempDir()
	d := New(t.TempDir())
	defer d.Close()
	id, _ := d.Add(Spec{URL: ts.URL + "/capped.bin", Dir: dir, Opts: Options{Connections: 8}})
	wait(t, d, id, StatusDone)
	check(t, filepath.Join(dir, "capped.bin"), s.data)
	first := c.turned.Load()
	if first == 0 {
		t.Fatal("never turned away")
	}
	// The next download from the host keeps to what it took.
	id2, _ := d.Add(Spec{URL: ts.URL + "/capped.bin", Dir: dir, Opts: Options{Connections: 8}})
	wait(t, d, id2, StatusDone)
	if again := c.turned.Load() - first; again > 1 {
		t.Errorf("turned away %d more times", again)
	}
}
