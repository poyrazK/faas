package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func TestPostgresCapacityPlanCommand(t *testing.T) {
	const id = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const dbPath = "/v1/postgres/databases/" + id
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var response any
		switch r.URL.Path {
		case "/v1/apps/checkout":
			response = api.AppResponse{ID: "app-1", Slug: "checkout", ProjectID: "project-1"}
		case "/v1/postgres/databases":
			response = api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{{ID: id, Name: "orders"}}}
		case dbPath + "/bindings":
			response = api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{{ID: "binding-1", AppID: "app-1", DatabaseID: id, Scope: "staging", State: "ready"}}}
		case dbPath + "/connection-budget":
			now := time.Now().UTC()
			capacity := int64(42)
			response = api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: id, DatabaseName: "orders", State: "within_budget",
				Model: "canonical_runtime_pools", CheckedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(25 * time.Second).Format(time.RFC3339Nano),
				Demand:   api.ConnectionBudgetDemand{DataAPIWakeEstimate: 29, ControlHeadroom: 1, ModeledPeakConnections: 30},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &capacity}, Reasons: []string{}}
		default:
			t.Errorf("unexpected read %s", r.URL)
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
	args := []string{"--json", "postgres", "capacity", "plan", "orders", "--app", "checkout", "--scope", "staging", "--extra-instances", "4", "--pool-max"}
	if exit := run(append(args, "0")); exit == 0 || reads.Load() != 0 {
		t.Fatalf("invalid preview exited %d after %d API reads", exit, reads.Load())
	}
	out.Reset()
	if exit := run(append(args, "5")); exit != 0 {
		t.Fatalf("capacity preview exited %d: %s", exit, &out)
	}
	var got postgresdiagnosis.CapacityPlan
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Status != "over_budget" || got.Scope != "staging" ||
		got.ShortfallConnections == nil || *got.ShortfallConnections != 8 || got.ConnectionBudget.ExpiresAt == nil ||
		got.AdditionalConnections != 20 || reads.Load() != 4 {
		t.Fatalf("unexpected capacity plan: %s (%v) reads=%d", &out, err, reads.Load())
	}
}
