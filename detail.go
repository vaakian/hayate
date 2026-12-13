package main

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/httpdl"
	msg "github.com/vaakian/hayate/locales"
)

var (
	fieldRow = s.Of(s.Direction(s.Horizontal), s.Gap(12), s.Align(s.Start))
	fieldKey = s.Of(s.Width(130), s.NoShrink(true), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	fieldVal = s.Of(s.Grow(1), s.Width(0), s.FontSize(12))
)

// field is a labeled value that follows fn.
func field(key string, fn func() string) {
	ui.Row().Style(fieldRow).Children(func() {
		ui.Text(key).Style(fieldKey)
		ui.Text(fn).Style(fieldVal, nums)
	})
}

// detail is the pane under the list, about the chosen task.
func (a *app) detail() {
	web := ui.NewMemo(func() bool { return httpdl.IsID(a.selected.Get()) })
	ui.Watch(web.Get, func(w, _ bool) {
		if w && a.tab.Peek() > tabConnections {
			a.tab.Set(tabWebGeneral)
		}
	})
	ui.Show(web, a.webDetail, a.torrentDetail)
}

// torrentDetail is the pane under the list for a torrent.
func (a *app) torrentDetail() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Tabs(a.tab, msg.TabGeneral(), msg.TabPeers(), msg.TabFiles(), msg.TabTrackers()).Style(s.Padding(8, 14, 0, 14))
		ui.TabPanels(a.tab, a.generalTab, a.peersTab, a.filesTab, a.trackersTab)
	})
}

func (a *app) cur() engine.TaskStats { return a.stat(a.selected.Get()) }

func (a *app) generalTab() {
	ui.ScrollView().Style(s.Grow(1), s.Height(0)).Children(func() {
		ui.Column().Style(s.Gap(7), s.Padding(14, 18)).Children(func() {
			field(msg.FieldName(), func() string { return a.cur().Name })
			field(msg.FieldStatus(), func() string { return statusName(a.cur()) })
			field(msg.FieldProgress(), func() string {
				t := a.cur()
				return msg.SizeOf(size(t.Done), size(t.Size)) + " (" + pct(t.Progress()) + ")"
			})
			field(msg.FieldSpeed(), func() string { t := a.cur(); return "↓ " + rate(t.Down) + "   ↑ " + rate(t.Up) })
			field(msg.FieldPeers(), func() string {
				t := a.cur()
				return msg.PeerCounts(t.Peers, t.Seeds, t.Known)
			})
			field(msg.FieldConnCap(), func() string { return fmt.Sprint(a.cur().Cap) })
			field(msg.FieldUploaded(), func() string {
				t := a.cur()
				ratio := 0.0
				if t.Size > 0 {
					ratio = float64(t.Uploaded) / float64(t.Size)
				}
				return fmt.Sprintf("%s (%.2f)", size(t.Uploaded), ratio)
			})
			field(msg.FieldSavedTo(), func() string { return a.cur().Dir })
			field(msg.FieldAdded(), func() string { return a.cur().AddedAt.Format(time.DateTime) })
			field(msg.FieldInfoHash(), func() string { return a.cur().ID })
			ui.Row().Style(s.Gap(8), s.PaddingTop(6)).Children(func() {
				ui.Button(msg.ShowInFinder()).OnClick(func() { a.reveal(a.taskPath(a.selected.Peek())) })
				ui.Button(msg.CopyMagnet()).OnClick(func() {
					if a.c != nil {
						a.c.Clipboard().SetText("magnet:?xt=urn:btih:" + a.selected.Peek())
					}
				})
				ui.Button(msg.TaskOptionsMenu()).OnClick(func() { a.editOptions(a.selected.Peek()) })
			})
		})
	})
}

