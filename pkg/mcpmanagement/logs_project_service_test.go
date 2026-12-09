package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func projectServiceLogFixture(t *testing.T, stale bool) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var logReads, deploymentReads atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/projects/shop":
			workloads := []api.ProjectWorkloadResponse{
				{Slug: "web-store", WorkloadName: "web", Status: "active"},
				{Slug: "billing-app", WorkloadName: "billing_api", Status: "active"},
				{Slug: "deleted-app", WorkloadName: "deleted", Status: "deleted"},
			}
			if stale {
				workloads = append([]api.ProjectWorkloadResponse{{Slug: "old-billing", WorkloadName: "billing-api", Status: "active"}}, workloads...)
			}
			_ = json.NewEncoder(w).Encode(api.ProjectResponse{
				ProjectSummaryResponse: api.ProjectSummaryResponse{ID: "p1", Slug: "shop"},
				Workloads:              workloads,
			})
		case "/v1/apps/web-store":
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "a1", Slug: "web-store", ProjectID: "p1"})
		case "/v1/apps/billing-app":
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "a2", Slug: "billing-app", ProjectID: "p1"})
		case "/v1/deployments/web-release", "/v1/deployments/billing-release":
			deploymentReads.Add(1)
			id, app := "web-release", "a1"
			if r.URL.Path == "/v1/deployments/billing-release" {
				id, app = "billing-release", "a2"
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: id, AppID: app})
		case "/v1/apps/web-store/logs", "/v1/apps/billing-app/logs":
			logReads.Add(1)
			line := "web marker"
			if r.URL.Path == "/v1/apps/billing-app/logs" {
				line = "billing marker"
			}
			event, _ := json.Marshal(api.LogEvent{Seq: 1, Line: line})
			_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\nevent: end\ndata: {}\n\n", event)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	return backend, &logReads, &deploymentReads
}

func TestComposeServiceLogsDiscoverAndSelect(t *testing.T) {
	backend, reads, _ := projectServiceLogFixture(t, false)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{
		APIBase: backend.URL, Token: testToken, Timeout: 4 * time.Second, MaxListedTools: 128, Toolsets: []string{ToolsetCore},
	}, "")
	catalog, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(toolNamesOf(catalog.Tools), listProjectServicesTool) {
		t.Fatal("service discovery is not listed in the default bounded Core catalog")
	}
	discovery := callTool(t, ctx, cs, listProjectServicesTool, map[string]any{"project": "shop"}, false)
	var services []projectLogService
	if err := json.Unmarshal(discovery["services"], &services); err != nil {
		t.Fatal(err)
	}
	if want := []projectLogService{{Service: "billing_api", App: "billing-app"}, {Service: "web", App: "web-store"}}; !slices.Equal(services, want) {
		t.Fatalf("services = %+v, want %+v", services, want)
	}
	for _, tc := range []struct{ service, canonical, app, marker string }{
		{"billing-api", "billing_api", "billing-app", "billing marker"},
		{"web", "web", "web-store", "web marker"},
	} {
		result := callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"project": "shop", "service": tc.service}, false)
		if string(result["project"]) != `"shop"` || string(result["service"]) != fmt.Sprintf("%q", tc.canonical) || string(result["app"]) != fmt.Sprintf("%q", tc.app) {
			t.Fatalf("wrong selected identity: %+v", result)
		}
		var items []logEntry
		if err := json.Unmarshal(result["items"], &items); err != nil || len(items) != 1 || items[0].Line != tc.marker {
			t.Fatalf("log items = %+v, err = %v; want only %q", items, err, tc.marker)
		}
	}
	callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"app": "web-store", "project": "shop", "service": "web"}, true)
	callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"project": "shop", "service": "billing-api", "deployment_id": "web-release"}, true)
	legacy := callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"app": "web-store"}, false)
	if len(legacy["items"]) == 0 || len(legacy["project"]) != 0 || len(legacy["service"]) != 0 {
		t.Fatalf("existing app input must retain its output shape: %+v", legacy)
	}
	if got := reads.Load(); got != 3 {
		t.Fatalf("read %d streams, want exactly one stream per successful selection", got)
	}
}

func TestComposeServiceLogsRespectExistingConsent(t *testing.T) {
	backend, reads, deployments := projectServiceLogFixture(t, true)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{
		APIBase: backend.URL, Token: testToken, Timeout: 4 * time.Second, Toolsets: []string{ToolsetCore},
		AllowedApps: map[string]string{"billing-app": "a2", "old-billing": "old-a2"}, Environments: &EnvironmentConsent{},
	}, "")
	out := callTool(t, ctx, cs, listProjectServicesTool, map[string]any{"project": "shop"}, false)
	var services []projectLogService
	if err := json.Unmarshal(out["services"], &services); err != nil || !slices.Equal(services, []projectLogService{{Service: "billing_api", App: "billing-app"}}) {
		t.Fatalf("services = %+v err = %v; want only the consented app", services, err)
	}
	callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"project": "shop", "service": "web", "deployment_id": "billing-release"}, true)
	callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"project": "shop", "service": "billing_api"}, true)
	before := deployments.Load()
	callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"project": "shop", "service": "billing_api", "deployment_id": "billing-release"}, false)
	if got := deployments.Load() - before; got != 2 {
		t.Fatalf("deployment looked up %d times; want preflight and final validation only", got)
	}
	if got := reads.Load(); got != 1 {
		t.Fatalf("read %d streams, want only the consented exact deployment", got)
	}
}
