package state

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ProjectComparisonRelease uses the recorded comparison as the proof selector.
// A passing response from the canary or its predecessor cannot finish the
// production check. The promoted deployment has to answer after cutover.
func ProjectComparisonRelease(d Deployment, receipt api.DeploymentPromotionReceipt, check IncidentRepairCheck, serving string) *api.ReleaseComparisonEvidence {
	target := check.Target
	comparison, balanced := target.FromComparison, target.Rollout == api.ReleaseAutomationBalanced
	staged := check.StagedPreviewCheckID != ""
	if staged {
		if receipt.ServingVerification == nil || receipt.ServingVerification.StagedPreviewCheckID != check.StagedPreviewCheckID ||
			!api.ValidProductionReplayComparisonID(check.StagedPreviewCheckID) {
			return nil
		}
		comparison, balanced = check.StagedPreviewCheckID, true
	}
	if (!staged && !target.Valid()) || comparison == "" || !api.ValidPreviewReviewPath(check.Path) ||
		receipt.Scope != api.DefaultEnvScope || receipt.AppID != d.AppID || !sameDeploymentID(receipt.DeploymentID, d.ID) ||
		receipt.AcceptedAt.IsZero() {
		return nil
	}
	out := &api.ReleaseComparisonEvidence{ComparisonID: comparison, Path: check.Path, SavedPreview: staged}
	if staged {
		out.PreviewComparisonURL = receipt.ServingVerification.StagedPreviewComparisonURL
	}
	verifiedAfter := receipt.AcceptedAt
	if d.RolloutCompletedAt != nil && balanced && d.RolloutCompletedAt.After(verifiedAfter) {
		verifiedAfter = *d.RolloutCompletedAt
	}
	if saved := receipt.ServingVerification; saved != nil && (!balanced || d.RolloutCompletedAt != nil) {
		if staged {
			out.Verification = exactComparisonResponse(saved.Production, d.ID, check.Path, verifiedAfter)
		} else if proof, ok := saved.Repairs[out.ComparisonID]; ok {
			out.Verification = exactComparisonResponse(&proof, d.ID, check.Path, verifiedAfter)
		}
	}
	if balanced {
		out.Rollout = projectComparisonRollout(d, receipt, check.Path)
	}
	switch {
	case d.RolloutState == "aborted" && out.Rollout != nil:
		out.Status = api.ReleaseGitHubCheckAborted
		out.Message = comparisonAbortMessage(out, serving)
	case d.Status != DeployLive || d.TrafficPercent == 0 || d.RolloutState == "complete" && d.TrafficPercent < 100:
		out.Status, out.Message = api.ReleaseGitHubCheckSuperseded, "This comparison repair is no longer the production candidate."
	case d.TrafficPercent < 100 && out.Rollout != nil:
		out.Status, out.Message = api.ReleaseGitHubCheckRollingOut, comparisonCanaryMessage(out, d)
	case d.TrafficPercent == 100 && sameDeploymentID(serving, d.ID):
		switch proof := out.Verification; {
		case proof != nil && proof.Status == api.PromotionServingVerified:
			out.Status = api.ReleaseGitHubCheckVerified
			out.Message = comparisonResponseMessage("Production", check.Path, proof) + "."
		case proof != nil && proof.Status == api.PromotionServingFailed:
			out.Status = api.ReleaseGitHubCheckFailed
			out.Message = comparisonResponseMessage("Production", check.Path, proof) + "."
		default:
			out.Status = api.ReleaseGitHubCheckVerifying
			out.Message = fmt.Sprintf("At 100%% traffic. Waiting for GET %s from deployment %s on the production URL.", check.Path, d.ID)
		}
	default:
		out.Status, out.Message = api.ReleaseGitHubCheckVerifying, "Waiting to confirm the comparison repair's production traffic."
	}
	return out
}

