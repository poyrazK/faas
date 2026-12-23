package sandboxdata_test

// adr: 20261027090013 — Workspace searches through the session gateway.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func searchGuest(req api.SandboxFileSearchRequest) (any, error) {
	switch req.Path {
	case "old":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"}
	case "missing":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "missing directory"}
	case "oversize":
		return strings.Repeat("x", api.SandboxFileSearchMaxResponseBytes), nil
	case "too-many":
		return api.SandboxFileSearchResult{Items: []api.SandboxFileMatch{{Path: "one"}, {Path: "two"}}}, nil
	}
	offset := int64(12)
	return api.SandboxFileSearchResult{
		Items:          []api.SandboxFileMatch{{Path: "src/a.go", Line: 2, Offset: &offset, Preview: "func Start() {"}},
		EntriesScanned: 3, BytesScanned: 71, Truncated: true, Reason: "limit",
	}, nil
}

func TestSandboxFileSearchClient(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	c := api.NewClient(srv.URL, "not-the-session-token")
	token := f.token(t, placed())
	req := api.SandboxFileSearchRequest{Path: "src", NameGlob: "*.go", Text: "start(", IgnoreCase: true, MaxDepth: 2, Limit: 1}
	got, err := c.SearchSandboxFiles(t.Context(), "sbx-1", token, req)
	if err != nil || len(got.Items) != 1 || got.Items[0].Path != "src/a.go" || got.Items[0].Line != 2 ||
		got.Items[0].Offset == nil || *got.Items[0].Offset != 12 || !got.Truncated || got.Reason != "limit" {
		t.Fatalf("file search %+v: %v", got, err)
	}
	if _, err := c.SearchSandboxFiles(t.Context(), "sbx-1", token, api.SandboxFileSearchRequest{}); err == nil {
		t.Fatal("accepted empty search")
	}
	calls := f.vmmd.requests()
	if len(calls) != 1 || calls[0].Op != sandboxproto.OpFileSearch || calls[0].Search == nil || *calls[0].Search != req {
		t.Fatalf("unexpected guest requests %+v", calls)
	}
	req.Path = "too-many"
	if _, err := c.SearchSandboxFiles(t.Context(), "sbx-1", token, req); err == nil {
		t.Fatal("client accepted more results than requested")
	}
}

func TestSandboxFileSearchRoute(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/files:search"
	for _, body := range []string{`{}`, `{"text":"x","limit":-1}`, `{"name_glob":"dir/*"}`, `{"name_glob":"["}`,
		`{"text":"x","max_depth":17}`, `{"text":"x","command":"ls"}`, `{"name_glob":"*","ignore_case":true}`} {
		if got := f.do(t, http.MethodPost, route, token, strings.NewReader(body)); got.Code != 400 {
			t.Errorf("%q returned %d %s", body, got.Code, got.Body)
		}
	}
	if rec := f.do(t, http.MethodPost, route+"?text=query", token, strings.NewReader(`{"text":"x"}`)); rec.Code != 400 {
		t.Errorf("accepted parameters in query: %d", rec.Code)
	}
	if rec := f.do(t, http.MethodPost, route, "", strings.NewReader(`{"text":"x"}`)); rec.Code != 404 {
		t.Errorf("missing token: %d", rec.Code)
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid search reached the guest")
	}
	for path, want := range map[string]int{"old": 422, "missing": 404, "oversize": 502, "src": 200} {
		rec := f.do(t, http.MethodPost, route, token, strings.NewReader(`{"path":"`+path+`","text":"Start"}`))
		if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("search %s returned %d, want %d", path, rec.Code, want)
		}
	}
	if len(f.vmmd.requests()) != 4 {
		t.Fatal("unexpected extra guest calls")
	}
}
