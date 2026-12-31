package analyticsrollup

import (
	"time"
)

// PreviousWindow is the window of the same length that ends where
// [from, until) starts, aligned as the analytics window is (AlignWindow).
// ok is false when it would start before the plan's retention: a
// comparison with a partly expired window would read as a drop in traffic.
func PreviousWindow(from, until, now time.Time, retention time.Duration) (prevFrom, prevUntil time.Time, ok bool) {
	length := until.Sub(from)
	if length <= 0 {
		return time.Time{}, time.Time{}, false
	}
	prevFrom = from.Add(-length)
	if retention > 0 && prevFrom.Before(now.Add(-retention)) {
		return time.Time{}, time.Time{}, false
	}
	prevFrom, prevUntil = AlignWindow(prevFrom, from, now, retention)
	return prevFrom, prevUntil, true
}

// GroupKey is one analytics group: its dimension value and, for route
// groups, its method.
type GroupKey struct{ Dimension, Method string }

// PreviousGroups indexes a previous window's groups for comparison.
type PreviousGroups struct {
	groups map[GroupKey]Group
	// folded is true when the previous window had more groups than the
	// limit: a group missing from it may be inside __other__.
	folded bool
}

// IndexPreviousGroups indexes groups read from the previous window with
// the same group_by and limit as the current one.
func IndexPreviousGroups(groups []Group) PreviousGroups {
	out := PreviousGroups{groups: make(map[GroupKey]Group, len(groups))}
	for _, g := range groups {
		if g.Dimension == OtherDimension {
			out.folded = true
			continue
		}
		k := GroupKey{g.Dimension, g.Method}
		prev := out.groups[k]
		prev.Dimension, prev.Method = g.Dimension, g.Method
		prev.Requests += g.Requests
		prev.ErrorRequests += g.ErrorRequests
		prev.ColdBoots += g.ColdBoots
		prev.RequestTimeMS += g.RequestTimeMS
		prev.LatencyMaxMS = max(prev.LatencyMaxMS, g.LatencyMaxMS)
		if prev.LatencyHist == nil {
			prev.LatencyHist = make([]int64, len(g.LatencyHist))
		}
		for b := range min(len(prev.LatencyHist), len(g.LatencyHist)) {
			prev.LatencyHist[b] += g.LatencyHist[b]
		}
		out.groups[k] = prev
	}
	return out
}

// MarkFolded records that the previous window folded values away although
// its rows do not show it: a read of one value leaves __other__ out.
func (p *PreviousGroups) MarkFolded() { p.folded = true }

// Lookup returns the group's previous-window counts. known is false when
// the group is not among the previous window's top groups and that window
// folded the rest into __other__, so its count there is unknown; a group
// missing from an unfolded window had no requests.
func (p PreviousGroups) Lookup(k GroupKey) (g Group, known bool) {
	if g, ok := p.groups[k]; ok {
		return g, true
	}
	if p.folded {
		return Group{}, false
	}
	return Group{Dimension: k.Dimension, Method: k.Method}, true
}
