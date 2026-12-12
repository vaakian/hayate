package search

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Archive searches the Internet Archive: public domain films, music,
// books and software, each item with a torrent whose web seeds are the
// Archive's own servers.
type Archive struct{}

// Name is the source's name.
func (Archive) Name() string { return "Internet Archive" }

// Search asks the Archive's advanced search.
func (Archive) Search(ctx context.Context, hc *http.Client, query string) ([]Result, error) {
	v := url.Values{}
	v.Set("q", query)
	for _, f := range []string{"identifier", "title", "item_size", "downloads", "publicdate"} {
		v.Add("fl[]", f)
	}
	v.Set("rows", "50")
	v.Set("output", "json")
	v.Set("sort[]", "downloads desc")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://archive.org/advancedsearch.php?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return parseArchive(io.LimitReader(resp.Body, 8<<20))
}

func parseArchive(r io.Reader) ([]Result, error) {
	var doc struct {
		Response struct {
			Docs []struct {
				Identifier string          `json:"identifier"`
				Title      json.RawMessage `json:"title"`
				Size       int64           `json:"item_size"`
				Downloads  int             `json:"downloads"`
				Published  time.Time       `json:"publicdate"`
			} `json:"docs"`
		} `json:"response"`
	}
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, err
	}
	var out []Result
	for _, d := range doc.Response.Docs {
		if d.Identifier == "" || strings.ContainsAny(d.Identifier, "/?#") {
			continue
		}
		id := url.PathEscape(d.Identifier)
		out = append(out, Result{
			Title:      archiveTitle(d.Title, d.Identifier),
			Size:       d.Size,
			Seeders:    -1,
			TorrentURL: "https://archive.org/download/" + id + "/" + id + "_archive.torrent",
			Published:  d.Published,
			Source:     "Internet Archive",
			Page:       "https://archive.org/details/" + id,
			Popularity: d.Downloads,
		})
	}
	return out, nil
}

// archiveTitle reads a title, which the Archive gives as a string or a
// list of them.
func archiveTitle(raw json.RawMessage, fallback string) string {
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		return s
	}
	var l []string
	if json.Unmarshal(raw, &l) == nil && len(l) > 0 {
		return l[0]
	}
	return fallback
}
