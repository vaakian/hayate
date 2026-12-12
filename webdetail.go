package main

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/httpdl"
	msg "github.com/vaakian/hayate/locales"
)

// Web download detail tabs.
const (
	tabWebGeneral = iota
	tabConnections
)

// mapCells is how many cells the segment map has.
const mapCells = 120

// webDetail is the pane under the list for a web download.
func (a *app) webDetail() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Tabs(a.tab, msg.TabGeneral(), msg.TabConnections()).Style(s.Padding(6, 12, 0, 12))
		ui.TabPanels(a.tab, a.webGeneralTab, a.connectionsTab)
	})
}

func (a *app) webGeneralTab() {
	ui.ScrollView().Style(s.Grow(1), s.Height(0)).Children(func() {
		ui.Column().Style(s.Gap(7), s.Padding(12, 16)).Children(func() {
			field(msg.FieldName(), func() string { return a.cur().Name })
			field(msg.FieldStatus(), func() string { return statusName(a.cur()) })
			field(msg.FieldProgress(), func() string {
				t := a.cur()
				if t.Size <= 0 {
					return size(t.Done)
				}
				return msg.SizeOf(size(t.Done), size(t.Size)) + " (" + pct(t.Progress()) + ")"
			})
			field(msg.FieldSpeed(), func() string { return "↓ " + rate(a.cur().Down) })
			field(msg.FieldConnections(), func() string { return fmt.Sprint(a.cur().Peers) })
			field(msg.FieldResumable(), func() string {
				if a.cur().Resumable {
					return msg.ResumableYes()
				}
				return msg.ResumableNo()
			})
			field(msg.FieldChecksum(), func() string {
				t := a.cur()
				switch {
				case t.Verified:
					return msg.ChecksumOK()
				case a.eng.TaskOptions(t.ID).HTTP.Checksum != "":
					return msg.ChecksumPending()
				}
				return msg.None()
			})
			field(msg.FieldURL(), func() string { return a.cur().URL })
			field(msg.FieldSavedTo(), func() string {
				t := a.cur()
				if t.File != "" {
					return t.File
				}
				return t.Dir
			})
			field(msg.FieldAdded(), func() string { return a.cur().AddedAt.Format(time.DateTime) })
			ui.Row().Style(s.Gap(8), s.PaddingTop(6)).Children(func() {
				ui.Button(msg.ShowInFinder()).OnClick(func() { a.reveal(a.taskPath(a.selected.Peek())) })
				ui.Button(msg.CopyLink()).OnClick(func() {
					if a.c != nil {
						a.c.Clipboard().SetText(a.stat(a.selected.Peek()).URL)
					}
				})
				ui.Button(msg.TaskOptionsMenu()).OnClick(func() { a.editOptions(a.selected.Peek()) })
			})
		})
	})
}

// cellState is what a cell of the segment map shows.
type cellState uint8

const (
	cellEmpty cellState = iota
	cellPart
	cellDone
	cellActive
)

// segmentMap shades each of n cells by how much of its bytes are on
// disk, marking those a connection is filling now.
func segmentMap(st httpdl.Stats, n int) []cellState {
	out := make([]cellState, n)
	if st.Size <= 0 {
		return out
	}
	have := make([]int64, n)
	active := make([]bool, n)
	size, cells := st.Size, int64(n)
	bound := func(i int64) int64 { return size * i / cells } // where cell i starts
	cellOf := func(x int64) int64 {
		i := min(x*cells/size, cells-1)
		for i+1 < cells && bound(i+1) <= x {
			i++
		}
		for i > 0 && bound(i) > x {
			i--
		}
		return i
	}
	for _, sg := range st.Segments {
		// The bytes start..pos are written.
		for a, b := sg.Start, sg.Pos; a < b; {
			i := cellOf(a)
			end := min(b, bound(i+1))
			if i == cells-1 || end <= a {
				end = b
			}
			have[i] += end - a
			a = end
		}
		if sg.Active && sg.Pos < sg.End {
			active[cellOf(sg.Pos)] = true
		}
	}
	for i := range out {
		switch {
		case active[i]:
			out[i] = cellActive
		case have[i] >= bound(int64(i)+1)-bound(int64(i)):
			out[i] = cellDone
		case have[i] > 0:
			out[i] = cellPart
		}
	}
	if st.Status == httpdl.StatusDone {
		for i := range out {
			out[i] = cellDone
		}
	}
	return out
}

func (a *app) connectionsTab() {
	cells := ui.NewMemoFunc(func() []cellState { return segmentMap(a.conn.Get(), mapCells) }, func(x, y []cellState) bool {
		return string(x) == string(y)
	})
	ui.ScrollView().Style(s.Grow(1), s.Height(0)).Children(func() {
		ui.Column().Style(s.Gap(10), s.Padding(12, 16)).Children(func() {
			ui.Text(func() string {
				st := a.conn.Get()
				live := 0
				for _, sg := range st.Segments {
					if sg.Active {
						live++
					}
				}
				return msg.SegmentsLine(len(st.Segments), live)
			}).Style(small, nums)
			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(1), s.Height(14), s.Width(s.Fill)).Children(func() {
				for i := range mapCells {
					ui.Box().Style(s.Grow(1), s.Width(0), s.Height(14), s.Radius(1), s.Dynamic(func() s.Attr {
						switch cells.Get()[i] {
						case cellDone:
							return s.Background(s.Palette.Accent)
						case cellActive:
							return s.Background(s.Palette.Success)
						case cellPart:
							return s.Background(s.Palette.BorderStrong)
						}
						return s.Background(s.Palette.SurfacePressed)
					}))
				}
			})
			ui.Text(msg.SegmentLegend()).Style(small)
			ui.Text(msg.PathsTitle()).Style(fieldKey, s.Width(s.Auto), s.PaddingTop(6))
			ui.Show(func() bool { return len(a.conn.Get().Paths) == 0 }, func() {
				ui.Text(msg.NoConnections()).Style(muted)
			}, func() {
				ui.For(func() []httpdl.PathShare { return a.conn.Get().Paths }, func(p httpdl.PathShare) string { return p.Path },
					func(p httpdl.PathShare) {
						ui.Row().Style(s.Direction(s.Horizontal), s.Gap(12), s.Align(s.Center)).Children(func() {
							ui.Icon(icNetwork).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							ui.Text(p.Path).Style(s.Grow(1), s.Width(0), s.FontSize(12), s.NoWrap(true), s.Ellipsis("…"))
							ui.Text(msg.ConnsOf(p.Conns)).Style(small, nums, s.Width(110), s.TextAlign(s.End))
							ui.Text(rate(p.Rate)).Style(small, nums, s.Width(90), s.TextAlign(s.End))
							ui.Text(size(p.Bytes)).Style(small, nums, s.Width(80), s.TextAlign(s.End))
						})
					})
			})
			ui.Text(msg.ConnectionsExplain()).Style(small, s.Wrap(true), s.PaddingTop(6))
		})
	})
}
