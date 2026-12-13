package main

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/search"
	msg "github.com/vaakian/hayate/locales"
)

// searchPage searches the sources the settings name.
func (a *app) searchPage() {
	var field ui.Element
	a.titleBar(msg.PageSearch, func() {
		ui.Spacer()
		ui.SearchField(a.searchQuery).Placeholder(msg.SearchPlaceholder()).OnSubmit(a.runSearch).
			Ref(&field).Style(s.Grow(1), s.Width(0), s.MaxWidth(420), s.MarginRight(4))
		ui.Button(msg.Search()).OnClick(a.runSearch).
			Disabled(func() bool { return strings.TrimSpace(a.searchQuery.Get()) == "" || a.searching.Get() })
		button(icGear, msg.SearchSources(), func() { a.prefs.Set(true) }).Style(s.MarginLeft(4))
	})
	ui.Show(a.searching.Get, func() {
		ui.ProgressBar(-1.0).Style(s.Height(2)).Label(msg.Searching())
	})
	ui.Show(func() bool { return len(a.searchErrs.Get()) > 0 }, func() {
		ui.Text(func() string {
			var p []string
			for _, e := range a.searchErrs.Get() {
				p = append(p, e.Source+": "+e.Err.Error())
			}
			return msg.SourcesFailed(strings.Join(p, "; "))
		}).Style(small, s.TextColor(s.Palette.Warning), s.Padding(6, 18), s.Wrap(true))
	})
	ui.Show(func() bool { return len(a.results.Get()) == 0 }, func() {
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(24)).Children(func() {
			ui.Icon(icSearch).Style(s.Width(36), s.Height(36), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string {
				if a.searching.Get() {
					return msg.Searching()
				}
				return msg.SearchEmpty()
			}).Style(heading)
			ui.Text(msg.SearchHint()).Style(muted, s.MaxWidth(460), s.TextAlign(s.Center), s.Wrap(true))
		})
	}, func() {
		ui.List(a.results, search.Result.Key, a.resultRow).
			OnActivate(a.download).RowLabel(func(r search.Result) string { return r.Title }).
			Label(msg.PageSearch()).Style(s.Grow(1), s.Height(0))
	})
	field.Focus()
}

func (a *app) resultRow(r search.Result, row ui.ListRow) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Padding(9, 18)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Width(0), s.Gap(3)).Children(func() {
			ui.Text(r.Title).Style(nameSt, s.Grow(0), s.Width(s.Fill))
			var meta []string
			meta = append(meta, r.Source)
			if r.Size > 0 {
				meta = append(meta, size(r.Size))
			}
			if r.Seeders >= 0 {
				meta = append(meta, msg.Seeders(r.Seeders, r.Leechers))
			} else if r.Popularity > 0 {
				meta = append(meta, msg.Downloads(fmt.Sprint(r.Popularity)))
			}
			if !r.Published.IsZero() {
				meta = append(meta, r.Published.Format("2006-01-02"))
			}
			ui.Text(strings.Join(meta, " · ")).Style(small, nums, s.NoWrap(true))
		})
		ui.Button(msg.Download()).OnClick(func() { a.download(r) })
	})
	row.Element().ContextMenu(func(m *ui.Menu) {
		m.Item(msg.Download()).OnClick(func() { a.download(r) })
		if r.Page != "" {
			m.Item(msg.OpenPage()).OnClick(func() { a.openURL(r.Page) })
		}
		link := r.Magnet
		if link == "" {
			link = r.TorrentURL
		}
		m.Item(msg.CopyLink()).OnClick(func() {
			if a.c != nil {
				a.c.Clipboard().SetText(link)
			}
		})
	})
}
