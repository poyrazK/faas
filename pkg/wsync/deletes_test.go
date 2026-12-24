package wsync

// adr: 20261218140941 — bulk deletes are held unless allowed.

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func hashOf(c byte) string { return strings.Repeat(string(c), 64) }

func manyEntries(prefix string, n int) []Entry {
	out := make([]Entry, 0, n)
	for i := range n {
		out = append(out, Entry{Path: fmt.Sprintf("%s%03d", prefix, i), Type: TypeFile, Mode: 0o644, Hash: fmt.Sprintf("%064x", i+1)})
	}
	return out
}

func TestBulkDeletesLimits(t *testing.T) {
	for _, tc := range []struct {
		name          string
		total, delete int
		want          bool
	}{
		{"a small tree may lose most files", 12, 9, false},
		{"ten of a small tree", 12, 10, true},
		{"exactly a quarter", 40, 10, false},
		{"over a quarter", 40, 11, true},
		{"fifty of many", 1000, 50, false},
		{"fifty-one of many", 1000, 51, true},
		{"an emptied tree", 60, 60, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			all := manyEntries("f", tc.total)
			base, left := NewIndex(all), NewIndex(all[tc.delete:])
			for _, side := range []string{DirectionPush, DirectionPull} {
				local, remote := left, base
				if side == DirectionPull {
					local, remote = base, left
				}
				got := PlanSync(base, local, remote, DirectionBoth, OnConflictFail).BulkDeletes(base)
				if (len(got) == 1) != tc.want {
					t.Fatalf("%s: %+v, want over the limit %v", side, got, tc.want)
				}
				if tc.want && (got[0].Side != side || got[0].Lost != tc.delete || got[0].Of != tc.total || len(got[0].Paths) != tc.delete) {
					t.Fatalf("%s: %+v", side, got[0])
				}
			}
		})
	}
}

func TestBulkDeletesIgnoreMoves(t *testing.T) {
	base, moved := NewIndex(manyEntries("old/", 100)), NewIndex(manyEntries("new/", 100))
	if got := PlanSync(base, moved, base, DirectionBoth, OnConflictFail).BulkDeletes(base); got != nil {
		t.Fatalf("a renamed directory loses nothing: %+v", got)
	}
}

func TestHoldDeletesKeepsTheRestAndPlansThemAgain(t *testing.T) {
	all := append(manyEntries("dir/", 60), Entry{Path: "file", Type: TypeFile, Hash: hashOf('a')}, Entry{Path: "edit", Type: TypeFile, Hash: hashOf('b')})
	base := NewIndex(all)
	// Here: dir became a file, file became a directory, edit changed.
	local := NewIndex([]Entry{{Path: "dir", Type: TypeFile, Hash: hashOf('c')}, {Path: "file/in", Type: TypeFile, Hash: hashOf('d')},
		{Path: "edit", Type: TypeFile, Hash: hashOf('e')}})
	plan := PlanSync(base, local, base, DirectionBoth, OnConflictFail)
	held := plan.BulkDeletes(base)
	if len(held) != 1 || len(held[0].Paths) != 61 {
		t.Fatalf("held = %+v", held)
	}
	rest := plan.HoldDeletes(held)
	if len(rest.Push) != 1 || rest.Push[0].Path != "edit" {
		t.Fatalf("only the edit syncs: %+v", rest.Push)
	}
	next := rest.NextBase(base, local, base)
	remote := NewIndex(all)
	remote["edit"] = local["edit"]
	again := PlanSync(next, local, remote, DirectionBoth, OnConflictFail)
	if !reflect.DeepEqual(again.BulkDeletes(next), held) || len(again.Conflicts) != 0 {
		t.Fatalf("the held deletes are planned again: %+v", again)
	}
}
