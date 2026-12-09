package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) requestPreview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var input api.PreviewRequest
	if !httpkit.DecodeJSONLimit(w, r, &input, api.DeploymentResponseCheckMaxWireBytes) {
		return
	}
	if err := input.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if input.ParentApp != "" && input.ParentApp != app.PreviewOfSlug {
		previewEnvironmentNotFound(w)
		return
	}
	ctx := r.Context()
	dep, err := s.store.DeploymentByID(ctx, input.DeploymentID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (dep.AppID != app.ID || dep.CommitSHA != input.CommitSHA) {
		api.WriteProblem(w, previewRequestUnavailable())
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the selected preview deployment"))
		return
	}
	env, problem := s.previewRequestTarget(ctx, app, dep)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	approved := verifiedPreviewPath(previewReleaseVerification(env, app, dep, s.platformHost())) == input.Path
	if !approved {
		// An owner who shared an exact manually verified response has approved
		// that path for this release, even after the current PR receipt moves.
		if links, ok := s.store.(state.PreviewReviewLinkStore); ok {
			link, err := links.PreviewReviewLinkByDeployment(ctx, app.ID, dep.ID)
			if err != nil && !errors.Is(err, state.ErrNotFound) {
				api.WriteProblem(w, api.ErrCapacity("could not read the approved preview path"))
				return
			}
			approved = err == nil && link.Path == input.Path
		}
	}
	if !approved {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "preview_path_unapproved", "Preview path needs verification", "use the verified GET path for this deployment"))
		return
	}
	result, problem := s.probePreviewRequest(ctx, app, dep, input.Path)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actorAccount(r, acct), app, "POST /v1/preview/{slug}/request"); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) previewRequestTarget(ctx context.Context, app state.App, dep state.Deployment) (state.PRPreviewEnvironment, *api.Problem) {
	if app.PreviewOfSlug == "" || app.PreviewPrNumber <= 0 || app.PreviewPrState != state.PreviewPrStateOpen ||
		app.Status == state.AppDeleted || !app.AcceptsRequestInvocations() || dep.AppID != app.ID ||
		dep.Kind != state.DeploymentKindPreview || dep.Status != state.DeployLive || dep.DeletedAt != nil || dep.PRNumber != app.PreviewPrNumber ||
		!api.ValidSourceConfigurationCommit(dep.CommitSHA) {
		return state.PRPreviewEnvironment{}, previewRequestUnavailable()
	}
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return state.PRPreviewEnvironment{}, api.ErrCapacity("preview environment status is unavailable")
	}
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return env, previewRequestUnavailable()
	}
	if err != nil {
		return env, api.ErrCapacity("could not read the preview environment")
	}
	if env.Set.Closed || env.Set.BranchFallback != "" || env.Set.RootAppID != app.ID ||
		env.Set.PRNumber != app.PreviewPrNumber || len(env.Members) != 1 || env.Members[0].AppID != app.ID {
		return env, previewRequestUnavailable()
	}
	return env, nil
}

func previewReleaseVerification(env state.PRPreviewEnvironment, app state.App, dep state.Deployment, host string) *api.PreviewVerificationResponse {
	if proof := state.NativePRPreviewDeploymentVerification(dep, app.Slug, host); proof != nil {
		return proof
	}
	proof := env.Set.ResponseVerification
	if proof.Matches(app.Slug, dep.CommitSHA, dep.ID) {
		return &proof
	}
	return nil
}

func verifiedPreviewPath(proof *api.PreviewVerificationResponse) string {
	if proof != nil && proof.Verified && api.ValidPreviewReviewPath(proof.CheckedPath) {
		return proof.CheckedPath
	}
	return ""
}

func (s *server) probePreviewRequest(ctx context.Context, app state.App, dep state.Deployment, path string) (api.PreviewRequestResult, *api.Problem) {
	result, problem := s.probePreviewDeployment(ctx, app, dep, path, "", false)
	if problem != nil {
		return api.PreviewRequestResult{}, problem
	}
	current, err := s.store.AppByID(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return api.PreviewRequestResult{}, previewRequestUnavailable()
	}
	if err != nil {
		return api.PreviewRequestResult{}, api.ErrCapacity("could not recheck preview access")
	}
	if current.AccountID != app.AccountID || current.Slug != app.Slug || current.PreviewOfSlug != app.PreviewOfSlug {
		return api.PreviewRequestResult{}, previewRequestUnavailable()
	}
	if _, problem := s.previewRequestTarget(ctx, current, dep); problem != nil {
		return api.PreviewRequestResult{}, problem
	}
	return previewGuestResponse(app, dep, path, result), nil
}

func (s *server) probePreviewDeployment(ctx context.Context, app state.App, dep state.Deployment, path, method string, trace bool) (api.DeploymentResponseCheckResult, *api.Problem) {
	probe := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(ctx)}
	return probe.Probe(ctx, app.Slug, dep.ID, api.DeploymentResponseCheckRequest{
		AppID: app.ID, Scope: api.DefaultEnvScope, ProjectID: app.ProjectID, Path: path, Method: method, Trace: trace,
	})
}

func previewGuestResponse(app state.App, dep state.Deployment, path string, result api.DeploymentResponseCheckResult) api.PreviewRequestResult {
	return api.PreviewRequestResult{RootSlug: app.Slug, CommitSHA: dep.CommitSHA, DeploymentID: result.DeploymentID,
		Path: path, HTTPStatus: result.HTTPStatus, Body: result.Body, BodyTruncated: result.BodyTruncated}
}

func previewRequestUnavailable() *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_request_unavailable", "Preview deployment unavailable", "use a serving deployment of an open single-app pull request preview")
}
