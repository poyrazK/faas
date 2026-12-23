// adr: 20261103202626
package mcpmanagement

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
	"github.com/onebox-faas/faas/pkg/comparisonadvance"
)

// Verification describes an obligation, or a dated observation of that
// obligation. Mutation recovery and verification are deliberately independent.
type Verification struct {
	Status    string              `json:"status"`
	Goal      string              `json:"goal"`
	Placement *releasePlacement   `json:"placement,omitempty"`
	Checks    []verificationCheck `json:"checks"`
	Next      *Recovery           `json:"next,omitempty"`
	CheckedAt *time.Time          `json:"checked_at,omitempty"`
}

// Placement describes the observed traffic assignment. A live candidate
// with zero traffic can be staged even when promotion evidence is missing.
type releasePlacement struct {
	State          string `json:"state"`
	DeploymentID   string `json:"deployment_id"`
	TrafficPercent int    `json:"traffic_percent"`
	Summary        string `json:"summary"`
}

type verificationCheck struct {
	Criterion  string `json:"criterion"`
	Status     string `json:"status"`
	ResourceID string `json:"resource_id,omitempty"`
	Reason     string `json:"reason"`
}

// Targets are reconstructed from journaled native receipts. Cached health is
// never journaled as a lasting claim of success.
type verificationTarget struct {
	previousID, releaseMode                                      string
	baseline                                                     *releaseBaseline
	expiresAt                                                    time.Time
	planID, app, appID, scope, project, projectID, environmentID string
	wakeID, deploymentID                                         string
	scalingRequestID                                             string
	scalingPlan                                                  *releasePlan
	revision                                                     int64
}

func (m *management) planVerification(p *releasePlan) (Verification, verificationTarget) {
	v := Verification{Status: "unknown", Goal: "manual_review", Checks: []verificationCheck{}}
	t := verificationTarget{planID: p.ID, app: p.App, appID: p.AppID, scope: p.Scope, project: p.Project, projectID: p.ProjectID, environmentID: p.EnvironmentID}
	var receipt struct {
		Deployment deploymentView `json:"deployment"`
		Result     struct {
			WakeID string `json:"wake_id"`
		} `json:"result"`
	}
	if p.localReceipt != nil {
		raw, _ := json.Marshal(p.localReceipt)
		_ = json.Unmarshal(raw, &receipt)
	}
	t.wakeID = receipt.Result.WakeID
	if p.configReceipt != nil {
		t.revision = p.configReceipt.ConfigChange.Revision
	}
	deployment := receipt.Deployment
	if p.result != nil {
		deployment = projectDeployment(*p.result)
	}
	if p.promoted != nil {
		deployment = projectDeployment(*p.promoted)
	}
	if t.appID == "" {
		t.appID = deployment.AppID // a local plan may have created its app
	}
	t.deploymentID = deployment.ID
	if p.comparableRelease() && t.deploymentID != "" && !promotionServingMatches(p.ExpectedCurrentID, t.deploymentID) {
		t.previousID, t.releaseMode, t.baseline, t.expiresAt = p.ExpectedCurrentID, p.RolloutMode, p.RequestBaseline, p.ExpiresAt
	}
	switch {
	case p.Action == "service_abort":
		// An abort's target is the candidate being stopped. Bringing that
		// candidate to serving readiness would verify the opposite intent.
		v.Checks = []verificationCheck{{"service_abort_recovery", "unknown", deployment.ID, "inspect_reverse_handoff_and_predecessor_evidence"}}
	case t.wakeID != "":
		v.Status, v.Goal = "required", "restart_processing_and_health"
		v.Checks = []verificationCheck{{"restart_processed", "required", t.wakeID, "accepted_restart_requires_observation"}, {"fresh_app_health", "required", t.appID, "health_after_restart_required"}}
	case t.deploymentID != "":
		v.Status, v.Goal = "required", "release_readiness"
		v.Checks = []verificationCheck{{"release_ready", "required", t.deploymentID, "exact_deployment_requires_observation"}}
	case p.Operation != nil && p.Operation.Kind == "scale" && p.Operation.ScalingBefore != nil:
		v.Status, v.Goal = "required", "scaling_configuration"
		t.scalingRequestID = scalingRequestID(p)
		// Copy only immutable review data; native reads happen after unlocking.
		plan := *p
		operation := *p.Operation
		plan.Operation = &operation
		t.scalingPlan = &plan
		v.Checks = []verificationCheck{{"scaling_committed", "required", t.scalingRequestID, "exact_request_and_current_configuration_require_observation"}}
	case p.localReceipt != nil && p.Operation != nil && p.Operation.Kind == "env":
		v.Status, v.Goal = "not_required", "configuration_commit"
		v.Checks = []verificationCheck{{"configuration_committed", "verified", "", "native_commit_receipt_without_requested_restart"}}
	}
	if v.Status == "required" {
		r := m.recoveryTool(Recovery{Action: "inspect"}, "gregale_verify_plan", map[string]any{"plan_id": p.ID})
		v.Next = &r
	}
	return v, t
}

