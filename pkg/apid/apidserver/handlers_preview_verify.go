package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) verifyPreview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var request api.PreviewVerificationRequest
	if !httpkit.DecodeJSONLimit(w, r, &request, api.DeploymentResponseCheckMaxWireBytes) {
		return
	}
	if err := request.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if app.PreviewOfSlug == "" || app.PreviewPrNumber <= 0 || request.ParentApp != "" && request.ParentApp != app.PreviewOfSlug {
		previewEnvironmentNotFound(w)
		return
	}
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("preview verification is unavailable"))
		return
	}
	recorder, ok := s.store.(state.ReadyPRPreviewVerificationStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("preview verification receipts are unavailable"))
		return
	}
	env, deployment, ready := s.selectReadyPreviewVerification(w, r, reader, app, request.CommitSHA)
	if !ready {
		return
	}
	if !request.MatchesDeployment(deployment) {
		api.WriteProblem(w, previewVerificationChanged())
		return
	}
	probe := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(r.Context())}
	result, problem := probe.Probe(r.Context(), app.Slug, deployment, api.DeploymentResponseCheckRequest{
		AppID: app.ID, ProjectID: app.ProjectID, Scope: api.DefaultEnvScope, Path: request.Path,
	})
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	current, currentDeployment, ready := s.selectReadyPreviewVerification(w, r, reader, app, request.CommitSHA)
	if !ready {
		return
	}
	if currentDeployment != deployment || current.Set.MemberCommit(app.ID) != env.Set.MemberCommit(app.ID) ||
		!slices.Equal(current.Members, env.Members) {
		api.WriteProblem(w, previewVerificationChanged())
		return
	}
	response := api.PreviewVerificationResponse{RootSlug: app.Slug, CommitSHA: request.CommitSHA,
		DeploymentID: deployment, HTTPStatus: result.HTTPStatus, Verified: result.HTTPStatus < 300, CheckedAt: time.Now().UTC()}
	if !strings.Contains(request.Path, "?") {
		response.CheckedPath = request.Path
	}
	if response.Verified {
		response.ReviewURL = api.PreviewDeploymentReviewURL(dashboardAPIHost(s.platformHost()), app.Slug, deployment)
		if current.Set.MemberCommit(app.ID) != request.CommitSHA {
			response.ReviewURL = api.PreviewVerificationReviewURL(dashboardAPIHost(s.platformHost()), app.Slug, deployment, request.CommitSHA)
		}
	}
	if err := recorder.RecordReadyPRPreviewVerification(r.Context(), acct.ID, current, response); err != nil {
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, previewVerificationChanged())
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not record the preview verification"))
		}
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) selectReadyPreviewVerification(w http.ResponseWriter, r *http.Request, reader state.PRPreviewEnvironmentReader, app state.App, head string) (state.PRPreviewEnvironment, string, bool) {
	env, deployment, problem := selectPreviewVerification(r.Context(), reader, app, head)
	if problem != nil {
		api.WriteProblem(w, problem)
		return env, "", false
	}
	result, _, _, ok := s.previewEnvironmentReadiness(w, r.Context(), env)
	if !ok {
		return env, "", false
	}
	if result.Phase != previewset.PhaseLive {
		api.WriteProblem(w, previewVerificationNotReady())
		return env, "", false
	}
	return env, deployment, true
}

func selectPreviewVerification(ctx context.Context, reader state.PRPreviewEnvironmentReader, app state.App, head string) (state.PRPreviewEnvironment, string, *api.Problem) {
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return env, "", api.NewProblem(http.StatusNotFound, "preview_environment_not_found", "Preview environment not found", "use the root of a recorded GitHub PR preview")
	}
	if err != nil {
		return env, "", api.ErrCapacity("could not read the PR preview environment")
	}
	if env.Set.RootAppID != app.ID || env.Set.PRNumber != app.PreviewPrNumber || env.Set.Closed ||
		env.Set.CommitSHA != head {
		return env, "", previewVerificationChanged()
	}
	if previewset.EvaluateSet(env.Set.PRNumber, app.ID, env.Members, env.Set.SetupError).Phase != previewset.PhaseLive {
		return env, "", previewVerificationNotReady()
	}
	for _, member := range env.Members {
		if member.AppID == app.ID && api.ValidDeploymentResponseCheckID(member.DeploymentID) {
			return env, member.DeploymentID, nil
		}
	}
	return env, "", previewVerificationChanged()
}

func previewVerificationNotReady() *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_not_ready", "Preview is not ready", "wait for the same pull request head before verifying")
}

func previewVerificationChanged() *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_verification_target_changed", "Preview target changed", "the open preview no longer serves the requested commit and deployment")
}
