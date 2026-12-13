package main

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/control"
	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/httpdl"
	"github.com/vaakian/hayate/internal/netenv"
	msg "github.com/vaakian/hayate/locales"
)

var (
	fill      = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	page      = s.Of(s.Grow(1), s.Height(s.Fill), s.Width(0))
	toolbarSt = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Padding(0, 12, 0, 18), s.NoShrink(true))
	pageTitle = s.Of(s.FontSize(15), s.FontWeight(s.Semibold), s.NoWrap(true), s.NoShrink(true), s.PaddingRight(12))
	muted     = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	small     = s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	title     = s.Of(s.FontSize(17), s.FontWeight(s.Semibold))
	heading   = s.Of(s.FontSize(13), s.FontWeight(s.Semibold))
	nums      = s.FontFeatures("tnum")
	iconBtn   = s.Of(s.Width(30), s.Height(28), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.TextColor(s.Palette.Text), s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)), s.Disabled(s.Opacity(0.3)))
	rowSt    = s.Of(s.Width(s.Fill), s.Gap(5), s.Padding(10, 18))
	lineSt   = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8))
	nameSt   = s.Of(s.Grow(1), s.Width(0), s.NoWrap(true), s.Ellipsis("…"), s.FontSize(13), s.FontWeight(s.Medium))
	barSt    = s.Of(s.Height(3), s.Radius(1.5))
	statusSt = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Height(26), s.Padding(0, 18), s.NoShrink(true),
		s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	card = s.Of(s.Width(s.Fill), s.Gap(8), s.Padding(14), s.Radius(10), s.Background(s.Palette.Surface))
)

// view is the main window.
func (a *app) view() {
	a.c = ui.Current()
	a.bar = a.c.TitleBar()
	a.active = a.c.WindowActive()
	a.startSampler()
	a.startClipboardWatch()
	ui.Watch(func() detailWant { return detailWant{a.selected.Get(), a.tab.Get()} }, func(w, _ detailWant) {
		a.askDetails(w.id, w.tab)
	})
	a.shortcuts()

	ui.Row().Style(fill, s.Align(s.Stretch)).OnFileDrop(a.addFiles).Children(func() {
		a.sidebar()
		ui.Column().Style(page).Children(func() {
			ui.Dynamic(func() {
				switch a.page.Get() {
				case pageNetwork:
					a.networkPage()
				case pageSearch:
					a.searchPage()
				default:
					a.tasksPage()
				}
			})
			a.statusBar()
		})
	})
	a.addDialog()
	a.removeDialog()
	a.settingsDialog()
	a.optionsDialog()
	ui.ToastViewport(func(ui.Element) {})
}

func (a *app) shortcuts() {
	ui.Shortcut(ui.Cmd, ui.KeyN, func() { a.openAdd() })
	ui.Shortcut(ui.Cmd, ui.KeyF, func() { a.page.Set(pageSearch) })
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() { a.prefs.Set(true) })
}

// openAdd opens the add dialog, with a link from the clipboard.
func (a *app) openAdd() {
	if a.c != nil && a.addText.Peek() == "" {
		if t := strings.TrimSpace(a.c.Clipboard().Text()); isLink(t) {
			a.addText.Set(t)
		}
	}
	a.adding.Set(true)
}

// isLink tells whether text is one or more links this can download.
func isLink(text string) bool {
	ls := control.Links(text)
	if len(ls) == 0 || len(ls) > 200 {
		return false
	}
	for _, l := range ls {
		low := strings.ToLower(l)
		if !strings.HasPrefix(low, "magnet:?") && !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
			return false
		}
		if strings.ContainsAny(l, " \t") {
			return false
		}
	}
	return true
}

func (a *app) sidebar() {
	cnt := ui.NewMemo(a.counts)
	badge := func(n func(counts) int) {
		ui.Show(func() bool { return n(cnt.Get()) > 0 }, func() {
			ui.Badge(func() string { return fmt.Sprint(n(cnt.Get())) })
		})
	}
	// The sidebar runs to the top of the window, under its controls, and
	// drags it there.
	ui.Column().DragWindow().Style(s.Width(220), s.Height(s.Fill), s.NoShrink(true),
		s.Background(s.Palette.Surface), s.BorderWidth(0, 1, 0, 0), s.BorderColor(s.Palette.Border),
		s.Dynamic(func() s.Attr { return s.PaddingTop(a.bar.Get().Bottom + 8) })).Children(func() {
		a.sidebarList(badge)
	})
}

