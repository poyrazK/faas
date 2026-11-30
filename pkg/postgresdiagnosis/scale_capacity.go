package postgresdiagnosis

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// ScaleCapacityPreview describes incremental connection demand at the proposed
// replica ceiling. The existing budget already accounts for any modeled overlap.
type ScaleCapacityPreview struct {
	CurrentMaxInstances  int `json:"current_max_instances"`
	ProposedMaxInstances int `json:"proposed_max_instances"`
	CapacityFindings
}

func ReadScaleCapacity(ctx context.Context, client *api.Client, target IncidentTarget, plan api.Plan, current, proposed, poolMax int) *ScaleCapacityPreview {
	if proposed <= current || proposed <= 0 {
		return nil
	}
	out := &ScaleCapacityPreview{CurrentMaxInstances: current, ProposedMaxInstances: proposed, CapacityFindings: CapacityFindings{Status: "unknown"}}
	limits, ok := api.LimitsFor(plan)
	if !ok || current <= 0 {
		out.Code, out.Detail, out.NextAction = "replica_ceiling_unverified", "The current effective replica limit is unavailable.", "review_app_scaling_limits"
		return out
	}
	current = min(current, limits.MaxConcurrency)
	if proposed <= current || proposed > limits.MaxConcurrency {
		return nil
	}
	out.CurrentMaxInstances = current
	if target.AppID == "" || target.Scope != api.DefaultEnvScope && (target.ProjectID == "" || target.EnvironmentID == "") {
		out.Code, out.Detail, out.NextAction = "scale_scope_unverified", "The app or environment identity could not be verified.", "refresh_scale_preview"
		return out
	}

	ctx, cancel := context.WithTimeout(ctx, api.DataAPIConnectionBudgetReadTimeout)
	defer cancel()
	databases, unavailable := readBoundCapacityDatabases(ctx, client, target)
	if unavailable.Code != "" {
		out.CapacityFindings = unavailable
		return out
	}
	if len(databases) == 0 {
		return nil
	}
	findings := make([]CapacityPlan, 0, len(databases))
	for _, item := range databases {
		finding := readScaleCapacityFinding(ctx, client, target, item, int64(proposed-current), poolMax)
		if finding.Code == "projected_connection_budget_exceeded" {
			finding.NextAction = "reduce_replica_limit_or_postgres_pool_max"
		}
		findings = append(findings, finding)
	}
	out.CapacityFindings = summarizeCapacityFindings("scale", findings)
	if !slices.ContainsFunc(findings, func(f CapacityPlan) bool { return f.Code != "postgres_pool_max_unknown" }) {
		out.Code, out.Detail, out.NextAction = "postgres_pool_max_unknown", "Supply the total PostgreSQL pool cap per replica for each bound database to estimate the impact.", "provide_postgres_pool_max"
	}
	return out
}

func readScaleCapacityFinding(ctx context.Context, client *api.Client, target IncidentTarget, item api.AppResourceInventoryItem, extra int64, poolMax int) CapacityPlan {
	var evidence *api.DataAPIPoolEvidence
	poolSource := "operator_override"
	if poolMax == 0 {
		var code, detail string
		evidence, code, detail = readScalePoolEvidence(ctx, client, target, item)
		if code != "" {
			finding := unprojectedCapacityFinding(target, item, CapacityScenario{ExtraInstances: extra}, code, detail, "provide_postgres_pool_max")
			finding.PoolEvidence = evidence
			return finding
		}
		poolMax, poolSource = evidence.PoolMax, evidence.Source
	}
	scenario, err := NewCapacityScenario(extra, int64(poolMax))
	if err != nil {
		return unprojectedCapacityFinding(target, item, CapacityScenario{ExtraInstances: extra}, "postgres_pool_max_unknown",
			"Supply a valid pool cap per replica to estimate the additional demand.", "provide_postgres_pool_max")
	}
	finding := readBoundCapacityFinding(ctx, client, target, scenario, item, ReadCapacityPlan)
	if evidence != nil && !time.Now().Before(*evidence.ExpiresAt) {
		return unprojectedCapacityFinding(target, item, CapacityScenario{ExtraInstances: extra}, "data_api_pool_evidence_expired",
			"The serving replicas' pool evidence expired during the preview.", "provide_postgres_pool_max")
	}
	finding.PoolSource, finding.PoolEvidence = poolSource, evidence
	return finding
}

func readScalePoolEvidence(ctx context.Context, client *api.Client, target IncidentTarget, item api.AppResourceInventoryItem) (*api.DataAPIPoolEvidence, string, string) {
	if item.Binding.Access != "data_api" {
		return nil, "postgres_pool_max_unknown", "Supply the total pool cap per replica for this database. Automatic detection uses managed Data API runtime reports."
	}
	if item.Binding.State != "ready" || item.Binding.RotationPending {
		return nil, "data_api_pool_binding_unverified", "A ready Data API binding without a credential transition is needed."
	}
	e, err := client.GetDataAPIPoolEvidence(ctx, target.App, target.Scope, item.Binding.ID)
	if err != nil || e.Version != 1 || e.AppID != target.AppID || e.Scope != target.Scope || e.ProjectID != target.ProjectID ||
		e.EnvironmentID != target.EnvironmentID || e.BindingID != item.Binding.ID || e.DatabaseID != item.ID || e.Source != api.DataAPIPoolEvidenceSource ||
		e.DeploymentID != "" && uuid.Validate(e.DeploymentID) != nil {
		return nil, "data_api_pool_evidence_unavailable", "Could not read pool evidence for the selected app, environment, and binding."
	}
	if e.Status == "unknown" && e.PoolMax == 0 && e.ObservedReplicas == 0 && e.ObservedAt == nil && e.ExpiresAt == nil {
		switch e.Code {
		case "data_api_pool_binding_unverified":
			return &e, e.Code, "The database binding is in transition or multiple runtime bindings use this database."
		case "data_api_pool_serving_release_unverified":
			return &e, e.Code, "A single serving Data API release is needed to resolve the pool cap."
		case "data_api_pool_configuration_unverified":
			return &e, e.Code, "The pool configuration cannot be confirmed from the serving replicas."
		case "data_api_pool_observations_incomplete":
			return &e, e.Code, "Fresh pool reports are missing for one or more serving replicas."
		case "data_api_pool_observations_conflict":
			return &e, e.Code, "Serving replicas report different pool caps."
		}
	}
	now := time.Now()
	if e.Status != "observed" || e.Code != "data_api_pool_observed" || e.PoolMax < 1 || e.PoolMax > api.DataAPIMaxPoolConnections ||
		e.ObservedReplicas < 1 || e.ObservedReplicas > api.DataAPIConnectionBudgetMaxCount || e.DeploymentID == "" || e.ObservedAt == nil || e.ExpiresAt == nil ||
		e.ObservedAt.IsZero() || now.Before(*e.ObservedAt) || !e.ExpiresAt.After(*e.ObservedAt) || e.ExpiresAt.Sub(*e.ObservedAt) > api.DataAPIConnectionBudgetMaxAge {
		return nil, "data_api_pool_evidence_unavailable", "The pool report did not match the supported evidence format."
	}
	if !now.Before(*e.ExpiresAt) {
		return nil, "data_api_pool_evidence_expired", "The serving replicas' pool evidence has expired."
	}
	return &e, "", ""
}
