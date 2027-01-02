package main_test

// adr: 20261218140941 — `gregale sandbox session sync` pushes only what
// changed since the last sync, leaves sandbox-only changes, and stops on a
// path both sides changed unless --on-conflict=local.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// syncSandbox is a fake data plane whose workspace directory is dir: it
// answers files:manifest and files:sync with pkg/wsync, as guest-init does.
type syncSandbox struct {
	t       *testing.T
	root    *os.Root
	pushes  int
	fetches int
	// chunks: what chunks-put stored and chunks-get sent; failPuts cuts
	// that many puts short after their first chunk.
	index      *wsync.ChunkIndex
	chunkPuts  int
	chunksPut  int
	chunksSent int
	failPuts   int
	chunked    bool
	// watch: manifests counts syncs; watchEvents feeds files:watch, which
	// must be passive.
	manifests   atomic.Int32
	watchEvents chan string
	// extraManifest are lines a tampered guest adds to every manifest;
	// onFetch runs before a fetch is answered; failSyncs fails that many
	// pushes before applying them.
	noDirs        bool // a session from before directory lists
	extraManifest []api.SandboxManifestLine
	onFetch       func()
	failSyncs     int
	// loseAnswers applies that many pushes and answers them with a 502.
	loseAnswers int
	// failNextPush fails the next push, set from a test while a watch runs.
	failNextPush atomic.Bool
}

func (s *syncSandbox) chunkSource(store *wsync.ChunkStore) wsync.ChunkSource {
	return func(h string) ([]byte, bool) {
		if data, ok := store.Get(h); ok {
			return data, true
		}
		return s.index.Read(s.root, h)
	}
}

func (s *syncSandbox) store() *wsync.ChunkStore {
	if s.index == nil {
		s.index = wsync.NewChunkIndex(1 << 16)
	}
	store, err := wsync.OpenChunkStore(s.root, wsync.ChunkStoreDir)
	if err != nil {
		s.t.Fatalf("chunk store: %v", err)
	}
	return store
}

