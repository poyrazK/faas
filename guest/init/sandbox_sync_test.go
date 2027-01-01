package main

// adr: 20261218140941 — workspace sync: file_manifest hashes the workspace
// with the client's ignore patterns and file_apply applies a push only when
// nothing it replaces changed, never through a link or into template state.

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

func (f *sandboxFixture) manifest(t *testing.T, path string, ignore ...string) wsync.Index {
	t.Helper()
	got := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileManifest, Path: path, Ignore: ignore, MaxEntries: 100}, nil, nil)
	var res sandboxproto.ManifestResult
	got.decode(t, &res)
	var entries []wsync.Entry
	sc := bufio.NewScanner(&got.data)
	for sc.Scan() {
		var e wsync.Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("manifest line %q: %v", sc.Text(), err)
		}
		entries = append(entries, e)
	}
	if len(entries) != res.Entries {
		t.Fatalf("manifest streamed %d entries, result says %d", len(entries), res.Entries)
	}
	return wsync.NewIndex(entries)
}

func localPush(t *testing.T, files map[string]string, base, remote wsync.Index) ([]wsync.Op, []byte) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	scanned, err := wsync.Scan(t.Context(), root, ".", wsync.ScanOptions{Limits: wsync.ScanLimits{MaxEntries: 100}})
	if err != nil {
		t.Fatal(err)
	}
	plan := wsync.PlanPush(base, wsync.NewIndex(scanned.Entries), remote, wsync.OnConflictFail)
	var buf bytes.Buffer
	if err := wsync.WriteStream(&buf, root, plan.Push, false); err != nil {
		t.Fatal(err)
	}
	return plan.Push, buf.Bytes()
}

func applyReq(path string) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpFileApply, Path: path, MaxBytes: 1 << 20, MaxEntries: 100}
}

