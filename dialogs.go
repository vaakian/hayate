package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/cli"
	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/httpdl"
	"github.com/vaakian/hayate/internal/probe"
	msg "github.com/vaakian/hayate/locales"
)

var (
	dialogSt = s.Of(s.Width(s.Fill), s.Gap(12))
	buttons  = s.Of(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center), s.PaddingTop(4))
)

// seedChoices are the add dialog's seeding options: the setting, not at
// all, forever.
const (
	seedDefault = iota
	seedNone
	seedForever
)

func (a *app) addDialog() {
	ui.Dialog(a.adding, func(panel ui.Element) {
		panel.Style(s.Width(600), s.MaxWidth(600))
		st := a.eng.Settings()
		dir := ui.NewSignal(st.DownloadDir)
		conns := ui.NewSignal(float64(st.Conns()))
		limit := ui.NewSignal(0.0)
		sum := ui.NewSignal("")
		headers := ui.NewSignal("")
		seq := ui.NewSignal(false)
		seed := ui.NewSignal(seedDefault)
		paused := ui.NewSignal(false)
		ui.Column().Style(dialogSt).Children(func() {
			ui.Text(msg.NewDownload()).Style(title)
			ui.Text(msg.AddHint()).Style(muted, s.Wrap(true))
			ui.TextArea(a.addText).Placeholder("https://…  magnet:?xt=…").Lines(3, 8).Label(msg.NewDownload())
			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Icon(icFolder).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.TextMuted))
				ui.Text(dir).Style(s.Grow(1), s.Width(0), s.FontSize(12), s.NoWrap(true), s.Ellipsis("…"))
				ui.Button(msg.Change()).OnClick(func() {
					if d := a.chooseDir(dir.Peek()); d != "" {
						dir.Set(d)
					}
				})
			})
			ui.Collapsible(msg.Options(), a.addOpts, func() {
				ui.ScrollView().Style(s.MaxHeight(300)).Children(func() {
					ui.Column().Style(s.Gap(9), s.PaddingTop(4), s.PaddingRight(12)).Children(func() {
						numRow(msg.Connections(), conns, 1, 32, 1)
						numRow(msg.TaskLimit(), limit, 0, 10_000_000, 100)
						ui.Text(msg.Checksum()).Style(fieldKey, s.Width(s.Auto))
						ui.TextInput(sum).Placeholder("sha256:…").Label(msg.Checksum())
						ui.Text(msg.Headers()).Style(fieldKey, s.Width(s.Auto))
						ui.TextArea(headers).Placeholder("Referer: https://…\nCookie: …").Lines(2, 4).Label(msg.Headers())
						ui.Switch(seq, msg.Sequential())
						ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Text(msg.Seeding()).Style(s.FontSize(13), s.Grow(1))
							ui.Segmented(seed, msg.SeedDefault(), msg.SeedNone(), msg.SeedForever()).Label(msg.Seeding())
						})
						ui.Switch(paused, msg.StartPaused())
						ui.Text(msg.OptionsHint()).Style(small, s.Wrap(true))
					})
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
				ui.PrimaryButton(msg.Download()).Disabled(func() bool { return strings.TrimSpace(a.addText.Get()) == "" }).
					OnClick(func() {
						o := engine.AddOptions{
							HTTP: httpdl.Options{
								Connections: int(conns.Peek()),
								Checksum:    strings.TrimSpace(sum.Peek()),
								Header:      parseHeaders(headers.Peek()),
							},
							LimitKBps:  int(limit.Peek()),
							Sequential: seq.Peek(),
							SeedRatio:  seedRatio(seed.Peek()),
							Paused:     paused.Peek(),
						}
						if d := dir.Peek(); d != st.DownloadDir {
							o.Dir = d
						}
						text := a.addText.Peek()
						a.addText.Set("")
						a.adding.Set(false)
						a.addInputWith(text, o)
					})
			})
		})
	})
}

// numRow is a labeled number input.
func numRow(label string, v *ui.Signal[float64], lo, hi, step float64) {
	ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(13), s.Grow(1))
		ui.NumberInput(v, lo, hi, step).Label(label).Style(s.Width(140))
	})
}

