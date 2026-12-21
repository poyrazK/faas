package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) exchangeStagedDeploymentCheck(ctx context.Context, account state.Account, appID string, claims oidc.Claims, request api.StagedDeploymentCheckRequest) (api.StagedDeploymentCheckAccess, *api.Problem) {
	var access api.StagedDeploymentCheckAccess
	if !api.ValidDeploymentResponseCheckID(request.DeploymentID) || request.GitHubDeploymentID <= 0 {
		return access, api.ErrValidation("use the two deployment IDs from the GitHub deployment status")
	}
	store, ok := s.store.(state.StagedDeploymentCheckStore)
	if !ok {
		return access, api.ErrCapacity("staged deployment check access is unavailable")
	}
	app, err := s.store.AppByID(ctx, appID)
	if err != nil {
		return access, stagedDeploymentCheckAccessProblem(err)
	}
	d, err := s.store.DeploymentByID(ctx, request.DeploymentID)
	if err != nil {
		return access, stagedDeploymentCheckAccessProblem(err)
	}
	check := d.StagedGitHubRequirement()
	if check == nil || !check.DeploymentScoped || d.AppID != app.ID || app.AccountID != account.ID ||
		app.PreviewOfSlug != "" || app.Status == state.AppDeleted || api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityPublic ||
		d.Kind != state.DeploymentKindGitHub || d.Scope != api.DefaultEnvScope || d.Status != state.DeployLive || d.TrafficPercent != 0 ||
		d.CommitSHA != claims.SHA || !strings.EqualFold(check.Repository, claims.Repository) ||
		strconv.FormatInt(check.RepositoryID, 10) != claims.RepositoryID {
		return access, stagedDeploymentCheckAccessProblem(state.ErrConflict)
	}
	if !strings.EqualFold(d.SourceURL, "github://"+check.Repository+"@"+d.CommitSHA) {
		return access, stagedDeploymentCheckAccessProblem(state.ErrConflict)
	}
	policy, err := s.readDeploymentCheckPolicy(ctx, app.ID)
	if err != nil {
		return access, stagedDeploymentCheckAccessProblem(err)
	}
	if !d.StagedDeploymentCheckPolicyMatches(check, policy) {
		return access, deploymentCheckPolicyChangedProblem()
	}
	staging := apihostingreceipt.StagedDeploymentResponse(api.DeploymentResponse{
		ID: d.ID, AppID: app.ID, Status: string(d.Status), CommitSHA: d.CommitSHA, SourceURL: d.SourceURL,
		StageState: d.StageState, APIHostingReceipt: d.APIHostingReceipt,
	})
	if staging == nil || staging.Status != "verified" {
		return access, stagedDeploymentCheckAccessProblem(state.ErrConflict)
	}
	githubID, err := store.StagedDeploymentCheckProviderID(ctx, app.ID, d.ID)
	if err != nil {
		return access, stagedDeploymentCheckAccessProblem(err)
	}
	if githubID != request.GitHubDeploymentID {
		return access, stagedDeploymentCheckAccessProblem(state.ErrConflict)
	}
	result, err := s.attestedStagedDeploymentJob(ctx, app, d, *check, claims)
	if err != nil {
		return access, stagedDeploymentCheckAccessProblem(err)
	}
	address, err := s.mcpReadinessPreview(ctx, app, d)
	if err != nil {
		return access, stagedDeploymentCheckAccessProblem(err)
	}
	link, err := url.Parse(address)
	if err != nil {
		return access, stagedDeploymentCheckAccessProblem(err)
	}
	token := previewaccess.NewToken()
	grant := state.PreviewBrowserGrant{
		AppID: app.ID, DeploymentID: d.ID, TokenDigest: previewaccess.TokenDigest(token), ExpiresAt: time.Now().UTC().Add(previewBrowserCheckTTL),
	}
	if err := store.SaveStagedDeploymentCheckGrant(ctx, grant, githubID, stagedDeploymentCheckRun(result, *check)); err != nil {
		return access, stagedDeploymentCheckAccessProblem(err)
	}
	link.Path, link.Fragment = previewaccess.AccessPath, token
	return api.StagedDeploymentCheckAccess{DeploymentID: d.ID, AccessURL: link.String(), Path: staging.Path}, nil
}

func (s *server) attestedStagedDeploymentJob(ctx context.Context, app state.App, d state.Deployment, check state.StagedGitHubCheck, claims oidc.Claims) (githubdgrpc.ReleaseJob, error) {
	claimWorkflow, _, _ := strings.Cut(claims.WorkflowRef, "@")
	for _, selector := range check.JobSelectors() {
		workflow, _, valid := api.ParseGitHubReleaseCheck(selector)
		if !valid || !strings.EqualFold(claimWorkflow, check.Repository+"/"+workflow) {
			continue
		}
		job, err := s.stagedGitHubJob(ctx, app, d, check, selector)
		if err != nil {
			return githubdgrpc.ReleaseJob{}, err
		}
		if job.Status == api.GitHubReleaseCheckPending && job.JobID > 0 && job.CheckRunID > 0 &&
			strconv.FormatInt(job.RunID, 10) == claims.RunID && strconv.FormatInt(job.Attempt, 10) == claims.RunAttempt &&
			strconv.FormatInt(job.CheckRunID, 10) == claims.CheckRunID {
			return job, nil
		}
	}
	return githubdgrpc.ReleaseJob{}, state.ErrConflict
}

func stagedDeploymentCheckAccessProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusConflict, "staged_deployment_check_target_changed", "Staged deployment check target unavailable",
			"Use the current zero-traffic candidate and the configured GitHub Actions job for its exact deployment.")
	}
	return api.ErrCapacity("could not issue staged deployment check access")
}
