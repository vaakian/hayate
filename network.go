package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/engine"
	"github.com/vaakian/hayate/internal/netenv"
	"github.com/vaakian/hayate/internal/probe"
	msg "github.com/vaakian/hayate/locales"
)

var (
	chipSt   = s.Of(s.Padding(2, 7), s.Radius(5), s.FontSize(11), s.FontWeight(s.Medium))
	checkRow = s.Of(s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Center), s.PaddingY(2))
)

func yesNo(b bool) string {
	if b {
		return msg.Yes()
	}
	return msg.No()
}

// chip is a small colored label.
func chip(text string, color s.Color) {
	ui.Text(text).Style(chipSt, s.TextColor(color), s.Background(s.Palette.Background))
}

// modeIndex maps the route modes to the segmented control.
func modeIndex(m probe.Mode) int {
	if i := slices.Index(probe.Modes, m); i >= 0 {
		return i
	}
	return 0
}

// networkPage shows what the engine found and chose, in full.
func (a *app) networkPage() {
	mode := ui.NewSignal(modeIndex(a.eng.Settings().Mode))
	ui.Watch(mode.Get, func(i, _ int) {
		st := a.eng.Settings()
		st.Mode = probe.Modes[i]
		a.eng.SetSettings(st)
		a.poke()
	})
	ui.Row().Style(toolbarSt).Children(func() {
		ui.Text(msg.PageNetwork()).Style(heading, s.PaddingLeft(4))
		ui.Spacer()
		ui.Segmented(mode, msg.ModeAuto(), msg.ModeDirect(), msg.ModeSystem(), msg.ModeProxy()).Label(msg.RouteMode())
		button(icRefresh, msg.Reprobe(), func() { a.eng.Reprobe(); a.poke() }).
			Disabled(func() bool { return a.net.Get().snap.Probing })
	})
	ui.Divider()
	ui.ScrollView().Style(s.Grow(1), s.Height(0)).Children(func() {
		ui.Column().Style(s.Gap(12), s.Padding(14, 16)).Children(func() {
			ui.Dynamic(func() {
				sn := a.net.Get().snap
				if sn.Probing || sn.Decision.At.IsZero() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Spinner()
						ui.Text(msg.ProbingLong()).Style(muted)
					})
				}
				if sn.Err != "" {
					ui.Text(sn.Err).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
				}
				if sn.Decision.At.IsZero() {
					return
				}
				routeCard(sn)
				envCard(sn.Decision.Env)
				probeCard(sn.Decision)
				historyCard(sn.History)
			})
		})
	})
}

func routeCard(sn engine.Snapshot) {
	d := sn.Decision
	ui.Column().Style(card).Children(func() {
		ui.Text(msg.CardRoute()).Style(heading)
		ui.Text(d.Why).Style(s.FontSize(12), s.Wrap(true))
		field(msg.RoutePeers(), func() string { return d.Peer.String() })
		field(msg.RouteTrackers(), func() string { return d.Tracker.String() })
		field(msg.RouteTransports(), func() string {
			t := []string{"TCP"}
			if d.UTP {
				t = append(t, "uTP")
			}
			if d.IPv6 {
				t = append(t, "IPv6")
			}
			return strings.Join(t, " + ")
		})
		field(msg.RouteUPnP(), func() string { return yesNo(d.PortForward) })
		field(msg.RoutePort(), func() string { return fmt.Sprint(sn.Port) })
		lim := engine.LimitsFor(d)
		field(msg.RouteLimits(), func() string {
			return msg.LimitsLine(lim.Conns, lim.MinConns, lim.MaxConns, lim.TotalHalfOpen, int(lim.DialsPerSecond))
		})
		field(msg.RouteProbedAt(), func() string { return d.At.Format(time.TimeOnly) })
	})
}

