package wsync

// adr: 20261218140941 — fourth review round: a stream cannot write a link
// and a path beneath it, .git is kept out in any letter case, a staged file
// takes only the sender's executable bit, another sync's staging names are
// skipped at any depth, and names that are not UTF-8 are not synced.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestApplyRefusesAPathBeneathALinkTheStreamWrites(t *testing.T) {
	// The sender lists a link and a file beneath it: written in turn, the
	// file would land wherever the link points.
	localDir, remoteDir := t.TempDir(), t.TempDir()
	writeTree(t, localDir, map[string]string{"keep/own": "mine"})
	writeTree(t, remoteDir, map[string]string{"keep/x": "evil"})
	mkLink(t, remoteDir, "l", "keep")
	lroot, rroot := openRoot(t, localDir), openRoot(t, remoteDir)
	remote := scan(t, rroot, nil, nil)
	beneath := remote["keep/x"]
	beneath.Path = "l/x"
	ops := []Op{
		{Kind: OpPut, Path: "l", Entry: remote["l"]},
		{Kind: OpPut, Path: "l/x", Entry: beneath},
	}
	var buf bytes.Buffer
	if err := WriteStream(&buf, rroot, ops, true); err != nil {
		t.Fatal(err)
	}
	res, err := Apply(context.Background(), lroot, ".", &buf, ApplyOptions{StagingDir: StagingPrefix + "t", MaxEntries: 2, MaxBytes: 1 << 20, ConfineLinks: true})
	var ae *ApplyError
	if !errors.As(err, &ae) || ae.Code != ApplyCodeInvalid || res.Applied {
		t.Fatalf("apply = %+v, %v; want an invalid-stream refusal", res, err)
	}
	if _, err := os.Lstat(filepath.Join(localDir, "keep", "x")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("keep/x was written through the link: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(localDir, "l")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the link was written: %v", err)
	}
}

func TestGitDirectoryIsKeptOutInAnyCase(t *testing.T) {
	hash := HashLink("x")
	for _, p := range []string{".git/hooks/pre-commit", ".GIT/hooks/pre-commit", "sub/.Git/config"} {
		if SyncableRemoteEntry(e(p, hash), nil) {
			t.Errorf("%s is syncable; a case-insensitive filesystem opens it as .git", p)
		}
	}
	if !SyncableRemoteEntry(e(".github/workflows/ci.yml", hash), nil) {
		t.Error(".github is not .git")
	}
}

func TestStagedFileTakesOnlyTheExecutableBit(t *testing.T) {
	localDir, remoteDir := t.TempDir(), t.TempDir()
	writeTree(t, remoteDir, map[string]string{"open.txt": "o", "run.sh": "r", "private.txt": "p"})
	for name, mode := range map[string]os.FileMode{"open.txt": 0o666, "run.sh": 0o777, "private.txt": 0o600} {
		if err := os.Chmod(filepath.Join(remoteDir, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	res, err := pullApply(t, localDir, remoteDir, []string{"open.txt", "run.sh", "private.txt"}, nil, nil)
	if err != nil || !res.Applied {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	for name, want := range map[string]os.FileMode{"open.txt": 0o644, "run.sh": 0o755, "private.txt": 0o644} {
		info, err := os.Stat(filepath.Join(localDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", name, got, want)
		}
	}
}

func TestSyncStagingNamesAreSkippedAtAnyDepth(t *testing.T) {
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"app/" + StagingPrefix + id + "/0":      "staged by another sync",
		"app/" + StagingPrefix + "bundle-" + id: "a bundle on its way in",
		"app/" + StagingPrefix + "notes/n":      "the user's own",
		"app/main.go":                           "package main",
		StagingPrefix + "anything/at/the/top":   "skipped as before",
	})
	got := scan(t, openRoot(t, dir), nil, nil)
	if len(got) != 2 || got["app/main.go"].Path == "" || got["app/"+StagingPrefix+"notes/n"].Path == "" {
		t.Fatalf("scan = %v, want app/main.go and the user's own directory", got)
	}
	hash := HashLink("x")
	if SyncableRemoteEntry(e("app/"+StagingPrefix+id+"/0", hash), nil) {
		t.Error("a nested staging directory's file is syncable")
	}
}

func TestNamesThatAreNotUTF8AreNotSynced(t *testing.T) {
	if syncableName("caf\xe9.txt") || ValidPath("dir/caf\xe9.txt") || ValidPath("dir/caf\ufffd.txt") {
		t.Fatal("a name that is not UTF-8 (or its JSON form) is syncable")
	}
	if !syncableName("café.txt") || !ValidPath("dir/café.txt") {
		t.Fatal("a UTF-8 name is refused")
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"ok.txt": "o"})
	if err := os.WriteFile(filepath.Join(dir, "caf\xe9.txt"), []byte("x"), 0o644); err != nil {
		t.Skipf("this filesystem refuses the name: %v", err)
	}
	if got := scan(t, openRoot(t, dir), nil, nil); len(got) != 1 || got["ok.txt"].Path == "" {
		t.Fatalf("scan = %v, want only ok.txt", got)
	}
}

// adr: 20261218140941 — fifth review round: on a filesystem that cannot
// hold two names apart by letter case, a stream writing both is refused.
func TestApplyRefusesPathsDifferingOnlyInCase(t *testing.T) {
	localDir, remoteDir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "probe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(localDir, "PROBE"))
	insensitive := err == nil
	if err := os.Remove(filepath.Join(localDir, "probe")); err != nil {
		t.Fatal(err)
	}
	// Renames give the streamed files their colliding names: no directory
	// here could hold both to stream them from.
	writeTree(t, remoteDir, map[string]string{"a": "upper", "b": "lower", "c": "x", "d": "y"})
	cases := []struct {
		name   string
		rename map[string]string
	}{
		{"files", map[string]string{"a": "README", "b": "readme"}},
		{"directories", map[string]string{"c": "Src/x", "d": "src/y"}},
		{"none", map[string]string{"a": "README", "b": "notes"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rroot := openRoot(t, remoteDir)
			remote := scan(t, rroot, nil, nil)
			var ops []Op
			for from := range tc.rename {
				ops = append(ops, Op{Kind: OpPut, Path: from, Entry: remote[from]})
			}
			var buf bytes.Buffer
			if err := WriteStream(&buf, rroot, ops, true); err != nil {
				t.Fatal(err)
			}
			res, err := Apply(context.Background(), openRoot(t, dir), ".", &buf, ApplyOptions{StagingDir: StagingPrefix + "t",
				MaxEntries: len(ops), MaxBytes: 1 << 20, Rename: tc.rename, ConfineLinks: true})
			collide := tc.name != "none" && insensitive
			var ae *ApplyError
			switch {
			case collide && (!errors.As(err, &ae) || ae.Code != ApplyCodeInvalid || res.Applied):
				t.Fatalf("apply = %+v, %v; want a refusal on this case-insensitive filesystem", res, err)
			case !collide && (err != nil || !res.Applied || res.Written != len(ops)):
				t.Fatalf("apply = %+v, %v; want both written", res, err)
			}
			if collide {
				if entries, _ := os.ReadDir(dir); len(entries) != 0 {
					t.Fatalf("a refused stream wrote %v", entries)
				}
			}
		})
	}
}
