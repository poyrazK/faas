//go:build go1.25

// adr: 20261218140941 — sandbox workspace sync in the Go SDK: the copy of
// pkg/wsync plans as the vectors say, its push stream is the fixture
// pkg/wsync reads, and Client.Sync runs a two-way sync against a fake data
// plane that applies with the guest's own engine, stopping on conflicts.

package sandboxsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gregale-dev/gregale-go/internal/wsync"
)

type vectorOp struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Base    string `json:"base"`
	Version string `json:"version,omitempty"`
}

type vectorStreamOp struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Type    string `json:"type,omitempty"`
	Mode    uint32 `json:"mode,omitempty"`
	Hash    string `json:"hash,omitempty"`
	Target  string `json:"target,omitempty"`
	Content string `json:"content,omitempty"`
	Base    string `json:"base,omitempty"`
	Force   bool   `json:"force,omitempty"`
}

type vectors struct {
	Ignore []struct {
		Patterns []string `json:"patterns"`
		Cases    []struct {
			Path    string `json:"path"`
			Dir     bool   `json:"dir"`
			Ignored bool   `json:"ignored"`
		} `json:"cases"`
	} `json:"ignore"`
	Plans []struct {
		Base      []wsync.Entry `json:"base"`
		Local     []wsync.Entry `json:"local"`
		Remote    []wsync.Entry `json:"remote"`
		Direction string        `json:"direction"`
		Policy    string        `json:"policy"`
		Plan      struct {
			Push       []vectorOp       `json:"push"`
			Pull       []vectorOp       `json:"pull"`
			KeepBoth   []string         `json:"keep_both"`
			Conflicts  []wsync.Conflict `json:"conflicts"`
			LeftLocal  []string         `json:"left_local"`
			LeftRemote []string         `json:"left_remote"`
			InSync     int              `json:"in_sync"`
		} `json:"plan"`
	} `json:"plans"`
	Fetch struct {
		Stream string           `json:"stream"`
		Ops    []vectorStreamOp `json:"ops"`
	} `json:"fetch"`
}

