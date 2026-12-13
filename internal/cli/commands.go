package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/vaakian/hayate/internal/control"
)

// headers collects -H "Name: value".
type headers map[string]string

func (h headers) String() string { return "" }
func (h headers) Set(v string) error {
	k, val, ok := strings.Cut(v, ":")
	if !ok || strings.TrimSpace(k) == "" {
		return fmt.Errorf("header %q: want \"Name: value\"", v)
	}
	h[strings.TrimSpace(k)] = strings.TrimSpace(val)
	return nil
}

// optBool is a flag that may be left unset: --sequential, --sequential=false.
type optBool struct{ v *bool }

func (b *optBool) String() string {
	if b.v == nil {
		return ""
	}
	return strconv.FormatBool(*b.v)
}
func (b *optBool) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	b.v = &v
	return nil
}
func (b *optBool) IsBoolFlag() bool { return true }

// addFlags are the choices add and get share.
type addFlags struct {
	dir, out, checksum, seed, limit string
	conns                           int
	header                          headers
	sequential, paused, json        bool
}

func (f *addFlags) register(fs *flag.FlagSet, withJSON bool) {
	f.header = headers{}
	fs.StringVar(&f.dir, "d", "", "save into `dir` (default: the app's download folder)")
	fs.StringVar(&f.out, "o", "", "save a web download as `name`, or path/name")
	fs.IntVar(&f.conns, "c", 0, "web: open up to `n` connections (1-32)")
	fs.StringVar(&f.limit, "l", "", "this download's speed `limit` (500K, 5M)")
	fs.StringVar(&f.checksum, "checksum", "", "web: verify the file, `sha256:hex` (or sha1:, md5:)")
	fs.Var(f.header, "H", "web: send a header, \"Name: value\" (repeatable)")
	fs.BoolVar(&f.sequential, "sequential", false, "torrents: download in order, to play while it comes")
	fs.StringVar(&f.seed, "seed", "", "torrents: seed `default`, none, forever, or to a ratio such as 2")
	fs.BoolVar(&f.paused, "paused", false, "add paused (to choose a torrent's files first)")
	if withJSON {
		fs.BoolVar(&f.json, "json", false, "print JSON")
	}
}

// request makes the API request, reading - from stdin and resolving
// relative paths against the working directory.
func (f *addFlags) request(c *ctx, args []string) (control.AddRequest, error) {
	req := control.AddRequest{
		Connections: f.conns, Checksum: f.checksum, Headers: f.header,
		Sequential: f.sequential, Seeding: f.seed, Paused: f.paused,
	}
	if len(f.header) == 0 {
		req.Headers = nil
	}
	var err error
	if f.limit != "" {
		if req.LimitKBps, err = parseRate(f.limit); err != nil {
			return req, err
		}
	}
	if f.dir != "" {
		if req.Dir, err = absPath(f.dir); err != nil {
			return req, err
		}
	}
	if f.out != "" {
		if strings.ContainsRune(f.out, '/') {
			p, err := absPath(f.out)
			if err != nil {
				return req, err
			}
			req.Dir, req.Name = filepath.Dir(p), filepath.Base(p)
		} else {
			req.Name = f.out
		}
	}
	for _, a := range args {
		if a == "-" {
			sc := bufio.NewScanner(c.env.Stdin)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			for sc.Scan() {
				if l := strings.TrimSpace(sc.Text()); l != "" && !strings.HasPrefix(l, "#") {
					req.Sources = append(req.Sources, l)
				}
			}
			if err := sc.Err(); err != nil {
				return req, err
			}
			continue
		}
		if !isLink(a) {
			if a, err = absPath(a); err != nil {
				return req, err
			}
			if _, err := os.Stat(a); err != nil {
				return req, fmt.Errorf("%s: not a link, and no such file (to follow a download, use hayate wait ID)", a)
			}
		}
		req.Sources = append(req.Sources, a)
	}
	if len(req.Sources) == 0 {
		return req, errors.New("nothing to add")
	}
	return req, nil
}

