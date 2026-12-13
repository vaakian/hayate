// Package control lets other programs drive a running Hayate: the
// command line and AI agents. The app serves JSON over HTTP on a Unix
// socket only its user can open; Client talks to it.
//
// The wire types are this package's own, in snake_case with bytes,
// bytes per second and seconds, so the engine can change underneath.
package control

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// API is the protocol's version; a client refuses another.
const API = 1

// Task is a download as listed.
type Task struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"` // "web" or "torrent"
	Status      string    `json:"status"`
	Complete    bool      `json:"complete"` // all the wanted data is here
	Progress    float64   `json:"progress"` // 0 to 1
	Size        int64     `json:"size"`     // bytes; 0 while unknown
	Done        int64     `json:"done"`
	DownRate    float64   `json:"down_rate"` // bytes/s
	UpRate      float64   `json:"up_rate"`
	ETA         float64   `json:"eta_seconds,omitempty"`
	Connections int       `json:"connections,omitempty"` // web
	Peers       int       `json:"peers,omitempty"`       // torrents
	Seeds       int       `json:"seeds,omitempty"`
	Uploaded    int64     `json:"uploaded,omitempty"`
	Path        string    `json:"path"` // where the data is, or will be
	Dir         string    `json:"dir"`
	URL         string    `json:"url,omitempty"`
	AddedAt     time.Time `json:"added_at"`
	Error       string    `json:"error,omitempty"`
}

// Failed tells whether the task stopped on an error.
func (t Task) Failed() bool { return t.Status == "error" }

// Detail is a download with everything about it.
type Detail struct {
	Task
	Options  Options   `json:"options"`
	Files    []File    `json:"files,omitempty"`
	TopPeers []Peer    `json:"top_peers,omitempty"` // the fastest
	Trackers []Tracker `json:"trackers,omitempty"`
	Routes   []Route   `json:"routes,omitempty"` // web: the ways out in use
	Verified bool      `json:"verified,omitempty"`
	// Resumable: the server takes ranges, so the download continues where
	// it stopped and opens several connections.
	Resumable bool `json:"resumable,omitempty"`
}

// Options are a download's own choices.
type Options struct {
	Connections int    `json:"connections,omitempty"`
	LimitKBps   int    `json:"limit_kbps"` // 0: none
	Checksum    string `json:"checksum,omitempty"`
	// HeaderNames are the extra headers sent; their values aren't told.
	HeaderNames []string `json:"header_names,omitempty"`
	Sequential  bool     `json:"sequential,omitempty"`
	Seeding     string   `json:"seeding,omitempty"` // see ParseSeeding
}