func loadVectors(t *testing.T) vectors {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func opsJSON(ops []wsync.Op) []vectorOp {
	out := []vectorOp{}
	for _, op := range ops {
		o := vectorOp{Kind: op.Kind, Path: op.Path, Base: op.Base}
		if op.Kind == wsync.OpPut {
			o.Version = op.Entry.Version()
		}
		out = append(out, o)
	}
	return out
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func TestVectorsIgnoreAndPlans(t *testing.T) {
	v := loadVectors(t)
	for _, set := range v.Ignore {
		m, err := wsync.NewMatcher(set.Patterns)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range set.Cases {
			if got := m.Ignored(c.Path, c.Dir); got != c.Ignored {
				t.Errorf("%q %s dir=%v: ignored %v, want %v", set.Patterns, c.Path, c.Dir, got, c.Ignored)
			}
		}
	}
	for i, p := range v.Plans {
		plan := wsync.PlanSync(wsync.NewIndex(p.Base), wsync.NewIndex(p.Local), wsync.NewIndex(p.Remote), p.Direction, p.Policy)
		got := []any{opsJSON(plan.Push), opsJSON(plan.Pull), orEmpty(plan.KeepBoth), orEmpty(plan.Conflicts), orEmpty(plan.LeftLocal), orEmpty(plan.LeftRemote), plan.InSync}
		want := []any{orEmpty(p.Plan.Push), orEmpty(p.Plan.Pull), orEmpty(p.Plan.KeepBoth), orEmpty(p.Plan.Conflicts), orEmpty(p.Plan.LeftLocal), orEmpty(p.Plan.LeftRemote), p.Plan.InSync}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("plan %d (%s/%s):\n got %+v\nwant %+v", i, p.Direction, p.Policy, got, want)
		}
	}
}

func readOps(t *testing.T, stream []byte) []vectorStreamOp {
	t.Helper()
	sr, err := wsync.NewStreamReader(bytes.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sr.Close() }()
	var out []vectorStreamOp
	for {
		op, body, err := sr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		o := vectorStreamOp{Kind: op.Kind, Path: op.Path, Type: op.Type, Mode: uint32(op.Mode), Hash: op.Hash, Target: op.Target, Base: op.Base, Force: op.Force}
		if body != nil {
			c, err := io.ReadAll(body)
			if err != nil {
				t.Fatal(err)
			}
			o.Content = string(c)
		}
		out = append(out, o)
	}
}

func TestVectorsFetchStream(t *testing.T) {
	v := loadVectors(t)
	raw, err := base64.StdEncoding.DecodeString(v.Fetch.Stream)
	if err != nil {
		t.Fatal(err)
	}
	if got := readOps(t, raw); !reflect.DeepEqual(got, v.Fetch.Ops) {
		t.Errorf("fetch stream reads as %+v, want %+v", got, v.Fetch.Ops)
	}
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestPushStreamFixture writes the stream pkg/wsync's
// TestVectorsPushStreamsFromSDKs reads (UPDATE_WSYNC_FIXTURES=1 rewrites it).
func TestPushStreamFixture(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("d", 60) + "/" + strings.Repeat("e", 60) + "/long.txt"
	writeTree(t, dir, map[string]string{"a.txt": "alpha", "run.sh": "#!/bin/sh\n", long: "long", "empty": ""})
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	m, _ := wsync.NewMatcher(nil)
	scanned, err := wsync.Scan(context.Background(), root, ".", wsync.ScanOptions{Matcher: m})
	if err != nil {
		t.Fatal(err)
	}
	idx := wsync.NewIndex(scanned.Entries)
	old := "f:" + strings.Repeat("1", 64)
	ops := []wsync.Op{
		{Kind: wsync.OpPut, Path: "a.txt", Entry: idx["a.txt"], Base: old},
		{Kind: wsync.OpPut, Path: "empty", Entry: idx["empty"], Base: wsync.Absent},
		{Kind: wsync.OpPut, Path: "link", Entry: idx["link"], Base: wsync.Absent},
		{Kind: wsync.OpPut, Path: long, Entry: idx[long], Base: wsync.Absent},
		{Kind: wsync.OpPut, Path: "run.sh", Entry: idx["run.sh"], Base: wsync.Absent},
		{Kind: wsync.OpDelete, Path: "gone.txt", Base: old},
	}
	var buf bytes.Buffer
	if err := wsync.WriteStream(&buf, root, ops, false); err != nil {
		t.Fatal(err)
	}
	want := []vectorStreamOp{
		{Kind: "put", Path: "a.txt", Type: "file", Mode: 0o644, Hash: sha("alpha"), Content: "alpha", Base: old},
		{Kind: "put", Path: "empty", Type: "file", Mode: 0o644, Hash: sha(""), Base: wsync.Absent},
		{Kind: "put", Path: "link", Type: "symlink", Target: "a.txt", Base: wsync.Absent},
		{Kind: "put", Path: long, Type: "file", Mode: 0o644, Hash: sha("long"), Content: "long", Base: wsync.Absent},
		{Kind: "put", Path: "run.sh", Type: "file", Mode: 0o755, Hash: sha("#!/bin/sh\n"), Content: "#!/bin/sh\n", Base: wsync.Absent},
		{Kind: "delete", Path: "gone.txt", Base: old},
	}
	if got := readOps(t, buf.Bytes()); !reflect.DeepEqual(got, want) {
		t.Fatalf("push stream reads as\n%+v\nwant\n%+v", got, want)
	}
	var dirBuf bytes.Buffer
	if err := wsync.WriteStream(&dirBuf, root, []wsync.Op{{Kind: wsync.OpRemoveDir, Path: "old"}, {Kind: wsync.OpMakeDir, Path: path.Dir(long)}}, false); err != nil {
		t.Fatal(err)
	}
	wantDirs := []vectorStreamOp{{Kind: "rmdir", Path: "old"}, {Kind: "mkdir", Path: path.Dir(long)}}
	if got := readOps(t, dirBuf.Bytes()); !reflect.DeepEqual(got, wantDirs) {
		t.Fatalf("directory stream reads as %+v, want %+v", got, wantDirs)
	}
	fixture := filepath.Join("testdata", "push_stream.json")
	if os.Getenv("UPDATE_WSYNC_FIXTURES") == "1" {
		data, _ := json.Marshal(map[string]any{"stream": base64.StdEncoding.EncodeToString(buf.Bytes()), "ops": want,
			"dirs": map[string]any{"stream": base64.StdEncoding.EncodeToString(dirBuf.Bytes()), "ops": wantDirs}})
		if err := os.WriteFile(fixture, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("%v (run with UPDATE_WSYNC_FIXTURES=1)", err)
	}
	var saved struct {
		Ops  []vectorStreamOp `json:"ops"`
		Dirs struct {
			Ops []vectorStreamOp `json:"ops"`
		} `json:"dirs"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.Ops, want) || !reflect.DeepEqual(saved.Dirs.Ops, wantDirs) {
		t.Error("push_stream.json is stale: rerun with UPDATE_WSYNC_FIXTURES=1")
	}
}

// ---- Client.Sync against a fake data plane ----------------------------------

const sandboxID = "0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10"

// fakeSandbox serves a session whose /workspace is a real directory,
// applying pushes with the guest's engine.
type fakeSandbox struct {
	// loseAnswer applies the next push and answers it with a 502.
	loseAnswer bool
	t          *testing.T
	workspace  string
	mu         sync.Mutex
	calls      []string
	beforeSync func()
	// store is the guest's chunk store; stored counts the bytes sent to it.
	store  map[string][]byte
	stored int
	// fail holds calls to refuse with a 503, one entry per call.
	fail []string
	// noChunks is a sandbox from before chunks.
	noChunks bool
	// noDirs is a gateway from before directory lists.
	noDirs bool
	// ended is a session that was closed; watching holds each open
	// files:watch stream's events.
	ended    bool
	watching map[chan string]bool
}

// emit sends a change to every open files:watch.
func (f *fakeSandbox) emit(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.watching {
		ch <- fmt.Sprintf("event: change\ndata: {\"name\":%q,\"type\":\"write\"}\n\n", name)
	}
}

// watch serves a files:watch until its caller leaves.
func (f *fakeSandbox) watch(w http.ResponseWriter, r *http.Request) {
	if q := r.URL.RawQuery; q != "passive=true&path=.&recursive=true&timeout_ms=0" {
		f.t.Errorf("files:watch?%s", q)
	}
	ch := make(chan string, 16)
	ch <- "event: ready\ndata: {}\n\n"
	f.mu.Lock()
	f.watching[ch] = true
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.watching, ch)
		f.mu.Unlock()
	}()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			_, _ = io.WriteString(w, ev)
			w.(http.Flusher).Flush()
		}
	}
}

// index stores the chunks of a workspace file, as the guest finds them there.
func (f *fakeSandbox) index(root *os.Root, name string) {
	file, err := root.Open(name)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	if err := wsync.Chunks(file, func(ref wsync.ChunkRef, data []byte) error {
		f.store[ref.Hash] = bytes.Clone(data)
		return nil
	}); err != nil {
		f.t.Errorf("chunk %s: %v", name, err)
	}
}

func (f *fakeSandbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	prefix := "/v1/sandboxes/" + sandboxID
	writeJSON := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if r.Method == http.MethodGet && r.URL.Path == prefix {
		if r.Header.Get("Authorization") != "Bearer key-1" {
			writeJSON(401, map[string]string{"code": "unauthorized"})
			return
		}
		f.mu.Lock()
		state := map[bool]string{false: "ready", true: "closed"}[f.ended]
		f.mu.Unlock()
		writeJSON(200, map[string]string{"id": sandboxID, "state": state, "token": "tok"})
		return
	}
	if r.Header.Get("Authorization") != "Bearer tok" {
		writeJSON(401, map[string]string{"code": "unauthorized"})
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, prefix)
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+sub)
	failed := slices.Index(f.fail, sub)
	if failed >= 0 {
		f.fail = slices.Delete(f.fail, failed, failed+1)
	}
	f.mu.Unlock()
	if f.noChunks && strings.HasPrefix(sub, "/files:chunks-") {
		writeJSON(501, map[string]string{"code": "sandbox_unsupported"})
		return
	}
	if failed >= 0 {
		writeJSON(503, map[string]string{})
		return
	}
	if sub == "/files:watch" {
		f.watch(w, r)
		return
	}
	root, err := os.OpenRoot(f.workspace)
	if err != nil {
		writeJSON(500, map[string]string{"detail": err.Error()})
		return
	}
	defer func() { _ = root.Close() }()
	switch sub {
	case "/files:manifest":
		var req struct {
			Path   string   `json:"path"`
			Ignore []string `json:"ignore"`
			Dirs   bool     `json:"dirs"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if f.noDirs && req.Dirs {
			writeJSON(400, map[string]string{"code": "validation_failed", "detail": "unknown field"})
			return
		}
		m, err := wsync.NewMatcher(req.Ignore)
		if err != nil {
			writeJSON(400, map[string]string{"detail": err.Error()})
			return
		}
		if _, err := root.Stat(req.Path); errors.Is(err, os.ErrNotExist) {
			writeJSON(404, map[string]string{"code": "sandbox_entry_not_found", "detail": "no such directory"})
			return
		}
		res, err := wsync.Scan(r.Context(), root, req.Path, wsync.ScanOptions{Matcher: m, Dirs: req.Dirs})
		if err != nil {
			writeJSON(500, map[string]string{"detail": err.Error()})
			return
		}
		enc := json.NewEncoder(w)
		for _, e := range res.Entries {
			_ = enc.Encode(e)
		}
		for _, d := range res.Dirs.List() {
			_ = enc.Encode(wsync.Entry{Path: d, Type: wsync.TypeDir})
		}
		_ = enc.Encode(map[string]any{"end": map[string]any{"entries": len(res.Entries), "bytes": res.Bytes, "dirs": req.Dirs}})
	case "/files:fetch":
		body, _ := io.ReadAll(r.Body)
		var paths []string
		for _, p := range strings.Split(string(body), "\n") {
			if p != "" {
				paths = append(paths, p)
			}
		}
		fetchOpts := wsync.FetchOptions{MaxBytes: 1 << 30}
		if r.URL.Query().Get("chunked") == "true" {
			fetchOpts.Index = wsync.NewChunkIndex(chunkIndexEntries)
		}
		if err := wsync.WriteFetchStream(w, root, r.URL.Query().Get("path"), paths, fetchOpts); err != nil {
			f.t.Errorf("fetch: %v", err)
		}
	case "/files:chunks-missing":
		var req struct {
			Hashes  []string `json:"hashes"`
			Sources []string `json:"sources"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, p := range req.Sources {
			f.index(root, path.Join(r.URL.Query().Get("path"), p))
		}
		missing := []string{}
		for _, h := range req.Hashes {
			if _, ok := f.store[h]; !ok {
				missing = append(missing, h)
			}
		}
		writeJSON(200, map[string]any{"missing": missing})
	case "/files:chunks-put":
		if _, err := wsync.ReadChunks(r.Body, maxChunksPerCall, func(h string, data []byte) error {
			f.store[h] = data
			f.stored += len(data)
			return nil
		}); err != nil {
			writeJSON(400, map[string]string{"detail": err.Error()})
			return
		}
		writeJSON(200, map[string]any{})
	case "/files:chunks-get":
		body, _ := io.ReadAll(r.Body)
		_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				f.index(root, p)
			}
			return nil
		})
		if err := wsync.WriteChunks(w, strings.Fields(string(body)), f.chunk); err != nil {
			f.t.Errorf("chunks-get: %v", err)
		}
	case "/files:sync":
		if f.beforeSync != nil {
			f.beforeSync()
		}
		dir := r.URL.Query().Get("path")
		if err := root.MkdirAll(dir, 0o755); err != nil {
			writeJSON(500, map[string]string{"detail": err.Error()})
			return
		}
		sub, err := root.OpenRoot(dir)
		if err != nil {
			writeJSON(500, map[string]string{"detail": err.Error()})
			return
		}
		defer func() { _ = sub.Close() }()
		res, err := wsync.Apply(r.Context(), sub, ".", r.Body, wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + wsync.NewID(), MaxEntries: 10000, MaxBytes: 1 << 30, ConfineLinks: true, Chunks: f.chunk})
		var applyErr *wsync.ApplyError
		if errors.As(err, &applyErr) && applyErr.Code == wsync.ApplyCodeMissingChunk {
			writeJSON(409, map[string]string{"code": "sandbox_sync_missing_chunks", "detail": err.Error()})
			return
		}
		if err != nil {
			writeJSON(400, map[string]string{"detail": err.Error()})
			return
		}
		if !res.Applied {
			writeJSON(409, map[string]any{"code": "sandbox_sync_conflict", "detail": "changed", "sync_conflicts": res.Conflicts})
			return
		}
		if f.loseAnswer {
			f.loseAnswer = false
			writeJSON(502, map[string]string{"detail": "the connection dropped"})
			return
		}
		writeJSON(200, map[string]any{"applied": true, "written": res.Written, "deleted": res.Deleted, "bytes": res.Bytes})
	default:
		writeJSON(404, map[string]string{"code": "not_found"})
	}
}

func (f *fakeSandbox) chunk(h string) ([]byte, bool) {
	data, ok := f.store[h]
	return data, ok
}

func newFake(t *testing.T) (*fakeSandbox, *Client) {
	f := &fakeSandbox{t: t, workspace: t.TempDir(), store: map[string][]byte{}, watching: map[chan string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, New(srv.URL, "key-1")
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(root, rel string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

func TestSyncTwoWayConflictsAndKeepBoth(t *testing.T) {
	ctx := context.Background()
	f, c := newFake(t)
	local, state := t.TempDir(), t.TempDir()
	remote := f.workspace
	writeTree(t, local, map[string]string{"src/a.go": "a1", "node_modules/x/i.js": "skip", ".gitignore": "out/\n", "out/b.js": "skip", "del.txt": "d"})
	opts := Options{StateDir: state}

	res, err := c.Sync(ctx, sandboxID, local, opts)
	if err != nil || !res.Applied {
		t.Fatalf("first sync: %+v %v", res, err)
	}
	if res.Pushed != (Side{Written: 3, Bytes: 8}) {
		t.Errorf("pushed %+v", res.Pushed)
	}
	if readFile(t, remote, "src/a.go") != "a1" || exists(remote, "node_modules") || exists(remote, "out") {
		t.Error("the push did not send the kept files only")
	}

	f.calls = nil
	res, err = c.Sync(ctx, sandboxID, local, opts)
	if err != nil || res.InSync != 3 || !reflect.DeepEqual(f.calls, []string{"POST /files:manifest"}) {
		t.Fatalf("an unchanged sync: %+v %v calls %v", res, err, f.calls)
	}

	writeTree(t, local, map[string]string{"src/a.go": "a2"})
	writeTree(t, remote, map[string]string{"src/new.go": "n"})
	if err := os.Remove(filepath.Join(remote, "del.txt")); err != nil {
		t.Fatal(err)
	}
	res, err = c.Sync(ctx, sandboxID, local, opts)
	if err != nil || !res.Applied {
		t.Fatalf("two-way: %+v %v", res, err)
	}
	if readFile(t, remote, "src/a.go") != "a2" || readFile(t, local, "src/new.go") != "n" || exists(local, "del.txt") {
		t.Error("the two-way sync did not move each side's change")
	}
	if res.Pulled != (Side{Written: 1, Deleted: 1, Bytes: 1}) {
		t.Errorf("pulled %+v", res.Pulled)
	}

	writeTree(t, local, map[string]string{"src/a.go": "local"})
	writeTree(t, remote, map[string]string{"src/a.go": "remote"})
	res, err = c.Sync(ctx, sandboxID, local, opts)
	if err != nil || res.Applied || len(res.Conflicts) != 1 || res.Conflicts[0].Path != "src/a.go" || readFile(t, remote, "src/a.go") != "remote" {
		t.Fatalf("a conflict must change nothing: %+v %v", res, err)
	}

	wantVersion := res.Conflicts[0].Remote
	res, err = c.Sync(ctx, sandboxID, local, Options{StateDir: state, OnConflict: OnConflictKeepBoth, DryRun: true})
	want := []PlannedOp{{Side: "pull", Op: "put", Path: "src/a.go.remote-conflict", Version: wantVersion}, {Side: "push", Op: "put", Path: "src/a.go"}, {Side: "push", Op: "put", Path: "src/a.go.remote-conflict"}}
	if err != nil || !reflect.DeepEqual(res.Planned, want) || exists(local, "src/a.go.remote-conflict") {
		t.Fatalf("dry run: %+v %v", res.Planned, err)
	}

	res, err = c.Sync(ctx, sandboxID, local, Options{StateDir: state, OnConflict: OnConflictKeepBoth})
	if err != nil || !res.Applied {
		t.Fatalf("keep-both: %+v %v", res, err)
	}
	if readFile(t, local, "src/a.go.remote-conflict") != "remote" || readFile(t, remote, "src/a.go") != "local" || readFile(t, remote, "src/a.go.remote-conflict") != "remote" {
		t.Error("keep-both did not keep both versions on both sides")
	}
	if res, _ := c.Sync(ctx, sandboxID, local, opts); len(res.Planned) != 0 {
		t.Errorf("after keep-both the sides should agree: %+v", res.Planned)
	}

	// The base file is the CLI's: same name, same shape.
	abs, _ := filepath.Abs(local)
	data, err := os.ReadFile(BasePath(state, sandboxID, abs, "."))
	if err != nil {
		t.Fatal(err)
	}
	var b baseFile
	if err := json.Unmarshal(data, &b); err != nil || b.Version != 1 || b.SandboxID != sandboxID || b.Remote != "." || b.Local != abs {
		t.Errorf("base file %s: %v", data, err)
	}
}

func TestSyncStopsBulkDeletes(t *testing.T) {
	ctx := context.Background()
	f, c := newFake(t)
	local, opts := t.TempDir(), Options{StateDir: t.TempDir()}
	files := map[string]string{}
	for i := range 20 {
		files[fmt.Sprintf("src/f%d", i)] = fmt.Sprint(i)
	}
	writeTree(t, local, files)
	if res, err := c.Sync(ctx, sandboxID, local, opts); err != nil || !res.Applied {
		t.Fatalf("first sync: %+v %v", res, err)
	}
	if err := os.RemoveAll(filepath.Join(f.workspace, "src")); err != nil {
		t.Fatal(err)
	}
	res, err := c.Sync(ctx, sandboxID, local, opts)
	if err != nil || res.Applied || len(res.HeldDeletes) != 1 || res.HeldDeletes[0].Side != DirectionPull || res.HeldDeletes[0].Lost != 20 || !exists(local, "src/f0") {
		t.Fatalf("held: %+v %v", res, err)
	}
	opts.AllowDeletes = true
	if res, err = c.Sync(ctx, sandboxID, local, opts); err != nil || !res.Applied || res.Pulled.Deleted != 20 || exists(local, "src/f0") {
		t.Fatalf("allowed: %+v %v", res, err)
	}
}

func TestSyncConflictFoundWhileApplying(t *testing.T) {
	f, c := newFake(t)
	local, state := t.TempDir(), t.TempDir()
	writeTree(t, local, map[string]string{"a.txt": "one"})
	f.beforeSync = func() { writeTree(t, f.workspace, map[string]string{"a.txt": "racing"}) }
	res, err := c.Sync(context.Background(), sandboxID, local, Options{StateDir: state, Direction: DirectionPush})
	if err != nil || res.Applied || len(res.Conflicts) != 1 || res.Conflicts[0].Path != "a.txt" {
		t.Fatalf("%+v %v", res, err)
	}
	if readFile(t, f.workspace, "a.txt") != "racing" {
		t.Error("the conflicting push overwrote the sandbox's file")
	}
	if b := loadBase(BasePath(state, sandboxID, local, "."), sandboxID, local, "."); len(b.Entries) != 0 {
		t.Errorf("the record after a conflict says %+v is agreed on", b.Entries)
	}
}

// TestSyncLostAnswer: a push that arrived although its answer did not is the
// sync's own, so later edits of the same files are pushed.
func TestSyncLostAnswer(t *testing.T) {
	f, c := newFake(t)
	local, state := t.TempDir(), t.TempDir()
	writeTree(t, local, map[string]string{"a.txt": "v1", "b.txt": "v1", "c.txt": "v1"})
	sync := func() (Result, error) {
		return c.Sync(context.Background(), sandboxID, local, Options{StateDir: state})
	}
	if res, err := sync(); err != nil || !res.Applied {
		t.Fatalf("%+v %v", res, err)
	}
	writeTree(t, local, map[string]string{"a.txt": "v2", "b.txt": "v2"})
	if err := os.Remove(filepath.Join(local, "c.txt")); err != nil {
		t.Fatal(err)
	}
	f.loseAnswer = true
	if res, err := sync(); err == nil {
		t.Fatalf("a sync without an answer: %+v", res)
	}
	want := map[string]string{"a.txt": "v3", "b.txt": "v1", "c.txt": "back"}
	writeTree(t, local, want)
	if res, err := sync(); err != nil || !res.Applied || len(res.Conflicts) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	for name, body := range want {
		if here, there := readFile(t, local, name), readFile(t, f.workspace, name); here != body || there != body {
			t.Errorf("%s = %q here, %q there, want %q", name, here, there, body)
		}
	}
}

// TestSyncLateAndLostPushes: a push that failed here and lands only during
// the next sync is still the sync's own, as are the directories of a lost one.
func TestSyncLateAndLostPushes(t *testing.T) {
	f, c := newFake(t)
	local, state := t.TempDir(), t.TempDir()
	sync := func() (Result, error) {
		return c.Sync(context.Background(), sandboxID, local, Options{StateDir: state})
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	writeTree(t, local, map[string]string{"a.txt": "v1"})
	must(os.Mkdir(filepath.Join(local, "again"), 0o755))
	if res, err := sync(); err != nil || !res.Applied {
		t.Fatalf("%+v %v", res, err)
	}
	writeTree(t, local, map[string]string{"a.txt": "v2"})
	must(os.Remove(filepath.Join(local, "again")))
	f.loseAnswer = true
	if res, err := sync(); err == nil {
		t.Fatalf("a sync without an answer: %+v", res)
	}
	// As if it had not landed yet, and does during the next push.
	writeTree(t, f.workspace, map[string]string{"a.txt": "v1"})
	writeTree(t, local, map[string]string{"a.txt": "v3"})
	must(os.Mkdir(filepath.Join(local, "again"), 0o755))
	f.beforeSync = func() { writeTree(t, f.workspace, map[string]string{"a.txt": "v2"}) }
	if res, err := sync(); err != nil || len(res.Conflicts) != 1 {
		t.Fatalf("a push met by the one before: %+v %v", res, err)
	}
	f.beforeSync = nil
	if res, err := sync(); err != nil || !res.Applied {
		t.Fatalf("the next sync: %+v %v", res, err)
	}
	if got := readFile(t, f.workspace, "a.txt"); got != "v3" || !exists(f.workspace, "again") || !exists(local, "again") {
		t.Errorf("a.txt = %q, again: %t there, %t here", got, exists(f.workspace, "again"), exists(local, "again"))
	}
}

func TestSyncSubdirectoryAndBadOptions(t *testing.T) {
	f, c := newFake(t)
	local, state := t.TempDir(), t.TempDir()
	writeTree(t, local, map[string]string{"x.txt": "x"})
	// A directory the sandbox does not hold yet starts empty.
	res, err := c.Sync(context.Background(), sandboxID, local, Options{StateDir: state, To: "/workspace/app", Direction: DirectionPush})
	if err != nil || !res.Applied || res.Remote != "/workspace/app" || readFile(t, f.workspace, "app/x.txt") != "x" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := c.Sync(context.Background(), sandboxID, local, Options{StateDir: state, To: "/etc"}); err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Errorf("a path outside /workspace: %v", err)
	}
	if _, err := c.Sync(context.Background(), sandboxID, local, Options{StateDir: state, Direction: DirectionPush, OnConflict: OnConflictKeepBoth}); err == nil {
		t.Error("keep-both needs a two-way sync")
	}
	if _, err := New(c.BaseURL, "wrong").Sync(context.Background(), sandboxID, local, Options{StateDir: state}); err == nil {
		t.Error("a refused API key must fail the sync")
	}
}

func TestSyncSendsOnlyChangedChunks(t *testing.T) {
	delay := retryDelay
	retryDelay = func(int) time.Duration { return 0 }
	defer func() { retryDelay = delay }()
	ctx := context.Background()
	f, c := newFake(t)
	local, state := t.TempDir(), t.TempDir()
	opts := Options{StateDir: state}
	var b strings.Builder
	for i := range 65536 {
		b.WriteString(sha(fmt.Sprint(i))[:32])
	}
	data := b.String()
	edited := data[:1<<20] + "an edit" + data[1<<20:]

	writeTree(t, local, map[string]string{"big.bin": data, "small.txt": "s"})
	res, err := c.Sync(ctx, sandboxID, local, opts)
	if err != nil || !res.Applied || res.Pushed.Chunks == nil || res.Pushed.Chunks.Total < 10 || res.Pushed.Chunks.Reused != 0 {
		t.Fatalf("first sync: %+v %+v %v", res, res.Pushed.Chunks, err)
	}
	if readFile(t, f.workspace, "big.bin") != data {
		t.Fatal("the file did not arrive as sent")
	}

	// An edit goes up as the chunks around it, over a failed call and chunks
	// the sandbox dropped before the apply.
	f.store, f.stored = map[string][]byte{}, 0
	f.fail = []string{"/files:chunks-put"}
	f.beforeSync = func() { f.store, f.beforeSync = map[string][]byte{}, nil }
	writeTree(t, local, map[string]string{"big.bin": edited})
	res, err = c.Sync(ctx, sandboxID, local, opts)
	if err != nil || !res.Applied || res.Pushed.Chunks == nil || res.Pushed.Chunks.Transferred > 3 || res.Pushed.Chunks.Reused < 5 {
		t.Fatalf("edit: %+v %+v %v", res, res.Pushed.Chunks, err)
	}
	if readFile(t, f.workspace, "big.bin") != edited || f.stored > 6*wsync.ChunkMax {
		t.Fatalf("the edit did not arrive as sent, or %d bytes went up", f.stored)
	}

	// And down the same way; the chunk store is empty once they are used.
	writeTree(t, f.workspace, map[string]string{"big.bin": data})
	f.fail = []string{"/files:chunks-get"}
	res, err = c.Sync(ctx, sandboxID, local, opts)
	if err != nil || !res.Applied || res.Pulled.Chunks == nil || res.Pulled.Chunks.Transferred > 3 || res.Pulled.Chunks.Reused < 5 {
		t.Fatalf("pull: %+v %+v %v", res, res.Pulled.Chunks, err)
	}
	if readFile(t, local, "big.bin") != data || exists(state, "chunks") {
		t.Fatal("the pulled file is not the sandbox's, or its chunks were left behind")
	}
}

func TestSyncSendsWholeFilesToASandboxFromBeforeChunks(t *testing.T) {
	f, c := newFake(t)
	f.noChunks = true
	local := t.TempDir()
	data := strings.Repeat("0123456789abcdef", 32<<10)
	writeTree(t, local, map[string]string{"big.txt": data})
	res, err := c.Sync(context.Background(), sandboxID, local, Options{StateDir: t.TempDir()})
	if err != nil || !res.Applied || res.Pushed.Chunks != nil || readFile(t, f.workspace, "big.txt") != data {
		t.Fatalf("%+v %v", res, err)
	}
	if n := len(slices.DeleteFunc(f.calls, func(s string) bool { return s != "POST /files:chunks-missing" })); n != 1 {
		t.Errorf("asked %d times, want once: a refusal is not retried", n)
	}
}

// TestSyncMergesAndUndo: edits on different lines of one file are joined on
// both sides, and an undo, itself undoable, brings the local version back.
func TestSyncMergesAndUndo(t *testing.T) {
	ctx := context.Background()
	f, c := newFake(t)
	local, state := t.TempDir(), t.TempDir()
	opts := Options{StateDir: state}
	sync := func(o Options) Result {
		t.Helper()
		res, err := c.Sync(ctx, sandboxID, local, o)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	writeTree(t, local, map[string]string{"dir/a.txt": "a\nb\nc\nd\n", "b.txt": "b"})
	sync(opts)
	const mine, both = "LOCAL\nb\nc\nd\n", "LOCAL\nb\nc\nREMOTE\n"
	writeTree(t, local, map[string]string{"dir/a.txt": mine})
	writeTree(t, f.workspace, map[string]string{"dir/a.txt": "a\nb\nc\nREMOTE\n", "b.txt": "there"})
	if res := sync(Options{StateDir: state, NoMerge: true}); res.Applied || len(res.Conflicts) != 1 {
		t.Fatalf("NoMerge: %+v", res)
	}
	if res := sync(Options{StateDir: state, DryRun: true}); !reflect.DeepEqual(res.Merged, []string{"dir/a.txt"}) || readFile(t, local, "dir/a.txt") != mine {
		t.Fatalf("dry run: %+v", res)
	}
	res := sync(opts)
	if !res.Applied || !reflect.DeepEqual(res.Merged, []string{"dir/a.txt"}) || readFile(t, local, "dir/a.txt") != both || readFile(t, f.workspace, "dir/a.txt") != both {
		t.Fatalf("merge: %+v", res)
	}
	if again := sync(opts); len(again.Planned) != 0 {
		t.Fatalf("after the merge: %+v", again.Planned)
	}

	// One run holds what the pull and the merge replaced.
	kept, err := Kept(local, state)
	if err != nil || len(kept) != 1 || kept[0].ID != res.KeptAs || kept[0].Replaced != 2 || kept[0].SandboxID != sandboxID {
		t.Fatalf("kept %+v, %v", kept, err)
	}
	u, err := Undo(ctx, local, UndoOptions{From: res.KeptAs, StateDir: state})
	if err != nil || !u.Applied || u.Restored != 2 || readFile(t, local, "dir/a.txt") != mine || readFile(t, local, "b.txt") != "b" {
		t.Fatalf("undo %+v, %v", u, err)
	}
	if u, err = Undo(ctx, local, UndoOptions{From: u.KeptAs, StateDir: state}); err != nil || readFile(t, local, "dir/a.txt") != both {
		t.Fatalf("undo the undo %+v, %v", u, err)
	}
	writeTree(t, local, map[string]string{"b.txt": "since"})
	if u, err = Undo(ctx, local, UndoOptions{From: res.KeptAs, StateDir: state}); err != nil || u.Applied || len(u.Conflicts) != 1 || readFile(t, local, "dir/a.txt") != both {
		t.Fatalf("undo over a newer edit %+v, %v", u, err)
	}
	if u, err = Undo(ctx, local, UndoOptions{From: res.KeptAs, Path: "b.txt", Force: true, StateDir: state}); err != nil || u.Restored != 1 || readFile(t, local, "b.txt") != "b" {
		t.Fatalf("forced undo %+v, %v", u, err)
	}
	if _, err = Undo(ctx, local, UndoOptions{From: "nope", StateDir: state}); err == nil {
		t.Fatal("undid a sync that is not kept")
	}
}

// TestSyncLeavesOneLineEditsAConflict: what a merge would guess at changes
// nothing, beside a file that would merge.
func TestSyncLeavesOneLineEditsAConflict(t *testing.T) {
	ctx := context.Background()
	f, c := newFake(t)
	local, state := t.TempDir(), t.TempDir()
	writeTree(t, local, map[string]string{"a.txt": "a\nb\n", "good.txt": "1\n2\n3\n"})
	if res, err := c.Sync(ctx, sandboxID, local, Options{StateDir: state}); err != nil || !res.Applied {
		t.Fatalf("%+v %v", res, err)
	}
	writeTree(t, local, map[string]string{"a.txt": "L\nb\n", "good.txt": "L\n2\n3\n"})
	writeTree(t, f.workspace, map[string]string{"a.txt": "R\nb\n", "good.txt": "1\n2\nR\n"})
	res, err := c.Sync(ctx, sandboxID, local, Options{StateDir: state})
	if err != nil || res.Applied || len(res.Conflicts) != 1 || res.Conflicts[0].Path != "a.txt" || res.KeptAs != "" || readFile(t, local, "good.txt") != "L\n2\n3\n" {
		t.Fatalf("%+v %v", res, err)
	}
}

// TestWatchFollowsBothSides: a watch carries changes each way, starts no sync
// for its own writes or ignored paths, reports a conflict and goes on, and
// ends with its context or the session.
func TestWatchFollowsBothSides(t *testing.T) {
	f, c := newFake(t)
	local := t.TempDir()
	writeTree(t, local, map[string]string{"a.txt": "a", ".gitignore": "out/\n"})
	var mu sync.Mutex
	var seen []string
	planned := func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(seen, "; ")
	}
	o := WatchOptions{Options: Options{StateDir: t.TempDir(), NoMerge: true}, Poll: 20 * time.Millisecond, OnSync: func(r Result) {
		mu.Lock()
		defer mu.Unlock()
		for _, op := range r.Planned {
			seen = append(seen, op.Side+" "+op.Op+" "+op.Path)
		}
		for _, cf := range r.Conflicts {
			seen = append(seen, "conflict "+cf.Path)
		}
	}}
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("timed out waiting for %s; saw %s", what, planned())
			}
		}
	}
	holds := func(root, rel, want string) func() bool {
		return func() bool {
			data, err := os.ReadFile(filepath.Join(root, rel))
			return err == nil && string(data) == want
		}
	}
	watching := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.watching) == 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Watch(ctx, sandboxID, local, o) }()
	until("the sandbox watch", watching)
	writeTree(t, local, map[string]string{"src/b.txt": "b"})
	until("a local file there", holds(f.workspace, "src/b.txt", "b"))
	writeTree(t, f.workspace, map[string]string{"c.txt": "c"})
	f.emit("c.txt")
	until("the sandbox's file here", holds(local, "c.txt", "c"))
	if err := os.Remove(filepath.Join(local, "a.txt")); err != nil {
		t.Fatal(err)
	}
	const want = "push put .gitignore; push put a.txt; push put src/b.txt; pull put c.txt; push delete a.txt"
	until("a delete there", func() bool { return planned() == want })
	f.mu.Lock()
	calls := len(f.calls)
	f.mu.Unlock()
	f.emit("out/x")
	time.Sleep(500 * time.Millisecond)
	f.mu.Lock()
	if got := f.calls[calls:]; len(got) != 0 {
		t.Errorf("an ignored change and the watch's own writes made it call %v", got)
	}
	f.mu.Unlock()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("a watch whose context ended: %v", err)
	}

	errs := make(chan error, 4)
	o.OnError = func(err error) { errs <- err }
	go func() { done <- c.Watch(context.Background(), sandboxID, local, o) }()
	until("the second sandbox watch", watching)
	writeTree(t, f.workspace, map[string]string{"c.txt": "theirs"})
	writeTree(t, local, map[string]string{"c.txt": "ours"})
	until("the conflict", func() bool { return strings.Contains(planned(), "conflict c.txt") })
	writeTree(t, local, map[string]string{"c.txt": "theirs", "d.txt": "d"})
	until("the next change", holds(f.workspace, "d.txt", "d"))
	f.mu.Lock()
	f.ended = true
	f.mu.Unlock()
	if err := os.RemoveAll(f.workspace); err != nil {
		t.Fatal(err)
	}
	writeTree(t, local, map[string]string{"e.txt": "e"})
	if err := <-done; !errors.Is(err, ErrSessionEnded) || len(errs) != 1 {
		t.Fatalf("a watch whose session ended: %v, %d errors", err, len(errs))
	}
}

// TestSyncEmptyDirectories: an empty directory made or removed on one side
// is on the other; a session that cannot list them syncs its files.
func TestSyncEmptyDirectories(t *testing.T) {
	f, c := newFake(t)
	local := t.TempDir()
	o := Options{To: "app", StateDir: t.TempDir()}
	run := func(want ...string) {
		t.Helper()
		res, err := c.Sync(context.Background(), sandboxID, local, o)
		var got []string
		for _, op := range res.Planned {
			got = append(got, op.Side+" "+op.Op+" "+op.Path)
		}
		if err != nil || !res.Applied || !slices.Equal(got, want) {
			t.Fatalf("planned %q, want %q (%v)", got, want, err)
		}
	}
	for _, d := range []string{filepath.Join(local, "mine/deep"), filepath.Join(f.workspace, "app2")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run("push mkdir mine/deep") // into a directory the sandbox does not have yet
	run()
	if err := os.MkdirAll(filepath.Join(f.workspace, "app/theirs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(local, "mine")); err != nil {
		t.Fatal(err)
	}
	run("pull mkdir theirs", "push rmdir mine/deep")
	if exists(f.workspace, "app/mine") || !exists(local, "theirs") {
		t.Fatal("the directories did not follow")
	}
	run()
	f.noDirs = true
	writeTree(t, local, map[string]string{"a.txt": "a", "b/c.txt": "c"})
	if err := os.MkdirAll(filepath.Join(local, "later"), 0o755); err != nil {
		t.Fatal(err)
	}
	run("push put a.txt", "push put b/c.txt")
	f.noDirs = false
	run("push mkdir later")
}

// TestSyncLeavesOutWhatItCannotRead: an unreadable file or directory stays as
// it is on both sides and is named; everything else syncs.
func TestSyncLeavesOutWhatItCannotRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a user whose permissions count")
	}
	f, c := newFake(t)
	local, o := t.TempDir(), Options{StateDir: t.TempDir()}
	modes := func(file, dir os.FileMode) {
		if err := errors.Join(os.Chmod(filepath.Join(local, "locked [1] "), file), os.Chmod(filepath.Join(local, "shut"), dir)); err != nil {
			t.Fatal(err)
		}
	}
	run := func(planned, skipped []string) {
		t.Helper()
		res, err := c.Sync(context.Background(), sandboxID, local, o)
		var ops, left []string
		for _, op := range res.Planned {
			ops = append(ops, op.Side+" "+op.Op+" "+op.Path)
		}
		for _, s := range res.Skipped {
			left = append(left, s.Path)
		}
		slices.Sort(left)
		if err != nil || !res.Applied || !slices.Equal(ops, planned) || !slices.Equal(left, skipped) {
			t.Fatalf("planned %q, want %q; skipped %q, want %q (%v)", ops, planned, left, skipped, err)
		}
	}
	writeTree(t, local, map[string]string{"locked [1] ": "one", "shut/a": "one", "b": "one"})
	run([]string{"push put b", "push put locked [1] ", "push put shut/a"}, nil)
	modes(0, 0)
	t.Cleanup(func() { modes(0o644, 0o755) })
	writeTree(t, local, map[string]string{"b": "two"})
	run([]string{"push put b"}, []string{"locked [1] ", "shut"})
	if got := readFile(t, f.workspace, "locked [1] ") + readFile(t, f.workspace, "shut/a") + readFile(t, f.workspace, "b"); got != "oneonetwo" {
		t.Fatalf("the sandbox holds %q", got)
	}
	// What the sandbox changed meanwhile comes here afterwards.
	writeTree(t, f.workspace, map[string]string{"locked [1] ": "theirs"})
	if err := os.Remove(filepath.Join(f.workspace, "shut/a")); err != nil {
		t.Fatal(err)
	}
	run(nil, []string{"locked [1] ", "shut"})
	modes(0o644, 0o755)
	run([]string{"pull put locked [1] ", "pull delete shut/a", "pull mkdir shut"}, nil)
	if got := readFile(t, local, "locked [1] "); got != "theirs" || exists(local, "shut/a") {
		t.Fatalf("holds %q, shut/a: %v", got, exists(local, "shut/a"))
	}
}

// TestSyncRecordsTheLocalID: the CLI finds the record of a moved directory by
// it, whichever of the two wrote the record.
func TestSyncRecordsTheLocalID(t *testing.T) {
	_, c := newFake(t)
	local, state := t.TempDir(), t.TempDir()
	writeTree(t, local, map[string]string{"a": "one"})
	if _, err := c.Sync(context.Background(), sandboxID, local, Options{StateDir: state}); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(local)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	want, _ := wsync.DirID(root)
	if want == "" {
		t.Skip("directories have no ID here")
	}
	if got := loadBase(BasePath(state, sandboxID, local, "."), sandboxID, local, ".").LocalID; got != want {
		t.Fatalf("the record holds %q, want %q", got, want)
	}
}
