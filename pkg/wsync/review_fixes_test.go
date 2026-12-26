package wsync

// adr: 20261218140941 — second review round: a pull's puts and deletes
// apply together (a directory and a file trade names on the pulling side
// too), a pulled link cannot climb out through another link, only the
// guest's own sync state is left out of archives, and a nested ignore file
// in a directory whose name holds glob characters still applies.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pullApply writes the remote entries at puts as a stream, as the sandbox
// answers a fetch, and applies it to localDir with deletes alongside.
func pullApply(t *testing.T, localDir, remoteDir string, puts []string, deletes []Op, expect map[string]string) (ApplyResult, error) {
	t.Helper()
	lroot, rroot := openRoot(t, localDir), openRoot(t, remoteDir)
	remote := scan(t, rroot, nil, nil)
	var ops []Op
	for _, p := range puts {
		ops = append(ops, Op{Kind: OpPut, Path: p, Entry: remote[p]})
	}
	var buf bytes.Buffer
	if err := WriteStream(&buf, rroot, ops, true); err != nil {
		t.Fatal(err)
	}
	return Apply(context.Background(), lroot, ".", &buf, ApplyOptions{StagingDir: StagingPrefix + "t", MaxEntries: len(puts) + len(deletes),
		MaxBytes: 1 << 20, Expect: expect, Deletes: deletes, ConfineLinks: true})
}

