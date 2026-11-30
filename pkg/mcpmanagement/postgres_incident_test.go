package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresIncidentAndCapacityKeepSeparateDiagnosticConsent(t *testing.T) {
	fixture := &queryFixture{operationFixture: &operationFixture{base: newLocalFixture(t, true, "release-base"), revision: 1, values: map[string]string{}}}
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const dbPath = "/v1/postgres/databases/" + databaseID
	var dependencies, health, budgetReads atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/alpha/resource-inventory":
			appID := fixture.base.app.ID
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, Scope: api.DefaultEnvScope, Kind: "databases", Limit: 100, Total: 1, GeneratedAt: time.Now(),
				Items: []api.AppResourceInventoryItem{{ID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Name: "orders", Region: "test", State: "ready", PostgresMajor: 17,
					Binding: &api.AppResourceInventoryBinding{ID: "b-1", DatabaseID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Access: "read_write", State: "ready", EnvironmentKey: "DATABASE_URL"}}}})
		case dbPath + "/connection-budget":
			budgetReads.Add(1)
			now := time.Now().UTC()
			capacity := int64(8)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: databaseID, DatabaseName: "orders", State: "within_budget",
				Model: "canonical_runtime_pools", CheckedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(25 * time.Second).Format(time.RFC3339Nano),
				Demand:   api.ConnectionBudgetDemand{ControlHeadroom: 1, ModeledPeakConnections: 1},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &capacity}, Reasons: []string{}})
		case dbPath:
			health.Add(1)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabase{ID: databaseID, Name: "orders", State: "ready"})
		case dbPath + "/activity":
			since, _ := time.Parse(time.RFC3339Nano, r.URL.Query().Get("since"))
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresActivity{DatabaseID: databaseID, Since: since, Until: time.Now()})
		case "/v1/apps/alpha/release-review":
			_ = json.NewEncoder(w).Encode(api.AppReleaseReview{AppID: fixture.base.app.ID, Scope: api.DefaultEnvScope, ServingDeploymentIDs: []string{"release-base"}})
		case "/v1/apps/alpha/debug/dependencies":
			dependencies.Add(1)
			end := time.Now().UTC()
			_ = json.NewEncoder(w).Encode(api.DebugDependencyLatencyResponse{AppID: fixture.base.app.ID, Complete: true,
				WindowStart: end.Add(-30 * time.Minute).Format(time.RFC3339Nano), WindowEnd: end.Format(time.RFC3339Nano)})
		default:
			fixture.serve(w, r)
		}
	}))
	defer backend.Close()
	args := postgresIncidentArgs{App: "alpha", Database: "orders"}
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}, agentKey: true,
		Capabilities: []string{api.ScopeManagedPostgresRead}, Environments: &EnvironmentConsent{}}
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	report := callTool(t, ctx, client, postgresIncidentTool, args, false)
	var budget struct {
		Headroom int64 `json:"headroom_connections"`
	}
	if err := json.Unmarshal(report["connection_budget"], &budget); err != nil || budget.Headroom != 7 ||
		string(report["code"]) != `"app_diagnostics_access_required"` || health.Load() != 1 || dependencies.Load() != 0 || budgetReads.Load() != 1 {
		t.Fatalf("unexpected restricted report: %v", report)
	}
	unbound := args
	unbound.Database = "unbound"
	callTool(t, ctx, client, postgresIncidentTool, unbound, true)
	if health.Load() != 1 || dependencies.Load() != 0 || budgetReads.Load() != 1 {
		t.Fatal("an unbound database reached incident evidence routes")
	}

	capacity := postgresCapacityArgs{App: "alpha", Database: "orders", ExtraInstances: 2, PoolMax: 5}
	preview := callTool(t, ctx, client, postgresCapacityTool, capacity, false)
	if string(preview["status"]) != `"over_budget"` || string(preview["shortfall_connections"]) != "3" ||
		health.Load() != 1 || dependencies.Load() != 0 || budgetReads.Load() != 2 {
		t.Fatalf("unexpected capacity preview: %v", preview)
	}
	capacity.Database = "unbound"
	callTool(t, ctx, client, postgresCapacityTool, capacity, true)
	if budgetReads.Load() != 2 {
		t.Fatal("an unbound database reached the budget route")
	}

	opts.Environments = &EnvironmentConsent{RequestReadApps: map[string]string{"alpha": fixture.base.app.ID}}
	client, ctx = connectSelectedTestServer(t, backend, opts, "2026-07-28")
	report = callTool(t, ctx, client, postgresIncidentTool, args, false)
	if string(report["code"]) != `"no_retained_postgres_spans"` || health.Load() != 2 || dependencies.Load() != 1 {
		t.Fatalf("unexpected consented report: %v", report)
	}
}
