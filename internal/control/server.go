package control

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/httpdl"
	"github.com/vaakian/hayate/internal/probe"
	"github.com/vaakian/hayate/internal/search"
)

// Engine is what the server needs of the engine; tests give a fake.
type Engine interface {
	Sample() engine.Snapshot
	Add(ctx context.Context, src string, o engine.AddOptions) (string, error)
	SetPaused(id string, paused bool)
	Remove(id string, deleteFiles bool) error
	SetTaskOptions(id string, o engine.AddOptions)
	TaskOptions(id string) engine.AddOptions
	SetFileWanted(id string, index int, wanted bool)
	Files(id string) []engine.FileInfo
	Peers(id string) []engine.PeerInfo
	Trackers(id string) []engine.TrackerInfo
	HTTPDetail(id string) (httpdl.Stats, bool)
	Settings() engine.Settings
	SetSettings(engine.Settings)
	Reprobe()
	Search(ctx context.Context, query string) search.Outcome
}

// Server serves the API on a Unix socket.
type Server struct {
	eng     Engine
	version string
	path    string
	ln      net.Listener
	srv     *http.Server
	// mu makes read-modify-writes whole: settings, a task's options.
	mu sync.Mutex
}

// DefaultSocket is where the app listens: $HAYATE_SOCKET, or hayate.sock
// in the app's data folder.
func DefaultSocket() string {
	if p := os.Getenv("HAYATE_SOCKET"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = filepath.Join(os.Getenv("HOME"), "Library", "Application Support")
	}
	return filepath.Join(dir, "Hayate", "hayate.sock")
}

// Serve listens on path and serves eng. The caller must own the engine's
// data folder (engine.OpenStore locks it), so a socket left at path is a
// dead process's and is replaced.
func Serve(path string, eng Engine, version string) (*Server, error) {
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// Only the user: the API adds downloads anywhere they can write.
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	s := &Server{eng: eng, version: version, path: path, ln: ln}
	s.srv = &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go s.srv.Serve(ln)
	return s, nil
}

// Close stops serving and removes the socket.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := s.srv.Shutdown(ctx)
	os.Remove(s.path)
	return err
}

// Handler routes the API.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /v1/status", s.status)
	m.HandleFunc("GET /v1/tasks", s.list)
	m.HandleFunc("POST /v1/tasks", s.add)
	m.HandleFunc("POST /v1/tasks/pause", s.pause(true))
	m.HandleFunc("POST /v1/tasks/resume", s.pause(false))
	m.HandleFunc("POST /v1/tasks/remove", s.remove)
	m.HandleFunc("GET /v1/tasks/{id}", s.detail)
	m.HandleFunc("PATCH /v1/tasks/{id}", s.setOptions)
	m.HandleFunc("PUT /v1/tasks/{id}/files", s.setFiles)
	m.HandleFunc("GET /v1/settings", s.settings)
	m.HandleFunc("PATCH /v1/settings", s.setSettings)
	m.HandleFunc("POST /v1/reprobe", s.reprobe)
	m.HandleFunc("GET /v1/search", s.search)
	return m
}

// httpError is an error with its status.
type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

func errorf(code int, format string, args ...any) error {
	return &httpError{code, fmt.Sprintf(format, args...)}
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		code := http.StatusInternalServerError
		var he *httpError
		if errors.As(err, &he) {
			code = he.code
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(v)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errorf(http.StatusBadRequest, "bad request: %v", err)
	}
	return nil
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	snap := s.eng.Sample()
	st := Status{API: API, Version: s.version, DownRate: snap.Down, UpRate: snap.Up, Counts: map[string]int{}}
	for _, t := range snap.Tasks {
		st.Counts[string(t.Status)]++
	}
	st.Network = network(snap)
	reply(w, st, nil)
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	snap := s.eng.Sample()
	ids := r.URL.Query()["id"]
	out := []Task{}
	for _, t := range snap.Tasks {
		if len(ids) == 0 || slices.Contains(ids, t.ID) {
			out = append(out, task(t))
		}
	}
	reply(w, out, nil)
}

