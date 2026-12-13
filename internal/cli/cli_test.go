package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaakian/hayate/internal/control"
	"github.com/vaakian/hayate/internal/control/controltest"
	"github.com/vaakian/hayate/internal/engine"
)

// app is a fake app behind a socket, started at once or by launch.
type app struct {
	t      *testing.T
	sock   string
	fake   *controltest.Fake
	srv    *control.Server
	starts int
}

func newApp(t *testing.T, running bool) *app {
	dir, err := os.MkdirTemp("/tmp", "hzc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	a := &app{t: t, sock: filepath.Join(dir, "s"), fake: controltest.New()}
	if running {
		a.start()
	}
	t.Cleanup(func() {
		if a.srv != nil {
			a.srv.Close()
		}
	})
	return a
}

func (a *app) start() error {
	a.starts++
	s, err := control.Serve(a.sock, a.fake, "1.2.3")
	a.srv = s
	return err
}

// run runs a command line, with stdin, as on a terminal when tty.
func (a *app) run(stdin string, tty bool, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	env := Env{
		Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb, Socket: a.sock,
		Version: "1.2.3", Launch: a.start, Interactive: tty,
	}
	code := Main(args, env)
	return code, out.String(), errb.String()
}

func TestDispatch(t *testing.T) {
	env := Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Socket: "/tmp/none"}
	for args, want := range map[string]bool{
		"":                    false,
		"--background":        false,
		"-psn_0_123":          false,
		"/tmp/x.torrent":      false,
		"magnet:?xt=urn":      false,
		"ls":                  true,
		"frobnicate":          true, // a mistake, not a reason to open a window
		"--help":              true,
		"https://example.com": false,
	} {
		var argv []string
		if args != "" {
			argv = []string{args}
		}
		if _, ok := Dispatch(argv, env); ok != want {
			t.Errorf("%q dispatched %v", args, ok)
		}
	}
}

func TestNotRunning(t *testing.T) {
	a := newApp(t, false)
	if code, _, errs := a.run("", false, "ls"); code != ExitNotRunning || !strings.Contains(errs, "not running") || a.starts != 0 {
		t.Fatalf("ls: %d %q, %d starts", code, errs, a.starts)
	}
	// Adding starts the app.
	code, out, errs := a.run("", false, "add", "https://example.com/a.iso")
	if code != ExitOK || a.starts != 1 || strings.TrimSpace(out) != "h-new1" {
		t.Fatalf("add: %d %q %q, %d starts", code, out, errs, a.starts)
	}
	t.Setenv("HAYATE_NO_LAUNCH", "1")
	a.srv.Close()
	a.srv = nil
	if code, _, _ := a.run("", false, "add", "https://example.com/b.iso"); code != ExitNotRunning || a.starts != 1 {
		t.Fatalf("HAYATE_NO_LAUNCH: %d, %d starts", code, a.starts)
	}
}

func TestList(t *testing.T) {
	a := newApp(t, true)
	code, out, _ := a.run("", false, "ls")
	if code != 0 || !strings.Contains(out, "abc123") || !strings.Contains(out, "file.zip") || !strings.Contains(out, "ID") {
		t.Fatalf("ls: %d\n%s", code, out)
	}
	_, out, _ = a.run("", false, "ls", "-s", "done", "-q")
	if out != "abd456\nh-0011aabb\n" {
		t.Errorf("ls -s done -q: %q", out)
	}
	_, out, _ = a.run("", false, "ls", "--json", "-s", "downloading")
	if !strings.Contains(out, `"id": "abc123"`) || strings.Contains(out, "abd456") {
		t.Errorf("json: %s", out)
	}
}

func TestInfo(t *testing.T) {
	a := newApp(t, true)
	code, out, _ := a.run("", false, "info", "abc")
	if code != 0 || !strings.Contains(out, "/tmp/dl/ubuntu.iso") || !strings.Contains(out, "Files") || !strings.Contains(out, "[x]") {
		t.Fatalf("info: %d\n%s", code, out)
	}
	if code, _, errs := a.run("", false, "info", "ab"); code != ExitNotFound || !strings.Contains(errs, "2 downloads") {
		t.Errorf("ambiguous: %d %q", code, errs)
	}
	if code, _, _ := a.run("", false, "info"); code != ExitUsage {
		t.Errorf("no id: %d", code)
	}
}

