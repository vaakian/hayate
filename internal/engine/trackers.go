package engine

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vaakian/hayate/internal/netenv"
)

// builtinTrackers start the list before the fresh one arrives.
var builtinTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://open.demonii.com:1337/announce",
	"udp://tracker.dler.org:6969/announce",
	"udp://explodie.org:6969/announce",
	"udp://tracker.qu.ax:6969/announce",
	"udp://tracker.theoks.net:6969/announce",
	"udp://opentracker.io:6969/announce",
	"https://tracker.tamersunion.org:443/announce",
	"http://tracker.opentrackr.org:1337/announce",
}

// TrackerListURL is the public list of trackers that work, updated daily.
const TrackerListURL = "https://ngosang.github.io/trackerslist/trackers_best.txt"

// trackerListMaxAge is how long a fetched list is used before fetching
// again.
const trackerListMaxAge = 24 * time.Hour

// parseTrackerList reads announce URLs, one per line, skipping blanks.
func parseTrackerList(r io.Reader) []string {
	var out []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		u := strings.TrimSpace(sc.Text())
		if u == "" || seen[u] {
			continue
		}
		if p, err := url.Parse(u); err != nil || p.Host == "" {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	return out
}

// loadTrackers returns the cached list, fetching a fresh one over the path
// when it's old. It falls back to the built-in list.
func loadTrackers(ctx context.Context, dataDir string, p netenv.Path) []string {
	cache := filepath.Join(dataDir, "trackers.txt")
	if fi, err := os.Stat(cache); err == nil && time.Since(fi.ModTime()) < trackerListMaxAge {
		if f, err := os.Open(cache); err == nil {
			defer f.Close()
			if l := parseTrackerList(f); len(l) > 0 {
				return merge(l, builtinTrackers)
			}
		}
	}
	if l, err := fetchTrackers(ctx, p); err == nil && len(l) > 0 {
		os.WriteFile(cache, []byte(strings.Join(l, "\n")+"\n"), 0o644)
		return merge(l, builtinTrackers)
	}
	if f, err := os.Open(cache); err == nil {
		defer f.Close()
		if l := parseTrackerList(f); len(l) > 0 {
			return merge(l, builtinTrackers)
		}
	}
	return builtinTrackers
}

func fetchTrackers(ctx context.Context, p netenv.Path) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, TrackerListURL, nil)
	if err != nil {
		return nil, err
	}
	cl := p.HTTPClient(0)
	defer cl.CloseIdleConnections()
	resp, err := cl.Do(req)
	if err != nil {
		// GitHub Pages may be unreachable directly: try the system's way.
		if p.Kind != netenv.PathDefault {
			return fetchTrackers(ctx, netenv.Path{Kind: netenv.PathDefault})
		}
		return nil, err
	}
	defer resp.Body.Close()
	return parseTrackerList(io.LimitReader(resp.Body, 1<<20)), nil
}

func merge(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range [][]string{a, b} {
		for _, u := range l {
			if !seen[u] {
				seen[u] = true
				out = append(out, u)
			}
		}
	}
	return out
}

// literalUDPTrackers resolves the hosts of UDP trackers with the path's
// resolver and returns the trackers again with IP addresses for hosts.
// anacrolix resolves UDP trackers with the system's resolver, which behind
// a fake-IP VPN answers addresses only the VPN can reach.
func literalUDPTrackers(ctx context.Context, p netenv.Path, trackers []string) []string {
	var out []string
	for _, t := range trackers {
		u, err := url.Parse(t)
		if err != nil || u.Scheme != "udp" {
			continue
		}
		host, port := u.Hostname(), u.Port()
		if net.ParseIP(host) != nil {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		ips, err := p.Resolver().LookupNetIP(rctx, "ip4", host)
		cancel()
		if err != nil {
			continue
		}
		for _, ip := range ips {
			if netenv.IsFakeIP(ip) {
				continue
			}
			v := *u
			v.Host = net.JoinHostPort(ip.String(), port)
			out = append(out, v.String())
			break
		}
	}
	return out
}
