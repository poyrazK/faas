package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPreviewTesterTools(t *testing.T) {
	started := 0
	test := api.PreviewTest{ID: "t1", App: "shop", PullRequest: 42, State: api.PreviewTestProblems, Tasks: []string{}, Report: api.PreviewTestReport{Summary: "Checkout fails.",
		Problems: []api.PreviewTestProblem{{Title: "No order", Severity: "high", Picture: 9}}}}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop":
			_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "shop"})
		case "POST /v1/apps/shop/preview-tests":
			started++
			_ = enc.Encode(test)
		case "GET /v1/apps/shop/preview-tests/t1":
			_ = enc.Encode(test)
		case "GET /v1/apps/shop/preview-tests":
			list := api.PreviewTestList{Tests: []api.PreviewTest{}}
			if r.URL.Query().Get("pull_request") == "42" {
				list.Tests = append(list.Tests, test)
			}
			_ = enc.Encode(list)
		case "GET /v1/apps/shop/preview-tests/t1/pictures/9":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("jpeg"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Toolsets: []string{ToolsetRelease}, AllowWrites: true, AllowedApps: map[string]string{"shop": "app-one"}}
	cs, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	callTool(t, ctx, cs, startPreviewTestTool, startPreviewTestArgs{App: "shop", PullRequest: 42}, false)
	if started != 1 {
		t.Fatalf("started %d tests", started)
	}
	for _, args := range []getPreviewTestArgs{{App: "shop", TestID: "t1"}, {App: "shop", PullRequest: 42}} {
		if got := callTool(t, ctx, cs, getPreviewTestTool, args, false); !strings.Contains(string(got["report"]), "No order") {
			t.Errorf("%+v: report = %s", args, got["report"])
		}
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: getPreviewTestTool, Arguments: getPreviewTestArgs{App: "shop", TestID: "t1", Picture: 9}})
	if err != nil || res.IsError {
		t.Fatalf("with a picture: %+v, %v", res, err)
	}
	if image, ok := res.Content[len(res.Content)-1].(*mcp.ImageContent); !ok || string(image.Data) != "jpeg" {
		t.Errorf("the screenshot is missing: %+v", res.Content)
	}
	for _, tc := range []struct {
		tool, code string
		args       any
	}{
		{getPreviewTestTool, "invalid_argument", getPreviewTestArgs{App: "shop"}},
		{getPreviewTestTool, "invalid_argument", getPreviewTestArgs{App: "shop", TestID: "t1", PullRequest: 42}},
		{getPreviewTestTool, "not_found", getPreviewTestArgs{App: "shop", PullRequest: 7}},
		{startPreviewTestTool, "invalid_argument", startPreviewTestArgs{App: "shop"}},
	} {
		if view := callTool(t, ctx, cs, tc.tool, tc.args, true); string(view["code"]) != `"`+tc.code+`"` {
			t.Errorf("%s %+v: code %s", tc.tool, tc.args, view["code"])
		}
	}
}