func TestAddFlags(t *testing.T) {
	a := newApp(t, true)
	wd, _ := os.Getwd()
	code, _, errs := a.run("", false, "add", "https://example.com/a.iso",
		"-d", "rel", "-l", "5M", "-c", "4", "-H", "Referer: https://example.com", "--seed", "forever", "--sequential")
	if code != 0 {
		t.Fatalf("add: %d %s", code, errs)
	}
	o := a.fake.Opts["h-new1"]
	if o.Dir != filepath.Join(wd, "rel") || o.LimitKBps != 5120 || o.HTTP.Connections != 4 ||
		o.HTTP.Header["Referer"] != "https://example.com" || *o.SeedRatio != -1 || !o.Sequential {
		t.Fatalf("options %+v", o)
	}
	a.run("", false, "add", "-o", "sub/name.iso", "https://example.com/b.iso")
	if o := a.fake.Opts["h-new2"]; o.Dir != filepath.Join(wd, "sub") || o.Name != "name.iso" {
		t.Errorf("-o: %+v", o)
	}
	// Links from stdin, and a failure among them.
	code, out, errs := a.run("https://x/1\n# a comment\n\nbad one\nmagnet:exists\n", false, "add", "-")
	if code != ExitFailed || out != "h-new3\nabc123\n" || !strings.Contains(errs, "bad one") || !strings.Contains(errs, "added already") {
		t.Errorf("stdin: %d %q %q", code, out, errs)
	}
	if code, _, _ := a.run("", false, "add", "/no/such/file.torrent"); code != ExitUsage {
		t.Errorf("missing file: %d", code)
	}
	if code, _, _ := a.run("", false, "add", "-l", "fast", "https://x"); code != ExitUsage {
		t.Errorf("bad limit: %d", code)
	}
}

func TestGetWaits(t *testing.T) {
	a := newApp(t, true)
	// The engine lists a download as it adds it; this one finishes a
	// moment later.
	a.fake.TaskList = append(a.fake.TaskList, engine.TaskStats{ID: "h-new1", Name: "a.iso", Dir: "/tmp/dl", Kind: engine.KindHTTP, Status: engine.StatusDownloading})
	go func() {
		time.Sleep(1200 * time.Millisecond)
		a.fake.Mu.Lock()
		a.fake.TaskList[3].Status, a.fake.TaskList[3].File = engine.StatusDone, "/tmp/dl/a.iso"
		a.fake.Mu.Unlock()
	}()
	code, out, errs := a.run("", false, "get", "https://example.com/a.iso")
	if code != ExitOK || out != "/tmp/dl/a.iso\n" {
		t.Fatalf("get: %d %q %q", code, out, errs)
	}
	code, _, errs = a.run("", false, "wait", "-t", "1500ms", "abc")
	if code != ExitTimeout || !strings.Contains(errs, "timed out") {
		t.Errorf("wait timeout: %d %q", code, errs)
	}
}

func TestRemove(t *testing.T) {
	a := newApp(t, true)
	if code, _, _ := a.run("", false, "rm", "--delete", "abd"); code != ExitUsage || len(a.fake.Removed) != 0 {
		t.Fatalf("deleted without asking: %d", code)
	}
	if code, _, _ := a.run("n\n", true, "rm", "--delete", "abd"); code != 0 || len(a.fake.Removed) != 0 {
		t.Fatalf("deleted on no: %d", code)
	}
	if code, _, _ := a.run("y\n", true, "rm", "--delete", "abd"); code != 0 || !a.fake.Removed["abd456"] {
		t.Fatalf("not deleted on yes: %d %v", code, a.fake.Removed)
	}
	if code, _, _ := a.run("", false, "rm", "h-"); code != 0 || a.fake.Removed["h-0011aabb"] {
		t.Fatalf("rm keeps files: %v", a.fake.Removed)
	}
}

func TestPauseSetFiles(t *testing.T) {
	a := newApp(t, true)
	if code, _, errs := a.run("", false, "pause", "all"); code != 0 || !strings.Contains(errs, "Paused 3") {
		t.Fatalf("pause: %d %q", code, errs)
	}
	if code, _, _ := a.run("", false, "set", "abc", "-l", "300", "--sequential"); code != 0 {
		t.Fatalf("set: %d", code)
	}
	if o := a.fake.Opts["abc123"]; o.LimitKBps != 300 || !o.Sequential {
		t.Errorf("set: %+v", o)
	}
	if code, _, _ := a.run("", false, "set", "abc"); code != ExitUsage {
		t.Errorf("set nothing: %d", code)
	}
	code, out, _ := a.run("", false, "files", "abc", "--only", "0,2")
	if code != 0 || !strings.Contains(out, "1  [ ]") || !strings.Contains(out, "2  [x]") {
		t.Errorf("files: %d\n%s", code, out)
	}
}