// seedRatio is the ratio a seeding choice stands for: nil for the
// setting's, 0 for none, -1 for forever.
func seedRatio(choice int) *float64 {
	var r float64
	switch choice {
	case seedNone:
		r = 0
	case seedForever:
		r = -1
	default:
		return nil
	}
	return &r
}

func seedChoice(r *float64) int {
	switch {
	case r == nil:
		return seedDefault
	case *r < 0:
		return seedForever
	case *r == 0:
		return seedNone
	}
	return seedDefault
}

// parseHeaders reads "Name: value" lines.
func parseHeaders(text string) map[string]string {
	h := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if ok && k != "" && !strings.ContainsAny(k, " \t") {
			h[http.CanonicalHeaderKey(k)] = v
		}
	}
	if len(h) == 0 {
		return nil
	}
	return h
}

// optionsDialog changes a task's own options as it runs.
func (a *app) optionsDialog() {
	ui.Dialog(a.editing, func(panel ui.Element) {
		panel.Style(s.Width(460), s.MaxWidth(460))
		id := a.editID
		o := a.eng.TaskOptions(id)
		web := httpdl.IsID(id)
		conns := ui.NewSignal(float64(max(o.HTTP.Connections, 1)))
		limit := ui.NewSignal(float64(o.LimitKBps))
		seq := ui.NewSignal(o.Sequential)
		seed := ui.NewSignal(seedChoice(o.SeedRatio))
		ui.Column().Style(dialogSt).Children(func() {
			ui.Text(msg.TaskOptions()).Style(title)
			ui.Text(a.stat(id).Name).Style(muted, s.Wrap(true))
			if web {
				numRow(msg.Connections(), conns, 1, 32, 1)
			}
			numRow(msg.TaskLimit(), limit, 0, 10_000_000, 100)
			if !web {
				ui.Switch(seq, msg.Sequential())
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(msg.Seeding()).Style(s.FontSize(13), s.Grow(1))
					ui.Segmented(seed, msg.SeedDefault(), msg.SeedNone(), msg.SeedForever()).Label(msg.Seeding())
				})
			}
			ui.Text(msg.ZeroUnlimited()).Style(small)
			ui.Row().Style(buttons).Children(func() {
				ui.Spacer()
				ui.Button(msg.Cancel()).OnClick(func() { a.editing.Set(false) })
				ui.PrimaryButton(msg.Save()).OnClick(func() {
					n := o
					n.HTTP.Connections = int(conns.Peek())
					n.LimitKBps = int(limit.Peek())
					n.Sequential = seq.Peek()
					n.SeedRatio = seedRatio(seed.Peek())
					a.eng.SetTaskOptions(id, n)
					a.editing.Set(false)
					a.poke()
				})
			})
		})
	})
}

// editOptions opens a task's options.
func (a *app) editOptions(id string) {
	a.editID = id
	a.editing.Set(true)
}