func cmdAdd(c *ctx, args []string) int {
	fs := c.flags()
	var f addFlags
	f.register(fs, true)
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) == 0 {
		return c.usage("nothing to add")
	}
	req, err := f.request(c, pos)
	if err != nil {
		return c.usage("%v", err)
	}
	added, code := c.add(req)
	if added == nil {
		return code
	}
	if f.json {
		c.printJSON(added)
		return code
	}
	for _, a := range added {
		switch {
		case a.Error != "":
		case a.Existing:
			c.out("%s\n", a.ID)
			fmt.Fprintf(c.env.Stderr, "%s was added already\n", short(a.ID))
		default:
			c.out("%s\n", a.ID)
		}
	}
	return code
}

// add sends req and reports what failed.
func (c *ctx) add(req control.AddRequest) ([]control.Added, int) {
	if err := c.ready(); err != nil {
		return nil, c.fail(err)
	}
	added, err := c.cl.Add(c.ctx, req)
	if err != nil {
		return nil, c.fail(err)
	}
	code := ExitOK
	for _, a := range added {
		if a.Error != "" {
			c.errf("%s: %s", clip(a.Source, 80), a.Error)
			code = ExitFailed
		}
	}
	return added, code
}

func cmdGet(c *ctx, args []string) int {
	fs := c.flags()
	var f addFlags
	f.register(fs, false)
	timeout := fs.Duration("t", 0, "give up waiting after `duration` (the download goes on)")
	quiet := fs.Bool("q", false, "no progress")
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) == 0 {
		return c.usage("nothing to download")
	}
	if f.paused {
		return c.usage("get waits for the download: use add --paused")
	}
	req, err := f.request(c, pos)
	if err != nil {
		return c.usage("%v", err)
	}
	added, code := c.add(req)
	var ids []string
	for _, a := range added {
		if a.ID != "" {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		return max(code, ExitFailed)
	}
	tasks, wcode := c.wait(ids, *timeout, !*quiet)
	for _, t := range tasks {
		if t.Complete {
			c.out("%s\n", t.Path)
		}
	}
	return max(code, wcode)
}

func cmdWait(c *ctx, args []string) int {
	fs := c.flags()
	timeout := fs.Duration("t", 0, "give up after `duration`, such as 30m (the downloads go on)")
	quiet := fs.Bool("q", false, "no progress")
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) == 0 {
		return c.usage("wait for what? give IDs")
	}
	var ids []string
	for _, ref := range pos {
		d, err := c.cl.Task(c.ctx, ref)
		if err != nil {
			return c.fail(err)
		}
		ids = append(ids, d.ID)
	}
	tasks, code := c.wait(ids, *timeout, !*quiet)
	for _, t := range tasks {
		if t.Complete {
			c.out("%s\n", t.Path)
		}
	}
	return code
}

// wait follows ids until each is complete or failed, drawing progress on
// a terminal. Ctrl-C stops waiting, not downloading.
func (c *ctx) wait(ids []string, timeout time.Duration, show bool) ([]control.Task, int) {
	ctx, stop := c.interrupt()
	defer stop()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	show = show && c.env.TTY
	p := &progress{w: c.env.Stderr}
	var last []control.Task
	for {
		tasks, err := c.cl.Tasks(c.ctx, ids...)
		if err != nil {
			p.clear()
			return last, c.fail(err)
		}
		byID := map[string]control.Task{}
		for _, t := range tasks {
			byID[t.ID] = t
		}
		last = last[:0]
		finished, failed := 0, 0
		for _, id := range ids {
			t, ok := byID[id]
			if !ok {
				t = control.Task{ID: id, Status: "error", Error: "removed"}
			}
			last = append(last, t)
			switch {
			case t.Complete:
				finished++
			case t.Failed():
				failed++
			}
		}
		if show {
			p.draw(last)
		}
		if finished+failed == len(ids) {
			p.clear()
			for _, t := range last {
				if t.Failed() {
					c.errf("%s %s: %s", short(t.ID), t.Name, t.Error)
				}
			}
			if failed > 0 {
				return last, ExitFailed
			}
			return last, ExitOK
		}
		select {
		case <-ctx.Done():
			p.clear()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				c.errf("timed out; the downloads go on in Hayate (hayate ls)")
				return last, ExitTimeout
			}
			fmt.Fprintln(c.env.Stderr, "Stopped waiting; the downloads go on in Hayate (hayate ls).")
			return last, ExitDetached
		case <-time.After(time.Second):
		}
	}
}

