// Package httpdl downloads over HTTP and HTTPS with several connections:
// the file is split into segments, each fetched with a Range request; a
// connection that finishes takes half of the segment with the most time
// left (aria2's and IDM's way), and slow ones are replaced. Connections
// may take different ways out of the Mac (direct, through a VPN, another
// interface) when the server gives the same file on each.
package httpdl

import "sort"

// Range is [Start, End) of a file.
type Range struct{ Start, End int64 }

// Len is the range's length.
func (r Range) Len() int64 { return r.End - r.Start }

const (
	// align keeps segment boundaries on 64 KiB.
	align = 64 << 10
	// MinSegment is the least a segment is split to.
	MinSegment = 1 << 20
	// singleBelow downloads smaller files with one connection.
	singleBelow = 4 << 20
)

// Plan splits what's left of a file of size bytes, given the ranges done,
// into at most n segments of at least minSeg.
func Plan(size int64, done []Range, n int, minSeg int64) []Range {
	gaps := Gaps(size, done)
	if n < 1 {
		n = 1
	}
	var left int64
	for _, g := range gaps {
		left += g.Len()
	}
	if left == 0 {
		return nil
	}
	if size < singleBelow {
		return gaps
	}
	per := max(minSeg, left/int64(n))
	var out []Range
	for _, g := range gaps {
		for s := g.Start; s < g.End; {
			e := min(g.End, alignUp(s+per))
			if g.End-e < minSeg/2 {
				e = g.End // don't leave a sliver
			}
			out = append(out, Range{s, e})
			s = e
		}
	}
	return out
}

func alignUp(x int64) int64 { return (x + align - 1) / align * align }

// Gaps returns the parts of [0, size) not covered by done.
func Gaps(size int64, done []Range) []Range {
	ds := append([]Range(nil), done...)
	sort.Slice(ds, func(i, j int) bool { return ds[i].Start < ds[j].Start })
	var out []Range
	pos := int64(0)
	for _, d := range ds {
		if d.Start > pos {
			out = append(out, Range{pos, min(d.Start, size)})
		}
		pos = max(pos, d.End)
		if pos >= size {
			break
		}
	}
	if pos < size {
		out = append(out, Range{pos, size})
	}
	return out
}

// SegView is a running segment as Steal sees it.
type SegView struct {
	Pos, End int64
	Rate     float64 // bytes/s
}

// Steal picks the segment to split when a connection is free: the one with
// the most time left. It returns its index and where its new end goes (the
// free connection takes from there), or false when nothing is worth
// splitting.
func Steal(segs []SegView, minSeg int64) (victim int, at int64, ok bool) {
	best := -1.0
	for i, s := range segs {
		rem := s.End - s.Pos
		if rem < 2*minSeg {
			continue
		}
		t := float64(rem) / max(s.Rate, 1)
		if t > best {
			best, victim = t, i
		}
	}
	if best < 0 {
		return 0, 0, false
	}
	s := segs[victim]
	at = alignUp(s.Pos + (s.End-s.Pos)/2)
	if at >= s.End || at <= s.Pos {
		return 0, 0, false
	}
	return victim, at, true
}
