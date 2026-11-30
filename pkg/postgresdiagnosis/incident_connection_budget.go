package postgresdiagnosis

import (
	"context"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type IncidentConnectionBudget struct {
	IncidentEvidence
	Scope                  string     `json:"scope"`
	State                  string     `json:"state,omitempty"`
	Model                  string     `json:"model,omitempty"`
	Enforced               *bool      `json:"enforced,omitempty"`
	ModeledPeakConnections *int64     `json:"modeled_peak_connections,omitempty"`
	UsableConnections      *int64     `json:"usable_connections,omitempty"`
	HeadroomConnections    *int64     `json:"headroom_connections,omitempty"`
	CheckedAt              *time.Time `json:"checked_at,omitempty"`
	ExpiresAt              *time.Time `json:"expires_at,omitempty"`
	Reasons                []string   `json:"reasons,omitempty"`
	NextAction             string     `json:"next_action,omitempty"`
}

func readIncidentConnectionBudget(ctx context.Context, client *api.Client, databaseID string) api.ManagedPostgresConnectionBudget {
	budget, err := client.GetManagedPostgresConnectionBudget(ctx, databaseID)
	if err != nil {
		return api.ManagedPostgresConnectionBudget{}
	}
	return budget
}

func projectIncidentConnectionBudget(databaseID string, budget api.ManagedPostgresConnectionBudget, scopeVerified bool, now time.Time) IncidentConnectionBudget {
	if !scopeVerified {
		return IncidentConnectionBudget{IncidentEvidence: IncidentEvidence{
			Status: "unavailable", Code: "connection_budget_scope_unverified",
		}, Scope: "database_wide"}
	}
	view := IncidentConnectionBudget{IncidentEvidence: IncidentEvidence{
		Status: "unavailable", Code: "connection_budget_unavailable",
		Path: "/v1/postgres/databases/" + url.PathEscape(databaseID) + "/connection-budget",
	}, Scope: "database_wide"}

	if databaseID == "" || budget.DatabaseID != databaseID || budget.Version != 1 {
		return view
	}
	checked, checkedErr := time.Parse(time.RFC3339Nano, budget.CheckedAt)
	expires, expiresErr := time.Parse(time.RFC3339Nano, budget.ExpiresAt)
	if checkedErr != nil || expiresErr != nil || checked.IsZero() || checked.After(now) ||
		!expires.After(checked) || expires.Sub(checked) > api.DataAPIConnectionBudgetMaxAge {
		return view
	}
	if !now.Before(expires) {
		view.Status, view.Code, view.NextAction = "stale", "connection_budget_expired", "refresh_connection_budget"
		view.CheckedAt, view.ExpiresAt = &checked, &expires
		return view
	}
	if !api.ValidManagedPostgresConnectionBudget(budget, now) {
		return view
	}

	view.CheckedAt, view.ExpiresAt = &checked, &expires
	view.State, view.Model, view.Enforced = budget.State, budget.Model, &budget.Enforced
	view.ModeledPeakConnections, view.UsableConnections = &budget.Demand.ModeledPeakConnections, budget.Capacity.UsableConnections
	view.Reasons = budget.Reasons
	if budget.State == "unknown" {
		view.Status, view.Code, view.NextAction = "unknown", "connection_budget_unknown", "review_connection_budget_evidence"
		return view
	}

	view.Status, view.Code = "observed", "connection_budget_within"
	headroom := *view.UsableConnections - *view.ModeledPeakConnections
	view.HeadroomConnections = &headroom
	switch {
	case headroom < 0:
		view.Code, view.NextAction = "connection_budget_exceeded", "review_connection_pools_and_rollout"
		if budget.Enforced {
			view.NextAction = "review_capacity_reservations"
		}
	case budget.State == "over_budget":
		// Qualified admission also covers replication slots, senders and
		// workers. A positive connection balance can still be over budget.
		view.Code, view.NextAction = "connection_reservation_limits_exceeded", "review_capacity_reservations"
	case headroom == 0:
		view.Code, view.NextAction = "connection_budget_no_headroom", "review_connection_pools_and_rollout"
		if budget.Enforced {
			view.NextAction = "review_capacity_reservations"
		}
	}
	return view
}

func (b IncidentConnectionBudget) rolloutFinding() string {
	switch b.Code {
	case "connection_budget_exceeded":
		if b.Enforced != nil && *b.Enforced {
			return "Reserved connections exceed the qualified allocation. Review existing reservations before a rollout."
		}
		return "Modeled peak connection demand exceeds the qualified allocation. Review pool sizes, instance limits, and deployment overlap before a rollout."
	case "connection_budget_no_headroom":
		return "The connection budget has zero headroom. Review existing demand before adding a binding or rolling out more instances."
	case "connection_reservation_limits_exceeded":
		return "The admission ledger reports an allocation limit exceeded. Inspect capacity reservations before adding demand."
	default:
		return ""
	}
}
