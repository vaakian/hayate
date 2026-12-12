package main

import (
	"fmt"
	"math"
	"time"

	msg "github.com/vaakian/hayate/locales"
)

// size writes a byte count in the units Finder uses (powers of 1000).
func size(n int64) string {
	f := float64(n)
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case f < 1e6:
		return fmt.Sprintf("%.0f KB", f/1e3)
	case f < 1e9:
		return fmt.Sprintf("%.1f MB", f/1e6)
	case f < 1e12:
		return fmt.Sprintf("%.2f GB", f/1e9)
	}
	return fmt.Sprintf("%.2f TB", f/1e12)
}

// rate writes a speed.
func rate(bps float64) string {
	switch {
	case bps < 1:
		return "0 KB/s"
	case bps < 1e6:
		return fmt.Sprintf("%.0f KB/s", math.Max(1, bps/1e3))
	case bps < 1e9:
		return fmt.Sprintf("%.1f MB/s", bps/1e6)
	}
	return fmt.Sprintf("%.2f GB/s", bps/1e9)
}

// trayRate writes a speed in at most five characters, for the menu bar.
func trayRate(bps float64) string {
	switch {
	case bps < 1e3:
		return "0K"
	case bps < 1e6:
		return fmt.Sprintf("%.0fK", bps/1e3)
	case bps < 1e7:
		return fmt.Sprintf("%.1fM", bps/1e6)
	case bps < 1e9:
		return fmt.Sprintf("%.0fM", bps/1e6)
	}
	return fmt.Sprintf("%.1fG", bps/1e9)
}

// eta writes the time left.
func eta(d time.Duration) string {
	switch {
	case d <= 0:
		return ""
	case d < time.Minute:
		return msg.EtaSeconds(int(d.Seconds()))
	case d < time.Hour:
		return msg.EtaMinutes(int(d.Minutes()))
	case d < 100*time.Hour:
		return msg.EtaHours(int(d.Hours()), int(d.Minutes())%60)
	}
	return msg.EtaLong()
}

// ms writes a round trip.
func ms(d time.Duration) string {
	if d <= 0 {
		return "—"
	}
	return fmt.Sprintf("%d ms", d.Milliseconds())
}

// pct writes a share.
func pct(f float64) string {
	return fmt.Sprintf("%.0f%%", 100*f)
}
