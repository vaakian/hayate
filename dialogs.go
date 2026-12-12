package main

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/probe"
	msg "github.com/vaakian/hayate/locales"
)

var (
	dialogSt = s.Of(s.Width(520), s.Gap(12), s.Padding(20))
	buttons  = s.Of(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center), s.PaddingTop(4))
)

func (a *app) addDialog() {
	ui.Dialog(a.adding, func(ui.Element) {
		ui.Column().Style(dialogSt).Children(func() {
			ui.Text(msg.AddTorrent()).Style(title)
			ui.Text(msg.AddHint()).Style(muted, s.Wrap(true))
			ui.TextArea(a.addText).Placeholder("magnet:?xt=urn:btih:…").Lines(4, 10).Label(msg.AddTorrent())
			dir := ui.NewSignal(a.eng.Settings().DownloadDir)
			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Icon(icFolder).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.TextMuted))
				ui.Text(dir).Style(s.Grow(1), s.Width(0), s.FontSize(12), s.NoWrap(true), s.Ellipsis("…"))
				ui.Button(msg.Change()).OnClick(func() {
					if d := a.chooseDir(dir.Peek()); d != "" {
						dir.Set(d)
						st := a.eng.Settings()
						st.DownloadDir = d
						a.eng.SetSettings(st)
					}
				})
			})
			ui.Row().Style(buttons).Children(func() {
				ui.Button(msg.ChooseTorrent()).OnClick(func() {
					if files := a.chooseFile(); len(files) > 0 {
						a.adding.Set(false)
						a.addFiles(files)
					}
				})
				ui.Spacer()
				ui.Button(msg.Cancel()).OnClick(func() { a.adding.Set(false) })
				ui.PrimaryButton(msg.Add()).Disabled(func() bool { return strings.TrimSpace(a.addText.Get()) == "" }).
					OnClick(func() {
						text := a.addText.Peek()
						a.addText.Set("")
						a.adding.Set(false)
						a.addInput(text)
					})
			})
		})
	})
}

func (a *app) removeDialog() {
	ui.Dialog(a.removing, func(ui.Element) {
		id := a.selected.Peek()
		name := a.stat(id).Name
		ui.Column().Style(dialogSt, s.Width(440)).Children(func() {
			ui.Text(msg.RemoveTitle()).Style(title)
			ui.Text(name).Style(s.FontSize(13), s.Wrap(true))
			ui.Text(msg.RemoveHint()).Style(muted, s.Wrap(true))
			ui.Row().Style(buttons).Children(func() {
				ui.Button(msg.Cancel()).OnClick(func() { a.removing.Set(false) })
				ui.Spacer()
				ui.Button(msg.RemoveAndDelete()).Style(s.TextColor(s.Palette.Danger)).OnClick(func() {
					a.removing.Set(false)
					a.remove(id, true)
				})
				ui.PrimaryButton(msg.RemoveKeep()).OnClick(func() {
					a.removing.Set(false)
					a.remove(id, false)
				})
			})
		})
	})
}