func (a *app) peersTab() {
	cols := []ui.TableColumn{
		{Title: msg.ColAddress(), MinWidth: 150},
		{Title: msg.ColClient(), MinWidth: 110},
		{Title: msg.ColTransport(), Width: 80},
		{Title: msg.ColSource(), Width: 80},
		{Title: "↓", Width: 90, Align: s.End},
		{Title: "↑", Width: 90, Align: s.End},
		{Title: msg.ColHas(), Width: 60, Align: s.End},
	}
	ui.Show(func() bool { return len(a.peers.Get()) == 0 }, func() {
		ui.Text(msg.NoPeers()).Style(muted, s.Padding(16))
	}, func() {
		ui.Table(a.peers, func(p engine.PeerInfo) string { return p.Addr }, cols, func(p engine.PeerInfo, col int) {
			var t string
			switch col {
			case 0:
				t = p.Addr
			case 1:
				t = p.Client
			case 2:
				t = p.Network
			case 3:
				t = p.Source
			case 4:
				t = rate(p.Down)
			case 5:
				t = rate(p.Up)
			case 6:
				t = pct(p.Progress)
			}
			ui.Text(t).Style(s.NoWrap(true), s.FontSize(12), nums)
		}).Label(msg.TabPeers()).Style(s.Grow(1), s.Height(0))
	})
}

func (a *app) filesTab() {
	ui.Show(func() bool { return len(a.files.Get()) == 0 }, func() {
		ui.Text(msg.NoFilesYet()).Style(muted, s.Padding(16))
	}, func() {
		idx := ui.NewMemoFunc(func() []int {
			fs := a.files.Get()
			out := make([]int, len(fs))
			for i := range fs {
				out[i] = fs[i].Index
			}
			return out
		}, func(x, y []int) bool { return fmt.Sprint(x) == fmt.Sprint(y) })
		ui.List(idx, func(i int) int { return i }, func(i int, _ ui.ListRow) {
			find := func(fs []engine.FileInfo) engine.FileInfo {
				for _, f := range fs {
					if f.Index == i {
						return f
					}
				}
				return engine.FileInfo{}
			}
			file := func() engine.FileInfo { return find(a.files.Get()) }
			first := find(a.files.Peek())
			wanted := ui.NewSignal(first.Wanted)
			id := a.selected.Peek()
			ui.Watch(wanted.Get, func(v, _ bool) { a.eng.SetFileWanted(id, i, v); a.poke() })
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(4, 14)).Children(func() {
				ui.Checkbox(wanted, "").Label(first.Path)
				ui.Text(first.Path).Style(s.Grow(1), s.Width(0), s.NoWrap(true), s.Ellipsis("…"), s.FontSize(12))
				ui.ProgressBar(func() float64 {
					f := file()
					if f.Size == 0 {
						return 1
					}
					return float64(f.Done) / float64(f.Size)
				}).Style(s.Width(90), barSt)
				ui.Text(size(first.Size)).Style(small, nums, s.Width(70), s.TextAlign(s.End))
			})
		}).Label(msg.TabFiles()).Style(s.Grow(1), s.Height(0))
	})
}

func (a *app) trackersTab() {
	ui.Show(func() bool { return len(a.trackers.Get()) == 0 }, func() {
		ui.Text(msg.NoTrackersYet()).Style(muted, s.Padding(16))
	}, func() {
		ui.List(a.trackers, func(t engine.TrackerInfo) string { return t.URL }, func(t engine.TrackerInfo, _ ui.ListRow) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(4, 14)).Children(func() {
				ic, col := icDone, s.Palette.Success
				if !t.OK {
					ic, col = icError, s.Palette.Danger
				}
				ui.Icon(ic).Style(s.Width(14), s.Height(14), s.TextColor(col), s.NoShrink(true))
				ui.Text(t.URL).Style(s.Grow(1), s.Width(0), s.NoWrap(true), s.Ellipsis("…"), s.FontSize(12))
				detail := t.At.Format(time.TimeOnly)
				if t.Err != "" {
					detail = t.Err
				}
				ui.Text(detail).Style(small, s.MaxWidth(320), s.NoWrap(true), s.Ellipsis("…"))
			})
		}).Label(msg.TabTrackers()).Style(s.Grow(1), s.Height(0))
	})
}
