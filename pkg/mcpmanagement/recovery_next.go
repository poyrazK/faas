package mcpmanagement

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func verificationRetry(rollout *RecoveryRolloutReference) *Recovery {
	retry := &Recovery{Action: "retry_read", Tool: "gregale_verify_incident_recovery", ReuseInputs: true}
	if rollout != nil && !rollout.CompletedAt.IsZero() {
		retry.Arguments = map[string]any{"expected_rollout": rollout}
	}
	return retry
}

type verificationRecheckError struct {
	error
	rollout *RecoveryRolloutReference
}

func (e *verificationRecheckError) Unwrap() error { return e.error }

func guardedReadError(output any, err error) error {
	if guarded, ok := output.(*guardedRead); ok && api.TransientReadError(err) {
		if verification, ok := guarded.value.(*RecoveryVerification); ok {
			if rollout := verification.RolloutForResume(); rollout != nil && !rollout.CompletedAt.IsZero() {
				return &verificationRecheckError{error: err, rollout: rollout}
			}
		}
	}
	return err
}

func (out *RecoveryVerification) inconclusiveNextAction(scope appArgs, recapture *Recovery) *Recovery {
	if out.Verdict != "inconclusive" {
		return nil
	}
	if out.RollbackPlanID != "" {
		switch out.Reason {
		case "rollback_pending", "rollback_operation_unavailable", "post_change_window_pending", "insufficient_error_samples", "health_unavailable", "stale_health":
			return verificationRetry(nil)
		}
	}
	switch out.Reason {
	case "change_time_unavailable", "saved_rollout_unconfirmed", "rollout_pending", "rollout_aborted", "rollout_failed":
		if id := out.ChangeDetection.DeploymentToInspect(); validateSegment(id, "deployment_id") == nil {
			return &Recovery{Action: "inspect", Tool: "gregale_get_deployment", Arguments: map[string]any{"deployment_id": id}}
		}
	case "post_change_window_pending", "insufficient_error_samples":
		if rollout := out.RolloutForResume(); rollout != nil && !rollout.CompletedAt.IsZero() {
			return verificationRetry(rollout)
		}
	case "insufficient_traffic", "serving_period_unconfirmed", "serving_releases_changed", "route_evidence_temporarily_unavailable":
		return verificationRetry(out.RolloutForResume())
	case "rollback_failed":
		if op := out.RollbackOperation; op != nil {
			return &Recovery{Action: "inspect", Tool: "gregale_get_rollback", Arguments: map[string]any{
				"app": out.App, "operation_id": op.ID,
			}}
		}
	case "rollback_target_not_serving":
		input := map[string]any{"app": out.App}
		if scope.Environment != "" {
			input["project"], input["environment"] = scope.Project, scope.Environment
		}
		return &Recovery{Action: "refresh", Tool: "gregale_get_health", Arguments: input}
	case "startup_baseline_unavailable", "insufficient_startup_baseline_traffic":
		return recapture
	}
	return nil
}

func (m *management) recoveryRecaptureAction(ctx context.Context, out *RecoveryVerification, scope appArgs, health api.AppHealthResponse) *Recovery {
	if !m.requestReadAllowed(out.App, out.AppID) || !health.Current(time.Now()) || len(health.ServingDeploymentIDs) != 1 {
		return nil
	}
	latency := out.Latency
	regressed := latency.Regressed
	if health.ServingDeploymentIDs[0] != regressed.DeploymentID {
		return nil
	}
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	report, err := m.client.GetAppDebugRouteStartupLatencyComparison(readCtx, out.App, scope.Environment, *out.Route,
		out.StartupGroup, regressed.WindowEnd)
	if err != nil || report.Coverage != "observed_only" || report.Reason != "" ||
		(report.StartupGroup != "" && report.StartupGroup != out.StartupGroup) ||
		report.AppID != out.AppID || report.Scope != out.Scope || report.EnvironmentID != out.EnvironmentID ||
		(scope.Environment != "" && report.ProjectID != out.ProjectID) || !report.WindowEnd.Equal(regressed.WindowEnd) {
		return nil
	}
	finding := report.Latency
	if finding == nil || finding.Route != *out.Route || !validRouteLatencyFinding(*finding, report) ||
		finding.Current.DeploymentID != regressed.DeploymentID ||
		finding.Baseline.DeploymentID != latency.Before.DeploymentID || !finding.Baseline.WindowEnd.Equal(latency.Before.WindowEnd) {
		return nil
	}
	breakdown := finding.StartupBreakdown
	if !validLatencyStartupBreakdown(breakdown, finding.Baseline.RequestCount, finding.Current.RequestCount) {
		return nil
	}
	cohort := selectStartupCohort(out.StartupGroup, breakdown.Warm, breakdown.ColdStart)
	if assessRecoveryLatencyCohort(cohort.Baseline, cohort.Current).Verdict != "still_failing" {
		return nil
	}

	action := captureRouteFinding(scope, *out.Route, RouteFindingWindow{
		WindowEnd: regressed.WindowEnd.UTC().Format(time.RFC3339), ServingDeploymentIDs: []string{regressed.DeploymentID},
		EnvironmentID: out.EnvironmentID,
	})
	action.Arguments["signal"], action.Arguments["startup_group"] = "latency", out.StartupGroup
	return action
}
