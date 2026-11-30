package postgresdiagnosis

import (
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresCapacityPlanFromSnapshot(t *testing.T) {
	const id = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	target := IncidentTarget{App: "checkout", AppID: "app-1", Scope: api.DefaultEnvScope, DatabaseID: id}
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	scenario, err := NewCapacityScenario(4, 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, status, code string
		usable, headroom   int64
		change             func(*api.ManagedPostgresConnectionBudget)
		wrongScope         bool
	}{
		{"12 available", "over_budget", "projected_connection_budget_exceeded", 42, -8, nil, false},
		{"20 available", "within_budget", "projected_connection_budget_no_headroom", 50, 0, nil, false},
		{"25 available", "within_budget", "projected_connection_budget_within", 55, 5, nil, false},
		{"expired", "unknown", "connection_budget_expired", 42, 0, func(b *api.ManagedPostgresConnectionBudget) {
			b.ExpiresAt = now.Format(time.RFC3339Nano)
		}, false},
		{"incomplete", "unknown", "connection_budget_unknown", 42, 0, func(b *api.ManagedPostgresConnectionBudget) {
			b.State, b.Reasons = "unknown", []string{"client_pool_sizes_unknown"}
		}, false},
		{"missing", "unknown", "connection_budget_unavailable", 42, 0, func(b *api.ManagedPostgresConnectionBudget) {
			*b = api.ManagedPostgresConnectionBudget{}
		}, false},
		{"wrong organization", "unknown", "connection_budget_scope_unverified", 42, 0, nil, true},
		{"other reservation limits", "over_budget", "connection_reservation_limits_exceeded", 55, 5, func(b *api.ManagedPostgresConnectionBudget) {
			b.State, b.Model, b.Enforced = "over_budget", "qualified_shared_connection_limits", true
			b.Reasons = []string{"reserved_capacity_exceeds_allocation"}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usable := tc.usable
			budget := api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: id, DatabaseName: "orders", State: "within_budget",
				Model: "canonical_runtime_pools", CheckedAt: now.Add(-time.Second).Format(time.RFC3339Nano), ExpiresAt: now.Add(time.Second).Format(time.RFC3339Nano),
				Demand:   api.ConnectionBudgetDemand{DataAPIWakeEstimate: 29, ControlHeadroom: 1, ModeledPeakConnections: 30},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &usable}, Reasons: []string{}}
			if tc.change != nil {
				tc.change(&budget)
			}
			got, err := planCapacity(target, scenario, budget, !tc.wrongScope, now)
			if err != nil || got.Status != tc.status || got.Code != tc.code || got.AdditionalConnections != 20 || got.NextAction == "" {
				t.Fatalf("capacity plan = %+v (%v)", got, err)
			}
			if tc.status == "unknown" {
				if got.ProjectedConnections != nil || got.ProjectedHeadroom != nil || got.ShortfallConnections != nil {
					t.Fatalf("unknown evidence produced projected totals: %+v", got)
				}
				return
			}
			if got.ConnectionBudget.ExpiresAt == nil || got.ProjectedConnections == nil || *got.ProjectedConnections != 50 ||
				got.ProjectedHeadroom == nil || *got.ProjectedHeadroom != tc.headroom || got.ShortfallConnections == nil ||
				*got.ShortfallConnections != max(int64(0), -tc.headroom) {
				t.Fatalf("incorrect projection: %+v", got)
			}

			overflow, err := NewCapacityScenario(math.MaxInt64, 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := planCapacity(target, overflow, budget, true, now); err == nil {
				t.Fatal("projected count overflow was accepted")
			}
		})
	}
}

func TestPostgresCapacityScenarioRejectsInvalidDemand(t *testing.T) {
	for _, args := range [][2]int64{{0, 5}, {-1, 5}, {4, 0}, {4, api.PostgresPoolMaxAccepted + 1}, {math.MaxInt64, 2}} {
		if _, err := NewCapacityScenario(args[0], args[1]); err == nil {
			t.Fatalf("invalid scenario accepted: %v", args)
		}
	}
}
