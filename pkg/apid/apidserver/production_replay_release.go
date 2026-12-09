package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) readMergedComparisonRepair(ctx context.Context, store replayDraftStore, parent state.App, draft *resolvedReplayDraft) (bool, *api.Problem) {
	releases, ok := store.(state.ProductionReplayReleaseStore)
	if !ok {
		return false, nil
	}
	plan := draft.status.Plan
	id := draft.status.ComparisonID
	review, err := releases.FindComparisonRepairMerge(ctx, parent, id, draft.repair.Repository, plan.FixCommit)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return false, nil
	case errors.Is(err, state.ErrReleaseReviewChanged):
		return true, replayDraftChanged("More than one retained merge matches the comparison repair.")
	case err != nil:
		return true, api.ErrCapacity("could not read the comparison repair merge")
	}

	handoff, err := s.retainedPreviewProduction(ctx, parent, review)
	if err != nil {
		return true, api.ErrCapacity("could not read the merged production candidate")
	}
	draft.status.PullRequestURL = "https://github.com/" + draft.repair.Repository + "/pull/" + strconv.Itoa(handoff.PRNumber)
	draft.status.Preview, draft.status.DeploymentID = handoff.Preview, handoff.PreviewDeploymentID
	target := api.ProductionRepairVerificationTarget{
		FromComparison: id, PRNumber: handoff.PRNumber, FixCommitSHA: plan.FixCommit, PreviewDeploymentID: handoff.PreviewDeploymentID,
	}
	release := &api.ProductionReplayRelease{
		Status: "preview_verification_required", Path: draft.repair.Comparison.Candidate.Path,
		Target: target, Handoff: handoff, DeploymentID: review.CandidateID,
	}
	draft.status.Production, draft.reviewID = release, review.ID

	// The signed merge record captures the latest preview deployment at the
	// accepted head. Its sandbox receipt can outlive that preview's runtime.
	historical := *draft
	historical.preview.ID = review.PreviewAppID
	historical.verifyID = comparisonPreviewVerificationID(id, handoff.PreviewDeploymentID, plan.FixtureSHA256)
	historical.status.Status = "preview_verification_required"
	historical, problem := s.readReplayDraftVerification(ctx, store, parent, historical)
	if problem != nil {
		return true, problem
	}
	draft.status = historical.status
	if draft.status.Status != "verified" {
		return true, nil
	}
	if view := draft.status.Verification; view != nil {
		release.Handoff.PreviewVerifiedAt = view.CheckedAt
		release.Handoff.PreviewVerificationPathMatches = true
	}
	if review.CandidateID == "" || handoff.Status != "tracking_candidate" || handoff.Candidate == nil {
		release.Status = handoff.Status
		return true, nil
	}
	receipt, err := releases.LatestComparisonRepairPromotion(ctx, parent.ID, review.CandidateID, id)
	switch {
	case errors.Is(err, state.ErrNotFound):
		release.Status = "waiting_for_staged_candidate"
		if ev := handoff.Candidate.Evidence; ev != nil && ev.NextAction != nil && ev.NextAction.Kind == api.ReleaseActionReviewPromotion {
			release.Status = "awaiting_promotion"
		}
		return true, nil
	case err != nil:
		return true, api.ErrCapacity("could not read the accepted comparison repair promotion")
	}
	release.PromotionAttemptID = receipt.AttemptID
	release.Status = "verification_pending"
	if verification := receipt.ServingVerification; verification != nil && verification.ComparisonCanary != nil {
		deployment, err := s.store.DeploymentByID(ctx, receipt.DeploymentID)
		if err != nil {
			return true, api.ErrCapacity("could not read the comparison rollout")
		}
		release.Target.Rollout = api.ReleaseAutomationBalanced
		release.Rollout = &api.ComparisonRepairRollout{
			Preset: api.ReleaseAutomationBalanced, Status: deployment.RolloutState,
			Step: deployment.CanaryStep, TotalSteps: deployment.CanaryTotalSteps, TrafficPercent: deployment.TrafficPercent,
			PredecessorDeploymentID: receipt.ExpectedServingDeploymentID, Check: verification.ComparisonCanary, Abort: verification.ComparisonAbort, Advances: verification.ComparisonAdvances,
		}
		if evidence := handoff.Candidate.Evidence; evidence != nil && evidence.Promotion != nil &&
			evidence.Promotion.AttemptID == receipt.AttemptID && evidence.ComparisonRepair != nil &&
			evidence.ComparisonRepair.ComparisonID == id && evidence.ComparisonRepair.Rollout != nil {
			observed := evidence.ComparisonRepair.Rollout
			if observed.Status == release.Rollout.Status && observed.Step == release.Rollout.Step && observed.TrafficPercent == release.Rollout.TrafficPercent {
				release.Rollout.Health = observed.Health
			}
		}
		switch deployment.RolloutState {
		case "pending", "rolling_out":
			release.Status = "rolling_out"
			return true, nil
		case "aborted":
			release.Status = "rollout_aborted"
			return true, nil
		}
	}
	if saved := receipt.ServingVerification; saved != nil {
		proof, ok := saved.Repairs[target.ProofKey()]
		if ok && proof.MatchesExpectedDeployment(review.CandidateID) && !proof.CheckedAt.Before(receipt.AcceptedAt) {
			switch proof.Status {
			case api.PromotionServingSuperseded:
				release.Status = "superseded"
			case api.PromotionServingUnavailable:
				release.Status = "verification_unavailable"
			case api.PromotionServingVerified, api.PromotionServingFailed:
				if proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) && proof.ProductionVerificationPath() == release.Path {
					release.Status, release.Verification = string(proof.Status), &proof
				}
			}
		}
	}
	if release.Status == string(api.PromotionServingFailed) {
		if err := s.readComparisonRollback(ctx, parent, receipt, release); err != nil {
			return true, api.ErrCapacity("could not read the comparison rollback")
		}
	}
	return true, nil
}

