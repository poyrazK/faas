package sandboxdata_test

// adr: 20261027090013 — Workspace change tracking through the session gateway.

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const trackingID = "068727d5-76ba-4e96-a14a-748b9dc4e97a"

func trackingGuest(req sandboxproto.Request) (any, error) {
	if b := req.Baseline; b != nil {
		switch b.Path {
		case "old":
			return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"}
		case "oversize":
			return strings.Repeat("a", api.SandboxWorkspaceMaxResponseBytes), nil
		case "invalid":
			return api.SandboxWorkspaceBaseline{Path: "."}, nil
		}
		return api.SandboxWorkspaceBaseline{BaselineID: trackingID, Path: b.Path, Files: 2, Bytes: 12, RetainedFiles: 1, RetainedBytes: 4}, nil
	}
	d := req.Diff
	if d.BaselineID != trackingID {
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "no baseline"}
	}
	out := api.SandboxWorkspaceDiff{BaselineID: d.BaselineID, Added: []string{}, Deleted: []string{}, Modified: []string{"src/main.go"}, TotalChanges: 1}
	if d.IncludePatches {
		out.Details = []api.SandboxWorkspaceChange{{Path: "src/main.go", Before: &api.SandboxWorkspaceFile{Bytes: 4, SHA256: strings.Repeat("a", 64)}, After: &api.SandboxWorkspaceFile{Bytes: 4, SHA256: strings.Repeat("b", 64)}, Patch: "-old\n+new\n"}}
	}
	return out, nil
}

func TestSandboxWorkspaceTrackingClient(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	client := api.NewClient(srv.URL, "account-token")
	token := f.token(t, placed())
	create := func(path string) (api.SandboxWorkspaceBaseline, error) {
		return client.CreateSandboxWorkspaceBaseline(t.Context(), "sbx-1", token, api.SandboxWorkspaceBaselineRequest{Path: path, ExcludeDirs: []string{"vendor"}, RetainText: true})
	}
	base, err := create("src")
	if err != nil || base.BaselineID != trackingID || base.RetainedFiles != 1 {
		t.Fatalf("baseline %+v: %v", base, err)
	}
	d := api.SandboxWorkspaceDiffRequest{BaselineID: base.BaselineID, IncludePatches: true, Limit: 1}
	diff := func() (api.SandboxWorkspaceDiff, error) {
		return client.DiffSandboxWorkspace(t.Context(), "sbx-1", token, d)
	}
	page, err := diff()
	if err != nil || page.TotalChanges != 1 || len(page.Details) != 1 || page.Details[0].Patch != "-old\n+new\n" {
		t.Fatalf("page %+v: %v", page, err)
	}
	d.After = "src/main.go"
	if _, err := diff(); err == nil {
		t.Fatal("accepted repeated cursor entry")
	}
	d.After = ""
	d.BaselineID = "168727d5-76ba-4e96-a14a-748b9dc4e97a"
	var apiErr *api.APIError
	if _, err := diff(); !errors.As(err, &apiErr) || apiErr.Problem.Status != 404 || apiErr.Problem.Code != api.CodeSandboxEntryNotFound {
		t.Fatalf("missing baseline: %v", err)
	}
	d.BaselineID = ""
	if _, err := diff(); err == nil {
		t.Fatal("accepted empty id")
	}
	if _, err := create("invalid"); err == nil {
		t.Fatal("accepted invalid receipt")
	}
	calls := f.vmmd.requests()
	if len(calls) != 5 || calls[0].WorkspaceSession != "sbx-1" || calls[1].WorkspaceSession != "sbx-1" || calls[0].Baseline.ExcludeDirs[0] != "vendor" || !calls[1].Diff.IncludePatches {
		t.Fatalf("guest requests %+v", calls)
	}
}

func TestSandboxWorkspaceTrackingRoutes(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const base = "/v1/sandboxes/sbx-1/workspace:baseline"
	const diff = "/v1/sandboxes/sbx-1/workspace:diff"
	for route, bodies := range map[string][]string{
		base:             {"null", `{"workspace_session":"sbx-2"}`, `{"exclude_dirs":["../a"]}`, `{"path":"` + "\xff" + `"}`, `{}{}`},
		base + "?path=a": {"{}"},
		diff:             {"{}", `{"baseline_id":"wrong"}`, `{"baseline_id":"` + trackingID + `","path":"other"}`},
	} {
		for _, body := range bodies {
			if r := f.do(t, http.MethodPost, route, token, strings.NewReader(body)); r.Code != 400 {
				t.Errorf("%s %q: %d %s", route, body, r.Code, r.Body)
			}
		}
	}
	for _, route := range []string{base, diff, strings.Replace(base, "sbx-1", "sbx-2", 1)} {
		auth := ""
		if strings.Contains(route, "sbx-2") {
			auth = token
		}
		if r := f.do(t, http.MethodPost, route, auth, strings.NewReader("{}")); r.Code != 404 {
			t.Errorf("auth %s: %d", route, r.Code)
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid request reached guest")
	}
	for path, want := range map[string]int{"old": 422, "oversize": 502, "src": 200} {
		r := f.do(t, http.MethodPost, base, token, strings.NewReader(`{"path":"`+path+`"}`))
		if r.Code != want || r.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("baseline %s: %d %s", path, r.Code, r.Body)
		}
	}
}