func (m *management) verifyPlan(ctx context.Context, args planLookupArgs) (any, error) {
	// Snapshot the exact targets while holding the plan lock, then release it
	// before native reads so polling never holds up mutations or revocation.
	m.mu.Lock()
	p := m.plans[args.PlanID]
	if p == nil {
		m.mu.Unlock()
		return m.getPlan(ctx, args) // whole-environment plans retain manual review
	}
	if time.Now().After(p.ExpiresAt) {
		m.mu.Unlock()
		return nil, invalid("invalid_plan", "verification requires an unexpired plan from this connection")
	}
	if !p.attempted && p.localReceipt == nil && p.result == nil && p.configReceipt == nil && p.failure == nil {
		// Nothing was applied, so there is nothing to observe yet. A new
		// app's plan has no app either, and verification answered "no such
		// application resource".
		m.mu.Unlock()
		return m.getPlan(ctx, args)
	}
	r := m.recoverableReceipt(p)
	v, target := m.planVerification(p)
	m.mu.Unlock()
	if err := m.authorizeVerification(ctx, target); err != nil {
		return nil, err
	}
	var err error
	switch v.Goal {
	case "restart_processing_and_health":
		v, err = m.verifyRestart(ctx, target, v)
	case "release_readiness":
		v, r.ReleaseComparison, err = m.verifyRelease(ctx, target, v)
	case "scaling_configuration":
		v, err = m.verifyScaling(ctx, target, v)
	}
	if err != nil {
		return nil, err
	}
	// Authorization, immutable app/environment identity and cancellation must
	// still hold after the last evidence read, including on local connections.
	if err := m.authorizeVerification(ctx, target); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	v.CheckedAt = &now
	switch {
	case v.Status == "verified" || v.Status == "failed" || v.Status == "blocked" || v.Status == "not_required":
		v.Next = nil
	case awaitsActiveCheck(v):
		// Re-reading cannot change this answer; next is the active check.
	case v.Next != nil:
		seconds := int64(2)
		v.Next.AfterSeconds = &seconds
	}
	r.Verification = &v
	return r, nil
}

func (m *management) authorizeVerification(ctx context.Context, t verificationTarget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	args := appArgs{App: t.app, Project: t.project, Environment: namedScope(t.scope)}
	if err := m.authorizeArgs(ctx, args); err != nil {
		return err
	}
	app, env, err := m.appEnvironment(ctx, t.app, t.project, namedScope(t.scope), false)
	if err != nil {
		return err
	}
	if t.appID == "" || app.ID != t.appID || app.Slug != t.app || env.ID != t.environmentID || env.ProjectID != t.projectID {
		return invalid("app_access_denied", "verification target identity changed; inspect current state")
	}
	return nil
}

func (m *management) verifyRestart(ctx context.Context, t verificationTarget, v Verification) (Verification, error) {
	value, err := m.getRestart(ctx, restartStatusArgs{App: t.app, WakeID: t.wakeID})
	if err != nil {
		return v, err
	}
	restart := value.(api.RuntimeConfigRestartStatusResponse)
	v.Status, v.Checks[0].Status = "pending", "pending"
	v.Checks[0].Reason = "restart_processing_pending"
	switch restart.Status {
	case "failed":
		v.Status, v.Checks[0].Status, v.Checks[0].Reason = "failed", "failed", "restart_processing_failed"
		return v, nil
	case "queued", "retrying", "running":
		return v, nil
	case "completed":
		if restart.CompletedAt == nil || restart.CompletedAt.IsZero() || restart.CompletedAt.After(time.Now()) {
			return v, invalid("invalid_response", "completed restart lacks a valid completion time")
		}
	default:
		return v, invalid("invalid_response", "restart status is unknown")
	}
	v.Checks[0].Status, v.Checks[0].Reason = "verified", "restart_processing_completed"
	return m.verifyRestartHealth(ctx, t, v, *restart.CompletedAt)
}

