package main_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// adr: 20261218140941

// TestSandboxSessionSyncSubdirectorySkipsWhatGitSkips: the repository's own
// ignore file counts in a subdirectory, on both sides, and a file the sandbox
// already has under such a name is left alone.
func TestSandboxSessionSyncSubdirectorySkipsWhatGitSkips(t *testing.T) {
	top, remote, _, _, stdout, stderr := syncFixture(t, nil, nil)
	_, git := gitSyncRepos(t)
	git(top, "init", "-q")
	writeFiles(t, top, map[string]string{".gitignore": ".env\n*.db\n", ".git/info/exclude": "notes.md\n",
		"apps/web/a.js": "a", "apps/web/.env": "SECRET=1", "apps/web/x/local.db": "db", "apps/web/notes.md": "mine"})
	web := filepath.Join(top, "apps", "web")
	sync := func() {
		t.Helper()
		if code := main.Run([]string{"sandbox", "session", "sync", commandSandboxID, web, "--to", "/workspace/app"}); code != 0 {
			t.Fatalf("exit %d: %s%s", code, stdout, stderr)
		}
	}
	sync()
	writeFiles(t, remote, map[string]string{"app/there.db": "db", "app/b.js": "b"})
	sync()
	for name, want := range map[string]bool{
		filepath.Join(remote, "app", "a.js"): true, filepath.Join(web, "b.js"): true,
		filepath.Join(remote, "app", ".env"): false, filepath.Join(remote, "app", "x", "local.db"): false,
		filepath.Join(remote, "app", "notes.md"): false, filepath.Join(web, "there.db"): false,
		filepath.Join(remote, "app", "there.db"): true, filepath.Join(web, ".env"): true,
	} {
		if _, err := os.Stat(name); (err == nil) != want {
			t.Errorf("%s: there %v, want %v", name, err == nil, want)
		}
	}
}
