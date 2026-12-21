package previewrepro

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type ProductionFixRelease struct {
	ComparisonID       string                            `json:"comparison_id,omitempty"`
	IncidentID         string                            `json:"incident_id,omitempty"`
	Status             string                            `json:"status"`
	Staging            *api.ReleaseStagingEvidence       `json:"staging,omitempty"`
	PredecessorID      string                            `json:"predecessor_deployment_id,omitempty"`
	PullRequestURL     string                            `json:"pull_request_url"`
	MergeCommitSHA     string                            `json:"merge_commit_sha,omitempty"`
	DeploymentID       string                            `json:"deployment_id,omitempty"`
	PromotionAttemptID string                            `json:"promotion_attempt_id,omitempty"`
	Path               string                            `json:"path"`
	ReviewURL          string                            `json:"review_url,omitempty"`
	CurrentTraffic     *api.ReleaseTrafficSnapshot       `json:"current_traffic,omitempty"`
	Verification       *api.PromotionServingVerification `json:"verification,omitempty"`
	Rollout            *api.ComparisonRepairRollout      `json:"rollout,omitempty"`
	RollbackAvailable  bool                              `json:"rollback_available,omitempty"`
	Rollback           *api.RollbackOperation            `json:"rollback,omitempty"`
	Handoff            api.PreviewProductionHandoff      `json:"-"`
}

// VerificationTarget includes the private preview identity on a registered
// promotion repair. That identity enables the transactional background check.
func (r ProductionFixRelease) VerificationTarget(t ProductionFixTarget) api.ProductionRepairVerificationTarget {
	selection := t.VerificationTarget()
	if t.RegisteredPromotion {
		selection.PreviewDeploymentID = r.Handoff.PreviewDeploymentID
	}
	return selection
}

func (r ProductionFixRelease) CanReview() bool {
	return r.Status == "awaiting_promotion" || r.Status == "awaiting_staged_check"
}

func ReadProductionFixRelease(ctx context.Context, client *api.Client, repair ProductionRepair, t ProductionFixTarget) (ProductionFixRelease, error) {
	return ResolveProductionFixRelease(repair, t, func(slug string) (*api.PreviewProductionHandoff, error) {
		var h api.PreviewProductionHandoff
		var err error
		if repair.IncidentID != "" || t.RegisteredPromotion {
			h, err = client.GetPreviewProductionForVerificationPath(ctx, slug, repair.Repository, repair.Path)
		} else {
			h, err = client.GetPreviewProductionForRepository(ctx, slug, repair.Repository)
		}
		var problem *api.APIError
		if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
			return nil, nil
		}
		return &h, err
	})
}

