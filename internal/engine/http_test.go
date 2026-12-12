package engine

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWebDownloadPersists(t *testing.T) {
	data := bytes.Repeat([]byte("hayate"), 2<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "notes.txt", time.Unix(1700000000, 0), bytes.NewReader(data))
	}))
	defer srv.Close()

	state, downloads := t.TempDir(), t.TempDir()
	st := DefaultSettings(downloads)
	st.SortByType = true
	store, _ := OpenStore(state, st)
	e := New(store, nil)
	e.Start()
	id, err := e.AddURL(t.Context(), srv.URL+"/files/notes.txt", AddOptions{LimitKBps: 0})
	if err != nil {
		t.Fatal(err)
	}
	ts := waitFor(t, e, id, StatusDone)
	if ts.Kind != KindHTTP || ts.Name != "notes.txt" || ts.Size != int64(len(data)) {
		t.Fatalf("%+v", ts)
	}
	file := filepath.Join(downloads, "Documents", "notes.txt")
	if b, _ := os.ReadFile(file); !bytes.Equal(b, data) {
		t.Fatal("file differs")
	}
	if got := e.Finished(); len(got) != 1 || got[0] != "notes.txt" {
		t.Errorf("finished %v", got)
	}
	e.Close()

	// After a relaunch the finished download is still listed.
	store2, _ := OpenStore(state, st)
	e2 := New(store2, nil)
	e2.Start()
	defer e2.Close()
	ts = waitFor(t, e2, id, StatusDone)
	if ts.File != file {
		t.Errorf("file %q", ts.File)
	}
	e2.Remove(id, true)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("file kept")
	}
	if len(store2.Get().Tasks) != 0 {
		t.Error("record kept")
	}
}

func TestWebLinkToTorrent(t *testing.T) {
	_, _, mi := seed(t)
	var buf bytes.Buffer
	mi.Write(&buf)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-bittorrent")
		w.Write(buf.Bytes())
	}))
	defer srv.Close()
	e, _ := newTestEngine(t)
	id, err := e.AddURL(t.Context(), srv.URL+"/get?id=1", AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := mi.HashInfoBytes().HexString()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snap := e.Sample()
		if len(snap.Tasks) == 1 && snap.Tasks[0].ID == want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("web task %s never became torrent %s: %+v", id, want, e.Sample().Tasks)
}
