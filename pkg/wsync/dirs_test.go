package wsync

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// adr: 20261218140941 amendment 12 — empty directories.

// dirTree is a real directory with the scans and applies of one side.
type dirTree struct {
	t    *testing.T
	path string
	root *os.Root
}

func newDirTree(t *testing.T) dirTree {
	dir := t.TempDir()
	return dirTree{t, dir, openRoot(t, dir)}
}

func (d dirTree) mkdir(names ...string) {
	d.t.Helper()
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(d.path, n), 0o755); err != nil {
			d.t.Fatal(err)
		}
	}
}

func (d dirTree) write(name, content string) {
	d.t.Helper()
	d.mkdir(filepath.Dir(name))
	if err := os.WriteFile(filepath.Join(d.path, name), []byte(content), 0o600); err != nil {
		d.t.Fatal(err)
	}
}

func (d dirTree) remove(name string) {
	d.t.Helper()
	if err := os.RemoveAll(filepath.Join(d.path, name)); err != nil {
		d.t.Fatal(err)
	}
}

func (d dirTree) scan() (Index, Dirs) {
	d.t.Helper()
	m, err := NewMatcher([]string{"*.log"})
	if err != nil {
		d.t.Fatal(err)
	}
	res, err := Scan(context.Background(), d.root, ".", ScanOptions{Matcher: m, Dirs: true})
	if err != nil {
		d.t.Fatal(err)
	}
	return NewIndex(res.Entries), res.Dirs
}

func (d dirTree) apply(from dirTree, ops []Op) {
	d.t.Helper()
	var buf bytes.Buffer
	if err := WriteStream(&buf, from.root, ops, false); err != nil {
		d.t.Fatal(err)
	}
	res, err := Apply(context.Background(), d.root, ".", &buf, ApplyOptions{StagingDir: StagingPrefix + "t", MaxEntries: 1000, MaxBytes: 1 << 20})
	if err != nil || !res.Applied {
		d.t.Fatalf("apply %v: %+v %v", ops, res, err)
	}
}

type dirPair struct {
	local, remote dirTree
	base          Index
	baseDirs      []string
}

// sync runs one two-way sync of real trees and answers how many changes it made.
func (p *dirPair) sync() int {
	p.local.t.Helper()
	l, ld := p.local.scan()
	r, rd := p.remote.scan()
	plan := PlanSync(p.base, l, r, DirectionBoth, OnConflictLocal)
	la, ra := plan.After(l, r)
	dirs := PlanDirs(p.baseDirs, p.base, DirSide{ld, l, la}, DirSide{rd, r, ra}, DirectionBoth)
	pull, push := append(plan.Pull, dirs.PullOps()...), append(plan.Push, dirs.PushOps()...)
	p.local.apply(p.remote, pull)
	p.remote.apply(p.local, push)
	p.base, p.baseDirs = plan.NextBase(p.base, l, r), dirs.Base
	return len(pull) + len(push)
}

func TestScanListsDirectoriesThatHoldNothingSynced(t *testing.T) {
	d := newDirTree(t)
	d.mkdir("empty", "a/b/c", "logs")
	d.write("src/x.txt", "x")
	d.write("logs/today.log", "l")
	d.write("src/out/y.log", "l")
	if _, got := d.scan(); !reflect.DeepEqual(got, Dirs{"empty": false, "a/b/c": false, "logs": true, "src/out": true}) {
		t.Errorf("dirs = %v", got)
	}
	res, err := Scan(context.Background(), d.root, ".", ScanOptions{})
	if err != nil || res.Dirs != nil {
		t.Errorf("a scan not asked for directories lists %v (%v)", res.Dirs, err)
	}
	if _, err := Scan(context.Background(), d.root, ".", ScanOptions{Dirs: true, Limits: ScanLimits{MaxEntries: 4}}); err == nil {
		t.Error("directories do not count toward the limit")
	}
}