// settingsDialog edits the settings, saved as Save is pressed.
func (a *app) settingsDialog() {
	ui.Dialog(a.prefs, func(ui.Element) {
		st := a.eng.Settings()
		dir := ui.NewSignal(st.DownloadDir)
		mode := ui.NewSignal(modeIndex(st.Mode))
		downKB := ui.NewSignal(float64(st.MaxDownKBps))
		upKB := ui.NewSignal(float64(st.MaxUpKBps))
		port := ui.NewSignal(float64(st.ListenPort))
		seed := ui.NewSignal(st.Seed)
		ratio := ui.NewSignal(st.SeedRatio)
		extra := ui.NewSignal(st.ExtraTrackers)
		archive := ui.NewSignal(st.Archive)
		ix := ui.NewSignal(formatIndexers(st.Indexers))
		tab := ui.NewSignal(0)

		ui.Column().Style(dialogSt, s.Width(560)).Children(func() {
			ui.Text(msg.Settings()).Style(title)
			ui.Tabs(tab, msg.PrefsGeneral(), msg.PrefsNetwork(), msg.PrefsSearch())
			ui.TabPanels(tab, func() {
				ui.Column().Style(s.Gap(10), s.PaddingTop(6)).Children(func() {
					ui.Text(msg.DownloadFolder()).Style(fieldKey)
					ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(dir).Style(s.Grow(1), s.Width(0), s.FontSize(12), s.NoWrap(true), s.Ellipsis("…"))
						ui.Button(msg.Change()).OnClick(func() {
							if d := a.chooseDir(dir.Peek()); d != "" {
								dir.Set(d)
							}
						})
					})
					ui.Switch(seed, msg.SeedAfter())
					ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(msg.StopAtRatio()).Style(s.FontSize(13), s.Grow(1))
						ui.NumberInput(ratio, 0, 100, 0.5).Label(msg.StopAtRatio()).Style(s.Width(110))
					})
					ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(msg.MaxDown()).Style(s.FontSize(13), s.Grow(1))
						ui.NumberInput(downKB, 0, 10_000_000, 100).Label(msg.MaxDown()).Style(s.Width(140))
					})
					ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(msg.MaxUp()).Style(s.FontSize(13), s.Grow(1))
						ui.NumberInput(upKB, 0, 10_000_000, 100).Label(msg.MaxUp()).Style(s.Width(140))
					})
					ui.Text(msg.ZeroUnlimited()).Style(small)
				})
			}, func() {
				ui.Column().Style(s.Gap(10), s.PaddingTop(6)).Children(func() {
					ui.Text(msg.RouteMode()).Style(fieldKey)
					ui.Segmented(mode, msg.ModeAuto(), msg.ModeDirect(), msg.ModeSystem(), msg.ModeProxy()).Label(msg.RouteMode())
					ui.Text(func() string {
						switch mode.Get() {
						case 1:
							return msg.ModeDirectHint()
						case 2:
							return msg.ModeSystemHint()
						case 3:
							return msg.ModeProxyHint()
						}
						return msg.ModeAutoHint()
					}).Style(small, s.Wrap(true))
					ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(msg.ListenPort()).Style(s.FontSize(13), s.Grow(1))
						ui.NumberInput(port, 1024, 65535, 1).Label(msg.ListenPort()).Style(s.Width(120))
					})
					ui.Switch(extra, msg.ExtraTrackers())
					ui.Text(msg.ExtraTrackersHint()).Style(small, s.Wrap(true))
				})
			}, func() {
				ui.Column().Style(s.Gap(10), s.PaddingTop(6)).Children(func() {
					ui.Switch(archive, msg.SearchArchive())
					ui.Text(msg.Indexers()).Style(fieldKey)
					ui.TextArea(ix).Placeholder("Jackett | http://127.0.0.1:9117/api/v2.0/indexers/all/results/torznab/api | APIKEY").
						Lines(3, 6).Label(msg.Indexers())
					ui.Text(msg.IndexersHint()).Style(small, s.Wrap(true))
				})
			})
			ui.Row().Style(buttons).Children(func() {
				ui.Spacer()
				ui.Button(msg.Cancel()).OnClick(func() { a.prefs.Set(false) })
				ui.PrimaryButton(msg.Save()).OnClick(func() {
					n := a.eng.Settings()
					n.DownloadDir = dir.Peek()
					n.Mode = modeFromIndex(mode.Peek())
					n.MaxDownKBps = int(downKB.Peek())
					n.MaxUpKBps = int(upKB.Peek())
					n.ListenPort = int(port.Peek())
					n.Seed = seed.Peek()
					n.SeedRatio = ratio.Peek()
					n.ExtraTrackers = extra.Peek()
					n.Archive = archive.Peek()
					n.Indexers = parseIndexers(ix.Peek())
					a.eng.SetSettings(n)
					a.prefs.Set(false)
					a.toast(msg.Saved())
					a.poke()
				})
			})
		})
	})
}

func modeFromIndex(i int) probe.Mode {
	if i < 0 || i >= len(probe.Modes) {
		return probe.Auto
	}
	return probe.Modes[i]
}

// formatIndexers writes indexers one per line: name | url | key.
func formatIndexers(ixs []engine.Indexer) string {
	var lines []string
	for _, ix := range ixs {
		line := ix.Name + " | " + ix.URL
		if ix.APIKey != "" {
			line += " | " + ix.APIKey
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// parseIndexers reads what formatIndexers writes. A line may be a bare
// URL.
func parseIndexers(text string) []engine.Indexer {
	var out []engine.Indexer
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Split(line, "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		var ix engine.Indexer
		switch {
		case len(parts) == 1 && parts[0] != "":
			ix.URL = parts[0]
		case len(parts) == 2:
			ix.Name, ix.URL = parts[0], parts[1]
		case len(parts) >= 3:
			ix.Name, ix.URL, ix.APIKey = parts[0], parts[1], parts[2]
		}
		if strings.HasPrefix(ix.URL, "http://") || strings.HasPrefix(ix.URL, "https://") {
			if ix.Name == "" {
				ix.Name = fmt.Sprintf("Torznab %d", len(out)+1)
			}
			out = append(out, ix)
		}
	}
	return out
}
