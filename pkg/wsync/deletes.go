package wsync

import "strings"

// Bulk-delete limits: a sync that would lose more files than this on one
// side stops (or, watching, holds the deletes) until the caller allows it.
// An emptied or unmounted directory, or an rm -rf by an agent, otherwise
// takes the other side's files with it.
const (
	// BulkDeleteMax is the most files a sync loses on one side unasked.
	BulkDeleteMax = 50
	// BulkDeletePercent is the most of the agreed tree it loses unasked,
	// once it loses at least BulkDeleteMin files.
	BulkDeletePercent = 25
	BulkDeleteMin     = 10
)

// BulkDelete is one side's deletes, over the limit.
type BulkDelete struct {
	// Side is DirectionPush for deletes in the sandbox, DirectionPull for
	// local ones.
	Side string `json:"side"`
	// Lost counts the deletes whose contents the sync writes nowhere else on
	// that side: a renamed directory loses nothing.
	Lost int `json:"lost"`
	// Of is how many files both sides last agreed on.
	Of int `json:"of"`
	// Paths are all of the side's deletes, moved files included.
	Paths []string `json:"paths"`
}

// BulkDeletes answers the sides whose deletes are over the limit; base is
// the manifest the plan was made against.
func (plan SyncPlan) BulkDeletes(base Index) []BulkDelete {
	var out []BulkDelete
	for _, side := range []string{DirectionPull, DirectionPush} {
		ops := plan.Pull
		if side == DirectionPush {
			ops = plan.Push
		}
		written := map[string]bool{}
		for _, op := range ops {
			if op.Kind == OpPut {
				written[op.Entry.Version()] = true
			}
		}
		b := BulkDelete{Side: side, Of: len(base)}
		for _, op := range ops {
			if op.Kind != OpDelete {
				continue
			}
			b.Paths = append(b.Paths, op.Path)
			if !written[op.Base] {
				b.Lost++
			}
		}
		if b.Lost > BulkDeleteMax || (b.Lost >= BulkDeleteMin && b.Lost*100 > b.Of*BulkDeletePercent) {
			out = append(out, b)
		}
	}
	return out
}

// HoldDeletes is the plan without the held sides' deletes. A put that needs
// one of them gone first (a file replacing a directory, or the reverse) is
// held too. NextBase keeps the old base for every path held, so the next
// sync plans it again.
func (plan SyncPlan) HoldDeletes(held []BulkDelete) SyncPlan {
	for _, b := range held {
		if b.Side == DirectionPush {
			plan.Push = withoutDeletes(plan.Push, b.Paths)
		} else {
			plan.Pull = withoutDeletes(plan.Pull, b.Paths)
		}
	}
	return plan
}

func withoutDeletes(ops []Op, paths []string) []Op {
	held, above := map[string]bool{}, map[string]bool{}
	for _, p := range paths {
		held[p] = true
		for _, dir := range parentPaths(p) {
			above[dir] = true
		}
	}
	var out []Op
	for _, op := range ops {
		blocked := op.Kind == OpDelete || above[op.Path]
		for _, dir := range parentPaths(op.Path) {
			blocked = blocked || held[dir]
		}
		if !blocked {
			out = append(out, op)
		}
	}
	return out
}

// parentPaths are the directories p is in, below the root.
func parentPaths(p string) []string {
	var out []string
	for i := strings.LastIndexByte(p, '/'); i > 0; i = strings.LastIndexByte(p, '/') {
		p = p[:i]
		out = append(out, p)
	}
	return out
}
