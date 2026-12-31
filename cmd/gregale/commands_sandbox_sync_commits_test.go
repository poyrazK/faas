package main_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// syncedRepo is a repository synced with --commits: git runs in it, there in
// the sandbox's copy.
type syncedRepo struct {
	handedOffRepo
}

func newSyncedRepo(t *testing.T, private bool) syncedRepo {
	t.Helper()
	f := newHandoffFixture(t)
	local, git := gitSyncRepos(t)
	local, err := filepath.EvalSymlinks(local)
	if err != nil {
		t.Fatal(err)
	}
	if private {
		git(local, "remote", "set-url", "origin", "file:///nowhere/private.git")
	}
	f.local = local
	r := syncedRepo{handedOffRepo{handedOff: handedOff{handoffFixture: f}, app: filepath.Join(f.remote, "app"), git: git}}
	r.sync(t)
	if got, want := git(r.app, "rev-parse", "HEAD"), git(local, "rev-parse", "HEAD"); got != want {
		t.Fatalf("the sandbox starts at %s, want %s: %s", got, want, f.stderr)
	}
	return r
}

func (r syncedRepo) sync(t *testing.T, extra ...string) {
	t.Helper()
	r.stdout.Reset()
	r.stderr.Reset()
	args := append([]string{"sandbox", "session", "sync", commandSandboxID, r.local, "--to", "/workspace/app", "--commits"}, extra...)
	if code := main.Run(args); code != 0 {
		t.Fatalf("sync exited %d: %s %s", code, r.stdout, r.stderr)
	}
}

// TestSandboxSyncCommits: the sandbox's commits come to their own branch, and
// once they are taken over the sandbox follows the local HEAD again.
func TestSandboxSyncCommits(t *testing.T) {
	for name, private := range map[string]bool{"origin": false, "private": true} {
		t.Run(name, func(t *testing.T) {
			r := newSyncedRepo(t, private)
			tip := r.commit(t, r.app, "b.txt", "theirs")
			head := r.git(r.local, "rev-parse", "HEAD")
			r.sync(t)
			if got := r.branches(); got != handoffBranch+" "+tip {
				t.Fatalf("branches %q: %s", got, r.stdout)
			}
			if r.git(r.local, "rev-parse", "HEAD") != head || !strings.Contains(r.stdout.String(), "reset "+handoffBranch) {
				t.Errorf("HEAD moved, or the reset was not named: %s", r.stdout)
			}
			r.expect(t, filepath.Join(r.local, "b.txt"), "theirs")

			r.git(r.local, "reset", "-q", handoffBranch)
			mine := r.commit(t, r.local, "a.txt", "mine")
			r.sync(t)
			if got := r.git(r.app, "rev-parse", "HEAD"); got != mine {
				t.Fatalf("the sandbox is at %s, want %s: %s", got, mine, r.stdout)
			}
			if got := r.git(r.app, "status", "--porcelain"); got != "?? u.txt" {
				t.Errorf("sandbox status %q", got)
			}
			tip = r.commit(t, r.app, "b.txt", "theirs again")
			r.sync(t)
			if got := r.branches(); got != handoffBranch+" "+tip {
				t.Errorf("branches after the takeover %q", got)
			}
		})
	}
}

// TestSandboxSyncKeepsWhatTheAgentStaged: a sync with no new local commit
// leaves the sandbox's index and branch alone.
func TestSandboxSyncKeepsWhatTheAgentStaged(t *testing.T) {
	r := newSyncedRepo(t, false)
	r.git(r.app, "switch", "-q", "-c", "feature")
	r.write(t, filepath.Join(r.app, "b.txt"), "staged")
	r.git(r.app, "add", "b.txt")
	r.sync(t)
	if got := r.git(r.app, "diff", "--cached", "--name-only"); got != "b.txt" {
		t.Errorf("staged %q", got)
	}
	if got := r.git(r.app, "branch", "--show-current"); got != "feature" || !strings.Contains(r.stdout.String(), "HEAD: feature at") {
		t.Errorf("on branch %q: %s", got, r.stdout)
	}
}

