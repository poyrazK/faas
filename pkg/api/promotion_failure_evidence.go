package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// ValidPromotionServingRequestID checks the compact gateway-minted UUIDv7 form.
func ValidPromotionServingRequestID(value string) bool {
	id, err := uuid.Parse(value)
	if err != nil || id.Version() != 7 || id.Variant() != uuid.RFC4122 {
		return false
	}
	return len(value) == 32 && strings.ToLower(value) == value
}

// GetPromotionFailure reads an immutable attributed failure from the original
// promotion receipt. It never checks the currently serving deployment.
func (c *Client) GetPromotionFailure(ctx context.Context, slug, appID, attempt string) (PromotionServingVerification, error) {
	if !ValidDeploymentAttemptID(attempt) {
		return PromotionServingVerification{}, &APIError{Problem: *ErrValidation("pass the original 32-character promotion attempt ID")}
	}
	receipt, err := c.GetDeploymentPromotionReceipt(ctx, slug, attempt)
	if err != nil {
		return PromotionServingVerification{}, err
	}
	return receipt.PromotionFailure(appID, attempt)
}

// PromotionFailure validates the origin of a repair using the retained receipt.
func (receipt DeploymentPromotionReceipt) PromotionFailure(appID, attempt string) (PromotionServingVerification, error) {
	if receipt.AppID != appID || receipt.Scope != DefaultEnvScope || receipt.AttemptID != attempt || receipt.AcceptedAt.IsZero() {
		return PromotionServingVerification{}, promotionEvidenceProblem(http.StatusConflict, "promotion_receipt_mismatch", "The receipt does not identify the requested production promotion.")
	}
	if receipt.ServingVerification == nil || receipt.ServingVerification.Production == nil {
		return PromotionServingVerification{}, promotionEvidenceProblem(http.StatusConflict, "promotion_failure_unavailable", "This promotion has no recorded production response.")
	}
	proof := *receipt.ServingVerification.Production
	if proof.Status != PromotionServingFailed || !proof.MatchesExpectedDeployment(receipt.DeploymentID) ||
		!proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) || proof.HTTPStatus < 300 || proof.HTTPStatus > 599 {
		return PromotionServingVerification{}, promotionEvidenceProblem(http.StatusConflict, "promotion_failure_unavailable", "This promotion has no recorded failing response attributed to its deployment.")
	}
	if proof.RequestID == "" {
		return PromotionServingVerification{}, promotionEvidenceProblem(http.StatusNotFound, "promotion_request_not_captured", "No request ID was captured for this production response.")
	}
	if !ValidPromotionServingRequestID(proof.RequestID) {
		return PromotionServingVerification{}, promotionEvidenceProblem(http.StatusConflict, "promotion_request_evidence_mismatch", "The recorded response has an invalid request ID.")
	}
	return proof, nil
}

// GetPromotionRepairFailure also accepts a saved-preview canary with a retained
// abort. Rollback and production replay callers use GetPromotionFailure.
func (c *Client) GetPromotionRepairFailure(ctx context.Context, slug, appID, attempt string) (PromotionServingVerification, error) {
	if !ValidDeploymentAttemptID(attempt) {
		return PromotionServingVerification{}, &APIError{Problem: *ErrValidation("pass the original 32-character promotion attempt ID")}
	}
	receipt, err := c.GetDeploymentPromotionReceipt(ctx, slug, attempt)
	if err != nil {
		return PromotionServingVerification{}, err
	}
	proof, failureErr := receipt.PromotionFailure(appID, attempt)
	if failureErr == nil || !receipt.CanHaveSavedPreviewRepair(appID, attempt) {
		return proof, failureErr
	}
	history, err := c.ListProductionRolloutOutcomes(ctx, slug, ProductionRolloutHistoryOptions{
		Status: ReleaseGitHubCheckAborted, AttemptID: attempt, Limit: 1,
	})
	if err != nil {
		return PromotionServingVerification{}, err
	}
	if history.App == slug && history.AppID == appID && history.Scope == DefaultEnvScope && len(history.Items) == 1 {
		if proof := receipt.MatchSavedPreviewRepairFailure(history.Items[0]); proof != nil {
			return *proof, nil
		}
	}
	return PromotionServingVerification{}, failureErr
}

func (r DeploymentPromotionReceipt) CanHaveSavedPreviewRepair(appID, attempt string) bool {
	v := r.ServingVerification
	return r.AppID == appID && r.AttemptID == attempt && r.Scope == DefaultEnvScope && !r.AcceptedAt.IsZero() &&
		v != nil && ValidProductionReplayComparisonID(v.StagedPreviewCheckID) && v.ComparisonCanary != nil &&
		v.ComparisonCanary.Status == PromotionServingFailed && v.ComparisonCanary.Candidate != nil
}

// MatchSavedPreviewRepairFailure ties the abort from rollout history to its
// original promotion receipt, which may outlive changes to serving traffic.
func (r DeploymentPromotionReceipt) MatchSavedPreviewRepairFailure(row ProductionRolloutHistoryEntry) *PromotionServingVerification {
	if !r.CanHaveSavedPreviewRepair(r.AppID, row.PromotionAttemptID) || row.ComparisonID != r.ServingVerification.StagedPreviewCheckID ||
		row.PredecessorDeploymentID != r.ExpectedServingDeploymentID || row.DeploymentID != r.DeploymentID {
		return nil
	}
	proof := row.SavedPreviewRepairFailure()
	candidate := r.ServingVerification.ComparisonCanary.Candidate
	if proof == nil || proof.CheckedAt.Before(r.AcceptedAt) || !proof.CheckedAt.Equal(candidate.CheckedAt) ||
		proof.RequestID != candidate.RequestID || proof.HTTPStatus != candidate.HTTPStatus || proof.URL != candidate.URL ||
		proof.Status != candidate.Status || !candidate.MatchesExpectedDeployment(r.DeploymentID) ||
		!candidate.MatchesExpectedDeployment(candidate.ObservedDeploymentID) {
		return nil
	}
	return proof
}

// GetPromotionFailureRequestEvidence reads through the native debugger so its
// existing permissions and retention apply to the exact request.
func (c *Client) GetPromotionFailureRequestEvidence(ctx context.Context, slug string, proof PromotionServingVerification) (DebugRequestEvidenceResponse, error) {
	evidence, err := c.GetAppDebugRequestEvidence(ctx, slug, proof.RequestID)
	var problem *APIError
	if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
		return DebugRequestEvidenceResponse{}, promotionEvidenceProblem(http.StatusNotFound, "promotion_request_evidence_unavailable", "The production request evidence has expired or has not been retained.")
	}
	if err != nil {
		return DebugRequestEvidenceResponse{}, err
	}
	request := evidence.Request
	if request.RequestID == "" {
		return DebugRequestEvidenceResponse{}, promotionEvidenceProblem(http.StatusNotFound, "promotion_request_evidence_unavailable", "The production request has no retained exact evidence.")
	}
	if request.RequestID != proof.RequestID || !proof.MatchesExpectedDeployment(request.DeploymentID) || request.Count != 1 || request.Status != proof.HTTPStatus {
		return DebugRequestEvidenceResponse{}, promotionEvidenceProblem(http.StatusConflict, "promotion_request_evidence_mismatch", "Retained evidence does not identify the exact recorded request and deployment.")
	}
	return evidence, nil
}

func promotionEvidenceProblem(status int, code, detail string) *APIError {
	return &APIError{Problem: *NewProblem(status, code, "Production diagnosis unavailable", detail)}
}