// resolve finds the task an ID or unique prefix of one names.
func resolve(snap engine.Snapshot, ref string) (engine.TaskStats, error) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if ref == "" {
		return engine.TaskStats{}, errorf(http.StatusBadRequest, "no download named")
	}
	var found []engine.TaskStats
	for _, t := range snap.Tasks {
		if t.ID == ref {
			return t, nil
		}
		if strings.HasPrefix(t.ID, ref) {
			found = append(found, t)
		}
	}
	switch len(found) {
	case 0:
		return engine.TaskStats{}, errorf(http.StatusNotFound, "no download %q", ref)
	case 1:
		return found[0], nil
	}
	return engine.TaskStats{}, errorf(http.StatusConflict, "%q names %d downloads; give more of the ID", ref, len(found))
}

// resolveAll resolves refs, "all" naming every download.
func resolveAll(snap engine.Snapshot, refs []string) ([]string, error) {
	var ids []string
	for _, ref := range refs {
		if strings.EqualFold(ref, "all") {
			ids = ids[:0]
			for _, t := range snap.Tasks {
				ids = append(ids, t.ID)
			}
			return ids, nil
		}
		t, err := resolve(snap, ref)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, t.ID) {
			ids = append(ids, t.ID)
		}
	}
	if len(ids) == 0 && len(refs) == 0 {
		return nil, errorf(http.StatusBadRequest, "no download named")
	}
	return ids, nil
}

func (s *Server) detail(w http.ResponseWriter, r *http.Request) {
	ts, err := resolve(s.eng.Sample(), r.PathValue("id"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, s.describe(ts), nil)
}

// describe gathers everything about a task.
func (s *Server) describe(ts engine.TaskStats) Detail {
	d := Detail{Task: task(ts), Resumable: ts.Resumable, Verified: ts.Verified}
	o := s.eng.TaskOptions(ts.ID)
	d.Options = Options{LimitKBps: o.LimitKBps}
	if ts.Kind == engine.KindHTTP {
		d.Options.Connections = o.HTTP.Connections
		d.Options.Checksum = o.HTTP.Checksum
		for k := range o.HTTP.Header {
			d.Options.HeaderNames = append(d.Options.HeaderNames, k)
		}
		slices.Sort(d.Options.HeaderNames)
		if hs, ok := s.eng.HTTPDetail(ts.ID); ok {
			for _, p := range hs.Paths {
				d.Routes = append(d.Routes, Route{Path: p.Path, Connections: p.Conns, Rate: p.Rate, Bytes: p.Bytes})
			}
		}
		return d
	}
	d.Options.Sequential = o.Sequential
	d.Options.Seeding = SeedingName(o.SeedRatio)
	for _, f := range s.eng.Files(ts.ID) {
		d.Files = append(d.Files, File{Index: f.Index, Path: f.Path, Size: f.Size, Done: f.Done, Wanted: f.Wanted})
	}
	peers := s.eng.Peers(ts.ID)
	slices.SortFunc(peers, func(a, b engine.PeerInfo) int { return cmp.Compare(b.Down, a.Down) })
	for _, p := range peers[:min(len(peers), 50)] {
		d.TopPeers = append(d.TopPeers, Peer{Addr: p.Addr, Client: p.Client, Network: p.Network, Source: p.Source, DownRate: p.Down, UpRate: p.Up, Progress: p.Progress})
	}
	for _, t := range s.eng.Trackers(ts.ID) {
		d.Trackers = append(d.Trackers, Tracker{URL: t.URL, OK: t.OK, Error: t.Err, At: t.At})
	}
	return d
}

// Links splits text into what to add, one per line, unwrapping
// hayate://add?url=… links.
func Links(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "hayate:") {
			u, err := url.Parse(line)
			if err != nil {
				continue
			}
			for _, v := range u.Query()["url"] {
				if v = strings.TrimSpace(v); v != "" {
					out = append(out, v)
				}
			}
			continue
		}
		out = append(out, line)
	}
	return out
}

