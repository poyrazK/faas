package mcpmanagement

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func (m *management) deploymentWithReleaseEvidence(ctx context.Context, d api.DeploymentResponse, includeBuildLogs bool) deploymentView {
	view := m.deploymentDiagnosis(ctx, d, includeBuildLogs)
	if !api.ValidDeploymentResponseCheckID(d.ID) || normalizedScope(d.Scope) != api.DefaultEnvScope || d.Kind == "preview" {
		return view
	}
	timeline, ok := m.exactReleaseTimeline(ctx, d)
	if !ok {
		return view
	}
	view.ReleaseEvidence = timeline.Evidence
	if c := timeline.Evidence.ComparisonRepair; c != nil && c.Status == api.ReleaseGitHubCheckRollingOut {
		if !c.SavedPreview || c.PreviewComparisonURL != "" {
			view.ComparisonAbortPlan = m.comparisonAbortPlanReference(ctx, timeline.App, d.AppID, c.ComparisonID, c.PreviewComparisonURL, c.Rollout)
			view.ComparisonAdvancePlan = m.comparisonAdvancePlanReference(ctx, timeline.App, d.AppID, c.ComparisonID, c.PreviewComparisonURL, d.ID, c.Path, c.Rollout)
		}
	}
	if p := timeline.Evidence.Promotion; p != nil && p.Verification != nil {
		ref := promotionFailureReference(timeline.App, timeline.DeploymentID, p.AttemptID, p.Verification.Production)
		if ref != nil && m.toolListedForContext(ctx, ref.Tool) {
			view.DiagnoseFailure = ref
		}
	}
	if action := timeline.Evidence.NextAction; action != nil &&
		(action.Kind == api.ReleaseActionFollowComparisonRepair || m.opts.AllowWrites && m.defaultAccess(true) == nil) {
		view.ReleaseAction = m.releaseEvidenceTool(ctx, timeline, action)
	}
	return view
}

func (m *management) exactReleaseTimeline(ctx context.Context, d api.DeploymentResponse) (api.ReleaseTimeline, bool) {
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	timeline, err := m.client.GetReleaseTimeline(readCtx, d.ID)
	if err != nil || timeline.Evidence == nil || !promotionServingMatches(timeline.DeploymentID, d.ID) ||
		normalizedScope(timeline.Scope) != api.DefaultEnvScope || timeline.Evidence.AppID != d.AppID ||
		timeline.Evidence.App != timeline.App || !api.ValidAppSlug(timeline.App) {
		return api.ReleaseTimeline{}, false
	}
	return timeline, true
}

func (m *management) releaseEvidenceTool(ctx context.Context, t api.ReleaseTimeline, action *api.ReleaseNextAction) *savedPlanReference {
	p := t.Evidence.Promotion
	var ref savedPlanReference
	switch action.Kind {
	case api.ReleaseActionFollowComparisonRepair:
		comparison := t.Evidence.ComparisonRepair
		if comparison == nil || !api.ValidProductionReplayComparisonID(comparison.ComparisonID) {
			return nil
		}
		if comparison.SavedPreview && comparison.PreviewComparisonURL != "" && m.toolListedForContext(ctx, getPreviewRouteComparisonTool) {
			ref = savedPreviewRolloutReference(comparison.PreviewComparisonURL)
		} else if !comparison.SavedPreview && m.requestReadAllowed(t.App, t.Evidence.AppID) && m.toolListedForContext(ctx, getComparisonDraftTool) {
			ref = savedPlanReference{Tool: getComparisonDraftTool, Arguments: productionComparisonRepairArgs{App: t.App, ComparisonID: comparison.ComparisonID}}
		} else {
			ref = savedPlanReference{Tool: "gregale_get_deployment", Arguments: deploymentArgs{DeploymentID: t.DeploymentID}}
		}
	case api.ReleaseActionResumeVerification, api.ReleaseActionVerifyPredecessor:
		if p == nil || !api.ValidDeploymentAttemptID(p.AttemptID) {
			return nil
		}
		ref = productionVerificationReference(t.App, p.AttemptID, action.Kind == api.ReleaseActionVerifyPredecessor)
	case api.ReleaseActionReviewPromotion:
		if !promotionServingMatches(t.DeploymentID, action.TargetDeploymentID) {
			return nil
		}
		ref = savedPlanReference{Tool: "gregale_plan_promotion", Arguments: planPromotionArgs{
			App: t.App, DeploymentID: t.DeploymentID, Reason: "Review this staged release for production", VerifyProduction: true,
		}}
	case api.ReleaseActionReviewRollback:
		if !promotionServingMatches(t.DeploymentID, action.ExpectedCurrentDeploymentID) || !api.ValidDeploymentResponseCheckID(action.TargetDeploymentID) {
			return nil
		}
		if comparison := t.Evidence.ComparisonRepair; comparison != nil && !comparison.SavedPreview && api.ValidProductionReplayComparisonID(comparison.ComparisonID) {
			if !m.requestReadAllowed(t.App, t.Evidence.AppID) {
				return nil
			}
			ref = savedPlanReference{Tool: "gregale_plan_rollback", Arguments: planRollbackArgs{
				App: t.App, ComparisonID: comparison.ComparisonID, Reason: api.ComparisonRollbackReason(comparison.ComparisonID),
			}}
		} else if p != nil && api.ValidDeploymentAttemptID(p.AttemptID) && p.RollbackVerificationPath(t.DeploymentID) != "" {
			ref = savedPlanReference{Tool: "gregale_plan_rollback", Arguments: planRollbackArgs{
				App: t.App, PromotionAttemptID: p.AttemptID, Reason: "Production URL verification failed for the promoted deployment",
			}}
		} else {
			ref = productionRollbackReference(t.App, action.TargetDeploymentID, t.DeploymentID)
		}
	default:
		return nil
	}
	if !m.toolListedForContext(ctx, ref.Tool) {
		return nil
	}
	return &ref
}