func (s *server) readComparisonRollback(ctx context.Context, parent state.App, receipt api.DeploymentPromotionReceipt, release *api.ProductionReplayRelease) error {
	store, ok := s.store.(state.CheckedRollbackStore)
	comparison := release.Target.FromComparison
	path := receipt.ComparisonRollbackVerificationPath(comparison)
	target := receipt.ExpectedServingDeploymentID
	if !ok || path == "" || path != release.Path || target == receipt.DeploymentID || !api.ValidDeploymentResponseCheckID(target) {
		return nil
	}
	release.RollbackTargetDeploymentID = target
	id := uuid.MustParse(api.ComparisonRollbackAttemptID(parent.ID, comparison, receipt.AttemptID)).String()
	op, err := store.GetCheckedRollback(ctx, parent.AccountID, parent.ID, id)
	if err == nil {
		if op.ID != id || op.AppID != parent.ID || op.ComparisonID != comparison || op.PromotionAttemptID != receipt.AttemptID ||
			op.CurrentDeploymentID != receipt.DeploymentID || op.TargetDeploymentID != target || op.VerificationPath != path {
			return state.ErrRollbackAttemptConflict
		}
		release.Rollback = &op
		return nil
	}
	if !errors.Is(err, state.ErrNotFound) {
		return err
	}
	current, err := s.soleProductionDeployment(ctx, parent.ID)
	release.RollbackAvailable = err == nil && current == receipt.DeploymentID
	return err
}

func (s *server) comparisonRepairPromotionCheck(r *http.Request, account state.Account, parent state.App, deploymentID string,
	target api.ProductionRepairVerificationTarget, review api.AppReleaseReview) (state.ComparisonRepairCheck, *api.Problem) {
	store, ok := s.store.(replayDraftStore)
	if !ok {
		return state.ComparisonRepairCheck{}, api.ErrCapacity("comparison repair promotion is unavailable")
	}
	draft, problem := s.readProductionReplayDraft(r, account, store, parent, target.FromComparison)
	if problem != nil {
		return state.ComparisonRepairCheck{}, problem
	}
	release := draft.status.Production
	previewTarget := target
	previewTarget.Rollout = ""
	if release == nil || release.Status != "awaiting_promotion" || release.Target != previewTarget || release.DeploymentID != deploymentID {
		return state.ComparisonRepairCheck{}, replayDraftChanged("Select the staged release of the exact verified comparison repair.")
	}
	if _, err := release.Handoff.CheckPullRequestPromotion(review); err != nil {
		return state.ComparisonRepairCheck{}, replayDraftChanged("Production changed since the comparison repair was reviewed.")
	}
	return state.ComparisonRepairCheck{ReviewID: draft.reviewID, Target: target, Path: release.Path}, nil
}
