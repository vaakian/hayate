package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/vaakian/hayate/internal/httpdl"
)

// TaskRecord is a task as saved across launches.
type TaskRecord struct {
	ID      string    `json:"id"` // hex info hash
	Name    string    `json:"name"`
	Magnet  string    `json:"magnet,omitempty"`
	Dir     string    `json:"dir"`
	Paused  bool      `json:"paused,omitempty"`
	AddedAt time.Time `json:"addedAt"`
	DoneAt  time.Time `json:"doneAt,omitzero"`
	// Skip lists the indexes of files not to download.
	Skip []int `json:"skip,omitempty"`
	// Uploaded and Downloaded carry the byte counts of earlier sessions.
	Uploaded   int64 `json:"uploaded,omitempty"`
	Downloaded int64 `json:"downloaded,omitempty"`

	// Kind is "http" for a download from a web server; empty for a torrent.
	Kind string `json:"kind,omitempty"`
	// URL is where an HTTP download comes from.
	URL  string          `json:"url,omitempty"`
	HTTP *httpdl.Options `json:"http,omitempty"`
	// File is the finished file of an HTTP download.
	File string `json:"file,omitempty"`
	// Torrent behaviour of this task, overriding the settings.
	Sequential bool     `json:"sequential,omitempty"`
	LimitKBps  int      `json:"limitKBps,omitempty"`
	SeedRatio  *float64 `json:"seedRatio,omitempty"`
}

// KindHTTP marks a download from a web server.
const KindHTTP = "http"

// State is what the engine saves.
type State struct {
	Settings Settings     `json:"settings"`
	Tasks    []TaskRecord `json:"tasks"`
}

// Store keeps State in a JSON file. It is safe for concurrent use.
type Store struct {
	mu    sync.Mutex
	path  string
	state State
	timer *time.Timer
	lock  *os.File
}

// ErrLocked is returned by OpenStore when another process has the store:
// Hayate is running already.
var ErrLocked = errors.New("another Hayate has this data folder")

// OpenStore reads dir/state.json, or starts with defaults.
func OpenStore(dir string, defaults Settings) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "torrents"), 0o755); err != nil {
		return nil, err
	}
	// One engine per folder: two would overwrite each other's state and
	// fight over the piece database and the listening port. The lock goes
	// with the process.
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, ErrLocked
	}
	s := &Store{path: filepath.Join(dir, "state.json"), state: State{Settings: defaults}, lock: lock}
	if b, err := os.ReadFile(s.path); err == nil {
		if err := json.Unmarshal(b, &s.state); err != nil {
			// Keep the broken file for the user and start afresh.
			os.Rename(s.path, s.path+".broken")
			s.state = State{Settings: defaults}
		}
	}
	if s.state.Settings.DownloadDir == "" {
		s.state.Settings.DownloadDir = defaults.DownloadDir
	}
	if s.state.Settings.Mode == "" {
		s.state.Settings.Mode = defaults.Mode
	}
	return s, nil
}

// Close writes the state and lets another process open the store.
func (s *Store) Close() error {
	err := s.Flush()
	s.mu.Lock()
	if s.lock != nil {
		s.lock.Close()
		s.lock = nil
	}
	s.mu.Unlock()
	return err
}

// Dir is where the store keeps its files.
func (s *Store) Dir() string { return filepath.Dir(s.path) }

// TorrentPath is where the metainfo of a task is kept.
func (s *Store) TorrentPath(id string) string {
	return filepath.Join(s.Dir(), "torrents", id+".torrent")
}

// Get returns a copy of the state.
func (s *Store) Get() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	st.Tasks = slices.Clone(st.Tasks)
	return st
}

// Update changes the state and saves it soon.
func (s *Store) Update(fn func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.state)
	if s.timer == nil {
		s.timer = time.AfterFunc(500*time.Millisecond, func() { s.Flush() })
	}
}

// Task changes the task with id, if there is one.
func (s *Store) Task(id string, fn func(*TaskRecord)) {
	s.Update(func(st *State) {
		if i := slices.IndexFunc(st.Tasks, func(t TaskRecord) bool { return t.ID == id }); i >= 0 {
			fn(&st.Tasks[i])
		}
	})
}

// Flush writes the state now.
func (s *Store) Flush() error {
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	b, err := json.MarshalIndent(s.state, "", "  ")
	s.mu.Unlock()
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
