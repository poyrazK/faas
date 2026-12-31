package sandboxtransfer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// fakeSandboxes serves the sync routes of sandboxes over local directories,
// with the reader and writer the guest uses.
type fakeSandboxes struct {
	t    *testing.T
	dirs map[string]string
	// beforeSync runs before a target reads its changes.
	beforeSync func()
	syncs      int
	client     *api.Client
	// chunks are each sandbox's store, and indexes where its files hold some.
	// Without indexes, sandboxes know no chunks.
	chunks  map[string]map[string][]byte
	indexes map[string]*wsync.ChunkIndex
	// sent counts the chunks put; dropPuts fails that many puts.
	sent, dropPuts int
	// transfer answers files:transfer.
	transfer func(http.ResponseWriter, api.SandboxTransferRequest)
}

func (f *fakeSandboxes) index(id string, chunked bool) *wsync.ChunkIndex {
	if !chunked || f.indexes == nil {
		return nil
	}
	if f.indexes[id] == nil {
		f.indexes[id] = wsync.NewChunkIndex(1000)
	}
	return f.indexes[id]
}

func (f *fakeSandboxes) chunk(id string, root *os.Root) wsync.ChunkSource {
	return func(h string) ([]byte, bool) {
		if data, ok := f.chunks[id][h]; ok {
			return data, true
		}
		if idx := f.index(id, true); idx != nil {
			return idx.Read(root, h)
		}
		return nil, false
	}
}

func (f *fakeSandboxes) chunkOp(w http.ResponseWriter, r *http.Request, id, op, dir string, root *os.Root) {
	switch op {
	case "files:chunks-missing":
		var in struct{ Hashes, Sources []string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			f.t.Error(err)
		}
		for _, p := range in.Sources {
			if _, err := f.index(id, true).AddFile(root, path.Join(dir, p)); err != nil {
				f.t.Error(err)
			}
		}
		missing := []string{}
		for _, h := range in.Hashes {
			if _, ok := f.chunk(id, root)(h); !ok {
				missing = append(missing, h)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string][]string{"missing": missing})
	case "files:chunks-put":
		if f.dropPuts > 0 {
			f.dropPuts--
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if f.chunks[id] == nil {
			f.chunks[id] = map[string][]byte{}
		}
		if _, err := wsync.ReadChunks(r.Body, 1000, func(h string, data []byte) error {
			f.chunks[id][h] = data
			f.sent++
			return nil
		}); err != nil {
			f.t.Error(err)
		}
		_, _ = w.Write([]byte("{}"))
	default:
		data, _ := io.ReadAll(r.Body)
		if err := wsync.WriteChunks(w, strings.Fields(string(data)), f.chunk(id, root)); err != nil {
			f.t.Error(err)
		}
	}
}

func (f *fakeSandboxes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id, op, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/sandboxes/"), "/")
	if r.Header.Get("Authorization") != "Bearer token-"+id {
		f.t.Errorf("%s %s used the wrong token", r.Method, r.URL)
	}
	root, err := os.OpenRoot(f.dirs[id])
	if err != nil {
		f.t.Error(err)
		return
	}
	defer func() { _ = root.Close() }()
	dir := r.URL.Query().Get("path")
	problem := func(status int, p *api.Problem) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(p)
	}
	switch op {
	case "files:manifest":
		var req api.SandboxManifestRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if _, err := root.Stat(req.Path); err != nil {
			problem(http.StatusNotFound, api.NewProblem(http.StatusNotFound, api.CodeSandboxEntryNotFound, "Not found", "no directory"))
			return
		}
		m, err := wsync.NewMatcher(req.Ignore)
		if err != nil {
			f.t.Error(err)
		}
		res, err := wsync.Scan(r.Context(), root, req.Path, wsync.ScanOptions{Matcher: m, Dirs: req.Dirs})
		if err != nil {
			f.t.Error(err)
		}
		for _, e := range res.Entries {
			_ = json.NewEncoder(w).Encode(api.SandboxManifestLine{Path: e.Path, Type: e.Type, Mode: e.Mode, Size: e.Size, Hash: e.Hash})
		}
		for _, p := range res.Dirs.List() {
			l := api.SandboxManifestLine{Path: p, Type: wsync.TypeDir}
			if res.Dirs[p] {
				l.Size = 1
			}
			_ = json.NewEncoder(w).Encode(l)
		}
		_ = json.NewEncoder(w).Encode(api.SandboxManifestLine{End: &api.SandboxManifestEnd{Dirs: req.Dirs}})
	case "files:fetch":
		data, _ := io.ReadAll(r.Body)
		if err := wsync.WriteFetchStream(w, root, dir, strings.Fields(string(data)), wsync.FetchOptions{MaxBytes: 1 << 30, Index: f.index(id, r.URL.Query().Get("chunked") == "true")}); err != nil {
			f.t.Logf("fetch: %v", err) // a caller may stop reading
		}
	case "files:chunks-missing", "files:chunks-put", "files:chunks-get":
		f.chunkOp(w, r, id, op, dir, root)
	case "files:transfer":
		var req api.SandboxTransferRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			f.t.Error(err)
		}
		f.transfer(w, req)
	case "files:sync":
		f.syncs++
		if f.beforeSync != nil {
			f.beforeSync()
		}
		res, err := wsync.Apply(r.Context(), root, dir, r.Body, wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + uuid.NewString(), MaxEntries: 1000, MaxBytes: 1 << 30, Chunks: f.chunk(id, root)})
		if err != nil {
			problem(http.StatusBadRequest, api.NewProblem(http.StatusBadRequest, "sandbox_invalid_request", "Refused", err.Error()))
			return
		}
		if !res.Applied {
			p := api.NewProblem(http.StatusConflict, api.CodeSandboxSyncConflict, "Sync conflict", "conflict")
			for _, c := range res.Conflicts {
				p.SyncConflicts = append(p.SyncConflicts, api.SandboxSyncConflict(c))
			}
			problem(http.StatusConflict, p)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxSyncResult{Applied: true, Written: res.Written, Deleted: res.Deleted, Bytes: res.Bytes})
	case "files":
		data, _ := io.ReadAll(r.Body)
		name := strings.TrimPrefix(dir, "/workspace/")
		if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			f.t.Error(err)
		}
		if err := root.WriteFile(name, data, 0o644); err != nil {
			f.t.Error(err)
		}
		_, _ = w.Write([]byte("{}"))
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL)
	}
}

