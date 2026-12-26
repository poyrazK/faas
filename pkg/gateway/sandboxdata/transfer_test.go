package sandboxdata_test

// adr: 20261218140941 amendment 20 — files:transfer brings one session's
// changes into another through the gateway's own routes.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/sandboxtransfer"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// treeGuest answers the file ops a transfer uses from a directory.
func treeGuest(dir string) func(context.Context, sandboxproto.Request, *sandboxproto.Call) (any, error) {
	return func(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		defer func() { _ = root.Close() }()
		name := strings.TrimPrefix(req.Path, "/workspace/")
		if _, err := root.Stat(name); errors.Is(err, fs.ErrNotExist) && req.Op != sandboxproto.OpFileWrite && req.Op != sandboxproto.OpFileApply {
			return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "no such path"}
		}
		var in bytes.Buffer
		switch req.Op {
		case sandboxproto.OpFileManifest:
			m, err := wsync.NewMatcher(req.Ignore)
			if err != nil {
				return nil, err
			}
			res, err := wsync.Scan(ctx, root, name, wsync.ScanOptions{Matcher: m, Dirs: req.Dirs})
			for _, e := range res.Entries {
				_ = json.NewEncoder(call.Data()).Encode(api.SandboxManifestLine{Path: e.Path, Type: e.Type, Mode: e.Mode, Size: e.Size, Hash: e.Hash})
			}
			return sandboxproto.ManifestResult{Entries: len(res.Entries), Dirs: req.Dirs}, err
		case sandboxproto.OpFileFetch:
			if _, err := call.ReadUpload(&in, 1<<20); err != nil {
				return nil, err
			}
			return sandboxproto.FetchResult{}, wsync.WriteFetchStream(call.Data(), root, name, strings.Fields(in.String()), wsync.FetchOptions{MaxBytes: 1 << 20})
		case sandboxproto.OpFileApply:
			if _, err := call.ReadUpload(&in, 1<<20); err != nil {
				return nil, err
			}
			return wsync.Apply(ctx, root, name, &in, wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + uuid.NewString(), MaxEntries: 100, MaxBytes: 1 << 20})
		case sandboxproto.OpFileWrite:
			n, err := call.ReadUpload(&in, 1<<20)
			if err == nil {
				err = root.MkdirAll(path.Dir(name), 0o755)
			}
			if err == nil {
				err = root.WriteFile(name, in.Bytes(), 0o644)
			}
			return sandboxproto.TransferResult{Bytes: n}, err
		case sandboxproto.OpFileRead:
			data, err := root.ReadFile(name)
			_, _ = call.Data().Write(data)
			return sandboxproto.TransferResult{Bytes: int64(len(data))}, err
		}
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "unexpected " + req.Op}
	}
}

func TestFileTransfer(t *testing.T) {
	f := newFixture(t)
	from, to := t.TempDir(), t.TempDir()
	f.vmmd.trees = map[string]string{"sbx-from": from, "sbx-to": to}
	put := func(dir, name, text string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	claims := func(id string) sandboxtoken.Claims {
		c := placed()
		c.SandboxID, c.InstanceID, c.WorkspaceMaxBytes = id, "vm-"+id, 1<<20
		return c
	}
	other := claims("sbx-from")
	other.AccountID = "acct-2"
	call := func(body api.SandboxTransferRequest) (int, sandboxtransfer.Result, string) {
		t.Helper()
		if body.From.SandboxID == "" {
			body.From.SandboxID = "sbx-from"
		}
		if body.From.Token == "" {
			body.From.Token = f.token(t, claims("sbx-from"))
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-to/files:transfer", f.token(t, claims("sbx-to")), bytes.NewReader(raw))
		var res sandboxtransfer.Result
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res, rec.Body.String()
	}
	text := func(dir, name string) string {
		data, _ := os.ReadFile(filepath.Join(dir, name))
		return string(data)
	}
	in := api.SandboxTransferSource{Path: "/workspace/app"}

	put(from, "app/a.txt", "one\n")
	put(from, "app/b.txt", "one\n")
	if code, res, body := call(api.SandboxTransferRequest{From: in, DryRun: true}); code != http.StatusOK || res.Applied || len(res.Changes) != 2 || text(to, "app/a.txt") != "" {
		t.Fatalf("dry run: %d %s", code, body)
	}
	if code, res, body := call(api.SandboxTransferRequest{From: in}); code != http.StatusOK || !res.Applied || res.Written != 2 || res.Note != "" || text(to, "app/a.txt") != "one\n" {
		t.Fatalf("%d %s", code, body)
	}
	put(from, "app/a.txt", "theirs\n")
	put(from, "app/b.txt", "theirs\n")
	put(to, "app/a.txt", "ours\n")
	if code, res, body := call(api.SandboxTransferRequest{From: in, NoMerge: true}); code != http.StatusOK || res.Applied || len(res.Conflicts) != 1 || text(to, "app/b.txt") != "one\n" {
		t.Fatalf("a conflict: %d %s", code, body)
	}
	if code, res, body := call(api.SandboxTransferRequest{From: in, OnConflict: "to", Only: []api.SandboxTransferPath{{Path: "b.txt"}}}); code != http.StatusOK || !res.Applied || len(res.LeftOut) != 1 || text(to, "app/b.txt") != "theirs\n" || text(to, "app/a.txt") != "ours\n" {
		t.Fatalf("only: %d %s", code, body)
	}

	// Nothing says which sessions exist to a caller without their tokens.
	for name, src := range map[string]api.SandboxTransferSource{
		"another account": {Token: f.token(t, other)}, "a forged token": {Token: "x"}, "another session's token": {SandboxID: "sbx-1"},
	} {
		if code, _, body := call(api.SandboxTransferRequest{From: src}); code != http.StatusNotFound {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	for name, bad := range map[string]api.SandboxTransferRequest{
		"outside": {From: api.SandboxTransferSource{Path: "/etc"}}, "policy": {From: in, OnConflict: "local"},
		"only": {From: in, Only: []api.SandboxTransferPath{{Path: "../x"}}}, "itself": {From: api.SandboxTransferSource{SandboxID: "sbx-to", Token: f.token(t, claims("sbx-to"))}},
	} {
		if code, _, body := call(bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	delete(f.vmmd.trees, "sbx-from")
	if code, _, body := call(api.SandboxTransferRequest{From: in}); code != http.StatusNotFound || !strings.Contains(body, api.CodeSandboxNotFound) {
		t.Errorf("an ended source: %d %s", code, body)
	}
}
