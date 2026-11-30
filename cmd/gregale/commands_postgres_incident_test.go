package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func TestPostgresIncidentCommand(t *testing.T) {
	const id = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const dbPath = "/v1/postgres/databases/" + id
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var response any
		switch r.URL.Path {
		case "/v1/apps/checkout":
			response = api.AppResponse{ID: "app-1", Slug: "checkout", ProjectID: "project-1"}
		case dbPath + "/bindings":
			response = api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{{ID: "binding-1", AppID: "app-1", DatabaseID: id, Scope: "default", State: "ready"}}}
		case dbPath:
			response = api.ManagedPostgresDatabase{ID: id, Name: "orders", State: "ready", Hold: api.ManagedPostgresHoldComputeCeiling}
		case dbPath + "/connection-budget":
			now := time.Now().UTC()
			capacity := int64(8)
			response = api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: id, DatabaseName: "orders", State: "over_budget",
				Model: "canonical_runtime_pools", CheckedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(25 * time.Second).Format(time.RFC3339Nano),
				Demand:   api.ConnectionBudgetDemand{DataAPIWakeEstimate: 9, ControlHeadroom: 1, ModeledPeakConnections: 10},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &capacity}, Reasons: []string{}}
		case dbPath + "/activity":
			since, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("since"))
			if err != nil {
				t.Errorf("invalid since: %v", err)
			}
			response = api.ManagedPostgresActivity{DatabaseID: id, Since: since, Until: time.Now()}
		case "/v1/apps/checkout/release-review":
			response = api.AppReleaseReview{AppID: "app-1", ServingDeploymentIDs: []string{"release-1"}}
		case "/v1/apps/checkout/debug/dependencies":
			w.WriteHeader(http.StatusForbidden)
			return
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
	if exit := run([]string{"--json", "postgres", "incident", id, "--app", "checkout", "--scope", "default", "--since", "30m"}); exit != 0 {
		t.Fatalf("incident command exited %d: %s", exit, &out)
	}
	var got postgresdiagnosis.IncidentReport
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Status != "attention" ||
		got.Code != "compute_ceiling" || got.NextAction != "review_usage" || got.Dependencies.Status != "unavailable" || got.Release.Status != "observed" {
		t.Fatalf("unexpected incident report: %s (%v)", &out, err)
	}
	if got.ConnectionBudget.Code != "connection_budget_exceeded" || got.ConnectionBudget.HeadroomConnections == nil ||
		*got.ConnectionBudget.HeadroomConnections != -2 || got.ConnectionBudget.ExpiresAt == nil {
		t.Fatalf("unexpected budget: %+v", got.ConnectionBudget)
	}
	out.Reset()
	renderPostgresIncident(&out, got)
	for _, want := range []string{"modeled peak 10, qualified usable capacity 8", "Connection headroom -2", "expires "} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, &out)
		}
	}
}
