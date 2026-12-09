package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) planDeploymentCheckRetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	store, provider, ok := s.deploymentCheckRetryServices(w)
	if !ok {
		return
	}
	var req api.DeploymentCheckRetryRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, 2048) {
		return
	}
	if _, _, valid := api.ParseGitHubReleaseCheck(req.Selector); !valid {
		api.WriteProblem(w, api.ErrValidation("provide a required .github/workflows/FILE.yml:JOB selector"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	check := d.StagedGitHubRequirement()
	staging := apihostingreceipt.StagedDeploymentResponse(s.deploymentResponse(ctx, d, app))
	if !supportsReleaseAutomation(app) || d.Kind != state.DeploymentKindGitHub || d.Scope != api.DefaultEnvScope ||
		d.Status != state.DeployLive || d.TrafficPercent != 0 || d.ServingEndedAt != nil ||
		staging == nil || staging.Status != "verified" || check == nil || !check.DeploymentScoped ||
		!slices.Contains(check.JobSelectors(), req.Selector) {
		api.WriteProblem(w, staleDeploymentCheckRetry())
		return
	}
	target, err := s.stagedGitHubJobTarget(ctx, app, d, *check, req.Selector)
	if err != nil {
		api.WriteProblem(w, deploymentCheckRetryError(err))
		return
	}
	job, err := provider.GetReleaseJob(ctx, target)
	if err != nil || job.Status == api.GitHubReleaseCheckUnavailable {
		api.WriteProblem(w, api.ErrCapacity("could not verify the exact GitHub Actions job"))
		return
	}
	if job.Status != api.GitHubReleaseCheckFailed || job.RunID <= 0 || job.Attempt <= 0 || job.JobID <= 0 || job.CheckRunID <= 0 {
		api.WriteProblem(w, staleDeploymentCheckRetry())
		return
	}
	runID := strconv.FormatInt(job.RunID, 10)
	retry, err := store.PlanDeploymentCheckRetry(ctx, state.DeploymentCheckRetry{
		AccountID: app.AccountID, AppID: app.ID, Branch: target.Branch, InstallationID: target.InstallationID,
		RepositoryID: target.RepositoryID, GitHubDeploymentID: target.GitHubDeploymentID,
		DeploymentCheckRetry: api.DeploymentCheckRetry{
			App: app.Slug, DeploymentID: d.ID, PolicyRevision: d.StagedCheckPolicyRevision(check), Selector: req.Selector,
			Repository: target.Repository, CommitSHA: d.CommitSHA, RunID: runID, Attempt: job.Attempt,
			JobID: strconv.FormatInt(job.JobID, 10), RunURL: deploymentCheckRetryRunURL(target.Repository, runID, job.Attempt),
		},
	})
	if err != nil {
		api.WriteProblem(w, deploymentCheckRetryError(err))
		return
	}
	writeDeploymentCheckRetry(w, retry)
}

func (s *server) applyDeploymentCheckRetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	retry, store, provider, ok := s.loadDeploymentCheckRetry(w, r, acct)
	if !ok {
		return
	}
	if retry.Status != api.DeploymentCheckRetryPlanned {
		writeDeploymentCheckRetry(w, observeDeploymentCheckRetry(r.Context(), store, provider, retry))
		return
	}
	if !retry.ExpiresAt.After(time.Now()) {
		api.WriteProblem(w, staleDeploymentCheckRetry())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	if err := confirmFailedDeploymentCheckJob(ctx, provider, retry); err != nil {
		if latest, readErr := store.GetDeploymentCheckRetry(ctx, retry.DeploymentID, retry.ID); readErr == nil && latest.Status != api.DeploymentCheckRetryPlanned {
			writeDeploymentCheckRetry(w, observeDeploymentCheckRetry(r.Context(), store, provider, latest))
			return
		}
		api.WriteProblem(w, deploymentCheckRetryError(err))
		return
	}
	token, problem := s.deploymentCheckRetryToken(ctx, retry)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if err := store.ClaimDeploymentCheckRetry(ctx, retry); err != nil {
		if latest, readErr := store.GetDeploymentCheckRetry(ctx, retry.DeploymentID, retry.ID); readErr == nil && latest.Status != api.DeploymentCheckRetryPlanned {
			writeDeploymentCheckRetry(w, observeDeploymentCheckRetry(r.Context(), store, provider, latest))
			return
		}
		api.WriteProblem(w, deploymentCheckRetryError(err))
		return
	}
	retry = s.dispatchDeploymentCheckRetry(r.Context(), store, provider, retry, token)
	writeDeploymentCheckRetry(w, retry)
}

func (s *server) dispatchDeploymentCheckRetry(ctx context.Context, store state.DeploymentCheckRetryStore, provider githubdgrpc.ReleaseJobService, retry state.DeploymentCheckRetry, token string) state.DeploymentCheckRetry {
	send, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	var response int
	started := false
	err := store.DispatchDeploymentCheckRetry(send, retry, func() error {
		read, stop := context.WithTimeout(send, 3*time.Second)
		defer stop()
		if err := confirmFailedDeploymentCheckJob(read, provider, retry); err != nil {
			return err
		}
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		started = true
		var requestErr error
		response, requestErr = githubd.RequestActionsJobRerun(send, client, token, retry.Repository, retry.JobID)
		return requestErr
	})
	status, reason := api.DeploymentCheckRetryUnknown, ""
	switch {
	case !started && errors.Is(err, state.ErrConflict):
		status, reason = api.DeploymentCheckRetryRejected, "target_changed"
	case !started:
		status, reason = api.DeploymentCheckRetryRejected, "dispatch_unavailable"
	case err == nil && response == http.StatusCreated:
		status = api.DeploymentCheckRetryAccepted
	case err == nil && (response == http.StatusUnauthorized || response == http.StatusForbidden):
		status, reason = api.DeploymentCheckRetryRejected, "github_actions_write_required"
	case err == nil && (response == http.StatusBadRequest || response == http.StatusNotFound || response == http.StatusUnprocessableEntity):
		status, reason = api.DeploymentCheckRetryRejected, "github_rejected"
	}
	settle, finish := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer finish()
	retry.Status = api.DeploymentCheckRetryUnknown
	if status != api.DeploymentCheckRetryUnknown {
		_ = store.SetDeploymentCheckRetryOutcome(settle, retry, status, 0, reason)
	}
	if stored, err := store.GetDeploymentCheckRetry(settle, retry.DeploymentID, retry.ID); err == nil {
		retry = stored
	}
	if s.audit != nil {
		s.audit.Emit(settle, "github.deployment_check.retry", &retry.AccountID, map[string]any{
			"deployment_id": retry.DeploymentID, "retry_id": retry.ID, "run_id": retry.RunID, "job_id": retry.JobID, "status": retry.Status,
		})
	}
	return retry
}

func (s *server) getDeploymentCheckRetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	retry, store, provider, ok := s.loadDeploymentCheckRetry(w, r, acct)
	if ok {
		writeDeploymentCheckRetry(w, observeDeploymentCheckRetry(r.Context(), store, provider, retry))
	}
}

func (s *server) loadDeploymentCheckRetry(w http.ResponseWriter, r *http.Request, acct state.Account) (state.DeploymentCheckRetry, state.DeploymentCheckRetryStore, githubdgrpc.ReleaseJobService, bool) {
	var retry state.DeploymentCheckRetry
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return retry, nil, nil, false
	}
	id := r.PathValue("retry_id")
	if !api.ValidDeploymentResponseCheckID(id) {
		api.WriteProblem(w, api.ErrValidation("provide an exact deployment check retry ID"))
		return retry, nil, nil, false
	}
	store, provider, ok := s.deploymentCheckRetryServices(w)
	if !ok {
		return retry, nil, nil, false
	}
	retry, err := store.GetDeploymentCheckRetry(r.Context(), d.ID, id)
	switch {
	case errors.Is(err, state.ErrNotFound) || err == nil && (app.ID != retry.AppID || app.AccountID != retry.AccountID):
		s.notFound(w, "no such deployment check retry")
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not read the deployment check retry"))
	default:
		return retry, store, provider, true
	}
	return retry, nil, nil, false
}