func projectComparisonRollout(d Deployment, receipt api.DeploymentPromotionReceipt, path string) *api.ComparisonRepairRollout {
	rollout := &api.ComparisonRepairRollout{
		Preset: api.ReleaseAutomationBalanced, Status: d.RolloutState, TrafficPercent: d.TrafficPercent,
		Step: d.CanaryStep, TotalSteps: d.CanaryTotalSteps, PredecessorDeploymentID: receipt.ExpectedServingDeploymentID,
	}
	if receipt.ServingVerification == nil || receipt.ServingVerification.ComparisonCanary == nil {
		return rollout
	}
	rollout.Abort = receipt.ServingVerification.ComparisonAbort
	rollout.Advances = receipt.ServingVerification.ComparisonAdvances
	saved := receipt.ServingVerification.ComparisonCanary
	check := &api.ComparisonCanaryVerification{Status: api.PromotionServingPending}
	check.Candidate = exactComparisonResponse(saved.Candidate, d.ID, path, receipt.AcceptedAt)
	check.Predecessor = exactComparisonResponse(saved.Predecessor, rollout.PredecessorDeploymentID, path, receipt.AcceptedAt)
	if check.Candidate != nil && check.Predecessor != nil && check.Predecessor.Status == api.PromotionServingVerified && saved.Status == check.Candidate.Status {
		check.Status = saved.Status
	}
	if d.RolloutAbortedAt != nil {
		check.Restoration = exactComparisonResponse(saved.Restoration, rollout.PredecessorDeploymentID, path, *d.RolloutAbortedAt)
		if p := saved.Restoration; check.Restoration == nil && p != nil && receipt.ServingVerification.StagedPreviewCheckID != "" &&
			(p.Status == api.PromotionServingUnavailable || p.Status == api.PromotionServingSuperseded) &&
			!p.CheckedAt.Before(*d.RolloutAbortedAt) && p.MatchesExpectedDeployment(rollout.PredecessorDeploymentID) {
			check.Restoration = p
		}
	}
	rollout.Check = check
	return rollout
}

func exactComparisonResponse(p *api.PromotionServingVerification, id, path string, after time.Time) *api.PromotionServingVerification {
	if p == nil || p.CheckedAt.IsZero() || p.CheckedAt.Before(after) || !p.MatchesExpectedDeployment(id) ||
		!p.MatchesExpectedDeployment(p.ObservedDeploymentID) || p.ProductionVerificationPath() != path {
		return nil
	}
	switch {
	case p.Status == api.PromotionServingVerified && p.VerifiesExpectedDeployment():
		return p
	case p.Status == api.PromotionServingFailed && p.HTTPStatus >= 300 && p.HTTPStatus <= 599:
		return p
	default:
		return nil
	}
}

func comparisonResponseMessage(label, path string, p *api.PromotionServingVerification) string {
	return fmt.Sprintf("%s GET %s returned HTTP %d from %s", label, path, p.HTTPStatus, p.ObservedDeploymentID)
}

func comparisonCanaryMessage(e *api.ReleaseComparisonEvidence, d Deployment) string {
	message := fmt.Sprintf("Canary receiving %d%% of production traffic.", d.TrafficPercent)
	if d.CanaryTotalSteps > 0 {
		message += fmt.Sprintf(" Step %d of %d.", min(d.CanaryStep+1, d.CanaryTotalSteps), d.CanaryTotalSteps)
	}
	check := e.Rollout.Check
	if check != nil && check.Status != api.PromotionServingPending {
		message += " " + comparisonResponseMessage("Canary", e.Path, check.Candidate) + ". " +
			comparisonResponseMessage("Predecessor", e.Path, check.Predecessor) + "."
		if check.Status == api.PromotionServingFailed {
			return message + " Held after repeated canary 5xx responses. Restoring the predecessor."
		}
	} else if d.CanaryStep == 0 {
		return message + fmt.Sprintf(" Held until GET %s receives an attributed passing response from the canary.", e.Path)
	}
	var decision api.RolloutDecision
	if json.Unmarshal(d.RolloutDecision, &decision) == nil && decision.Kind == api.RolloutDecisionHold && decision.Step == d.CanaryStep && decision.Validate() == nil {
		message += " Held: " + strings.ReplaceAll(strings.TrimPrefix(decision.Rule, "hold_"), "_", " ") + "."
	}
	return message
}

func comparisonAbortMessage(e *api.ReleaseComparisonEvidence, serving string) string {
	message := "Comparison canary aborted."
	if check := e.Rollout.Check; check != nil {
		if check.Candidate != nil && check.Candidate.Status == api.PromotionServingFailed {
			message += " " + comparisonResponseMessage("Canary", e.Path, check.Candidate) + "."
		}
		if proof := check.Restoration; proof != nil {
			if proof.Status == api.PromotionServingUnavailable || proof.Status == api.PromotionServingSuperseded {
				return message + " Predecessor verification unavailable."
			}
			return message + " " + comparisonResponseMessage("Restored predecessor", e.Path, proof) + "."
		}
	}
	if sameDeploymentID(serving, e.Rollout.PredecessorDeploymentID) {
		return message + fmt.Sprintf(" Waiting for GET %s from the restored predecessor %s.", e.Path, e.Rollout.PredecessorDeploymentID)
	}
	return message + " Predecessor verification unavailable."
}