func TestLimitAndSettings(t *testing.T) {
	a := newApp(t, true)
	code, out, _ := a.run("", false, "limit", "5M", "500K")
	if code != 0 || out != "download 5 MB/s, upload 500 KB/s\n" || a.fake.Config.MaxDownKBps != 5120 {
		t.Fatalf("limit: %d %q", code, out)
	}
	a.run("", false, "limit", "off")
	if a.fake.Config.MaxDownKBps != 0 || a.fake.Config.MaxUpKBps != 500 {
		t.Errorf("limit off: %+v", a.fake.Config)
	}
	code, _, errs := a.run("", false, "settings", "mode=direct", "max_active=4", "sort_by_type=true", "max_up_kbps=1M")
	if code != 0 || a.fake.Config.Mode != "direct" || a.fake.Config.MaxActive != 4 || !a.fake.Config.SortByType || a.fake.Config.MaxUpKBps != 1024 {
		t.Fatalf("settings: %d %q %+v", code, errs, a.fake.Config)
	}
	for _, bad := range []string{"colour=red", "max_active", "seed=maybe"} {
		if code, _, _ := a.run("", false, "settings", bad); code != ExitUsage {
			t.Errorf("%s: %d", bad, code)
		}
	}
	_, out, _ = a.run("", false, "settings")
	if !strings.Contains(out, `indexers`) || strings.Contains(out, "secret") {
		t.Errorf("settings show keys:\n%s", out)
	}
}

func TestSearchAdd(t *testing.T) {
	a := newApp(t, true)
	code, out, _ := a.run("", false, "search", "linux")
	if code != 0 || !strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Fatalf("search: %d\n%s", code, out)
	}
	code, out, _ = a.run("", false, "search", "--add", "1", "linux")
	if code != 0 || out != "h-new1\n" || a.fake.Added[0] != "magnet:?xt=urn:btih:aa" {
		t.Fatalf("search --add: %d %q %v", code, out, a.fake.Added)
	}
}

func TestParse(t *testing.T) {
	for in, want := range map[string]int{"0": 0, "off": 0, "500": 500, "500K": 500, "5M": 5120, "1.5m": 1536, "1G": 1 << 20, "2MB/s": 2048} {
		if got, err := parseRate(in); err != nil || got != want {
			t.Errorf("parseRate(%q) = %d, %v", in, got, err)
		}
	}
	if _, err := parseRate("-1"); err == nil {
		t.Error("-1 accepted")
	}
	got, err := parseList("0, 2,5-7")
	if err != nil || len(got) != 5 || got[4] != 7 {
		t.Errorf("parseList %v %v", got, err)
	}
	for _, bad := range []string{"a", "3-1", "-2"} {
		if _, err := parseList(bad); err == nil {
			t.Errorf("parseList(%q) accepted", bad)
		}
	}
}

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	in, err := Install(dir, []string{dir})
	if err != nil || in.Link != filepath.Join(dir, "hayate") || !in.OnPath {
		t.Fatalf("%+v %v", in, err)
	}
	if _, err := os.Stat(in.Link); err != nil {
		t.Fatal(err)
	}
	// Again replaces the link; a file in the way is left alone.
	if _, err := Install(dir, nil); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, "hayate"), []byte("mine"), 0o755)
	if _, err := Install(other, nil); err == nil {
		t.Fatal("replaced a file")
	}
}

func TestHelp(t *testing.T) {
	a := newApp(t, false)
	code, out, _ := a.run("", false, "help")
	if code != 0 || !strings.Contains(out, "mcp") || !strings.Contains(out, "Exit codes") {
		t.Fatalf("help: %d %q", code, out)
	}
	code, _, errs := a.run("", false, "help", "add")
	if code != 0 || !strings.Contains(errs, "-checksum") {
		t.Errorf("help add: %d %q", code, errs)
	}
	if code, _, _ := a.run("", false, "nope"); code != ExitUsage {
		t.Errorf("unknown: %d", code)
	}
}