func (s *Server) add(w http.ResponseWriter, r *http.Request) {
	var req AddRequest
	if err := decode(r, &req); err != nil {
		reply(w, nil, err)
		return
	}
	o, err := addOptions(req)
	if err != nil {
		reply(w, nil, err)
		return
	}
	var srcs []string
	for _, src := range req.Sources {
		srcs = append(srcs, Links(src)...)
	}
	if len(srcs) == 0 {
		reply(w, nil, errorf(http.StatusBadRequest, "nothing to add"))
		return
	}
	if o.Name != "" && len(srcs) > 1 {
		reply(w, nil, errorf(http.StatusBadRequest, "a name is for one download, not %d", len(srcs)))
		return
	}
	out := []Added{}
	for _, src := range srcs {
		a := Added{Source: src}
		id, err := s.eng.Add(r.Context(), src, o)
		a.ID = id
		switch {
		case errors.Is(err, engine.ErrExists):
			a.Existing = true
		case err != nil:
			a.Error = err.Error()
		}
		out = append(out, a)
	}
	reply(w, out, nil)
}

func addOptions(req AddRequest) (engine.AddOptions, error) {
	o := engine.AddOptions{Dir: req.Dir, Name: strings.TrimSpace(req.Name), LimitKBps: req.LimitKBps, Paused: req.Paused, Sequential: req.Sequential}
	if o.Dir != "" && !filepath.IsAbs(o.Dir) {
		return o, errorf(http.StatusBadRequest, "dir %q is not an absolute path", o.Dir)
	}
	if req.LimitKBps < 0 {
		return o, errorf(http.StatusBadRequest, "limit_kbps can't be negative")
	}
	if req.Connections < 0 || req.Connections > 32 {
		return o, errorf(http.StatusBadRequest, "connections: 1 to 32")
	}
	o.HTTP = httpdl.Options{Connections: req.Connections, Checksum: strings.TrimSpace(req.Checksum), Header: req.Headers}
	if o.HTTP.Checksum != "" {
		if _, _, err := httpdl.ParseChecksum(o.HTTP.Checksum); err != nil {
			return o, errorf(http.StatusBadRequest, "%v", err)
		}
	}
	seed, err := ParseSeeding(req.Seeding)
	if err != nil {
		return o, errorf(http.StatusBadRequest, "%v", err)
	}
	o.SeedRatio = seed
	return o, nil
}

func (s *Server) pause(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req IDsRequest
		if err := decode(r, &req); err != nil {
			reply(w, nil, err)
			return
		}
		ids, err := resolveAll(s.eng.Sample(), req.IDs)
		if err != nil {
			reply(w, nil, err)
			return
		}
		for _, id := range ids {
			s.eng.SetPaused(id, paused)
		}
		reply(w, IDsResult{IDs: ids}, nil)
	}
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	var req IDsRequest
	if err := decode(r, &req); err != nil {
		reply(w, nil, err)
		return
	}
	if slices.ContainsFunc(req.IDs, func(id string) bool { return strings.EqualFold(id, "all") }) {
		reply(w, nil, errorf(http.StatusBadRequest, "remove downloads by ID, not all at once"))
		return
	}
	ids, err := resolveAll(s.eng.Sample(), req.IDs)
	if err != nil {
		reply(w, nil, err)
		return
	}
	var errs []error
	for _, id := range ids {
		if err := s.eng.Remove(id, req.DeleteFiles); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
		}
	}
	reply(w, IDsResult{IDs: ids}, errors.Join(errs...))
}