func (a *app) sidebarList(badge func(func(counts) int)) {
	ui.Sidebar(a.page, func() {
		ui.SidebarSection(msg.SideTasks(), nil, func() {
			ui.SidebarItem(pageAll, icAll, msg.PageAll()).Children(func() { badge(func(c counts) int { return c.all }) })
			ui.SidebarItem(pageDownloading, icDown, msg.PageDownloading()).Children(func() { badge(func(c counts) int { return c.downloading }) })
			ui.SidebarItem(pageSeeding, icUp, msg.PageSeeding()).Children(func() { badge(func(c counts) int { return c.seeding }) })
			ui.SidebarItem(pageDone, icDone, msg.PageDone()).Children(func() { badge(func(c counts) int { return c.done }) })
			ui.SidebarItem(pagePaused, icPaused, msg.PagePaused()).Children(func() { badge(func(c counts) int { return c.paused }) })
		})
		ui.SidebarSection(msg.SideDiscover(), nil, func() {
			ui.SidebarItem(pageSearch, icSearch, msg.PageSearch())
			ui.SidebarItem(pageNetwork, icNetwork, msg.PageNetwork())
		})
	}).Label(msg.SideTasks()).Style(s.Width(s.Fill), s.Grow(1), s.Height(0), s.Background(s.Transparent))
}

// button is a quiet icon button.
func button(ic *ui.SVG, tip string, onClick func()) ui.Element {
	return ui.ButtonBase().Label(tip).Tooltip(tip).Style(iconBtn).OnClick(onClick).Children(func() {
		ui.Icon(ic).Style(s.Width(16), s.Height(16))
	})
}

// minBar is the height of a page's title bar where the window has none
// of its own, as in full screen.
const minBar = 52

// titleBar is the row at the top of a page. It is the window's title bar
// too: it drags the window, and keeps clear of the window's controls.
func (a *app) titleBar(name func() string, tools func()) {
	ui.Row().DragWindow().Style(toolbarSt, s.Dynamic(func() s.Attr {
		return s.Height(max(a.bar.Get().Height, minBar))
	})).Children(func() {
		ui.Text(name).Style(pageTitle, s.Dynamic(func() s.Attr {
			if a.active.Get() {
				return s.Attr{}
			}
			return s.TextColor(s.Palette.TextMuted)
		}))
		tools()
	})
	ui.Divider()
}

// pageName is the title of a sidebar page.
func pageName(p string) string {
	switch p {
	case pageDownloading:
		return msg.PageDownloading()
	case pageSeeding:
		return msg.PageSeeding()
	case pageDone:
		return msg.PageDone()
	case pagePaused:
		return msg.PagePaused()
	case pageSearch:
		return msg.PageSearch()
	case pageNetwork:
		return msg.PageNetwork()
	}
	return msg.PageAll()
}

func (a *app) tasksPage() {
	none := func() bool { return a.selected.Get() == "" }
	a.titleBar(func() string { return pageName(a.page.Get()) }, func() {
		ui.Spacer()
		button(icPlus, msg.NewDownload(), a.openAdd)
		button(icPause, msg.PauseResume(), func() { a.togglePause(a.selected.Peek()) }).Disabled(none)
		button(icTrash, msg.Remove(), func() { a.removing.Set(true) }).Disabled(none)
		ui.SearchField(a.query).Placeholder(msg.Filter()).Style(s.Width(200), s.MarginLeft(8), s.MarginRight(4))
		button(icGear, msg.Settings(), func() { a.prefs.Set(true) })
	})
	ids := ui.NewMemoFunc(a.shown, func(x, y []string) bool { return strings.Join(x, ",") == strings.Join(y, ",") })
	ui.Show(func() bool { return len(ids.Get()) == 0 }, func() {
		a.emptyState()
	}, func() {
		ui.Show(func() bool { return a.selected.Get() != "" }, func() {
			ui.SplitVertical(a.detailH, func() { a.taskList(ids) }, a.detail).Style(s.Grow(1), s.Height(0))
		}, func() {
			a.taskList(ids)
		})
	})
}

