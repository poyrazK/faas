package sandboxdata_test

// adr: 20261218140941 — workspace sync: files:manifest streams NDJSON with
// a closing end line, files:sync answers 409 sandbox_sync_conflict with the
// paths, and both refuse an image older than sync as unsupported.

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const syncHash = "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb"

// syncGuest answers file_manifest and file_apply: path "old" is a guest
// without the ops, "broken" fails after the first entry, "conflict" is an
// apply that meets a remote change.
func syncGuest(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	if req.Path == "old" {
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: `unknown op "` + req.Op + `"`}
	}
	if (req.Path == "strict" && (len(req.Ignore) > 0 || req.Chunked)) || (req.Path == "nodirs" && req.Dirs) {
		// A vmmd or guest-init from before the field refuses the request.
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the sandbox request is not valid JSON"}
	}
	if req.Op == sandboxproto.OpFileManifest {
		_, _ = call.Data().Write([]byte(`{"path":"a.txt","type":"file","mode":420,"size":1,"hash":"` + syncHash + `"}` + "\n"))
		if req.Path == "broken" {
			return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInternal, Message: "disk error"}
		}
		return sandboxproto.ManifestResult{Entries: 1, Bytes: 1, Dirs: req.Dirs}, nil
	}
	switch req.Op {
	case sandboxproto.OpChunksMissing:
		var in sandboxproto.ChunksMissingRequest
		var body strings.Builder
		if _, err := call.ReadUpload(&body, 1<<20); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body.String()), &in); err != nil {
			return nil, err
		}
		return sandboxproto.ChunksMissingResult{Missing: in.Hashes[1:]}, nil
	case sandboxproto.OpChunksPut:
		if req.Path == "full" {
			_, _ = call.ReadUpload(io.Discard, 1<<20)
			return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeMissingChunks, Message: "missing"}
		}
		n, err := call.ReadUpload(io.Discard, 1<<20)
		return sandboxproto.ChunksPutResult{Stored: 1, Bytes: n}, err
	case sandboxproto.OpChunksGet:
		var list strings.Builder
		if _, err := call.ReadUpload(&list, 1<<20); err != nil {
			return nil, err
		}
		_, _ = call.Data().Write([]byte("chunks-of:" + list.String()))
		return sandboxproto.FetchResult{Entries: 1}, nil
	}
	if req.Op == sandboxproto.OpFileFetch {
		var list strings.Builder
		if _, err := call.ReadUpload(&list, 1<<20); err != nil {
			return nil, err
		}
		_, _ = call.Data().Write([]byte("stream-of:" + list.String()))
		if req.Path == "broken" {
			return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInternal, Message: "disk error"}
		}
		return sandboxproto.FetchResult{Entries: strings.Count(list.String(), "\n")}, nil
	}
	n, err := call.ReadUpload(io.Discard, 1<<20)
	if err != nil {
		return nil, err
	}
	if req.Path == "conflict" {
		return wsync.ApplyResult{Conflicts: []wsync.Conflict{{Path: "a.txt", Local: "f:" + syncHash, Remote: wsync.Absent, Base: "f:" + syncHash}}}, nil
	}
	return wsync.ApplyResult{Applied: true, Written: 2, Deleted: 1, Bytes: n}, nil
}

func TestFileManifestStreamsNDJSON(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:manifest", f.token(t, placed()),
		strings.NewReader(`{"path":"app","ignore":["node_modules/","*.log"]}`))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
	var lines []api.SandboxManifestLine
	sc := bufio.NewScanner(rec.Body)
	for sc.Scan() {
		var l api.SandboxManifestLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		lines = append(lines, l)
	}
	if len(lines) != 2 || lines[0].Path != "a.txt" || lines[0].Hash != syncHash || lines[1].End == nil || lines[1].End.Entries != 1 {
		t.Fatalf("lines = %+v", lines)
	}
	req := f.vmmd.requests()[0]
	if req.Op != sandboxproto.OpFileManifest || req.Path != "app" || len(req.Ignore) != 2 || req.MaxEntries != api.SandboxArchiveEntriesMax {
		t.Fatalf("guest request = %+v", req)
	}
}

