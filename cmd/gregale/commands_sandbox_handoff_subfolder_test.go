package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// adr: 20261227143703

// TestSandboxHandoffFromASubfolder: the whole repository goes, the
// conversation opens in the folder's place there, and files, commits and
// conversation come back to where they belong.
func TestSandboxHandoffFromASubfolder(t *testing.T) {
	f := newHandoffFixture(t)
	top, git := gitSyncRepos(t)
	top, err := filepath.EvalSymlinks(top)
	if err != nil {
		t.Fatal(err)
	}
	f.local = filepath.Join(top, "src")
	h := handOff(t, f)
	h.there = filepath.Join(h.home, ".claude/projects/-workspace-app-src", handoffID+".jsonl")
	r := handedOffRepo{handedOff: h, app: filepath.Join(h.remote, "app"), git: git}
	if said := h.stderr.String(); !strings.Contains(said, "the whole repository goes") || !strings.Contains(said, top) {
		t.Errorf("said %s", said)
	}
	if got, want := git(r.app, "rev-parse", "HEAD"), git(top, "rev-parse", "HEAD"); got != want {
		t.Fatalf("the sandbox starts at %s, want %s: %s", got, want, h.stderr)
	}
	h.expect(t, h.there, h.sent)

	tip := r.commit(t, r.app, "b.txt", "theirs")
	h.write(t, h.there, h.sent+handoffAnswer)
	if code, copies := h.pull(t); code != 0 || len(copies) != 0 {
		t.Fatalf("exit %d, copies %v: %s", code, copies, h.stderr)
	}
	h.expect(t, filepath.Join(top, "b.txt"), "theirs")
	h.expect(t, h.here, h.sent+handoffAnswer)
	if got := git(top, "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads/gregale"); got != handoffBranch+" "+tip {
		t.Errorf("branches %q", got)
	}
	if said := h.stdout.String(); !strings.Contains(said, "cd "+f.local) {
		t.Errorf("said %s", said)
	}
}

// TestSandboxHandoffSubfolderGoesAlone: a folder that is no part of the
// repository, and any folder with --git=false, takes nothing else along.
func TestSandboxHandoffSubfolderGoesAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		folder string
		args   []string
		home   bool
	}{
		"untracked":                    {folder: "notes"},
		"ignored":                      {folder: "out.log"},
		"asked for":                    {folder: "src", args: []string{"--git=false"}},
		"the home directory is a repo": {folder: "src", home: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHandoffFixture(t)
			top, _ := gitSyncRepos(t)
			top, err := filepath.EvalSymlinks(top)
			if err != nil {
				t.Fatal(err)
			}
			writeFiles(t, top, map[string]string{"notes/n.txt": "n", "out.log/o.txt": "o"})
			if tc.home {
				t.Setenv("HOME", top)
			}
			f.local = filepath.Join(top, tc.folder)
			f.writeConversation(t, f.project(), handoffID, handoffPrompt("go"), 0)
			if code := f.run(append([]string{"--send-conversation", "--no-open"}, tc.args...)...); code != 0 {
				t.Fatalf("exit %d: %s", code, f.stderr)
			}
			if _, err := os.Lstat(filepath.Join(f.remote, "app", "a.txt")); err == nil {
				t.Error("the rest of the repository was sent")
			}
			if got, _ := os.ReadDir(filepath.Join(f.remote, "app")); len(got) != 1 {
				t.Errorf("the sandbox has %v", got)
			}
		})
	}
}

// TestSandboxSyncAfterAMove: a synced directory keeps its record when it is
// moved, so an edit made after that is no conflict.
func TestSandboxSyncAfterAMove(t *testing.T) {
	local, remote, _, _, stdout, stderr := syncFixture(t, map[string]string{"a.txt": "one", "b.txt": "b", "c.txt": "c"}, nil)
	dir := filepath.Join(local, "before")
	writeFiles(t, dir, map[string]string{"a.txt": "one", "b.txt": "b", "c.txt": "c"})
	sync := func(dir string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run([]string{"sandbox", "session", "sync", commandSandboxID, dir, "--to", "/workspace/app"})
	}
	if code := sync(dir); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	moved := filepath.Join(local, "after")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, moved, map[string]string{"a.txt": "two"})
	writeFiles(t, remote, map[string]string{"app/b.txt": "theirs"})
	if code := sync(moved); code != 0 {
		t.Fatalf("exit %d: %s%s", code, stdout, stderr)
	}
	for name, want := range map[string]string{filepath.Join(remote, "app/a.txt"): "two", filepath.Join(moved, "b.txt"): "theirs"} {
		if got, _ := os.ReadFile(name); string(got) != want {
			t.Errorf("%s holds %q, want %q", name, got, want)
		}
	}
	// Moved back, it goes on from its last sync, not from the one before the
	// move: that would take the file restored here for unchanged.
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"a.txt": "one"})
	if code := sync(dir); code != 0 {
		t.Fatalf("exit %d: %s%s", code, stdout, stderr)
	}
	for _, name := range []string{filepath.Join(remote, "app/a.txt"), filepath.Join(dir, "a.txt")} {
		if got, _ := os.ReadFile(name); string(got) != "one" {
			t.Errorf("%s holds %q, want the restored text", name, got)
		}
	}
	// Another directory with other files is a stranger to the sandbox.
	other := filepath.Join(local, "other")
	writeFiles(t, other, map[string]string{"a.txt": "mine"})
	if code := sync(other); code == 0 {
		t.Errorf("a new directory took the record over: %s", stdout)
	}
}

// TestSandboxSyncNamesWhatItSkips: one unreadable file does not stop the
// others, and is not taken for a deleted one.
func TestSandboxSyncNamesWhatItSkips(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	local, remote, _, sync, _, stderr := syncFixture(t, map[string]string{"a.txt": "a", "locked.txt": "l", "line\nbreak": "x"}, nil)
	if code := sync(); code != 0 || !strings.Contains(stderr.String(), `"line\nbreak"`) {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if err := os.Chmod(filepath.Join(local, "locked.txt"), 0); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, local, map[string]string{"a.txt": "a2"})
	if code := sync(); code != 0 || !strings.Contains(stderr.String(), `"locked.txt", because it cannot be read`) {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for name, want := range map[string]string{"a.txt": "a2", "locked.txt": "l"} {
		if got, _ := os.ReadFile(filepath.Join(remote, "app", name)); string(got) != want {
			t.Errorf("%s holds %q, want %q", name, got, want)
		}
	}
}
