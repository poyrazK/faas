package wsync

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// applyPull applies what a pull from there would to here.
func applyPull(t *testing.T, here, there string, base Index) (ApplyResult, error) {
	t.Helper()
	local, remote := scanDir(t, here), scanDir(t, there)
	plan := PlanSync(base, local, remote, DirectionBoth, OnConflictFail)
	if len(plan.Conflicts) > 0 || len(plan.Push) > 0 {
		t.Fatalf("plan %+v", plan)
	}
	return applyOps(t, here, there, plan.Pull)
}

func applyOps(t *testing.T, here, there string, ops []Op) (ApplyResult, error) {
	t.Helper()
	var puts, deletes []Op
	for _, op := range ops {
		if op.Kind == OpDelete {
			deletes = append(deletes, op)
		} else {
			puts = append(puts, op)
		}
	}
	var stream bytes.Buffer
	if err := WriteStream(&stream, openRoot(t, there), puts, false); err != nil {
		t.Fatal(err)
	}
	return Apply(context.Background(), openRoot(t, here), ".", &stream, ApplyOptions{StagingDir: StagingPrefix + "x", MaxEntries: 10, MaxBytes: 1 << 20, Deletes: deletes})
}

func scanDir(t *testing.T, dir string) Index {
	t.Helper()
	res, err := Scan(context.Background(), openRoot(t, dir), ".", ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return NewIndex(res.Entries)
}

// TestApplyRenamesToAnAlias: a rename that only changes letter case, or how
// an accent is written, is a delete and a put of one file where the
// filesystem does not tell the names apart.
func TestApplyRenamesToAnAlias(t *testing.T) {
	for _, names := range [][2]string{{"Foo.txt", "foo.txt"}, {"Src/a", "src/a"}, {"caf\u00e9", "cafe\u0301"}} {
		t.Run(names[0], func(t *testing.T) {
			here, there := t.TempDir(), t.TempDir()
			putFiles(t, here, map[string]string{names[0]: "one"})
			base := scanDir(t, here)
			putFiles(t, there, map[string]string{names[1]: "two"})
			res, err := applyPull(t, here, there, base)
			if err != nil || !res.Applied {
				t.Fatalf("%+v, %v", res, err)
			}
			if got := scanDir(t, here); len(got) != 1 || got[names[1]].Hash != hashBytes([]byte("two")) {
				t.Errorf("here %v", got)
			}
		})
	}
}

// TestApplyNamesAnAlias: two files one filesystem cannot hold apart are named
// in an error, not reported as a conflict no policy resolves.
func TestApplyNamesAnAlias(t *testing.T) {
	here, there := t.TempDir(), t.TempDir()
	putFiles(t, here, map[string]string{"README": "one"})
	base := scanDir(t, here)
	putFiles(t, there, map[string]string{"README": "one"})
	if _, err := os.Lstat(filepath.Join(there, "readme")); err == nil {
		// This filesystem cannot make both, so the plan is written by hand.
		var stream bytes.Buffer
		putFiles(t, there, map[string]string{"x/readme": "two"})
		entry := scanDir(t, there)["x/readme"]
		entry.Path = "readme"
		if err := WriteStream(&stream, openRoot(t, filepath.Join(there, "x")), []Op{{Kind: OpPut, Path: "readme", Base: Absent, Entry: entry}}, false); err != nil {
			t.Fatal(err)
		}
		res, err := Apply(context.Background(), openRoot(t, here), ".", &stream, ApplyOptions{StagingDir: StagingPrefix + "x", MaxEntries: 10, MaxBytes: 1 << 20})
		var refused *ApplyError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), "README and readme") {
			t.Fatalf("%+v, %v", res, err)
		}
		if got := scanDir(t, here); got["README"] != base["README"] {
			t.Error("README changed")
		}
		return
	}
	putFiles(t, there, map[string]string{"readme": "two"})
	if res, err := applyPull(t, here, there, base); err != nil || !res.Applied {
		t.Fatalf("%+v, %v", res, err)
	}
}

// TestScanSkipsWhatItCannotCarry: both kinds are named, and the matcher makes
// the other side skip an unreadable path too.
func TestScanSkipsWhatItCannotCarry(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a user whose permissions count")
	}
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"a": "", "secret [1] ": "", "locked/b": "", "line\nbreak": "", "x/y": ""})
	for name, mode := range map[string]os.FileMode{"secret [1] ": 0, "locked": 0} {
		full := filepath.Join(dir, name)
		if err := os.Chmod(full, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(full, 0o700) })
	}
	root := openRoot(t, dir)
	if _, err := Scan(context.Background(), root, ".", ScanOptions{}); err == nil {
		t.Error("without SkipUnreadable the scan must fail")
	}
	res, err := Scan(context.Background(), root, ".", ScanOptions{SkipUnreadable: true, Dirs: true})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range res.Entries {
		got = append(got, e.Path)
	}
	for _, s := range res.Skipped {
		got = append(got, s.Path+": "+s.Reason)
	}
	slices.Sort(got)
	if want := []string{"a", "line\nbreak: " + SkippedName, "locked: " + SkippedUnreadable, "secret [1] : " + SkippedUnreadable, "x/y"}; !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if len(res.Dirs) != 0 {
		t.Errorf("empty directories %v", res.Dirs)
	}
	sent, err := NewMatcher(res.Matcher.Patterns())
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"locked/b": true, "secret [1] ": true, "secret 1 ": false, "a": false} {
		if sent.Ignored(p, false) != want {
			t.Errorf("the other side skips %q: %v, want %v", p, !want, want)
		}
	}
}