func (m *management) verificationConfigCurrent(ctx context.Context, t verificationTarget) (bool, error) {
	if t.revision == 0 {
		return true, nil
	}
	revision, err := m.configRevision(ctx, t.app, t.scope)
	return revision == t.revision, err
}

func (m *management) verifyRestartHealth(ctx context.Context, t verificationTarget, v Verification, completed time.Time) (Verification, error) {
	if err := m.authorizeVerification(ctx, t); err != nil {
		return v, err
	}
	current, err := m.verificationConfigCurrent(ctx, t)
	if err != nil {
		return v, err
	}
	if !current {
		v.Status, v.Checks[1].Status, v.Checks[1].Reason = "blocked", "blocked", "configuration_changed_since_apply"
		return v, nil
	}
	health, err := m.scopedHealth(ctx, appArgs{App: t.app})
	if err != nil {
		return v, err
	}
	if health.AppID != t.appID || health.ProjectID != "" || health.EnvironmentID != "" {
		return v, invalid("invalid_response", "restart health identity differs from the reviewed app")
	}
	current, err = m.verificationConfigCurrent(ctx, t)
	if err != nil {
		return v, err
	}
	if !current {
		v.Status, v.Checks[1].Status, v.Checks[1].Reason = "blocked", "blocked", "configuration_changed_during_verification"
		return v, nil
	}
	v = assessRestartHealth(v, health, completed)
	if v.Status == "unknown" && restartHealthPlanRestricted(health, completed) {
		v = m.awaitActiveCheck(v, 1, t, health.LatestDeploymentID)
	}
	return v, nil
}

func restartHealthPlanRestricted(health api.AppHealthResponse, completed time.Time) bool {
	evaluated, err := time.Parse(time.RFC3339Nano, health.EvaluatedAt)
	return health.LatestDeploymentID != "" && err == nil && !evaluated.Before(completed) && watchedHealthPlanRestricted(health, health.LatestDeploymentID, time.Now())
}

// awaitActiveCheck ends verification for health the plan cannot observe
// (ADR-20261103202626, amendment 2026-12-10). It never reports "verified":
// next is an active GET on the exact deployment, not another poll.
func (m *management) awaitActiveCheck(v Verification, check int, t verificationTarget, deploymentID string) Verification {
	v.Status, v.Checks[check].Status, v.Checks[check].Reason = "unknown", "unknown", reasonRequestHealthPlanRestricted
	args := map[string]any{"app": t.app, "deployment_id": deploymentID}
	if scope := namedScope(t.scope); scope != "" {
		args["project"], args["environment"] = t.project, scope
	}
	r := m.recoveryTool(Recovery{Action: "inspect"}, "gregale_verify_application_response", args)
	v.Next = &r
	return v
}

func awaitsActiveCheck(v Verification) bool {
	for _, c := range v.Checks {
		if c.Reason == reasonRequestHealthPlanRestricted {
			return true
		}
	}
	return false
}

func assessRestartHealth(v Verification, health api.AppHealthResponse, completed time.Time) Verification {
	evaluated, parseErr := time.Parse(time.RFC3339Nano, health.EvaluatedAt)
	v.Status, v.Checks[1].Status, v.Checks[1].Reason = "unknown", "unknown", "fresh_post_restart_health_unconfirmed"
	if health.LatestDeploymentID != "" && parseErr == nil && !evaluated.Before(completed) && watchedHealthFresh(health, health.LatestDeploymentID, time.Now()) {
		v.Status, v.Checks[1].Status, v.Checks[1].Reason = "verified", "verified", "fresh_post_restart_app_health"
	} else if health.Status == "unhealthy" && parseErr == nil && !evaluated.Before(completed) && health.ValidForSeconds > 0 && !evaluated.After(time.Now()) && time.Since(evaluated) <= min(time.Duration(health.ValidForSeconds)*time.Second, api.AppHealthEvidenceMaxAge) {
		v.Status, v.Checks[1].Status, v.Checks[1].Reason = "failed", "failed", "post_restart_app_unhealthy"
	}
	return v
}