// progress draws tasks' lines in place.
type progress struct {
	w     interface{ Write([]byte) (int, error) }
	lines int
}

func (p *progress) draw(ts []control.Task) {
	var b strings.Builder
	if p.lines > 0 {
		fmt.Fprintf(&b, "\x1b[%dF", p.lines)
	}
	for _, t := range ts {
		b.WriteString("\x1b[2K")
		status := t.Status
		if t.Status == "downloading" || t.Status == "connecting" {
			status = speed(t.DownRate)
			if e := eta(t.ETA); e != "" {
				status += "  " + e
			}
		}
		pct := fmt.Sprintf("%5.1f%%", 100*t.Progress)
		if t.Size == 0 && !t.Complete {
			pct = "    …"
		}
		fmt.Fprintf(&b, "%s %s %-22s %s\n", bar(t.Progress, 20), pct, clip(status, 22), clip(t.Name, 50))
	}
	p.lines = len(ts)
	fmt.Fprint(p.w, b.String())
}

func (p *progress) clear() {
	if p.lines > 0 {
		fmt.Fprintf(p.w, "\x1b[%dF\x1b[J", p.lines)
		p.lines = 0
	}
}

func cmdList(c *ctx, args []string) int {
	fs := c.flags()
	status := fs.String("s", "", "only downloads in `status`: active, downloading, seeding, done, paused, error, queued")
	quiet := fs.Bool("q", false, "print IDs only")
	asJSON := fs.Bool("json", false, "print JSON")
	if _, err := parse(fs, args); err != nil {
		return c.fail(err)
	}
	tasks, err := c.cl.Tasks(c.ctx)
	if err != nil {
		return c.fail(err)
	}
	if *status != "" {
		tasks = slices.DeleteFunc(tasks, func(t control.Task) bool { return !statusIs(t, *status) })
	}
	switch {
	case *asJSON:
		return c.printJSON(tasks)
	case *quiet:
		for _, t := range tasks {
			c.out("%s\n", t.ID)
		}
		return ExitOK
	case len(tasks) == 0:
		fmt.Fprintln(c.env.Stderr, "No downloads.")
		return ExitOK
	}
	tw := tabwriter.NewWriter(c.env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tDONE\tSIZE\tSPEED\tETA\tNAME")
	for _, t := range tasks {
		sp := ""
		if t.DownRate >= 1 {
			sp = "↓" + speed(t.DownRate)
		} else if t.UpRate >= 1 {
			sp = "↑" + speed(t.UpRate)
		}
		fmt.Fprintf(tw, "%s\t%s\t%.0f%%\t%s\t%s\t%s\t%s\n", short(t.ID), t.Status, 100*t.Progress, size(t.Size), sp, eta(t.ETA), clip(t.Name, 60))
	}
	tw.Flush()
	return ExitOK
}

// statusIs matches a task to a status filter.
func statusIs(t control.Task, s string) bool {
	switch s {
	case "active":
		return slices.Contains([]string{"downloading", "metadata", "connecting", "verifying", "queued"}, t.Status)
	case "done", "complete":
		return t.Complete
	case "failed":
		return t.Failed()
	}
	return t.Status == s
}

func cmdInfo(c *ctx, args []string) int {
	fs := c.flags()
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) != 1 {
		return c.usage("give one ID")
	}
	d, err := c.cl.Task(c.ctx, pos[0])
	if err != nil {
		return c.fail(err)
	}
	if *asJSON {
		return c.printJSON(d)
	}
	tw := tabwriter.NewWriter(c.env.Stdout, 0, 0, 2, ' ', 0)
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(tw, "%s\t%s\n", k, v)
		}
	}
	row("ID", d.ID)
	row("Name", d.Name)
	row("Kind", d.Kind)
	row("Status", d.Status)
	row("Progress", fmt.Sprintf("%.1f%% of %s", 100*d.Progress, size(d.Size)))
	if d.DownRate >= 1 || d.UpRate >= 1 {
		row("Speed", fmt.Sprintf("↓ %s  ↑ %s", speed(d.DownRate), speed(d.UpRate)))
	}
	row("ETA", eta(d.ETA))
	row("Path", d.Path)
	row("URL", d.URL)
	row("Error", d.Error)
	if d.Kind == "web" {
		row("Connections", fmt.Sprintf("%d of up to %d", d.Connections, d.Options.Connections))
		row("Resumable", strconv.FormatBool(d.Resumable))
		row("Checksum", d.Options.Checksum)
		row("Headers", strings.Join(d.Options.HeaderNames, ", "))
	} else {
		row("Peers", fmt.Sprintf("%d (%d seeds)", d.Peers, d.Seeds))
		row("Uploaded", size(d.Uploaded))
		row("Order", map[bool]string{true: "sequential", false: "rarest first"}[d.Options.Sequential])
		row("Seeding", d.Options.Seeding)
	}
	row("Limit", limit(d.Options.LimitKBps))
	row("Added", d.AddedAt.Local().Format("2006-01-02 15:04"))
	tw.Flush()
	if len(d.Routes) > 0 {
		c.out("\nRoutes\n")
		tw = tabwriter.NewWriter(c.env.Stdout, 0, 0, 2, ' ', 0)
		for _, r := range d.Routes {
			fmt.Fprintf(tw, "  %s\t%d conns\t%s\t%s\n", r.Path, r.Connections, speed(r.Rate), size(r.Bytes))
		}
		tw.Flush()
	}
	if len(d.Files) > 0 {
		c.out("\nFiles\n")
		printFiles(c, d.Files)
	}
	if len(d.TopPeers) > 0 {
		c.out("\nPeers (fastest %d)\n", min(len(d.TopPeers), 10))
		tw = tabwriter.NewWriter(c.env.Stdout, 0, 0, 2, ' ', 0)
		for _, p := range d.TopPeers[:min(len(d.TopPeers), 10)] {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t↓%s\t%.0f%%\n", p.Addr, p.Network, clip(p.Client, 20), speed(p.DownRate), 100*p.Progress)
		}
		tw.Flush()
	}
	return ExitOK
}

