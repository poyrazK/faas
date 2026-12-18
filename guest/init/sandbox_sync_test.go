package main

// adr: 20261218140941 — workspace sync: file_manifest hashes the workspace
// with the client's ignore patterns and file_apply applies a push only when
// nothing it replaces changed, never through a link or into template state.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
