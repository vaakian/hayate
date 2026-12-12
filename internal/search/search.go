// Package search finds torrents through sources the user configures:
// Torznab indexers (Jackett, Prowlarr) and the Internet Archive, whose
// items are public and come with torrents. Sources are asked at once and
// their results merged, best seeded first.
package search

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Result is a torrent a source found.
type Result struct {
	Title    string
	Size     int64 // bytes, 0 when unknown
	Seeders  int   // -1 when the source doesn't say
	Leechers int
	// Magnet or TorrentURL says how to get it; Magnet wins.
	Magnet     string
	TorrentURL string
	InfoHash   string // lower-case hex, when known
	Published  time.Time
	Source     string // the source's name
	Page       string // a web page about it
	// Popularity ranks results without seeders (downloads, grabs).
	Popularity int
}

// Key identifies a result across sources.
func (r Result) Key() string {
	if r.InfoHash != "" {
		return r.InfoHash
	}
	if r.Magnet != "" {
		return r.Magnet
	}
	return r.Source + "|" + r.TorrentURL
}

// Provider is a source of results.
type Provider interface {
	Name() string
	Search(ctx context.Context, hc *http.Client, query string) ([]Result, error)
}

// SourceError is a source that failed.
type SourceError struct {
	Source string
	Err    error
}

// Outcome is a search's merged results and the sources that failed.
type Outcome struct {
	Results []Result
	Failed  []SourceError
}

// Search asks every provider at once, within timeout, and merges what
// they found: the same torrent from two sources once, the most seeded
// first.
func Search(ctx context.Context, hc *http.Client, providers []Provider, query string, timeout time.Duration) Outcome {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	query = strings.TrimSpace(query)
	var (
		mu  sync.Mutex
		out Outcome
		wg  sync.WaitGroup
	)
	for _, p := range providers {
		wg.Go(func() {
			rs, err := p.Search(ctx, hc, query)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				out.Failed = append(out.Failed, SourceError{p.Name(), err})
			}
			out.Results = append(out.Results, rs...)
		})
	}
	wg.Wait()
	out.Results = Merge(out.Results)
	slices.SortFunc(out.Failed, func(a, b SourceError) int { return cmp.Compare(a.Source, b.Source) })
	return out
}

// Merge drops duplicates, keeping the one with the most seeders, and sorts
// by seeders, then popularity.
func Merge(rs []Result) []Result {
	best := map[string]int{}
	var out []Result
	for _, r := range rs {
		k := r.Key()
		if i, ok := best[k]; ok {
			if r.Seeders > out[i].Seeders {
				out[i] = r
			}
			continue
		}
		best[k] = len(out)
		out = append(out, r)
	}
	slices.SortStableFunc(out, func(a, b Result) int {
		if c := cmp.Compare(b.Seeders, a.Seeders); c != 0 {
			return c
		}
		return cmp.Compare(b.Popularity, a.Popularity)
	})
	return out
}