func printFiles(c *ctx, files []control.File) {
	tw := tabwriter.NewWriter(c.env.Stdout, 0, 0, 2, ' ', 0)
	for _, f := range files {
		mark := "[x]"
		if !f.Wanted {
			mark = "[ ]"
		}
		p := 0.0
		if f.Size > 0 {
			p = float64(f.Done) / float64(f.Size)
		}
		fmt.Fprintf(tw, "  %d\t%s\t%.0f%%\t%s\t%s\n", f.Index, mark, 100*p, size(f.Size), f.Path)
	}
	tw.Flush()
}

func cmdPause(c *ctx, args []string) int  { return c.idsCommand(args, c.cl.Pause, "Paused") }
func cmdResume(c *ctx, args []string) int { return c.idsCommand(args, c.cl.Resume, "Resumed") }

func (c *ctx) idsCommand(args []string, do func(context.Context, ...string) ([]string, error), done string) int {
	fs := c.flags()
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) == 0 {
		return c.usage("give IDs, or all")
	}
	ids, err := do(c.ctx, pos...)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.env.Stderr, "%s %d download(s).\n", done, len(ids))
	return ExitOK
}

func cmdRemove(c *ctx, args []string) int {
	fs := c.flags()
	del := fs.Bool("delete", false, "delete the downloaded files too")
	yes := fs.Bool("y", false, "don't ask before deleting files")
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) == 0 {
		return c.usage("give IDs")
	}
	if *del && !*yes {
		var names []string
		for _, ref := range pos {
			d, err := c.cl.Task(c.ctx, ref)
			if err != nil {
				return c.fail(err)
			}
			names = append(names, "  "+d.Path)
		}
		if !c.env.Interactive {
			return c.usage("--delete without a terminal to ask: add -y")
		}
		fmt.Fprintf(c.env.Stderr, "Delete these from disk?\n%s\n[y/N] ", strings.Join(names, "\n"))
		ans, _ := bufio.NewReader(c.env.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
			fmt.Fprintln(c.env.Stderr, "Nothing removed.")
			return ExitOK
		}
	}
	ids, err := c.cl.Remove(c.ctx, *del, pos...)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.env.Stderr, "Removed %d download(s).\n", len(ids))
	return ExitOK
}

