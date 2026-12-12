package search

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Torznab asks a Torznab indexer: Jackett's, Prowlarr's or another's.
type Torznab struct {
	Label string
	// URL is the indexer's API endpoint, as
	// http://127.0.0.1:9117/api/v2.0/indexers/all/results/torznab/api
	// (Jackett) or http://127.0.0.1:9696/1/api (Prowlarr).
	URL    string
	APIKey string
}

// Name says which indexer this is.
func (t Torznab) Name() string {
	if t.Label != "" {
		return t.Label
	}
	if u, err := url.Parse(t.URL); err == nil {
		return u.Host
	}
	return t.URL
}

type rss struct {
	Channel struct {
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
	// Indexers answer errors as <error code="100" description="…"/>.
	Code        string `xml:"code,attr"`
	Description string `xml:"description,attr"`
	XMLName     xml.Name
}

type rssItem struct {
	Title     string `xml:"title"`
	GUID      string `xml:"guid"`
	Link      string `xml:"link"`
	Comments  string `xml:"comments"`
	PubDate   string `xml:"pubDate"`
	Size      int64  `xml:"size"`
	Enclosure struct {
		URL    string `xml:"url,attr"`
		Length int64  `xml:"length,attr"`
	} `xml:"enclosure"`
	Attrs []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"attr"`
}

// Search runs t=search for query.
func (t Torznab) Search(ctx context.Context, hc *http.Client, query string) ([]Result, error) {
	u, err := url.Parse(t.URL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("t", "search")
	q.Set("q", query)
	if t.APIKey != "" {
		q.Set("apikey", t.APIKey)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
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
	return parseTorznab(io.LimitReader(resp.Body, 16<<20), t.Name())
}

func parseTorznab(r io.Reader, source string) ([]Result, error) {
	var doc rss
	if err := xml.NewDecoder(r).Decode(&doc); err != nil {
		return nil, fmt.Errorf("not a Torznab answer: %w", err)
	}
	if doc.XMLName.Local == "error" {
		return nil, fmt.Errorf("indexer error %s: %s", doc.Code, doc.Description)
	}
	var out []Result
	for _, it := range doc.Channel.Items {
		res := Result{Title: strings.TrimSpace(it.Title), Size: it.Size, Seeders: -1, Source: source, Page: it.Comments}
		if res.Size == 0 {
			res.Size = it.Enclosure.Length
		}
		for _, a := range it.Attrs {
			switch a.Name {
			case "seeders":
				res.Seeders, _ = strconv.Atoi(a.Value)
			case "peers":
				if p, err := strconv.Atoi(a.Value); err == nil {
					res.Leechers = p
				}
			case "leechers":
				res.Leechers, _ = strconv.Atoi(a.Value)
			case "magneturl":
				res.Magnet = a.Value
			case "infohash":
				res.InfoHash = strings.ToLower(a.Value)
			case "grabs":
				res.Popularity, _ = strconv.Atoi(a.Value)
			case "size":
				if res.Size == 0 {
					res.Size, _ = strconv.ParseInt(a.Value, 10, 64)
				}
			}
		}
		// "peers" is seeders plus leechers in Torznab.
		if res.Seeders >= 0 && res.Leechers >= res.Seeders {
			res.Leechers -= res.Seeders
		}
		link := it.Enclosure.URL
		if link == "" {
			link = it.Link
		}
		if strings.HasPrefix(link, "magnet:") {
			if res.Magnet == "" {
				res.Magnet = link
			}
		} else {
			res.TorrentURL = link
		}
		if t, err := time.Parse(time.RFC1123Z, it.PubDate); err == nil {
			res.Published = t
		}
		if res.Magnet == "" && res.TorrentURL == "" {
			continue
		}
		out = append(out, res)
	}
	return out, nil
}