func (a *app) removeDialog() {
	ui.Dialog(a.removing, func(panel ui.Element) {
		panel.Style(s.Width(440), s.MaxWidth(440))
		id := a.selected.Peek()
		name := a.stat(id).Name
		ui.Column().Style(dialogSt).Children(func() {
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
	ui.Dialog(a.prefs, func(panel ui.Element) {
		panel.Style(s.Width(640), s.MaxWidth(640))
		st := a.eng.Settings()
		dir := ui.NewSignal(st.DownloadDir)
		sortType := ui.NewSignal(st.SortByType)
		awake := ui.NewSignal(st.KeepAwake)
		clip := ui.NewSignal(st.WatchClipboard)
		mode := ui.NewSignal(modeIndex(st.Mode))
		downKB := ui.NewSignal(float64(st.MaxDownKBps))
		upKB := ui.NewSignal(float64(st.MaxUpKBps))
		active := ui.NewSignal(float64(st.Active()))
		conns := ui.NewSignal(float64(st.Conns()))
		quarantine := ui.NewSignal(!st.NoQuarantine)
		port := ui.NewSignal(float64(st.ListenPort))
		seed := ui.NewSignal(st.Seed)
		ratio := ui.NewSignal(st.SeedRatio)
		extra := ui.NewSignal(st.ExtraTrackers)
		archive := ui.NewSignal(st.Archive)
		ix := ui.NewSignal(formatIndexers(st.Indexers))
		agentsDelete := ui.NewSignal(st.AgentsMayDelete)
		tab := ui.NewSignal(0)
		tabPanel := func(fn func()) func() {
			return func() { ui.Column().Style(s.Gap(10), s.PaddingTop(6)).Children(fn) }
		}

		ui.Column().Style(dialogSt).Children(func() {
			ui.Text(msg.Settings()).Style(title)
			ui.Tabs(tab, msg.PrefsGeneral(), msg.PrefsWeb(), msg.PrefsTorrents(), msg.PrefsNetwork(), msg.PrefsSearch(), msg.PrefsAgents())
			ui.TabPanels(tab, tabPanel(func() {
				ui.Text(msg.DownloadFolder()).Style(fieldKey, s.Width(s.Auto))
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(dir).Style(s.Grow(1), s.Width(0), s.FontSize(12), s.NoWrap(true), s.Ellipsis("…"))
					ui.Button(msg.Change()).OnClick(func() {
						if d := a.chooseDir(dir.Peek()); d != "" {
							dir.Set(d)
						}
					})
				})
				ui.Switch(sortType, msg.SortByType())
				numRow(msg.MaxDown(), downKB, 0, 10_000_000, 100)
				numRow(msg.MaxUp(), upKB, 0, 10_000_000, 100)
				ui.Text(msg.ZeroUnlimited()).Style(small, s.Wrap(true))
				ui.Switch(awake, msg.KeepAwake())
				ui.Switch(clip, msg.WatchClipboard())
			}), tabPanel(func() {
				numRow(msg.MaxActive(), active, 1, 20, 1)
				numRow(msg.ConnectionsPer(), conns, 1, 32, 1)
				ui.Text(msg.ConnectionsHint()).Style(small, s.Wrap(true))
				ui.Switch(quarantine, msg.Quarantine())
				ui.Text(msg.QuarantineHint()).Style(small, s.Wrap(true))
				ui.Text(msg.BrowserHint()).Style(small, s.Wrap(true))
				ui.Row().Style(s.Gap(8)).Children(func() {
					ui.Button(msg.CopyBookmarklet()).OnClick(func() {
						if a.c != nil {
							a.c.Clipboard().SetText(bookmarklet)
							a.toast(msg.Copied())
						}
					})
				})
			}), tabPanel(func() {
				ui.Switch(seed, msg.SeedAfter())
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(msg.StopAtRatio()).Style(s.FontSize(13), s.Grow(1))
					ui.NumberInput(ratio, 0, 100, 0.5).Label(msg.StopAtRatio()).Style(s.Width(110))
				})
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(msg.ListenPort()).Style(s.FontSize(13), s.Grow(1))
					ui.NumberInput(port, 1024, 65535, 1).Label(msg.ListenPort()).Style(s.Width(120))
				})
				ui.Switch(extra, msg.ExtraTrackers())
				ui.Text(msg.ExtraTrackersHint()).Style(small, s.Wrap(true))
			}), tabPanel(func() {
				ui.Text(msg.RouteMode()).Style(fieldKey, s.Width(s.Auto))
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
				ui.Text(msg.ModeWebHint()).Style(small, s.Wrap(true))
			}), tabPanel(func() {
				ui.Switch(archive, msg.SearchArchive())
				ui.Text(msg.Indexers()).Style(fieldKey, s.Width(s.Auto))
				ui.TextArea(ix).Placeholder("Jackett | http://127.0.0.1:9117/api/v2.0/indexers/all/results/torznab/api | APIKEY").
					Lines(3, 6).Label(msg.Indexers())
				ui.Text(msg.IndexersHint()).Style(small, s.Wrap(true))
			}), tabPanel(func() {
				ui.Text(msg.CliTitle()).Style(fieldKey, s.Width(s.Auto))
				ui.Text(msg.CliHint()).Style(small, s.Wrap(true))
				ui.Row().Style(s.Gap(8)).Children(func() {
					ui.Button(msg.InstallCli()).OnClick(a.installCLI)
				})
				ui.Text(msg.AgentsTitle()).Style(fieldKey, s.Width(s.Auto), s.PaddingTop(8))
				ui.Text(msg.AgentsHint()).Style(small, s.Wrap(true))
				ui.Row().Style(s.Gap(8)).Children(func() {
					ui.Button(msg.CopyClaudeCommand()).OnClick(func() { a.copy(claudeCommand(exePath())) })
					ui.Button(msg.CopyMcpConfig()).OnClick(func() { a.copy(mcpConfig(exePath())) })
				})
				ui.Switch(agentsDelete, msg.AgentsMayDelete())
				ui.Text(msg.AgentsMayDeleteHint()).Style(small, s.Wrap(true))
			}))
			ui.Row().Style(buttons).Children(func() {
				ui.Spacer()
				ui.Button(msg.Cancel()).OnClick(func() { a.prefs.Set(false) })
				ui.PrimaryButton(msg.Save()).OnClick(func() {
					n := a.eng.Settings()
					n.DownloadDir = dir.Peek()
					n.SortByType = sortType.Peek()
					n.KeepAwake = awake.Peek()
					n.WatchClipboard = clip.Peek()
					n.Mode = modeFromIndex(mode.Peek())
					n.MaxDownKBps = int(downKB.Peek())
					n.MaxUpKBps = int(upKB.Peek())
					n.MaxActive = int(active.Peek())
					n.Connections = int(conns.Peek())
					n.NoQuarantine = !quarantine.Peek()
					n.ListenPort = int(port.Peek())
					n.Seed = seed.Peek()
					n.SeedRatio = ratio.Peek()
					n.ExtraTrackers = extra.Peek()
					n.Archive = archive.Peek()
					n.Indexers = parseIndexers(ix.Peek())
					n.AgentsMayDelete = agentsDelete.Peek()
					a.eng.SetSettings(n)
					a.prefs.Set(false)
					a.toast(msg.Saved())
					a.poke()
				})
			})
		})
	})
}

