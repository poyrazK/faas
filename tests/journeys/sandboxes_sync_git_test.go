package journeys

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// workspaceSyncGit syncs a repository, as a coding agent's user does
// (ADR-20261218140941 amendments 23 to 25):
//   - the sandbox gets the files Git has and none it ignores, whatever ignore
//     file says so, and Git there reports the same state as here;
//   - a sync of a folder inside the repository keeps to the ignore files above
//     it, so a .env stays here;
//   - a file that cannot be read is named and stops nothing;
//   - a commit made in the sandbox comes back on its own branch;
//   - a folder that was moved goes on from its last sync.
func (j *sandboxJourney) workspaceSyncGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads every file, and the check of an unreadable one tells which CLI this is")
	}
	j.refreshToken(t)
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	git := func(args ...string) string {
		t.Helper()
		out, err := handoffGit(repo, args...)
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, tail(out, 300))
		}
		return out
	}
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git("init", "-q", "-b", "master")
	git("remote", "add", "origin", "https://github.com/octocat/Hello-World.git")
	git("fetch", "-q", "--depth=1", "origin", "master:refs/remotes/origin/master")
	git("reset", "-q", "--hard", "origin/master")
	git("branch", "-q", "--set-upstream-to=origin/master")
	writeJourneyFiles(t, repo, map[string]string{
		".gitignore": "*.log\n.env\ndist/\n", "apps/.gitignore": "cache/\n", "apps/web/main.js": "1", "apps/web/.env": "secret", "apps/web/cache/c": "c",
		"debug.log": "l", "kept.log": "k", "dist/o": "o", "sp ace & $x.txt": "s", "日本.txt": "j", "run.sh": "#!/bin/sh\necho ran\n",
	})
	if err := os.Chmod(filepath.Join(repo, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("apps/web/main.js", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("add", "-f", "kept.log")
	git("commit", "-qm", "work")
	writeJourneyFiles(t, repo, map[string]string{"new.txt": "untracked", "locked.txt": "l"})
	if err := os.Chmod(filepath.Join(repo, "locked.txt"), 0); err != nil {
		t.Fatal(err)
	}

	d := syncDir{j: j, local: repo, remote: "/workspace/git-" + j.label}
	first := d.sync(t, j.id, "--commits")
	switch said := string(first.stderr); {
	case first.problemCode() == "sandbox_unsupported":
		t.Skipf("this session's node predates workspace sync: %s", tail(said, 300))
	case first.exit != 0 && (strings.Contains(said, "flag provided but not defined") || strings.Contains(said, "permission denied")):
		t.Skip("this gregale CLI predates syncs that go on past an unreadable file")
	}
	got := j.report(t, "first sync", first, 0)
	wantPaths(t, "first sync", got, "skipped", "locked.txt")

	// there lists what a sandbox directory holds, as `git ls-files` prints it.
	there := func(dir string) []string {
		t.Helper()
		out := j.mustRunIn(t, j.id, j.token, "cd "+dir+" && find . -name .git -prune -o ! -type d -print | sed 's,^\\./,,'")
		files := strings.Split(out, "\n")
		slices.Sort(files)
		return files
	}
	want := strings.Split(git("-c", "core.quotePath=false", "ls-files", "-co", "--exclude-standard"), "\n")
	want = slices.DeleteFunc(want, func(p string) bool { return p == "locked.txt" })
	slices.Sort(want)
	if files := there(d.remote); !slices.Equal(files, want) {
		t.Errorf("the sandbox holds %q\nGit has here      %q", files, want)
	}
	if status := j.mustRunIn(t, j.id, j.token, "cd "+d.remote+" && git status --porcelain && git rev-parse HEAD && ./run.sh"); status != "?? new.txt\n"+git("rev-parse", "HEAD")+"\nran" {
		t.Errorf("Git in the sandbox says %q", status)
	}

	j.mustRunIn(t, j.id, j.token, "cd "+d.remote+" && echo agent > README && git -c user.name=agent -c user.email=agent@example.com commit -qam 'from the sandbox'")
	j.report(t, "sync --commits", d.sync(t, j.id, "--commits"), 0)
	if subject := git("log", "-1", "--format=%s", "gregale/"+j.id); subject != "from the sandbox" || d.here("README") != "agent" {
		t.Errorf("the branch ends with %q and README is %q here", subject, d.here("README"))
	}

	web := syncDir{j: j, local: filepath.Join(repo, "apps", "web"), remote: "/workspace/web-" + j.label}
	j.report(t, "sync of a folder", web.sync(t, j.id), 0)
	if files := there(web.remote); !slices.Equal(files, []string{"main.js"}) {
		t.Errorf("a sync of apps/web sent %q, want only main.js", files)
	}

	moved := filepath.Join(parent, "moved")
	if err := os.Rename(repo, moved); err != nil {
		t.Fatal(err)
	}
	repo, d.local = moved, moved
	writeJourneyFiles(t, moved, map[string]string{"new.txt": "edited after the move"})
	j.report(t, "sync of a moved folder", d.sync(t, j.id), 0)
	if text := j.mustRunIn(t, j.id, j.token, "cat "+d.remote+"/new.txt"); text != "edited after the move" {
		t.Errorf("after the move the sandbox has %q", text)
	}
}
