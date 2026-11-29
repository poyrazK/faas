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

func TestScalePlanPostgresCapacityRequiresPostgresConsent(t *testing.T) {
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const deploymentID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c11"
	base := newLocalFixture(t, true, "release-base")
	base.app.MaxConcurrency = 6
	fixture := &operationFixture{base: base}
	var inventoryReads, budgetReads, poolReads atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/apps/alpha/scaling" && r.Header.Get(api.AgentPreviewHeader) == api.AgentPreviewBudget {
			_ = json.NewEncoder(w).Encode(api.AgentBudgetPreview{Preview: true})
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/account":
			_ = json.NewEncoder(w).Encode(api.AccountResponse{ID: "account-one", Plan: string(api.PlanFree)})
		case "/v1/apps/alpha":
			w.Header().Set(api.AppResourcePlanHeader, string(api.PlanScale))
			fixture.serveHTTP(w, r)
		case "/v1/apps/alpha/resource-inventory":
			inventoryReads.Add(1)
			appID := base.app.ID
			if r.URL.Query().Get("kind") != "databases" || r.URL.Query().Get("environment") != "" {
				t.Errorf("unexpected database inventory selection: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, Scope: api.DefaultEnvScope, Kind: "databases", Limit: 100, Total: 1, GeneratedAt: time.Now(),
				Items: []api.AppResourceInventoryItem{{ID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Name: "orders", Region: "test", State: "ready", PostgresMajor: 17,
					Binding: &api.AppResourceInventoryBinding{ID: "binding-1", DatabaseID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Access: "data_api", State: "ready", EnvironmentKey: "DATABASE_URL"}}}})
		case "/v1/apps/alpha/data-api/pool-evidence/binding-1":
			poolReads.Add(1)
			checked := time.Now().UTC().Add(-time.Second)
			expires := checked.Add(25 * time.Second)
			_ = json.NewEncoder(w).Encode(api.DataAPIPoolEvidence{Version: 1, AppID: base.app.ID, Scope: api.DefaultEnvScope,
				DatabaseID: databaseID, BindingID: "binding-1", DeploymentID: deploymentID, Status: "observed", Code: "data_api_pool_observed",
				Source: api.DataAPIPoolEvidenceSource, PoolMax: 5, ObservedReplicas: 1, ObservedAt: &checked, ExpiresAt: &expires})
		case "/v1/postgres/databases/" + databaseID + "/connection-budget":
			budgetReads.Add(1)
			now, usable := time.Now().UTC(), int64(52)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: databaseID, DatabaseName: "orders", State: "within_budget",
				Model: "canonical_runtime_pools", CheckedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(25 * time.Second).Format(time.RFC3339Nano),
				Demand:   api.ConnectionBudgetDemand{DataAPIWakeEstimate: 29, ControlHeadroom: 1, ModeledPeakConnections: 30},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &usable}, Reasons: []string{}})
		default:
			fixture.serveHTTP(w, r)
		}
	}))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetOperate}, agentKey: true,
		AllowedApps: map[string]string{"alpha": base.app.ID}, Capabilities: []string{api.ScopeAppsRead}}
	proposed := 10
	args := scalePlanArgs{App: "alpha", Reason: "review scaling", MaxConcurrency: &proposed}
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	result := callTool(t, ctx, client, "gregale_plan_scale", args, false)
	var operation operationPlan
	if err := json.Unmarshal(result["operation"], &operation); err != nil || operation.PostgresCapacity != nil || inventoryReads.Load() != 0 || budgetReads.Load() != 0 || poolReads.Load() != 0 {
		t.Fatalf("unconsented plan reached PostgreSQL reads: %s (%v)", result["operation"], err)
	}

	opts.Capabilities = append(opts.Capabilities, api.ScopeManagedPostgresRead)
	client, ctx = connectSelectedTestServer(t, backend, opts, "2026-07-28")
	result = callTool(t, ctx, client, "gregale_plan_scale", args, false)
	if err := json.Unmarshal(result["operation"], &operation); err != nil || operation.PostgresCapacity == nil || operation.PostgresCapacity.Status != "within_budget" ||
		len(operation.PostgresCapacity.Databases) != 1 || inventoryReads.Load() != 1 || budgetReads.Load() != 1 || string(operation.Changes) != `{"max_concurrency":10}` {
		t.Fatalf("unexpected consented plan: %s (%v)", result["operation"], err)
	}
	db := operation.PostgresCapacity.Databases[0]
	if db.AdditionalConnections != 20 || db.ProjectedHeadroom == nil || *db.ProjectedHeadroom != 2 || db.ConnectionBudget.ExpiresAt == nil || poolReads.Load() != 1 ||
		db.PoolSource != api.DataAPIPoolEvidenceSource || db.PoolEvidence == nil || db.PoolEvidence.DeploymentID != deploymentID || db.PoolEvidence.ExpiresAt == nil {
		t.Fatalf("unexpected projection: %s", result["operation"])
	}
}
