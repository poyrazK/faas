package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func releaseDiffFixture(app, to, from string) api.ReleaseDiff {
	return api.ReleaseDiff{App: app, To: api.ReleaseDiffSide{DeploymentID: to, Reason: "private-reason"},
		From: &api.ReleaseDiffSide{DeploymentID: from}, Summary: "private-native-summary",
		Config: api.ReleaseDiffConfig{Known: true, Variables: []api.ReleaseDiffKey{{Key: "DB_POOL_SIZE", Change: "changed"}}},
		Dependencies: api.ReleaseDiffDependencies{Known: true,
			Changed: []api.ReleaseDiffPackage{{Name: "pkg:npm/pg", From: "8.10.0", To: "8.11.0"},
				{Name: "pkg:npm/redis", From: "4.6.0", To: "4.7.0"}}},
		Runtime: []api.ReleaseDiffField{{Field: "runtime_base", From: "node22", To: "node24"},
			{Field: "entrypoint", To: "private-argv"}},
		Database: api.ReleaseDiffDatabase{Changed: true, ToReleaseCommand: "private-release-command"}}
}

func TestGetReleaseDiffRejectsUnverifiedPairs(t *testing.T) {
	for _, tc := range []struct {
		name           string
		fromApp, scope string
		responseFrom   string
		wantReads      int32
		code           string
	}{
		{name: "other app", fromApp: "other-app", scope: "default", code: "invalid_argument"},
		{name: "other environment", fromApp: "app-one", scope: "staging", code: "invalid_argument"},
		{name: "wrong response pair", fromApp: "app-one", scope: "default", responseFrom: "latest", wantReads: 1, code: "invalid_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected method %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/checkout":
					_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "checkout"})
				case "/v1/deployments/current-release":
					_ = enc.Encode(api.DeploymentResponse{ID: "current-release", AppID: "app-one", Scope: "default"})
				case "/v1/deployments/baseline-release":
					_ = enc.Encode(api.DeploymentResponse{ID: "baseline-release", AppID: tc.fromApp, Scope: tc.scope})
				case "/v1/deployments/current-release/diff":
					reads.Add(1)
					if r.URL.Query().Get("against") != "baseline-release" {
						t.Errorf("unexpected release diff target %s", r.URL)
					}
					_ = enc.Encode(releaseDiffFixture("checkout", "current-release", tc.responseFrom))
				default:
					t.Errorf("unexpected read %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer backend.Close()
			cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
			view := callTool(t, ctx, cs, releaseDiffTool, releaseDiffArgs{App: "checkout", DeploymentID: "current-release", Against: "baseline-release"}, true)
			if got := string(view["code"]); got != `"`+tc.code+`"` || reads.Load() != tc.wantReads {
				t.Fatalf("unexpected rejection or request count: %s, reads=%d", view, reads.Load())
			}
		})
	}
}
