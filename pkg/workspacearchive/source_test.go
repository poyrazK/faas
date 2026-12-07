package workspacearchive_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxSourceUsesWorkingTreeAndIgnoreRules(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is required for this working-tree test")
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), git, append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q")
	put(".gitignore", "ignored-*\n")
	put("tracked.txt", "staged")
	put("deleted.txt", "removed from disk")
	put("ignored-but-tracked.txt", "indexed first")
	run("add", "--", ".gitignore", "tracked.txt", "deleted.txt")
	run("add", "-f", "--", "ignored-but-tracked.txt")
	put("tracked.txt", "edited in the working tree")
	put("untracked.txt", "new")
	put("ignored-secret", "ignored")
	if err := os.Remove(filepath.Join(root, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	pack := func() []byte {
		t.Helper()
		var archive bytes.Buffer
		if err := workspacearchive.CreateSource(t.Context(), &archive, root, 1<<20, 100); err != nil {
			t.Fatal(err)
		}
		return archive.Bytes()
	}
	archive := pack()
	other := t.TempDir()
	cmd := exec.CommandContext(t.Context(), git, "-C", other, "init", "-q")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("initialize alternate checkout: %v: %s", err, out)
	}
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	if again := pack(); !bytes.Equal(archive, again) {
		t.Fatal("an inherited Git worktree changed the source archive")
	}
	touch := time.Now().Add(24 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, "tracked.txt"), touch, touch); err != nil {
		t.Fatal(err)
	}
	if again := pack(); !bytes.Equal(archive, again) {
		t.Fatal("an mtime-only change changed the source archive")
	}
	destination, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if err := workspacearchive.Extract(bytes.NewReader(archive), destination, 1<<20, 100); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"tracked.txt": "edited in the working tree", "untracked.txt": "new", "ignored-but-tracked.txt": "indexed first",
	} {
		got, err := destination.ReadFile(name)
		if err != nil || string(got) != want {
			t.Errorf("archive file %s = %q, %v", name, got, err)
		}
	}
	for _, name := range []string{".git", "deleted.txt", "ignored-secret"} {
		if _, err := destination.Lstat(name); !os.IsNotExist(err) {
			t.Errorf("unexpected archive entry %s: %v", name, err)
		}
	}
	put("tracked.txt", "edited again")
	if again := pack(); bytes.Equal(archive, again) {
		t.Fatal("a working-tree edit kept the same archive")
	}
}