func TestSyncEmptyDirectories(t *testing.T) {
	p := &dirPair{local: newDirTree(t), remote: newDirTree(t)}
	has := func(tree dirTree, want bool, names ...string) {
		t.Helper()
		for _, n := range names {
			if _, err := os.Lstat(filepath.Join(tree.path, n)); (err == nil) != want {
				t.Errorf("%s exists: %t, want %t", n, err == nil, want)
			}
		}
	}
	settled := func() {
		t.Helper()
		if n := p.sync(); n != 0 {
			t.Errorf("a second sync made %d changes", n)
		}
	}
	p.local.mkdir("mine/deep")
	p.remote.mkdir("theirs")
	p.remote.write("logs/x.log", "ignored")
	p.local.write("pkg/a.txt", "a")
	p.sync()
	has(p.remote, true, "mine/deep", "pkg/a.txt")
	has(p.local, true, "theirs")
	has(p.local, false, "logs")
	settled()

	// The last file of a directory goes; the directory stays on both sides.
	p.local.remove("pkg/a.txt")
	p.sync()
	has(p.remote, true, "pkg")
	settled()

	// Removed on either side: gone from the other, unless something is in it.
	p.local.remove("mine")
	p.remote.remove("theirs")
	p.remote.write("pkg/run.log", "ignored")
	p.local.remove("pkg")
	p.sync()
	has(p.remote, false, "mine")
	has(p.local, false, "theirs")
	has(p.remote, true, "pkg/run.log")
	settled()
	has(p.local, false, "pkg")

	// A file and an empty directory trade places.
	p.local.write("x", "file")
	p.local.mkdir("y")
	p.sync()
	p.local.remove("x")
	p.local.mkdir("x")
	p.local.remove("y")
	p.local.write("y", "file")
	p.sync()
	settled()
	if info, err := os.Stat(filepath.Join(p.remote.path, "x")); err != nil || !info.IsDir() {
		t.Errorf("x: %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(p.remote.path, "y")); err != nil || info.IsDir() {
		t.Errorf("y: %v %v", info, err)
	}
}

// TestSyncDirectoriesConverges: after random changes on both sides, one
// sync leaves the trees equal (what the sync skips aside) and the next one
// finds nothing to do.
func TestSyncDirectoriesConverges(t *testing.T) {
	names := []string{"a", "a/b", "a/b/c", "d", "d/e"}
	for seed := range int64(60) {
		rng := rand.New(rand.NewSource(seed)) //nolint:gosec // a test's fixed choices
		p := &dirPair{local: newDirTree(t), remote: newDirTree(t)}
		for step := range 4 {
			for _, side := range []dirTree{p.local, p.remote} {
				for range 2 {
					n := names[rng.Intn(len(names))]
					switch rng.Intn(4) {
					case 0:
						side.mkdir(n)
					case 1:
						side.remove(n)
					case 2:
						side.write(n+"/f.txt", fmt.Sprint(seed, step))
					case 3:
						side.remove(n + "/f.txt")
					}
				}
			}
			p.sync()
			l, ld := p.local.scan()
			r, rd := p.remote.scan()
			if !maps.EqualFunc(l, r, func(a, b Entry) bool { return a.Version() == b.Version() }) || !reflect.DeepEqual(ld, rd) {
				t.Fatalf("seed %d step %d: %v %v here, %v %v there", seed, step, l, ld, r, rd)
			}
			if n := p.sync(); n != 0 {
				t.Fatalf("seed %d step %d: a second sync made %d changes", seed, step, n)
			}
		}
	}
}

func TestDirectoryOpsStayInside(t *testing.T) {
	outside := t.TempDir()
	d := newDirTree(t)
	if err := os.MkdirAll(filepath.Join(outside, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(d.path, "link")); err != nil {
		t.Fatal(err)
	}
	if err := ApplyDirs(d.root, ".", []string{"link/in", "link"}, []string{"link/new"}, nil); err != nil {
		t.Fatal(err)
	}
	var names []string
	_ = fs.WalkDir(os.DirFS(outside), ".", func(p string, _ fs.DirEntry, _ error) error { names = append(names, p); return nil })
	if _, err := os.Lstat(filepath.Join(d.path, "link")); err != nil || !slices.Equal(names, []string{".", "in"}) {
		t.Errorf("outside holds %v; link: %v", names, err)
	}
	// A file in its place is left there.
	if err := os.WriteFile(filepath.Join(d.path, "taken"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyDirs(d.root, ".", nil, []string{"taken", "taken/below"}, nil); err != nil {
		t.Errorf("a taken place: %v", err)
	}
	for _, bad := range []string{"..", "/tmp", "a/../b"} {
		if err := ApplyDirs(d.root, ".", nil, []string{bad}, nil); err == nil {
			t.Errorf("made %q", bad)
		}
	}
	m, err := NewMatcher([]string{"out/"})
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"a/b": true, "out": false, "out/x": false, ".git/hooks": false, "../a": false, "": false} {
		if SyncableRemoteDir(p, m) != want {
			t.Errorf("SyncableRemoteDir(%q) = %t", p, !want)
		}
	}
}
