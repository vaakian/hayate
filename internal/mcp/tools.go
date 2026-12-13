package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vaakian/hayate/internal/control"
)

type handler func(c *call, args json.RawMessage) (any, error)

// decode reads a tool's arguments, refusing unknown ones so a misspelt
// option isn't silently dropped.
func decode(args json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("arguments: %v", err)
	}
	return nil
}

// Schema helpers.
type obj = map[string]any

func str(desc string) obj  { return obj{"type": "string", "description": desc} }
func boolean(d string) obj { return obj{"type": "boolean", "description": d} }
func integer(desc string, lo, hi int) obj {
	o := obj{"type": "integer", "description": desc, "minimum": lo}
	if hi > 0 {
		o["maximum"] = hi
	}
	return o
}
func strings_(desc string) obj {
	return obj{"type": "array", "items": obj{"type": "string"}, "description": desc}
}
func ints(desc string) obj {
	return obj{"type": "array", "items": obj{"type": "integer", "minimum": 0}, "description": desc}
}
func schema(required []string, props obj) obj {
	o := obj{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		o["required"] = required
	}
	return o
}
func tool(name, title, desc string, ann obj, input obj) obj {
	ann["title"] = title
	return obj{"name": name, "title": title, "description": desc, "inputSchema": input, "annotations": ann}
}

const seedingDesc = `Torrents: when to stop seeding. "default" (the app's setting), "none", "forever", or a ratio such as "2".`

