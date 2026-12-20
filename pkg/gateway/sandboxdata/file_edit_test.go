package sandboxdata_test

// adr: 20261027090013 — Atomic file edits through the session gateway.

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func editGuest(req api.SandboxFileEditRequest) (any, error) {
	switch req.Path {
	case "old":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"}
	case "stale":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeFileConflict, Message: "file changed"}
	case "broken":
		return map[string]bool{"applied": true}, nil
	}
	return api.SandboxFileEditResult{Path: req.Path, Matches: 2, Applied: !req.DryRun,
		BeforeBytes: 20, AfterBytes: 14, BeforeSHA256: strings.Repeat("a", 64), AfterSHA256: strings.Repeat("b", 64)}, nil
}

func TestSandboxEditClient(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	c := api.NewClient(srv.URL, "account-token")
	token := f.token(t, placed())
	empty := ""
	req := api.SandboxFileEditRequest{Path: "file", OldText: "abc", NewText: &empty, ExpectedMatches: 2, DryRun: true}
	run := func() (api.SandboxFileEditResult, error) {
		return c.EditSandboxFile(t.Context(), "sbx-1", token, req)
	}
	preview, err := run()
	if err != nil || preview.Applied || preview.AfterBytes != 14 {
		t.Fatalf("preview %+v: %v", preview, err)
	}
	req.DryRun, req.ExpectedSHA256 = false, preview.BeforeSHA256
	got, err := run()
	if err != nil || !got.Applied || got.AfterSHA256 != preview.AfterSHA256 {
		t.Fatalf("apply %+v: %v", got, err)
	}
	req.Path = "stale"
	var apiErr *api.APIError
	if _, err := run(); !errors.As(err, &apiErr) || apiErr.Problem.Status != 409 || apiErr.Problem.Code != api.CodeSandboxFileConflict {
		t.Fatalf("conflict: %v", err)
	}
	req.Path = "broken"
	if _, err := run(); err == nil {
		t.Fatal("accepted a malformed guest receipt")
	}
	req.NewText = nil
	if _, err := run(); err == nil {
		t.Fatal("accepted an implicit deletion")
	}
	calls := f.vmmd.requests()
	if len(calls) != 4 || calls[0].Op != sandboxproto.OpFileEdit || !calls[0].Edit.DryRun ||
		calls[1].Edit.ExpectedSHA256 != preview.BeforeSHA256 || calls[1].Edit.ExpectedMatches != 2 || *calls[1].Edit.NewText != "" {
		t.Fatalf("guest requests %+v", calls)
	}
}

func TestSandboxEditRoute(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/files:edit"
	const valid = `{"path":"old","old_text":"left","new_text":"right"}`
	for _, body := range []string{`{}`, `{"path":"x","old_text":"a"}`, `{"path":"x","old_text":"a","new_text":null}`,
		`{"path":"x","old_text":"a","new_text":"b","replace_all":true}`, `{"path":"x","old_text":"a","new_text":"b","expected_sha256":"bad"}`,
		`{"path":"x","old_text":"a","new_text":"` + "\xff" + `"}`, valid + valid} {
		if got := f.do(t, http.MethodPost, route, token, strings.NewReader(body)); got.Code != 400 {
			t.Errorf("bad edit returned %d %s", got.Code, got.Body)
		}
	}
	if got := f.do(t, http.MethodPost, route+"?dry_run=true", token, strings.NewReader(valid)); got.Code != 400 {
		t.Errorf("query returned %d", got.Code)
	}
	if got := f.do(t, http.MethodPost, route, "", strings.NewReader(valid)); got.Code != 404 {
		t.Errorf("missing token returned %d", got.Code)
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid requests reached the guest")
	}
	got := f.do(t, http.MethodPost, route, token, strings.NewReader(valid))
	if got.Code != 422 || !strings.Contains(got.Body.String(), api.CodeSandboxUnsupported) || len(f.vmmd.requests()) != 1 {
		t.Fatalf("older guest returned %d %s", got.Code, got.Body)
	}
}
