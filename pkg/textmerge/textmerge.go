// Package textmerge merges two edited versions of a text by lines, against
// the version both started from (ADR-20261218140941 amendment 5).
package textmerge

import (
	"bytes"
	"slices"
)

// maxEdits bounds the lines inserted and deleted between two versions: the
// diff's time and memory grow with its square. Versions further apart are
// not merged.
const maxEdits = 2000

// Merge applies the changes local and remote each made to base. It answers
// false, and no text, when both changed the same lines or lines next to
// each other: where one change ends and the other begins is then a guess.
// The same change made on both sides is made once.
func Merge(base, local, remote []byte) ([]byte, bool) {
	b := splitLines(base)
	l, r := splitLines(local), splitLines(remote)
	lh, ok := diff(b, l)
	if !ok {
		return nil, false
	}
	rh, ok := diff(b, r)
	if !ok {
		return nil, false
	}
	var out bytes.Buffer
	out.Grow(max(len(local), len(remote)))
	at := 0 // the first base line not written or replaced yet
	apply := func(h hunk, from [][]byte) {
		writeLines(&out, b[at:h.a0])
		writeLines(&out, from[h.b0:h.b1])
		at = h.a1
	}
	for len(lh) > 0 || len(rh) > 0 {
		switch {
		case len(rh) == 0 || (len(lh) > 0 && lh[0].a1 < rh[0].a0):
			apply(lh[0], l)
			lh = lh[1:]
		case len(lh) == 0 || rh[0].a1 < lh[0].a0:
			apply(rh[0], r)
			rh = rh[1:]
		case lh[0].a0 == rh[0].a0 && lh[0].a1 == rh[0].a1 && sameLines(l[lh[0].b0:lh[0].b1], r[rh[0].b0:rh[0].b1]):
			apply(lh[0], l)
			lh, rh = lh[1:], rh[1:]
		default:
			return nil, false
		}
	}
	writeLines(&out, b[at:])
	return out.Bytes(), true
}

// hunk replaces lines a0 to a1 of the base with lines b0 to b1 of the
// edited version; ends are exclusive.
type hunk struct{ a0, a1, b0, b1 int }

// splitLines cuts text after each newline, which stays with its line, so a
// changed line ending or a missing last newline is a change like any other.
func splitLines(text []byte) [][]byte {
	lines := bytes.SplitAfter(text, []byte("\n"))
	if n := len(lines); len(lines[n-1]) == 0 {
		lines = lines[:n-1]
	}
	return lines
}

func writeLines(out *bytes.Buffer, lines [][]byte) {
	for _, line := range lines {
		out.Write(line)
	}
}

func sameLines(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

// diff is Myers' shortest edit script from a to b, as hunks in order with
// at least one unchanged line between them. It answers false past maxEdits.
func diff(a, b [][]byte) ([]hunk, bool) {
	start := 0
	for start < len(a) && start < len(b) && bytes.Equal(a[start], b[start]) {
		start++
	}
	endA, endB := len(a), len(b)
	for endA > start && endB > start && bytes.Equal(a[endA-1], b[endB-1]) {
		endA, endB = endA-1, endB-1
	}
	pairs, ok := matches(a[start:endA], b[start:endB])
	if !ok {
		return nil, false
	}
	var hunks []hunk
	x, y := start, start
	add := func(toX, toY int) {
		if x < toX || y < toY {
			hunks = append(hunks, hunk{x, toX, y, toY})
		}
	}
	for _, p := range pairs {
		add(start+p[0], start+p[1])
		x, y = start+p[0]+1, start+p[1]+1
	}
	add(endA, endB)
	return hunks, true
}

// matches are the line pairs a shortest edit script keeps, in order.
func matches(a, b [][]byte) ([][2]int, bool) {
	n, m := len(a), len(b)
	limit := min(n+m, maxEdits)
	// v[k+limit+1] is the furthest x reached on diagonal k = x-y; trace[d]
	// holds the diagonals -d to d as they were before step d.
	v := make([]int32, 2*limit+3)
	var trace [][]int32
	for d := 0; d <= limit; d++ {
		trace = append(trace, append([]int32(nil), v[limit+1-d:limit+2+d]...))
		for k := -d; k <= d; k += 2 {
			x := nextX(v[limit+1-d:limit+2+d], d, k)
			for x < n && x-k < m && x-k >= 0 && bytes.Equal(a[x], b[x-k]) {
				x++
			}
			v[k+limit+1] = int32(x) //nolint:gosec // a line count
			if x >= n && x-k >= m {
				return walkBack(trace, n, m), true
			}
		}
	}
	return nil, false
}

// nextX is the furthest x on diagonal k after d edits, from the diagonals
// -d to d after d-1: one line of b inserted, or one of a deleted.
func nextX(prev []int32, d, k int) int {
	if d == 0 {
		return 0
	}
	if insert(prev, d, k) {
		return int(prev[k+1+d])
	}
	return int(prev[k-1+d]) + 1
}

func insert(prev []int32, d, k int) bool {
	return k == -d || (k != d && prev[k-1+d] < prev[k+1+d])
}

// walkBack follows the trace from the end and answers the lines kept.
func walkBack(trace [][]int32, x, y int) [][2]int {
	var kept [][2]int
	for d := len(trace) - 1; d >= 0; d-- {
		k := x - y
		from := nextX(trace[d], d, k)
		for x > from {
			x, y = x-1, y-1
			kept = append(kept, [2]int{x, y})
		}
		if d > 0 && insert(trace[d], d, k) {
			y--
		} else if d > 0 {
			x--
		}
	}
	slices.Reverse(kept)
	return kept
}
