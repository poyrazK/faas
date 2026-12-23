package mcpmanagement

import (
	"context"
	"math"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Retain only the scoped aggregate already read during review. The original
// sample must survive a reconnect and must never be replaced by a later poll.
type releaseBaseline struct {
	Healthy  bool                `json:"healthy"`
	Requests recoveryObservation `json:"requests"`
}

func (p *releasePlan) comparableRelease() bool {
	return (p.Action == "deploy" && p.RolloutMode == api.ExecutionModeRequest ||
		p.Action == "workload_rollout" && p.RolloutMode == api.ExecutionModeService) &&
		p.review != nil && p.review.AppID == p.AppID && p.review.EnvironmentID == p.EnvironmentID &&
		p.review.ProjectID == p.ProjectID && normalizedScope(p.review.Scope) == p.Scope &&
		len(p.review.ServingDeploymentIDs) == 1 && p.review.ServingDeploymentIDs[0] == p.ExpectedCurrentID &&
		validateSegment(p.ExpectedCurrentID, "deployment_id") == nil
}

func (p *releasePlan) captureReleaseBaseline(h api.AppHealthResponse, now time.Time) *releaseBaseline {
	if !p.comparableRelease() || h.AppID != p.AppID || h.ProjectID != p.ProjectID || h.EnvironmentID != p.EnvironmentID ||
		h.Scope != p.Scope || !watchedHealthCurrent(h, p.ExpectedCurrentID, now) {
		return nil
	}
	obs := observeRecoveryRequests(h, now)
	if obs == nil {
		return nil
	}
	return &releaseBaseline{Healthy: h.Status == "healthy", Requests: *obs}
}

// The verdict describes the comparison alone. Readiness, approval, and
// mutation recovery keep their own independent receipt fields.
type releaseComparison struct {
	NativeWatch    *releaseWatchEvidence `json:"native_watch,omitempty"`
	Verdict        string                `json:"verdict"`
	Recommendation string                `json:"recommendation"`
	Reason         string                `json:"reason"`
	PreviousID     string                `json:"previous_deployment_id"`
	CandidateID    string                `json:"candidate_deployment_id"`
	Baseline       *releaseBaseline      `json:"baseline,omitempty"`
	Candidate      *recoveryObservation  `json:"candidate,omitempty"`
	ServingSince   *time.Time            `json:"serving_since,omitempty"`
	RateChange     *float64              `json:"error_rate_change_percentage_points,omitempty"`
	RetryAt        *time.Time            `json:"retry_at,omitempty"`
	Next           *Recovery             `json:"next,omitempty"`
	Review         *reviewToolInputs     `json:"review,omitempty"`
}

func (c *releaseComparison) decision(verdict, recommendation, reason string) *releaseComparison {
	c.Verdict, c.Recommendation, c.Reason = verdict, recommendation, reason
	return c
}

func (m *management) compareVerifiedRelease(ctx context.Context, t verificationTarget, out watchRolloutResult) *releaseComparison {
	if t.previousID == "" {
		return nil
	}
	c := &releaseComparison{PreviousID: t.previousID, CandidateID: t.deploymentID}
	if b := t.baseline; b != nil && b.Requests.valid() && len(b.Requests.ServingDeploymentIDs) == 1 && b.Requests.ServingDeploymentIDs[0] == t.previousID {
		// Derive the rate from the counts, including for restored plans.
		baseline := *b
		baseline.Requests.setRate()
		c.Baseline = &baseline
	}
	// The native watch may already have initiated recovery. Never propose
	// a second rollback from a shorter local sample.
	if decision := out.rolloutDecision; decision != nil && api.PostReleaseRolloutRule(decision.Rule) {
		return c.nativeDecision(decision, out.CheckedAt)
	}
	h := out.Health
	switch {
	case out.Mode != t.releaseMode || h.LatestDeploymentID != t.deploymentID || out.Deployment.Status == "superseded":
		return c.decision("inconclusive", "inspect", "release_changed")
	case out.Failed:
		return c.decision("failed", "hold", "candidate_failed")
	case !out.Live:
		return c.decision("inconclusive", "wait", "candidate_not_live")
	case out.Mode == api.ExecutionModeRequest && out.Deployment.TrafficPercent == 0:
		return m.compareStagedRelease(ctx, t, out, c)
	case out.Deployment.TrafficPercent != 100 || out.Deployment.RolloutState != "complete":
		return c.decision("inconclusive", "wait", "rollout_incomplete")
	case !watchedHealthCurrent(h, t.deploymentID, out.CheckedAt):
		return c.decision("inconclusive", "inspect", "candidate_health_unconfirmed")
	case c.Baseline == nil:
		return c.decision("inconclusive", "inspect", "baseline_unavailable")
	case c.Baseline.Requests.RequestCount < api.AppHealthMinRequests:
		return c.decision("inconclusive", "inspect", "insufficient_baseline_traffic")
	}

	// Confirm full traffic again after reading health. A renewed promotion
	// restarts the five-minute observation even for the same deployment ID.
	d, err := m.incidentDeployment(ctx, t.appID, t.scope, t.deploymentID)
	if err == nil && d.RolloutDecision != nil && api.PostReleaseRolloutRule(d.RolloutDecision.Rule) {
		return c.nativeDecision(d.RolloutDecision, time.Now())
	}
	if err != nil || d.Status != "live" || d.TrafficPercent != 100 || d.RolloutState != "complete" || d.RolloutCompletedAt == nil || d.RolloutCompletedAt.IsZero() {
		return c.decision("inconclusive", "inspect", "serving_period_unconfirmed")
	}
	since := d.RolloutCompletedAt.UTC()
	if d.PromotedAt != nil && d.PromotedAt.After(since) {
		since = d.PromotedAt.UTC()
	}
	if out.Mode == api.ExecutionModeService {
		handoff := d.ServiceRolloutHandoff
		if handoff == nil || handoff.Action != "promote" || handoff.Phase != "complete" || handoff.CompletedAt == nil || handoff.CompletedAt.IsZero() || len(handoff.MissingGateways) > 0 {
			return c.decision("inconclusive", "wait", "service_handoff_unconfirmed")
		}
		if handoff.CompletedAt.After(since) {
			since = handoff.CompletedAt.UTC()
		}
	}
	now := time.Now().UTC()
	if !watchedHealthCurrent(h, t.deploymentID, now) || since.After(now) || c.Baseline.Requests.MetricsAsOf.After(since) || c.Baseline.Requests.EvaluatedAt.After(since) {
		return c.decision("inconclusive", "inspect", "observation_order_unconfirmed")
	}
	c.ServingSince = &since
	obs := observeRecoveryRequests(h, now)
	if obs == nil {
		return c.decision("inconclusive", "inspect", "candidate_requests_unavailable")
	}
	if beforeChangeWindow(obs, since) {
		next := appRecoveryWindowEnd(since, api.AppHealthMetricsWindow)
		if !next.After(now) {
			next = now.Add(api.AppHealthCollectorInterval)
		}
		delay := int64(math.Ceil(next.Sub(now).Seconds()))
		if !now.Add(time.Duration(delay) * time.Second).Before(t.expiresAt) {
			return c.decision("inconclusive", "inspect", "window_exceeds_plan_lifetime")
		}
		c.RetryAt = &next
		retry := m.recoveryTool(Recovery{Action: "inspect", AfterSeconds: &delay}, "gregale_verify_plan", map[string]any{"plan_id": t.planID})
		retry = m.selectedRecovery(ctx, retry)
		c.Next = &retry
		return c.decision("inconclusive", "wait", "post_release_window_pending")
	}
	c.Candidate = obs
	if obs.RequestCount < api.AppHealthMinRequests {
		return c.decision("inconclusive", "inspect", "insufficient_candidate_traffic")
	}
	base := *c.Baseline.Requests.ErrorRatePct
	rate := *obs.ErrorRatePct
	delta := math.Round((rate-base)*100) / 100
	c.RateChange = &delta
	switch {
	case obs.failing() && base >= api.AppHealthWarningErrorRatePct:
		return c.decision("inconclusive", "inspect", "both_error_rates_elevated")
	case obs.failing():
		return m.reviewReleaseRegression(ctx, t, out, c)
	case rate >= api.AppHealthWarningErrorRatePct:
		return c.decision("inconclusive", "inspect", "insufficient_error_samples")
	case !out.Completed:
		return c.decision("inconclusive", "inspect", "readiness_unconfirmed")
	default:
		return c.decision("below_threshold", "keep", "current_5xx_below_health_threshold")
	}
}

// Keep the server's longer observation separate from our five-minute
// samples. Exclude gate details, summaries and upstream problem text.
type releaseWatchEvidence struct {
	Rule        string                     `json:"rule"`
	DecidedAt   time.Time                  `json:"decided_at"`
	WindowStart time.Time                  `json:"window_start"`
	WindowEnd   time.Time                  `json:"window_end"`
	Previous    *api.RolloutDecisionSample `json:"previous,omitempty"`
	Candidate   *api.RolloutDecisionSample `json:"candidate,omitempty"`
}

func (c *releaseComparison) nativeDecision(d *api.RolloutDecision, now time.Time) *releaseComparison {
	start, _ := time.Parse(time.RFC3339Nano, d.WindowStart)
	end, _ := time.Parse(time.RFC3339Nano, d.WindowEnd)
	at, _ := time.Parse(time.RFC3339Nano, d.DecidedAt)
	if d.Validate() != nil || d.TrafficPercent != 100 || !promotionServingMatches(d.StableDeploymentID, c.PreviousID) ||
		start.IsZero() || !end.After(start) || end.After(at) || at.After(now.Add(api.AppHealthClockSkewAllowance)) ||
		d.Candidate != nil && d.Candidate.ServerErrors > d.Candidate.Requests || d.Stable != nil && d.Stable.ServerErrors > d.Stable.Requests {
		return c.decision("inconclusive", "inspect", "native_watch_unconfirmed")
	}
	c.NativeWatch = &releaseWatchEvidence{Rule: d.Rule, DecidedAt: at, WindowStart: start, WindowEnd: end, Previous: d.Stable, Candidate: d.Candidate}
	switch d.RollbackSkipped {
	case "":
		return c.decision("regressed", "inspect", "native_rollback_requested")
	case api.RollbackSkippedFailed:
		return c.decision("regressed", "inspect", "native_rollback_failed")
	default:
		return c.decision("regressed", "inspect", "native_rollback_skipped")
	}
}

// Zero traffic provides no candidate sample. Only an independent native
// staging decision for this exact candidate and predecessor can open review.
func (m *management) compareStagedRelease(ctx context.Context, t verificationTarget, out watchRolloutResult, c *releaseComparison) *releaseComparison {
	if t.scope != api.DefaultEnvScope || out.protected || !api.ValidDeploymentResponseCheckID(t.deploymentID) ||
		!watchedHealthCurrent(out.Health, t.previousID, out.CheckedAt) {
		return c.decision("inconclusive", "hold", "staging_evidence_unconfirmed")
	}
	timeline, ok := m.exactReleaseTimeline(ctx, api.DeploymentResponse{AppID: t.appID, ID: t.deploymentID})
	if !ok || timeline.App != t.app || timeline.Status != "live" || timeline.TrafficPercent != 0 {
		return c.decision("inconclusive", "hold", "staging_evidence_unconfirmed")
	}
	e := timeline.Evidence
	if e.Staging != nil && e.Staging.Status == "failed" {
		return c.decision("failed", "hold", "staging_check_failed")
	}
	traffic, action := e.CurrentTraffic, e.NextAction
	now := time.Now()
	if e.Staging == nil || e.Staging.Status != "verified" || e.Staging.HTTPStatus < 200 || e.Staging.HTTPStatus >= 300 ||
		e.ApprovalState != api.ReleaseApprovalStateApproved && e.ApprovalState != api.ReleaseApprovalStateNotRequired ||
		traffic == nil || now.Sub(traffic.ObservedAt) > api.AppHealthEvidenceMaxAge || traffic.ObservedAt.After(now.Add(api.AppHealthClockSkewAllowance)) ||
		len(traffic.Deployments) != 1 || traffic.Deployments[0].TrafficPercent != 100 || !promotionServingMatches(traffic.Deployments[0].DeploymentID, t.previousID) ||
		action == nil || action.Kind != api.ReleaseActionReviewPromotion || !promotionServingMatches(action.TargetDeploymentID, t.deploymentID) ||
		!promotionServingMatches(action.ExpectedCurrentDeploymentID, t.previousID) || !watchedHealthCurrent(out.Health, t.previousID, now) {
		return c.decision("inconclusive", "hold", "promotion_evidence_unconfirmed")
	}
	review := m.reviewInputs(ctx, "gregale_plan_promotion", map[string]string{"app": t.app, "deployment_id": t.deploymentID}, "reason")
	c.Review = &review
	return c.decision("staged", "review_promotion", "native_staging_checks_passed")
}

func (m *management) reviewReleaseRegression(ctx context.Context, t verificationTarget, out watchRolloutResult, c *releaseComparison) *releaseComparison {
	if !c.Baseline.Healthy {
		return c.decision("regressed", "inspect", "predecessor_health_unconfirmed")
	}
	if out.protected || t.releaseMode == api.ExecutionModeRequest && t.scope != api.DefaultEnvScope {
		return c.decision("regressed", "inspect", "environment_recovery_required")
	}
	previous, err := m.incidentDeployment(ctx, t.appID, t.scope, t.previousID)
	if err != nil || previous.Status != "superseded" && (previous.Status != "live" || previous.TrafficPercent != 0) {
		return c.decision("regressed", "inspect", "retained_predecessor_unconfirmed")
	}
	tool := "gregale_plan_rollback"
	pinned := map[string]string{"app": t.app, "expected_app_id": t.appID, "expected_current_deployment_id": t.deploymentID}
	if t.releaseMode == api.ExecutionModeService {
		usable := previous.Kind == "image" && len(previous.ImageDigest) <= 512 && immutableImage.MatchString(previous.ImageDigest)
		if previous.Kind == "github" {
			_, _, sourceErr := retainedSourceIdentity(previous)
			usable = sourceErr == nil
		}
		if !usable {
			return c.decision("regressed", "inspect", "retained_artifact_unconfirmed")
		}
		tool = "gregale_plan_workload_rollout"
		pinned["retained_deployment_id"] = t.previousID
		if t.environmentID != "" {
			pinned["project"], pinned["environment"] = t.project, t.scope
		}
	} else {
		pinned["target_deployment_id"] = t.previousID
	}
	review := m.reviewInputs(ctx, tool, pinned, "reason")
	c.Review = &review
	return c.decision("regressed", "review_rollback", "new_5xx_threshold_breach")
}