func (s *syncSandbox) handleChunks(w http.ResponseWriter, r *http.Request) bool {
	base := r.URL.Query().Get("path")
	switch r.URL.Path {
	case commandSandbox + "/files:chunks-missing":
		store := s.store()
		var in struct{ Hashes, Sources []string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			s.t.Errorf("chunks-missing: %v", err)
		}
		for _, src := range in.Sources {
			_, _ = s.index.AddFile(s.root, base+"/"+src)
		}
		out := []string{}
		for _, h := range in.Hashes {
			if _, ok := s.chunkSource(store)(h); !ok {
				out = append(out, h)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string][]string{"missing": out})
	case commandSandbox + "/files:chunks-put":
		store := s.store()
		s.chunkPuts++
		cut := s.failPuts > 0
		n, err := wsync.ReadChunks(r.Body, 4096, func(h string, data []byte) error {
			if cut && s.chunksPut > 0 {
				return errors.New("connection reset")
			}
			s.chunksPut++
			return store.Put(h, data)
		})
		if cut {
			s.failPuts--
			http.Error(w, `{"status":503,"code":"unavailable"}`, http.StatusServiceUnavailable)
			return true
		}
		if err != nil {
			s.t.Errorf("chunks-put: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"stored": n})
	case commandSandbox + "/files:chunks-get":
		store := s.store()
		data, _ := io.ReadAll(r.Body)
		hashes := strings.Fields(string(data))
		s.chunksSent += len(hashes)
		if err := wsync.WriteChunks(w, hashes, s.chunkSource(store)); err != nil {
			s.t.Errorf("chunks-get: %v", err)
		}
	default:
		return false
	}
	return true
}

func (s *syncSandbox) handle(w http.ResponseWriter, r *http.Request) {
	if sandboxCommandRoute(s.t, w, r, "sandbox-sync-token") {
		return
	}
	if r.Method == http.MethodPost && s.handleChunks(w, r) {
		return
	}
	if s.handleGit(w, r) {
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == commandSandbox+"/files:watch":
		q := r.URL.Query()
		if q.Get("passive") != "true" || q.Get("recursive") != "true" || q.Get("path") != "app" {
			s.t.Errorf("watch query %v", q)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "event: ready\ndata: {}\n\n")
		fl.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case name := <-s.watchEvents:
				_, _ = fmt.Fprintf(w, "event: change\ndata: {\"name\":%q,\"type\":\"write\"}\n\n", name)
				fl.Flush()
			}
		}
	case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/files:manifest":
		s.manifests.Add(1)
		var req api.SandboxManifestRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.Path != "app" && req.Path != ".") {
			s.t.Errorf("manifest request %+v, %v", req, err)
		}
		m, err := wsync.NewMatcher(req.Ignore)
		if err != nil {
			s.t.Errorf("ignore patterns: %v", err)
		}
		if _, err := s.root.Stat(req.Path); err != nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.NewProblem(http.StatusNotFound, api.CodeSandboxEntryNotFound, "Not found", "app does not exist"))
			return
		}
		res, err := wsync.Scan(r.Context(), s.root, req.Path, wsync.ScanOptions{Matcher: m, Dirs: req.Dirs && !s.noDirs, Limits: wsync.ScanLimits{MaxEntries: 100}})
		if r.Context().Err() != nil {
			return // the command ended, or was stopped, during its sync
		}
		if err != nil {
			s.t.Errorf("scan: %v", err)
		}
		enc := json.NewEncoder(w)
		for _, e := range res.Entries {
			_ = enc.Encode(api.SandboxManifestLine{Path: e.Path, Type: e.Type, Mode: e.Mode, Size: e.Size, Hash: e.Hash})
		}
		for _, p := range res.Dirs.List() {
			_ = enc.Encode(api.SandboxManifestLine{Path: p, Type: wsync.TypeDir})
		}
		for _, l := range s.extraManifest {
			_ = enc.Encode(l)
		}
		_ = enc.Encode(api.SandboxManifestLine{End: &api.SandboxManifestEnd{Entries: len(res.Entries), Bytes: res.Bytes, Dirs: res.Dirs != nil}})
	case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/files:fetch":
		s.fetches++
		data, _ := io.ReadAll(r.Body)
		paths := strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' }) // one path per line, as in the guest
		if s.onFetch != nil {
			s.onFetch()
		}
		w.Header().Set("Content-Type", "application/gzip")
		opts := wsync.FetchOptions{MaxBytes: 1 << 30}
		if r.URL.Query().Get("chunked") == "true" {
			s.chunked = true
			s.store()
			opts.Index = s.index
		}
		if err := wsync.WriteFetchStream(w, s.root, r.URL.Query().Get("path"), paths, opts); err != nil {
			s.t.Errorf("fetch: %v", err)
		}
	case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/files:sync":
		s.pushes++
		if s.failNextPush.CompareAndSwap(true, false) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the connection dropped"))
			return
		}
		if s.failSyncs > 0 {
			s.failSyncs--
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(api.NewProblem(http.StatusBadRequest, "sandbox_invalid_request", "Bad request", "the push was cut off"))
			return
		}
		res, err := wsync.Apply(r.Context(), s.root, r.URL.Query().Get("path"), r.Body,
			wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + uuid.NewString(), MaxEntries: 1000, MaxBytes: 1 << 30,
				Chunks: s.chunkSource(s.store())})
		if err != nil && !errors.As(err, new(*wsync.ApplyError)) {
			s.t.Errorf("apply: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var missing *wsync.ApplyError
		if errors.As(err, &missing) && missing.Code == wsync.ApplyCodeMissingChunk {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(api.NewProblem(http.StatusConflict, api.CodeSandboxSyncMissingChunks, "Missing chunks", err.Error()))
			return
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(api.NewProblem(http.StatusBadRequest, "sandbox_invalid_request", "Sync refused", err.Error()))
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
		if s.loseAnswers > 0 {
			s.loseAnswers--
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the connection dropped"))
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxSyncResult{Applied: true, Written: res.Written, Deleted: res.Deleted, Bytes: res.Bytes})
	default:
		s.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

// workspacePath maps a /workspace path to the fake's directory.
func (s *syncSandbox) workspacePath(p string) string {
	if rest, ok := strings.CutPrefix(p, "/workspace"); ok {
		return filepath.Join(s.root.Name(), filepath.FromSlash(rest))
	}
	return p
}

// handleGit runs /exec commands on this machine with /workspace mapped to
// the fake's directory, and writes PUT /files there: enough for the git
// fast path's scripts.
func (s *syncSandbox) handleGit(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/exec":
		var req struct {
			Cmd     []string `json:"cmd"`
			Workdir string   `json:"workdir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Cmd) == 0 {
			s.t.Errorf("exec request %+v, %v", req, err)
			return true
		}
		args := make([]string, len(req.Cmd))
		for i, a := range req.Cmd {
			args[i] = a
			if i > 3 { // the script's arguments, after sh -c SCRIPT sh
				args[i] = s.workspacePath(a)
			}
		}
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = s.workspacePath(req.Workdir)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		code := 0
		if err := cmd.Run(); err != nil {
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				s.t.Errorf("exec: %v", err)
			}
			code = 1
			if exitErr != nil {
				code = exitErr.ExitCode()
			}
		}
		_ = json.NewEncoder(w).Encode(api.SandboxForegroundExecResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: code})
	case r.Method == http.MethodPut && r.URL.Path == commandSandbox+"/files":
		data, _ := io.ReadAll(r.Body)
		if err := os.WriteFile(s.workspacePath(r.URL.Query().Get("path")), data, 0o600); err != nil {
			s.t.Errorf("write: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]int{"bytes": len(data)})
	default:
		return false
	}
	return true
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
		return main.Run(append([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app", "--direction", "push"}, extra...))
	}

	// First sync into a directory the sandbox does not have yet.
	if code := sync(); code != 0 {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout.String(), "To the sandbox: 4 written") {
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
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "To the sandbox: 1 written, 1 deleted") ||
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

func TestSandboxSessionSyncBothWays(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote := t.TempDir(), t.TempDir()
	writeFiles(t, local, map[string]string{"main.go": "v1", "shared.txt": "same"})
	writeFiles(t, remote, map[string]string{"app/shared.txt": "same", "app/out/report.txt": "from the sandbox"})
	if err := os.Symlink("../../../etc/passwd", filepath.Join(remote, "app/evil")); err != nil {
		t.Fatal(err)
	}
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
	// A link out of the tree from the sandbox is refused, and nothing is pushed.
	if code := sync(); code == 0 || sb.pushes != 0 || !strings.Contains(stderr.String(), "outside the synced directory") {
		t.Fatalf("evil link sync exited %d after %d pushes: %s %s", code, sb.pushes, stdout, stderr)
	}
	if err := root.Remove("app/evil"); err != nil {
		t.Fatal(err)
	}
	// First two-way sync: main.go goes up, report.txt comes down.
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "To the sandbox: 1 written") ||
		!strings.Contains(stdout.String(), "From the sandbox: 1 written") {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "out/report.txt")); string(got) != "from the sandbox" {
		t.Fatalf("pulled report = %q", got)
	}
	// The sandbox deletes shared.txt and edits main.go; a pull-only sync
	// brings both and leaves a local-only edit.
	if err := root.Remove("app/shared.txt"); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, remote, map[string]string{"app/main.go": "v2 from sandbox"})
	writeFiles(t, local, map[string]string{"local-only.txt": "mine"})
	if code := sync("--direction", "pull"); code != 0 || !strings.Contains(stdout.String(), "From the sandbox: 1 written, 1 deleted") ||
		!strings.Contains(stdout.String(), "1 path(s) changed only here") {
		t.Fatalf("pull exited %d: %s %s", code, stdout, stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "main.go")); string(got) != "v2 from sandbox" {
		t.Fatalf("pulled main.go = %q", got)
	}
	if _, err := os.Stat(filepath.Join(local, "shared.txt")); !os.IsNotExist(err) {
		t.Fatal("the sandbox's delete was not pulled")
	}
	// Both sides edit main.go: remote wins with --on-conflict=remote.
	writeFiles(t, local, map[string]string{"main.go": "v3 local"})
	writeFiles(t, remote, map[string]string{"app/main.go": "v3 sandbox"})
	if code := sync(); code != 1 {
		t.Fatalf("conflict exited %d: %s %s", code, stdout, stderr)
	}
	if code := sync("--on-conflict", "remote"); code != 0 {
		t.Fatalf("remote wins exited %d: %s %s", code, stdout, stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "main.go")); string(got) != "v3 sandbox" {
		t.Fatalf("remote-wins main.go = %q", got)
	}
	// keep-both: local stays at the path, the sandbox's version lands beside
	// it on both sides.
	writeFiles(t, local, map[string]string{"main.go": "v4 local"})
	writeFiles(t, remote, map[string]string{"app/main.go": "v4 sandbox"})
	if code := sync("--on-conflict", "keep-both"); code != 0 || !strings.Contains(stdout.String(), "Kept both versions of main.go") {
		t.Fatalf("keep-both exited %d: %s %s", code, stdout, stderr)
	}
	for dir, want := range map[string]string{local: "v4 local", filepath.Join(remote, "app"): "v4 local"} {
		if got, _ := os.ReadFile(filepath.Join(dir, "main.go")); string(got) != want {
			t.Errorf("%s main.go = %q", dir, got)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "main.go.remote-conflict")); string(got) != "v4 sandbox" {
			t.Errorf("%s conflict copy = %q", dir, got)
		}
	}
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "Already in sync") {
		t.Fatalf("after keep-both exited %d: %s %s", code, stdout, stderr)
	}
}

// TestSandboxSessionSyncChunks: a large file travels as chunks; an edit in
// its middle sends only the chunks around it, both ways, and an upload cut
// short resumes without sending again what arrived.
func TestSandboxSessionSyncChunks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	main.SetSandboxSyncRetryDelayForTest(t, 0)
	local, remote := t.TempDir(), t.TempDir()
	big := make([]byte, 2<<20)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range big {
		big[i] = byte(rng.Uint32())
	}
	writeFiles(t, local, map[string]string{"data.bin": string(big)})
	if err := os.MkdirAll(filepath.Join(remote, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	sb := &syncSandbox{t: t, root: root, failPuts: 1}
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	sync := func(extra ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app"}, extra...))
	}
	// First push: every chunk goes, the cut-short put resumes after its first chunk.
	if code := sync(); code != 0 || !strings.Contains(stderr.String(), "retrying") || sb.chunkPuts < 2 {
		t.Fatalf("first sync exited %d after %d puts: %s %s", code, sb.chunkPuts, stdout, stderr)
	}
	total := sb.chunksPut
	if got, _ := os.ReadFile(filepath.Join(remote, "app/data.bin")); string(got) != string(big) {
		t.Fatal("pushed file differs")
	}
	// A local edit in the middle sends a few chunks, not the file.
	edited := append(append(append([]byte{}, big[:1<<20]...), []byte("local insert")...), big[1<<20:]...)
	writeFiles(t, local, map[string]string{"data.bin": string(edited)})
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "already there") {
		t.Fatalf("delta push exited %d: %s %s", code, stdout, stderr)
	}
	if sent := sb.chunksPut - total; sent == 0 || sent > 3 {
		t.Fatalf("delta push sent %d of %d chunks", sent, total)
	}
	if got, _ := os.ReadFile(filepath.Join(remote, "app/data.bin")); string(got) != string(edited) {
		t.Fatal("delta-pushed file differs")
	}
	// A sandbox edit comes back as a few chunks too.
	pulled := append([]byte("sandbox header "), edited...)
	writeFiles(t, remote, map[string]string{"app/data.bin": string(pulled)})
	if code := sync(); code != 0 || !sb.chunked || !strings.Contains(stdout.String(), "From the sandbox: 1 written") {
		t.Fatalf("delta pull exited %d: %s %s", code, stdout, stderr)
	}
	if sb.chunksSent == 0 || sb.chunksSent > 3 {
		t.Fatalf("delta pull fetched %d chunks", sb.chunksSent)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "data.bin")); string(got) != string(pulled) {
		t.Fatal("pulled file differs")
	}
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "Already in sync") {
		t.Fatalf("final sync exited %d: %s %s", code, stdout, stderr)
	}
}

// A directory that can be read again is watched, also when a sync for
// another reason reads it before the retry of unreadable paths does: macOS
// says nothing when its mode changes.
func TestSandboxSessionSyncWatchDirectoryReadByAnotherSync(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote := t.TempDir(), t.TempDir()
	writeFiles(t, local, map[string]string{"a.txt": "a"})
	if err := os.MkdirAll(filepath.Join(remote, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	sb := &syncSandbox{t: t, root: root, watchEvents: make(chan string, 8)}
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{}, 8)
	main.SetSandboxSyncWatchForTest(t, ctx, func() { ready <- struct{}{} })
	done := make(chan int, 1)
	go func() {
		done <- main.Run([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app", "--watch"})
	}()
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s: %s %s", what, stdout, stderr)
			}
		}
	}
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatalf("the remote watch never opened: %s %s", stdout, stderr)
	}
	waitFor("the sync on the watch opening", func() bool { return sb.manifests.Load() >= 2 })
	// Made while watching: found unreadable at the start, it would have the
	// watch rescan on a timer instead. The file saved after it shows that a
	// scan has met it.
	shut := filepath.Join(local, "shut")
	if err := os.Mkdir(shut, 0); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, local, map[string]string{"b.txt": "b"})
	waitFor("the edit beside the locked directory", func() bool {
		_, err := os.Stat(filepath.Join(remote, "app/b.txt"))
		return err == nil
	})
	time.Sleep(200 * time.Millisecond) // that sync's own last scan
	if err := os.Chmod(shut, 0o755); err != nil {
		t.Fatal(err)
	}
	sb.watchEvents <- "nothing.txt"
	waitFor("the opened directory", func() bool {
		info, err := os.Stat(filepath.Join(remote, "app/shut"))
		return err == nil && info.IsDir()
	})
	writeFiles(t, shut, map[string]string{"in.txt": "in"})
	waitFor("a file saved in the opened directory", func() bool {
		got, err := os.ReadFile(filepath.Join(remote, "app/shut/in.txt"))
		return err == nil && string(got) == "in"
	})
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the watch did not stop")
	}
}

// TestSandboxSessionSyncWatch: --watch pushes a local change, ignores the
// sandbox's echo of it, pulls a sandbox change, and keeps only a passive
// watch open.
func TestSandboxSessionSyncWatch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote := t.TempDir(), t.TempDir()
	writeFiles(t, local, map[string]string{"a.txt": "a"})
	if err := os.MkdirAll(filepath.Join(remote, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// midSync, once set, saves a local file while the next fetch is served.
	var midSync atomic.Bool
	sb := &syncSandbox{t: t, root: root, watchEvents: make(chan string, 8), onFetch: func() {
		if midSync.CompareAndSwap(true, false) {
			_ = os.WriteFile(filepath.Join(local, "during.txt"), []byte("saved mid-sync"), 0o644)
		}
	}}
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{}, 8)
	main.SetSandboxSyncWatchForTest(t, ctx, func() { ready <- struct{}{} })
	done := make(chan int, 1)
	go func() {
		done <- main.Run([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app", "--watch"})
	}()
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s: %s %s", what, stdout, stderr)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	hasFile := func(p, want string) func() bool {
		return func() bool { got, err := os.ReadFile(p); return err == nil && string(got) == want }
	}
	waitFor("the first push", hasFile(filepath.Join(remote, "app/a.txt"), "a"))
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatalf("the remote watch never opened: %s %s", stdout, stderr)
	}
	// Nothing heard the sandbox until now: the watch opening syncs once.
	waitFor("the sync on the watch opening", func() bool { return sb.manifests.Load() >= 2 })
	// A local change is pushed.
	writeFiles(t, local, map[string]string{"b.txt": "b"})
	waitFor("the local change to reach the sandbox", hasFile(filepath.Join(remote, "app/b.txt"), "b"))
	// The sandbox's watch reports the push: an echo, which syncs nothing.
	time.Sleep(100 * time.Millisecond)
	before := sb.manifests.Load()
	sb.watchEvents <- "b.txt"
	time.Sleep(300 * time.Millisecond)
	if after := sb.manifests.Load(); after != before {
		t.Fatalf("the push's echo ran %d more syncs", after-before)
	}
	// A sandbox change comes down.
	writeFiles(t, remote, map[string]string{"app/c.txt": "from the sandbox"})
	sb.watchEvents <- "c.txt"
	waitFor("the sandbox change to arrive", hasFile(filepath.Join(local, "c.txt"), "from the sandbox"))
	// A local edit saved while a sync runs is pushed by the next one.
	midSync.Store(true)
	writeFiles(t, remote, map[string]string{"app/d.txt": "d"})
	sb.watchEvents <- "d.txt"
	waitFor("the edit saved mid-sync to reach the sandbox", hasFile(filepath.Join(remote, "app/during.txt"), "saved mid-sync"))
	// A push that fails (a dropped connection) is tried again.
	sb.failNextPush.Store(true)
	writeFiles(t, local, map[string]string{"e.txt": "after a failure"})
	waitFor("the edit whose push failed to reach the sandbox", hasFile(filepath.Join(remote, "app/e.txt"), "after a failure"))
	if sb.failNextPush.Load() {
		t.Fatal("the push never failed: the test did not test a retry")
	}
	// What could not be read syncs once it can be.
	if os.Geteuid() != 0 {
		writeFiles(t, local, map[string]string{"locked.txt": "l"})
		waitFor("the file to lock", hasFile(filepath.Join(remote, "app/locked.txt"), "l"))
		locked, shut := filepath.Join(local, "locked2.txt"), filepath.Join(local, "shut")
		for p, mk := range map[string]func(string) error{
			locked: func(p string) error { return os.WriteFile(p, []byte("l"), 0) },
			shut:   func(p string) error { return os.Mkdir(p, 0) },
		} {
			if err := mk(p); err != nil {
				t.Fatal(err)
			}
		}
		writeFiles(t, local, map[string]string{"f.txt": "beside locked ones"})
		waitFor("the edit beside locked files", hasFile(filepath.Join(remote, "app/f.txt"), "beside locked ones"))
		if err := os.Chmod(locked, 0o644); err != nil {
			t.Fatal(err)
		}
		waitFor("the unlocked file", hasFile(filepath.Join(remote, "app/locked2.txt"), "l"))
		if err := os.Chmod(shut, 0o755); err != nil {
			t.Fatal(err)
		}
		waitFor("the opened directory", func() bool {
			info, err := os.Stat(filepath.Join(remote, "app/shut"))
			return err == nil && info.IsDir()
		})
		writeFiles(t, shut, map[string]string{"in.txt": "in"})
		waitFor("a file saved in the opened directory", hasFile(filepath.Join(remote, "app/shut/in.txt"), "in"))
	}
	// Deleting many files is held, while other changes keep syncing; a
	// one-time sync with --allow-deletes then makes the deletes.
	writeFiles(t, local, bulkFiles("bulk", 30))
	waitFor("the bulk files to reach the sandbox", func() bool { return countFiles(t, filepath.Join(remote, "app/bulk")) == 30 })
	if err := os.RemoveAll(filepath.Join(local, "bulk")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, local, map[string]string{"g.txt": "beside held deletes"})
	waitFor("the edit beside the held deletes", hasFile(filepath.Join(remote, "app/g.txt"), "beside held deletes"))
	if n := countFiles(t, filepath.Join(remote, "app/bulk")); n != 30 {
		t.Fatalf("the watch deleted files it should hold: %d left", n)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("watch exited %d: %s %s", code, stdout, stderr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watch did not stop")
	}
}

// TestSandboxSessionSyncGitFastPath: a first sync of a repository lets the
// sandbox fetch origin's commit and sends only local changes; local
// commits follow as a bundle, so the sandbox's HEAD, branch and status
// match the local repository's.
// gitSyncRepos makes an origin with one commit and a local clone holding a
// committed change, an untracked file and an ignored one.
func gitSyncRepos(t *testing.T) (string, func(dir string, args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
		// A fetch starts maintenance in the background, which may still
		// write to a repository while the test removes it.
		"GIT_CONFIG_COUNT": "2", "GIT_CONFIG_KEY_0": "gc.auto", "GIT_CONFIG_VALUE_0": "0",
		"GIT_CONFIG_KEY_1": "maintenance.auto", "GIT_CONFIG_VALUE_1": "false"} {
		t.Setenv(k, v)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "init.defaultBranch=main", "-c", "protocol.file.allow=always"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	work := t.TempDir()
	origin := filepath.Join(t.TempDir(), "origin.git")
	git(work, "init", "--bare", origin)
	git(origin, "config", "uploadpack.allowReachableSHA1InWant", "true")
	seed := filepath.Join(work, "seed")
	git(work, "clone", "file://"+origin, seed)
	writeFiles(t, seed, map[string]string{"a.txt": "a1", "b.txt": "b", "src/c.txt": "c", ".gitignore": "*.log\n"})
	git(seed, "add", ".")
	git(seed, "commit", "-qm", "seed")
	git(seed, "push", "-q", "origin", "HEAD:main")
	local := filepath.Join(work, "local")
	git(work, "clone", "-q", "file://"+origin, local)
	writeFiles(t, local, map[string]string{"a.txt": "a2"})
	git(local, "commit", "-qam", "local change")
	writeFiles(t, local, map[string]string{"u.txt": "untracked", "debug.log": "ignored"})
	return local, git
}

func TestSandboxSessionSyncGitFastPath(t *testing.T) {
	local, git := gitSyncRepos(t)
	remote := t.TempDir()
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
	if code := sync("--json"); code != 0 {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	var report struct {
		Pushed struct{ Written int } `json:"pushed"`
		Git    struct{ Fetched, Head, Branch, Note string }
	}
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatalf("report %q: %v", stdout, err)
	}
	head := git(local, "rev-parse", "HEAD")
	if report.Git.Fetched != git(local, "rev-parse", "origin/main") || report.Git.Head != head || report.Git.Branch != "main" || report.Git.Note != "" {
		t.Fatalf("git report = %+v (stderr %s)", report.Git, stderr)
	}
	if report.Pushed.Written != 2 { // a.txt and u.txt; b.txt, src/c.txt and .gitignore came from origin
		t.Fatalf("pushed %d files, want 2", report.Pushed.Written)
	}
	app := filepath.Join(remote, "app")
	if got := git(app, "rev-parse", "HEAD"); got != head {
		t.Fatalf("sandbox HEAD = %s, want %s", got, head)
	}
	if got := git(app, "status", "--porcelain"); got != "?? u.txt" {
		t.Fatalf("sandbox status = %q", got)
	}
	// A later local commit travels as a bundle.
	git(local, "add", "u.txt")
	git(local, "commit", "-qm", "track u")
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "Sandbox Git HEAD: main at") {
		t.Fatalf("second sync exited %d: %s %s", code, stdout, stderr)
	}
	if got := git(app, "rev-parse", "HEAD"); got != git(local, "rev-parse", "HEAD") {
		t.Fatalf("sandbox HEAD after the bundle = %s", got)
	}
	if got := git(app, "status", "--porcelain"); got != "" {
		t.Fatalf("sandbox status after the bundle = %q", got)
	}
	// A sandbox commit of its own keeps its history; the files still sync.
	git(app, "commit", "-q", "--allow-empty", "-m", "sandbox's own")
	writeFiles(t, local, map[string]string{"b.txt": "b2"})
	git(local, "commit", "-qam", "b2")
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "the sandbox keeps its HEAD") {
		t.Fatalf("diverged sync exited %d: %s %s", code, stdout, stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(app, "b.txt")); string(got) != "b2" {
		t.Fatalf("b.txt = %q", got)
	}
}

// A sync stopped after the git fast path (here, by a failed push) keeps the
// fetched commit as its base: the rerun sends the local changes instead of
// reporting each as added on both sides.
func TestSandboxSessionSyncGitFastPathKeepsBaseOnFailure(t *testing.T) {
	local, _ := gitSyncRepos(t)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	sb := &syncSandbox{t: t, root: root, failSyncs: 1}
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	sync := func() int {
		stdout.Reset()
		stderr.Reset()
		return main.Run([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app"})
	}
	if code := sync(); code == 0 {
		t.Fatalf("a sync whose push failed exited 0: %s", stdout)
	}
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "To the sandbox: 2 written") {
		t.Fatalf("rerun exited %d: %s %s", code, stdout, stderr)
	}
	if got, _ := root.ReadFile("app/a.txt"); string(got) != "a2" {
		t.Fatalf("a.txt = %q", got)
	}
}

// A pull never writes what a tampered sandbox's manifest names outside
// what the local side would list: .git, staging names, ignored paths.
func TestSandboxSessionSyncDropsUntrustedManifestEntries(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote := t.TempDir(), t.TempDir()
	writeFiles(t, local, map[string]string{".gitignore": "*.log\n"})
	writeFiles(t, remote, map[string]string{"app/real.txt": "real", "app/.gitignore": "*.log\n"})
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	hash := strings.Repeat("ab", 32)
	sb := &syncSandbox{t: t, root: root, extraManifest: []api.SandboxManifestLine{
		{Path: ".git/hooks/post-checkout", Type: wsync.TypeFile, Mode: 0o755, Size: 4, Hash: hash},
		{Path: ".GIT/hooks/post-checkout", Type: wsync.TypeFile, Mode: 0o755, Size: 4, Hash: hash},
		{Path: "sub/" + wsync.StagingPrefix + "0f8fad5b-d9cb-469f-a165-70867728950e/0", Type: wsync.TypeFile, Mode: 0o644, Size: 4, Hash: hash},
		{Path: wsync.StagingPrefix + "chunks/x", Type: wsync.TypeFile, Mode: 0o644, Size: 4, Hash: hash},
		{Path: "debug.log", Type: wsync.TypeFile, Mode: 0o644, Size: 4, Hash: hash},
	}}
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	code := main.Run([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app", "--direction", "pull"})
	if code != 0 {
		t.Fatalf("pull exited %d: %s %s", code, stdout, stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "real.txt")); string(got) != "real" {
		t.Fatalf("real.txt = %q", got)
	}
	for _, p := range []string{".git", ".GIT", "sub", wsync.StagingPrefix + "chunks", "debug.log"} {
		if _, err := os.Lstat(filepath.Join(local, p)); err == nil {
			t.Errorf("the pull wrote %s", p)
		}
	}
}

// A sandbox that lists more entries than a scan may hold is refused rather
// than read into memory.
func TestSandboxSessionSyncRefusesAnEndlessManifest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote := t.TempDir(), t.TempDir()
	writeFiles(t, remote, map[string]string{"app/real.txt": "real"})
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	hash := strings.Repeat("ab", 32)
	sb := &syncSandbox{t: t, root: root}
	for i := range 8 {
		sb.extraManifest = append(sb.extraManifest, api.SandboxManifestLine{Path: fmt.Sprintf("x%d", i), Type: wsync.TypeFile, Mode: 0o644, Size: 4, Hash: hash})
	}
	main.SetSandboxSyncManifestMaxForTest(t, 4)
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	code := main.Run([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app", "--direction", "pull"})
	if code == 0 || !strings.Contains(stderr.String(), "listed more than 4 entries") {
		t.Fatalf("sync exited %d: %s %s", code, stdout, stderr)
	}
	if _, err := os.Lstat(filepath.Join(local, "real.txt")); err == nil {
		t.Fatal("the sync wrote files from a manifest it refused")
	}
}

// A pull-only sync sends no local files, so the sandbox's HEAD stays where
// the last sync left it: moved to a new local commit, the sandbox's tree
// would show that commit's changes as reverted.
func TestSandboxSessionSyncPullKeepsTheSandboxGitHead(t *testing.T) {
	local, git := gitSyncRepos(t)
	remote := t.TempDir()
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
	if code := sync(); code != 0 {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	app := filepath.Join(remote, "app")
	head := git(app, "rev-parse", "HEAD")
	writeFiles(t, local, map[string]string{"b.txt": "b2"})
	git(local, "commit", "-qam", "b2")
	if code := sync("--direction", "pull"); code != 0 {
		t.Fatalf("pull exited %d: %s %s", code, stdout, stderr)
	}
	if got := git(app, "rev-parse", "HEAD"); got != head {
		t.Fatalf("a pull moved the sandbox HEAD to %s", got)
	}
	if got := git(app, "status", "--porcelain"); got != "?? u.txt" { // as the first sync left it
		t.Fatalf("sandbox status after a pull = %q", got)
	}
	// The next sync both ways sends b.txt and the commit with it.
	if code := sync(); code != 0 {
		t.Fatalf("sync exited %d: %s %s", code, stdout, stderr)
	}
	if got := git(app, "rev-parse", "HEAD"); got != git(local, "rev-parse", "HEAD") {
		t.Fatalf("sandbox HEAD after the push = %s", got)
	}
}

// A pull that meets a local delete made meanwhile reports the conflict the
// right way round: deleted here, changed in the sandbox.
func TestSandboxSessionSyncPullConflictSides(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote := t.TempDir(), t.TempDir()
	writeFiles(t, local, map[string]string{"x.txt": "v1"})
	writeFiles(t, remote, map[string]string{"app/x.txt": "v1"})
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	sb := &syncSandbox{t: t, root: root}
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	sync := func(args ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append(args, "sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app"))
	}
	if code := sync(); code != 0 {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	writeFiles(t, remote, map[string]string{"app/x.txt": "v2"})
	sb.onFetch = func() { _ = os.Remove(filepath.Join(local, "x.txt")) }
	if code := sync("--json"); code != 1 {
		t.Fatalf("sync exited %d: %s %s", code, stdout, stderr)
	}
	var p api.Problem
	if err := json.Unmarshal([]byte(strings.TrimSpace(stderr.String())), &p); err != nil {
		t.Fatalf("output %q: %v", stderr, err)
	}
	if len(p.SyncConflicts) != 1 {
		t.Fatalf("conflicts = %+v", p.SyncConflicts)
	}
	c := p.SyncConflicts[0]
	if c.Path != "x.txt" || c.Local != wsync.Absent || c.Remote == wsync.Absent || c.Remote == c.Base {
		t.Fatalf("conflict = %+v, want deleted here and changed in the sandbox", c)
	}
}

// syncFixture is a sandbox whose /workspace/app is remote, synced with local.
func syncFixture(t *testing.T, localFiles, remoteFiles map[string]string) (local, remote string, sb *syncSandbox, sync func(...string) int, stdout, stderr *bytes.Buffer) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote = t.TempDir(), t.TempDir()
	writeFiles(t, local, localFiles)
	writeFiles(t, remote, remoteFiles)
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	sb = &syncSandbox{t: t, root: root}
	out, errOut := commandSandboxCLI(t, sb.handle)
	sync = func(extra ...string) int {
		out.Reset()
		errOut.Reset()
		return main.Run(append([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app"}, extra...))
	}
	return local, remote, sb, sync, out, errOut
}

// TestSandboxSessionSyncKeepsHashes: hashes are kept between runs, and an
// edit that keeps the size and modification time still syncs.
func TestSandboxSessionSyncKeepsHashes(t *testing.T) {
	local, remote, _, sync, _, stderr := syncFixture(t, map[string]string{"a.txt": "one", "b.txt": "two"}, nil)
	time.Sleep(2100 * time.Millisecond) // hashes of files changed just now are not kept
	if code := sync(); code != 0 {
		t.Fatalf("first sync: %s", stderr)
	}
	kept, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), "*", "*", "gregale", "sync", "*.hashes"))
	if other, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "gregale", "sync", "*.hashes")); len(kept)+len(other) == 0 {
		t.Fatal("the sync kept no hashes")
	}
	file := filepath.Join(local, "a.txt")
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, local, map[string]string{"a.txt": "ONE"})
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if code := sync(); code != 0 {
		t.Fatalf("second sync: %s", stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(remote, "app", "a.txt")); string(got) != "ONE" {
		t.Fatalf("the sandbox holds %q, want the edit", got)
	}
}

// bulkFiles are n files with different contents under dir.
func bulkFiles(dir string, n int) map[string]string {
	out := map[string]string{}
	for i := range n {
		out[fmt.Sprintf("%s/f%02d", dir, i)] = fmt.Sprintf("file %d", i)
	}
	return out
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return len(entries)
}

// TestSandboxSessionSyncStopsBulkDeletes: an emptied directory, on either
// side, does not empty the other one until --allow-deletes.
func TestSandboxSessionSyncStopsBulkDeletes(t *testing.T) {
	for _, side := range []string{"local", "sandbox"} {
		t.Run(side, func(t *testing.T) {
			local, remote, sb, sync, stdout, stderr := syncFixture(t, bulkFiles("src", 20), nil)
			if code := sync(); code != 0 {
				t.Fatalf("first sync: %s", stderr)
			}
			gone, kept := filepath.Join(local, "src"), filepath.Join(remote, "app/src")
			if side == "sandbox" {
				gone, kept = kept, gone
			}
			if err := os.RemoveAll(gone); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, local, map[string]string{"new.txt": "n"})
			pushes := sb.pushes
			if code := sync(); code != 1 || !strings.Contains(stderr.String(), "20 of 20 synced files") || !strings.Contains(stderr.String(), "--allow-deletes") {
				t.Fatalf("code %d: %s", code, stderr)
			}
			if n := countFiles(t, kept); n != 20 || sb.pushes != pushes {
				t.Fatalf("a stopped sync changed something: %d files left, %d pushes", n, sb.pushes-pushes)
			}
			if code := sync("--dry-run"); code != 0 || !strings.Contains(stdout.String(), "needs --allow-deletes") {
				t.Fatalf("dry run %d: %s%s", code, stdout, stderr)
			}
			if code := sync("--json"); code != 1 || !strings.Contains(stderr.String(), api.CodeSandboxSyncBulkDelete) {
				t.Fatalf("json: %s", stderr)
			}
			if code := sync("--allow-deletes"); code != 0 || countFiles(t, kept) != 0 {
				t.Fatalf("allowed sync %d: %s", code, stderr)
			}
			if got, err := os.ReadFile(filepath.Join(remote, "app/new.txt")); err != nil || string(got) != "n" {
				t.Fatalf("the rest did not sync: %q %v", got, err)
			}
		})
	}
}

// TestSandboxSessionSyncRenamedDirectory: a rename moves files, so its
// deletes need no permission.
func TestSandboxSessionSyncRenamedDirectory(t *testing.T) {
	local, remote, _, sync, _, stderr := syncFixture(t, bulkFiles("old", 60), nil)
	if code := sync(); code != 0 {
		t.Fatalf("first sync: %s", stderr)
	}
	if err := os.Rename(filepath.Join(local, "old"), filepath.Join(local, "new")); err != nil {
		t.Fatal(err)
	}
	if code := sync(); code != 0 || countFiles(t, filepath.Join(remote, "app/new")) != 60 || countFiles(t, filepath.Join(remote, "app/old")) != 0 {
		t.Fatalf("rename %d: %s", code, stderr)
	}
}

// TestSandboxSessionSyncRestore: local files a pull replaced or deleted are
// kept, listed and restored; one edited since needs --force, and a restore
// can itself be undone.
func TestSandboxSessionSyncRestore(t *testing.T) {
	local, remote, _, sync, stdout, stderr := syncFixture(t, map[string]string{"edit.txt": "mine", "dir/gone.txt": "precious", "same.txt": "s"}, nil)
	if err := os.Chmod(filepath.Join(local, "dir/gone.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := sync(); code != 0 || strings.Contains(stdout.String(), "undo") {
		t.Fatalf("a push replaces nothing here: %d %s%s", code, stdout, stderr)
	}
	writeFiles(t, remote, map[string]string{"app/edit.txt": "agent"})
	if err := os.Remove(filepath.Join(remote, "app/dir/gone.txt")); err != nil {
		t.Fatal(err)
	}
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "undo") {
		t.Fatalf("pull: %d %s%s", code, stdout, stderr)
	}
	restore := func(extra ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "undo", local}, extra...))
	}
	read := func(p string) string {
		data, err := os.ReadFile(filepath.Join(local, p))
		if err != nil {
			return err.Error()
		}
		return string(data)
	}
	if code := restore(); code != 0 || !strings.Contains(stdout.String(), "1 replaced, 1 deleted") || !strings.Contains(stdout.String(), "dir/gone.txt") {
		t.Fatalf("list: %d %s%s", code, stdout, stderr)
	}
	// One file, then all: the edited one is a conflict and nothing changes.
	if code := restore("--from", "latest", "--path", "dir"); code != 0 || read("dir/gone.txt") != "precious" || read("edit.txt") != "agent" {
		t.Fatalf("restore one: %d %s%s", code, stdout, stderr)
	}
	if info, err := os.Stat(filepath.Join(local, "dir/gone.txt")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the restored mode: %v %v", info, err)
	}
	writeFiles(t, local, map[string]string{"edit.txt": "edited since"})
	if code := restore("--from", "latest"); code != 1 || !strings.Contains(stderr.String(), "--force") || read("edit.txt") != "edited since" {
		t.Fatalf("a changed file: %d %s%s", code, stdout, stderr)
	}
	if code := restore("--from", "latest", "--force"); code != 0 || read("edit.txt") != "mine" {
		t.Fatalf("forced: %d %s%s", code, stdout, stderr)
	}
	if code := restore("--from", "latest"); code != 0 || read("edit.txt") != "edited since" {
		t.Fatalf("undo the restore: %d %s%s", code, stdout, stderr)
	}
	// The restored file goes back up.
	if code := sync(); code != 0 {
		t.Fatalf("sync after restore: %s", stderr)
	}
	if data, err := os.ReadFile(filepath.Join(remote, "app/dir/gone.txt")); err != nil || string(data) != "precious" {
		t.Fatalf("the sandbox did not get the restored file: %q %v", data, err)
	}
	if code := restore("--from", "nope"); code != 1 {
		t.Fatal("an unknown ID was accepted")
	}
}

// TestSandboxSessionSyncPullTradesNames: the sandbox replaces a directory
// with a file of its name, and back; each pull converges in one sync.
func TestSandboxSessionSyncPullTradesNames(t *testing.T) {
	local, remote, _, sync, stdout, stderr := syncFixture(t, nil, map[string]string{"app/a/b": "b"})
	if code := sync(); code != 0 {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	if err := os.RemoveAll(filepath.Join(remote, "app", "a")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, remote, map[string]string{"app/a": "now a file"})
	if code := sync(); code != 0 {
		t.Fatalf("directory to file exited %d: %s %s", code, stdout, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(local, "a")); err != nil || string(got) != "now a file" {
		t.Fatalf("local a = %q, %v", got, err)
	}
	if err := os.Remove(filepath.Join(remote, "app", "a")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, remote, map[string]string{"app/a/e": "e"})
	if code := sync(); code != 0 {
		t.Fatalf("file to directory exited %d: %s %s", code, stdout, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(local, "a", "e")); err != nil || string(got) != "e" {
		t.Fatalf("local a/e = %q, %v", got, err)
	}
}

// TestSandboxSessionSyncPushConflictAfterPull: the push meets a conflict
// after the pull changed local files; the report says the pulled changes
// were kept instead of "nothing was changed".
func TestSandboxSessionSyncPushConflictAfterPull(t *testing.T) {
	local, remote, sb, sync, stdout, stderr := syncFixture(t,
		map[string]string{"x.txt": "v1", "y.txt": "v1"}, map[string]string{"app/x.txt": "v1", "app/y.txt": "v1"})
	if code := sync(); code != 0 {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	writeFiles(t, local, map[string]string{"x.txt": "local edit"})
	writeFiles(t, remote, map[string]string{"app/y.txt": "sandbox edit"})
	// The sandbox edits x.txt after the manifest was read, before the push.
	sb.onFetch = func() { writeFiles(t, remote, map[string]string{"app/x.txt": "sandbox edit too"}) }
	if code := sync("--json"); code != 1 {
		t.Fatalf("sync exited %d: %s %s", code, stdout, stderr)
	}
	var p api.Problem
	if err := json.Unmarshal([]byte(strings.TrimSpace(stderr.String())), &p); err != nil {
		t.Fatalf("output %q: %v", stderr, err)
	}
	if strings.Contains(p.Detail, "nothing was changed") || !strings.Contains(p.Detail, "pulled from the sandbox were kept") {
		t.Fatalf("detail = %q", p.Detail)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "y.txt")); string(got) != "sandbox edit" {
		t.Fatalf("y.txt = %q: the pull was not kept", got)
	}
	// The next sync reports only x.txt, which both sides changed.
	sb.onFetch = nil
	if code := sync("--json"); code != 1 {
		t.Fatalf("second sync exited %d: %s %s", code, stdout, stderr)
	}
	p = api.Problem{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stderr.String())), &p); err != nil {
		t.Fatalf("output %q: %v", stderr, err)
	}
	if len(p.SyncConflicts) != 1 || p.SyncConflicts[0].Path != "x.txt" || !strings.Contains(p.Detail, "nothing was changed") {
		t.Fatalf("second sync = %+v", p)
	}
}

// TestSandboxSessionSyncLostAnswer: a push that arrived although its answer
// did not is the sync's own, so later edits of the same files, back to what
// they were included, are pushed and not taken for the sandbox's changes.
func TestSandboxSessionSyncLostAnswer(t *testing.T) {
	local, remote, sb, sync, stdout, stderr := syncFixture(t,
		map[string]string{"edited.txt": "v1", "reverted.txt": "v1", "deleted.txt": "v1"}, nil)
	if code := sync(); code != 0 {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	writeFiles(t, local, map[string]string{"edited.txt": "v2", "reverted.txt": "v2", "new.txt": "v2"})
	if err := os.Remove(filepath.Join(local, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	sb.loseAnswers = 1
	if code := sync(); code == 0 {
		t.Fatalf("a sync without an answer exited 0: %s", stdout)
	}
	want := map[string]string{"edited.txt": "v3", "reverted.txt": "v1", "deleted.txt": "back", "new.txt": "v3"}
	writeFiles(t, local, want)
	if code := sync(); code != 0 {
		t.Fatalf("the next sync exited %d: %s %s", code, stdout, stderr)
	}
	for name, body := range want {
		here, _ := os.ReadFile(filepath.Join(local, name))
		there, _ := os.ReadFile(filepath.Join(remote, "app", name))
		if string(here) != body || string(there) != body {
			t.Errorf("%s = %q here, %q there, want %q", name, here, there, body)
		}
	}
}

// TestSandboxSessionSyncMovedAfterFailedPush: a directory that was moved, and
// whose first push from there failed, still merges the edits of both sides.
func TestSandboxSessionSyncMovedAfterFailedPush(t *testing.T) {
	// Where a directory's ID is not sure, most of its files must be unchanged
	// for it to be known again.
	local, remote, sb, sync, stdout, stderr := syncFixture(t, map[string]string{
		"a.txt": "one\ntwo\nthree\nfour\n", "b.txt": "b\n", "c.txt": "c\n", "d.txt": "d\n"}, nil)
	if code := sync(); code != 0 {
		t.Fatalf("first sync exited %d: %s", code, stderr)
	}
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(local, moved); err != nil {
		t.Fatal(err)
	}
	syncMoved := func() int {
		stdout.Reset()
		stderr.Reset()
		return main.Run([]string{"sandbox", "session", "sync", commandSandboxID, moved, "--to", "/workspace/app"})
	}
	writeFiles(t, moved, map[string]string{"b.txt": "mine\n"})
	sb.failSyncs = 1
	if code := syncMoved(); code == 0 || sb.failSyncs != 0 {
		t.Fatalf("no push failed: exit %d: %s %s", code, stdout, stderr)
	}
	writeFiles(t, moved, map[string]string{"a.txt": "ONE\ntwo\nthree\nfour\n"})
	writeFiles(t, remote, map[string]string{"app/a.txt": "one\ntwo\nthree\nFOUR\n"})
	if code := syncMoved(); code != 0 {
		t.Fatalf("exit %d: %s %s", code, stdout, stderr)
	}
	for _, p := range []string{filepath.Join(moved, "a.txt"), filepath.Join(remote, "app", "a.txt")} {
		if got, _ := os.ReadFile(p); string(got) != "ONE\ntwo\nthree\nFOUR\n" {
			t.Errorf("%s = %q", p, got)
		}
	}
}

// TestSandboxSessionSyncLostAnswerDirs: an empty directory a lost push removed
// and that was made again here stays, and one it made stays removed.
func TestSandboxSessionSyncLostAnswerDirs(t *testing.T) {
	local, remote, sb, sync, stdout, stderr := syncFixture(t, map[string]string{"a.txt": "a"}, nil)
	here, there := func(d string) string { return filepath.Join(local, d) }, func(d string) string { return filepath.Join(remote, "app", d) }
	step := func(want int, do ...error) {
		t.Helper()
		if err := errors.Join(do...); err != nil {
			t.Fatal(err)
		}
		if code := sync(); (code != 0) != (want != 0) {
			t.Fatalf("sync exited %d: %s %s", code, stdout, stderr)
		}
	}
	step(0, os.Mkdir(here("again"), 0o755))
	sb.loseAnswers = 1
	step(1, os.Remove(here("again")), os.Mkdir(here("brief"), 0o755))
	step(0, os.Mkdir(here("again"), 0o755), os.Remove(here("brief")))
	for _, p := range []string{here("again"), there("again")} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
	for _, p := range []string{here("brief"), there("brief")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s came back", p)
		}
	}
}

// TestSandboxSessionSyncUnsavableRecord: with a record that cannot be
// replaced, a sync sends nothing.
func TestSandboxSessionSyncUnsavableRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to any directory")
	}
	local, remote, _, sync, stdout, stderr := syncFixture(t, map[string]string{"a.txt": "v1"}, nil)
	if code := sync(); code != 0 {
		t.Fatalf("first sync exited %d: %s %s", code, stdout, stderr)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cache, "gregale", "sync")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	writeFiles(t, local, map[string]string{"a.txt": "v2"})
	if code := sync(); code == 0 || !strings.Contains(stderr.String(), "nothing was sent") {
		t.Fatalf("sync exited %d: %s %s", code, stdout, stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(remote, "app", "a.txt")); string(got) != "v1" {
		t.Fatalf("the sandbox holds %q", got)
	}
}

// TestSandboxSessionSyncJSONCapsLists: a large sync's --json report lists
// at most 500 paths per list and counts the rest, so the MCP tool, which
// reads 1 MiB, still gets JSON.
func TestSandboxSessionSyncJSONCapsLists(t *testing.T) {
	files := map[string]string{}
	for i := range 620 {
		files[fmt.Sprintf("f%03d.txt", i)] = "x"
	}
	_, _, _, sync, stdout, stderr := syncFixture(t, files, nil)
	if code := sync("--json", "--dry-run"); code != 0 {
		t.Fatalf("sync exited %d: %s %s", code, stdout, stderr)
	}
	var report struct {
		Planned []json.RawMessage `json:"planned"`
		Totals  map[string]int    `json:"totals"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatalf("output %q: %v", stdout, err)
	}
	if len(report.Planned) != 500 || report.Totals["planned"] != 620 {
		t.Fatalf("planned %d, totals %v", len(report.Planned), report.Totals)
	}
}

// adr: 20261218140941 amendment 12 — empty directories follow each way, into
// a directory the sandbox does not have yet too, and a session from before
// directory lists syncs its files as ever.
func TestSandboxSessionSyncEmptyDirectories(t *testing.T) {
	sb, local, run := syncFixtureForDirs(t)
	mkdir := func(root string, names ...string) {
		t.Helper()
		for _, n := range names {
			if err := os.MkdirAll(filepath.Join(root, n), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	isDir := func(root, name string) bool {
		info, err := os.Stat(filepath.Join(root, name))
		return err == nil && info.IsDir()
	}
	app := filepath.Join(sb.root.Name(), "app")
	mkdir(local, "mine/deep")
	if out := run(0); !isDir(app, "mine/deep") || !strings.Contains(out, "Empty directories made or removed: 1.") {
		t.Fatalf("the first sync: %s", out)
	}
	mkdir(app, "theirs")
	if err := os.RemoveAll(filepath.Join(local, "mine")); err != nil {
		t.Fatal(err)
	}
	run(0)
	if isDir(app, "mine") || !isDir(local, "theirs") {
		t.Fatal("a removed and a new directory did not follow")
	}
	if out := run(0); !strings.Contains(out, "Already in sync") {
		t.Fatalf("a sync with nothing to do: %s", out)
	}
	sb.noDirs = true
	mkdir(local, "later")
	writeFiles(t, local, map[string]string{"a.txt": "a"})
	run(0)
	if isDir(app, "later") || !isDir(local, "theirs") {
		t.Fatal("a session from before directory lists was asked for one")
	}
	sb.noDirs = false
	run(0)
	if !isDir(app, "later") {
		t.Fatal("the directory did not follow once the session could take it")
	}
}

// syncFixtureForDirs is a fake session without the synced directory, an empty
// local directory, and a sync of the two that must exit as told.
func syncFixtureForDirs(t *testing.T) (*syncSandbox, string, func(int) string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local := t.TempDir()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	sb := &syncSandbox{t: t, root: root}
	stdout, stderr := commandSandboxCLI(t, sb.handle)
	return sb, local, func(want int) string {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if code := main.Run([]string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app"}); code != want {
			t.Fatalf("sync exited %d, want %d: %s %s", code, want, stdout, stderr)
		}
		return stdout.String()
	}
}
