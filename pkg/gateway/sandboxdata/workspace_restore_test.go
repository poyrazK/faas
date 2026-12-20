package sandboxdata_test

// adr: 20261027090013 — Restoring a workspace file through the session gateway.

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func restoreGuest(req api.SandboxWorkspaceRestoreRequest) (any, error) {
	switch req.Path {
	case "old":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"}
	case "missing":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "baseline not found"}
	case "stale":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeFileConflict, Message: "file changed"}
	case "oversize":
		return strings.Repeat("!", api.SandboxWorkspaceMaxResponseBytes), nil
	}
	out := api.SandboxWorkspaceRestoreResult{BaselineID: req.BaselineID, Applied: !req.DryRun, Action: api.SandboxRestoreReplace}
	out.Path = req.Path
	out.After = &api.SandboxWorkspaceFile{Bytes: 4, SHA256: strings.Repeat("a", 64), Mode: 0o600}
	if req.ExpectedMissing {
		out.Action = api.SandboxRestoreRecreate
	} else {
		out.Before = &api.SandboxWorkspaceFile{Bytes: 4, SHA256: strings.Repeat("b", 64), Mode: 0o600}
	}
	if req.DryRun {
		out.Patch = "-new\n+old\n"
	}
	switch req.Path {
	case "wrong-path":
		out.Path = "other"
	case "wrong-mode":
		out.Before.Mode = 0o755
	case "wrong-result":
		out.Applied = !out.Applied
	case "bad-hash":
		out.After.SHA256 = "bad"
	case "wrong-id":
		out.BaselineID = "other"
	}
	return out, nil
}

func TestSandboxWorkspaceRestoreClient(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	c := api.NewClient(srv.URL, "account-token")
	token := f.token(t, placed())
	req := api.SandboxWorkspaceRestoreRequest{BaselineID: trackingID, Path: "src/app", DryRun: true}
	run := func() (api.SandboxWorkspaceRestoreResult, error) {
		return c.RestoreSandboxWorkspaceFile(t.Context(), "sbx-1", token, req)
	}
	preview, err := run()
	if err != nil || preview.Applied || preview.Patch != "-new\n+old\n" || preview.Before == nil {
		t.Fatalf("preview %+v: %v", preview, err)
	}
	req.DryRun = false
	if _, err := run(); err == nil || len(f.vmmd.requests()) != 1 {
		t.Fatal("unguarded restore reached the guest")
	}
	req.ExpectedSHA256, req.ExpectedMode = preview.Before.SHA256, &preview.Before.Mode
	got, err := run()
	if err != nil || !got.Applied || got.Patch != "" || got.After.SHA256 != preview.After.SHA256 {
		t.Fatalf("restore %+v: %v", got, err)
	}
	for _, name := range []string{"wrong-path", "wrong-mode", "wrong-result", "bad-hash", "wrong-id"} {
		req.Path = name
		if _, err := run(); err == nil {
			t.Errorf("accepted inconsistent receipt for %s", name)
		}
	}
	req.Path = "stale"
	var apiErr *api.APIError
	if _, err := run(); !errors.As(err, &apiErr) || apiErr.Problem.Status != 409 || apiErr.Problem.Code != api.CodeSandboxFileConflict {
		t.Fatalf("conflict %v", err)
	}
	req.Path, req.ExpectedSHA256, req.ExpectedMode, req.ExpectedMissing = "gone", "", nil, true
	got, err = run()
	if err != nil || got.Before != nil || got.Action != api.SandboxRestoreRecreate || !got.Applied {
		t.Fatalf("recreate %+v: %v", got, err)
	}
	calls := f.vmmd.requests()
	if len(calls) != 9 || calls[0].WorkspaceSession != "sbx-1" || !calls[0].Restore.DryRun || calls[1].Restore.ExpectedSHA256 != preview.Before.SHA256 || !calls[8].Restore.ExpectedMissing {
		t.Fatalf("unexpected guest calls %+v", calls)
	}
}

func TestSandboxWorkspaceRestoreRoute(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/workspace:restore"
	const prefix = `{"baseline_id":"` + trackingID + `","path":"file"`
	const valid = prefix + `,"dry_run":true}`
	for _, body := range []string{"null", "{}", prefix + "}", prefix + `,"dry_run":true,"workspace_session":"sbx-other"}`, prefix + `,"expected_missing":true,"expected_sha256":"` + strings.Repeat("b", 64) + `"}`, prefix + `,"expected_missing":true,"delete":true}`, strings.Replace(valid, "file", "../x", 1), valid + valid} {
		if r := f.do(t, http.MethodPost, route, token, strings.NewReader(body)); r.Code != 400 {
			t.Errorf("%q: %d %s", body, r.Code, r.Body)
		}
	}
	if r := f.do(t, http.MethodPost, route+"?path=file", token, strings.NewReader(valid)); r.Code != 400 {
		t.Errorf("unexpected query status %d", r.Code)
	}
	if r := f.do(t, http.MethodPost, route, "", strings.NewReader(valid)); r.Code != 404 {
		t.Errorf("missing token %d", r.Code)
	}
	if r := f.do(t, http.MethodPost, strings.Replace(route, "sbx-1", "sbx-2", 1), token, strings.NewReader(valid)); r.Code != 404 {
		t.Errorf("wrong session %d", r.Code)
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid restore reached guest")
	}
	for name, want := range map[string]int{"old": 422, "stale": 409, "missing": 404, "oversize": 502, "file": 200} {
		r := f.do(t, http.MethodPost, route, token, strings.NewReader(strings.Replace(valid, "file", name, 1)))
		if r.Code != want || r.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%q: %d %s", name, r.Code, r.Body)
		}
	}
	if len(f.vmmd.requests()) != 5 {
		t.Fatal("unexpected retry or fallback")
	}
}
