package engine

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/vaakian/hayate/internal/netenv"
	"github.com/vaakian/hayate/internal/probe"
)

// seed makes a 3 MiB file, a torrent of it and a client seeding it on
// loopback. It returns the magnet link (with the seeder's address in it)
// and the content.
func seed(t *testing.T) (magnet string, content []byte, mi *metainfo.MetaInfo) {
	t.Helper()
	dir := t.TempDir()
	content = make([]byte, 3<<20)
	rand.Read(content)
	if err := os.WriteFile(filepath.Join(dir, "payload.bin"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 256 << 10}
	if err := info.BuildFromFilePath(filepath.Join(dir, "payload.bin")); err != nil {
		t.Fatal(err)
	}
	mi = &metainfo.MetaInfo{}
	var err error
	mi.InfoBytes, err = bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	cfg := torrent.TestingConfig(t)
	cfg.DataDir = dir
	cfg.Seed = true
	cfg.NoDHT = true
	cfg.DisableUTP = true
	cfg.ListenHost = torrent.LoopbackListenHost
	cfg.MaxAllocPeerRequestDataPerConn = 1 << 20
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	tt, err := cl.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	<-tt.GotInfo()
	tt.VerifyData()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(cl.LocalPort()))
	magnet = fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=payload.bin&x.pe=%s", mi.HashInfoBytes().HexString(), addr)
	return magnet, content, mi
}

func newTestEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	state, downloads := t.TempDir(), t.TempDir()
	st := DefaultSettings(downloads)
	st.ExtraTrackers = false
	store, err := OpenStore(state, st)
	if err != nil {
		t.Fatal(err)
	}
	e := New(store, nil)
	e.fixed = &probe.Decision{Peer: netenv.Path{Kind: netenv.PathDefault}, Tracker: netenv.Path{Kind: netenv.PathDefault}}
	e.tweak = func(c *torrent.ClientConfig) {
		c.NoDHT = true
		c.DisableTrackers = true
		c.DisableIPv6 = true
	}
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e, downloads
}

func waitFor(t *testing.T, e *Engine, id string, want Status) TaskStats {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var last TaskStats
	for time.Now().Before(deadline) {
		for _, ts := range e.Sample().Tasks {
			if ts.ID == id {
				last = ts
				if ts.Status == want {
					return ts
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("task never got to %s: %+v", want, last)
	return last
}

func TestDownloadsMagnetOverOwnTCP(t *testing.T) {
	magnet, content, _ := seed(t)
	e, downloads := newTestEngine(t)
	id, err := e.AddMagnet(magnet, "")
	if err != nil {
		t.Fatal(err)
	}
	ts := waitFor(t, e, id, StatusSeeding)
	if ts.Done != int64(len(content)) || ts.Name != "payload.bin" {
		t.Fatalf("stats %+v", ts)
	}
	got, err := os.ReadFile(filepath.Join(downloads, "payload.bin"))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("content differs (%v)", err)
	}
	// The metainfo is kept, so the next launch needs no peers for it.
	if _, err := os.Stat(e.store.TorrentPath(id)); err != nil {
		t.Fatal("metainfo not saved:", err)
	}
	if f := e.Finished(); len(f) != 1 || f[0] != "payload.bin" {
		t.Fatalf("finished %v", f)
	}
	if _, err := e.AddMagnet(magnet, ""); err != ErrExists {
		t.Fatalf("second add: %v", err)
	}
}

func TestPauseResumeAndRemove(t *testing.T) {
	magnet, _, _ := seed(t)
	e, downloads := newTestEngine(t)
	id, err := e.AddMagnet(magnet, "")
	if err != nil {
		t.Fatal(err)
	}
	e.SetPaused(id, true)
	waitFor(t, e, id, StatusPaused)
	e.SetPaused(id, false)
	waitFor(t, e, id, StatusSeeding)
	if err := e.Remove(id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(downloads, "payload.bin")); !os.IsNotExist(err) {
		t.Fatal("files not deleted:", err)
	}
	if len(e.Sample().Tasks) != 0 || len(e.store.Get().Tasks) != 0 {
		t.Fatal("task not removed")
	}
}

func TestRemoveUnderRefusesEscapes(t *testing.T) {
	for _, n := range []string{"", ".", "..", "a/b", "../x"} {
		if err := removeUnder(t.TempDir(), n); err == nil {
			t.Fatalf("deleted %q", n)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, _ := OpenStore(dir, DefaultSettings("/tmp/dl"))
	s.Update(func(st *State) { st.Tasks = append(st.Tasks, TaskRecord{ID: "ab", Name: "x", Skip: []int{2}}) })
	if _, err := OpenStore(dir, DefaultSettings("/tmp/dl")); err != ErrLocked {
		t.Fatalf("second open: %v, want ErrLocked", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, _ := OpenStore(dir, DefaultSettings("/elsewhere"))
	st := s2.Get()
	if len(st.Tasks) != 1 || st.Tasks[0].Skip[0] != 2 || st.Settings.DownloadDir != "/tmp/dl" {
		t.Fatalf("state %+v", st)
	}
}

func TestAddTorrentURL(t *testing.T) {
	_, _, mi := seed(t)
	var buf bytes.Buffer
	mi.Write(&buf)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "magnet:?xt=urn:btih:"+strings.Repeat("ab", 20), http.StatusFound)
			return
		}
		w.Write(buf.Bytes())
	}))
	defer srv.Close()
	e, _ := newTestEngine(t)
	id, err := e.AddTorrentURL(t.Context(), srv.URL+"/x.torrent", "")
	if err != nil || id != mi.HashInfoBytes().HexString() {
		t.Fatalf("id %s err %v", id, err)
	}
	id, err = e.AddTorrentURL(t.Context(), srv.URL+"/redirect", "")
	if err != nil || id != strings.Repeat("ab", 20) {
		t.Fatalf("magnet redirect: id %s err %v", id, err)
	}
}