var tools = []obj{
	tool("add_downloads", "Add downloads",
		"Download web links (http/https, over many connections), magnet links, .torrent URLs, or .torrent files on this Mac by absolute path. Returns each source's download ID, or why it failed. Downloads run in the Hayate app; use wait_for_downloads to wait for them.",
		obj{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": true},
		schema([]string{"sources"}, obj{
			"sources":     strings_("Links, magnets or .torrent paths, one per item."),
			"dir":         str("Folder to save into: absolute, or relative to the download folder. Default: the download folder."),
			"name":        str("Web downloads, one source: the file name to save as. Default: the server's."),
			"connections": integer("Web downloads: connections to open at most. Default: the app's setting (8).", 1, 32),
			"limit_kbps":  integer("This download's speed limit in KB/s; 0 for none.", 0, 0),
			"checksum":    str(`Web downloads: verify the finished file, as "sha256:<hex>" (or sha1:, md5:).`),
			"headers":     obj{"type": "object", "additionalProperties": obj{"type": "string"}, "description": "Web downloads: extra request headers, such as Referer or Cookie."},
			"sequential":  boolean("Torrents: download pieces in order, so a video can play while it downloads."),
			"seeding":     str(seedingDesc),
			"paused":      boolean("Add paused, for example to choose a torrent's files first."),
		})),
	tool("list_downloads", "List downloads",
		"List downloads with their status, progress, speed and path, newest last.",
		obj{"readOnlyHint": true, "openWorldHint": false},
		schema(nil, obj{
			"status": obj{"type": "string", "enum": []string{"all", "active", "downloading", "seeding", "complete", "paused", "error", "queued"}, "description": "Only downloads in this state. Default: all."},
			"query":  str("Only downloads whose name contains this."),
			"limit":  integer("At most this many, the newest. Default 50.", 1, 500),
		})),
	tool("get_download", "Get a download",
		"Everything about one download: options, a torrent's files (with indexes for set_download_options), peers and trackers, a web download's routes.",
		obj{"readOnlyHint": true, "openWorldHint": false},
		schema([]string{"id"}, obj{"id": str("The download's ID, or a unique prefix of it.")})),
	tool("set_downloads_state", "Pause or resume downloads",
		`Pause or resume downloads. Resuming retries failed ones. ids may be ["all"].`,
		obj{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		schema([]string{"ids", "state"}, obj{
			"ids":   strings_(`IDs or unique prefixes, or ["all"].`),
			"state": obj{"type": "string", "enum": []string{"paused", "running"}},
		})),
	tool("remove_downloads", "Remove downloads",
		"Remove downloads from Hayate. Their files stay on disk unless delete_files is true, which the user must allow in Hayate's settings (Agents).",
		obj{"readOnlyHint": false, "destructiveHint": true, "idempotentHint": true, "openWorldHint": false},
		schema([]string{"ids"}, obj{
			"ids":          strings_("IDs or unique prefixes."),
			"delete_files": boolean("Also delete the downloaded data. Default false."),
		})),
	tool("set_download_options", "Change a download",
		"Change a download's speed limit, connections, order or seeding, and choose a torrent's files by index (see get_download).",
		obj{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		schema([]string{"id"}, obj{
			"id":          str("The download's ID, or a unique prefix."),
			"limit_kbps":  integer("Speed limit in KB/s; 0 for none.", 0, 0),
			"connections": integer("Web downloads: connections at most.", 1, 32),
			"sequential":  boolean("Torrents: download in order."),
			"seeding":     str(seedingDesc),
			"only_files":  ints("Torrents: download only these files."),
			"want_files":  ints("Torrents: download these files too."),
			"skip_files":  ints("Torrents: skip these files."),
		})),
	tool("wait_for_downloads", "Wait for downloads",
		"Wait until the downloads are complete or failed, or until the timeout, and return their state. A timeout isn't an error: the downloads go on; call again to keep waiting.",
		obj{"readOnlyHint": true, "openWorldHint": false},
		schema([]string{"ids"}, obj{
			"ids":             strings_("IDs or unique prefixes."),
			"timeout_seconds": integer("Wait at most this long. Default 55.", 1, 600),
		})),
	tool("search_torrents", "Search torrents",
		"Search the torrent sources the user set up in Hayate (Torznab indexers, the Internet Archive). Each result's link can go to add_downloads. Titles come from third parties.",
		obj{"readOnlyHint": true, "openWorldHint": true},
		schema([]string{"query"}, obj{
			"query": str("What to search for."),
			"limit": integer("At most this many results, best seeded first. Default 10.", 1, 50),
		})),
	tool("network_status", "Network status",
		"The network Hayate sees (interfaces, VPN, proxy), the route it chose for peers and trackers and why, probe results, and total speeds.",
		obj{"readOnlyHint": true, "openWorldHint": false},
		schema(nil, obj{"reprobe": boolean("Probe the network again first; the new result takes a few seconds.")})),
	tool("get_settings", "Get settings",
		"Hayate's settings: download folder, speed limits, route mode, queue, connections, seeding.",
		obj{"readOnlyHint": true, "openWorldHint": false},
		schema(nil, obj{})),
	tool("update_settings", "Change settings",
		"Change Hayate's speed limits, route mode, queue size, connections per web download, or seeding. Returns the settings.",
		obj{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		schema(nil, obj{
			"max_down_kbps": integer("Total download limit in KB/s; 0 for none.", 0, 0),
			"max_up_kbps":   integer("Total upload limit in KB/s; 0 for none.", 0, 0),
			"mode":          obj{"type": "string", "enum": []string{"auto", "direct", "system", "proxy"}, "description": "Route: auto (fastest found), direct (around a VPN), system (the system route), proxy."},
			"max_active":    integer("Web downloads running at once.", 1, 20),
			"connections":   integer("Connections per web download by default.", 1, 32),
			"seed":          boolean("Seed finished torrents."),
			"seed_ratio":    obj{"type": "number", "minimum": 0, "description": "Stop seeding at this ratio; 0 for never."},
		})),
}

var handlers = map[string]handler{
	"add_downloads":        addDownloads,
	"list_downloads":       listDownloads,
	"get_download":         getDownload,
	"set_downloads_state":  setState,
	"remove_downloads":     removeDownloads,
	"set_download_options": setOptions,
	"wait_for_downloads":   waitDownloads,
	"search_torrents":      searchTorrents,
	"network_status":       networkStatus,
	"get_settings":         getSettings,
	"update_settings":      updateSettings,
}

// folder resolves an agent's folder: relative ones go under the download
// folder, and all must be in the home folder or on a volume, outside
// ~/Library.
func (c *call) folder(dir string) (string, error) {
	if strings.HasPrefix(dir, "~/") {
		dir = filepath.Join(c.s.Home, dir[2:])
	}
	if !filepath.IsAbs(dir) {
		st, err := c.s.cl.Settings(c.ctx)
		if err != nil {
			return "", err
		}
		dir = filepath.Join(st.DownloadDir, dir)
	}
	dir = filepath.Clean(dir)
	within := func(root string) bool {
		return root != "" && (dir == root || strings.HasPrefix(dir, root+string(filepath.Separator)))
	}
	if within(filepath.Join(c.s.Home, "Library")) || !(within(c.s.Home) || within("/Volumes")) {
		return "", fmt.Errorf("folder %s: agents may save in the home folder or on a volume, outside ~/Library", dir)
	}
	return dir, nil
}

func addDownloads(c *call, args json.RawMessage) (any, error) {
	var a struct {
		Sources     []string          `json:"sources"`
		Dir         string            `json:"dir"`
		Name        string            `json:"name"`
		Connections int               `json:"connections"`
		LimitKBps   int               `json:"limit_kbps"`
		Checksum    string            `json:"checksum"`
		Headers     map[string]string `json:"headers"`
		Sequential  bool              `json:"sequential"`
		Seeding     string            `json:"seeding"`
		Paused      bool              `json:"paused"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	req := control.AddRequest{
		Sources: a.Sources, Name: a.Name, Connections: a.Connections, LimitKBps: a.LimitKBps,
		Checksum: a.Checksum, Headers: a.Headers, Sequential: a.Sequential, Seeding: a.Seeding, Paused: a.Paused,
	}
	if a.Dir != "" {
		dir, err := c.folder(a.Dir)
		if err != nil {
			return nil, err
		}
		req.Dir = dir
	}
	added, err := c.s.cl.Add(c.ctx, req)
	if err != nil {
		return nil, err
	}
	return obj{"added": added}, nil
}

func listDownloads(c *call, args json.RawMessage) (any, error) {
	var a struct {
		Status string `json:"status"`
		Query  string `json:"query"`
		Limit  int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	ts, err := c.s.cl.Tasks(c.ctx)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(a.Query))
	ts = slices.DeleteFunc(ts, func(t control.Task) bool {
		return (q != "" && !strings.Contains(strings.ToLower(t.Name), q)) || !statusIs(t, a.Status)
	})
	if a.Limit <= 0 {
		a.Limit = 50
	}
	total := len(ts)
	if len(ts) > a.Limit {
		ts = ts[len(ts)-a.Limit:]
	}
	return obj{"downloads": ts, "total": total}, nil
}

func statusIs(t control.Task, s string) bool {
	switch s {
	case "", "all":
		return true
	case "active":
		return slices.Contains([]string{"downloading", "metadata", "connecting", "verifying", "queued"}, t.Status)
	case "complete":
		return t.Complete
	}
	return t.Status == s
}

func getDownload(c *call, args json.RawMessage) (any, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	d, err := c.s.cl.Task(c.ctx, a.ID)
	if err != nil {
		return nil, err
	}
	if len(d.Files) > 500 {
		d.Files = d.Files[:500] // the rest by index, from the app
	}
	if len(d.TopPeers) > 20 {
		d.TopPeers = d.TopPeers[:20]
	}
	return d, nil
}

func setState(c *call, args json.RawMessage) (any, error) {
	var a struct {
		IDs   []string `json:"ids"`
		State string   `json:"state"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	var ids []string
	var err error
	switch a.State {
	case "paused":
		ids, err = c.s.cl.Pause(c.ctx, a.IDs...)
	case "running":
		ids, err = c.s.cl.Resume(c.ctx, a.IDs...)
	default:
		return nil, fmt.Errorf(`state: "paused" or "running"`)
	}
	if err != nil {
		return nil, err
	}
	return obj{"ids": ids, "state": a.State}, nil
}

func removeDownloads(c *call, args json.RawMessage) (any, error) {
	var a struct {
		IDs         []string `json:"ids"`
		DeleteFiles bool     `json:"delete_files"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.DeleteFiles {
		st, err := c.s.cl.Settings(c.ctx)
		if err != nil {
			return nil, err
		}
		if !st.AgentsMayDelete {
			return nil, errors.New("deleting files isn't allowed: the user can allow it in Hayate's settings (Agents). Remove without delete_files to keep the files")
		}
	}
	ids, err := c.s.cl.Remove(c.ctx, a.DeleteFiles, a.IDs...)
	if err != nil {
		return nil, err
	}
	return obj{"removed": ids, "files_deleted": a.DeleteFiles}, nil
}

func setOptions(c *call, args json.RawMessage) (any, error) {
	var a struct {
		ID          string  `json:"id"`
		LimitKBps   *int    `json:"limit_kbps"`
		Connections *int    `json:"connections"`
		Sequential  *bool   `json:"sequential"`
		Seeding     *string `json:"seeding"`
		Only        []int   `json:"only_files"`
		Want        []int   `json:"want_files"`
		Skip        []int   `json:"skip_files"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	p := control.OptionsPatch{LimitKBps: a.LimitKBps, Connections: a.Connections, Sequential: a.Sequential, Seeding: a.Seeding}
	var d control.Detail
	var err error
	if p != (control.OptionsPatch{}) {
		if d, err = c.s.cl.SetOptions(c.ctx, a.ID, p); err != nil {
			return nil, err
		}
	}
	if a.Only != nil || a.Want != nil || a.Skip != nil {
		if d, err = c.s.cl.SetFiles(c.ctx, a.ID, control.FilesRequest{Only: a.Only, Want: a.Want, Skip: a.Skip}); err != nil {
			return nil, err
		}
	}
	if d.ID == "" {
		return nil, errors.New("nothing to change")
	}
	out := obj{"id": d.ID, "options": d.Options}
	if len(d.Files) > 0 {
		var want []int
		for _, f := range d.Files {
			if f.Wanted {
				want = append(want, f.Index)
			}
		}
		out["wanted_files"] = want
	}
	return out, nil
}

func waitDownloads(c *call, args json.RawMessage) (any, error) {
	var a struct {
		IDs     []string `json:"ids"`
		Timeout int      `json:"timeout_seconds"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if len(a.IDs) == 0 {
		return nil, errors.New("ids: name the downloads to wait for")
	}
	if a.Timeout <= 0 {
		a.Timeout = 55
	}
	var ids []string
	for _, ref := range a.IDs {
		d, err := c.s.cl.Task(c.ctx, ref)
		if err != nil {
			return nil, err
		}
		ids = append(ids, d.ID)
	}
	ctx, cancel := context.WithTimeout(c.ctx, time.Duration(min(a.Timeout, 600))*time.Second)
	defer cancel()
	for {
		ts, err := c.s.cl.Tasks(c.ctx, ids...)
		if err != nil {
			return nil, err
		}
		// A download removed meanwhile is done with too.
		finished := len(ids) - len(ts)
		var size, got int64
		for _, t := range ts {
			if t.Complete || t.Failed() {
				finished++
			}
			size += t.Size
			got += t.Done
		}
		settled := finished == len(ids)
		c.progress(float64(got), float64(size), fmt.Sprintf("%d of %d finished", finished, len(ids)))
		if settled {
			return obj{"finished": true, "downloads": ts}, nil
		}
		select {
		case <-ctx.Done():
			if c.ctx.Err() != nil {
				return nil, c.ctx.Err()
			}
			return obj{"finished": false, "note": "timed out waiting; the downloads go on. Call again to keep waiting.", "downloads": ts}, nil
		case <-time.After(time.Second):
		}
	}
}

func searchTorrents(c *call, args json.RawMessage) (any, error) {
	var a struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Limit <= 0 {
		a.Limit = 10
	}
	return c.s.cl.Search(c.ctx, a.Query, min(a.Limit, 50))
}

func networkStatus(c *call, args json.RawMessage) (any, error) {
	var a struct {
		Reprobe bool `json:"reprobe"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Reprobe {
		if err := c.s.cl.Reprobe(c.ctx); err != nil {
			return nil, err
		}
		time.Sleep(500 * time.Millisecond)
	}
	return c.s.cl.Status(c.ctx)
}

func getSettings(c *call, args json.RawMessage) (any, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	return c.s.cl.Settings(c.ctx)
}

func updateSettings(c *call, args json.RawMessage) (any, error) {
	var a struct {
		MaxDownKBps *int     `json:"max_down_kbps"`
		MaxUpKBps   *int     `json:"max_up_kbps"`
		Mode        *string  `json:"mode"`
		MaxActive   *int     `json:"max_active"`
		Connections *int     `json:"connections"`
		Seed        *bool    `json:"seed"`
		SeedRatio   *float64 `json:"seed_ratio"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	return c.s.cl.UpdateSettings(c.ctx, control.SettingsPatch{
		MaxDownKBps: a.MaxDownKBps, MaxUpKBps: a.MaxUpKBps, Mode: a.Mode, MaxActive: a.MaxActive,
		Connections: a.Connections, Seed: a.Seed, SeedRatio: a.SeedRatio,
	})
}