func (s *server) deploymentCheckRetryServices(w http.ResponseWriter) (state.DeploymentCheckRetryStore, githubdgrpc.ReleaseJobService, bool) {
	store, stored := s.store.(state.DeploymentCheckRetryStore)
	provider, available := s.githubd.(githubdgrpc.ReleaseJobService)
	if !stored || !available {
		api.WriteProblem(w, api.ErrCapacity("deployment check retries are unavailable"))
		return nil, nil, false
	}
	return store, provider, true
}

func (s *server) deploymentCheckRetryToken(ctx context.Context, retry state.DeploymentCheckRetry) (string, *api.Problem) {
	reader, ok := s.githubd.(interface {
		GetInstallationAccess(context.Context, string, int64) (githubdgrpc.InstallationAccess, error)
	})
	if !ok {
		return "", api.ErrCapacity("could not confirm GitHub Actions access")
	}
	access, err := reader.GetInstallationAccess(ctx, retry.AccountID, retry.InstallationID)
	if err != nil {
		return "", api.ErrCapacity("could not confirm GitHub Actions access")
	}
	if allow := access.Permissions["actions"]; allow != "write" && allow != "admin" {
		return "", api.NewProblem(http.StatusForbidden, "github_actions_write_required", "GitHub Actions write access required",
			"Approve Actions write for the installation, or open the failed job in GitHub.").WithHint(retry.RunURL)
	}
	token, _, err := s.githubd.MintInstallationToken(ctx, retry.AccountID, retry.InstallationID)
	if err != nil || token == "" {
		return "", api.ErrCapacity("could not authorize the GitHub Actions retry")
	}
	return token, nil
}

