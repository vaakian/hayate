package engine

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vaakian/hayate/internal/httpdl"
	"github.com/vaakian/hayate/internal/netenv"
	"github.com/vaakian/hayate/internal/probe"
)

// AddOptions are what the user chose for one download.
type AddOptions struct {
	Dir  string
	Name string // web downloads: the file's name; empty to take the server's
	// Web downloads.
	HTTP httpdl.Options
	// Torrents: download pieces in order, so a video plays while it comes.
	Sequential bool
	// Both: the task's own speed limit, KB/s; 0 for none.
	LimitKBps int
	// Torrents: stop seeding past this ratio; nil for the setting.
	SeedRatio *float64
	Paused    bool
}

// newDownloader makes the web downloader, putting back the saved
// downloads. Call from New.
func (e *Engine) newDownloader() {
	st := e.store.Get().Settings
	d := httpdl.New(filepath.Join(e.store.Dir(), "http"))
	d.Paths = e.httpPaths
	d.Limit = e.downLimit
	d.SetQuarantine(!st.NoQuarantine)
	d.SetMaxActive(st.Active())
	d.OnTorrent = e.httpTorrent
	d.OnDone = e.httpDone
	d.Logf = func(format string, args ...any) {
		fmt.Fprintf(e.logw, time.Now().Format(time.RFC3339)+" http "+format+"\n", args...)
	}
	e.hd = d
	for _, r := range e.store.Get().Tasks {
		if r.Kind != KindHTTP {
			continue
		}
		sp := httpdl.Spec{ID: r.ID, URL: r.URL, Dir: r.Dir, Name: r.Name, Paused: r.Paused}
		if r.HTTP != nil {
			sp.Opts = *r.HTTP
		}
		if !r.DoneAt.IsZero() {
			d.Restore(sp, r.File)
			continue
		}
		d.Add(sp)
	}
}

// httpPaths are the ways out a web download races, by the route mode.
func (e *Engine) httpPaths() []netenv.Path {
	e.mu.Lock()
	d := e.decision
	e.mu.Unlock()
	all := d.Env.Candidates()
	keep := func(k netenv.PathKind) []netenv.Path {
		var out []netenv.Path
		for _, p := range all {
			if p.Kind == k {
				out = append(out, p)
			}
		}
		return out
	}
	var out []netenv.Path
	switch d.Mode {
	case probe.Direct:
		out = keep(netenv.PathBound)
	case probe.System:
		out = []netenv.Path{{Kind: netenv.PathDefault}}
	case probe.ViaProxy:
		out = keep(netenv.PathProxy)
	default:
		out = all
		if !slices.ContainsFunc(out, func(p netenv.Path) bool { return p.Kind == netenv.PathDefault }) {
			// Through the VPN too, when there is one: a server abroad may
			// be far faster through it.
			out = append(out, netenv.Path{Kind: netenv.PathDefault})
		}
	}
	if len(out) == 0 {
		out = []netenv.Path{{Kind: netenv.PathDefault}}
	}
	return out
}

