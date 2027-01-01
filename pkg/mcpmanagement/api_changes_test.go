package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestGetAPIChanges(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/deployments/r2":
			_ = enc.Encode(api.DeploymentResponse{ID: "r2", AppID: "app-one", Scope: "default"})
		case "/v1/deployments/r3":
			_ = enc.Encode(api.DeploymentResponse{ID: "r3", AppID: "app-one", Scope: "default"})
		case "/v1/deployments/foreign":
			_ = enc.Encode(api.DeploymentResponse{ID: "foreign", AppID: "app-two", Scope: "default"})
		case "/v1/deployments/r2/api-changes", "/v1/deployments/r3/api-changes":
			_ = enc.Encode(api.APIChanges{DeploymentID: "r2", Status: api.APIChangesBreaking, Total: 1, Changes: []api.APIChange{{Kind: "operation_removed", Summary: "GET /a removed",
				Callers: &api.APIRouteCallers{Requests: 7, Customers: []api.APICaller{{Name: "Acme", Requests: 7}}}}}})
		default:
			t.Errorf("unexpected read %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Toolsets: []string{ToolsetRelease}, AllowedApps: map[string]string{"shop": "app-one"}}, "2026-07-28")
	got := callTool(t, ctx, cs, apiChangesTool, apiChangesArgs{DeploymentID: "r2"}, false)
	if changes := string(got["changes"]); !strings.Contains(changes, "GET /a removed") || !strings.Contains(changes, "Acme") {
		t.Errorf("changes = %s", changes)
	}
	for id, code := range map[string]string{"foreign": "app_access_denied", "r3": "invalid_response"} {
		if view := callTool(t, ctx, cs, apiChangesTool, apiChangesArgs{DeploymentID: id}, true); string(view["code"]) != `"`+code+`"` {
			t.Errorf("%s: code = %s, want %s", id, view["code"], code)
		}
	}
}