func envCard(e netenv.Env) {
	ui.Column().Style(card).Children(func() {
		ui.Text(msg.CardEnvironment()).Style(heading)
		field(msg.EnvPhysical(), func() string { return e.Physical + "  " + msg.EnvGateway(e.Gateway.String()) })
		field(msg.EnvEffective(), func() string {
			if !e.Captured() {
				return e.Effective + " (" + msg.EnvSameAsPhysical() + ")"
			}
			return e.Effective + "  " + msg.EnvGateway(e.EffectiveGateway.String())
		})
		field(msg.EnvVPN(), func() string {
			if e.VPN == netenv.VPNNone {
				return msg.None()
			}
			return vpnName(e.VPN) + " · " + msg.EnvCaptures(yesNo(e.Captured()))
		})
		field(msg.EnvFakeIP(), func() string { return yesNo(e.FakeIP) })
		field(msg.EnvProxy(), func() string {
			if !e.Proxy.Any() {
				return msg.None()
			}
			var p []string
			for _, kv := range [][2]string{{"HTTP", e.Proxy.HTTP}, {"HTTPS", e.Proxy.HTTPS}, {"SOCKS", e.Proxy.SOCKS}} {
				if kv[1] != "" {
					p = append(p, kv[0]+" "+kv[1])
				}
			}
			return strings.Join(p, " · ")
		})
		field(msg.EnvIPv6(), func() string { return yesNo(e.IPv6) })
		if len(e.Overlays) > 0 {
			field(msg.EnvOverlays(), func() string { return strings.Join(e.Overlays, ", ") })
		}
		ui.Text(msg.EnvInterfaces()).Style(fieldKey, s.PaddingTop(4))
		for _, f := range e.Ifaces {
			ui.Row().Style(checkRow).Children(func() {
				ui.Text(f.Name).Style(s.Width(90), s.FontSize(12), s.FontWeight(s.Medium), s.NoShrink(true))
				var addrs []string
				for _, a := range f.IPv4 {
					addrs = append(addrs, a.String())
				}
				for _, a := range f.IPv6 {
					addrs = append(addrs, a.String())
				}
				ui.Text(strings.Join(addrs, "  ")).Style(s.Grow(1), s.Width(0), s.FontSize(12), nums, s.Wrap(true))
				switch {
				case f.Name == e.Effective && f.Tunnel:
					chip(msg.ChipVPN(), s.Palette.Warning)
				case f.Tunnel:
					chip(msg.ChipTunnel(), s.Palette.TextMuted)
				case f.Name == e.Physical:
					chip(msg.ChipPrimary(), s.Palette.Accent)
				}
			})
		}
	})
}

func probeCard(d probe.Decision) {
	ui.Column().Style(card).Children(func() {
		ui.Text(msg.CardProbe()).Style(heading)
		ui.Text(msg.ProbeExplain()).Style(small, s.Wrap(true))
		for _, r := range d.Results {
			ui.Column().Style(s.Gap(3), s.PaddingTop(8)).Children(func() {
				ui.Row().Style(checkRow).Children(func() {
					ui.Text(r.Path.String()).Style(s.FontSize(13), s.FontWeight(s.Semibold))
					if r.Path.ID() == d.Peer.ID() {
						chip(msg.ChipChosen(), s.Palette.Success)
					}
					ui.Spacer()
					ui.Text(msg.ProbeSummary(pct(r.Reach()), ms(r.Median()), yesNo(r.HTTPOK()), fmt.Sprintf("%.1f", r.Score()))).Style(small, nums)
				})
				for _, c := range r.Checks {
					ui.Row().Style(checkRow, s.PaddingLeft(12)).Children(func() {
						ic, col := icDone, s.Palette.Success
						if !c.OK {
							ic, col = icError, s.Palette.Danger
						}
						ui.Icon(ic).Style(s.Width(13), s.Height(13), s.TextColor(col), s.NoShrink(true))
						ui.Text(checkKind(c.Target.Kind)).Style(small, s.Width(84), s.NoShrink(true))
						ui.Text(c.Target.Addr).Style(s.Grow(1), s.Width(0), s.FontSize(12), s.NoWrap(true), s.Ellipsis("…"))
						res := ms(c.RTT)
						if !c.OK {
							res = c.Err
						}
						ui.Text(res).Style(small, nums, s.MaxWidth(260), s.NoWrap(true), s.Ellipsis("…"))
					})
				}
			})
		}
	})
}

func checkKind(k probe.Kind) string {
	switch k {
	case probe.UDPTracker:
		return msg.KindTracker()
	case probe.DHT:
		return "DHT"
	}
	return "HTTP"
}

func historyCard(h []engine.RouteEvent) {
	ui.Column().Style(card).Children(func() {
		ui.Text(msg.CardHistory()).Style(heading)
		for _, ev := range h {
			ui.Column().Style(s.Gap(2), s.PaddingY(3)).Children(func() {
				ui.Row().Style(checkRow).Children(func() {
					ui.Text(ev.At.Format(time.DateTime)).Style(small, nums, s.NoShrink(true))
					ui.Text(ev.Route).Style(s.FontSize(12), s.FontWeight(s.Medium))
					if ev.Rebuilt {
						chip(msg.ChipSwitched(), s.Palette.Accent)
					}
				})
				ui.Text(ev.Network).Style(small, s.Wrap(true))
				ui.Text(ev.Why).Style(small, s.Wrap(true))
			})
		}
	})
}
