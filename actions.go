package main

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/search"
	msg "github.com/vaakian/hayate/locales"
)

// toast says something briefly, when the window shows.
func (a *app) toast(text string) {
	if a.c != nil {
		a.c.Toast(text)
	}
}

func (a *app) toastErr(text string) {
	if a.c != nil {
		a.c.AddToast(ui.Toast{Title: text, Type: "error"})
	}
}

// addInput adds what was pasted, dropped or opened: links of any kind and
// .torrent files, one per line.
func (a *app) addInput(text string) { a.addInputWith(text, engine.AddOptions{}) }

// addInputWith adds links and files with the user's choices.
func (a *app) addInputWith(text string, o engine.AddOptions) {
	added, failed := 0, 0
	var lastErr error
	var later []string
	for _, line := range links(text) {
		var err error
		var id string
		switch {
		case strings.HasPrefix(strings.ToLower(line), "magnet:"):
			id, err = a.eng.AddURL(context.Background(), line, o)
		case strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://"):
			later = append(later, line)
			continue
		case strings.HasSuffix(strings.ToLower(line), ".torrent"):
			id, err = a.eng.AddTorrentFile(strings.TrimPrefix(line, "file://"), o.Dir)
			if err == nil {
				a.eng.SetTaskOptions(id, o)
				if o.Paused {
					a.eng.SetPaused(id, true)
				}
			}
		default:
			err = errors.New(msg.NotALink(line))
		}
		switch {
		case errors.Is(err, engine.ErrExists):
			a.toast(msg.AlreadyAdded())
		case err != nil:
			failed++
			lastErr = err
		default:
			added++
		}
	}
	if len(later) > 0 {
		a.addURLs(later, o)
	}
	if added > 0 {
		a.toast(msg.Added(added))
	}
	if failed > 0 {
		a.toastErr(lastErr.Error())
	}
	a.poke()
}

// links splits text into what to add, one per line, unwrapping
// hayate://add?url=… links.
func links(text string) []string {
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

// addURLs adds web links off the main thread, in order: one may be a
// .torrent to fetch first.
func (a *app) addURLs(links []string, o engine.AddOptions) {
	c := a.c
	go func() {
		added, exists := 0, 0
		var errs []error
		for _, link := range links {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			_, err := a.eng.AddURL(ctx, link, o)
			cancel()
			switch {
			case errors.Is(err, engine.ErrExists):
				exists++
			case err != nil:
				errs = append(errs, err)
			default:
				added++
			}
		}
		post(c, func() {
			if exists > 0 {
				a.toast(msg.AlreadyAdded())
			}
			if len(errs) > 0 {
				a.toastErr(msg.CouldNotAdd(errs[len(errs)-1].Error()))
			}
			if added > 0 {
				a.toast(msg.Added(added))
			}
			a.poke()
		})
	}()
}

// addTorrentURL fetches a .torrent off the main thread and adds it.
func (a *app) addTorrentURL(link string) {
	c := a.c
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, err := a.eng.AddTorrentURL(ctx, link, "")
		post(c, func() {
			switch {
			case errors.Is(err, engine.ErrExists):
				a.toast(msg.AlreadyAdded())
			case err != nil:
				a.toastErr(msg.CouldNotAdd(err.Error()))
			default:
				a.toast(msg.Added(1))
			}
			a.poke()
		})
	}()
}

// post runs fn on the main thread: through the window's context, or at
// once without one (tests).
func post(c *ui.Context, fn func()) {
	if c == nil {
		fn()
		return
	}
	c.Post(fn)
}

// poke asks the sampler for a reading now.
func (a *app) poke() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// addFiles adds .torrent files dropped on the window or chosen.
func (a *app) addFiles(paths []string) {
	var torrents []string
	for _, p := range paths {
		if strings.EqualFold(filepath.Ext(p), ".torrent") {
			torrents = append(torrents, p)
		}
	}
	if len(torrents) == 0 {
		a.toastErr(msg.DropTorrents())
		return
	}
	a.addInput(strings.Join(torrents, "\n"))
}

func (a *app) togglePause(id string) {
	if id == "" {
		return
	}
	st := a.stat(id).Status
	a.eng.SetPaused(id, st != engine.StatusPaused && st != engine.StatusError)
	a.poke()
}

func (a *app) setAllPaused(paused bool) {
	for id := range a.stats {
		a.eng.SetPaused(id, paused)
	}
	a.poke()
}

func (a *app) remove(id string, deleteFiles bool) {
	if err := a.eng.Remove(id, deleteFiles); err != nil {
		a.toastErr(err.Error())
	}
	if a.selected.Peek() == id {
		a.selected.Set("")
	}
	a.poke()
}

// finished tells of a finished download.
func (a *app) finished(name string) {
	a.toast(msg.Finished(name))
	a.notify(msg.FinishedTitle(), name)
}

// providers are the search sources the settings name.
func providers(st engine.Settings) []search.Provider {
	var out []search.Provider
	for _, ix := range st.Indexers {
		if ix.URL != "" {
			out = append(out, search.Torznab{Label: ix.Name, URL: ix.URL, APIKey: ix.APIKey})
		}
	}
	if st.Archive {
		out = append(out, search.Archive{})
	}
	return out
}

// runSearch searches every source off the main thread.
func (a *app) runSearch() {
	q := strings.TrimSpace(a.searchQuery.Peek())
	if q == "" {
		return
	}
	ps := providers(a.eng.Settings())
	if len(ps) == 0 {
		a.toastErr(msg.NoSources())
		return
	}
	a.searchGen++
	gen := a.searchGen
	a.searching.Set(true)
	c := a.c
	hc := a.eng.HTTPClient(25 * time.Second)
	go func() {
		out := search.Search(context.Background(), hc, ps, q, 25*time.Second)
		post(c, func() {
			if gen != a.searchGen {
				return
			}
			a.searching.Set(false)
			a.results.Set(out.Results)
			a.searchErrs.Set(out.Failed)
		})
	}()
}

// download adds a search result.
func (a *app) download(r search.Result) {
	if r.Magnet != "" {
		a.addInput(r.Magnet)
		return
	}
	if u, err := url.Parse(r.TorrentURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		a.toast(msg.Fetching(r.Title))
		a.addTorrentURL(r.TorrentURL)
	}
}

// startClipboardWatch offers to download links copied elsewhere, when the
// setting asks for it, until the view goes.
func (a *app) startClipboardWatch() {
	c := a.c
	if c == nil {
		return
	}
	last := c.Clipboard().Text()
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	go func() {
		t := time.NewTicker(1500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if !a.eng.Settings().WatchClipboard {
				continue
			}
			c.Post(func() {
				text := c.Clipboard().Text()
				if text == last {
					return
				}
				last = text
				a.offer(strings.TrimSpace(text))
			})
		}
	}()
}

// offer shows a toast to download links just copied, unless they're in
// the list already.
func (a *app) offer(text string) {
	if !isLink(text) {
		return
	}
	for id := range a.stats {
		t := a.stat(id)
		if (t.URL != "" && strings.Contains(text, t.URL)) || strings.Contains(strings.ToLower(text), id) {
			return
		}
	}
	desc := text
	if r := []rune(desc); len(r) > 90 {
		desc = string(r[:89]) + "…"
	}
	a.c.AddToast(ui.Toast{
		ID: "clipboard", Title: msg.ClipboardLink(), Description: desc, Timeout: 10 * time.Second,
		Action: msg.Download(), OnAction: func() { a.addInput(text) },
	})
}