func (a *app) emptyState() {
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.PaddingBottom(minBar)).Children(func() {
		ui.Icon(icDown).Style(s.Width(32), s.Height(32), s.MarginBottom(4), s.TextColor(s.Palette.TextMuted))
		ui.Text(func() string {
			if len(a.entries.Get()) == 0 {
				return msg.EmptyTitle()
			}
			return msg.EmptyFilter()
		}).Style(heading)
		ui.Text(msg.EmptyHint()).Style(muted)
		ui.Button(msg.NewDownload()).Style(s.MarginTop(8)).OnClick(a.openAdd)
	})
}

func (a *app) taskList(ids *ui.Memo[[]string]) {
	ui.List(ids, func(id string) string { return id }, a.taskRow).
		Select(a.selected).RowLabel(func(id string) string { return a.stat(id).Name }).
		OnActivate(func(id string) { a.reveal(a.taskPath(id)) }).
		Label(msg.PageAll()).Style(s.Grow(1), s.Height(0))
}

// taskPath is where a task's files are.
func (a *app) taskPath(id string) string {
	ts := a.stats[id]
	if ts == nil {
		return ""
	}
	st := ts.Peek()
	switch {
	case st.File != "":
		return st.File
	case st.Name == "":
		return st.Dir
	case st.Kind == engine.KindHTTP:
		return st.Dir + "/" + st.Name + ".hayate"
	}
	return st.Dir + "/" + st.Name
}

func (a *app) taskRow(id string, r ui.ListRow) {
	st := func() engine.TaskStats { return a.stat(id) }
	ui.Column().Style(rowSt).Children(func() {
		ui.Row().Style(lineSt).Children(func() {
			ui.Icon(func() *ui.SVG { return statusIcon(st().Status) }).Style(s.Width(15), s.Height(15), s.NoShrink(true),
				s.Dynamic(func() s.Attr { return s.TextColor(statusColor(st().Status)) }))
			ui.Text(func() string { return st().Name }).Style(nameSt)
			ui.Text(func() string { return statusName(st()) }).Style(muted, nums, s.NoShrink(true))
		})
		ui.ProgressBar(func() float64 {
			t := st()
			if t.Status == engine.StatusMetadata || t.Status == engine.StatusConnecting ||
				(t.Status == engine.StatusDownloading && t.Size == 0) {
				return -1
			}
			return t.Progress()
		}).Style(barSt, s.Dynamic(func() s.Attr { return s.TextColor(barColor(st().Status)) })).Label(msg.Progress())
		ui.Text(func() string { return rowLine(st()) }).Style(small, nums, s.NoWrap(true))
	})
	r.Element().ContextMenu(func(m *ui.Menu) {
		paused := a.stat(id).Status == engine.StatusPaused
		label := msg.Pause()
		if paused {
			label = msg.Resume()
		}
		if st := a.stat(id).Status; st == engine.StatusDone || st == engine.StatusSeeding {
			m.Item(msg.Open()).OnClick(func() { a.open(a.taskPath(id)) })
		} else {
			m.Item(label).OnClick(func() { a.togglePause(id) })
		}
		m.Item(msg.ShowInFinder()).OnClick(func() { a.reveal(a.taskPath(id)) })
		if httpdl.IsID(id) {
			m.Item(msg.CopyLink()).OnClick(func() {
				if a.c != nil {
					a.c.Clipboard().SetText(a.stat(id).URL)
				}
			})
		} else {
			m.Item(msg.CopyMagnet()).OnClick(func() {
				if a.c != nil {
					a.c.Clipboard().SetText("magnet:?xt=urn:btih:" + id)
				}
			})
		}
		m.Item(msg.TaskOptionsMenu()).OnClick(func() { a.editOptions(id) })
		m.Separator()
		m.Item(msg.Remove()).OnClick(func() { a.selected.Set(id); a.removing.Set(true) })
	})
}

