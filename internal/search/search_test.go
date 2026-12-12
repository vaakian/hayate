package search

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

const torznabXML = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed">
<channel>
<item>
  <title>Debian 13 netinst</title>
  <guid>1</guid>
  <comments>https://example.org/t/1</comments>
  <pubDate>Sat, 13 Dec 2026 10:00:00 +0000</pubDate>
  <size>790626304</size>
  <link>https://example.org/dl/1.torrent</link>
  <enclosure url="https://example.org/dl/1.torrent" length="790626304" type="application/x-bittorrent"/>
  <torznab:attr name="seeders" value="120"/>
  <torznab:attr name="peers" value="130"/>
  <torznab:attr name="infohash" value="ABCDEF0123456789ABCDEF0123456789ABCDEF01"/>
  <torznab:attr name="magneturl" value="magnet:?xt=urn:btih:abcdef0123456789abcdef0123456789abcdef01"/>
</item>
<item>
  <title>No link</title>
</item>
</channel>
</rss>`

func TestParseTorznab(t *testing.T) {
	rs, err := parseTorznab(strings.NewReader(torznabXML), "jackett")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 {
		t.Fatalf("results %d", len(rs))
	}
	r := rs[0]
	if r.Seeders != 120 || r.Leechers != 10 || r.Size != 790626304 || r.InfoHash != "abcdef0123456789abcdef0123456789abcdef01" ||
		!strings.HasPrefix(r.Magnet, "magnet:") || r.TorrentURL == "" || r.Published.Year() != 2026 {
		t.Fatalf("result %+v", r)
	}
}

func TestParseTorznabError(t *testing.T) {
	_, err := parseTorznab(strings.NewReader(`<error code="100" description="Invalid API Key"/>`), "x")
	if err == nil || !strings.Contains(err.Error(), "Invalid API Key") {
		t.Fatalf("err %v", err)
	}
}

func TestParseArchive(t *testing.T) {
	rs, err := parseArchive(strings.NewReader(`{"response":{"docs":[
		{"identifier":"BigBuckBunny_124","title":"Big Buck Bunny","item_size":100,"downloads":5000,"publicdate":"2010-01-01T00:00:00Z"},
		{"identifier":"x","title":["First","Second"],"downloads":3},
		{"identifier":"bad/id","title":"skip"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || rs[0].TorrentURL != "https://archive.org/download/BigBuckBunny_124/BigBuckBunny_124_archive.torrent" || rs[1].Title != "First" {
		t.Fatalf("results %+v", rs)
	}
}

type fake struct {
	name string
	rs   []Result
	err  error
}

func (f fake) Name() string { return f.name }
func (f fake) Search(context.Context, *http.Client, string) ([]Result, error) {
	return f.rs, f.err
}

func TestSearchMergesAndRanks(t *testing.T) {
	a := fake{name: "a", rs: []Result{{Title: "x", InfoHash: "h1", Seeders: 5}, {Title: "y", InfoHash: "h2", Seeders: 50}}}
	b := fake{name: "b", rs: []Result{{Title: "x better", InfoHash: "h1", Seeders: 9}, {Title: "ia", TorrentURL: "u", Seeders: -1, Popularity: 10}}}
	c := fake{name: "c", err: errors.New("down")}
	out := Search(context.Background(), http.DefaultClient, []Provider{a, b, c}, " q ", time.Second)
	if len(out.Results) != 3 || out.Results[0].InfoHash != "h2" || out.Results[1].Title != "x better" || out.Results[2].Title != "ia" {
		t.Fatalf("results %+v", out.Results)
	}
	if len(out.Failed) != 1 || out.Failed[0].Source != "c" {
		t.Fatalf("failed %+v", out.Failed)
	}
}

// HAYATE_LIVE=1 go test -run LiveArchive -v ./internal/search
func TestLiveArchive(t *testing.T) {
	if os.Getenv("HAYATE_LIVE") == "" {
		t.Skip("set HAYATE_LIVE=1")
	}
	out := Search(context.Background(), http.DefaultClient, []Provider{Archive{}}, "big buck bunny", 20*time.Second)
	if len(out.Failed) > 0 || len(out.Results) == 0 {
		t.Fatalf("%+v", out)
	}
	for _, r := range out.Results[:min(5, len(out.Results))] {
		t.Logf("%s  %d bytes  %d downloads  %s", r.Title, r.Size, r.Popularity, r.TorrentURL)
	}
}
