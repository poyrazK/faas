package apidserver

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/state"
)

const stagedPreviewRouteAccess = "POST /v1/apps/{slug}/deployments/{deployment}/response-check"

func (s *server) previewRouteProduction(ctx context.Context, after previewRequestRecord, lookup api.PreviewRouteComparisonLookup) (*api.PreviewRouteProduction, state.PreviewProductionReview, *api.Problem) {
	var review state.PreviewProductionReview
	reviews, supported := s.store.(state.PreviewProductionReviewReader)
	if !supported || after.parent.ID != after.production.ID {
		return nil, review, nil
	}
	resolved, err := reviews.PreviewProductionReviewForPullRequest(ctx, after.parent, after.deployment.PRNumber, "")
	if errors.Is(err, state.ErrNotFound) {
		return nil, review, nil
	}
	if err != nil {
		return nil, review, api.ErrCapacity("load the GitHub-confirmed production handoff")
	}
	if resolved.PreviewAppID != after.child.ID || resolved.Handoff.PreviewDeploymentID != after.deployment.ID ||
		resolved.Handoff.PreviewCommitSHA != after.deployment.CommitSHA {
		return nil, review, nil
	}
	review = resolved
	out := &api.PreviewRouteProduction{
		PullRequestURL: fmt.Sprintf("https://github.com/%s/pull/%d", review.Handoff.Repository, review.Handoff.PRNumber),
		MergeCommitSHA: review.Handoff.MergeCommitSHA, DeploymentID: review.CandidateID,
	}
	if review.CandidateID == "" {
		return out, review, nil
	}
	candidate, err := s.store.DeploymentByID(ctx, review.CandidateID)
	if errors.Is(err, state.ErrNotFound) {
		return out, review, nil
	}
	if err != nil {
		return nil, review, api.ErrCapacity("load the original staged production deployment")
	}
	if candidate.AppID != after.parent.ID || candidate.CommitSHA != out.MergeCommitSHA || candidate.Kind != state.DeploymentKindGitHub ||
		candidate.Scope != api.DefaultEnvScope || candidate.GitHubSourceRef != review.Handoff.ProductionBranch ||
		!strings.EqualFold(candidate.SourceURL, "github://"+review.Handoff.Repository+"@"+out.MergeCommitSHA) {
		return out, review, nil
	}
	record := candidate.StagedPreviewRoute(lookup)
	if record.AttemptID != "" {
		out.CheckID, out.Check = record.AttemptID, &record.Result
		if receipts, ok := s.store.(state.StagedPreviewPromotionReader); ok {
			promotion, err := receipts.StagedPreviewPromotionReceipt(ctx, candidate.AppID, candidate.ID, record.AttemptID)
			if err != nil && !errors.Is(err, state.ErrNotFound) {
				return nil, review, api.ErrCapacity("load the saved route promotion receipt")
			}
			if promotion.ServingVerification != nil && promotion.ServingVerification.StagedPreviewCheckID == record.AttemptID {
				out.Promotion = &promotion
				if promotion.ServingVerification.ComparisonCanary != nil {
					out.SavedRollout, err = s.savedPreviewRollout(ctx, candidate, promotion)
					if err != nil {
						return nil, review, api.ErrCapacity("read the saved preview rollout")
					}
				}
				if rollbacks, ok := s.store.(state.PromotionRollbackReader); ok && promotion.RollbackVerificationPath() != "" {
					rollback, err := rollbacks.LatestPromotionRollback(ctx, candidate.AppID, candidate.ID, promotion.ExpectedServingDeploymentID, promotion.AttemptID)
					if err == nil {
						out.Rollback = &rollback
					} else if !errors.Is(err, state.ErrNotFound) {
						return nil, review, api.ErrCapacity("load the checked rollback for this production attempt")
					}
				}
			}
		}
	}
	stage := apihostingreceipt.StagedDeploymentResponse(api.DeploymentResponse{
		ID: candidate.ID, AppID: candidate.AppID, Status: string(candidate.Status), CommitSHA: candidate.CommitSHA,
		SourceURL: candidate.SourceURL, StageState: candidate.StageState, APIHostingReceipt: candidate.APIHostingReceipt,
	})
	reader, supported := s.store.(state.ReleaseReviewStore)
	if !supported || candidate.Status != state.DeployLive || candidate.TrafficPercent != 0 || candidate.DeletedAt != nil || candidate.ServingEndedAt != nil ||
		stage == nil || stage.Status != "verified" {
		return out, review, nil
	}
	current, err := reader.ReadReleaseReview(ctx, candidate.AppID, api.DefaultEnvScope)
	if err != nil {
		return nil, review, api.ErrCapacity("verify production traffic before checking the saved route")
	}
	if !sameReleaseEvidenceID(current.LatestDeploymentID, candidate.ID) || len(current.ServingDeploymentIDs) != 1 ||
		!sameReleaseEvidenceID(current.ServingDeploymentIDs[0], stage.PredecessorDeploymentID) {
		return out, review, nil
	}
	_, hasStore := s.store.(state.StagedPreviewRouteStore)
	out.CanCheck = hasStore && !record.Running(time.Now())
	if out.Check != nil && out.Check.Status == api.StagedPreviewRoutePassed && !candidate.StagedPreviewRouteBlocked() {
		handoff, err := s.previewProductionCandidateView(ctx, after.parent, review.Handoff, candidate)
		if err != nil {
			return nil, review, api.ErrCapacity("load guarded promotion review")
		}
		if _, err := handoff.CheckPullRequestPromotion(current); err == nil {
			out.PromotionReviewURL = handoff.Candidate.URL
		}
	}
	return out, review, nil
}

