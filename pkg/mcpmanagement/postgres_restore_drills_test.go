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

func TestPostgresRestoreDrillsRequireCurrentBindingConsent(t *testing.T) {
	fixture := &queryFixture{operationFixture: &operationFixture{base: newLocalFixture(t, true, "release-base"), revision: 1, values: map[string]string{}}}
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const runID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const successID = "d38e23e3-63d7-4827-9f8d-58db07b794e2"
	var reads atomic.Int32
	var checks atomic.Int32
	var plans atomic.Int32
	var bindingRemoved, removeAfterRead atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/alpha/resource-inventory":
			appID := fixture.base.app.ID
			items := []api.AppResourceInventoryItem{}
			if !bindingRemoved.Load() {
				items = append(items, api.AppResourceInventoryItem{ID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Name: "orders", Region: "test", State: "ready", PostgresMajor: 17,
					Binding: &api.AppResourceInventoryBinding{ID: "binding-1", DatabaseID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Access: "read_write", State: "ready", EnvironmentKey: "DATABASE_URL"}})
			}
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, Scope: api.DefaultEnvScope, Kind: "databases", Limit: 100,
				Total: int64(len(items)), GeneratedAt: time.Now(), Items: items})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs":
			reads.Add(1)
			if r.URL.Query().Get("limit") != "1" {
				t.Errorf("history page size missing: %s", r.URL.RawQuery)
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillList{SourceDatabaseID: databaseID, Items: []api.ManagedPostgresRestoreDrillRun{{
				RunID: runID, SourceDatabaseID: databaseID, Status: "failed", Step: "cleanup", Code: "restore_drill_sql_check_failed",
			}}})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/check":
			checks.Add(1)
			if r.URL.Query().Get("max_age") != "168h0m0s" {
				t.Errorf("check age limit missing: %s", r.URL.RawQuery)
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			at := time.Now().UTC()
			checkedAt, age := at.Add(-1250*time.Millisecond), 1.25
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: databaseID, EvaluatedAt: at,
				MaxAgeSeconds: 7 * 24 * 3600, Status: "failed", Code: "restore_drill_failed",
				LatestAttempt:         &api.ManagedPostgresRestoreDrillRun{RunID: runID, SourceDatabaseID: databaseID, Status: "failed", Step: "cleanup"},
				LastSuccess:           &api.ManagedPostgresRestoreDrillRun{RunID: successID, SourceDatabaseID: databaseID, Status: "passed", Step: "complete", CheckedAt: &checkedAt},
				LastSuccessAgeSeconds: &age,
			})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/plan":
			plans.Add(1)
			if r.URL.Query().Get("expect_table") != "public.orders" {
				t.Errorf("plan table missing: %s", r.URL.RawQuery)
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillPlan{
				SourceDatabaseID: databaseID, Status: "blocked", Code: "restore_drill_branch_limit", EvaluatedAt: time.Now().UTC(),
				ExpectTable: "public.orders", CopyTTLSeconds: 7200, Billing: "standard_branch_usage", NextAction: "free_branch_slot",
				BranchCapacity: &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 1, Used: 1, Available: 0},
			})
		default:
			fixture.serve(w, r)
		}
	}))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}, agentKey: true,
		Capabilities: []string{api.ScopeManagedPostgresRead}, Environments: &EnvironmentConsent{}}
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	args := postgresRestoreDrillsArgs{App: "alpha", Database: "orders", Limit: 1}
	out := callTool(t, ctx, client, postgresRestoreDrillsTool, args, false)
	var rows []api.ManagedPostgresRestoreDrillRun
	if err := json.Unmarshal(out["items"], &rows); err != nil || len(rows) != 1 || rows[0].RunID != runID || rows[0].Step != "cleanup" {
		t.Fatalf("unexpected drill history: %v (%v)", out, err)
	}
	unbound := args
	unbound.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillsTool, unbound, true)
	if reads.Load() != 1 {
		t.Fatal("unbound database reached history API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillsTool, args, true)
	if reads.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("binding change during history read was not exercised")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	checkArgs := postgresRestoreDrillCheckArgs{App: "alpha", Database: "orders", MaxAge: "7d"}
	check := callTool(t, ctx, client, postgresRestoreDrillCheckTool, checkArgs, false)
	if string(check["passed"]) != "false" || string(check["code"]) != `"restore_drill_failed"` ||
		string(check["last_success_age_seconds"]) != "1.25" {
		t.Fatalf("unexpected freshness verdict: %v", check)
	}
	unknown := checkArgs
	unknown.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillCheckTool, unknown, true)
	if checks.Load() != 1 {
		t.Fatal("unbound database reached check API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillCheckTool, checkArgs, true)
	if checks.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("binding change during the check was not exercised")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	planArgs := postgresRestoreDrillPlanArgs{App: "alpha", Database: "orders", ExpectTable: "public.orders"}
	plan := callTool(t, ctx, client, postgresRestoreDrillPlanTool, planArgs, false)
	if string(plan["status"]) != `"blocked"` || string(plan["next_action"]) != `"free_branch_slot"` || plan["command_args"] != nil {
		t.Fatalf("unexpected restore drill plan: %v", plan)
	}
	unboundPlan := planArgs
	unboundPlan.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillPlanTool, unboundPlan, true)
	if plans.Load() != 1 {
		t.Fatal("unbound database reached plan API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillPlanTool, planArgs, true)
	if plans.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("binding change during the plan was not exercised")
	}
}
