package main_test

// adr: 20261218140941 — `gregale sandbox session sync` pushes only what
// changed since the last sync, leaves sandbox-only changes, and stops on a
// path both sides changed unless --on-conflict=local.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// syncSandbox is a fake data plane whose workspace directory is dir: it
// answers files:manifest and files:sync with pkg/wsync, as guest-init does.
type syncSandbox struct {
	t      *testing.T
	root   *os.Root
	pushes int
	sent   []string // paths of the last push's request, from its result
}

func (s *syncSandbox) handle(w http.ResponseWriter, r *http.Request) {
	if sandboxCommandRoute(s.t, w, r, "sandbox-sync-token") {
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/files:manifest":
		var req api.SandboxManifestRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path != "app" {
			s.t.Errorf("manifest request %+v, %v", req, err)
		}
		m, err := wsync.NewMatcher(req.Ignore)
		if err != nil {
			s.t.Errorf("ignore patterns: %v", err)
		}
		if _, err := s.root.Stat("app"); err != nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.NewProblem(http.StatusNotFound, api.CodeSandboxEntryNotFound, "Not found", "app does not exist"))
			return
		}
		res, err := wsync.Scan(r.Context(), s.root, "app", wsync.ScanOptions{Matcher: m, Limits: wsync.ScanLimits{MaxEntries: 100}})
		if err != nil {
			s.t.Errorf("scan: %v", err)
		}
		enc := json.NewEncoder(w)
		for _, e := range res.Entries {
			_ = enc.Encode(api.SandboxManifestLine{Path: e.Path, Type: e.Type, Mode: e.Mode, Size: e.Size, Hash: e.Hash})
		}
		_ = enc.Encode(api.SandboxManifestLine{End: &api.SandboxManifestEnd{Entries: len(res.Entries), Bytes: res.Bytes}})
	case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/files:sync":
		s.pushes++
		res, err := wsync.Apply(r.Context(), s.root, r.URL.Query().Get("path"), r.Body,
			wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + uuid.NewString(), MaxEntries: 100, MaxBytes: 1 << 20})
		if err != nil {
			s.t.Errorf("apply: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !res.Applied {
			p := api.NewProblem(http.StatusConflict, api.CodeSandboxSyncConflict, "Sync conflict", "conflict")
			for _, c := range res.Conflicts {
				p.SyncConflicts = append(p.SyncConflicts, api.SandboxSyncConflict(c))
			}
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(p)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxSyncResult{Applied: true, Written: res.Written, Deleted: res.Deleted, Bytes: res.Bytes})
	default:
		s.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSandboxSessionSync(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote := t.TempDir(), t.TempDir()
	writeFiles(t, local, map[string]string{"main.go": "package main", "lib/a.go": "package lib", ".gitignore": "*.log\n",
		"debug.log": "skip", "node_modules/x/i.js": "skip", ".git/HEAD": "skip", ".gregaleignore": "secret.env\n", "secret.env": "skip"})
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	sb := &syncSandbox{t: t, root: root}
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	sync := func(extra ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app"}, extra...))
	}

	// First sync into a directory the sandbox does not have yet.
	if code := sync(); code != 0 {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout.String(), "4 written") {
		t.Fatalf("first sync output: %s", stdout)
	}
	for _, skipped := range []string{"app/debug.log", "app/node_modules", "app/.git", "app/secret.env"} {
		if _, err := root.Stat(skipped); err == nil {
			t.Errorf("%s was synced", skipped)
		}
	}
	// A rerun sends nothing.
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "Already in sync") || sb.pushes != 1 {
		t.Fatalf("rerun exited %d (%d pushes): %s %s", code, sb.pushes, stdout, stderr)
	}
	// Local edit + delete, and a sandbox-only change that is left alone.
	writeFiles(t, local, map[string]string{"main.go": "package main // v2"})
	if err := os.Remove(filepath.Join(local, "lib/a.go")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, remote, map[string]string{"app/generated.txt": "made in the sandbox"})
	if code := sync("--dry-run"); code != 0 || !strings.Contains(stdout.String(), "Would sync") || sb.pushes != 1 {
		t.Fatalf("dry run exited %d: %s %s", code, stdout, stderr)
	}
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "1 written, 1 deleted") ||
		!strings.Contains(stdout.String(), "1 path(s) changed only in the sandbox") {
		t.Fatalf("second sync exited %d: %s %s", code, stdout, stderr)
	}
	if got, _ := root.ReadFile("app/main.go"); string(got) != "package main // v2" {
		t.Fatalf("main.go = %q", got)
	}
	if _, err := root.Stat("app/generated.txt"); err != nil {
		t.Fatal("the sandbox-only file was removed")
	}
	// Both sides change main.go: the sync stops and changes nothing.
	writeFiles(t, local, map[string]string{"main.go": "local v3", "new.go": "new"})
	writeFiles(t, remote, map[string]string{"app/main.go": "sandbox v3"})
	if code := sync(); code != 1 || !strings.Contains(stderr.String(), "main.go (changed on both sides)") {
		t.Fatalf("conflicting sync exited %d: %s %s", code, stdout, stderr)
	}
	if _, err := root.Stat("app/new.go"); err == nil {
		t.Fatal("a conflicting sync still sent other files")
	}
	// --on-conflict=local keeps the local version.
	if code := sync("--on-conflict", "local"); code != 0 {
		t.Fatalf("forced sync exited %d: %s %s", code, stdout, stderr)
	}
	if got, _ := root.ReadFile("app/main.go"); string(got) != "local v3" {
		t.Fatalf("forced main.go = %q", got)
	}
}

func TestSandboxSessionSyncJSONConflict(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote := t.TempDir(), t.TempDir()
	writeFiles(t, local, map[string]string{"a.txt": "local"})
	writeFiles(t, remote, map[string]string{"app/a.txt": "remote"})
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	sb := &syncSandbox{t: t, root: root}
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	code := main.Run([]string{"--json", "sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app"})
	if code != 1 || sb.pushes != 0 {
		t.Fatalf("exited %d after %d pushes: %s %s", code, sb.pushes, stdout, stderr)
	}
	var p api.Problem
	if err := json.Unmarshal([]byte(strings.TrimSpace(stderr.String()+stdout.String())), &p); err != nil {
		t.Fatalf("output %q %q: %v", stdout, stderr, err)
	}
	if p.Code != api.CodeSandboxSyncConflict || len(p.SyncConflicts) != 1 || p.SyncConflicts[0].Base != wsync.Absent {
		t.Fatalf("problem = %+v", p)
	}
}
