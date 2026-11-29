package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAppScalePlanPostgresCapacity(t *testing.T) {
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const deploymentID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c11"
	const appID, projectID, environmentID = "app-1", "project-1", "environment-1"
	var wrongEnvironment, expired, expiredPool, customPool, personalFree atomic.Bool
	var inventoryReads, budgetReads, poolReads, organizationReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path != "/v1/account" && r.URL.Path != "/v1/postgres/databases/"+databaseID+"/connection-budget" && !strings.HasPrefix(r.URL.Path, "/v1/orgs/") && r.URL.Query().Get("environment") != "staging" {
			t.Errorf("environment missing from %s", r.URL)
		}
		var response any
		switch r.URL.Path {
		case "/v1/account":
			plan := api.PlanScale
			if personalFree.Load() {
				plan = api.PlanFree
			}
			response = api.AccountResponse{Plan: string(plan)}
		case "/v1/orgs/acme/postgres/databases/" + databaseID:
			organizationReads.Add(1)
			response = api.ManagedPostgresDatabase{ID: databaseID, Name: "orders"}
		case "/v1/apps/checkout":
			w.Header().Set(api.AppResourcePlanHeader, string(api.PlanScale))
			w.Header().Set("X-Gregale-Workload-Revision", "7")
			response = api.AppResponse{ID: appID, Slug: "checkout", ProjectID: projectID, MaxConcurrency: 6}
		case "/v1/apps/checkout/scaling":
			response = api.AppScalingSnapshot{AppID: appID, Scope: "staging", EnvironmentID: environmentID, Revision: 7, Settings: api.AppScalingSettings{MaxConcurrency: 6}}
		case "/v1/apps/checkout/resource-inventory":
			inventoryReads.Add(1)
			env := environmentID
			access := "data_api"
			if wrongEnvironment.Load() {
				env = "recreated-environment"
			}
			if customPool.Load() {
				access = "read_write"
			}
			response = api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, ProjectID: projectID, EnvironmentID: env, Scope: "staging",
				Kind: "databases", Limit: api.AppResourceInventoryMaxPage, Total: 1, GeneratedAt: time.Now(),
				Items: []api.AppResourceInventoryItem{{ID: databaseID, AppID: appID, Scope: "staging", Name: "orders", Region: "test", State: "ready", PostgresMajor: 17,
					Binding: &api.AppResourceInventoryBinding{ID: "binding-1", DatabaseID: databaseID, AppID: appID, Scope: "staging", Access: access, State: "ready", EnvironmentKey: "DATABASE_URL"}}}}
		case "/v1/apps/checkout/data-api/pool-evidence/binding-1":
			poolReads.Add(1)
			checked := time.Now().UTC().Add(-time.Second)
			if expiredPool.Load() {
				checked = checked.Add(-time.Minute)
			}
			expires := checked.Add(25 * time.Second)
			response = api.DataAPIPoolEvidence{Version: 1, AppID: appID, ProjectID: projectID, EnvironmentID: environmentID, Scope: "staging",
				DatabaseID: databaseID, BindingID: "binding-1", DeploymentID: deploymentID, Status: "observed", Code: "data_api_pool_observed",
				Source: api.DataAPIPoolEvidenceSource, PoolMax: 5, ObservedReplicas: 2, ObservedAt: &checked, ExpiresAt: &expires}
		case "/v1/postgres/databases/" + databaseID + "/connection-budget":
			budgetReads.Add(1)
			now := time.Now().UTC()
			if expired.Load() {
				now = now.Add(-time.Minute)
			}
			usable := int64(42)
			response = api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: databaseID, DatabaseName: "orders", State: "within_budget",
				Model: "canonical_runtime_pools", CheckedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(25 * time.Second).Format(time.RFC3339Nano),
				Demand:   api.ConnectionBudgetDemand{DataAPIWakeEstimate: 29, ControlHeadroom: 1, ModeledPeakConnections: 30},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &usable}, Reasons: []string{}}
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })
	args := []string{"--json", "app", "scale", "checkout", "--env", "staging", "--plan", "--max-concurrency", "10"}
	var view appScalePlanView
	preview := func(extra ...string) {
		t.Helper()
		out.Reset()
		view = appScalePlanView{}
		if code := run(append(args[:len(args):len(args)], extra...)); code != 0 {
			t.Fatalf("scale preview exit=%d %s", code, &out)
		}
		if err := json.Unmarshal(out.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
	}
	preview()
	if got := view.PostgresCapacity; got == nil || got.Status != "over_budget" || got.CurrentMaxInstances != 6 || got.ProposedMaxInstances != 10 || len(got.Databases) != 1 {
		t.Fatalf("unexpected capacity preview: %s", &out)
	}
	db := view.PostgresCapacity.Databases[0]
	if db.Database != "orders" || db.AdditionalConnections != 20 || db.ShortfallConnections == nil || *db.ShortfallConnections != 8 || db.ConnectionBudget.ExpiresAt == nil || budgetReads.Load() != 1 ||
		db.PoolSource != api.DataAPIPoolEvidenceSource || db.PoolEvidence == nil || db.PoolEvidence.DeploymentID != deploymentID || db.PoolEvidence.ExpiresAt == nil {
		t.Fatalf("unexpected projection: %s", &out)
	}
	preview("--postgres-pool-max", "6")
	if db := view.PostgresCapacity.Databases[0]; db.PoolSource != "operator_override" || db.PoolEvidence != nil || db.AdditionalConnections != 24 || poolReads.Load() != 1 {
		t.Fatalf("operator pool assumption was not applied: %s", &out)
	}
	expiredPool.Store(true)
	preview()
	if got := view.PostgresCapacity; got == nil || got.Status != "unknown" || len(got.Databases) != 1 || got.Databases[0].Code != "data_api_pool_evidence_expired" || budgetReads.Load() != 2 {
		t.Fatalf("expired pool evidence reached the budget: %s", &out)
	}
	expired.Store(true)
	preview("--postgres-pool-max", "5")
	if got := view.PostgresCapacity; got == nil || got.Status != "unknown" || len(got.Databases) != 1 || got.Databases[0].Code != "connection_budget_expired" || got.Databases[0].ProjectedHeadroom != nil {
		t.Fatalf("expired budget produced a decision: %s", &out)
	}
	wrongEnvironment.Store(true)
	preview("--postgres-pool-max", "5")
	if got := view.PostgresCapacity; got == nil || got.Status != "unknown" || got.Code != "postgres_bindings_unverified" || budgetReads.Load() != 3 {
		t.Fatalf("mismatched inventory reached budget: %s", &out)
	}
	wrongEnvironment.Store(false)
	path := filepath.Join(t.TempDir(), "scale.json")
	preview("--postgres-pool-max", "5", "--out", path)
	saved, err := os.ReadFile(path)
	if err != nil || bytes.Contains(saved, []byte("postgres_capacity")) || bytes.Contains(saved, []byte("postgres_pool_max")) || !bytes.Equal(bytes.TrimSpace(saved), bytes.TrimSpace(out.Bytes())) {
		t.Fatalf("saved plan contains preview-only evidence or differs from stdout: %s (%v)", saved, err)
	}
	customPool.Store(true)
	preview()
	if got := view.PostgresCapacity; got == nil || got.Code != "postgres_pool_max_unknown" || got.Status != "unknown" {
		t.Fatalf("custom pool was inferred: %s", &out)
	}
	if inventoryReads.Load() != 7 || budgetReads.Load() != 4 || poolReads.Load() != 2 {
		t.Fatalf("unexpected advisory read counts: inventory=%d budget=%d pool=%d", inventoryReads.Load(), budgetReads.Load(), poolReads.Load())
	}

	personalFree.Store(true)
	expired.Store(false)
	args = append([]string{"--org", "acme"}, args...)
	preview("--postgres-pool-max", "5")
	if got := view.PostgresCapacity; organizationReads.Load() != 1 || view.AccountPlan != string(api.PlanScale) || got == nil || got.Status != "over_budget" ||
		len(got.Databases) != 1 || got.Databases[0].AdditionalConnections != 20 {
		t.Fatalf("the personal plan suppressed the organization forecast: %s", &out)
	}
}