func confirmFailedDeploymentCheckJob(ctx context.Context, provider githubdgrpc.ReleaseJobService, retry state.DeploymentCheckRetry) error {
	job, err := provider.GetReleaseJob(ctx, deploymentCheckRetryTarget(retry))
	if err != nil {
		return err
	}
	if job.Status == api.GitHubReleaseCheckUnavailable {
		return errors.New("required GitHub Actions job unavailable")
	}
	if job.Status != api.GitHubReleaseCheckFailed || job.CheckRunID <= 0 || job.Attempt != retry.Attempt ||
		strconv.FormatInt(job.RunID, 10) != retry.RunID || strconv.FormatInt(job.JobID, 10) != retry.JobID {
		return state.ErrConflict
	}
	return nil
}

func observeDeploymentCheckRetry(ctx context.Context, store state.DeploymentCheckRetryStore, provider githubdgrpc.ReleaseJobService, retry state.DeploymentCheckRetry) state.DeploymentCheckRetry {
	if retry.Status != api.DeploymentCheckRetryAccepted && retry.Status != api.DeploymentCheckRetryUnknown {
		return retry
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	job, err := provider.GetReleaseJob(ctx, deploymentCheckRetryTarget(retry))
	if err != nil || job.Status == api.GitHubReleaseCheckUnavailable ||
		strconv.FormatInt(job.RunID, 10) != retry.RunID || job.Attempt <= retry.Attempt ||
		job.JobID <= 0 || job.CheckRunID <= 0 || strconv.FormatInt(job.JobID, 10) == retry.JobID {
		return retry
	}
	if err := store.SetDeploymentCheckRetryOutcome(ctx, retry, api.DeploymentCheckRetryObserved, job.Attempt, ""); err != nil {
		return retry
	}
	if updated, err := store.GetDeploymentCheckRetry(ctx, retry.DeploymentID, retry.ID); err == nil {
		return updated
	}
	return retry
}

func deploymentCheckRetryTarget(retry state.DeploymentCheckRetry) githubdgrpc.ReleaseJobTarget {
	return githubdgrpc.ReleaseJobTarget{AccountID: retry.AccountID, InstallationID: retry.InstallationID, RepositoryID: retry.RepositoryID,
		Repository: retry.Repository, Branch: retry.Branch, CommitSHA: retry.CommitSHA, Selector: retry.Selector, GitHubDeploymentID: retry.GitHubDeploymentID}
}

func deploymentCheckRetryRunURL(repo, run string, attempt int64) string {
	return fmt.Sprintf("https://github.com/%s/actions/runs/%s/attempts/%d", repo, run, attempt)
}

func writeDeploymentCheckRetry(w http.ResponseWriter, retry state.DeploymentCheckRetry) {
	if retry.ObservedAttempt > 0 {
		retry.AttemptURL = deploymentCheckRetryRunURL(retry.Repository, retry.RunID, retry.ObservedAttempt)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, retry.DeploymentCheckRetry)
}

func deploymentCheckRetryError(err error) *api.Problem {
	if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) {
		return staleDeploymentCheckRetry()
	}
	return api.ErrCapacity("could not review or dispatch the exact deployment check retry")
}

func staleDeploymentCheckRetry() *api.Problem {
	return api.NewProblem(http.StatusConflict, "deployment_check_retry_stale", "The deployment check retry is stale",
		"Open the latest staged candidate and review its failed job under the current policy.")
}
