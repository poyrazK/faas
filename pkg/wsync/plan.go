package wsync

import "sort"

// Op kinds.
const (
	OpPut    = "put"
	OpDelete = "delete"
)

// Op is one change a push makes on the remote side.
type Op struct {
	Kind string
	Path string
	// Entry is the local entry a put sends.
	Entry Entry
	// Base is the remote version the change expects to replace (Absent:
	// the path must not exist). The receiver refuses the change when the
	// remote holds anything else, so a remote write since the manifest was
	// read is a conflict, not lost.
	Base string
}

// Conflict is a path both sides changed since the last sync, differently.
type Conflict struct {
	Path   string `json:"path"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	Base   string `json:"base"`
}

// PushPlan is what a push does.
type PushPlan struct {
	Ops       []Op
	Conflicts []Conflict
	// RemoteChanges are paths only the remote side changed since the last
	// sync; a push leaves them, and a pull brings them.
	RemoteChanges []string
	// InSync counts paths both sides already agree on.
	InSync int
}

// Conflict policies (--on-conflict).
const (
	// OnConflictFail stops the sync and reports the conflicts (default).
	OnConflictFail = "fail"
	// OnConflictLocal overwrites the remote side with the local one.
	OnConflictLocal = "local"
)

// PlanPush compares local and remote with base, the manifest both sides
// agreed on after the last sync (empty before the first). A path changed
// only locally is sent; one changed only remotely is left; one changed on
// both sides to different versions is a conflict, or with OnConflictLocal
// is sent over the remote version.
func PlanPush(base, local, remote Index, onConflict string) PushPlan {
	var plan PushPlan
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
		case !localChanged:
			plan.RemoteChanges = append(plan.RemoteChanges, p)
			continue
		case remoteChanged && onConflict != OnConflictLocal:
			plan.Conflicts = append(plan.Conflicts, Conflict{Path: p, Local: lv, Remote: rv, Base: bv})
			continue
		}
		op := Op{Path: p, Base: rv}
		if l == nil {
			op.Kind = OpDelete
		} else {
			op.Kind, op.Entry = OpPut, *l
		}
		plan.Ops = append(plan.Ops, op)
	}
	return plan
}

// NextBase is the base to keep after the plan's ops were all applied: every
// path the two sides now agree on, and the old base for paths they do not
// (remote-only changes and conflicts), so the next sync still sees them as
// changed.
func (plan PushPlan) NextBase(base, local, remote Index) Index {
	applied := make(map[string]bool, len(plan.Ops))
	for _, op := range plan.Ops {
		applied[op.Path] = true
	}
	next := Index{}
	for _, p := range unionPaths(base, local, remote) {
		l, r := local.get(p), remote.get(p)
		switch {
		case applied[p] || l.Version() == r.Version():
			if l != nil {
				next[p] = *l
			}
		default:
			if b := base.get(p); b != nil {
				next[p] = *b
			}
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