// TestSandboxSyncKeepsAnotherBranchsCommits: the local branch's name in the
// sandbox may hold commits while another branch is checked out there.
func TestSandboxSyncKeepsAnotherBranchsCommits(t *testing.T) {
	r := newSyncedRepo(t, false)
	base := r.git(r.app, "rev-parse", "HEAD")
	tip := r.commit(t, r.app, "b.txt", "theirs")
	r.git(r.app, "switch", "-q", "-c", "other", base)
	r.commit(t, r.local, "a.txt", "mine")
	r.sync(t, "--on-conflict", "local")
	if got := r.git(r.app, "rev-parse", "main"); got != tip {
		t.Fatalf("main in the sandbox is %s, want %s: %s", got, tip, r.stdout)
	}
	if !strings.Contains(r.stdout.String(), "hold 1 more commit(s)") {
		t.Errorf("said %s", r.stdout)
	}
}

// TestSandboxSyncCommitsFailure: the files stay in sync and the command
// fails, with the reason in the report.
func TestSandboxSyncCommitsFailure(t *testing.T) {
	r := newSyncedRepo(t, false)
	r.commit(t, r.app, "b.txt", "theirs")
	r.git(r.local, "update-ref", "refs/heads/gregale", "HEAD") // no gregale/... can exist beside it
	old := *main.JsonOutput
	*main.JsonOutput = true
	t.Cleanup(func() { *main.JsonOutput = old })
	r.stdout.Reset()
	code := main.Run([]string{"sandbox", "session", "sync", commandSandboxID, r.local, "--to", "/workspace/app", "--commits", "--json"})
	var report struct {
		Applied bool
		Commits struct{ Status, Reason string }
	}
	if err := json.Unmarshal([]byte(r.stdout.String()), &report); err != nil || code == 0 || !report.Applied || report.Commits.Status != "failed" || report.Commits.Reason == "" {
		t.Fatalf("exit %d, printed %s: %v; %s", code, r.stdout, err, r.stderr)
	}
	r.expect(t, filepath.Join(r.local, "b.txt"), "theirs")
}

func TestSandboxSyncCommitsRefuses(t *testing.T) {
	f := newHandoffFixture(t)
	for _, extra := range [][]string{{"--git=false"}, {"--direction", "push"}, {"--dry-run"}, {"--diff"}, {"--show-conflicts"}, {"--only", "a.txt"}} {
		before := f.requests
		args := append([]string{"sandbox", "session", "sync", commandSandboxID, f.local, "--commits"}, extra...)
		if code := main.Run(args); code == 0 || f.requests != before {
			t.Errorf("%v: exit %d after %d requests", extra, code, f.requests-before)
		}
	}
}

// TestSandboxDevCommits: the last sync brings what was committed, and a
// session whose commits stay there is not closed.
func TestSandboxDevCommits(t *testing.T) {
	for name, side := range map[string]bool{"brought": false, "on another branch": true} {
		t.Run(name, func(t *testing.T) {
			f := newHandoffFixture(t)
			local, git := gitSyncRepos(t)
			local, err := filepath.EvalSymlinks(local)
			if err != nil {
				t.Fatal(err)
			}
			f.local = local
			r := handedOffRepo{handedOff: handedOff{handoffFixture: f}, app: filepath.Join(f.remote, "app"), git: git}
			ready := make(chan struct{}, 16)
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			main.SetSandboxSyncWatchForTest(t, ctx, func() { ready <- struct{}{} })
			done := make(chan int, 1)
			go func() { done <- main.Run([]string{"sandbox", "dev", local, "--to", "/workspace/app", "--commits"}) }()
			select {
			case <-ready:
			case <-time.After(20 * time.Second):
				t.Fatalf("the watch did not start: %s", f.stderr)
			}
			if side {
				git(r.app, "switch", "-q", "-c", "side")
			}
			tip := r.commit(t, r.app, "b.txt", "theirs")
			if side {
				git(r.app, "switch", "-q", "main")
			}
			stop()
			code := <-done
			f.mu.Lock()
			closed := f.closed
			f.mu.Unlock()
			if side {
				if code == 0 || closed || !strings.Contains(f.stderr.String(), "would delete those commits") {
					t.Fatalf("exit %d, closed %v: %s", code, closed, f.stderr)
				}
				return
			}
			if code != 0 || !closed || r.branches() != handoffBranch+" "+tip {
				t.Fatalf("exit %d, closed %v, branches %q: %s", code, closed, r.branches(), f.stderr)
			}
		})
	}
}
