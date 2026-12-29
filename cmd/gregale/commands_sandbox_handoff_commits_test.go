package main_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

const handoffBranch = "gregale/" + commandSandboxID

// handedOffRepo is a handed-off clone: git runs in it, there in the
// sandbox's copy.
type handedOffRepo struct {
	handedOff
	app string
	git func(dir string, args ...string) string
}

func newHandedOffRepo(t *testing.T) handedOffRepo {
	t.Helper()
	f := newHandoffFixture(t)
	local, git := gitSyncRepos(t)
	local, err := filepath.EvalSymlinks(local)
	if err != nil {
		t.Fatal(err)
	}
	f.local = local
	h := handOff(t, f)
	r := handedOffRepo{handedOff: h, app: filepath.Join(h.remote, "app"), git: git}
	if got, want := git(r.app, "rev-parse", "HEAD"), git(local, "rev-parse", "HEAD"); got != want {
		t.Fatalf("the sandbox starts at %s, want %s: %s", got, want, h.stderr)
	}
	return r
}

// commit changes a file in dir and commits it.
func (r handedOffRepo) commit(t *testing.T, dir, name, data string) string {
	t.Helper()
	r.write(t, filepath.Join(dir, name), data)
	r.git(dir, "add", name)
	r.git(dir, "commit", "-qm", "change "+name)
	return r.git(dir, "rev-parse", "HEAD")
}

func (r handedOffRepo) branches() string {
	return r.git(r.local, "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads/gregale", "refs/gregale")
}

// TestSandboxHandoffPullCommits: the sandbox's commits arrive on their own
// branch, in parts, and nothing else of the repository moves. A later pull
// moves that branch on, and the printed reset takes the commits over.
func TestSandboxHandoffPullCommits(t *testing.T) {
	r := newHandedOffRepo(t)
	main.SetSandboxHandoffPartBytesForTest(t, 20) // more than 26 parts
	r.write(t, filepath.Join(r.local, "staged.txt"), "staged")
	r.git(r.local, "add", "staged.txt")
	head, index, config := r.git(r.local, "rev-parse", "HEAD"), r.git(r.local, "ls-files", "-s"), r.git(r.local, "config", "--local", "--list")
	r.commit(t, r.app, "b.txt", "theirs")
	tip := r.commit(t, r.app, "new.txt", "new")

	if code, _ := r.pull(t); code != 0 {
		t.Fatalf("exit %d: %s", code, r.stderr)
	}
	if got := r.branches(); got != handoffBranch+" "+tip {
		t.Errorf("branches %q", got)
	}
	if r.git(r.local, "rev-parse", "HEAD") != head || r.git(r.local, "ls-files", "-s") != index || r.git(r.local, "config", "--local", "--list") != config ||
		r.git(r.local, "symbolic-ref", "HEAD") != "refs/heads/main" {
		t.Error("the pull moved HEAD, the index or the configuration")
	}
	r.expect(t, filepath.Join(r.local, "b.txt"), "theirs")
	if said := r.stdout.String(); !strings.Contains(said, "commits (2)") || !strings.Contains(said, "reset "+handoffBranch) {
		t.Errorf("said %s", said)
	}

	tip = r.commit(t, r.app, "b.txt", "theirs again")
	if code, _ := r.pull(t); code != 0 || r.branches() != handoffBranch+" "+tip {
		t.Fatalf("a second pull: exit %d, branches %q: %s", code, r.branches(), r.stderr)
	}
	r.git(r.local, "reset", "-q", handoffBranch)
	if got := r.git(r.local, "status", "--porcelain", "b.txt", "new.txt"); got != "" {
		t.Errorf("after the reset, status %q", got)
	}
	r.git(r.local, "branch", "-D", handoffBranch)
	if code, _ := r.pull(t); code != 0 || r.branches() != "" || strings.Contains(r.stdout.String(), "commits (") {
		t.Errorf("commits taken over came again: exit %d, branches %q, %s", code, r.branches(), r.stdout)
	}
}