func (f *fakeSandboxes) put(id string, files map[string]string) {
	f.t.Helper()
	for p, text := range files {
		p = filepath.Join(f.dirs[id], p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fakeSandboxes) get(id, p string) string {
	data, err := os.ReadFile(filepath.Join(f.dirs[id], p))
	if err != nil {
		return "(none)"
	}
	return string(data)
}

// fork copies a sandbox's whole workspace, as a fork's disk does.
func (f *fakeSandboxes) fork(from, to string) {
	f.t.Helper()
	f.dirs[to] = f.t.TempDir()
	if err := os.CopyFS(f.dirs[to], os.DirFS(f.dirs[from])); err != nil {
		f.t.Fatal(err)
	}
}

func setup(t *testing.T) (*fakeSandboxes, func(from, to string, o Options) (Result, error)) {
	f := &fakeSandboxes{t: t, dirs: map[string]string{"a": t.TempDir(), "b": t.TempDir()}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.client = api.NewClient(srv.URL, "key")
	return f, func(from, to string, o Options) (Result, error) {
		o.From, o.To = End{from, "token-" + from, "app"}, End{to, "token-" + to, "app"}
		if o.MaxEntries == 0 {
			o.MaxEntries, o.MaxBytes = 100, 1<<20
		}
		return Run(context.Background(), f.client, o)
	}
}

func applied(t *testing.T, res Result, err error) Result {
	t.Helper()
	if err != nil || !res.Applied || res.Note != "" {
		t.Fatalf("%+v %v", res, err)
	}
	return res
}

// TestForksWorkComesBack: two forks edit apart; each one's changes come back
// to the session they were forked from, deletes included.
func TestForksWorkComesBack(t *testing.T) {
	f, run := setup(t)
	f.put("a", map[string]string{"app/x": "one", "app/y": "one", "app/gone": "one", "app/.gitignore": "*.log\n", "app/sub/.gitignore": "out/\n"})
	res, err := run("a", "b", Options{})
	if res = applied(t, res, err); !res.First || res.Written != 5 {
		t.Fatalf("a first transfer into an empty directory: %+v", res)
	}
	if err := MarkFork(context.Background(), f.client, "b", "token-b", 100); err != nil {
		t.Fatal(err)
	}
	f.fork("b", "fork1")
	f.fork("b", "fork2")
	f.put("fork1", map[string]string{"app/x": "fork1", "app/new/n": "n", "app/debug.log": "skip", "app/sub/out/o": "skip", "app/node_modules/m": "skip"})
	if err := os.Remove(filepath.Join(f.dirs["fork1"], "app/gone")); err != nil {
		t.Fatal(err)
	}
	f.put("fork2", map[string]string{"app/y": "fork2"})
	// b holds the fork point, and the forks took b's record of a along.
	for _, to := range []string{"b", "a", "fork2"} {
		res, err := run("fork1", to, Options{})
		if res = applied(t, res, err); res.First || res.Written != 2 || res.Deleted != 1 {
			t.Fatalf("fork1 to %s: %+v", to, res)
		}
		if f.get(to, "app/x") != "fork1" || f.get(to, "app/new/n") != "n" || f.get(to, "app/gone") != "(none)" ||
			f.get(to, "app/debug.log")+f.get(to, "app/sub/out/o")+f.get(to, "app/node_modules/m") != "(none)(none)(none)" {
			t.Fatalf("fork1 to %s brought the wrong files", to)
		}
	}
	res, err = run("fork2", "b", Options{})
	if res = applied(t, res, err); res.First || res.Written != 1 || f.get("b", "app/y") != "fork2" || f.get("b", "app/x") != "fork1" {
		t.Fatalf("fork2 to b: %+v", res)
	}

	// A fork of a fork still finds the first point.
	if err := MarkFork(context.Background(), f.client, "fork2", "token-fork2", 100); err != nil {
		t.Fatal(err)
	}
	f.fork("fork2", "deep")
	f.put("deep", map[string]string{"app/x": "deep"})
	res, err = run("deep", "fork1", Options{DryRun: true})
	if err != nil || res.First {
		t.Fatalf("a fork's fork: %+v %v", res, err)
	}
	if left, _ := filepath.Glob(filepath.Join(f.dirs["b"], "app", wsync.StagingPrefix+"*")); len(left) != 0 {
		t.Fatalf("records inside the synced directory: %v", left)
	}
}

func TestTransferConflictsAndRecords(t *testing.T) {
	f, run := setup(t)
	f.put("a", map[string]string{"app/x": "one", "app/y": "one", "app/z": "one"})
	res, err := run("a", "b", Options{})
	applied(t, res, err)
	if f.get("b", "app/x") != "one" {
		t.Fatal("nothing arrived")
	}
	// The record works both ways: b's edit is not a conflict in a.
	f.put("b", map[string]string{"app/x": "b"})
	f.put("a", map[string]string{"app/y": "a"})
	res, err = run("b", "a", Options{})
	if res = applied(t, res, err); res.Written != 1 || !reflect.DeepEqual(res.Kept, []string{"y"}) || f.get("a", "app/x") != "b" || f.get("a", "app/y") != "a" {
		t.Fatalf("b's edit: %+v", res)
	}

	// Both edit x: nothing changes, y included, until the caller decides.
	f.put("a", map[string]string{"app/x": "from a"})
	f.put("b", map[string]string{"app/x": "from b"})
	syncs := f.syncs
	res, err = run("a", "b", Options{})
	if err != nil || res.Applied || len(res.Conflicts) != 1 || res.Conflicts[0].Path != "x" || f.syncs != syncs || f.get("b", "app/y") != "one" {
		t.Fatalf("a conflict: %+v %v", res, err)
	}
	res, err = run("a", "b", Options{OnConflict: OnConflictTo})
	if applied(t, res, err); f.get("b", "app/x") != "from b" || f.get("b", "app/y") != "a" {
		t.Fatalf("keeping b's: %+v", res)
	}
	res, err = run("a", "b", Options{})
	if res = applied(t, res, err); res.Written != 0 {
		t.Fatalf("a decided conflict came back: %+v", res)
	}
	f.put("a", map[string]string{"app/x": "from a again"})
	res, err = run("a", "b", Options{OnConflict: OnConflictFrom})
	if applied(t, res, err); f.get("b", "app/x") != "from a again" {
		t.Fatalf("taking a's: %+v", res)
	}
}

func TestTransferOnlyDryRunAndLimits(t *testing.T) {
	f, run := setup(t)
	f.put("a", map[string]string{"app/src/x": "one", "app/y": "one"})
	res, err := run("a", "b", Options{DryRun: true})
	if err != nil || res.Applied || len(res.Changes) != 2 || f.syncs != 0 {
		t.Fatalf("dry run: %+v %v", res, err)
	}
	y := res.Changes[1]
	src := wsync.Selection{{Path: "src"}}
	res, err = run("a", "b", Options{Only: src})
	if applied(t, res, err); f.get("b", "app/src/x") != "one" || f.get("b", "app/y") != "(none)" || !reflect.DeepEqual(res.LeftOut, []string{"y"}) {
		t.Fatalf("only src: %+v", res)
	}
	f.put("a", map[string]string{"app/y": "two"})
	if _, err = run("a", "b", Options{Only: wsync.Selection{{Path: y.Path, Version: y.Version}}}); err == nil || !strings.Contains(err.Error(), "changed y since") {
		t.Fatalf("a reviewed file that changed: %v", err)
	}
	if _, err = run("a", "b", Options{MaxEntries: 1, MaxBytes: 1}); err == nil || !strings.Contains(err.Error(), "more than 1 files") {
		t.Fatalf("too many files: %v", err)
	}
	if _, err = run("a", "b", Options{MaxEntries: 100, MaxBytes: 1}); err == nil || !strings.Contains(err.Error(), "over the 1") {
		t.Fatalf("too many bytes: %v", err)
	}
	if _, err = run("a", "a", Options{}); err == nil {
		t.Fatal("a sandbox was transferred to itself")
	}
	// The target is written to while the files are on their way.
	f.beforeSync = func() { f.put("b", map[string]string{"app/y": "meanwhile"}) }
	res, err = run("a", "b", Options{})
	if err != nil || res.Applied || len(res.Conflicts) != 1 || f.get("b", "app/y") != "meanwhile" {
		t.Fatalf("a write meanwhile: %+v %v", res, err)
	}
}

func TestTransferHoldsBulkDeletes(t *testing.T) {
	f, run := setup(t)
	files := map[string]string{}
	for _, n := range strings.Split("abcdefghijklmnopqrst", "") {
		files["app/"+n] = n
	}
	f.put("a", files)
	res, err := run("a", "b", Options{})
	applied(t, res, err)
	for _, n := range strings.Split("abcdefghijklmno", "") {
		if err := os.Remove(filepath.Join(f.dirs["a"], "app", n)); err != nil {
			t.Fatal(err)
		}
	}
	res, err = run("a", "b", Options{})
	if err != nil || res.Applied || res.HeldDeletes == nil || res.HeldDeletes.Lost != 15 || f.get("b", "app/a") != "a" {
		t.Fatalf("held: %+v %v", res, err)
	}
	res, err = run("a", "b", Options{AllowDeletes: true})
	if res = applied(t, res, err); res.Deleted != 15 || f.get("b", "app/a") != "(none)" {
		t.Fatalf("allowed: %+v", res)
	}
}
