package wsync

// adr: 20261218140941 — review fixes: a directory and a file trading a
// name converge, nested ignore files do not grow the caller's matcher, a
// line break in a name is skipped on both sides, an untrusted manifest
// cannot name .git, and the chunk store leaves nothing behind.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestApplyDirectoryAndFileTradeNames pushes a directory replaced by a file
// of its name, and back: each converges in one sync, with no conflict.
func TestApplyDirectoryAndFileTradeNames(t *testing.T) {
	localDir, remoteDir := t.TempDir(), t.TempDir()
	writeTree(t, localDir, map[string]string{"a/b": "b", "a/c/d": "d"})
	res, plan, local, remote, err := push(t, localDir, remoteDir, Index{}, false)
	if err != nil || !res.Applied {
		t.Fatalf("first push = %+v, %v", res, err)
	}
	base := plan.NextBase(Index{}, local, remote)

	// The directory a becomes the file a.
	if err := os.RemoveAll(filepath.Join(localDir, "a")); err != nil {
		t.Fatal(err)
	}
	writeTree(t, localDir, map[string]string{"a": "now a file"})
	res, plan, local, remote, err = push(t, localDir, remoteDir, base, false)
	if err != nil || !res.Applied || len(res.Conflicts) > 0 || res.Written != 1 || res.Deleted != 2 {
		t.Fatalf("directory to file = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(remoteDir, "a")); string(got) != "now a file" {
		t.Fatalf("a = %q", got)
	}
	base = plan.NextBase(base, local, remote)

	// And the file a becomes the directory a again.
	if err := os.Remove(filepath.Join(localDir, "a")); err != nil {
		t.Fatal(err)
	}
	writeTree(t, localDir, map[string]string{"a/e": "e"})
	res, _, _, _, err = push(t, localDir, remoteDir, base, false)
	if err != nil || !res.Applied || len(res.Conflicts) > 0 || res.Written != 1 || res.Deleted != 1 {
		t.Fatalf("file to directory = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(remoteDir, "a", "e")); string(got) != "e" {
		t.Fatalf("a/e = %q", got)
	}
}

// TestApplyRefusesDirectoryWithUntrackedFiles: a directory the push would
// replace with a file still holds a file the sync never listed (ignored on
// the sending side); the push is refused rather than looping on a conflict.
func TestApplyRefusesDirectoryWithUntrackedFiles(t *testing.T) {
	localDir, remoteDir := t.TempDir(), t.TempDir()
	writeTree(t, localDir, map[string]string{"a/b": "b"})
	res, plan, local, remote, err := push(t, localDir, remoteDir, Index{}, false)
	if err != nil || !res.Applied {
		t.Fatalf("first push = %+v, %v", res, err)
	}
	base := plan.NextBase(Index{}, local, remote)
	if err := os.RemoveAll(filepath.Join(localDir, "a")); err != nil {
		t.Fatal(err)
	}
	writeTree(t, localDir, map[string]string{"a": "file"})
	lroot, rroot := openRoot(t, localDir), openRoot(t, remoteDir)
	plan = PlanPush(base, scan(t, lroot, nil, nil), scan(t, rroot, nil, nil), OnConflictFail)
	writeTree(t, remoteDir, map[string]string{"a/untracked.log": "kept"}) // after the manifest, as an ignored file would be
	var buf bytes.Buffer
	if err := WriteStream(&buf, lroot, plan.Push, false); err != nil {
		t.Fatal(err)
	}
	_, err = Apply(context.Background(), rroot, ".", &buf, ApplyOptions{StagingDir: StagingPrefix + "t", MaxEntries: 100, MaxBytes: 1 << 20})
	var ae *ApplyError
	if !errors.As(err, &ae) || ae.Code != ApplyCodeIsADir {
		t.Fatalf("apply = %v, want is_a_directory", err)
	}
	if got, _ := os.ReadFile(filepath.Join(remoteDir, "a", "b")); string(got) != "b" {
		t.Fatal("a refused push changed the tree")
	}
}

// TestScanLeavesTheCallersMatcher: nested .gitignore patterns go to the
// result's matcher; scanning again does not add them twice.
func TestScanLeavesTheCallersMatcher(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"sub/.gitignore": "*.tmp\n", "sub/x.tmp": "x", "sub/y": "y"})
	root := openRoot(t, dir)
	m, err := NewMatcher([]string{"*.log"})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		res, err := Scan(context.Background(), root, ".", ScanOptions{Matcher: m, ReadIgnoreFiles: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Patterns(); len(got) != 1 {
			t.Fatalf("the caller's matcher grew to %v", got)
		}
		if got := res.Matcher.Patterns(); len(got) != 2 || !res.Matcher.Ignored("sub/x.tmp", false) {
			t.Fatalf("result matcher = %v", got)
		}
		if idx := NewIndex(res.Entries); idx.get("sub/x.tmp") != nil || idx.get("sub/y") == nil {
			t.Fatalf("entries = %v", res.Entries)
		}
	}
}

// TestLineBreakNamesAreSkipped: a name with a line break is not a valid
// path and no scan lists it, so neither side plans to fetch it.
func TestLineBreakNamesAreSkipped(t *testing.T) {
	for _, p := range []string{"a\nb", "a\rb", "dir/x\n"} {
		if ValidPath(p) {
			t.Errorf("ValidPath(%q) = true", p)
		}
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"ok": "1", "a\nb": "2", "d\nir/c": "3"})
	idx := scan(t, openRoot(t, dir), nil, nil)
	if len(idx) != 1 || idx.get("ok") == nil {
		t.Fatalf("scan listed %v", idx)
	}
}

