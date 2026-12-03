package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCoreMCPFailedDeploymentBuildLogHandoff(t *testing.T) {
	var logReads atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/deployments/candidate":
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{
				ID: "candidate", AppID: "app-one", Status: "failed", ErrorWhy: "Dependency install failed.",
				FailureEvidence: &api.DeploymentFailureEvidence{
					Stage: "dependency_restore",
					ServingReleases: &[]api.DeploymentServingRelease{
						{DeploymentID: "stable", Revision: 7, TrafficPercent: 100},
					},
				},
			})
		case "/v1/deployments/candidate/logs":
			logReads.Add(1)
			if q := r.URL.Query(); q.Get("follow") != "0" || q.Get("limit") != "20" {
				t.Errorf("unexpected build log query: %s", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event: log\ndata: {\"seq\":1,\"stream\":\"stderr\",\"line\":%q}\n\nevent: end\ndata: {}\n\n", "compiler evidence "+testToken)
		default:
			t.Errorf("unexpected evidence source: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	cs, ctx := connectSelectedTestServer(t, backend, Options{
		APIBase: backend.URL, Token: testToken, Timeout: 3 * time.Second, Toolsets: []string{ToolsetCore},
	}, "2025-11-25")
	view := callTool(t, ctx, cs, "gregale_get_deployment", map[string]any{"deployment_id": "candidate"}, false)
	if logReads.Load() != 0 {
		t.Fatal("ordinary inspection read build logs")
	}
	var next Recovery
	if err := json.Unmarshal(view["next"], &next); err != nil || next.Tool != "gregale_get_deployment" || next.Arguments["deployment_id"] != "candidate" {
		t.Fatalf("next = %s, decode error = %v", view["next"], err)
	}
	result := callTool(t, ctx, cs, next.Tool, next.Arguments, false)
	var evidence api.DeploymentFailureEvidence
	var logs logSnapshot
	if err := json.Unmarshal(result["failure_evidence"], &evidence); err != nil || evidence.Stage != "dependency_restore" || evidence.ServingReleases == nil ||
		len(*evidence.ServingReleases) != 1 || (*evidence.ServingReleases)[0].DeploymentID != "stable" {
		t.Fatalf("failure_evidence = %s, decode error = %v", result["failure_evidence"], err)
	}
	if err := json.Unmarshal(result["build_logs"], &logs); err != nil || len(logs.Items) != 1 || logs.Source != "build" ||
		string(result["build_logs_status"]) != `"available"` || string(result["error_why"]) != `"Dependency install failed."` || logReads.Load() != 1 {
		t.Fatalf("one-call diagnostic = %v, build log reads = %d, decode error = %v", result, logReads.Load(), err)
	}
}
