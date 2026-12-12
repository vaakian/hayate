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

// addInput adds what was pasted, dropped or opened: magnet links, .torrent
// files and links to them, one per line.
func (a *app) addInput(text string) {
	added, failed := 0, 0
	var lastErr error
	var later []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		var err error
		switch {
		case line == "":
			continue
		case strings.HasPrefix(strings.ToLower(line), "magnet:"):
			_, err = a.eng.AddMagnet(line, "")
		case strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://"):
			later = append(later, line)
			continue
		case strings.HasSuffix(strings.ToLower(line), ".torrent"):
			_, err = a.eng.AddTorrentFile(strings.TrimPrefix(line, "file://"), "")
		default:
			err = errors.New(msg.NotATorrent(line))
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
	for _, link := range later {
		a.addURL(link)
	}
	if added > 0 {
		a.toast(msg.Added(added))
	}
	if failed > 0 {
		a.toastErr(lastErr.Error())
	}
	a.poke()
}

// addURL downloads a .torrent off the main thread and adds it.
func (a *app) addURL(link string) {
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
	a.eng.SetPaused(id, st != engine.StatusPaused)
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
		a.addURL(r.TorrentURL)
	}
}
