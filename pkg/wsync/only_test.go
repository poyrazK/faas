package wsync

import (
	"reflect"
	"testing"
)

func TestSelection(t *testing.T) {
	file := func(p, hash string) Entry { return Entry{Path: p, Type: TypeFile, Mode: 0o644, Size: 1, Hash: hash} }
	base := NewIndex([]Entry{file("dir/a", "1"), file("dir/b", "1"), file("dirt", "1"), file("gone", "1"), file("same", "1")})
	local := NewIndex([]Entry{file("dir/a", "1"), file("dir/b", "L"), file("dirt", "L"), file("gone", "1"), file("same", "1")})
	remote := NewIndex([]Entry{file("dir/a", "R"), file("dir/b", "R"), file("dirt", "R"), file("same", "1"), file("new", "R")})

	s := Selection{{Path: "dir"}}
	l, r, left := s.Narrow(base, local, remote)
	if want := []string{"dirt", "gone", "new"}; !reflect.DeepEqual(left.Paths, want) || left.Agreed != 2 {
		t.Fatalf("left out %+v, want %v", left, want)
	}
	plan := PlanSync(base, l, r, DirectionBoth, OnConflictFail)
	if len(plan.Pull) != 1 || plan.Pull[0].Path != "dir/a" || len(plan.Push) != 0 || len(plan.Conflicts) != 1 || plan.Conflicts[0].Path != "dir/b" {
		t.Fatalf("plan %+v", plan)
	}
	// What was left out is still a change, or a conflict, to the next sync.
	plan = PlanSync(base, l, r, DirectionBoth, OnConflictRemote)
	next := PlanSync(plan.NextBase(base, l, r), mustApply(local, plan.Pull), remote, DirectionBoth, OnConflictFail)
	if len(next.Conflicts) != 1 || next.Conflicts[0].Path != "dirt" || len(next.Pull) != 2 || len(next.Push) != 0 {
		t.Fatalf("next %+v", next)
	}

	if l, r, left := Selection(nil).Narrow(base, local, remote); left.Paths != nil || len(l) != len(local) || len(r) != len(remote) {
		t.Fatal("no selection must pick everything")
	}
	if !(Selection{{Path: "x"}}).Has("x" + ConflictCopySuffix) {
		t.Fatal("a picked path's keep-both copy is not picked")
	}
	reviewed := Selection{{Path: "same", Version: base.get("same").Version()}, {Path: "dir/a", Version: base.get("dir/a").Version()}, {Path: "gone", Version: Absent}, {Path: "dirt"}}
	if got := reviewed.ChangedSince(remote); !reflect.DeepEqual(got, []string{"dir/a"}) {
		t.Fatalf("changed since %v", got)
	}
}

func mustApply(idx Index, ops []Op) Index {
	out, _ := SyncPlan{Pull: ops}.After(idx, idx)
	return out
}