func cmdSet(c *ctx, args []string) int {
	fs := c.flags()
	conns := fs.Int("c", 0, "web: connections, 1-32")
	lim := fs.String("l", "", "speed `limit` (500K, 5M, 0 for none)")
	var seq optBool
	fs.Var(&seq, "sequential", "torrents: download in order (--sequential=false: rarest first)")
	seed := fs.String("seed", "", "torrents: seed `default`, none, forever or to a ratio")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) != 1 {
		return c.usage("give one ID")
	}
	var p control.OptionsPatch
	if *conns != 0 {
		p.Connections = conns
	}
	if *lim != "" {
		v, err := parseRate(*lim)
		if err != nil {
			return c.usage("%v", err)
		}
		p.LimitKBps = &v
	}
	p.Sequential = seq.v
	if *seed != "" {
		p.Seeding = seed
	}
	if p == (control.OptionsPatch{}) {
		return c.usage("nothing to change")
	}
	d, err := c.cl.SetOptions(c.ctx, pos[0], p)
	if err != nil {
		return c.fail(err)
	}
	if *asJSON {
		return c.printJSON(d.Options)
	}
	fmt.Fprintf(c.env.Stderr, "%s: limit %s", short(d.ID), limit(d.Options.LimitKBps))
	if d.Kind == "web" {
		fmt.Fprintf(c.env.Stderr, ", %d connections\n", d.Options.Connections)
	} else {
		fmt.Fprintf(c.env.Stderr, ", sequential %t, seeding %s\n", d.Options.Sequential, d.Options.Seeding)
	}
	return ExitOK
}

func cmdFiles(c *ctx, args []string) int {
	fs := c.flags()
	only := fs.String("only", "", "download only these files, by `index`")
	want := fs.String("want", "", "download these files too")
	skip := fs.String("skip", "", "skip these files")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) != 1 {
		return c.usage("give one ID")
	}
	var req control.FilesRequest
	for _, x := range []struct {
		s   string
		dst *[]int
	}{{*only, &req.Only}, {*want, &req.Want}, {*skip, &req.Skip}} {
		if x.s == "" {
			continue
		}
		if *x.dst, err = parseList(x.s); err != nil {
			return c.usage("%v", err)
		}
	}
	var d control.Detail
	if req.Only == nil && req.Want == nil && req.Skip == nil {
		d, err = c.cl.Task(c.ctx, pos[0])
	} else {
		d, err = c.cl.SetFiles(c.ctx, pos[0], req)
	}
	if err != nil {
		return c.fail(err)
	}
	if *asJSON {
		return c.printJSON(d.Files)
	}
	if len(d.Files) == 0 {
		fmt.Fprintln(c.env.Stderr, "No files to choose: a web download, or a magnet still fetching its metadata.")
		return ExitOK
	}
	printFiles(c, d.Files)
	return ExitOK
}

func cmdOpen(c *ctx, args []string) int   { return c.openPath(args, false) }
func cmdReveal(c *ctx, args []string) int { return c.openPath(args, true) }

func (c *ctx) openPath(args []string, reveal bool) int {
	pos, err := parse(c.flags(), args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) != 1 {
		return c.usage("give one ID")
	}
	d, err := c.cl.Task(c.ctx, pos[0])
	if err != nil {
		return c.fail(err)
	}
	if !reveal && !d.Complete {
		return c.fail(fmt.Errorf("%s is not finished (%s)", d.Name, d.Status))
	}
	cmd := exec.Command("open", d.Path)
	if reveal {
		if _, err := os.Stat(d.Path); err != nil {
			cmd = exec.Command("open", d.Dir)
		} else {
			cmd = exec.Command("open", "-R", d.Path)
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return c.fail(fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out))))
	}
	return ExitOK
}

