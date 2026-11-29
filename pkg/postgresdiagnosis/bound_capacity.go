package postgresdiagnosis

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type CapacityFindings struct {
	Status     string         `json:"status"`
	Code       string         `json:"code"`
	Detail     string         `json:"detail"`
	NextAction string         `json:"next_action,omitempty"`
	Databases  []CapacityPlan `json:"databases,omitempty"`
}

func readBoundCapacityDatabases(ctx context.Context, client *api.Client, target IncidentTarget) ([]api.AppResourceInventoryItem, CapacityFindings) {
	var environment string
	if target.Scope != api.DefaultEnvScope {
		environment = target.Scope
	}
	const kind = "databases"
	page, err := client.GetAppResourceInventory(ctx, target.App, kind, environment, api.AppResourceInventoryMaxPage, 0)
	if err != nil || page.SchemaVersion != 1 || page.Kind != kind || page.AppID != target.AppID || page.Scope != target.Scope ||
		page.ProjectID != target.ProjectID || page.EnvironmentID != target.EnvironmentID || page.Offset != 0 || page.Items == nil ||
		len(page.Items) > api.AppResourceInventoryMaxPage || page.Total < int64(len(page.Items)) {
		return nil, CapacityFindings{Status: "unknown", Code: "postgres_bindings_unverified",
			Detail: "PostgreSQL bindings could not be verified for this app and environment.", NextAction: "review_postgres_bindings"}
	}
	if page.HasMore || page.NextOffset != nil || page.Total > int64(len(page.Items)) {
		return nil, CapacityFindings{Status: "unknown", Code: "postgres_bindings_incomplete",
			Detail: "The bound database inventory exceeds the preview limit.", NextAction: "preview_capacity_for_each_database"}
	}
	// Migration bindings are for administrative work. Session bindings have a
	// database-wide role ceiling already accounted for in the budget.
	databases := make([]api.AppResourceInventoryItem, 0, len(page.Items))
	positions := map[string]int{}
	for _, item := range page.Items {
		binding := item.Binding
		if uuid.Validate(item.ID) != nil || !api.ValidManagedPostgresDatabaseName(item.Name) || item.AppID != target.AppID || item.Scope != target.Scope ||
			binding == nil || binding.ID == "" || binding.DatabaseID != item.ID || binding.AppID != target.AppID || binding.Scope != target.Scope || binding.State == "" || binding.Access == "" {
			return nil, CapacityFindings{Status: "unknown", Code: "postgres_bindings_unverified",
				Detail: "PostgreSQL bindings could not be verified for this app and environment.", NextAction: "review_postgres_bindings"}
		}
		switch binding.Access {
		case "migration", "session":
			continue
		}
		if index, seen := positions[item.ID]; seen {
			// Report a transition if any of the runtime bindings is unsettled.
			if binding.State != "ready" {
				databases[index] = item
			}
			continue
		}
		positions[item.ID] = len(databases)
		databases = append(databases, item)
	}
	return databases, CapacityFindings{}
}

func readBoundCapacityFinding(ctx context.Context, client *api.Client, target IncidentTarget, scenario CapacityScenario, item api.AppResourceInventoryItem,
	read func(context.Context, *api.Client, IncidentTarget, CapacityScenario) (CapacityPlan, error)) CapacityPlan {
	target.DatabaseID = item.ID
	var finding CapacityPlan
	var err error
	if item.Binding.State == "ready" {
		finding, err = read(ctx, client, target, scenario)
	}
	if finding.Status == "" || err != nil {
		finding = unprojectedCapacityFinding(target, item, scenario, "postgres_binding_unverified",
			"A ready binding is needed to assess the proposed peak.", "review_postgres_bindings")
	}
	if finding.Database == item.ID {
		finding.Database = item.Name
	}
	return finding
}

func unprojectedCapacityFinding(target IncidentTarget, item api.AppResourceInventoryItem, scenario CapacityScenario, code, detail, nextAction string) CapacityPlan {
	return CapacityPlan{CapacityScenario: scenario, App: target.App, AppID: target.AppID, Scope: target.Scope, Organization: target.Organization,
		DatabaseID: item.ID, Database: item.Name, CheckedAt: time.Now().UTC(), Status: "unknown", Code: code, Detail: detail, NextAction: nextAction,
		ConnectionBudget: IncidentConnectionBudget{IncidentEvidence: IncidentEvidence{Status: "unavailable", Code: code}, Scope: "database_wide"}}
}

func summarizeCapacityFindings(kind string, databases []CapacityPlan) CapacityFindings {
	out := CapacityFindings{Databases: databases}
	switch {
	case slices.ContainsFunc(databases, func(p CapacityPlan) bool { return p.Status == "over_budget" }):
		out.Status, out.Code, out.Detail = "over_budget", kind+"_capacity_over_budget", "At least one database exceeds a reviewed capacity limit."
		out.NextAction = "review_database_capacity_findings"
	case slices.ContainsFunc(databases, func(p CapacityPlan) bool { return p.Status == "unknown" }):
		out.Status, out.Code, out.Detail = "unknown", kind+"_capacity_unknown", "PostgreSQL capacity could not be determined for every bound database."
		out.NextAction = "review_database_capacity_findings"
	default:
		out.Status, out.Code, out.Detail = "within_budget", kind+"_capacity_within_budget", "The modeled additional demand fits the reviewed PostgreSQL budgets."
	}
	return out
}
