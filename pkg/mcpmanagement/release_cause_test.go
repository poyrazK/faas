package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestReleaseCauseTools(t *testing.T) {
	sha, asked := strings.Repeat("a", 40), ""
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop":
			_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "shop"})
		case "GET /v1/deployments/r2":
			_ = enc.Encode(api.DeploymentResponse{ID: "r2", AppID: "app-one", Scope: "default"})
		case "GET /v1/deployments/foreign":
			_ = enc.Encode(api.DeploymentResponse{ID: "foreign", AppID: "app-two", Scope: "default"})
		case "GET /v1/deployments/r2/release-cause":
			_ = enc.Encode(api.ReleaseCause{App: "shop", DeploymentID: "r2", Status: api.ReleaseCauseLikely, Summary: "Likely #12", RolledBack: true, Failures: []api.ReleaseCauseFailure{},
				Suspects: []api.ReleaseCauseSuspect{{CommitSHA: sha, PullRequest: 12, Title: "Add gift cards", URL: "https://github.com/acme/shop/pull/12", Confidence: "high", Evidence: []api.ReleaseCauseEvidence{}}}})
		case "POST /v1/deployments/r2/release-cause/revert":
			var req api.OpenReleaseRevertRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			asked = req.CommitSHA
			_ = enc.Encode(api.ReleaseRevert{CommitSHA: req.CommitSHA, PullRequest: 13, URL: "https://github.com/acme/shop/pull/13", Branch: "b", BaseBranch: "main"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Toolsets: []string{ToolsetRelease}, AllowWrites: true, AllowedApps: map[string]string{"shop": "app-one"}}
	cs, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	got := callTool(t, ctx, cs, releaseCauseTool, releaseCauseArgs{App: "shop", DeploymentID: "r2"}, false)
	if !strings.Contains(string(got["suspects"]), "Add gift cards") || !strings.Contains(string(got["open_revert"]), openReleaseRevertTool) {
		t.Errorf("cause = %s, next = %s", got["suspects"], got["open_revert"])
	}
	if asked != "" {
		t.Fatal("reading the cause opened a revert")
	}
	callTool(t, ctx, cs, openReleaseRevertTool, openReleaseRevertArgs{App: "shop", DeploymentID: "r2", CommitSHA: sha}, false)
	if asked != sha {
		t.Errorf("reverted %q", asked)
	}
	for _, tc := range []struct {
		tool string
		args any
		code string
	}{
		{releaseCauseTool, releaseCauseArgs{App: "shop", DeploymentID: "foreign"}, "app_access_denied"},
		{openReleaseRevertTool, openReleaseRevertArgs{App: "shop", DeploymentID: "foreign", CommitSHA: sha}, "app_access_denied"},
		{openReleaseRevertTool, openReleaseRevertArgs{App: "shop", DeploymentID: "r2", CommitSHA: "main"}, "invalid_argument"},
	} {
		if view := callTool(t, ctx, cs, tc.tool, tc.args, true); string(view["code"]) != `"`+tc.code+`"` {
			t.Errorf("%s %+v: code %s", tc.tool, tc.args, view["code"])
		}
	}
	opts.AllowWrites = false
	cs, ctx = connectSelectedTestServer(t, backend, opts, "2026-07-28")
	if got := callTool(t, ctx, cs, releaseCauseTool, releaseCauseArgs{App: "shop", DeploymentID: "r2"}, false); got["open_revert"] != nil {
		t.Errorf("a read-only connection is told to revert: %s", got["open_revert"])
	}
}
