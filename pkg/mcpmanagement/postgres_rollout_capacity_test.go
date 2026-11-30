package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func TestDeployPlanPostgresCapacityPinsNamedEnvironment(t *testing.T) {
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	fixture, _, opts := namedStageOptions(t)
	var wrongEnvironment, expire, changeRelease atomic.Bool
	var budgetReads, inventoryReads atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/release-review") && r.URL.Query().Get("environment") != "staging" {
			t.Errorf("release review lost its scope: %s", r.URL)
		}
		switch r.URL.Path {
		case "/v1/apps/alpha/resource-inventory":
			inventoryReads.Add(1)
			if r.URL.Query().Get("kind") != "databases" || r.URL.Query().Get("environment") != "staging" {
				t.Errorf("inventory lost its scope: %s", r.URL)
			}
			env := fixture.envID
			if wrongEnvironment.Load() {
				env = "env-recreated"
			}
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: "app-one", Scope: "staging", ProjectID: "project-one", EnvironmentID: env,
				Kind: "databases", Limit: 100, Total: 1, GeneratedAt: time.Now(),
				Items: []api.AppResourceInventoryItem{{ID: databaseID, AppID: "app-one", Scope: "staging", Name: "orders",
					Binding: &api.AppResourceInventoryBinding{ID: "binding-one", DatabaseID: databaseID, AppID: "app-one", Scope: "staging", Access: "data_api", State: "ready"}}}})
		case "/v1/postgres/databases/" + databaseID + "/connection-budget":
			budgetReads.Add(1)
			now, usable := time.Now().UTC(), int64(42)
			if expire.Load() {
				now = now.Add(-time.Minute)
			}
			if changeRelease.Load() {
				fixture.mu.Lock()
				fixture.hash = strings.Repeat("d", 64)
				fixture.mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: databaseID, DatabaseName: "orders", State: "within_budget", Model: "canonical_runtime_pools",
				CheckedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(20 * time.Second).Format(time.RFC3339Nano), Reasons: []string{},
				Demand:   api.ConnectionBudgetDemand{DataAPIWakeEstimate: 29, ControlHeadroom: 1, ModeledPeakConnections: 30},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &usable}})
		default:
			fixture.serve(w, r)
		}
	}))
	defer backend.Close()
	opts.APIBase, opts.Token, opts.agentKey = backend.URL, testToken, true
	opts.Toolsets, opts.Capabilities = []string{ToolsetRelease}, []string{api.ScopeAppsRead, api.ScopeDeployWrite}
	args := namedStageArgs()
	args["postgres_pool_max"] = 8
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	result := callTool(t, ctx, client, "gregale_plan_deploy", args, false)
	if result["postgres_capacity"] != nil || inventoryReads.Load() != 0 || budgetReads.Load() != 0 {
		t.Fatal("plan without PostgreSQL consent reached capacity evidence")
	}
	opts.Capabilities = append(opts.Capabilities, api.ScopeManagedPostgresRead)
	client, ctx = connectSelectedTestServer(t, backend, opts, "2026-07-28")
	preview := func() postgresdiagnosis.RolloutCapacityPreview {
		t.Helper()
		result := callTool(t, ctx, client, "gregale_plan_deploy", args, false)
		var got postgresdiagnosis.RolloutCapacityPreview
		if err := json.Unmarshal(result["postgres_capacity"], &got); err != nil {
			t.Fatalf("missing capacity preview: %v (%s)", err, result)
		}
		return got
	}
	if p := preview(); p.Status != "within_budget" || p.Scope != "staging" || p.EnvironmentID != fixture.envID || p.ServingDeploymentID != "stage-base" ||
		len(p.Databases) != 1 || p.Databases[0].ProjectedHeadroom == nil || *p.Databases[0].ProjectedHeadroom != 4 || p.Databases[0].ConnectionBudget.ExpiresAt == nil {
		t.Fatalf("unexpected capacity plan: %+v", p)
	}
	wrongEnvironment.Store(true)
	if p := preview(); p.Code != "postgres_bindings_unverified" || budgetReads.Load() != 1 {
		t.Fatalf("wrong environment reached a database: %+v", p)
	}
	wrongEnvironment.Store(false)
	expire.Store(true)
	if p := preview(); p.Status != "unknown" || len(p.Databases) != 1 || p.Databases[0].Code != "connection_budget_expired" || p.Databases[0].ProjectedHeadroom != nil {
		t.Fatalf("expired budget produced a projection: %+v", p)
	}
	expire.Store(false)
	changeRelease.Store(true)
	if p := preview(); p.Code != "rollout_baseline_changed" || len(p.Databases) != 0 {
		t.Fatalf("changed release retained a projection: %+v", p)
	}
}
