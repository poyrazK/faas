package main_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// privateRepo is a repository whose origin the sandbox cannot fetch.
func privateRepo(t *testing.T, prepare func(local string, git func(dir string, args ...string) string)) handedOffRepo {
	t.Helper()
	f := newHandoffFixture(t)
	local, git := gitSyncRepos(t)
	local, err := filepath.EvalSymlinks(local)
	if err != nil {
		t.Fatal(err)
	}
	git(local, "remote", "set-url", "origin", "file://"+filepath.Join(t.TempDir(), "private.git"))
	if prepare != nil {
		prepare(local, git)
	}
	f.local = local
	h := handOff(t, f)
	return handedOffRepo{handedOff: h, app: filepath.Join(h.remote, "app"), git: git}
}

// TestSandboxHandoffPrivateRepository: the sandbox gets the last commit from
// here, without its parents, and its own commits come back.
func TestSandboxHandoffPrivateRepository(t *testing.T) {
	for name, prepare := range map[string]func(string, func(string, ...string) string){
		"origin needs a login": nil,
		"no origin":            func(local string, git func(string, ...string) string) { git(local, "remote", "remove", "origin") },
		"detached HEAD":        func(local string, git func(string, ...string) string) { git(local, "switch", "-q", "--detach") },
	} {
		t.Run(name, func(t *testing.T) {
			main.SetSandboxHandoffPartBytesForTest(t, 100)
			r := privateRepo(t, prepare)
			head := r.git(r.local, "rev-parse", "HEAD")
			if got := r.git(r.app, "rev-list", "HEAD"); got != head {
				t.Fatalf("the sandbox has commits %q, want only %s: %s", got, head, r.stderr)
			}
			if got := r.git(r.app, "status", "--porcelain"); got != "?? u.txt" {
				t.Errorf("sandbox status %q", got)
			}
			if got, want := r.git(r.app, "branch", "--show-current"), r.git(r.local, "branch", "--show-current"); got != want {
				t.Errorf("sandbox branch %q, want %q", got, want)
			}
			parent := r.git(r.local, "rev-parse", "HEAD^")
			if got := r.git(r.app, "cat-file", "--batch-all-objects", "--batch-check"); strings.Contains(got, parent) {
				t.Error("an older commit was sent")
			}
			if left, _ := filepath.Glob(filepath.Join(r.remote, ".gregale-sync-*")); len(left) > 0 {
				t.Errorf("left %v", left)
			}
			r.commit(t, r.app, "b.txt", "theirs")
			tip := r.commit(t, r.app, "new.txt", "new")
			if code, _ := r.pull(t); code != 0 || r.branches() != handoffBranch+" "+tip {
				t.Fatalf("exit %d, branches %q: %s", code, r.branches(), r.stderr)
			}
			if got := r.git(r.local, "log", "--format=%H", "-1", handoffBranch+"~2"); got != head {
				t.Errorf("the branch continues %s, want %s", got, head)
			}
		})
	}
}

// TestSandboxHandoffCommitStaysHere: a commit that may not go is named, and
// the files arrive without a repository.
func TestSandboxHandoffCommitStaysHere(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(string, func(string, ...string) string)
		max     int64
		says    string
	}{
		"holds a file .gregaleignore names": {says: `holds "kept.log"`, prepare: func(local string, git func(string, ...string) string) {
			writeFiles(t, local, map[string]string{"kept.log": "secret", ".gregaleignore": "kept.log\n"})
			git(local, "add", "-f", "kept.log")
			git(local, "commit", "-qm", "a log")
		}},
		"too large": {says: "over ", max: 50},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.max > 0 {
				main.SetSandboxHandoffSnapshotMaxForTest(t, tc.max)
			}
			r := privateRepo(t, tc.prepare)
			if said := r.stderr.String(); !strings.Contains(said, tc.says) || !strings.Contains(said, "will not come back") {
				t.Errorf("said %s", said)
			}
			entries, err := os.ReadDir(r.app)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range entries {
				if e.Name() != ".gregaleignore" {
					got = append(got, e.Name())
				}
			}
			// The files, without .git and the ignored kept.log and debug.log.
			if want := []string{".gitignore", "a.txt", "b.txt", "src", "u.txt"}; !slices.Equal(got, want) {
				t.Errorf("the sandbox has %v, want %v", got, want)
			}
		})
	}
}

// TestSandboxHandoffToWorkspaceRoot: the default directory is a persistent
// session's own file system, which is never quite empty: it has lost+found.
func TestSandboxHandoffToWorkspaceRoot(t *testing.T) {
	for name, origin := range map[string]string{"origin": "", "private": "file:///nowhere/private.git"} {
		t.Run(name, func(t *testing.T) {
			f := newHandoffFixture(t)
			local, git := gitSyncRepos(t)
			local, err := filepath.EvalSymlinks(local)
			if err != nil {
				t.Fatal(err)
			}
			if origin != "" {
				git(local, "remote", "set-url", "origin", origin)
			}
			if err := os.MkdirAll(filepath.Join(f.remote, "lost+found", "kept"), 0o700); err != nil {
				t.Fatal(err)
			}
			f.local = local
			f.writeConversation(t, f.project(), handoffID, handoffPrompt("first"), 0)
			if code := f.run("--to", "/workspace", "--send-conversation", "--no-open"); code != 0 {
				t.Fatalf("exit %d: %s", code, f.stderr)
			}
			if got, want := git(f.remote, "rev-parse", "HEAD"), git(local, "rev-parse", "HEAD"); got != want {
				t.Fatalf("the sandbox is at %s, want %s: %s", got, want, f.stderr)
			}
			writeFiles(t, f.remote, map[string]string{wsync.StagingPrefix + "chunks/x": "sync's own"})
			if got := git(f.remote, "status", "--porcelain"); got != "?? u.txt" {
				t.Errorf("sandbox status %q", got)
			}
			if _, err := os.Stat(filepath.Join(f.remote, "lost+found", "kept")); err != nil {
				t.Error(err)
			}
		})
	}
}
