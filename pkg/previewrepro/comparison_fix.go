package previewrepro

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// ReadComparisonFix reopens the comparison's authoritative merge and the
// production receipt associated with it.
func ReadComparisonFix(ctx context.Context, client *api.Client, app api.AppResponse, comparison string) (ProductionFixRelease, api.ProductionRepairVerificationTarget, error) {
	out := ProductionFixRelease{ComparisonID: comparison}
	var target api.ProductionRepairVerificationTarget
	draft, err := client.GetProductionReplayDraft(ctx, app.Slug, comparison)
	if err != nil {
		return out, target, err
	}
	if draft.ComparisonID != comparison {
		return out, target, api.ErrStalePullRequestPromotion()
	}
	out.Status, out.PullRequestURL = draft.Status, draft.PullRequestURL
	release := draft.Production
	if release == nil {
		if draft.Status == "verified" {
			out.Status = "awaiting_merge"
		}
		return out, target, nil
	}
	target = release.Target
	handoff := release.Handoff
	if !target.Valid() || target.FromComparison != comparison || handoff.App != app.Slug || handoff.AppID != app.ID ||
		handoff.PRNumber != target.PRNumber || handoff.PreviewCommitSHA != target.FixCommitSHA ||
		handoff.PreviewDeploymentID != target.PreviewDeploymentID || !api.ValidPreviewReviewPath(release.Path) ||
		(handoff.Candidate != nil && handoff.Candidate.DeploymentID != release.DeploymentID) {
		return out, target, api.ErrStalePullRequestPromotion()
	}
	out.Status, out.Path, out.Handoff = release.Status, release.Path, handoff
	out.MergeCommitSHA, out.ReviewURL, out.DeploymentID = handoff.MergeCommitSHA, handoff.ReviewURL, release.DeploymentID
	out.PromotionAttemptID, out.Verification = release.PromotionAttemptID, release.Verification
	out.RollbackAvailable, out.Rollback = release.RollbackAvailable, release.Rollback
	out.Rollout = release.Rollout
	if handoff.Candidate != nil && handoff.Candidate.Evidence != nil {
		out.CurrentTraffic = handoff.Candidate.Evidence.CurrentTraffic
	}
	return out, target, nil
}

func RecheckComparisonFix(ctx context.Context, client *api.Client, app api.AppResponse, selection api.ProductionRepairVerificationTarget, deploymentID, path string) error {
	fix, target, err := ReadComparisonFix(ctx, client, app, selection.FromComparison)
	if err != nil {
		return err
	}
	target.Rollout = selection.Rollout
	if fix.Status != "awaiting_promotion" || fix.DeploymentID != deploymentID || target != selection || fix.Path != path {
		return api.ErrStalePullRequestPromotion()
	}
	return nil
}