// ResolveProductionFixRelease applies the same identity and proof checks to
// the handoff from either the public API or the server's retained merge record.
func ResolveProductionFixRelease(repair ProductionRepair, t ProductionFixTarget,
	load func(preview string) (*api.PreviewProductionHandoff, error)) (ProductionFixRelease, error) {
	out := ProductionFixRelease{Status: "awaiting_merge", IncidentID: repair.IncidentID, Path: repair.Path,
		PullRequestURL: fmt.Sprintf("https://github.com/%s/pull/%d", repair.Repository, t.PRNumber)}
	slug, err := api.PRPreviewSlug(repair.App, t.PRNumber)
	if err != nil || t.App != repair.App || t.PromotionAttemptID != repair.PromotionAttemptID ||
		!strings.EqualFold(t.IncidentID, repair.IncidentID) ||
		t.CommitSHA == repair.CommitSHA || !t.VerificationTarget().Valid() || !api.ValidPreviewReviewPath(repair.Path) {
		return out, api.ErrValidation("the repair link must identify the original failure and a different fix commit")
	}
	h, err := load(slug)
	if err != nil {
		return out, err
	}
	if h == nil {
		return out, nil
	}
	if h.AppID != repair.AppID || h.App != repair.App || h.Preview != slug || h.PRNumber != t.PRNumber || !strings.EqualFold(h.Repository, repair.Repository) {
		return out, api.ErrValidation("the production handoff belongs to a different app or pull request")
	}
	if h.PreviewCommitSHA != t.CommitSHA || h.Status == "head_changed" {
		out.Status = "commit_changed"
		return out, nil
	}
	if h.MergeCommitSHA == "" {
		out.Status = h.Status
		return out, nil
	}
	if !api.ValidSourceConfigurationCommit(h.MergeCommitSHA) {
		return out, api.ErrValidation("the production handoff returned an invalid merge commit")
	}
	out.MergeCommitSHA, out.ReviewURL, out.Handoff = h.MergeCommitSHA, h.ReviewURL, *h
	if h.ReviewURL == "" {
		out.Status = "waiting_for_merge_record"
		return out, nil
	}
	requiresRetainedProof := repair.IncidentID != "" || t.RegisteredPromotion
	if requiresRetainedProof && (h.PreviewVerifiedAt == nil || h.PreviewVerifiedAt.IsZero() ||
		!h.PreviewVerificationPathMatches || t.RegisteredPromotion && !api.ValidDeploymentResponseCheckID(h.PreviewDeploymentID)) {
		out.Status = "preview_verification_required"
		return out, nil
	}
	out.Status = h.Status
	if h.Status != "tracking_candidate" || h.Candidate == nil || !api.ValidDeploymentResponseCheckID(h.Candidate.DeploymentID) {
		return out, nil
	}
	out.DeploymentID = h.Candidate.DeploymentID
	out.Status = "awaiting_promotion"
	evidence := h.Candidate.Evidence
	if requiresRetainedProof {
		out.Status = "waiting_for_staged_candidate"
	}
	if evidence == nil || evidence.App != repair.App || evidence.AppID != repair.AppID {
		return out, nil
	}
	if action := evidence.NextAction; requiresRetainedProof && action != nil &&
		action.Kind == api.ReleaseActionReviewPromotion && action.TargetDeploymentID == out.DeploymentID {
		out.Status = "awaiting_promotion"
		out.PredecessorID = action.ExpectedCurrentDeploymentID
		if t.RegisteredPromotion && !StagedFixPassed(evidence.Staging, repair.Path) {
			out.Status = "awaiting_staged_check"
		}
	}
	if stage := evidence.Staging; t.RegisteredPromotion && stage != nil && stage.Path == repair.Path {
		out.Staging = &api.ReleaseStagingEvidence{Path: stage.Path, Status: stage.Status, HTTPStatus: stage.HTTPStatus}
	}
	out.CurrentTraffic = evidence.CurrentTraffic
	if evidence.Promotion == nil || !api.ValidDeploymentAttemptID(evidence.Promotion.AttemptID) || evidence.Promotion.AcceptedAt.IsZero() ||
		evidence.Promotion.AttemptID == repair.PromotionAttemptID {
		return out, nil
	}
	out.PromotionAttemptID, out.Status = evidence.Promotion.AttemptID, "awaiting_verification"
	if t.RegisteredPromotion {
		out.Status = "verification_unavailable"
	}
	if saved := evidence.Promotion.Verification; saved != nil {
		proof, ok := saved.Repairs[t.VerificationTarget().ProofKey()]
		if !ok && !requiresRetainedProof && saved.Production != nil {
			proof = *saved.Production
		}
		if requiresRetainedProof && ok && proof.MatchesExpectedDeployment(out.DeploymentID) &&
			!proof.CheckedAt.IsZero() && !proof.CheckedAt.Before(evidence.Promotion.AcceptedAt) {
			switch proof.Status {
			case api.PromotionServingPending:
				out.Status = "verification_pending"
			case api.PromotionServingSuperseded:
				out.Status = "superseded"
			case api.PromotionServingUnavailable:
				out.Status = "verification_unavailable"
			}
		}
		if proof.ProductionVerificationPath() == repair.Path && proof.MatchesExpectedDeployment(out.DeploymentID) &&
			proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) && !proof.CheckedAt.IsZero() &&
			(!requiresRetainedProof || !proof.CheckedAt.Before(evidence.Promotion.AcceptedAt)) {
			switch {
			case proof.Status == api.PromotionServingVerified && proof.VerifiesExpectedDeployment():
				out.Status, out.Verification = "verified", &proof
			case proof.Status == api.PromotionServingFailed && proof.HTTPStatus >= 300 && proof.HTTPStatus <= 599:
				out.Status, out.Verification = "failed", &proof
			}
		}
	}
	return out, nil
}