func TestApplyDeletesOptionLetsAPullTradeNames(t *testing.T) {
	// The sandbox replaced the directory a (holding a/b) with a file a.
	localDir, remoteDir := t.TempDir(), t.TempDir()
	writeTree(t, localDir, map[string]string{"a/b": "b"})
	writeTree(t, remoteDir, map[string]string{"a": "now a file"})
	eb := scan(t, openRoot(t, localDir), nil, nil)["a/b"]
	b := eb.Version()
	res, err := pullApply(t, localDir, remoteDir, []string{"a"}, []Op{{Kind: OpDelete, Path: "a/b", Base: b}},
		map[string]string{"a": Absent, "a/b": b})
	if err != nil || !res.Applied || res.Written != 1 || res.Deleted != 1 {
		t.Fatalf("directory to file = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(localDir, "a")); string(got) != "now a file" {
		t.Fatalf("a = %q", got)
	}

	// And back: the file a becomes the directory a holding a/e.
	remoteDir = t.TempDir()
	writeTree(t, remoteDir, map[string]string{"a/e": "e"})
	ea := scan(t, openRoot(t, localDir), nil, nil)["a"]
	a := ea.Version()
	res, err = pullApply(t, localDir, remoteDir, []string{"a/e"}, []Op{{Kind: OpDelete, Path: "a", Base: a}},
		map[string]string{"a/e": Absent, "a": a})
	if err != nil || !res.Applied || res.Written != 1 || res.Deleted != 1 {
		t.Fatalf("file to directory = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(localDir, "a", "e")); string(got) != "e" {
		t.Fatalf("a/e = %q", got)
	}
}

func TestApplyDeletesOptionChecksBases(t *testing.T) {
	localDir, remoteDir := t.TempDir(), t.TempDir()
	writeTree(t, localDir, map[string]string{"gone": "edited locally"})
	writeTree(t, remoteDir, map[string]string{"new": "n"})
	stale := e("gone", strings.Repeat("a", 64))
	res, err := pullApply(t, localDir, remoteDir, []string{"new"}, []Op{{Kind: OpDelete, Path: "gone", Base: stale.Version()}},
		map[string]string{"new": Absent})
	if err != nil || res.Applied || len(res.Conflicts) != 1 || res.Conflicts[0].Path != "gone" {
		t.Fatalf("stale delete = %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a conflict still wrote new: %v", err)
	}
	if _, err := pullApply(t, localDir, remoteDir, []string{"new"}, []Op{{Kind: OpDelete, Path: "new"}}, nil); err == nil {
		t.Fatal("a path both put and deleted was taken")
	}
}

func TestConfineLinksRefusesClimbingThroughALink(t *testing.T) {
	cases := []struct {
		name    string
		links   map[string]string // in the stream
		tree    map[string]string // links the local tree holds already
		refused bool
	}{
		{name: "chained in the stream", links: map[string]string{"a/b/l1": "../..", "l2": "a/b/l1/../.."}, refused: true},
		{name: "climb after a plain name", links: map[string]string{"a/b/l1": "../..", "l2": "a/b/l1/c/../../.."}, refused: true},
		{name: "through a link the tree holds", tree: map[string]string{"a/b/l1": "../.."}, links: map[string]string{"l2": "a/b/l1/.."}, refused: true},
		{name: "through a link without climbing", links: map[string]string{"a/b/l1": "../..", "l3": "a/b/l1/x"}},
		{name: "a plain climb", links: map[string]string{"a/b/up": "../c"}},
		{name: "a link to a link", links: map[string]string{"a/b/l1": "../..", "l4": "a/b/l1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			localDir, remoteDir := t.TempDir(), t.TempDir()
			for p, target := range c.tree {
				mkLink(t, localDir, p, target)
			}
			var puts []string
			expect := map[string]string{}
			for p, target := range c.links {
				mkLink(t, remoteDir, p, target)
				puts = append(puts, p)
				expect[p] = Absent
			}
			res, err := pullApply(t, localDir, remoteDir, puts, nil, expect)
			var ae *ApplyError
			switch {
			case c.refused && (!errors.As(err, &ae) || ae.Code != ApplyCodeOutside):
				t.Fatalf("apply = %+v, %v; want refused as outside", res, err)
			case !c.refused && (err != nil || !res.Applied):
				t.Fatalf("apply = %+v, %v; want applied", res, err)
			}
		})
	}
}

func mkLink(t *testing.T, dir, p, target string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, full); err != nil {
		t.Fatal(err)
	}
}

func TestIsSyncState(t *testing.T) {
	for name, want := range map[string]bool{
		ChunkStoreDir: true,
		StagingPrefix + "0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e":              true,
		"src/app/" + StagingPrefix + "0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e": true,
		"src/" + ChunkStoreDir:                                 false, // the store lives at the workspace root only
		StagingPrefix + "notes":                                false,
		"src/" + StagingPrefix + "old":                         false,
		StagingPrefix + "0B0E5BD2-6A43-4A43-9C5E-7F3B5A9D1C2E": false,
		StagingPrefix + "0b0e5bd2x6a43-4a43-9c5e-7f3b5a9d1c2e": false,
		"src": false,
		FolderStageName(time.Unix(1766750000, 0), "0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e"):          true,
		"src/" + FolderStageName(time.Unix(1766750000, 0), "0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e"): false, // unpacked at the workspace root only
		".gregale-folder-notes":                                  false,
		".gregale-folder-x-0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e": false,
	} {
		if got := IsSyncState(name); got != want {
			t.Errorf("IsSyncState(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestNestedIgnoreFileInAGlobNamedDirectory(t *testing.T) {
	cases := []struct {
		dir, data, path string
		isDir, ignored  bool
	}{
		{dir: "app/[slug]", data: "generated/\n", path: "app/[slug]/generated", isDir: true, ignored: true},
		{dir: "app/[slug]", data: "generated/\n", path: "app/s/generated", isDir: true, ignored: false},
		{dir: "app/[slug]", data: "/x*\n", path: "app/[slug]/xy", ignored: true},
		{dir: "notes[", data: "tmp\n", path: "notes[/deep/tmp", ignored: true},
		{dir: `a*b?\c`, data: "out\n", path: `a*b?\c/out`, ignored: true},
		{dir: `a*b?\c`, data: "out\n", path: `aXbY\c/out`, ignored: false},
	}
	for _, c := range cases {
		lines, err := ParseIgnoreFile(c.dir, []byte(c.data))
		if err != nil {
			t.Fatalf("%s: %v", c.dir, err)
		}
		m, err := NewMatcher(lines)
		if err != nil {
			t.Fatalf("%s: rebased %q: %v", c.dir, lines, err)
		}
		if got := m.Ignored(c.path, c.isDir); got != c.ignored {
			t.Errorf("%s %q: Ignored(%q) = %v, want %v", c.dir, lines, c.path, got, c.ignored)
		}
	}
}

func TestScanReadsAnIgnoreFileInAGlobNamedDirectory(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"notes[/.gitignore": "tmp\n", "notes[/tmp": "t", "notes[/keep": "k"})
	idx := scan(t, openRoot(t, dir), nil, nil)
	if _, ok := idx["notes[/tmp"]; ok {
		t.Fatal("notes[/tmp was synced against its directory's .gitignore")
	}
	if _, ok := idx["notes[/keep"]; !ok {
		t.Fatalf("notes[/keep missing from %v", idx)
	}
}

// TestApplyReplacesDirectoryHoldingEmptySubdirectories: a file replacing a
// directory whose files the stream deletes converges even when empty
// subdirectories (or nothing at all) are left, forced or not.
func TestApplyReplacesDirectoryHoldingEmptySubdirectories(t *testing.T) {
	for _, force := range []bool{false, true} {
		localDir, remoteDir := t.TempDir(), t.TempDir()
		writeTree(t, localDir, map[string]string{"foo/a": "a"})
		if err := os.MkdirAll(filepath.Join(localDir, "foo", "cache", "deeper"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(localDir, "bare"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeTree(t, remoteDir, map[string]string{"foo": "now a file", "bare": "was an empty directory"})
		ea := scan(t, openRoot(t, localDir), nil, nil)["foo/a"]
		a := ea.Version()
		expect := map[string]string{"foo": Absent, "bare": Absent, "foo/a": a}
		if force {
			expect = nil
		}
		res, err := pullApply(t, localDir, remoteDir, []string{"bare", "foo"}, []Op{{Kind: OpDelete, Path: "foo/a", Base: a}}, expect)
		if err != nil || !res.Applied || res.Written != 2 {
			t.Fatalf("force=%v: apply = %+v, %v", force, res, err)
		}
		for p, want := range map[string]string{"foo": "now a file", "bare": "was an empty directory"} {
			if got, _ := os.ReadFile(filepath.Join(localDir, p)); string(got) != want {
				t.Fatalf("force=%v: %s = %q", force, p, got)
			}
		}
	}
}

// TestApplyForcedPutOntoDirectoryWithFilesIsRefusedUpFront: nothing commits.
func TestApplyForcedPutOntoDirectoryWithFilesIsRefusedUpFront(t *testing.T) {
	localDir, remoteDir := t.TempDir(), t.TempDir()
	writeTree(t, localDir, map[string]string{"foo/a": "a", "other": "o"})
	writeTree(t, remoteDir, map[string]string{"foo": "file", "other": "changed"})
	_, err := pullApply(t, localDir, remoteDir, []string{"foo", "other"}, nil, nil)
	var ae *ApplyError
	if !errors.As(err, &ae) || ae.Code != ApplyCodeIsADir {
		t.Fatalf("apply = %v, want is_a_directory", err)
	}
	if got, _ := os.ReadFile(filepath.Join(localDir, "other")); string(got) != "o" {
		t.Fatalf("other = %q: the refused apply committed part of the stream", got)
	}
}

// TestPlanSyncKeepBothResumesAfterAStoppedPush: a keep-both sync pulled the
// sandbox's version to the copy, then its push stopped; running keep-both
// again pushes the path and the copy instead of reporting a conflict.
func TestPlanSyncKeepBothResumesAfterAStoppedPush(t *testing.T) {
	base := Index{"foo": e("foo", strings.Repeat("0", 64))}
	remoteFoo := e("foo", strings.Repeat("2", 64))
	copyEntry := remoteFoo
	copyEntry.Path = ConflictCopy("foo")
	local := Index{"foo": e("foo", strings.Repeat("1", 64)), copyEntry.Path: copyEntry}
	remote := Index{"foo": remoteFoo}
	plan := PlanSync(base, local, remote, DirectionBoth, OnConflictKeepBoth)
	if len(plan.Conflicts) != 0 || len(plan.Pull) != 0 || len(plan.KeepBoth) != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	pushed := map[string]bool{}
	for _, op := range plan.Push {
		pushed[op.Path] = op.Kind == OpPut
	}
	if len(plan.Push) != 2 || !pushed["foo"] || !pushed[copyEntry.Path] {
		t.Fatalf("push = %+v", plan.Push)
	}
	// A copy that differs from the sandbox's version is still a conflict.
	other := copyEntry
	other.Hash = strings.Repeat("3", 64)
	local[copyEntry.Path] = other
	if plan := PlanSync(base, local, remote, DirectionBoth, OnConflictKeepBoth); len(plan.Conflicts) != 1 {
		t.Fatalf("a different copy: plan = %+v", plan)
	}
}

// TestScanTakesDeepNestedIgnoreFiles: a .gitignore deep in the tree
// rebases to a line longer than MaxPatternBytes, which is fine; a list too
// large to send is refused with a scan-limit error naming the cause.
func TestScanTakesDeepNestedIgnoreFiles(t *testing.T) {
	dir := t.TempDir()
	// Each '[' is escaped when the pattern is rebased, so this 603-byte
	// directory rebases to a line over MaxPatternBytes.
	seg := strings.Repeat("[", 200)
	deep := seg + "/" + seg + "/" + seg
	writeTree(t, dir, map[string]string{deep + "/.gitignore": "*.tmp\n", deep + "/x.tmp": "t", deep + "/keep": "k"})
	idx := scan(t, openRoot(t, dir), nil, nil)
	if _, ok := idx[deep+"/x.tmp"]; ok {
		t.Fatal("the deep .gitignore was not applied")
	}
	if _, ok := idx[deep+"/keep"]; !ok {
		t.Fatal("the deep tree lost keep")
	}

	big := t.TempDir()
	var lines strings.Builder
	for i := range 600 {
		fmt.Fprintf(&lines, "%s%d\n", strings.Repeat("p", 1000), i)
	}
	writeTree(t, big, map[string]string{"sub/.gitignore": lines.String()}) // the root file is the caller's to read
	_, err := Scan(context.Background(), openRoot(t, big), ".", ScanOptions{ReadIgnoreFiles: true, Limits: ScanLimits{MaxEntries: 100}})
	if !errors.Is(err, ErrScanLimit) {
		t.Fatalf("scan = %v, want a scan limit", err)
	}
}