func (s *Server) setOptions(w http.ResponseWriter, r *http.Request) {
	var p OptionsPatch
	if err := decode(r, &p); err != nil {
		reply(w, nil, err)
		return
	}
	ts, err := resolve(s.eng.Sample(), r.PathValue("id"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	s.mu.Lock()
	o := s.eng.TaskOptions(ts.ID)
	if p.Connections != nil {
		if *p.Connections < 1 || *p.Connections > 32 {
			err = errorf(http.StatusBadRequest, "connections: 1 to 32")
		}
		o.HTTP.Connections = *p.Connections
	}
	if p.LimitKBps != nil {
		if *p.LimitKBps < 0 {
			err = errorf(http.StatusBadRequest, "limit_kbps can't be negative")
		}
		o.LimitKBps = *p.LimitKBps
	}
	if p.Sequential != nil {
		o.Sequential = *p.Sequential
	}
	if p.Seeding != nil {
		seed, serr := ParseSeeding(*p.Seeding)
		if serr != nil {
			err = errorf(http.StatusBadRequest, "%v", serr)
		}
		o.SeedRatio = seed
	}
	if err == nil {
		s.eng.SetTaskOptions(ts.ID, o)
	}
	s.mu.Unlock()
	if err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, s.describe(ts), nil)
}

func (s *Server) setFiles(w http.ResponseWriter, r *http.Request) {
	var req FilesRequest
	if err := decode(r, &req); err != nil {
		reply(w, nil, err)
		return
	}
	ts, err := resolve(s.eng.Sample(), r.PathValue("id"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	files := s.eng.Files(ts.ID)
	if len(files) == 0 {
		reply(w, nil, errorf(http.StatusConflict, "%s has no files to choose yet (a web download, or a magnet still fetching its metadata)", ts.ID))
		return
	}
	want := map[int]bool{}
	for _, f := range files {
		want[f.Index] = f.Wanted
	}
	check := func(ix []int) error {
		for _, i := range ix {
			if _, ok := want[i]; !ok {
				return errorf(http.StatusBadRequest, "no file %d: indexes run 0 to %d", i, len(files)-1)
			}
		}
		return nil
	}
	if err := errors.Join(check(req.Want), check(req.Skip), check(req.Only)); err != nil {
		reply(w, nil, err)
		return
	}
	if req.Only != nil {
		for i := range want {
			want[i] = slices.Contains(req.Only, i)
		}
	}
	for _, i := range req.Want {
		want[i] = true
	}
	for _, i := range req.Skip {
		want[i] = false
	}
	for _, f := range files {
		if want[f.Index] != f.Wanted {
			s.eng.SetFileWanted(ts.ID, f.Index, want[f.Index])
		}
	}
	reply(w, s.describe(ts), nil)
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	reply(w, settings(s.eng.Settings()), nil)
}

func settings(st engine.Settings) Settings {
	out := Settings{
		DownloadDir: st.DownloadDir, MaxDownKBps: st.MaxDownKBps, MaxUpKBps: st.MaxUpKBps,
		Seed: st.Seed, SeedRatio: st.SeedRatio, Mode: string(st.Mode), MaxActive: st.Active(),
		Connections: st.Conns(), SortByType: st.SortByType, KeepAwake: st.KeepAwake,
		ExtraTrackers: st.ExtraTrackers, Archive: st.Archive, AgentsMayDelete: st.AgentsMayDelete,
	}
	for _, ix := range st.Indexers {
		out.Indexers = append(out.Indexers, ix.Name)
	}
	return out
}

func (s *Server) setSettings(w http.ResponseWriter, r *http.Request) {
	var p SettingsPatch
	if err := decode(r, &p); err != nil {
		reply(w, nil, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := patchSettings(s.eng.Settings(), p)
	if err != nil {
		reply(w, nil, err)
		return
	}
	s.eng.SetSettings(st)
	reply(w, settings(st), nil)
}

func patchSettings(st engine.Settings, p SettingsPatch) (engine.Settings, error) {
	bad := func(format string, args ...any) (engine.Settings, error) {
		return st, errorf(http.StatusBadRequest, format, args...)
	}
	if p.DownloadDir != nil {
		dir := *p.DownloadDir
		if !filepath.IsAbs(dir) {
			return bad("download_dir %q is not an absolute path", dir)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return bad("download_dir: %v", err)
		}
		st.DownloadDir = dir
	}
	for _, v := range []*int{p.MaxDownKBps, p.MaxUpKBps} {
		if v != nil && *v < 0 {
			return bad("speed limits can't be negative")
		}
	}
	if p.MaxDownKBps != nil {
		st.MaxDownKBps = *p.MaxDownKBps
	}
	if p.MaxUpKBps != nil {
		st.MaxUpKBps = *p.MaxUpKBps
	}
	if p.Seed != nil {
		st.Seed = *p.Seed
	}
	if p.SeedRatio != nil {
		if *p.SeedRatio < 0 {
			return bad("seed_ratio can't be negative (0 seeds forever)")
		}
		st.SeedRatio = *p.SeedRatio
	}
	if p.Mode != nil {
		m := probe.Mode(*p.Mode)
		if !slices.Contains(probe.Modes, m) {
			return bad("mode %q: want one of %v", *p.Mode, probe.Modes)
		}
		st.Mode = m
	}
	if p.MaxActive != nil {
		if *p.MaxActive < 1 || *p.MaxActive > 20 {
			return bad("max_active: 1 to 20")
		}
		st.MaxActive = *p.MaxActive
	}
	if p.Connections != nil {
		if *p.Connections < 1 || *p.Connections > 32 {
			return bad("connections: 1 to 32")
		}
		st.Connections = *p.Connections
	}
	if p.SortByType != nil {
		st.SortByType = *p.SortByType
	}
	if p.KeepAwake != nil {
		st.KeepAwake = *p.KeepAwake
	}
	if p.ExtraTrackers != nil {
		st.ExtraTrackers = *p.ExtraTrackers
	}
	if p.Archive != nil {
		st.Archive = *p.Archive
	}
	return st, nil
}

func (s *Server) reprobe(w http.ResponseWriter, r *http.Request) {
	s.eng.Reprobe()
	reply(w, map[string]bool{"ok": true}, nil)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		reply(w, nil, errorf(http.StatusBadRequest, "nothing to search for"))
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 20
	}
	o := s.eng.Search(r.Context(), q)
	out := SearchResults{Results: []SearchResult{}}
	for _, res := range o.Results[:min(len(o.Results), limit)] {
		link := res.Magnet
		if link == "" {
			link = res.TorrentURL
		}
		out.Results = append(out.Results, SearchResult{
			Title: res.Title, Size: res.Size, Seeders: res.Seeders, Leechers: res.Leechers, Link: link,
			InfoHash: res.InfoHash, Source: res.Source, Page: res.Page, Published: res.Published,
		})
	}
	for _, f := range o.Failed {
		out.Failed = append(out.Failed, SourceError{Source: f.Source, Error: f.Err.Error()})
	}
	reply(w, out, nil)
}

// task is a task on the wire.
func task(t engine.TaskStats) Task {
	out := Task{
		ID: t.ID, Name: t.Name, Kind: "torrent", Status: string(t.Status), Size: max(t.Size, 0), Done: t.Done,
		DownRate: t.Down, UpRate: t.Up, ETA: t.ETA.Seconds(), Dir: t.Dir, URL: t.URL, AddedAt: t.AddedAt, Error: t.Err,
		Uploaded: t.Uploaded,
	}
	out.Complete = t.Status == engine.StatusDone || t.Status == engine.StatusSeeding
	if t.Size > 0 {
		out.Progress = float64(t.Done) / float64(t.Size)
	}
	if out.Complete {
		out.Progress = 1
	}
	if t.Kind == engine.KindHTTP {
		out.Kind = "web"
		out.Connections = t.Peers
	} else {
		out.Peers, out.Seeds = t.Peers, t.Seeds
	}
	switch {
	case t.File != "":
		out.Path = t.File
	case t.Name != "":
		out.Path = filepath.Join(t.Dir, t.Name)
	default:
		out.Path = t.Dir
	}
	return out
}

// network is the engine's route on the wire.
func network(snap engine.Snapshot) Network {
	d := snap.Decision
	n := Network{
		Ready: snap.Ready, Probing: snap.Probing, Mode: string(d.Mode), Environment: d.Env.Summary(),
		VPN: string(d.Env.VPN), PeerPath: d.Peer.String(), TrackerPath: d.Tracker.String(),
		UTP: d.UTP, IPv6: d.IPv6, Port: snap.Port, Why: d.Why, DecidedAt: d.At, Error: snap.Err,
	}
	for _, r := range d.Results {
		p := Probe{Path: r.Path.String()}
		for _, c := range r.Checks {
			p.Checks = append(p.Checks, Check{
				Kind: string(c.Target.Kind), Target: c.Target.Addr, OK: c.OK,
				RTTms: float64(c.RTT.Microseconds()) / 1000, Error: c.Err,
			})
		}
		n.Probes = append(n.Probes, p)
	}
	for _, h := range snap.History[:min(len(snap.History), 10)] {
		n.History = append(n.History, RouteMove{At: h.At, Route: h.Route, Why: h.Why, Rebuilt: h.Rebuilt})
	}
	return n
}