// RecheckIncidentFix prevents an approved plan from switching traffic after
// the registered draft or its eligible production candidate has changed.
func RecheckIncidentFix(ctx context.Context, client *api.Client, app api.AppResponse, selection api.ProductionRepairVerificationTarget, deploymentID, path string) error {
	repair, target, err := ResolveIncidentFix(ctx, client, app, selection.FromIncident)
	if err != nil {
		return err
	}
	if target.VerificationTarget() != selection || repair.Path != path {
		return api.ErrStalePullRequestPromotion()
	}
	fix, err := ReadProductionFixRelease(ctx, client, repair, target)
	if err != nil {
		return err
	}
	if fix.Status != "awaiting_promotion" || fix.DeploymentID != deploymentID {
		return api.ErrStalePullRequestPromotion()
	}
	return nil
}

// StagedFixPassed reports whether the stored candidate check covers the repair's original GET.
func StagedFixPassed(stage *api.ReleaseStagingEvidence, path string) bool {
	return stage != nil && stage.Path == path && stage.Status == "verified" && stage.HTTPStatus >= 200 && stage.HTTPStatus < 300
}

func RecheckPromotionFix(ctx context.Context, client *api.Client, app api.AppResponse, selection api.ProductionRepairVerificationTarget, deploymentID, path string) error {
	failure, err := client.GetPromotionRepairFailure(ctx, app.Slug, app.ID, selection.FromPromotion)
	if err != nil {
		return err
	}
	repair, err := ForProductionFailure(ctx, client, app, selection.FromPromotion, failure)
	if err != nil {
		return err
	}
	target, err := ResolvePromotionFix(ctx, client, repair, ProductionFixTarget{})
	if err != nil {
		return err
	}
	if !target.RegisteredPromotion || repair.Path != path {
		return api.ErrStalePullRequestPromotion()
	}
	fix, err := ReadProductionFixRelease(ctx, client, repair, target)
	if err != nil {
		return err
	}
	if !fix.CanReview() || fix.DeploymentID != deploymentID || fix.VerificationTarget(target) != selection {
		return api.ErrStalePullRequestPromotion()
	}
	return nil
}

// CheckProductionFixStage uses an exact candidate's recorded staging check
// when it covers the original route. Otherwise it runs a bounded GET before
// the guarded traffic write, which still rechecks the reviewed candidate.
func CheckProductionFixStage(ctx context.Context, client *api.Client, app api.AppResponse, deploymentID, path string, stage *api.ReleaseStagingEvidence) error {
	if StagedFixPassed(stage, path) {
		return nil
	}
	input := api.DeploymentResponseCheckRequest{AppID: app.ID, ProjectID: app.ProjectID, Scope: api.DefaultEnvScope, Path: path}
	result, err := client.CheckDeploymentResponse(ctx, app.Slug, deploymentID, input)
	if err != nil {
		return err
	}
	if !result.Matches(input, deploymentID) {
		return api.ErrValidation("the staged response did not identify the exact repair candidate")
	}
	if result.HTTPStatus < 200 || result.HTTPStatus >= 300 {
		return api.ErrValidation(fmt.Sprintf("the repair candidate returned HTTP %d on the original GET", result.HTTPStatus))
	}
	return nil
}