func TestFileManifestRefusals(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:manifest", f.token(t, placed()), strings.NewReader(`{"path":"old"}`))
	if rec.Code != http.StatusUnprocessableEntity || problemCode(t, rec) != api.CodeSandboxUnsupported {
		t.Fatalf("old image: %d %s", rec.Code, rec.Body)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:manifest", f.token(t, placed()), strings.NewReader(`{"ignore":["a[b"]}`))
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad pattern: %d %s", rec.Code, rec.Body)
	}
	if len(f.vmmd.requests()) != 1 {
		t.Fatal("a bad pattern reached the guest")
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:manifest", f.token(t, placed()), strings.NewReader(`{"path":"strict","ignore":["*.log"]}`))
	if rec.Code != http.StatusUnprocessableEntity || problemCode(t, rec) != api.CodeSandboxUnsupported {
		t.Fatalf("a node from before ignore patterns: %d %s", rec.Code, rec.Body)
	}
}

// adr: 20261218140941 amendment 12 — a manifest asked for directories says
// whether it lists them; an image or node from before them still answers.
func TestFileManifestDirectories(t *testing.T) {
	for path, want := range map[string]string{
		"app":    `{"end":{"entries":1,"bytes":1,"dirs":true}}`,
		"nodirs": `{"end":{"entries":1,"bytes":1}}`,
	} {
		f := newFixture(t)
		rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:manifest", f.token(t, placed()), strings.NewReader(`{"path":"`+path+`","dirs":true}`))
		lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
		if rec.Code != http.StatusOK || len(lines) != 2 || lines[1] != want {
			t.Errorf("%s: %d %q", path, rec.Code, lines)
		}
	}
}

func TestFileManifestCutShortHasNoEndLine(t *testing.T) {
	f := newFixture(t)
	defer func() {
		if r := recover(); !isAbort(r) {
			t.Fatalf("recovered %v, want the handler aborted", r)
		}
	}()
	f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:manifest", f.token(t, placed()), strings.NewReader(`{"path":"broken"}`))
	t.Fatal("a failed manifest after its first line was not aborted")
}

func TestFileSyncAppliesAndReportsConflicts(t *testing.T) {
	f := newFixture(t)
	c := placed()
	c.WorkspaceMaxBytes = 1 << 20
	tok := f.token(t, c)
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:sync?path=app", tok, strings.NewReader("stream"))
	var res api.SandboxSyncResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &res) != nil || !res.Applied || res.Written != 2 || res.Bytes != 6 {
		t.Fatalf("sync = %d %s", rec.Code, rec.Body)
	}
	req := f.vmmd.requests()[0]
	if req.Op != sandboxproto.OpFileApply || req.Path != "app" || req.MaxBytes != 1<<20 {
		t.Fatalf("guest request = %+v", req)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:sync?path=conflict", tok, strings.NewReader("stream"))
	var p api.Problem
	if rec.Code != http.StatusConflict || json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Code != api.CodeSandboxSyncConflict ||
		len(p.SyncConflicts) != 1 || p.SyncConflicts[0].Path != "a.txt" || p.SyncConflicts[0].Remote != wsync.Absent {
		t.Fatalf("conflict = %d %s", rec.Code, rec.Body)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:sync?path=old", tok, strings.NewReader("stream"))
	if rec.Code != http.StatusUnprocessableEntity || problemCode(t, rec) != api.CodeSandboxUnsupported {
		t.Fatalf("old image: %d %s", rec.Code, rec.Body)
	}
}

func TestFileSyncNeedsWorkspaceCaps(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:sync", f.token(t, placed()), strings.NewReader("stream"))
	if rec.Code != http.StatusConflict || problemCode(t, rec) != api.CodeSandboxNotReady {
		t.Fatalf("old token: %d %s", rec.Code, rec.Body)
	}
}

func TestFileFetchStreamsFiles(t *testing.T) {
	f := newFixture(t)
	c := placed()
	c.WorkspaceMaxBytes = 1 << 20
	tok := f.token(t, c)
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:fetch?path=app", tok, strings.NewReader("a.txt\nsrc/b.go\n"))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/gzip" || rec.Body.String() != "stream-of:a.txt\nsrc/b.go\n" {
		t.Fatalf("fetch = %d %q", rec.Code, rec.Body)
	}
	if req := f.vmmd.requests()[0]; req.Op != sandboxproto.OpFileFetch || req.Path != "app" || req.MaxBytes != 1<<20 {
		t.Fatalf("guest request = %+v", req)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:fetch?path=old", tok, strings.NewReader("a\n"))
	if rec.Code != http.StatusUnprocessableEntity || problemCode(t, rec) != api.CodeSandboxUnsupported {
		t.Fatalf("old image: %d %s", rec.Code, rec.Body)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:fetch?path=strict&chunked=true", tok, strings.NewReader("a\n"))
	if rec.Code != http.StatusUnprocessableEntity || problemCode(t, rec) != api.CodeSandboxUnsupported {
		t.Fatalf("a node from before chunked fetches: %d %s", rec.Code, rec.Body)
	}
	defer func() {
		if r := recover(); !isAbort(r) {
			t.Fatalf("recovered %v, want the handler aborted", r)
		}
	}()
	f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:fetch?path=broken", tok, strings.NewReader("a\n"))
	t.Fatal("a failed fetch after its first byte was not aborted")
}

func TestChunkRoutes(t *testing.T) {
	f := newFixture(t)
	c := placed()
	c.WorkspaceMaxBytes = 1 << 20
	tok := f.token(t, c)
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:chunks-missing?path=app", tok,
		strings.NewReader(`{"hashes":["a","b"],"sources":["big.bin"]}`))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"missing":["b"]}` {
		t.Fatalf("missing = %d %s", rec.Code, rec.Body)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:chunks-put?path=app", tok, strings.NewReader("tar"))
	if rec.Code != http.StatusOK {
		t.Fatalf("put = %d %s", rec.Code, rec.Body)
	}
	if req := f.vmmd.requests()[1]; req.Op != sandboxproto.OpChunksPut || req.MaxBytes != 1<<20 {
		t.Fatalf("put request = %+v", req)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:chunks-put?path=full", tok, strings.NewReader("tar"))
	if rec.Code != http.StatusConflict || problemCode(t, rec) != api.CodeSandboxSyncMissingChunks {
		t.Fatalf("missing chunks = %d %s", rec.Code, rec.Body)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:chunks-get?path=app", tok, strings.NewReader("h1\n"))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/gzip" || rec.Body.String() != "chunks-of:h1\n" {
		t.Fatalf("get = %d %q", rec.Code, rec.Body)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:fetch?path=app&chunked=true", tok, strings.NewReader("a\n"))
	if req := f.vmmd.requests()[len(f.vmmd.requests())-1]; rec.Code != http.StatusOK || !req.Chunked {
		t.Fatalf("chunked fetch = %d, request %+v", rec.Code, req)
	}
}

// isAbort reports whether a recovered value is http.ErrAbortHandler.
func isAbort(r any) bool {
	err, ok := r.(error)
	return ok && errors.Is(err, http.ErrAbortHandler)
}