func TestSandboxSyncManifestAndApply(t *testing.T) {
	f := newSandboxFixture(t)
	if err := os.MkdirAll(filepath.Join(f.workspace, "app/node_modules/x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"app/old.txt": "old", "app/node_modules/x/i.js": "dep", "app/debug.log": "log"} {
		if err := os.WriteFile(filepath.Join(f.workspace, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	remote := f.manifest(t, "app", "node_modules/", "*.log")
	if len(remote) != 1 || remote["old.txt"].Size != 3 {
		t.Fatalf("manifest = %+v", remote)
	}
	// The client agreed on old.txt last time, then deleted it and added two files.
	ops, stream := localPush(t, map[string]string{"new.txt": "new", "src/main.go": "package main"}, remote, remote)
	if len(ops) != 3 {
		t.Fatalf("ops = %+v", ops)
	}
	var res wsync.ApplyResult
	f.call(t, applyReq("app"), bytes.NewReader(stream), nil).decode(t, &res)
	if !res.Applied || res.Written != 2 || res.Deleted != 1 {
		t.Fatalf("apply = %+v", res)
	}
	if got, _ := os.ReadFile(filepath.Join(f.workspace, "app/src/main.go")); string(got) != "package main" {
		t.Fatalf("main.go = %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.workspace, "app/old.txt")); !os.IsNotExist(err) {
		t.Fatal("old.txt was not deleted")
	}
	after := f.manifest(t, "app", "node_modules/", "*.log")
	if len(after) != 2 || after["new.txt"].Hash == "" {
		t.Fatalf("manifest after = %+v", after)
	}

	// A push based on an older manifest meets a newer remote file: conflict,
	// and nothing changes.
	if err := os.WriteFile(filepath.Join(f.workspace, "app/new.txt"), []byte("edited in the sandbox"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stream = localPush(t, map[string]string{"new.txt": "edited locally", "src/main.go": "package main", "extra": "x"}, after, after)
	f.call(t, applyReq("app"), bytes.NewReader(stream), nil).decode(t, &res)
	if res.Applied || len(res.Conflicts) != 1 || res.Conflicts[0].Path != "new.txt" {
		t.Fatalf("conflicting apply = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(f.workspace, "app/extra")); !os.IsNotExist(err) {
		t.Fatal("a conflicting apply wrote other files")
	}
	entries, _ := os.ReadDir(filepath.Join(f.workspace, "app"))
	for _, e := range entries {
		if len(e.Name()) > len(wsync.StagingPrefix) && e.Name()[:len(wsync.StagingPrefix)] == wsync.StagingPrefix {
			t.Fatalf("staging directory %s left behind", e.Name())
		}
	}
}

func TestSandboxSyncRefusesLinksAndTemplateState(t *testing.T) {
	f := newSandboxFixture(t)
	const state = ".sandbox-services"
	f.srv.workspaceArchiveExclude = state
	if err := os.MkdirAll(filepath.Join(f.workspace, state), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, state, "db"), []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(f.workspace, "out")); err != nil {
		t.Fatal(err)
	}
	if m := f.manifest(t, "."); len(m) != 1 || m["out"].Type != wsync.TypeSymlink {
		t.Fatalf("root manifest = %+v (template state must not appear)", m)
	}
	for _, p := range []string{state, "out"} {
		if got := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileManifest, Path: p, MaxEntries: 10}, nil, nil); got.code() != sandboxproto.CodeOutsideWorkspace {
			t.Errorf("manifest of %s: %v", p, got.err)
		}
	}
	_, stream := localPush(t, map[string]string{state + "/db": "overwritten"}, wsync.Index{}, wsync.Index{})
	if got := f.call(t, applyReq("."), bytes.NewReader(stream), nil); got.code() != sandboxproto.CodeOutsideWorkspace {
		t.Fatalf("apply into template state: %v", got.err)
	}
	_, stream = localPush(t, map[string]string{"out/escape": "x"}, wsync.Index{}, wsync.Index{})
	if got := f.call(t, applyReq("."), bytes.NewReader(stream), nil); got.code() != sandboxproto.CodeOutsideWorkspace {
		t.Fatalf("apply through a link: %v", got.err)
	}
	if got, _ := os.ReadFile(filepath.Join(f.workspace, state, "db")); string(got) != "live" {
		t.Fatalf("template state changed: %q", got)
	}
}

func TestSandboxSyncFetch(t *testing.T) {
	f := newSandboxFixture(t)
	const state = ".sandbox-services"
	f.srv.workspaceArchiveExclude = state
	for name, body := range map[string]string{"app/a.txt": "aaa", "app/src/b.go": "b", state + "/db": "live"} {
		p := filepath.Join(f.workspace, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	req := sandboxproto.Request{Op: sandboxproto.OpFileFetch, Path: "app", MaxBytes: 1 << 20, MaxEntries: 10}
	got := f.call(t, req, bytes.NewReader([]byte("a.txt\nsrc/b.go\ngone.txt\n")), nil)
	var res sandboxproto.FetchResult
	got.decode(t, &res)
	if res.Entries != 3 {
		t.Fatalf("fetch result = %+v", res)
	}
	sr, err := wsync.NewStreamReader(&got.data)
	if err != nil {
		t.Fatal(err)
	}
	var ops []string
	for {
		op, _, err := sr.Next()
		if err != nil {
			break
		}
		ops = append(ops, op.Kind+":"+op.Path)
		if !op.Force {
			t.Errorf("%s carries a base", op.Path)
		}
	}
	if strings.Join(ops, ",") != "put:a.txt,put:src/b.go,delete:gone.txt" {
		t.Fatalf("fetched ops = %q", ops)
	}
	req.Path = "."
	if got := f.call(t, req, bytes.NewReader([]byte(state+"/db\n")), nil); got.code() != sandboxproto.CodeOutsideWorkspace {
		t.Fatalf("fetch of template state: %v", got.err)
	}
	req.MaxEntries = 1
	if got := f.call(t, req, bytes.NewReader([]byte("app/a.txt\napp/src/b.go\n")), nil); got.code() != sandboxproto.CodeTooLarge {
		t.Fatalf("fetch over max entries: %v", got.err)
	}
}

func sandboxSyncRandom(n int, seed byte) []byte {
	b := make([]byte, n)
	x := uint32(seed) + 1
	for i := range b {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = byte(x)
	}
	return b
}

// TestSandboxSyncChunks runs slice 3 through the guest ops: a delta push of
// a large file whose old version the guest holds, a resumed chunk upload,
// and a chunked fetch.
func TestSandboxSyncChunks(t *testing.T) {
	f := newSandboxFixture(t)
	old := sandboxSyncRandom(2<<20, 1)
	edited := append(append(append([]byte{}, old[:1<<20]...), []byte("EDIT")...), old[1<<20:]...)
	if err := os.MkdirAll(filepath.Join(f.workspace, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "app/big.bin"), old, 0o644); err != nil {
		t.Fatal(err)
	}
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "big.bin"), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	lroot, err := os.OpenRoot(localDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lroot.Close() }()
	lidx := wsync.NewChunkIndex(1000)
	refs, err := lidx.AddFile(lroot, "big.bin")
	if err != nil {
		t.Fatal(err)
	}
	hashes := make([]string, len(refs))
	for i, r := range refs {
		hashes[i] = r.Hash
	}
	missing := func() []string {
		body, _ := json.Marshal(sandboxproto.ChunksMissingRequest{Hashes: hashes, Sources: []string{"big.bin"}})
		var res sandboxproto.ChunksMissingResult
		f.call(t, sandboxproto.Request{Op: sandboxproto.OpChunksMissing, Path: "app"}, bytes.NewReader(body), nil).decode(t, &res)
		return res.Missing
	}
	need := missing()
	if len(need) == 0 || len(need) > 3 {
		t.Fatalf("%d of %d chunks missing", len(need), len(refs))
	}
	put := func(hs []string) sandboxproto.ChunksPutResult {
		var buf bytes.Buffer
		if err := wsync.WriteChunks(&buf, hs, func(h string) ([]byte, bool) { return lidx.Read(lroot, h) }); err != nil {
			t.Fatal(err)
		}
		var res sandboxproto.ChunksPutResult
		f.call(t, sandboxproto.Request{Op: sandboxproto.OpChunksPut, Path: "app", MaxBytes: 1 << 30}, &buf, nil).decode(t, &res)
		return res
	}
	// Send the first chunk, as if the connection then dropped; asking again
	// lists only the rest.
	put(need[:1])
	if rest := missing(); len(rest) != len(need)-1 {
		t.Fatalf("after a partial upload %d missing, want %d", len(rest), len(need)-1)
	}
	if len(need) > 1 {
		put(need[1:])
	}
	if rest := missing(); len(rest) != 0 {
		t.Fatalf("still missing %d", len(rest))
	}
	remote := f.manifest(t, "app")
	local, err := wsync.Scan(t.Context(), lroot, ".", wsync.ScanOptions{Limits: wsync.ScanLimits{MaxEntries: 10}})
	if err != nil {
		t.Fatal(err)
	}
	push := wsync.PlanPush(remote, wsync.NewIndex(local.Entries), remote, wsync.OnConflictFail).Push
	push[0].Chunks = refs
	var stream bytes.Buffer
	if err := wsync.WriteStream(&stream, lroot, push, false); err != nil {
		t.Fatal(err)
	}
	if stream.Len() > 64<<10 {
		t.Fatalf("the chunked apply stream is %d bytes", stream.Len())
	}
	bigApply := applyReq("app")
	bigApply.MaxBytes = 1 << 30
	var res wsync.ApplyResult
	f.call(t, bigApply, &stream, nil).decode(t, &res)
	if !res.Applied || res.Written != 1 {
		t.Fatalf("chunked apply = %+v", res)
	}
	if got, _ := os.ReadFile(filepath.Join(f.workspace, "app/big.bin")); !bytes.Equal(got, edited) {
		t.Fatal("assembled file differs")
	}
	// The used chunks stay for another sync of the same files (the store is
	// shared), until they are idle for sandboxChunkMaxAge.
	if left, _ := os.ReadDir(filepath.Join(f.workspace, wsync.ChunkStoreDir)); len(left) == 0 {
		t.Fatal("the apply removed chunks another sync may still need")
	}
	f.srv.now = func() time.Time { return time.Now().Add(sandboxChunkMaxAge + time.Minute) }
	var none bytes.Buffer
	if err := wsync.WriteStream(&none, lroot, nil, false); err != nil {
		t.Fatal(err)
	}
	var later wsync.ApplyResult
	f.call(t, applyReq("app"), &none, nil).decode(t, &later)
	if _, err := os.Lstat(filepath.Join(f.workspace, wsync.ChunkStoreDir)); !os.IsNotExist(err) {
		t.Fatalf("idle chunks outlived sandboxChunkMaxAge: %v", err)
	}
	f.srv.now = time.Now

	// Chunked fetch: the large file comes as a chunk list, then its chunks.
	req := sandboxproto.Request{Op: sandboxproto.OpFileFetch, Path: "app", MaxBytes: 1 << 30, MaxEntries: 10, Chunked: true}
	got := f.call(t, req, bytes.NewReader([]byte("big.bin\n")), nil)
	if got.err != nil {
		t.Fatal(got.err)
	}
	sr, err := wsync.NewStreamReader(&got.data)
	if err != nil {
		t.Fatal(err)
	}
	op, _, err := sr.Next()
	if err != nil || len(op.Chunks) == 0 {
		t.Fatalf("chunked fetch op = %+v, %v", op, err)
	}
	list := op.Chunks[0].Hash + "\n" + op.Chunks[1].Hash + "\n"
	chunks := f.call(t, sandboxproto.Request{Op: sandboxproto.OpChunksGet, Path: "app"}, bytes.NewReader([]byte(list)), nil)
	if chunks.err != nil {
		t.Fatal(chunks.err)
	}
	n, err := wsync.ReadChunks(&chunks.data, 10, func(string, []byte) error { return nil })
	if err != nil || n != 2 {
		t.Fatalf("chunks_get = %d, %v", n, err)
	}
	// A chunked apply naming unknown chunks is refused with the resend code.
	fake := append([]wsync.ChunkRef{}, refs...)
	fake[0].Hash = wsync.HashLink("nope")
	push[0].Chunks = fake
	stream.Reset()
	if err := wsync.WriteStream(&stream, lroot, push, true); err != nil {
		t.Fatal(err)
	}
	if got := f.call(t, bigApply, &stream, nil); got.code() != sandboxproto.CodeMissingChunks {
		t.Fatalf("apply with unknown chunks: %v", got.err)
	}
}

// adr: 20261218140941 — a push whose chunk store cannot be opened fails
// with that error and ends (the upload is read, nothing hangs); a push that
// sends no chunks leaves no store behind; workspace archives skip a sync's
// staging and chunk store.
func TestSandboxSyncChunkStoreState(t *testing.T) {
	f := newSandboxFixture(t)
	store := filepath.Join(f.workspace, wsync.ChunkStoreDir)
	if err := os.WriteFile(store, []byte("in the way"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stream := localPush(t, map[string]string{"a.txt": "a"}, wsync.Index{}, wsync.Index{})
	if got := f.call(t, applyReq("app"), bytes.NewReader(stream), nil); got.code() != sandboxproto.CodeNotADirectory {
		t.Fatalf("apply with the store blocked = %v", got.err)
	}
	// The call ended cleanly: the next one runs.
	if err := os.Remove(store); err != nil {
		t.Fatal(err)
	}
	var res wsync.ApplyResult
	f.call(t, applyReq("app"), bytes.NewReader(stream), nil).decode(t, &res)
	if !res.Applied || res.Written != 1 {
		t.Fatalf("apply = %+v", res)
	}
	if _, err := os.Lstat(store); !os.IsNotExist(err) {
		t.Fatal("a push without chunks left a chunk store")
	}

	// An archive of the workspace leaves out sync state, and only that: a
	// user's directory that merely starts with the prefix is kept.
	staging := wsync.StagingPrefix + "0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e"
	folder := wsync.FolderStageName(time.Unix(1766750000, 0), "0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e")
	for _, name := range []string{wsync.ChunkStoreDir + "/abc", folder + "/half", staging + "/0", "app/" + staging + "/1", "app/" + wsync.StagingPrefix + "notes/n"} {
		p := filepath.Join(f.workspace, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("state"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := f.call(t, sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Path: ".", MaxBytes: 1 << 20}, nil, nil)
	var archived sandboxproto.ArchiveResult
	got.decode(t, &archived)
	gz, err := gzip.NewReader(&got.data)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	sawApp, sawNotes := false, false
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		if strings.Contains(hdr.Name, wsync.ChunkStoreDir) || strings.Contains(hdr.Name, staging) || strings.Contains(hdr.Name, folder) {
			t.Errorf("the archive holds %s", hdr.Name)
		}
		sawApp = sawApp || strings.Contains(hdr.Name, "app/a.txt")
		sawNotes = sawNotes || strings.Contains(hdr.Name, "app/"+wsync.StagingPrefix+"notes/n")
	}
	if !sawApp || !sawNotes {
		t.Fatalf("the archive lost app/a.txt (%v) or the user's %snotes (%v)", sawApp, wsync.StagingPrefix, sawNotes)
	}
}

// TestWorkspaceTrackingSkipsSyncState: a workspace diff does not report the
// sync's chunk store or staging directories, only workspace content.
func TestWorkspaceTrackingSkipsSyncState(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "app/a.txt", "a")
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{Path: "."})
	staging := wsync.StagingPrefix + "0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e"
	folder := wsync.FolderStageName(time.Unix(1766750000, 0), "0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e")
	for _, name := range []string{wsync.ChunkStoreDir + "/abc", folder + "/half", "app/" + staging + "/0", "app/new.txt", "app/" + wsync.StagingPrefix + "notes/n"} {
		writeSearchFile(t, f, name, "x")
	}
	page := compareWorkspace(t, f, trackingDiff(base.BaselineID, false))
	added := slices.Sorted(slices.Values(page.Added))
	if want := []string{"app/" + wsync.StagingPrefix + "notes/n", "app/new.txt"}; !slices.Equal(added, want) {
		t.Fatalf("added = %v, want %v", added, want)
	}
}

// adr: 20261218140941 amendment 12 — a manifest asked for directories lists
// those that hold nothing synced, and an apply makes and removes them; one
// that was not asked lists none.
func TestSandboxSyncEmptyDirectories(t *testing.T) {
	f := newSandboxFixture(t)
	for _, d := range []string{"app/empty", "app/logs", "app/old"} {
		if err := os.MkdirAll(filepath.Join(f.workspace, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "app/logs/x.log"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m := f.manifest(t, "app", "*.log"); len(m) != 0 {
		t.Fatalf("a manifest not asked for directories = %+v", m)
	}
	var buf bytes.Buffer
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := wsync.WriteStream(&buf, root, wsync.DirPlan{PushMake: []string{"new/deep"}, PushRemove: []string{"logs", "old"}}.PushOps(), false); err != nil {
		t.Fatal(err)
	}
	applied := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileApply, Path: "app", MaxEntries: 100, MaxBytes: 1 << 20}, &buf, nil)
	var done wsync.ApplyResult
	applied.decode(t, &done)
	got := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileManifest, Path: "app", Ignore: []string{"*.log"}, MaxEntries: 100, Dirs: true}, nil, nil)
	var res sandboxproto.ManifestResult
	got.decode(t, &res)
	want := `{"path":"empty","type":"dir","hash":""}
{"path":"logs","type":"dir","size":1,"hash":""}
{"path":"new/deep","type":"dir","hash":""}
`
	if !done.Applied || !res.Dirs || res.Entries != 0 || got.data.String() != want {
		t.Fatalf("applied %+v, result %+v, manifest %s", done, res, got.data.String())
	}
}

// adr: 20261228093500 — a sync may write a volume the session writes, and
// keeps its chunks out of it.
func TestSandboxSyncWritesAVolume(t *testing.T) {
	f := newSandboxFixture(t)
	volume, reader := t.TempDir(), t.TempDir()
	f.srv.namedVolumes = []namedVolume{{mountPath: reader, readOnly: true}, {mountPath: volume}}
	if err := os.Mkdir(filepath.Join(volume, "lost+found"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volume, "lost+found", "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volume, "old"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "old"), []byte("the workspace's"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := f.manifest(t, volume)
	if len(remote) != 1 || remote["old"].Size != 3 {
		t.Fatalf("manifest = %+v", remote)
	}

	big := strings.Repeat("0123456789abcdef", wsync.ChunkThreshold/8)
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "big"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(local)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	scanned, err := wsync.Scan(t.Context(), root, ".", wsync.ScanOptions{Limits: wsync.ScanLimits{MaxEntries: 10}})
	if err != nil {
		t.Fatal(err)
	}
	ops := wsync.PlanPush(remote, wsync.NewIndex(scanned.Entries), remote, wsync.OnConflictFail).Push
	idx := wsync.NewChunkIndex(1000)
	var hashes []string
	for i := range ops {
		if ops[i].Path != "big" {
			continue
		}
		if ops[i].Chunks, err = idx.AddFile(root, "big"); err != nil {
			t.Fatal(err)
		}
		for _, c := range ops[i].Chunks {
			if !slices.Contains(hashes, c.Hash) {
				hashes = append(hashes, c.Hash)
			}
		}
	}
	var chunks, stream bytes.Buffer
	if err := wsync.WriteChunks(&chunks, hashes, func(h string) ([]byte, bool) { return idx.Read(root, h) }); err != nil {
		t.Fatal(err)
	}
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpChunksPut, Path: volume, MaxBytes: 1 << 30}, &chunks, nil).decode(t, &sandboxproto.ChunksPutResult{})
	if _, err := os.Stat(filepath.Join(volume, wsync.ChunkStoreDir)); !os.IsNotExist(err) {
		t.Fatalf("the volume holds the chunk store: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.workspace, wsync.ChunkStoreDir)); err != nil {
		t.Fatal(err)
	}
	if err := wsync.WriteStream(&stream, root, ops, false); err != nil {
		t.Fatal(err)
	}
	var res wsync.ApplyResult
	f.call(t, applyReq(volume), &stream, nil).decode(t, &res)
	if !res.Applied || res.Written != 1 || res.Deleted != 1 {
		t.Fatalf("apply = %+v", res)
	}
	if got, _ := os.ReadFile(filepath.Join(volume, "big")); string(got) != big {
		t.Fatalf("big has %d bytes, want %d", len(got), len(big))
	}
	if got, _ := os.ReadFile(filepath.Join(f.workspace, "old")); string(got) != "the workspace's" {
		t.Fatalf("the workspace's file = %q", got)
	}
	// The used chunks make room for the next part.
	if _, err := os.Stat(filepath.Join(f.workspace, wsync.ChunkStoreDir)); !os.IsNotExist(err) {
		t.Fatalf("the chunk store stayed: %v", err)
	}
	for _, p := range []string{reader, filepath.Dir(volume)} {
		if err := f.call(t, applyReq(p), bytes.NewReader(nil), nil).err; err == nil {
			t.Fatalf("a sync wrote %s", p)
		}
	}
}
