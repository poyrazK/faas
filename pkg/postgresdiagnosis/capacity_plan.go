package postgresdiagnosis

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type CapacityScenario struct {
	ExtraInstances        int64 `json:"extra_instances"`
	PoolMax               int64 `json:"pool_max,omitempty"`
	AdditionalConnections int64 `json:"additional_connections,omitempty"`
}

func NewCapacityScenario(extraInstances, poolMax int64) (CapacityScenario, error) {
	if extraInstances < 1 {
		return CapacityScenario{}, api.ErrValidation("extra instances must be positive")
	}
	if poolMax < 1 || poolMax > api.PostgresPoolMaxAccepted {
		return CapacityScenario{}, api.ErrValidation(fmt.Sprintf("pool max must be between 1 and %d", api.PostgresPoolMaxAccepted))
	}
	if extraInstances > math.MaxInt64/poolMax {
		return CapacityScenario{}, api.ErrValidation("additional connection demand exceeds the supported integer range")
	}
	return CapacityScenario{ExtraInstances: extraInstances, PoolMax: poolMax, AdditionalConnections: extraInstances * poolMax}, nil
}

type CapacityPlan struct {
	CapacityScenario
	App                  string                   `json:"app"`
	AppID                string                   `json:"app_id"`
	Scope                string                   `json:"scope"`
	Organization         string                   `json:"organization,omitempty"`
	DatabaseID           string                   `json:"database_id"`
	Database             string                   `json:"database"`
	Status               string                   `json:"status"`
	Code                 string                   `json:"code"`
	Detail               string                   `json:"detail"`
	NextAction           string                   `json:"next_action"`
	CheckedAt            time.Time                `json:"checked_at"`
	ConnectionBudget     IncidentConnectionBudget `json:"connection_budget"`
	PoolSource           string                   `json:"pool_source,omitempty"`
	PoolEvidence         *api.DataAPIPoolEvidence `json:"pool_evidence,omitempty"`
	ProjectedConnections *int64                   `json:"projected_connections,omitempty"`
	ProjectedHeadroom    *int64                   `json:"projected_headroom_connections,omitempty"`
	ShortfallConnections *int64                   `json:"shortfall_connections,omitempty"`
}

// ReadCapacityPlan reads the budget for a previously authorized bound target.
// The scenario describes additional peak instances, including any overlap
// the caller expects on top of the snapshot's modeled demand.
func ReadCapacityPlan(ctx context.Context, client *api.Client, target IncidentTarget, scenario CapacityScenario) (CapacityPlan, error) {
	budget, scopeVerified := readCapacityBudget(ctx, client, target)
	return planCapacity(target, scenario, budget, scopeVerified, time.Now().UTC())
}

func readCapacityBudget(ctx context.Context, client *api.Client, target IncidentTarget) (api.ManagedPostgresConnectionBudget, bool) {
	scopeVerified := target.Organization == ""
	if !scopeVerified {
		db, err := client.GetOrgManagedPostgresDatabase(ctx, target.Organization, target.DatabaseID)
		scopeVerified = err == nil && db.ID == target.DatabaseID && db.Name != ""
	}
	var budget api.ManagedPostgresConnectionBudget
	if scopeVerified {
		budget = readIncidentConnectionBudget(ctx, client, target.DatabaseID)
	}
	return budget, scopeVerified
}

func planCapacity(target IncidentTarget, scenario CapacityScenario, budget api.ManagedPostgresConnectionBudget, scopeVerified bool, now time.Time) (CapacityPlan, error) {
	snapshot := projectIncidentConnectionBudget(target.DatabaseID, budget, scopeVerified, now)
	return assessCapacityPlan(target, scenario, budget.DatabaseName, snapshot, now)
}

func assessCapacityPlan(target IncidentTarget, scenario CapacityScenario, databaseName string, snapshot IncidentConnectionBudget, now time.Time) (CapacityPlan, error) {
	out := CapacityPlan{
		CapacityScenario: scenario, App: target.App, AppID: target.AppID, Scope: target.Scope, Organization: target.Organization,
		DatabaseID: target.DatabaseID, Database: target.DatabaseID, CheckedAt: now, ConnectionBudget: snapshot,
	}
	if snapshot.Model != "" {
		out.Database = databaseName
	}
	if snapshot.HeadroomConnections == nil {
		out.Status, out.Code = "unknown", snapshot.Code
		out.Detail = "A fresh, complete connection budget is needed to assess the proposed peak."
		out.NextAction = snapshot.NextAction
		if out.NextAction == "" {
			out.NextAction = "review_connection_budget_evidence"
		}
		return out, nil
	}
	baseline := *snapshot.ModeledPeakConnections
	if scenario.AdditionalConnections > math.MaxInt64-baseline {
		return CapacityPlan{}, api.ErrValidation("projected connection demand exceeds the supported integer range")
	}
	projected := baseline + scenario.AdditionalConnections
	headroom := *snapshot.UsableConnections - projected
	shortfall := max(int64(0), -headroom)
	out.ProjectedConnections, out.ProjectedHeadroom, out.ShortfallConnections = &projected, &headroom, &shortfall
	switch {
	case shortfall > 0:
		out.Status, out.Code = "over_budget", "projected_connection_budget_exceeded"
		out.Detail = fmt.Sprintf("The proposed peak exceeds the qualified allocation by %d connections.", shortfall)
		out.NextAction = "reduce_pool_size_or_rollout_overlap"
	case snapshot.State == "over_budget":
		out.Status, out.Code = "over_budget", "connection_reservation_limits_exceeded"
		out.Detail = "Existing reservations exceed a qualified allocation limit."
		out.NextAction = "review_capacity_reservations"
	case headroom == 0:
		out.Status, out.Code = "within_budget", "projected_connection_budget_no_headroom"
		out.Detail = "The proposed peak uses the full qualified connection allocation."
		out.NextAction = "review_pool_size_and_rollout_overlap"
	default:
		out.Status, out.Code = "within_budget", "projected_connection_budget_within"
		out.Detail = fmt.Sprintf("The proposed peak leaves %d connections of headroom.", headroom)
		out.NextAction = "review_proposed_rollout"
	}
	return out, nil
}
