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
	// made are the merged texts by path; a dry run keeps none of them.
	made map[string][]byte
}

// mergeConflicts merges what it can of the conflicts; it changes nothing.
// The source's version of each merged file goes to seen.
func mergeConflicts(ctx context.Context, client *api.Client, o Options, base, ours, theirs wsync.Index, conflicts []wsync.Conflict, seen func(string, []byte)) (merges, error) {
	out := merges{made: map[string][]byte{}}
	kept := 0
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
			// Counted in a dry run too, so that it answers as the transfer.
			if kept += len(text); kept > mergeMaxBytes {
				return out, refused("the files edited in both are over the %d MiB one transfer merges; take some with only", mergeMaxBytes>>20)
			}
			if out.made[p] = nil; !o.DryRun {
				out.made[p] = text
				seen(r.Hash, yours)
			}
			out.ops = append(out.ops, wsync.Op{Kind: wsync.OpPut, Path: p, Entry: wsync.MergedEntry(b, l, r, text), Base: l.Version()})
		}
	}
	return out, nil
}

const (
	// mergeBatchBytes bounds the texts of one side read at a time.
	mergeBatchBytes = 4 << 20
	// mergeMaxBytes bounds the merged texts, which are held until they are
	// sent: a server may run several transfers.
	mergeMaxBytes = 16 << 20
)

// into is the plan with the merged files written, whatever it did with them.
func (m merges) into(plan wsync.SyncPlan) wsync.SyncPlan {
	if len(m.ops) == 0 {
		return plan
	}
	done := func(p string) bool { _, ok := m.made[p]; return ok }
	plan.Conflicts = slices.DeleteFunc(plan.Conflicts, func(c wsync.Conflict) bool { return done(c.Path) })
	plan.LeftLocal = slices.DeleteFunc(plan.LeftLocal, done)
	plan.Pull = append(slices.DeleteFunc(slices.Clone(plan.Pull), func(op wsync.Op) bool { return done(op.Path) }), m.ops...)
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
