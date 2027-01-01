package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// adr: 20261218140941

// TestSandboxSyncKeepsTrackedFiles: a file added with git add -f is in the
// sandbox's working tree, so a commit -a there does not delete it, and edits
// of it travel both ways.
func TestSandboxSyncKeepsTrackedFiles(t *testing.T) {
	r := newSyncedRepo(t, false)
	r.write(t, filepath.Join(r.local, "kept.log"), "one")
	r.git(r.local, "add", "-f", "kept.log")
	r.git(r.local, "commit", "-qm", "keep a log")
	r.sync(t)
	r.expect(t, filepath.Join(r.app, "kept.log"), "one")
	if got := r.git(r.app, "status", "--porcelain"); got != "?? u.txt" {
		t.Fatalf("sandbox status %q", got)
	}
	r.write(t, filepath.Join(r.app, "kept.log"), "two")
	r.git(r.app, "commit", "-qam", "theirs")
	r.sync(t)
	r.expect(t, filepath.Join(r.local, "kept.log"), "two")
	if _, err := os.Stat(filepath.Join(r.app, "debug.log")); err == nil {
		t.Error("the ignored debug.log was sent")
	}
}

// TestSandboxSyncFollowsAReset: after a local reset to an older commit the
// sandbox's HEAD goes back too, to one before the history it has as well.
func TestSandboxSyncFollowsAReset(t *testing.T) {
	r := newSyncedRepo(t, false)
	first := r.git(r.local, "rev-parse", "HEAD")
	r.commit(t, r.local, "a.txt", "newer")
	r.sync(t)
	for _, to := range []string{first, "HEAD~1"} {
		r.git(r.local, "reset", "-q", "--hard", to)
		r.sync(t)
		if got, want := r.git(r.app, "rev-parse", "HEAD"), r.git(r.local, "rev-parse", "HEAD"); got != want {
			t.Fatalf("after a reset to %s the sandbox is at %s, want %s: %s", to, got, want, r.stdout)
		}
		if got := r.git(r.app, "status", "--porcelain"); got != "?? u.txt" {
			t.Errorf("after a reset to %s: status %q", to, got)
		}
	}
}

// TestSandboxSyncCommitsNeedsTheWholeRepository: --commits says what to sync
// instead, and a sync without it says that the history stays here.
func TestSandboxSyncCommitsNeedsTheWholeRepository(t *testing.T) {
	f := newHandoffFixture(t)
	top, _ := gitSyncRepos(t)
	top, err := filepath.EvalSymlinks(top)
	if err != nil {
		t.Fatal(err)
	}
	sub, plain := filepath.Join(top, "src"), t.TempDir()
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"sandbox", "session", "sync", commandSandboxID, sub, "--commits"}, "sync " + top + " instead"},
		{[]string{"sandbox", "session", "sync", commandSandboxID, plain, "--commits"}, "needs a Git repository"},
		{[]string{"sandbox", "dev", sub, "--commits"}, "sync " + top + " instead"},
	} {
		f.stderr.Reset()
		before := f.requests
		if code := main.Run(c.args); code == 0 || f.requests != before || !strings.Contains(f.stderr.String(), c.says) {
			t.Errorf("%q: exit %d, %d requests: %s", c.args, code, f.requests-before, f.stderr)
		}
	}
	f.stdout.Reset()
	if code := main.Run([]string{"sandbox", "session", "sync", commandSandboxID, sub, "--to", "/workspace/app"}); code != 0 || !strings.Contains(f.stdout.String(), "only a part of the repository") {
		t.Errorf("exit %d: %s%s", code, f.stdout, f.stderr)
	}
}

// TestSandboxSyncDeletesAnUntrackedFile: git rm of a file an ignore rule names
// deletes it in the sandbox. One that only left the index (git rm --cached) is
// an ignored file like any other.
func TestSandboxSyncDeletesAnUntrackedFile(t *testing.T) {
	r := newSyncedRepo(t, false)
	for _, name := range []string{"gone.log", "cached.log"} {
		r.write(t, filepath.Join(r.local, name), "one")
		r.git(r.local, "add", "-f", name)
	}
	r.git(r.local, "commit", "-qm", "keep logs")
	r.sync(t)
	r.expect(t, filepath.Join(r.app, "gone.log"), "one")
	r.git(r.local, "rm", "-q", "gone.log")
	r.git(r.local, "rm", "-q", "--cached", "cached.log")
	r.git(r.local, "commit", "-qm", "drop them")
	r.sync(t)
	if _, err := os.Stat(filepath.Join(r.app, "gone.log")); err == nil {
		t.Errorf("the sandbox still has the removed file: %s", r.stdout)
	}
	r.expect(t, filepath.Join(r.app, "cached.log"), "one")
	r.expect(t, filepath.Join(r.local, "cached.log"), "one")
	// The sandbox's own file of that name stays its own.
	r.write(t, filepath.Join(r.app, "gone.log"), "theirs")
	r.sync(t)
	r.expect(t, filepath.Join(r.app, "gone.log"), "theirs")
	if _, err := os.Stat(filepath.Join(r.local, "gone.log")); err == nil {
		t.Error("the sandbox's ignored file came here")
	}
}

// TestSandboxSyncNamesUnreadableBesideTracked: a tracked ignored file, for
// which the tree is read again, does not hide what cannot be read.
func TestSandboxSyncNamesUnreadableBesideTracked(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	r := newSyncedRepo(t, false)
	r.write(t, filepath.Join(r.local, "kept.log"), "one")
	r.git(r.local, "add", "-f", "kept.log")
	r.write(t, filepath.Join(r.local, "locked.bin"), "x")
	if err := os.Chmod(filepath.Join(r.local, "locked.bin"), 0); err != nil {
		t.Fatal(err)
	}
	r.sync(t)
	if n := strings.Count(r.stderr.String(), `"locked.bin", because it cannot be read`); n != 1 {
		t.Errorf("named %d times: %s", n, r.stderr)
	}
	r.expect(t, filepath.Join(r.app, "kept.log"), "one")
}

// TestSandboxSyncUnreadableMeanwhile: what the sandbox did to a file while it
// could not be read here comes over afterwards, and is no conflict.
func TestSandboxSyncUnreadableMeanwhile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	r := newSyncedRepo(t, false)
	names := []string{"edited.bin", "removed.bin"}
	chmod := func(mode os.FileMode) {
		for _, p := range names {
			if err := os.Chmod(filepath.Join(r.local, p), mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, p := range names {
		r.write(t, filepath.Join(r.local, p), "one")
	}
	r.sync(t)
	chmod(0)
	r.sync(t)
	r.write(t, filepath.Join(r.app, "edited.bin"), "two")
	if err := os.Remove(filepath.Join(r.app, "removed.bin")); err != nil {
		t.Fatal(err)
	}
	r.sync(t)
	chmod(0o644)
	r.sync(t)
	r.expect(t, filepath.Join(r.local, "edited.bin"), "two")
	if _, err := os.Stat(filepath.Join(r.local, "removed.bin")); err == nil {
		t.Error("the file removed in the sandbox is still here")
	}
	if _, err := os.Stat(filepath.Join(r.app, "removed.bin")); err == nil {
		t.Error("the file removed in the sandbox is back there")
	}
}
