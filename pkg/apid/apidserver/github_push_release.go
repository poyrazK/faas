package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/githubpush"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getGitHubPushRelease(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.store.(githubpush.Store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("GitHub push tracking is unavailable"))
		return
	}
	ctx := r.Context()
	query := r.URL.Query()
	verify := r.Method == http.MethodPost
	pin := query.Get("deployment_id")
	if verify && pin == "" {
		api.WriteProblem(w, api.ErrValidation("select the exact deployment before verifying its production response"))
		return
	}
	workflow, _ := s.githubd.(githubdgrpc.PushWorkflowService)
	out, problem := githubpush.Read(ctx, store, workflow, app, r.PathValue("commit_sha"), query.Get("branch"),
		pin, api.GitHubPushRunSelection{
			RunID: query.Get("run_id"), RunAttempt: query.Get("run_attempt"),
			DeployRunID: query.Get("deploy_run_id"), DeployRunAttempt: query.Get("deploy_run_attempt"),
		})
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	current, err := s.soleProductionRelease(ctx, app.ID)
	if err == nil && current.ID != "" {
		out.CurrentProduction = &api.GitHubPushProduction{DeploymentID: current.ID, CommitSHA: current.CommitSHA}
	}
	out.ProductionCheckAvailable = err == nil && current.ID != "" && current.ID == out.DeploymentID &&
		out.Terminal && out.DeploymentStatus == string(state.DeployLive) && githubPushPublicHTTP(app)
	if verify {
		proof := s.verifyGitHubPushProduction(ctx, app, out, current)
		out.ProductionProof = &proof
		if proof.Status == api.PromotionServingSuperseded {
			out.ProductionCheckAvailable = false
			out.CurrentProduction = nil
			if serving, readErr := s.soleProductionRelease(ctx, app.ID); readErr == nil && serving.ID != "" {
				out.CurrentProduction = &api.GitHubPushProduction{DeploymentID: serving.ID, CommitSHA: serving.CommitSHA}
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func githubPushPublicHTTP(app state.App) bool {
	return app.Status == state.AppActive && api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityPublic &&
		!app.RequireAuthn && app.AcceptsRequestInvocations() && app.AppProtocol != api.AppProtocolGRPC
}

func (s *server) verifyGitHubPushProduction(ctx context.Context, app state.App, release api.GitHubPushRelease, current state.Deployment) api.PromotionServingVerification {
	result := api.PromotionServingVerification{Status: api.PromotionServingUnavailable, ExpectedDeploymentID: release.DeploymentID, CheckedAt: time.Now().UTC()}
	if !githubPushPublicHTTP(app) {
		return result
	}
	if release.DeploymentStatus == string(state.DeploySuperseded) {
		result.Status = api.PromotionServingSuperseded
		return result
	}
	if !release.Terminal || release.DeploymentStatus == string(state.DeployLive) && !release.ProductionCheckAvailable {
		result.Status = api.PromotionServingPending
		return result
	}
	if !release.ProductionCheckAvailable {
		return result
	}
	result = s.observeProductionPath(ctx, app, release.DeploymentID, s.githubPushProductionPath(ctx, app, release, current))
	if result.Status == api.PromotionServingUnavailable ||
		result.Status == api.PromotionServingFailed && !result.MatchesExpectedDeployment(result.ObservedDeploymentID) {
		result.Status = api.PromotionServingPending
	}
	return result
}

func (s *server) githubPushProductionPath(ctx context.Context, app state.App, release api.GitHubPushRelease, current state.Deployment) string {
	if b, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, app.AccountID); err == nil {
		if id := b.FirstGitTrackingActivationID(); id != "" {
			if activation, err := s.store.DeploymentByID(ctx, id); err == nil && activation.AppID == app.ID {
				if tracking, err := activation.FirstGitTracking(); err == nil && tracking.BindingID == b.BindingID {
					if path := (api.PromotionServingVerification{URL: tracking.ProductionURL}).ProductionVerificationPath(); path != "" {
						return path
					}
				}
			}
		}
	}
	if path := current.StagedResponsePath(); api.ValidStagedProductionVerificationPath(path) {
		return path
	}
	if release.HTTPCheck != nil && api.ValidStagedProductionVerificationPath(release.HTTPCheck.Path) {
		return release.HTTPCheck.Path
	}
	if api.ValidStagedProductionVerificationPath(app.Manifest.Healthz) {
		return app.Manifest.Healthz
	}
	return "/"
}
