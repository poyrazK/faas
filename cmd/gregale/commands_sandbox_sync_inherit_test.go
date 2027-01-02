package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	syncForkID       = "b87c61e7-3597-4235-97f6-273e80c97e26"
	syncCheckpointID = "c87c61e7-3597-4235-97f6-273e80c97e26"
)

// TestSandboxSessionSyncFork: the first sync of a session started from one
// this directory was synced with compares with that session's last sync, and
// a sync made after the fork was taken never brings an older file back.
func TestSandboxSessionSyncFork(t *testing.T) {
	const was, forkEdit = "one\ntwo\nthree\nfour\n", "one\ntwo\nthree\nFOUR\n"
	base := map[string]string{"a.txt": was, "b.txt": "b\n", "c.txt": "c\n", "gone.txt": "g\n"}
	var forked *syncSandbox
	setup := func(t *testing.T, view api.Sandbox) (local, source, fork string, syncSource, syncFork func(...string) int, out func() string, takeFork func()) {
		t.Helper()
		local, source, sb, syncSource, stdout, stderr := syncFixture(t, base, nil)
		fork = t.TempDir()
		root, err := os.OpenRoot(fork)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = root.Close() })
		forked = &syncSandbox{t: t, root: root}
		stdout, stderr = commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
			switch rest, isFork := strings.CutPrefix(r.URL.Path, "/v1/sandboxes/"+syncForkID); {
			case isFork && rest == "":
				_ = json.NewEncoder(w).Encode(view)
			case isFork:
				r.URL.Path = commandSandbox + rest
				forked.handle(w, r)
			case r.URL.Path == "/v1/sandbox-checkpoints/"+syncCheckpointID:
				_ = json.NewEncoder(w).Encode(api.SandboxCheckpoint{ID: syncCheckpointID, SourceSandboxID: commandSandboxID, CreatedAt: view.CreatedAt})
			default:
				sb.handle(w, r)
			}
		})
		syncFork = func(extra ...string) int {
			stdout.Reset()
			stderr.Reset()
			return main.Run(append([]string{"sandbox", "session", "sync", syncForkID, local, "--to", "/workspace/app"}, extra...))
		}
		if code := syncSource(); code != 0 {
			t.Fatalf("sync the source: %s", stderr)
		}
		takeFork = func() {
			view.CreatedAt = time.Now().Add(time.Millisecond)
			if err := os.CopyFS(filepath.Join(fork, "app"), os.DirFS(filepath.Join(source, "app"))); err != nil {
				t.Fatal(err)
			}
			time.Sleep(5 * time.Millisecond)
		}
		return local, source, fork, syncSource, syncFork, func() string { return stdout.String() + stderr.String() }, takeFork
	}

	fromFork := api.Sandbox{ID: syncForkID, State: "ready", Token: "sandbox-sync-token", ForkedFrom: commandSandboxID}
	fromCheckpoint := api.Sandbox{ID: syncForkID, State: "ready", Token: "sandbox-sync-token", CheckpointID: syncCheckpointID}
	for name, view := range map[string]api.Sandbox{"fork": fromFork, "checkpoint": fromCheckpoint} {
		t.Run(name, func(t *testing.T) {
			local, _, fork, _, syncFork, out, takeFork := setup(t, view)
			takeFork()
			writeFiles(t, local, map[string]string{"a.txt": "ONE\ntwo\nthree\nfour\n", "c.txt": "mine\n"})
			writeFiles(t, fork, map[string]string{"app/a.txt": forkEdit, "app/b.txt": "fork\n"})
			if err := os.Remove(filepath.Join(fork, "app/gone.txt")); err != nil {
				t.Fatal(err)
			}
			if code := syncFork(); code != 0 || !strings.Contains(out(), "compared with the last sync of "+commandSandboxID) {
				t.Fatalf("exit %d: %s", code, out())
			}
			for _, dir := range []string{local, filepath.Join(fork, "app")} {
				if a, b, c := textOf(t, dir, "a.txt"), textOf(t, dir, "b.txt"), textOf(t, dir, "c.txt"); a != "ONE\ntwo\nthree\nFOUR\n" || b != "fork\n" || c != "mine\n" {
					t.Fatalf("%s: %q %q %q", dir, a, b, c)
				}
				if _, err := os.Stat(filepath.Join(dir, "gone.txt")); !os.IsNotExist(err) {
					t.Fatalf("%s: gone.txt was not deleted: %v", dir, err)
				}
			}
			if code := syncFork(); code != 0 || !strings.Contains(out(), "Already in sync") {
				t.Fatalf("second sync %d: %s", code, out())
			}
		})
	}

	t.Run("after a push that failed", func(t *testing.T) {
		local, _, fork, _, syncFork, out, takeFork := setup(t, fromFork)
		takeFork()
		writeFiles(t, local, map[string]string{"c.txt": "mine\n"})
		forked.failSyncs = 1
		if code := syncFork(); code == 0 {
			t.Fatalf("a failed push exited 0: %s", out())
		}
		// The source's contents still merge the edits of both sides.
		writeFiles(t, local, map[string]string{"a.txt": "ONE\ntwo\nthree\nfour\n"})
		writeFiles(t, fork, map[string]string{"app/a.txt": forkEdit})
		if code := syncFork(); code != 0 {
			t.Fatalf("exit %d: %s", code, out())
		}
		for _, dir := range []string{local, filepath.Join(fork, "app")} {
			if a := textOf(t, dir, "a.txt"); a != "ONE\ntwo\nthree\nFOUR\n" {
				t.Fatalf("%s: %q", dir, a)
			}
		}
	})

	t.Run("the source synced again", func(t *testing.T) {
		local, _, fork, syncSource, syncFork, out, takeFork := setup(t, fromFork)
		takeFork()
		writeFiles(t, local, map[string]string{"b.txt": "newer\n", "added.txt": "new\n"})
		if code := syncSource(); code != 0 {
			t.Fatalf("sync the source again: %s", out())
		}
		// b.txt is the older one in the fork: pulling it would undo the edit.
		if code := syncFork(); code != 1 || !strings.Contains(out(), "  b.txt") || strings.Contains(out(), "added.txt") {
			t.Fatalf("exit %d: %s", code, out())
		}
		if textOf(t, local, "b.txt") != "newer\n" || textOf(t, local, "added.txt") != "new\n" {
			t.Fatal("the local files changed")
		}
		if code := syncFork("--on-conflict", "local"); code != 0 {
			t.Fatalf("exit %d: %s", code, out())
		}
		if textOf(t, fork, "app/b.txt") != "newer\n" || textOf(t, fork, "app/added.txt") != "new\n" {
			t.Fatal("the fork did not get the local files")
		}
	})
}
