package httpdl

import (
	"net/http"
	"net/url"
	"testing"
)

func TestPlanSplitsGaps(t *testing.T) {
	size := int64(100 << 20)
	segs := Plan(size, []Range{{0, 10 << 20}}, 8, MinSegment)
	if len(segs) < 8 || segs[0].Start != 10<<20 || segs[len(segs)-1].End != size {
		t.Fatalf("plan %v", segs)
	}
	for i := 1; i < len(segs); i++ {
		if segs[i].Start != segs[i-1].End {
			t.Fatalf("hole at %d: %v", i, segs)
		}
	}
	if got := Plan(1000, nil, 8, MinSegment); len(got) != 1 {
		t.Fatalf("small file split: %v", got)
	}
	if Plan(size, []Range{{0, size}}, 4, MinSegment) != nil {
		t.Fatal("done file planned")
	}
}

func TestGaps(t *testing.T) {
	g := Gaps(100, []Range{{50, 60}, {0, 10}, {55, 70}})
	want := []Range{{10, 50}, {70, 100}}
	if len(g) != 2 || g[0] != want[0] || g[1] != want[1] {
		t.Fatalf("gaps %v", g)
	}
}

func TestStealTakesLongestRemaining(t *testing.T) {
	segs := []SegView{
		{Pos: 0, End: 10 << 20, Rate: 10 << 20}, // 1 s left
		{Pos: 0, End: 10 << 20, Rate: 1 << 20},  // 10 s left
		{Pos: 0, End: 1 << 20, Rate: 1},         // too small
	}
	v, at, ok := Steal(segs, MinSegment)
	if !ok || v != 1 || at != 5<<20 {
		t.Fatalf("steal %d %d %v", v, at, ok)
	}
	if _, _, ok := Steal([]SegView{{Pos: 0, End: MinSegment}}, MinSegment); ok {
		t.Fatal("stole a small segment")
	}
}

func TestParseContentRange(t *testing.T) {
	a, b, tot, err := parseContentRange("bytes 100-199/1000")
	if err != nil || a != 100 || b != 199 || tot != 1000 {
		t.Fatal(a, b, tot, err)
	}
	if _, _, tot, _ := parseContentRange("bytes 0-0/*"); tot != -1 {
		t.Fatal(tot)
	}
}

func TestFilename(t *testing.T) {
	u, _ := url.Parse("https://x.org/a/b/Some%20File.zip?sig=1")
	resp := &http.Response{Header: http.Header{}, Request: &http.Request{URL: u}}
	if f := filename(resp); f != "Some File.zip" {
		t.Fatal(f)
	}
	resp.Header.Set("Content-Disposition", `attachment; filename*=UTF-8''%E6%96%87%E4%BB%B6.pdf`)
	if f := filename(resp); f != "文件.pdf" {
		t.Fatal(f)
	}
	if Sanitize("../../etc/passwd") != "_.._etc_passwd" {
		t.Fatal(Sanitize("../../etc/passwd"))
	}
}

func TestMetaSame(t *testing.T) {
	a := Meta{Size: 10, ETag: `"x"`}
	if !a.Same(Meta{Size: 10, ETag: `"x"`}) || a.Same(Meta{Size: 10, ETag: `"y"`}) || a.Same(Meta{Size: 11, ETag: `"x"`}) {
		t.Fatal("same")
	}
	if (Meta{Size: 10}).Same(Meta{Size: 10}) {
		t.Fatal("no validator should not match")
	}
}
