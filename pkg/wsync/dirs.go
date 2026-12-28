package wsync

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"sort"
	"syscall"
)

// Empty directories (ADR-20261218140941 amendment 12). They are no entries:
// a directory has no version to compare and none to conflict over. Each side
// lists the directories that hold no synced file and no synced directory,
// and PlanDirs decides, once the files' plan is known, which to make and
// which to remove.

// TypeDir is a manifest line that names such a directory, sent to a client
// that asks for them. Its Size is 1 when the directory is not empty but
// holds only what the sync skips.
const TypeDir = "dir"

// Dirs are a side's directories that hold nothing synced: false for an
// empty one, true for one that holds what the sync skips (an ignored file).
// The second kind is never made on the other side, only known to exist.
type Dirs map[string]bool

// List is the directories' paths, sorted.
func (d Dirs) List() []string {
	out := make([]string, 0, len(d))
	for p := range d {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// SyncableRemoteDir is SyncableRemoteEntry for a directory.
func SyncableRemoteDir(p string, m *Matcher) bool {
	if m == nil {
		m = &Matcher{}
	}
	return ValidPath(p) && !m.Ignored(p, true)
}

// DirSide is one side of PlanDirs: its directories, its files, and its files
// once the files' plan is applied (SyncPlan.After).
type DirSide struct {
	Dirs         Dirs
	Files, After Index
}

// DirPlan is what a sync does to directories, after its files. Removes go
// before makes, and a directory that is not empty stays.
type DirPlan struct {
	PushMake, PushRemove []string
	PullMake, PullRemove []string
	// Base are the empty directories both sides have afterwards, kept with
	// the files' base.
	Base []string
}

// PushOps are the plan's changes in the sandbox and PullOps the local ones,
// in the order they are made.
func (plan DirPlan) PushOps() []Op { return dirPlanOps(plan.PushRemove, plan.PushMake) }
func (plan DirPlan) PullOps() []Op { return dirPlanOps(plan.PullRemove, plan.PullMake) }

func dirPlanOps(remove, mk []string) []Op {
	var ops []Op
	for _, p := range remove {
		ops = append(ops, Op{Kind: OpRemoveDir, Path: p})
	}
	for _, p := range mk {
		ops = append(ops, Op{Kind: OpMakeDir, Path: p})
	}
	return ops
}

// Tree is the scan's files, with each empty directory as an entry named
// with a trailing slash, for a watch to tell whether anything changed.
func (r ScanResult) Tree() Index {
	idx := NewIndex(r.Entries)
	for p, skips := range r.Dirs {
		if !skips {
			idx[p+"/"] = Entry{Path: p + "/", Type: TypeDir}
		}
	}
	return idx
}

// After is each side's files once the plan is applied.
func (plan SyncPlan) After(local, remote Index) (Index, Index) {
	apply := func(idx Index, ops []Op) Index {
		out := make(Index, len(idx))
		for p, e := range idx {
			out[p] = e
		}
		for _, op := range ops {
			if op.Kind == OpDelete {
				delete(out, op.Path)
			} else {
				out[op.Path] = op.Entry
			}
		}
		return out
	}
	l, r := apply(local, plan.Pull), apply(remote, plan.Push)
	for _, p := range plan.KeepBoth {
		l[ConflictCopy(p)] = remote[p]
	}
	return l, r
}

// PlanDirs compares the directories of both sides with those they agreed on
// after the last sync. One made on one side is made on the other; one gone
// from one side is removed from the other; and one that a delete of its last
// file would remove stays where the other side still has it.
func PlanDirs(base []string, baseFiles Index, local, remote DirSide, direction string) DirPlan {
	canPush, canPull := direction != DirectionPull, direction != DirectionPush
	baseDirs := Dirs{}
	for _, d := range base {
		baseDirs[d] = false
	}
	inBase := above(baseFiles, baseDirs)
	onLocal, onRemote := above(local.Files, local.Dirs), above(remote.Files, remote.Dirs)
	filesLocal, filesRemote := above(local.After, nil), above(remote.After, nil)

	all := Dirs{}
	for _, side := range []Dirs{baseDirs, local.Dirs, remote.Dirs} {
		for d := range side {
			all[d] = false
		}
	}
	var plan DirPlan
	keepLocal, keepRemote := Dirs{}, Dirs{}
	for _, d := range all.List() {
		_, isLocal := local.Dirs[d]
		_, isRemote := remote.Dirs[d]
		gone := inBase[d] && onLocal[d] != onRemote[d]
		switch {
		case gone && canPull && isLocal && !filesLocal[d]:
			if !local.Dirs[d] { // one that holds what the sync skips stays
				plan.PullRemove = append(plan.PullRemove, d)
			}
			isLocal = false
		case gone && canPush && isRemote && !filesRemote[d]:
			if !remote.Dirs[d] {
				plan.PushRemove = append(plan.PushRemove, d)
			}
			isRemote = false
		}
		if isLocal {
			keepLocal[d] = local.Dirs[d]
		}
		if isRemote {
			keepRemote[d] = remote.Dirs[d]
		}
	}
	// What each side has once its files are synced and its removes are made.
	hasLocal, hasRemote := above(local.After, keepLocal), above(remote.After, keepRemote)
	for _, d := range all.List() {
		skipLocal, isLocal := keepLocal[d]
		skipRemote, isRemote := keepRemote[d]
		if canPush && isLocal && !skipLocal && !hasRemote[d] && !beneathFile(remote.After, d) {
			plan.PushMake = append(plan.PushMake, d)
			hasRemote[d] = true
		}
		if canPull && isRemote && !skipRemote && !hasLocal[d] && !beneathFile(local.After, d) {
			plan.PullMake = append(plan.PullMake, d)
			hasLocal[d] = true
		}
		_, agreed := baseDirs[d]
		if (hasLocal[d] && hasRemote[d]) || (agreed && (hasLocal[d] || hasRemote[d])) {
			plan.Base = append(plan.Base, d)
		}
	}
	return plan
}

// above is every directory a side has: its files' parents, and dirs with
// theirs.
func above(files Index, dirs Dirs) map[string]bool {
	out := map[string]bool{}
	add := func(p string) {
		for ; p != "." && p != "/" && !out[p]; p = path.Dir(p) {
			out[p] = true
		}
	}
	for p := range files {
		add(path.Dir(p))
	}
	for d := range dirs {
		add(d)
	}
	return out
}

// beneathFile reports whether a file or link is at d or above it.
func beneathFile(files Index, d string) bool {
	for ; d != "." && d != "/"; d = path.Dir(d) {
		if _, ok := files[d]; ok {
			return true
		}
	}
	return false
}

// ApplyDirs removes, then makes, directories under dir inside root. It
// passes through no symlink. A directory to remove that is not empty stays,
// and one to make whose place is taken is skipped: a later sync compares
// what is there then. mkdirAll nil uses root.MkdirAll.
func ApplyDirs(root *os.Root, dir string, remove, mk []string, mkdirAll func(*os.Root, string) error) error {
	if mkdirAll == nil {
		mkdirAll = func(root *os.Root, name string) error { return root.MkdirAll(name, 0o755) }
	}
	for _, d := range append(append([]string(nil), remove...), mk...) {
		if !ValidPath(d) {
			return applyErr(ApplyCodeInvalid, "%q is not a directory inside the sync root", d)
		}
	}
	for i := len(remove) - 1; i >= 0; i-- { // the deepest first
		target := path.Join(dir, remove[i])
		if refuseLinks(root, target) != nil {
			continue
		}
		if root.Remove(target) == nil {
			pruneEmptyParents(root, dir, path.Dir(target))
		}
	}
	for _, d := range mk {
		target := path.Join(dir, d)
		if refuseLinks(root, target) != nil {
			continue
		}
		err := mkdirAll(root, target)
		if errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return applyErr(ApplyCodeFilesystem, "make %s: %v", d, err)
		}
	}
	return nil
}