// TestSandboxHandoffPullCommitsKeepsBranches: a branch that is checked out,
// or whose commits the sandbox's no longer continue, stays as it is.
func TestSandboxHandoffPullCommitsKeepsBranches(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, r handedOffRepo)
		amend   bool
	}{
		"rewritten in the sandbox": {amend: true},
		"went on here": {prepare: func(t *testing.T, r handedOffRepo) {
			tree := r.git(r.local, "rev-parse", handoffBranch+"^{tree}")
			r.git(r.local, "update-ref", "refs/heads/"+handoffBranch, r.git(r.local, "commit-tree", tree, "-p", handoffBranch, "-m", "mine"))
		}},
		"checked out": {prepare: func(t *testing.T, r handedOffRepo) {
			r.git(r.local, "worktree", "add", "-q", filepath.Join(t.TempDir(), "w"), handoffBranch)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHandedOffRepo(t)
			r.commit(t, r.app, "b.txt", "theirs")
			if code, _ := r.pull(t); code != 0 {
				t.Fatalf("exit %d: %s", code, r.stderr)
			}
			if tc.prepare != nil {
				tc.prepare(t, r)
			}
			kept := r.git(r.local, "rev-parse", handoffBranch)
			if tc.amend {
				r.git(r.app, "commit", "-q", "--amend", "-m", "reworded")
			}
			tip := r.commit(t, r.app, "b.txt", "theirs again")
			want := handoffBranch + " " + kept + "\n" + handoffBranch + "-" + tip[:12] + " " + tip
			for range 2 { // the second pull finds them there
				if code, _ := r.pull(t); code != 0 || r.branches() != want {
					t.Fatalf("exit %d, branches %q, want %q: %s", code, r.branches(), want, r.stderr)
				}
			}
		})
	}
}

// TestSandboxHandoffPullCommitsElsewhere: what is not on the sandbox's
// checked-out branch, or shares no history with this repository, is named
// and stays there.
func TestSandboxHandoffPullCommitsElsewhere(t *testing.T) {
	r := newHandedOffRepo(t)
	if code, _ := r.pull(t); code != 0 || r.branches() != "" || strings.Contains(r.stdout.String(), "ommit") {
		t.Fatalf("no commits: exit %d, branches %q, %s", code, r.branches(), r.stdout)
	}
	r.git(r.app, "switch", "-q", "-c", "side")
	r.commit(t, r.app, "side.txt", "side")
	r.git(r.app, "switch", "-q", "main")
	if code, _ := r.pull(t); code != 0 || r.branches() != "" || !strings.Contains(r.stdout.String(), "hold 1 more commit(s)") {
		t.Fatalf("another branch: exit %d, branches %q, %s", code, r.branches(), r.stdout)
	}

	h := newHandedOff(t) // a directory without a repository
	app := filepath.Join(h.remote, "app")
	r.git(app, "init", "-q")
	r.git(app, "add", ".")
	r.git(app, "commit", "-qm", "first")
	if code, _ := h.pull(t); code != 0 || !strings.Contains(h.stdout.String(), "did not start from yours") {
		t.Fatalf("its own repository: exit %d, %s %s", code, h.stdout, h.stderr)
	}
}

// TestSandboxHandoffPullCommitsFailure: commits that cannot come are
// reported, exit code included, and the conversation comes all the same.
func TestSandboxHandoffPullCommitsFailure(t *testing.T) {
	r := newHandedOffRepo(t)
	r.commit(t, r.app, "b.txt", "theirs")
	r.git(r.local, "update-ref", "refs/heads/gregale", "HEAD") // no gregale/... can exist beside it
	r.write(t, r.there, r.sent+handoffAnswer)
	old := *main.JsonOutput
	*main.JsonOutput = true
	t.Cleanup(func() { *main.JsonOutput = old })
	r.stdout.Reset()
	code := main.CmdSandboxHandoff([]string{"pull", commandSandboxID})
	var report struct {
		Files        map[string]any
		Commits      struct{ Status, Reason, Branch string }
		Conversation struct{ Status string }
	}
	if err := json.Unmarshal([]byte(r.stdout.String()), &report); err != nil || code == 0 || report.Files == nil ||
		report.Commits.Status != "failed" || report.Commits.Reason == "" || report.Commits.Branch != "" || report.Conversation.Status != "replaced" {
		t.Fatalf("exit %d, printed %s: %v; %s", code, r.stdout, err, r.stderr)
	}
	if got := r.git(r.local, "for-each-ref", "refs/gregale"); got != "" {
		t.Errorf("left %s", got)
	}
}