// AddURL adds a link: a magnet, a .torrent file or anything else on a
// web server. It returns the task's ID.
func (e *Engine) AddURL(ctx context.Context, link string, o AddOptions) (string, error) {
	defer e.changed()
	link = strings.TrimSpace(link)
	if strings.HasPrefix(strings.ToLower(link), "magnet:") {
		return e.AddMagnetWith(link, o)
	}
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("not a link this can download")
	}
	if strings.HasSuffix(strings.ToLower(u.Path), ".torrent") {
		return e.addTorrentURL(ctx, link, o)
	}
	st := e.store.Get().Settings
	dir := o.Dir
	if dir == "" {
		dir = st.DownloadDir
		if st.SortByType {
			dir = filepath.Join(dir, Folder(httpdl.NameFromURL(u)))
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	opts := o.HTTP
	if opts.Connections <= 0 {
		opts.Connections = st.Conns()
	}
	opts.LimitKBps = o.LimitKBps
	if opts.Checksum != "" {
		if _, _, err := httpdl.ParseChecksum(opts.Checksum); err != nil {
			return "", err
		}
	}
	id := httpdl.NewID()
	name := ""
	if strings.TrimSpace(o.Name) != "" {
		name = httpdl.Sanitize(o.Name)
	}
	rec := TaskRecord{ID: id, Kind: KindHTTP, URL: link, Name: name, Dir: dir, AddedAt: time.Now(), Paused: o.Paused, HTTP: &opts}
	e.store.Update(func(s *State) { s.Tasks = append(s.Tasks, rec) })
	return e.hd.Add(httpdl.Spec{ID: id, URL: link, Dir: dir, Name: rec.Name, Opts: opts, Paused: o.Paused})
}


// SetTaskOptions sets a task's own speed limit and, for torrents, its
// order and seeding.
func (e *Engine) SetTaskOptions(id string, o AddOptions) {
	defer e.changed()
	if httpdl.IsID(id) {
		e.hd.SetOptions(id, httpdl.Options{Connections: o.HTTP.Connections, LimitKBps: o.LimitKBps})
		e.store.Task(id, func(r *TaskRecord) {
			if r.HTTP == nil {
				r.HTTP = &httpdl.Options{}
			}
			if o.HTTP.Connections > 0 {
				r.HTTP.Connections = o.HTTP.Connections
			}
			r.HTTP.LimitKBps = o.LimitKBps
		})
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	k := e.tasks[id]
	if k == nil {
		return
	}
	k.rec.Sequential, k.rec.LimitKBps, k.rec.SeedRatio = o.Sequential, o.LimitKBps, o.SeedRatio
	e.store.Task(id, func(r *TaskRecord) {
		r.Sequential, r.LimitKBps, r.SeedRatio = o.Sequential, o.LimitKBps, o.SeedRatio
	})
	e.applyTaskLimits(k)
}

// TaskOptions are a task's own choices.
func (e *Engine) TaskOptions(id string) AddOptions {
	for _, r := range e.store.Get().Tasks {
		if r.ID != id {
			continue
		}
		o := AddOptions{Dir: r.Dir, Sequential: r.Sequential, LimitKBps: r.LimitKBps, SeedRatio: r.SeedRatio, Paused: r.Paused}
		if r.HTTP != nil {
			o.HTTP = *r.HTTP
			o.LimitKBps = r.HTTP.LimitKBps
		}
		return o
	}
	return AddOptions{}
}

// applyTaskLimits gives a torrent its own limiter. Call with e.mu held.
func (e *Engine) applyTaskLimits(k *task) {
	if k.t == nil {
		return
	}
	if k.limit == nil {
		k.limit = limiter(0)
	}
	setLimit(k.limit, k.rec.LimitKBps)
	k.t.SetRateLimiters(k.limit, nil)
}

// httpTorrent hands a web download that turned out to be a .torrent to
// the torrent side.
func (e *Engine) httpTorrent(id, link string) {
	defer e.changed()
	go func() {
		var o AddOptions
		for _, r := range e.store.Get().Tasks {
			if r.ID == id {
				o.Dir, o.Paused = r.Dir, r.Paused
			}
		}
		e.removeHTTP(id, false)
		ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
		defer cancel()
		if _, err := e.addTorrentURL(ctx, link, o); err != nil && !errors.Is(err, ErrExists) {
			e.setErr("torrent from " + link + ": " + err.Error())
		}
	}()
}

func (e *Engine) httpDone(id, file string) {
	defer e.changed()
	now := time.Now()
	e.store.Task(id, func(r *TaskRecord) { r.DoneAt, r.File, r.Name = now, file, filepath.Base(file) })
	e.mu.Lock()
	e.finish(filepath.Base(file))
	e.mu.Unlock()
}

func (e *Engine) removeHTTP(id string, deleteFiles bool) {
	e.hd.Remove(id, deleteFiles)
	e.store.Update(func(s *State) {
		s.Tasks = slices.DeleteFunc(s.Tasks, func(r TaskRecord) bool { return r.ID == id })
	})
}

// HTTPDetail is a web download's connections and segments.
func (e *Engine) HTTPDetail(id string) (httpdl.Stats, bool) {
	for _, s := range e.hd.Stats() {
		if s.ID == id {
			return s, true
		}
	}
	return httpdl.Stats{}, false
}

// sampleHTTP adds the web downloads to a snapshot.
func (e *Engine) sampleHTTP(snap *Snapshot) {
	recs := map[string]TaskRecord{}
	for _, r := range e.store.Get().Tasks {
		if r.Kind == KindHTTP {
			recs[r.ID] = r
		}
	}
	for _, s := range e.hd.Stats() {
		r := recs[s.ID]
		ts := TaskStats{
			ID: s.ID, Kind: KindHTTP, Name: s.Name, Dir: s.Dir, Size: max(s.Size, 0), Done: s.Done,
			Down: s.Rate, Peers: s.Conns, AddedAt: r.AddedAt, Err: s.Err, URL: s.URL,
			Resumable: s.Resumable, Verified: s.Verified, File: s.File,
		}
		switch s.Status {
		case httpdl.StatusQueued:
			ts.Status = StatusQueued
		case httpdl.StatusConnecting:
			ts.Status = StatusConnecting
		case httpdl.StatusDownloading:
			ts.Status = StatusDownloading
		case httpdl.StatusVerifying:
			ts.Status = StatusVerifying
		case httpdl.StatusDone:
			ts.Status = StatusDone
		case httpdl.StatusPaused:
			ts.Status = StatusPaused
		default:
			ts.Status = StatusError
		}
		if ts.Status == StatusDownloading && s.Rate > 0 && s.Size > 0 {
			ts.ETA = time.Duration(float64(s.Size-s.Done)/s.Rate) * time.Second
		}
		// Keep the name the server gave, so a relaunch resumes the same
		// file.
		if s.Name != "" && s.Name != r.Name && r.ID != "" && s.Status != httpdl.StatusQueued {
			name := s.Name
			e.store.Task(s.ID, func(r *TaskRecord) { r.Name = name })
		}
		snap.Down += ts.Down
		snap.Tasks = append(snap.Tasks, ts)
	}
	slices.SortStableFunc(snap.Tasks, func(a, b TaskStats) int { return a.AddedAt.Compare(b.AddedAt) })
}

// Folder is the folder a file goes in when sorting by type.
func Folder(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	switch ext {
	case "mp4", "mkv", "mov", "avi", "webm", "m4v", "wmv", "flv", "ts":
		return "Videos"
	case "mp3", "flac", "wav", "m4a", "aac", "ogg", "opus":
		return "Music"
	case "jpg", "jpeg", "png", "gif", "webp", "heic", "svg", "tiff", "raw":
		return "Pictures"
	case "pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "txt", "md", "epub", "pages", "numbers", "key", "csv":
		return "Documents"
	case "zip", "rar", "7z", "tar", "gz", "tgz", "bz2", "xz", "zst":
		return "Archives"
	case "dmg", "pkg", "app", "iso", "img", "exe", "msi", "deb", "rpm", "appimage":
		return "Programs"
	}
	return "Other"
}

// Add adds anything: a magnet, a web link (a .torrent on a web server
// becomes a torrent) or a .torrent file on this Mac, given as a path or a
// file:// URL. A torrent the engine has already returns its ID with
// ErrExists.
func (e *Engine) Add(ctx context.Context, src string, o AddOptions) (string, error) {
	src = strings.TrimSpace(src)
	lower := strings.ToLower(src)
	switch {
	case strings.HasPrefix(lower, "magnet:"), strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		return e.AddURL(ctx, src, o)
	case strings.HasPrefix(lower, "file://"):
		u, err := url.Parse(src)
		if err != nil {
			return "", err
		}
		src = u.Path
	}
	if !filepath.IsAbs(src) {
		return "", fmt.Errorf("%q is not a link, a magnet or a .torrent file's full path", src)
	}
	return e.AddTorrentFileWith(src, o)
}
