package postgresdiagnosis

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestIncidentConnectionBudgetProjection(t *testing.T) {
	const id = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, status, code string
		change             func(*api.ManagedPostgresConnectionBudget)
		metrics, headroom  bool
		wantHeadroom       int64
	}{
		{"fresh", "observed", "connection_budget_within", nil, true, true, 2},
		{"zero headroom", "observed", "connection_budget_no_headroom", func(b *api.ManagedPostgresConnectionBudget) { *b.Capacity.UsableConnections = 6 }, true, true, 0},
		{"over budget", "observed", "connection_budget_exceeded", func(b *api.ManagedPostgresConnectionBudget) {
			b.State = "over_budget"
			*b.Capacity.UsableConnections = 4
		}, true, true, -2},
		{"replication limit", "observed", "connection_reservation_limits_exceeded", func(b *api.ManagedPostgresConnectionBudget) {
			b.Enforced, b.Model, b.State = true, "qualified_shared_connection_limits", "over_budget"
			b.Reasons = []string{"reserved_capacity_exceeds_allocation"}
		}, true, true, 2},
		{"incomplete model", "unknown", "connection_budget_unknown", func(b *api.ManagedPostgresConnectionBudget) {
			b.State = "unknown"
			b.Reasons = []string{"client_pool_sizes_unknown"}
		}, true, false, 0},
		{"unverified capacity", "unknown", "connection_budget_unknown", func(b *api.ManagedPostgresConnectionBudget) {
			b.State = "unknown"
			b.Capacity = api.ConnectionBudgetCapacity{State: "unknown"}
			b.Reasons = []string{"capacity_unverified"}
		}, true, false, 0},
		{"expired at report time", "stale", "connection_budget_expired", func(b *api.ManagedPostgresConnectionBudget) {
			b.ExpiresAt = now.Format(time.RFC3339Nano)
		}, false, false, 0},
		{"different database", "unavailable", "connection_budget_unavailable", func(b *api.ManagedPostgresConnectionBudget) {
			b.DatabaseID = "8426e4ef-b176-42ae-b234-cb792952977b"
		}, false, false, 0},
		{"untrusted reason", "unavailable", "connection_budget_unavailable", func(b *api.ManagedPostgresConnectionBudget) {
			b.State, b.Reasons = "unknown", []string{"private provider detail"}
		}, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capacity := int64(8)
			budget := api.ManagedPostgresConnectionBudget{
				Version: 1, DatabaseID: id, DatabaseName: "orders", State: "within_budget", Model: "canonical_runtime_pools",
				CheckedAt: now.Add(-time.Second).Format(time.RFC3339Nano), ExpiresAt: now.Add(time.Second).Format(time.RFC3339Nano),
				Demand:   api.ConnectionBudgetDemand{DataAPIWakeEstimate: 5, ControlHeadroom: 1, ModeledPeakConnections: 6},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &capacity},
			}
			if tc.change != nil {
				tc.change(&budget)
			}
			got := projectIncidentConnectionBudget(id, budget, true, now)
			if got.Status != tc.status || got.Code != tc.code || got.Scope != "database_wide" {
				t.Fatalf("budget = %+v", got)
			}
			if (got.ModeledPeakConnections != nil) != tc.metrics || (got.HeadroomConnections != nil) != tc.headroom ||
				tc.headroom && *got.HeadroomConnections != tc.wantHeadroom {
				t.Fatalf("untrustworthy projected numbers: %+v", got)
			}
			if !tc.metrics && (got.UsableConnections != nil || got.State != "" || got.Model != "" || len(got.Reasons) != 0) {
				t.Fatalf("expired or invalid budget retained conclusions: %+v", got)
			}
			report := IncidentReport{ConnectionBudget: got, Dependencies: IncidentDependencies{
				IncidentEvidence: IncidentEvidence{Status: "empty", Code: "no_retained_postgres_spans"},
			}}
			report.summarize(Check{})
			if (got.rolloutFinding() != "") != (report.Status == "attention") {
				t.Fatalf("budget finding and incident disagree: %+v", report)
			}
		})
	}
}

func TestIncidentConnectionBudgetRequiresSelectedOrganization(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || strings.HasSuffix(r.URL.Path, "/connection-budget") {
			t.Errorf("unexpected incident request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer backend.Close()
	target := IncidentTarget{App: "checkout", AppID: "app-1", Scope: api.DefaultEnvScope, Organization: "acme",
		DatabaseID: "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"}
	result := ReadIncident(t.Context(), api.NewClient(backend.URL, "fixture"), target, DefaultIncidentLookback, false)
	if result.ConnectionBudget.Code != "connection_budget_scope_unverified" || result.ConnectionBudget.Path != "" {
		t.Fatalf("unverified organization budget: %+v", result.ConnectionBudget)
	}
}