func TestMovedBase(t *testing.T) {
	index := func(files ...string) Index {
		out := Index{}
		for _, f := range files {
			name, data, _ := strings.Cut(f, "=")
			out[name] = Entry{Path: name, Type: TypeFile, Hash: HashLink(data)}
		}
		return out
	}
	base := index("a=1", "b=1", "c=1")
	got, ok := MovedBase(base, index("a=1", "b=1", "d=1"), false)
	if _, gone := got["c"]; !ok || len(got) != 2 || gone {
		t.Errorf("moved: %v %v; a file missing here must have no base", got, ok)
	}
	if _, ok := MovedBase(base, index("a=1", "b=2", "c=2"), false); ok {
		t.Error("another tree under the same ID was taken for the moved one")
	}
	if got, ok := MovedBase(base, index("a=1", "b=2", "c=2"), true); !ok || len(got) != 3 {
		t.Errorf("edited after the move: %v %v", got, ok)
	}
	if _, ok := MovedBase(Index{}, index("a=1"), true); ok {
		t.Error("an empty record says nothing")
	}
}

// TestApplyRenamesADirectoryWithSkippedFiles: a directory renamed only in
// letter case takes its new name although an ignored file keeps it, or the
// next sync would rename it back.
func TestApplyRenamesADirectoryWithSkippedFiles(t *testing.T) {
	here, there := t.TempDir(), t.TempDir()
	putFiles(t, here, map[string]string{"Docs/Sub/a": "one", "Docs/Sub/b": "two", "Docs/c": "three"})
	base := scanDir(t, here)
	putFiles(t, there, map[string]string{"docs/sub/a": "one", "docs/sub/new": "two", "docs/c": "three"})
	putFiles(t, here, map[string]string{"Docs/Sub/.DS_Store": ""})
	skip, err := NewMatcher([]string{".DS_Store"})
	if err != nil {
		t.Fatal(err)
	}
	scan := func(dir string) Index {
		res, err := Scan(context.Background(), openRoot(t, dir), ".", ScanOptions{Matcher: skip})
		if err != nil {
			t.Fatal(err)
		}
		return NewIndex(res.Entries)
	}
	plan := PlanSync(base, scan(here), scan(there), DirectionBoth, OnConflictFail)
	if res, err := applyOps(t, here, there, plan.Pull); err != nil || !res.Applied {
		t.Fatalf("%+v, %v", res, err)
	}
	if next := PlanSync(scan(there), scan(here), scan(there), DirectionBoth, OnConflictFail); len(next.Push)+len(next.Pull) > 0 {
		t.Fatalf("the next sync pushes %+v and pulls %+v", next.Push, next.Pull)
	}
}

// TestApplyRenamesBesideAHardLink: the other name of the same file is not the
// one that is renamed.
func TestApplyRenamesBesideAHardLink(t *testing.T) {
	for _, names := range [][3]string{{"Foo.txt", "foo.txt", "\u00e9"}, {"Foo.txt", "foo.txt", "zed"}, {"\u00c9t\u00e9", "\u00e9t\u00e9", "\u00fc"}} {
		here, there := t.TempDir(), t.TempDir()
		putFiles(t, here, map[string]string{names[0]: "one"})
		if err := os.Link(filepath.Join(here, names[0]), filepath.Join(here, names[2])); err != nil {
			t.Skip(err)
		}
		base := scanDir(t, here)
		putFiles(t, there, map[string]string{names[1]: "two", names[2]: "one"})
		if res, err := applyPull(t, here, there, base); err != nil || !res.Applied {
			t.Fatalf("%q: %+v, %v", names, res, err)
		}
	}
}

// TestScanRules: Rules keep a path that only could not be read, so a watch
// sees it change.
func TestScanRules(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"a": "", "b": "", "sub/c": ""})
	for p, mode := range map[string]os.FileMode{"a": 0, "sub": 0o444} {
		p = filepath.Join(dir, p)
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(p, 0o755) }()
	}
	if _, err := os.ReadFile(filepath.Join(dir, "a")); err == nil {
		t.Skip("this user reads every file")
	}
	res, err := Scan(context.Background(), openRoot(t, dir), ".", ScanOptions{SkipUnreadable: true})
	if err != nil || len(res.Entries) != 1 || len(res.Skipped) == 0 {
		t.Fatalf("%+v, %v", res, err)
	}
	if !res.Matcher.Ignored("a", false) || res.Rules.Ignored("a", false) {
		t.Errorf("Matcher %q, Rules %q", res.Matcher.Patterns(), res.Rules.Patterns())
	}
}
