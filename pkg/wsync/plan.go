package wsync

import (
	"fmt"
	"sort"
)

// Op kinds.
const (
	OpPut    = "put"
	OpDelete = "delete"
	// OpMakeDir and OpRemoveDir make and remove an empty directory. They
	// follow a stream's other ops and expect no version (DirPlan).
	OpMakeDir   = "mkdir"
	OpRemoveDir = "rmdir"
)

// Op is one change a sync makes on one side.
type Op struct {
	Kind string
	Path string
	// Entry is what a put writes: the local entry for a push, the remote
	// one for a pull.
	Entry Entry
	// Chunks, when set, send a put file as these chunks instead of whole
	// (slice 3): the receiver finds each in its chunk store or its files.
	Chunks []ChunkRef
	// Base is the version the change expects to replace on the side it
	// changes (Absent: the path must not exist). The receiver refuses the
	// change when that side holds anything else, so a write since the
	// manifests were read is a conflict, not lost.
	Base string
}

// Conflict is a path both sides changed since the last sync, differently.
type Conflict struct {
	Path   string `json:"path"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	Base   string `json:"base"`
}

// Directions (--direction).
const (
	DirectionPush = "push"
	DirectionPull = "pull"
	DirectionBoth = "both"
)

// Conflict policies (--on-conflict).
const (
	// OnConflictFail stops the sync and reports the conflicts (default).
	OnConflictFail = "fail"
	// OnConflictLocal keeps the local version.
	OnConflictLocal = "local"
	// OnConflictRemote keeps the sandbox's version.
	OnConflictRemote = "remote"
	// OnConflictKeepBoth keeps the local version at the path and the
	// sandbox's beside it as ConflictCopy(path), on both sides.
	OnConflictKeepBoth = "keep-both"
)

// ConflictCopySuffix names the copy keep-both makes of the sandbox's version.
const ConflictCopySuffix = ".remote-conflict"

// ConflictCopy is the path keep-both writes the sandbox's version of p to.
func ConflictCopy(p string) string { return p + ConflictCopySuffix }

// SyncPlan is what a sync does.
type SyncPlan struct {
	// Push are changes to make in the sandbox, from local files; Pull are
	// changes to make locally, from the sandbox's. Pulls run first, so a
	// keep-both copy exists locally before the push sends it.
	Push []Op
	Pull []Op
	// KeepBoth are conflicting paths whose sandbox version is pulled to
	// ConflictCopy(path) (a rename of the pull) while the local version is
	// pushed to path.
	KeepBoth  []string
	Conflicts []Conflict
	// LeftLocal are paths changed only locally that a pull leaves;
	// LeftRemote are paths changed only in the sandbox that a push leaves.
	LeftLocal  []string
	LeftRemote []string
	// InSync counts paths both sides already agree on.
	InSync int
}

// ValidPolicy reports whether policy may be used with direction: keep-both
// changes both sides, so it needs a two-way sync.
func ValidPolicy(direction, policy string) error {
	switch direction {
	case DirectionPush, DirectionPull, DirectionBoth:
	default:
		return fmt.Errorf("direction must be push, pull or both")
	}
	switch policy {
	case OnConflictFail, OnConflictLocal, OnConflictRemote:
	case OnConflictKeepBoth:
		if direction != DirectionBoth {
			return fmt.Errorf("--on-conflict=keep-both needs --direction=both")
		}
	default:
		return fmt.Errorf("on-conflict must be fail, local, remote or keep-both")
	}
	return nil
}

// PlanPush is PlanSync one way, local to sandbox.
func PlanPush(base, local, remote Index, policy string) SyncPlan {
	return PlanSync(base, local, remote, DirectionPush, policy)
}

// PlanSync compares local and remote with base, the manifest both sides
// agreed on after the last sync (empty before the first). A path changed on
// one side only goes to the other when the direction allows; one changed on
// both sides to different versions follows the policy.
func PlanSync(base, local, remote Index, direction, policy string) SyncPlan {
	var plan SyncPlan
	canPush, canPull := direction != DirectionPull, direction != DirectionPush
	push := func(p string, l *Entry, rv string) {
		op := Op{Path: p, Base: rv, Kind: OpDelete}
		if l != nil {
			op.Kind, op.Entry = OpPut, *l
		}
		plan.Push = append(plan.Push, op)
	}
	pull := func(p string, r *Entry, lv string) {
		op := Op{Path: p, Base: lv, Kind: OpDelete}
		if r != nil {
			op.Kind, op.Entry = OpPut, *r
		}
		plan.Pull = append(plan.Pull, op)
	}
	for _, p := range unionPaths(base, local, remote) {
		l, r, b := local.get(p), remote.get(p), base.get(p)
		lv, rv, bv := l.Version(), r.Version(), b.Version()
		if lv == rv {
			if l != nil {
				plan.InSync++
			}
			continue
		}
		localChanged, remoteChanged := lv != bv, rv != bv
		switch {
		case !localChanged && canPull:
			pull(p, r, lv)
		case !localChanged:
			plan.LeftRemote = append(plan.LeftRemote, p)
		case !remoteChanged && canPush:
			push(p, l, rv)
		case !remoteChanged:
			plan.LeftLocal = append(plan.LeftLocal, p)
		case policy == OnConflictLocal && canPush:
			push(p, l, rv)
		case policy == OnConflictLocal:
			plan.LeftLocal = append(plan.LeftLocal, p)
		case policy == OnConflictRemote && canPull:
			pull(p, r, lv)
		case policy == OnConflictRemote:
			plan.LeftRemote = append(plan.LeftRemote, p)
		case policy == OnConflictKeepBoth && l == nil:
			pull(p, r, lv) // deleted here, changed there: keep the change
		case policy == OnConflictKeepBoth && r == nil:
			push(p, l, rv) // changed here, deleted there: keep the change
		case policy == OnConflictKeepBoth && remote.get(ConflictCopy(p)) == nil && local.get(ConflictCopy(p)) == nil:
			push(p, l, rv)
			plan.KeepBoth = append(plan.KeepBoth, p)
			copyEntry := *r
			copyEntry.Path = ConflictCopy(p)
			plan.Push = append(plan.Push, Op{Kind: OpPut, Path: copyEntry.Path, Entry: copyEntry, Base: Absent})
		case policy == OnConflictKeepBoth && remote.get(ConflictCopy(p)) == nil && local.get(ConflictCopy(p)).Version() == rv:
			// An earlier keep-both pulled the sandbox's version to the copy
			// here, then stopped before its push: the copy is already made,
			// and pushes as a local addition; only the path is left to push.
			push(p, l, rv)
		default:
			plan.Conflicts = append(plan.Conflicts, Conflict{Path: p, Local: lv, Remote: rv, Base: bv})
		}
	}
	return plan
}

// Changes counts the plan's changes on both sides.
func (plan SyncPlan) Changes() int { return len(plan.Push) + len(plan.Pull) }

// NextBase is the base to keep after every op of the plan was applied: what
// the two sides now agree on, and the old base for paths they do not (left
// changes and conflicts), so the next sync still sees those as changed.
func (plan SyncPlan) NextBase(base, local, remote Index) Index {
	pushed := make(map[string]bool, len(plan.Push))
	for _, op := range plan.Push {
		pushed[op.Path] = true
	}
	pulled := make(map[string]bool, len(plan.Pull))
	for _, op := range plan.Pull {
		pulled[op.Path] = true
	}
	next := Index{}
	for _, p := range unionPaths(base, local, remote) {
		l, r := local.get(p), remote.get(p)
		var now *Entry
		switch {
		case pushed[p] || l.Version() == r.Version():
			now = l
		case pulled[p]:
			now = r
		default:
			now = base.get(p)
		}
		if now != nil {
			next[p] = *now
		}
	}
	for _, op := range plan.Push {
		if op.Kind == OpPut {
			next[op.Path] = op.Entry // keep-both copies, which neither index held
		}
	}
	return next
}

func unionPaths(indexes ...Index) []string {
	seen := map[string]bool{}
	var out []string
	for _, idx := range indexes {
		for p := range idx {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}