func (s *server) checkStagedPreviewRoute(w http.ResponseWriter, r *http.Request, actor state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var req api.StagedPreviewRouteRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DeploymentResponseCheckMaxWireBytes) {
		return
	}
	out, problem := s.runStagedPreviewRoute(r, actor, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) runStagedPreviewRoute(r *http.Request, actor state.Account, req api.StagedPreviewRouteRequest) (api.PreviewRouteComparison, *api.Problem) {
	var out api.PreviewRouteComparison
	if err := req.Validate(); err != nil {
		return out, api.ErrValidation(err.Error())
	}
	host, lookup, _ := api.ParsePreviewRouteComparisonURL(req.URL)
	if !strings.EqualFold(host, s.platformHost()) {
		return out, api.ErrValidation("use a preview request comparison link from this Gregale dashboard")
	}
	out, after, problem := s.readPreviewRouteObservations(r, actor, lookup, req.AllowedAppIDs)
	if problem != nil {
		return out, problem
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actorAccount(r, actor), after.parent, stagedPreviewRouteAccess); problem != nil {
		return out, problem
	}
	if !out.Recovered || !hmac.Equal([]byte(after.routeDigest), []byte(s.previewRouteDigest(after.parent.ID, after.production.ID, req.Path))) {
		return out, stagedPreviewRouteProblem("Confirm the original GET path from the recovered preview comparison.")
	}
	ctx := r.Context()
	production, review, problem := s.previewRouteProduction(ctx, after, lookup)
	if problem != nil {
		return out, problem
	}
	if production == nil || production.DeploymentID != req.DeploymentID || !production.CanCheck {
		return out, stagedPreviewRouteProblem("Reopen the comparison and select its exact merge deployment while it is staged at zero traffic.")
	}
	store := s.store.(state.StagedPreviewRouteStore)
	probe := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(ctx)}
	record, err := store.RecordStagedPreviewRoute(ctx, review, lookup, "", api.StagedPreviewRoute{})
	if err != nil {
		return out, stagedPreviewRouteRecordProblem(err)
	}
	probeCtx, stopProbe := context.WithDeadline(ctx, record.Result.CheckedAt.Add(api.DeploymentResponseCheckTimeout))
	checked, checkProblem := probe.Probe(probeCtx, after.parent.Slug, review.CandidateID, api.DeploymentResponseCheckRequest{
		AppID: after.parent.ID, ProjectID: after.parent.ProjectID, Scope: api.DefaultEnvScope, Path: req.Path,
	})
	stopProbe()
	result := api.StagedPreviewRoute{Status: api.StagedPreviewRouteUnavailable}
	if checkProblem == nil {
		result.HTTPStatus, result.Status = checked.HTTPStatus, api.StagedPreviewRouteFailed
		if checked.HTTPStatus < http.StatusMultipleChoices {
			result.Status = api.StagedPreviewRoutePassed
		}
	}
	// Retain the outcome even if the caller disconnected during the check.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := store.RecordStagedPreviewRoute(finish, review, lookup, record.AttemptID, result); err != nil {
		return out, stagedPreviewRouteRecordProblem(err)
	}
	out.Production, _, problem = s.previewRouteProduction(finish, after, lookup)
	return out, problem
}

func stagedPreviewRouteRecordProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) {
		return stagedPreviewRouteProblem("The staged deployment, its serving predecessor, or the active check changed. Reopen the comparison.")
	}
	return api.ErrCapacity("retain the staged preview route check")
}

func stagedPreviewRouteProblem(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, "staged_preview_route_required", "Staged preview route check", detail)
}

// authorizeStagedPreviewPromotion checks the original route and signed merge
// before the traffic transaction checks the same staged receipt under lock.
func (s *server) authorizeStagedPreviewPromotion(r *http.Request, actor state.Account, app state.App, candidate state.Deployment, selection api.StagedPreviewPromotion) *api.Problem {
	host, lookup, err := api.ParsePreviewRouteComparisonURL(selection.ComparisonURL)
	if err != nil || !strings.EqualFold(host, s.platformHost()) {
		return api.ErrValidation("use the saved comparison from this Gregale dashboard")
	}
	comparison, after, problem := s.readPreviewRouteObservations(r, actor, lookup, nil)
	if problem != nil {
		return problem
	}
	if !comparison.Recovered || after.parent.ID != app.ID ||
		!hmac.Equal([]byte(after.routeDigest), []byte(s.previewRouteDigest(after.parent.ID, after.production.ID, selection.Path))) {
		return stagedPreviewRouteProblem("Confirm the original GET path and the app from the saved comparison.")
	}
	production, _, problem := s.previewRouteProduction(r.Context(), after, lookup)
	if problem != nil {
		return problem
	}
	if production == nil || production.DeploymentID != candidate.ID || production.CheckID != selection.CheckID || production.PromotionReviewURL == "" {
		return stagedPreviewRouteProblem("Reopen the comparison and review its current passing check on the exact staged release.")
	}
	return nil
}

func (s *server) savedPreviewRollout(ctx context.Context, candidate state.Deployment, promotion api.DeploymentPromotionReceipt) (*api.SavedPreviewRollout, error) {
	store := s.store.(state.PromotionCheckStore)
	check, err := store.ReadIncidentRepairCheck(ctx, candidate.AppID, promotion.AttemptID)
	if err != nil {
		return nil, err
	}
	current, err := s.store.LiveDeployments(ctx, candidate.AppID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	traffic := releaseTrafficSnapshot(current, now)
	projected := state.ProjectComparisonRelease(candidate, promotion, check, soleReleaseEvidenceTarget(traffic))
	if projected == nil || projected.Rollout == nil {
		return nil, state.ErrReleaseReviewChanged
	}
	audit, err := s.store.ListDeploymentAudit(ctx, candidate.ID, api.ReleaseTimelineAuditRowsMax)
	if err != nil {
		return nil, err
	}
	projected.Rollout.Health = comparisonCanaryHealth(candidate, promotion, traffic, audit, now)
	return &api.SavedPreviewRollout{
		Path: projected.Path, Status: projected.Status, Rollout: *projected.Rollout,
		CurrentTraffic: traffic, Verification: projected.Verification,
	}, nil
}
