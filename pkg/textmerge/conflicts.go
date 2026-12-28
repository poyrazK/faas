package textmerge

import "bytes"

// Conflict is one place Merge refuses: lines both versions changed, or
// changed next to each other. Each text is that place in one version, whole
// lines, empty where the version deleted them.
type Conflict struct {
	// LocalLine and RemoteLine are where the place starts in each version,
	// counted from 1.
	LocalLine, RemoteLine int
	Base, Local, Remote   []byte
}

// Conflicts lists the places that stop Merge, in order; none when Merge
// succeeds. It answers false when the versions are too far apart to compare.
func Conflicts(base, local, remote []byte) ([]Conflict, bool) {
	b, l, r := splitLines(base), splitLines(local), splitLines(remote)
	lh, ok := diff(b, l)
	if !ok {
		return nil, false
	}
	rh, ok := diff(b, r)
	if !ok {
		return nil, false
	}
	var out []Conflict
	ls, rs := side{lines: l, hunks: lh}, side{lines: r, hunks: rh}
	for len(ls.hunks) > 0 && len(rs.hunks) > 0 {
		x, y := ls.hunks[0], rs.hunks[0]
		switch {
		case x.a1 < y.a0:
			ls.skip()
		case y.a1 < x.a0:
			rs.skip()
		case x.a0 == y.a0 && x.a1 == y.a1 && sameLines(l[x.b0:x.b1], r[y.b0:y.b1]):
			ls.skip()
			rs.skip()
		default:
			from, to := min(x.a0, y.a0), max(x.a1, y.a1)
			// Take in every later change that touches the place.
			for grew := true; grew; {
				grew = false
				for _, s := range []side{ls, rs} {
					for _, h := range s.hunks {
						if h.a0 <= to && h.a1 > to {
							to, grew = h.a1, true
						}
					}
				}
			}
			c := Conflict{Base: joinLines(b[from:to])}
			c.LocalLine, c.Local = ls.take(from, to)
			c.RemoteLine, c.Remote = rs.take(from, to)
			out = append(out, c)
		}
	}
	return out, true
}

// Differences lists where two versions with no known common one differ, as
// conflicts without a base text.
func Differences(local, remote []byte) ([]Conflict, bool) {
	l, r := splitLines(local), splitLines(remote)
	hunks, ok := diff(l, r)
	if !ok {
		return nil, false
	}
	var out []Conflict
	for _, h := range hunks {
		out = append(out, Conflict{LocalLine: h.a0 + 1, RemoteLine: h.b0 + 1, Local: joinLines(l[h.a0:h.a1]), Remote: joinLines(r[h.b0:h.b1])})
	}
	return out, true
}

// side is one version's lines and its changes not walked yet; shift is how
// many lines the walked ones added.
type side struct {
	lines [][]byte
	hunks []hunk
	shift int
}

func (s *side) skip() {
	h := s.hunks[0]
	s.shift += (h.b1 - h.b0) - (h.a1 - h.a0)
	s.hunks = s.hunks[1:]
}

// take answers the version's text of base lines from to to, and the line it
// starts at, and walks past the changes there.
func (s *side) take(from, to int) (int, []byte) {
	start := from + s.shift
	for len(s.hunks) > 0 && s.hunks[0].a0 <= to {
		s.skip()
	}
	return start + 1, joinLines(s.lines[start : to+s.shift])
}

func joinLines(lines [][]byte) []byte { return bytes.Join(lines, nil) }