// File is a file of a torrent.
type File struct {
	Index  int    `json:"index"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Done   int64  `json:"done"`
	Wanted bool   `json:"wanted"`
}

// Peer is a connected peer.
type Peer struct {
	Addr     string  `json:"addr"`
	Client   string  `json:"client,omitempty"`
	Network  string  `json:"network"`
	Source   string  `json:"source,omitempty"`
	DownRate float64 `json:"down_rate"`
	UpRate   float64 `json:"up_rate"`
	Progress float64 `json:"progress"`
}

// Tracker is a tracker's last answer.
type Tracker struct {
	URL   string    `json:"url"`
	OK    bool      `json:"ok"`
	Error string    `json:"error,omitempty"`
	At    time.Time `json:"at,omitzero"`
}

// Route is a way out a web download uses.
type Route struct {
	Path        string  `json:"path"`
	Connections int     `json:"connections"`
	Rate        float64 `json:"rate"`
	Bytes       int64   `json:"bytes"`
}

// AddRequest adds downloads.
type AddRequest struct {
	// Sources are links (http, https, magnet, hayate://add), and .torrent
	// files by absolute path.
	Sources []string `json:"sources"`
	Dir     string   `json:"dir,omitempty"`  // absolute; empty for the setting
	Name    string   `json:"name,omitempty"` // web, one source: the file's name
	// Web downloads.
	Connections int               `json:"connections,omitempty"`
	Checksum    string            `json:"checksum,omitempty"` // sha256:…, sha1:…, md5:…
	Headers     map[string]string `json:"headers,omitempty"`
	// Both.
	LimitKBps int  `json:"limit_kbps,omitempty"`
	Paused    bool `json:"paused,omitempty"`
	// Torrents.
	Sequential bool   `json:"sequential,omitempty"`
	Seeding    string `json:"seeding,omitempty"`
}

// Added is what became of a source.
type Added struct {
	Source   string `json:"source"`
	ID       string `json:"id,omitempty"`
	Existing bool   `json:"existing,omitempty"` // it was there already
	Error    string `json:"error,omitempty"`
}

// OptionsPatch changes a download's choices; nil leaves one be.
type OptionsPatch struct {
	Connections *int    `json:"connections,omitempty"`
	LimitKBps   *int    `json:"limit_kbps,omitempty"`
	Sequential  *bool   `json:"sequential,omitempty"`
	Seeding     *string `json:"seeding,omitempty"`
}

// FilesRequest chooses a torrent's files by index.
type FilesRequest struct {
	Want []int `json:"want,omitempty"`
	Skip []int `json:"skip,omitempty"`
	// Only, when set, wants exactly these.
	Only []int `json:"only,omitempty"`
}

// IDsRequest names downloads by ID or unique prefix, or "all".
type IDsRequest struct {
	IDs         []string `json:"ids"`
	DeleteFiles bool     `json:"delete_files,omitempty"`
}

// IDsResult lists the downloads acted on.
type IDsResult struct {
	IDs []string `json:"ids"`
}

// Status is the app at a glance.
type Status struct {
	API      int            `json:"api"`
	Version  string         `json:"version"`
	DownRate float64        `json:"down_rate"`
	UpRate   float64        `json:"up_rate"`
	Counts   map[string]int `json:"counts"` // by status
	Network  Network        `json:"network"`
}

// Network is the route the engine took and why.
type Network struct {
	Ready       bool        `json:"ready"`
	Probing     bool        `json:"probing"`
	Mode        string      `json:"mode"`
	Environment string      `json:"environment"`
	VPN         string      `json:"vpn,omitempty"`
	PeerPath    string      `json:"peer_path"`
	TrackerPath string      `json:"tracker_path"`
	UTP         bool        `json:"utp"`
	IPv6        bool        `json:"ipv6"`
	Port        int         `json:"port,omitempty"`
	Why         string      `json:"why"`
	DecidedAt   time.Time   `json:"decided_at,omitzero"`
	Error       string      `json:"error,omitempty"`
	Probes      []Probe     `json:"probes,omitempty"`
	History     []RouteMove `json:"history,omitempty"`
}

// Probe is how one way out did.
type Probe struct {
	Path   string  `json:"path"`
	Checks []Check `json:"checks"`
}

// Check is one answer, or its absence.
type Check struct {
	Kind   string  `json:"kind"`
	Target string  `json:"target"`
	OK     bool    `json:"ok"`
	RTTms  float64 `json:"rtt_ms,omitempty"`
	Error  string  `json:"error,omitempty"`
}

// RouteMove is a route the engine moved to.
type RouteMove struct {
	At      time.Time `json:"at"`
	Route   string    `json:"route"`
	Why     string    `json:"why"`
	Rebuilt bool      `json:"rebuilt,omitempty"`
}

// Settings are the app's settings that matter from outside.
type Settings struct {
	DownloadDir   string   `json:"download_dir"`
	MaxDownKBps   int      `json:"max_down_kbps"`
	MaxUpKBps     int      `json:"max_up_kbps"`
	Seed          bool     `json:"seed"`
	SeedRatio     float64  `json:"seed_ratio"`
	Mode          string   `json:"mode"`
	MaxActive     int      `json:"max_active"`
	Connections   int      `json:"connections"`
	SortByType    bool     `json:"sort_by_type"`
	KeepAwake     bool     `json:"keep_awake"`
	ExtraTrackers bool     `json:"extra_trackers"`
	Archive       bool     `json:"archive"`
	Indexers      []string `json:"indexers,omitempty"` // names; keys stay in the app
	// AgentsMayDelete is changed in the app only.
	AgentsMayDelete bool `json:"agents_may_delete"`
}

// SettingsPatch changes settings; nil leaves one be.
type SettingsPatch struct {
	DownloadDir   *string  `json:"download_dir,omitempty"`
	MaxDownKBps   *int     `json:"max_down_kbps,omitempty"`
	MaxUpKBps     *int     `json:"max_up_kbps,omitempty"`
	Seed          *bool    `json:"seed,omitempty"`
	SeedRatio     *float64 `json:"seed_ratio,omitempty"`
	Mode          *string  `json:"mode,omitempty"`
	MaxActive     *int     `json:"max_active,omitempty"`
	Connections   *int     `json:"connections,omitempty"`
	SortByType    *bool    `json:"sort_by_type,omitempty"`
	KeepAwake     *bool    `json:"keep_awake,omitempty"`
	ExtraTrackers *bool    `json:"extra_trackers,omitempty"`
	Archive       *bool    `json:"archive,omitempty"`
}

// SearchResults are a search's merged results.
type SearchResults struct {
	Results []SearchResult `json:"results"`
	Failed  []SourceError  `json:"failed,omitempty"`
}

// SearchResult is a torrent a source found. Its text comes from the
// source, not from Hayate.
type SearchResult struct {
	Title     string    `json:"title"`
	Size      int64     `json:"size,omitempty"`
	Seeders   int       `json:"seeders"` // -1: not told
	Leechers  int       `json:"leechers,omitempty"`
	Link      string    `json:"link"` // a magnet or a .torrent URL, for add
	InfoHash  string    `json:"info_hash,omitempty"`
	Source    string    `json:"source"`
	Page      string    `json:"page,omitempty"`
	Published time.Time `json:"published,omitzero"`
}

// SourceError is a search source that failed.
type SourceError struct {
	Source string `json:"source"`
	Error  string `json:"error"`
}

// Seeding choices besides a ratio.
const (
	SeedDefault = "default" // the setting
	SeedNone    = "none"
	SeedForever = "forever"
)

// ParseSeeding reads a torrent's seeding choice: "default" (or empty),
// "none", "forever", or a ratio such as "1.5". It returns the engine's
// form: nil for the setting, 0 for none, -1 for forever.
func ParseSeeding(s string) (*float64, error) {
	var r float64
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", SeedDefault:
		return nil, nil
	case SeedNone, "no", "0":
		r = 0
	case SeedForever, "always", "-1":
		r = -1
	default:
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("seeding %q: want default, none, forever or a ratio such as 2", s)
		}
		r = v
	}
	return &r, nil
}

// SeedingName is the inverse of ParseSeeding.
func SeedingName(r *float64) string {
	switch {
	case r == nil:
		return SeedDefault
	case *r == 0:
		return SeedNone
	case *r < 0:
		return SeedForever
	}
	return strconv.FormatFloat(*r, 'f', -1, 64)
}
