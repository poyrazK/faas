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
