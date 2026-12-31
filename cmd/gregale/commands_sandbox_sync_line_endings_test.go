package main_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// adr: 20261218140941

// TestSandboxSyncLineEndings: a repository checked out with CRLF line endings
// (core.autocrlf=true, usual on Windows) shows no changes in the sandbox, and
// a commit made there changes only what was edited. origin is a repository the
// sandbox fetches, private one whose commit is sent, and later one that was
// synced before the setting was made.
func TestSandboxSyncLineEndings(t *testing.T) {
	for _, name := range []string{"origin", "private", "later"} {
		t.Run(name, func(t *testing.T) {
			f := newHandoffFixture(t)
			local, git := gitSyncRepos(t)
			local, err := filepath.EvalSymlinks(local)
			if err != nil {
				t.Fatal(err)
			}
			f.local = local
			r := syncedRepo{handedOffRepo{handedOff: handedOff{handoffFixture: f}, app: filepath.Join(f.remote, "app"), git: git}}
			r.write(t, filepath.Join(local, "lines.txt"), "one\ntwo\n")
			git(local, "add", "lines.txt")
			git(local, "commit", "-qm", "lines")
			if name == "private" {
				git(local, "remote", "set-url", "origin", "file:///nowhere/private.git")
			}
			if name == "later" {
				r.sync(t)
			}
			git(local, "config", "core.autocrlf", "true")
			git(local, "rm", "-rq", "--cached", ".")
			git(local, "reset", "-q", "--hard")
			r.expect(t, filepath.Join(local, "lines.txt"), "one\r\ntwo\r\n")
			r.sync(t)
			r.expect(t, filepath.Join(r.app, "lines.txt"), "one\r\ntwo\r\n")
			if got := git(r.app, "status", "--porcelain"); got != "?? u.txt" {
				t.Fatalf("sandbox status %q", got)
			}
			r.write(t, filepath.Join(r.app, "lines.txt"), "one\r\ntwo\r\nthree\r\n")
			git(r.app, "commit", "-qam", "theirs")
			if got := git(r.app, "show", "--format=", "--numstat", "HEAD"); got != "1\t0\tlines.txt" {
				t.Errorf("the sandbox's commit changes %q", got)
			}
			r.sync(t)
			if got := git(local, "diff", "--numstat", "HEAD"); strings.TrimSpace(got) != "1\t0\tlines.txt" {
				t.Errorf("the edit here changes %q", got)
			}
		})
	}
}