// rowLine is a task's second line: sizes, speeds, peers and time left.
func rowLine(t engine.TaskStats) string {
	var parts []string
	switch {
	case t.Status == engine.StatusMetadata:
		parts = append(parts, msg.FetchingMetadata())
	case t.Size > 0 && t.Done < t.Size:
		parts = append(parts, msg.SizeOf(size(t.Done), size(t.Size)))
	case t.Size > 0:
		parts = append(parts, size(t.Size))
	}
	switch {
	case t.Kind == engine.KindHTTP && t.Status == engine.StatusDownloading:
		if t.Size == 0 {
			parts = append(parts, size(t.Done))
		}
		parts = append(parts, "↓ "+rate(t.Down))
		parts = append(parts, msg.ConnsOf(t.Peers))
	case t.Kind == engine.KindHTTP:
	case t.Status == engine.StatusDownloading || t.Status == engine.StatusMetadata || t.Status == engine.StatusSeeding:
		parts = append(parts, "↓ "+rate(t.Down)+"  ↑ "+rate(t.Up))
		parts = append(parts, msg.PeersOf(t.Peers, t.Known))
	}
	if e := eta(t.ETA); e != "" {
		parts = append(parts, e)
	}
	if t.Err != "" {
		parts = append(parts, t.Err)
	}
	return strings.Join(parts, " · ")
}

func statusName(t engine.TaskStats) string {
	switch t.Status {
	case engine.StatusQueued:
		return msg.StatusQueued()
	case engine.StatusMetadata:
		return msg.StatusMetadata()
	case engine.StatusConnecting:
		return msg.StatusConnecting()
	case engine.StatusVerifying:
		return msg.StatusVerifying()
	case engine.StatusDownloading:
		if t.Size == 0 {
			return msg.StatusDownloading()
		}
		return pct(t.Progress())
	case engine.StatusSeeding:
		return msg.StatusSeeding()
	case engine.StatusDone:
		return msg.StatusDone()
	case engine.StatusPaused:
		return msg.StatusPaused()
	case engine.StatusError:
		return msg.StatusError()
	}
	return string(t.Status)
}

func statusIcon(st engine.Status) *ui.SVG {
	switch st {
	case engine.StatusSeeding:
		return icUp
	case engine.StatusDone:
		return icDone
	case engine.StatusPaused:
		return icPaused
	case engine.StatusError:
		return icError
	case engine.StatusMetadata, engine.StatusQueued, engine.StatusConnecting, engine.StatusVerifying:
		return icMetadata
	}
	return icDown
}

func statusColor(st engine.Status) s.Color {
	switch st {
	case engine.StatusDownloading, engine.StatusConnecting, engine.StatusVerifying:
		return s.Palette.Accent
	case engine.StatusSeeding, engine.StatusDone:
		return s.Palette.Success
	case engine.StatusError:
		return s.Palette.Danger
	}
	return s.Palette.TextMuted
}

// barColor is the color a task's progress fills in: quieter than the
// icon's for tasks that are not moving.
func barColor(st engine.Status) s.Color {
	if st == engine.StatusPaused || st == engine.StatusQueued {
		return s.Palette.BorderStrong
	}
	return statusColor(st)
}

// statusBar shows the totals and the route.
func (a *app) statusBar() {
	ui.Divider()
	ui.Row().Style(statusSt).Children(func() {
		ui.Text(func() string { return "↓ " + rate(a.down.Get()) + "   ↑ " + rate(a.up.Get()) }).Style(nums)
		ui.Spacer()
		ui.Text(func() string { return routeLine(a.net.Get().snap) }).Style(s.NoWrap(true))
	})
}

// routeLine says in a line how peers get out.
func routeLine(sn engine.Snapshot) string {
	d := sn.Decision
	switch {
	case sn.Probing:
		return msg.Probing()
	case !sn.Ready:
		return msg.Starting()
	}
	parts := []string{pathName(d.Peer)}
	if d.Env.Captured() && d.Peer.Kind == netenv.PathBound {
		parts = append(parts, msg.AroundVPN(vpnName(d.Env.VPN)))
	}
	if sn.Port > 0 {
		parts = append(parts, msg.Port(fmt.Sprint(sn.Port)))
	}
	return strings.Join(parts, " · ")
}

func pathName(p netenv.Path) string {
	switch p.Kind {
	case netenv.PathBound:
		return msg.PathDirect(p.Iface)
	case netenv.PathProxy:
		return msg.PathProxy(p.Proxy)
	}
	return msg.PathSystem()
}

func vpnName(k netenv.VPNKind) string {
	switch k {
	case netenv.VPNClash:
		return "Clash/mihomo"
	case netenv.VPNTailscale:
		return "Tailscale"
	case netenv.VPNNone:
		return msg.None()
	}
	return "VPN"
}
