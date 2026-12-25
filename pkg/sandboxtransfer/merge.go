package sandboxtransfer

// Merging a text file edited in both sandboxes (ADR-20261218140941
// amendment 17), as a sync merges one edited on both of its sides: by lines,
// from the version the two last had in common, when the edits are apart.

import (
	"context"
	"maps"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/textmerge"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// merges are the conflicts that merged.
type merges struct {
	ops []wsync.Op
	// made are the merged texts by path, theirs the source's by hash.
	made, theirs map[string][]byte
}

// mergeConflicts merges what it can of the conflicts; it changes nothing.
func mergeConflicts(ctx context.Context, client *api.Client, o Options, base, ours, theirs wsync.Index, conflicts []wsync.Conflict) (merges, error) {
	out := merges{made: map[string][]byte{}, theirs: map[string][]byte{}}
	at := func(idx wsync.Index, p string) *wsync.Entry {
		if e, ok := idx[p]; ok {
			return &e
		}
		return nil
	}
	var paths []string
	want := map[string]bool{}
	for _, c := range conflicts {
		b := at(base, c.Path)
		if wsync.Mergeable(b) && wsync.Mergeable(at(ours, c.Path)) && wsync.Mergeable(at(theirs, c.Path)) {
			paths = append(paths, c.Path)
			want[b.Hash] = true
		}
	}
	if len(paths) == 0 {
		return out, nil
	}
	baseTexts := readTexts(ctx, client, o, want)
	paths = slices.DeleteFunc(paths, func(p string) bool { _, ok := baseTexts[base[p].Hash]; return !ok })
	for len(paths) > 0 {
		// In batches: a conflict can be of thousands of files.
		var batch []string
		var size int64
		for len(paths) > 0 && (len(batch) == 0 || size+ours[paths[0]].Size+theirs[paths[0]].Size <= mergeBatchBytes) {
			size += ours[paths[0]].Size + theirs[paths[0]].Size
			batch, paths = append(batch, paths[0]), paths[1:]
		}
		left, err := readFiles(ctx, client, o.To, batch, mergeBatchBytes)
		if err != nil {
			return out, err
		}
		right, err := readFiles(ctx, client, o.From, batch, mergeBatchBytes)
		if err != nil {
			return out, err
		}
		for _, p := range batch {
			b, l, r := base[p], ours[p], theirs[p]
			mine, yours := left[p], right[p]
			if wsync.HashText(mine) != l.Hash || wsync.HashText(yours) != r.Hash || !wsync.IsText(mine) || !wsync.IsText(yours) {
				continue // edited since the plan, or not text
			}
			text, ok := textmerge.Merge(baseTexts[b.Hash], mine, yours)
			if !ok || int64(len(text)) > wsync.MergeMaxBytes || wsync.BrokeJSON(p, text, baseTexts[b.Hash], mine, yours) {
				continue
			}
			out.made[p], out.theirs[r.Hash] = text, yours
			out.ops = append(out.ops, wsync.Op{Kind: wsync.OpPut, Path: p, Entry: wsync.MergedEntry(b, l, r, text), Base: l.Version()})
		}
	}
	return out, nil
}

// mergeBatchBytes bounds the texts of one side read at a time.
const mergeBatchBytes = 16 << 20

// into is the plan with the merged files written instead of in conflict.
func (m merges) into(plan wsync.SyncPlan) wsync.SyncPlan {
	if len(m.ops) == 0 {
		return plan
	}
	plan.Conflicts = slices.DeleteFunc(plan.Conflicts, func(c wsync.Conflict) bool { _, ok := m.made[c.Path]; return ok })
	plan.Pull = append(slices.Clone(plan.Pull), m.ops...)
	return plan
}

func (m merges) paths() []string { return slices.Sorted(maps.Keys(m.made)) }

func version(idx wsync.Index, p string) string {
	e, ok := idx[p]
	if !ok {
		return wsync.Absent
	}
	return e.Version()
}