// TestSyncableRemoteEntry drops what a tampered manifest could use to write
// outside what a local scan lists.
func TestSyncableRemoteEntry(t *testing.T) {
	hash := strings.Repeat("a", 64)
	m, err := NewMatcher([]string{"*.secret", "build/"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		e    Entry
		want bool
	}{
		{Entry{Path: "src/main.go", Type: TypeFile, Hash: hash}, true},
		{Entry{Path: "ln", Type: TypeSymlink, Hash: hash}, true},
		{Entry{Path: ".git/hooks/post-checkout", Type: TypeFile, Mode: 0o755, Hash: hash}, false},
		{Entry{Path: "sub/.git/config", Type: TypeFile, Hash: hash}, false},
		{Entry{Path: StagingPrefix + "chunks/x", Type: TypeFile, Hash: hash}, false},
		{Entry{Path: "k.secret", Type: TypeFile, Hash: hash}, false},
		{Entry{Path: "build/out", Type: TypeFile, Hash: hash}, false},
		{Entry{Path: "../escape", Type: TypeFile, Hash: hash}, false},
		{Entry{Path: "a\nb", Type: TypeFile, Hash: hash}, false},
		{Entry{Path: "dir", Type: "d", Hash: hash}, false},
		{Entry{Path: "f", Type: TypeFile, Hash: "nope"}, false},
	} {
		if got := SyncableRemoteEntry(tc.e, m); got != tc.want {
			t.Errorf("SyncableRemoteEntry(%q) = %v, want %v", tc.e.Path, got, tc.want)
		}
	}
	if !SyncableRemoteEntry(Entry{Path: "x", Type: TypeFile, Hash: hash}, nil) {
		t.Error("a nil matcher refused a plain file")
	}
}

// TestChunkStoreDirectoryComesAndGoes: opening the store makes nothing; the
// first chunk makes its directory with the store's MkdirAll, and removing
// the last chunk removes it.
func TestChunkStoreDirectoryComesAndGoes(t *testing.T) {
	dir := t.TempDir()
	root := openRoot(t, dir)
	store, err := OpenChunkStore(root, ChunkStoreDir)
	if err != nil {
		t.Fatal(err)
	}
	made := 0
	store.MkdirAll = func(r *os.Root, name string) error {
		made++
		return r.MkdirAll(name, 0o755)
	}
	storeDir := filepath.Join(dir, ChunkStoreDir)
	if _, err := os.Stat(storeDir); !os.IsNotExist(err) {
		t.Fatal("opening the store made its directory")
	}
	data := randomBytes(500, 9)
	ref := chunkAll(t, data)[0]
	if err := store.Put(ref.Hash, data); err != nil {
		t.Fatal(err)
	}
	if made != 1 {
		t.Fatalf("MkdirAll ran %d times", made)
	}
	store.Remove([]string{ref.Hash})
	if _, err := os.Stat(storeDir); !os.IsNotExist(err) {
		t.Fatal("the emptied store kept its directory")
	}
	if err := store.Put(ref.Hash, data); err != nil {
		t.Fatal(err)
	}
	if total := store.Prune(time.Hour, time.Now().Add(2*time.Hour)); total != 0 {
		t.Fatalf("prune kept %d bytes", total)
	}
	if _, err := os.Stat(storeDir); !os.IsNotExist(err) {
		t.Fatal("a pruned-empty store kept its directory")
	}
}