func cmdLimit(c *ctx, args []string) int {
	pos, err := parse(c.flags(), args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) > 2 {
		return c.usage("give a download limit, and an upload limit")
	}
	var st control.Settings
	if len(pos) == 0 {
		st, err = c.cl.Settings(c.ctx)
	} else {
		var p control.SettingsPatch
		down, err := parseRate(pos[0])
		if err != nil {
			return c.usage("%v", err)
		}
		p.MaxDownKBps = &down
		if len(pos) == 2 {
			up, err := parseRate(pos[1])
			if err != nil {
				return c.usage("%v", err)
			}
			p.MaxUpKBps = &up
		}
		st, err = c.cl.UpdateSettings(c.ctx, p)
	}
	if err != nil {
		return c.fail(err)
	}
	c.out("download %s, upload %s\n", limit(st.MaxDownKBps), limit(st.MaxUpKBps))
	return ExitOK
}

func cmdSearch(c *ctx, args []string) int {
	fs := c.flags()
	n := fs.Int("n", 20, "show up to `count` results")
	add := fs.String("add", "", "add these results, by `number` (1,3)")
	dir := fs.String("d", "", "with --add: save into `dir`")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) == 0 {
		return c.usage("search for what?")
	}
	if err := c.ready(); err != nil {
		return c.fail(err)
	}
	res, err := c.cl.Search(c.ctx, strings.Join(pos, " "), *n)
	if err != nil {
		return c.fail(err)
	}
	for _, f := range res.Failed {
		c.errf("%s: %s", f.Source, f.Error)
	}
	if *add != "" {
		picks, err := parseList(*add)
		if err != nil {
			return c.usage("%v", err)
		}
		req := control.AddRequest{}
		if *dir != "" {
			if req.Dir, err = absPath(*dir); err != nil {
				return c.fail(err)
			}
		}
		for _, i := range picks {
			if i < 1 || i > len(res.Results) {
				return c.usage("no result %d", i)
			}
			req.Sources = append(req.Sources, res.Results[i-1].Link)
		}
		added, code := c.add(req)
		for _, a := range added {
			if a.ID != "" {
				c.out("%s\n", a.ID)
			}
		}
		return code
	}
	if *asJSON {
		return c.printJSON(res)
	}
	if len(res.Results) == 0 {
		fmt.Fprintln(c.env.Stderr, "Nothing found.")
		return ExitOK
	}
	tw := tabwriter.NewWriter(c.env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "#\tSEEDS\tSIZE\tSOURCE\tTITLE")
	for i, r := range res.Results {
		seeds := "?"
		if r.Seeders >= 0 {
			seeds = strconv.Itoa(r.Seeders)
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", i+1, seeds, size(r.Size), clip(r.Source, 16), clip(r.Title, 70))
	}
	tw.Flush()
	fmt.Fprintln(c.env.Stderr, "\nAdd with: hayate search --add 1 "+strings.Join(pos, " "))
	return ExitOK
}

func cmdStatus(c *ctx, args []string) int {
	fs := c.flags()
	asJSON := fs.Bool("json", false, "print JSON")
	if _, err := parse(fs, args); err != nil {
		return c.fail(err)
	}
	st, err := c.cl.Status(c.ctx)
	if err != nil {
		return c.fail(err)
	}
	if *asJSON {
		st.Network.Probes, st.Network.History = nil, nil
		return c.printJSON(st)
	}
	c.out("Hayate %s: ↓ %s  ↑ %s\n", st.Version, speed(st.DownRate), speed(st.UpRate))
	var keys []string
	for k := range st.Counts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", st.Counts[k], k))
	}
	if len(parts) == 0 {
		parts = []string{"no downloads"}
	}
	c.out("%s\n", strings.Join(parts, ", "))
	n := st.Network
	switch {
	case n.Probing && !n.Ready:
		c.out("Route: probing the network…\n")
	default:
		c.out("Route: peers %s, trackers %s (%s mode)\n", n.PeerPath, n.TrackerPath, n.Mode)
	}
	return ExitOK
}

