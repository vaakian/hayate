package cli

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// size writes a byte count as Finder does (powers of 1000).
func size(n int64) string {
	f := float64(n)
	switch {
	case n <= 0:
		return "—"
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

// speed writes bytes per second.
func speed(bps float64) string {
	switch {
	case bps < 1:
		return "—"
	case bps < 1e6:
		return fmt.Sprintf("%.0f KB/s", math.Max(1, bps/1e3))
	case bps < 1e9:
		return fmt.Sprintf("%.1f MB/s", bps/1e6)
	}
	return fmt.Sprintf("%.2f GB/s", bps/1e9)
}

// eta writes seconds left.
func eta(s float64) string {
	d := time.Duration(s) * time.Second
	switch {
	case d <= 0:
		return ""
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	case d < 100*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return "days"
}

// limit writes a limit in KB/s (of 1024 bytes, as the app counts them).
func limit(kbps int) string {
	switch {
	case kbps <= 0:
		return "none"
	case kbps%1024 == 0:
		return fmt.Sprintf("%d MB/s", kbps/1024)
	case kbps > 1024:
		return fmt.Sprintf("%.1f MB/s", float64(kbps)/1024)
	}
	return fmt.Sprintf("%d KB/s", kbps)
}

// parseRate reads a limit: "500" or "500K" KB/s, "5M" MB/s, "1G", and
// "0", "none" or "off" for none. It returns KB/s.
func parseRate(s string) (int, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	t = strings.TrimSuffix(strings.TrimSuffix(t, "/s"), "b")
	switch t {
	case "0", "none", "off", "unlimited", "":
		return 0, nil
	}
	mul := 1.0
	switch {
	case strings.HasSuffix(t, "k"):
		t = t[:len(t)-1]
	case strings.HasSuffix(t, "m"):
		mul, t = 1024, t[:len(t)-1]
	case strings.HasSuffix(t, "g"):
		mul, t = 1024*1024, t[:len(t)-1]
	}
	v, err := strconv.ParseFloat(t, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("speed %q: want a number of KB/s, or 500K, 5M, 0 for none", s)
	}
	return int(math.Round(v * mul)), nil
}

// parseList reads file indexes: "0,2,5-9".
func parseList(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil || a < 0 {
			return nil, fmt.Errorf("%q: want indexes such as 0,2,5-9", s)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a || b-a > 100000 {
				return nil, fmt.Errorf("%q: want indexes such as 0,2,5-9", s)
			}
		}
		for i := a; i <= b; i++ {
			out = append(out, i)
		}
	}
	return out, nil
}

// short is an ID short enough to read and still, nearly always, unique.
func short(id string) string {
	n := 8
	if strings.HasPrefix(id, "h-") {
		n += 2
	}
	return id[:min(len(id), n)]
}

// clip cuts s to n runes.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// bar draws progress in width cells.
func bar(p float64, width int) string {
	n := int(math.Round(p * float64(width)))
	n = max(0, min(width, n))
	return strings.Repeat("█", n) + strings.Repeat("░", width-n)
}
