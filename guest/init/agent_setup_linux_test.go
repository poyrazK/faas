//go:build linux

// adr: 20261231150500
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
)

// A run sees its setup's packages and can change them, while its upper
// folders, which its changes and its kept workspace come from, hold only what
// the run wrote.
func TestOverlayAgentSetup(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount")
	}
	root := t.TempDir()
	if err := syscall.Mount("tmpfs", root, "tmpfs", 0, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(root, syscall.MNT_DETACH) })
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setup, repo, home := filepath.Join(root, "setup"), filepath.Join(root, "input/repo"), filepath.Join(root, "home/app")
	for _, image := range []string{"setup/image/", "next/setup/image/"} {
		write(image+"repo/node_modules/a/index.js", "a")
		write(image+"repo/node_modules/b/index.js", "b")
		write(image+"repo/lock", "from setup")
		write(image+"home/.cache/pip/x", "x")
	}
	write("home/app/.profile", "image")
	layers, err := overlayAgentSetup(setup, repo, home)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{filepath.Join(setup, "image-home"), repo, home} {
		t.Cleanup(func() { _ = syscall.Unmount(m, syscall.MNT_DETACH) })
	}

	dirs := agentrunproto.WorkspaceDirs{Work: filepath.Join(root, "work"), Repo: repo, Home: home,
		Upper: &agentrunproto.WorkspaceDirs{Work: filepath.Join(root, "work"), Repo: layers.repo, Home: layers.home}}
	base := agentrunproto.CheckoutBaseline{}
	c := agentrunproto.Checkout{MaxExtractedBytes: 1 << 20, MaxEntries: 20, KeepTimes: true}
	if err := agentrunproto.ExtractCheckoutOverSetup(bytes.NewReader(setupCommit(t)), repo, c, base); err != nil {
		t.Fatal(err)
	}
	if err := agentrunproto.ChownTree(layers.repo, repo, agentUID); err != nil {
		t.Fatal(err)
	}
	wantTree(t, layers.repo, ".gitignore", "lock", "main.js", "old.js")
	for name, want := range map[string]string{"input/repo/lock": "from commit", "input/repo/node_modules/a/index.js": "a",
		"home/app/.cache/pip/x": "x", "home/app/.profile": "image"} {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	for _, p := range []string{repo, home, filepath.Join(repo, "main.js")} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st := info.Sys().(*syscall.Stat_t); st.Uid != agentUID {
			t.Errorf("%s belongs to %d", p, st.Uid)
		}
	}
	if got := setupChanges(t, layers.repo, base); len(got) != 0 {
		t.Fatalf("an untouched checkout changed: %v", got)
	}

	keep := agentrunproto.KeepWorkspace{MaxBytes: 1 << 20, MaxExtractedBytes: 1 << 20, MaxEntries: 50, HomePaths: []string{".session"}}
	started, err := agentrunproto.ScanCheckout(dirs, keep, nil, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	// The run changes, adds and removes files, packages among them.
	write("input/repo/main.js", "changed")
	write("input/repo/new.js", "new")
	write("input/repo/node_modules/a/index.js", "patched")
	write("home/app/.session", "s")
	for _, name := range []string{"old.js", "lock", "node_modules/b"} {
		if err := os.RemoveAll(filepath.Join(repo, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := setupChanges(t, layers.repo, base), []string{"-lock", "-old.js", "main.js", "new.js"}; !slices.Equal(got, want) {
		t.Fatalf("changes %v, want %v", got, want)
	}
	var kept bytes.Buffer
	if _, err := agentrunproto.WriteWorkspace(&kept, dirs, keep, nil, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	again := filepath.Join(root, "again")
	if err := agentrunproto.ExtractWorkspace(&kept, agentrunproto.WorkspaceDirs{Work: again + "/work", Repo: again + "/repo", Home: again + "/home"},
		agentUID, agentrunproto.Checkout{MaxExtractedBytes: 1 << 20, MaxEntries: 50}, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	wantTree(t, again, "home/.session", "repo/.gitignore", "repo/main.js", "repo/new.js", "repo/node_modules/a/index.js")

	// Saved as changes to the commit, they go over the commit and a fresh setup.
	var changes bytes.Buffer
	if _, err := agentrunproto.WriteWorkspaceChanges(&changes, dirs, keep, nil, started, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	next := agentrunproto.WorkspaceDirs{Work: filepath.Join(root, "next/work"), Repo: filepath.Join(root, "next/repo"), Home: filepath.Join(root, "next/home")}
	layers, err = overlayAgentSetup(filepath.Join(root, "next/setup"), next.Repo, next.Home)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{filepath.Join(root, "next/setup/image-home"), next.Repo, next.Home} {
		t.Cleanup(func() { _ = syscall.Unmount(m, syscall.MNT_DETACH) })
	}
	next.Upper = &agentrunproto.WorkspaceDirs{Work: next.Work, Repo: layers.repo, Home: layers.home}
	commit := setupCommit(t)
	c.Layers, c.CheckoutBytes, c.MaxEntries = 1, int64(len(commit)), 50
	state, err := agentrunproto.ExtractCheckoutChanges(io.MultiReader(bytes.NewReader(commit), &changes), next, agentUID, c, &keep, nil, time.Now().Add(time.Minute))
	if err != nil || state == nil {
		t.Fatalf("restore over a setup: %v, %v", state, err)
	}
	// A package that the run removed comes back with the setup.
	wantTree(t, next.Repo, ".gitignore", "main.js", "new.js", "node_modules/a/index.js", "node_modules/b/index.js")
	for name, want := range map[string]string{"repo/main.js": "changed", "repo/node_modules/a/index.js": "patched", "home/.session": "s", "home/.cache/pip/x": "x"} {
		if got, err := os.ReadFile(filepath.Join(root, "next", name)); err != nil || string(got) != want {
			t.Errorf("restored %s: %q, %v", name, got, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(layers.repo, "node_modules/b")); !os.IsNotExist(err) {
		t.Errorf("the restore copied an untouched package up: %v", err)
	}
}

func setupCommit(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, f := range [][2]string{{".gitignore", "node_modules/\n"}, {"main.js", "main"}, {"old.js", "old"}, {"lock", "from commit"}} {
		if err := tw.WriteHeader(&tar.Header{Name: "r/" + f[0], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(f[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// setupChanges are the changed paths, deleted ones behind a "-".
func setupChanges(t *testing.T, dir string, base agentrunproto.CheckoutBaseline) []string {
	t.Helper()
	got, err := agentrunproto.CollectChanges(context.Background(), dir, base, agentrunproto.Changes{MaxFiles: 20, MaxBytes: 1 << 10})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range got.Files {
		if f.Deleted {
			f.Path = "-" + f.Path
		}
		names = append(names, f.Path)
	}
	slices.Sort(names)
	return names
}

func wantTree(t *testing.T, dir string, want ...string) {
	t.Helper()
	var got []string
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			got = append(got, rel)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s holds %v, want %v", dir, got, want)
	}
}