func (m *management) verifyRelease(ctx context.Context, t verificationTarget, v Verification) (Verification, *releaseComparison, error) {
	if err := validateSegment(t.deploymentID, "deployment_id"); err != nil {
		return v, nil, err
	}
	out, err := m.readRolloutSnapshot(ctx, waitArgs{App: t.app, Project: t.project, Environment: namedScope(t.scope), DeploymentID: t.deploymentID}, false)
	if err != nil {
		return v, nil, err
	}
	if out.AppID != t.appID || out.EnvironmentID != t.environmentID || out.ProjectID != t.projectID {
		return v, nil, invalid("app_access_denied", "rollout no longer belongs to the reviewed app and environment")
	}
	v.Status, v.Checks[0].Status, v.Checks[0].Reason = "pending", "pending", "exact_release_readiness_unconfirmed"
	switch {
	case out.Failed:
		v.Status, v.Checks[0].Status, v.Checks[0].Reason = "failed", "failed", "release_or_build_failed"
	case out.Completed:
		v.Status, v.Checks[0].Status, v.Checks[0].Reason = "verified", "verified", out.CompletionBasis
	case out.Live && out.Deployment.TrafficPercent == 0 && out.Mode == api.ExecutionModeRequest:
		v.Status, v.Checks[0].Status, v.Checks[0].Reason = "blocked", "blocked", "explicit_promotion_required"
		v.Placement = &releasePlacement{
			State: "staged", DeploymentID: t.deploymentID, TrafficPercent: 0,
			Summary: "Staging at zero traffic is confirmed. Serving readiness is blocked. Promotion requires separate evidence and explicit approval.",
		}
	case out.RequestHealthUnobservable:
		v = m.awaitActiveCheck(v, 0, t, t.deploymentID)
	}
	if out.Mode == api.ExecutionModeWorker {
		v.Goal = "worker_generation_residency"
	}
	return v, m.compareVerifiedRelease(ctx, t, out), nil
}

func (m *management) addToolVerification(name string, args any, data json.RawMessage) (json.RawMessage, error) {
	// Task execution retains its native intent/operation receipt; generic plan
	// verification cannot describe or certify that separate execution authority.
	if name == "gregale_apply_task_tool_retire" {
		return bindTaskRetirementReceipt(args, data)
	}
	if name == "gregale_apply_task_tool_quarantine" {
		return bindTaskQuarantineReceipt(args, data)
	}
	if name == "gregale_apply_task_tool_restore" {
		return bindTaskRestoreReceipt(args, data)
	}
	if name == "gregale_apply_task_tool_deploy" {
		return bindTaskExecutionReceipt(args, data)
	}
	if !isApplyTool(name) {
		return data, nil
	}
	var lookup planLookupArgs
	raw, _ := json.Marshal(args)
	_ = json.Unmarshal(raw, &lookup)
	v := Verification{Status: "unknown", Goal: "manual_review", Checks: []verificationCheck{}}
	m.mu.Lock()
	if p := m.plans[lookup.PlanID]; p != nil {
		v, _ = m.planVerification(p)
	}
	m.mu.Unlock()
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, invalid("invalid_response", "apply result must be an object")
	}
	if name == applyCanaryAdvanceTool {
		var out comparisonadvance.Observation
		if err := json.Unmarshal(fields["comparison_advance"], &out); err != nil || out.Receipt.AuditID == "" {
			return nil, invalid("invalid_response", "comparison advance receipt is missing")
		}
		v = comparisonAdvanceVerification(out)
	}
	if name == applyCanaryAbortTool {
		var receipt comparisonabort.Observation
		if err := json.Unmarshal(fields["comparison_abort"], &receipt); err != nil || receipt.Receipt.AuditID == "" {
			return nil, invalid("invalid_response", "comparison abort receipt is missing")
		}
		v = comparisonAbortVerification(receipt)
	}
	fields["verification"], _ = json.Marshal(v)
	out, err := json.Marshal(fields)
	if err != nil || len(out) > maxResultBytes {
		return nil, invalid("response_too_large", "verification exceeds the MCP output bound")
	}
	return out, nil
}
