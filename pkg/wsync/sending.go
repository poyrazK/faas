package wsync

import "slices"

// Sending is what syncs pushed since the last one known to have ended well,
// kept in the record from before each push starts. A push whose answer is
// lost (a dropped connection, a killed command, a full disk) may still have
// been applied, or be applied later; without this the next sync would take
// the sync's own files for changes made in the sandbox.
type Sending struct {
	// Puts may name a path more than once, with each version sent.
	Puts    []Entry  `json:"puts,omitempty"`
	Deletes []string `json:"deletes,omitempty"`
	// Dirs are the empty directories made or removed.
	Dirs []string `json:"dirs,omitempty"`
}

// With is s and what a sync is about to push.
func (s *Sending) With(plan SyncPlan, dirs DirPlan) *Sending {
	out := &Sending{}
	if s != nil {
		out.Puts, out.Deletes, out.Dirs = slices.Clone(s.Puts), slices.Clone(s.Deletes), slices.Clone(s.Dirs)
	}
	type version struct{ path, version string }
	sent := map[version]bool{}
	for _, e := range out.Puts {
		sent[version{e.Path, e.Version()}] = true
	}
	for _, op := range plan.Push {
		if op.Kind != OpPut {
			out.Deletes = append(out.Deletes, op.Path)
		} else if v := (version{op.Path, op.Entry.Version()}); !sent[v] {
			sent[v] = true
			out.Puts = append(out.Puts, op.Entry)
		}
	}
	for _, op := range dirs.PushOps() {
		out.Dirs = append(out.Dirs, op.Path)
	}
	slices.Sort(out.Deletes)
	slices.Sort(out.Dirs)
	out.Deletes, out.Dirs = slices.Compact(out.Deletes), slices.Compact(out.Dirs)
	return out
}

// Landed puts into base what the sandbox holds of s: both sides agreed on it,
// whatever was edited since. What did not arrive, or changed there afterwards,
// keeps its old base. It answers baseDirs, the empty directories both sides
// had, with those of s as the sandbox has them now; remoteDirs is nil when it
// lists none.
func (s *Sending) Landed(base Index, baseDirs []string, remote Index, remoteDirs Dirs) []string {
	if s == nil {
		return baseDirs
	}
	for _, e := range s.Puts {
		if r := remote.get(e.Path); r != nil && r.Version() == e.Version() {
			base[e.Path] = e
		}
	}
	for _, p := range s.Deletes {
		if remote.get(p) == nil {
			delete(base, p)
		}
	}
	if remoteDirs == nil || len(s.Dirs) == 0 {
		return baseDirs
	}
	dirs := Dirs{}
	for _, d := range baseDirs {
		dirs[d] = false
	}
	for _, d := range s.Dirs {
		if _, there := remoteDirs[d]; there {
			dirs[d] = false
		} else {
			delete(dirs, d)
		}
	}
	return dirs.List()
}
