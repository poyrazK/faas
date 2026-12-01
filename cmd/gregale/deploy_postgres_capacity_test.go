package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestDeployDryRunPostgresCapacity(t *testing.T) {
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const appID, scope, serving = "app-checkout", api.DefaultEnvScope, "release-base"
	var budgetReads, inventoryReads atomic.Int32
	var existingOverlap atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var reply any
		switch r.URL.Path {
		case "/v1/account":
			reply = api.AccountResponse{Plan: string(api.PlanScale)}
		case "/v1/apps":
			reply = []api.AppResponse{}
		case "/v1/apps/checkout":
			reply = api.AppResponse{ID: appID, Slug: "checkout", Type: "app", RAMMB: 256, MaxConcurrency: 6}
		case "/v1/apps/checkout/deployments":
			reply = map[string]any{"items": []api.DeploymentResponse{{ID: serving, AppID: appID, Scope: scope, Status: "live", TrafficPercent: 100}}}
		case "/v1/apps/checkout/env":
			reply = map[string]any{"env": []string{}}
		case "/v1/apps/checkout/edge-rules", "/v1/crons":
			reply = []any{}
		case "/v1/apps/checkout/release-review":
			reply = api.AppReleaseReview{AppID: appID, Scope: scope, ConfigurationHash: strings.Repeat("a", 64), LatestDeploymentID: serving, ServingDeploymentIDs: []string{serving}}
		case "/v1/apps/checkout/resource-inventory":
			inventoryReads.Add(1)
			if r.URL.Query().Get("environment") != "" || r.URL.Query().Get("kind") != "databases" {
				t.Errorf("unexpected inventory scope %s", r.URL)
			}
			reply = api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, Scope: scope, Kind: "databases", Limit: 100, Total: 1, GeneratedAt: time.Now(),
				Items: []api.AppResourceInventoryItem{{ID: databaseID, AppID: appID, Scope: scope, Name: "orders",
					Binding: &api.AppResourceInventoryBinding{ID: "binding-one", DatabaseID: databaseID, AppID: appID, Scope: scope, Access: "data_api", State: "ready"}}}}
		case "/v1/postgres/databases/" + databaseID + "/connection-budget":
			budgetReads.Add(1)
			now, usable := time.Now().UTC(), int64(35)
			budget := api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: databaseID, DatabaseName: "orders", State: "within_budget", Model: "canonical_runtime_pools",
				CheckedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(20 * time.Second).Format(time.RFC3339Nano), Reasons: []string{},
				Demand:   api.ConnectionBudgetDemand{DataAPIWakeEstimate: 29, ControlHeadroom: 1, ModeledPeakConnections: 30},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &usable}}
			if existingOverlap.Load() {
				budget.Inventory.OverlapConsumers = 1
			}
			reply = budget
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer backend.Close()
	t.Chdir(t.TempDir())
	t.Setenv("FAAS_API", backend.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := osStdout
	osStdout = &stdout
	t.Cleanup(func() { osStdout = previous })
	digest := "sha256:" + strings.Repeat("b", 64)
	args := []string{"deploy", "--app", "--name", "checkout", "--image", "registry.example/checkout@" + digest, "--dry-run", "--json"}
	var result struct {
		Preview  *cliPreviewSummary `json:"preview"`
		Blocking bool               `json:"blocking"`
	}
	check := func(extra ...string) *cliPreviewSummary {
		t.Helper()
		stdout.Reset()
		result.Preview = nil
		if code := run(append(args[:len(args):len(args)], extra...)); code != 0 {
			t.Fatalf("dry run exit=%d: %s", code, &stdout)
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Blocking || result.Preview == nil {
			t.Fatalf("unexpected preview %s (%v)", &stdout, err)
		}
		return result.Preview
	}
	if check().PostgresCapacity != nil || inventoryReads.Load() != 0 {
		t.Fatal("ordinary dry run made PostgreSQL reads")
	}
	if p := check("--postgres-capacity").PostgresCapacity; p == nil || p.Code != "postgres_pool_max_unknown" || budgetReads.Load() != 0 {
		t.Fatalf("missing pool assumption: %s", &stdout)
	}
	projected := check("--postgres-pool-max", "8").PostgresCapacity
	if projected == nil || projected.Status != "over_budget" || projected.Candidate.ImageDigest != digest || projected.ServingDeploymentID != serving || len(projected.Databases) != 1 {
		t.Fatalf("unexpected rollout estimate: %s", &stdout)
	}
	db := projected.Databases[0]
	if db.AdditionalConnections != 8 || db.ShortfallConnections == nil || *db.ShortfallConnections != 3 || db.ConnectionBudget.ExpiresAt == nil {
		t.Fatalf("unexpected database finding: %+v", db)
	}
	existingOverlap.Store(true)
	if p := check("--postgres-pool-max", "8").PostgresCapacity; p == nil || p.Status != "unknown" || len(p.Databases) != 1 ||
		p.Databases[0].Code != "rollout_overlap_unverified" || p.Databases[0].ProjectedHeadroom != nil {
		t.Fatalf("existing overlap was counted twice: %s", &stdout)
	}
}