// copy puts text on the clipboard.
func (a *app) copy(text string) {
	if a.c != nil {
		a.c.Clipboard().SetText(text)
		a.toast(msg.Copied())
	}
}

// installCLI links the hayate command into the user's PATH.
func (a *app) installCLI() {
	c := a.c
	go func() {
		in, err := cli.Install("", cli.ShellPATH())
		c.Post(func() {
			switch {
			case err != nil:
				a.toastErr(err.Error())
			case in.OnPath:
				a.toast(msg.CliInstalled(in.Link))
			default:
				a.toast(msg.CliNotOnPath(in.Link, filepath.Dir(in.Link)))
			}
		})
	}()
}

// exePath is this binary, which is the hayate command too.
func exePath() string {
	exe, err := os.Executable()
	if err != nil {
		return "/Applications/Hayate.app/Contents/MacOS/Hayate"
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return exe
}

// claudeCommand adds Hayate to Claude Code.
func claudeCommand(exe string) string {
	return "claude mcp add --scope user hayate -- " + shellQuote(exe) + " mcp"
}

// mcpConfig is Hayate in the mcpServers form most clients read.
func mcpConfig(exe string) string {
	b, _ := json.MarshalIndent(map[string]any{
		"mcpServers": map[string]any{"hayate": map[string]any{"command": exe, "args": []string{"mcp"}}},
	}, "", "  ")
	return string(b)
}

// shellQuote quotes s for a POSIX shell when it needs it.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " '\"\\$`!*?[]{}()<>|&;#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// bookmarklet sends the page open in a browser to Hayate: a link from it
// when one is selected, else the page itself.
const bookmarklet = "javascript:(()=>{const s=String(getSelection()).trim();" +
	"location.href='hayate://add?url='+encodeURIComponent(/^(https?:|magnet:)/.test(s)?s:location.href)})()"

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