func cmdNet(c *ctx, args []string) int {
	fs := c.flags()
	asJSON := fs.Bool("json", false, "print JSON")
	if _, err := parse(fs, args); err != nil {
		return c.fail(err)
	}
	st, err := c.cl.Status(c.ctx)
	if err != nil {
		return c.fail(err)
	}
	n := st.Network
	if *asJSON {
		return c.printJSON(n)
	}
	tw := tabwriter.NewWriter(c.env.Stdout, 0, 0, 2, ' ', 0)
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(tw, "%s\t%s\n", k, v)
		}
	}
	row("Mode", n.Mode)
	row("Network", n.Environment)
	row("VPN", n.VPN)
	row("Peers", n.PeerPath)
	row("Trackers", n.TrackerPath)
	row("uTP / IPv6", fmt.Sprintf("%t / %t", n.UTP, n.IPv6))
	if n.Port > 0 {
		row("Port", strconv.Itoa(n.Port))
	}
	row("Why", n.Why)
	if !n.DecidedAt.IsZero() {
		row("Decided", n.DecidedAt.Local().Format("15:04:05"))
	}
	row("Error", n.Error)
	if n.Probing {
		row("", "probing now…")
	}
	tw.Flush()
	for _, p := range n.Probes {
		c.out("\n%s\n", p.Path)
		tw = tabwriter.NewWriter(c.env.Stdout, 0, 0, 2, ' ', 0)
		for _, ch := range p.Checks {
			res := fmt.Sprintf("%.0f ms", ch.RTTms)
			if !ch.OK {
				res = "✗ " + ch.Error
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", ch.Kind, ch.Target, res)
		}
		tw.Flush()
	}
	return ExitOK
}

func cmdReprobe(c *ctx, args []string) int {
	if _, err := parse(c.flags(), args); err != nil {
		return c.fail(err)
	}
	if err := c.cl.Reprobe(c.ctx); err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.env.Stderr, "Probing; see hayate net in a few seconds.")
	return ExitOK
}

func cmdSettings(c *ctx, args []string) int {
	fs := c.flags()
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return c.fail(err)
	}
	var st control.Settings
	if len(pos) == 0 {
		st, err = c.cl.Settings(c.ctx)
	} else {
		var p control.SettingsPatch
		if err := settingsPatch(&p, pos); err != nil {
			return c.usage("%v", err)
		}
		st, err = c.cl.UpdateSettings(c.ctx, p)
	}
	if err != nil {
		return c.fail(err)
	}
	if *asJSON {
		return c.printJSON(st)
	}
	b, _ := json.Marshal(st)
	var m map[string]any
	json.Unmarshal(b, &m)
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	tw := tabwriter.NewWriter(c.env.Stdout, 0, 0, 2, ' ', 0)
	for _, k := range keys {
		v, _ := json.Marshal(m[k])
		fmt.Fprintf(tw, "%s\t%s\n", k, v)
	}
	tw.Flush()
	return ExitOK
}

// settingsPatch reads key=value pairs into p, by p's JSON names.
func settingsPatch(p *control.SettingsPatch, pairs []string) error {
	rv := reflect.ValueOf(p).Elem()
	fields := map[string]reflect.Value{}
	var names []string
	for i := range rv.NumField() {
		name, _, _ := strings.Cut(rv.Type().Field(i).Tag.Get("json"), ",")
		fields[name] = rv.Field(i)
		names = append(names, name)
	}
	for _, pair := range pairs {
		k, v, ok := strings.Cut(pair, "=")
		f, known := fields[strings.TrimSpace(k)]
		if !ok || !known {
			return fmt.Errorf("%q: want key=value, keys %s", pair, strings.Join(names, ", "))
		}
		v = strings.TrimSpace(v)
		ptr := reflect.New(f.Type().Elem())
		switch ptr.Elem().Kind() {
		case reflect.String:
			if k == "download_dir" {
				p, err := absPath(v)
				if err != nil {
					return err
				}
				v = p
			}
			ptr.Elem().SetString(v)
		case reflect.Bool:
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("%s: want true or false", k)
			}
			ptr.Elem().SetBool(b)
		case reflect.Int:
			var n int
			var err error
			if strings.HasSuffix(k, "_kbps") {
				n, err = parseRate(v)
			} else {
				n, err = strconv.Atoi(v)
			}
			if err != nil {
				return fmt.Errorf("%s: %v", k, err)
			}
			ptr.Elem().SetInt(int64(n))
		case reflect.Float64:
			x, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return fmt.Errorf("%s: want a number", k)
			}
			ptr.Elem().SetFloat(x)
		}
		f.Set(ptr)
	}
	return nil
}
