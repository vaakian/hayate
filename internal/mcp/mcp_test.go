package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaakian/hayate/internal/control"
	"github.com/vaakian/hayate/internal/control/controltest"
)

// session is a client talking to a Server over pipes.
type session struct {
	t    *testing.T
	in   io.WriteCloser
	out  *bufio.Scanner
	fake *controltest.Fake
	n    int
	// notes are notifications received, by method.
	notes map[string][]json.RawMessage
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func start(t *testing.T, running bool) *session {
	dir, err := os.MkdirTemp("/tmp", "hzm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	fake := controltest.New()
	var srv *control.Server
	launch := func(context.Context) error {
		var err error
		srv, err = control.Serve(sock, fake, "1.0")
		return err
	}
	if running {
		launch(nil)
	}
	t.Cleanup(func() {
		if srv != nil {
			srv.Close()
		}
	})
	s := New(control.NewClient(sock), "1.0", "/tmp")
	s.Ready = launch
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() {
		s.Serve(context.Background(), inR, outW)
		outW.Close()
		close(done)
	}()
	t.Cleanup(func() {
		inW.Close()
		<-done
	})
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	return &session{t: t, in: inW, out: sc, fake: fake, notes: map[string][]json.RawMessage{}}
}

func (s *session) send(v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(s.in, "%s\n", b)
}

// request sends a request and returns its answer, keeping notifications.
func (s *session) request(method string, params any) message {
	s.t.Helper()
	s.n++
	id := s.n
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	for s.out.Scan() {
		var m message
		if err := json.Unmarshal(s.out.Bytes(), &m); err != nil {
			s.t.Fatalf("bad message %s", s.out.Bytes())
		}
		if m.Method != "" {
			s.notes[m.Method] = append(s.notes[m.Method], m.Params)
			continue
		}
		if string(m.ID) == fmt.Sprint(id) {
			return m
		}
	}
	s.t.Fatalf("no answer to %s", method)
	return message{}
}

func (s *session) init(version string) map[string]any {
	m := s.request("initialize", map[string]any{"protocolVersion": version, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "1"}})
	var r map[string]any
	json.Unmarshal(m.Result, &r)
	s.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return r
}

type toolResult struct {
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	Structured json.RawMessage `json:"structuredContent"`
	IsError    bool            `json:"isError"`
}

func (s *session) call(name string, args any, meta ...any) toolResult {
	s.t.Helper()
	p := map[string]any{"name": name, "arguments": args}
	if len(meta) > 0 {
		p["_meta"] = meta[0]
	}
	m := s.request("tools/call", p)
	if m.Error != nil {
		s.t.Fatalf("%s: %v", name, m.Error.Message)
	}
	var r toolResult
	json.Unmarshal(m.Result, &r)
	return r
}

func TestHandshake(t *testing.T) {
	s := start(t, true)
	r := s.init("2025-06-18")
	if r["protocolVersion"] != "2025-06-18" || r["instructions"] == "" {
		t.Fatalf("initialize %v", r)
	}
	if r := start(t, true).init("1999-01-01"); r["protocolVersion"] != Versions[0] {
		t.Errorf("unknown version answered with %v", r["protocolVersion"])
	}
	m := s.request("tools/list", nil)
	var l struct {
		Tools []struct {
			Name        string         `json:"name"`
			InputSchema map[string]any `json:"inputSchema"`
			Annotations map[string]any `json:"annotations"`
		} `json:"tools"`
	}
	json.Unmarshal(m.Result, &l)
	if len(l.Tools) != len(handlers) {
		t.Fatalf("%d tools, %d handlers", len(l.Tools), len(handlers))
	}
	for _, tl := range l.Tools {
		if handlers[tl.Name] == nil || tl.InputSchema["type"] != "object" || tl.Annotations["readOnlyHint"] == nil {
			t.Errorf("tool %s: %v", tl.Name, tl)
		}
	}
	if m := s.request("ping", nil); m.Error != nil {
		t.Error("ping", m.Error)
	}
	if m := s.request("resources/list", nil); m.Error == nil || m.Error.Code != codeNoMethod {
		t.Errorf("unknown method: %+v", m)
	}
	if m := s.request("tools/call", map[string]any{"name": "format_disk"}); m.Error == nil {
		t.Error("unknown tool answered")
	}
}

func TestAddAndFolders(t *testing.T) {
	s := start(t, true)
	s.init("2025-06-18")
	r := s.call("add_downloads", map[string]any{"sources": []string{"https://x/a.iso"}, "dir": "isos", "connections": 4, "seeding": "none"})
	if r.IsError || len(r.Structured) == 0 {
		t.Fatalf("add: %+v", r)
	}
	if o := s.fake.Opts["h-new1"]; o.Dir != "/tmp/dl/isos" || o.HTTP.Connections != 4 || *o.SeedRatio != 0 {
		t.Errorf("options %+v", o)
	}
	for _, dir := range []string{"/etc", "/tmp/Library/LaunchAgents", "../../etc"} {
		if r := s.call("add_downloads", map[string]any{"sources": []string{"https://x/b"}, "dir": dir}); !r.IsError {
			t.Errorf("saved into %s", dir)
		}
	}
	if r := s.call("add_downloads", map[string]any{"sources": []string{"https://x/b"}, "folder": "x"}); !r.IsError || !strings.Contains(r.Content[0].Text, "folder") {
		t.Errorf("unknown argument: %+v", r)
	}
}

func TestOldProtocolHasNoStructuredContent(t *testing.T) {
	s := start(t, true)
	s.init("2024-11-05")
	r := s.call("list_downloads", map[string]any{"status": "complete"})
	if len(r.Structured) != 0 || !strings.Contains(r.Content[0].Text, "abd456") || strings.Contains(r.Content[0].Text, "abc123") {
		t.Fatalf("%+v", r)
	}
}

func TestRemoveNeedsPermission(t *testing.T) {
	s := start(t, true)
	s.init("2025-06-18")
	if r := s.call("remove_downloads", map[string]any{"ids": []string{"abd"}, "delete_files": true}); !r.IsError || len(s.fake.Removed) != 0 {
		t.Fatalf("deleted without permission: %+v", r)
	}
	if r := s.call("remove_downloads", map[string]any{"ids": []string{"abd"}}); r.IsError || s.fake.Removed["abd456"] {
		t.Fatalf("remove keeping files: %+v %v", r, s.fake.Removed)
	}
	s.fake.Config.AgentsMayDelete = true
	if r := s.call("remove_downloads", map[string]any{"ids": []string{"abc"}, "delete_files": true}); r.IsError || !s.fake.Removed["abc123"] {
		t.Fatalf("remove deleting: %+v", r)
	}
}

func TestOptionsAndFiles(t *testing.T) {
	s := start(t, true)
	s.init("2025-06-18")
	r := s.call("set_download_options", map[string]any{"id": "abc", "limit_kbps": 100, "sequential": true, "only_files": []int{1}})
	if r.IsError || !strings.Contains(r.Content[0].Text, `"wanted_files": [`) {
		t.Fatalf("%+v", r)
	}
	if o := s.fake.Opts["abc123"]; o.LimitKBps != 100 || !o.Sequential || s.fake.FileList[0].Wanted || !s.fake.FileList[1].Wanted {
		t.Errorf("options %+v files %+v", o, s.fake.FileList)
	}
	if r := s.call("set_download_options", map[string]any{"id": "abc"}); !r.IsError {
		t.Error("nothing to change succeeded")
	}
	if r := s.call("set_downloads_state", map[string]any{"ids": []string{"all"}, "state": "paused"}); r.IsError || len(s.fake.PausedIDs) != 3 {
		t.Errorf("pause all: %+v", r)
	}
}

func TestWait(t *testing.T) {
	s := start(t, true)
	s.init("2025-06-18")
	go func() {
		time.Sleep(1200 * time.Millisecond)
		s.fake.Mu.Lock()
		s.fake.TaskList[0].Status, s.fake.TaskList[0].Done = "seeding", 100
		s.fake.Mu.Unlock()
	}()
	r := s.call("wait_for_downloads", map[string]any{"ids": []string{"abc", "h-0011"}, "timeout_seconds": 10}, map[string]any{"progressToken": "p"})
	var out struct {
		Finished bool `json:"finished"`
	}
	json.Unmarshal(r.Structured, &out)
	if r.IsError || !out.Finished || len(s.notes["notifications/progress"]) < 2 {
		t.Fatalf("wait: %+v, %d progress", r, len(s.notes["notifications/progress"]))
	}
	s.fake.TaskList[1].Status = "downloading"
	r = s.call("wait_for_downloads", map[string]any{"ids": []string{"abd"}, "timeout_seconds": 1})
	json.Unmarshal(r.Structured, &out)
	if r.IsError || out.Finished {
		t.Fatalf("timeout: %+v", r)
	}
}

func TestCancel(t *testing.T) {
	s := start(t, true)
	s.init("2025-06-18")
	s.n++
	s.send(map[string]any{"jsonrpc": "2.0", "id": s.n, "method": "tools/call",
		"params": map[string]any{"name": "wait_for_downloads", "arguments": map[string]any{"ids": []string{"abc"}, "timeout_seconds": 600}}})
	time.Sleep(100 * time.Millisecond)
	s.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": s.n}})
	// The next answer is the ping's: the cancelled call says nothing.
	start := time.Now()
	if m := s.request("ping", nil); m.Error != nil || time.Since(start) > 3*time.Second {
		t.Fatalf("ping after cancel: %+v", m)
	}
}

func TestStartsTheApp(t *testing.T) {
	s := start(t, false)
	s.init("2025-06-18")
	if r := s.call("get_settings", map[string]any{}); r.IsError || !strings.Contains(r.Content[0].Text, "download_dir") {
		t.Fatalf("%+v", r)
	}
}
