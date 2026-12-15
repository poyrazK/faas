package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func (l *liveClient) GetReleaseJob(ctx context.Context, target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
	return l.c.GetReleaseJob(ctx, target)
}

func (s *server) stagedGitHubCheck(ctx context.Context, app state.App, d state.Deployment, check state.StagedGitHubCheck, selector string) api.GitHubReleaseCheckEvidence {
	workflow, job, valid := api.ParseGitHubReleaseCheck(selector)
	evidence := api.GitHubReleaseCheckEvidence{Workflow: workflow, Job: job, CommitSHA: d.CommitSHA, Status: api.GitHubReleaseCheckUnavailable}
	if check.DeploymentScoped {
		evidence.DeploymentID = d.ID
	}
	if !valid {
		return evidence
	}
	result, err := s.stagedGitHubJob(ctx, app, d, check, selector)
	if err != nil {
		if check.DeploymentScoped && errors.Is(err, state.ErrNotFound) {
			evidence.Status = api.GitHubReleaseCheckPending
		}
		return evidence
	}
	if result.RunID > 0 && result.Attempt > 0 {
		evidence.RunURL = "https://github.com/" + check.Repository + "/actions/runs/" + strconv.FormatInt(result.RunID, 10) + "/attempts/" + strconv.FormatInt(result.Attempt, 10)
		evidence.Attempt = result.Attempt
	}
	if check.DeploymentScoped && result.Status == api.GitHubReleaseCheckPassed {
		store, ok := s.store.(state.StagedDeploymentCheckStore)
		if !ok || result.CheckRunID <= 0 {
			return evidence
		}
		hasGrant, err := store.HasStagedDeploymentCheckGrant(ctx, d.ID, stagedDeploymentCheckRun(result, check))
		if err != nil {
			return evidence
		}
		if !hasGrant {
			evidence.DeploymentAttestationMissing = true
			return evidence
		}
	}
	switch result.Status {
	case api.GitHubReleaseCheckPending:
		evidence.Status = result.Status
	case api.GitHubReleaseCheckPassed, api.GitHubReleaseCheckFailed:
		if evidence.RunURL != "" {
			evidence.Status = result.Status
			evidence.Retryable = check.DeploymentScoped && result.Status == api.GitHubReleaseCheckFailed && result.JobID > 0 && result.CheckRunID > 0
		}
	}
	return evidence
}

func (s *server) stagedGitHubJob(ctx context.Context, app state.App, d state.Deployment, check state.StagedGitHubCheck, selector string) (githubdgrpc.ReleaseJob, error) {
	client, ok := s.githubd.(githubdgrpc.ReleaseJobService)
	if !ok {
		return githubdgrpc.ReleaseJob{}, state.ErrInvalidArgument
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	target, err := s.stagedGitHubJobTarget(ctx, app, d, check, selector)
	if err != nil {
		return githubdgrpc.ReleaseJob{}, err
	}
	return client.GetReleaseJob(ctx, target)
}

func (s *server) stagedGitHubJobTarget(ctx context.Context, app state.App, d state.Deployment, check state.StagedGitHubCheck, selector string) (githubdgrpc.ReleaseJobTarget, error) {
	if !api.ValidAgentRepository(check.Repository) || !api.ValidSourceConfigurationCommit(d.CommitSHA) {
		return githubdgrpc.ReleaseJobTarget{}, state.ErrInvalidArgument
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, app.AccountID)
	if err != nil || binding.InstallID != check.InstallationID || binding.ProductionBranch != check.Branch ||
		!strings.EqualFold(binding.RepoFullName, check.Repository) || binding.RepoID > 0 && binding.RepoID != check.RepositoryID {
		return githubdgrpc.ReleaseJobTarget{}, state.ErrConflict
	}
	target := githubdgrpc.ReleaseJobTarget{
		AccountID: app.AccountID, InstallationID: check.InstallationID, RepositoryID: check.RepositoryID,
		Repository: check.Repository, Branch: check.Branch, CommitSHA: d.CommitSHA, Selector: selector,
	}
	if check.DeploymentScoped {
		store, ok := s.store.(state.StagedDeploymentCheckStore)
		if !ok {
			return githubdgrpc.ReleaseJobTarget{}, state.ErrInvalidArgument
		}
		target.GitHubDeploymentID, err = store.StagedDeploymentCheckProviderID(ctx, app.ID, d.ID)
		if err != nil {
			return githubdgrpc.ReleaseJobTarget{}, err
		}
		if target.GitHubDeploymentID <= 0 {
			return githubdgrpc.ReleaseJobTarget{}, state.ErrInvalidArgument
		}
	}
	return target, nil
}

func stagedDeploymentCheckRun(job githubdgrpc.ReleaseJob, check state.StagedGitHubCheck) state.StagedDeploymentCheckRun {
	run := state.StagedDeploymentCheckRun{RunID: job.RunID, Attempt: job.Attempt, JobID: job.JobID}
	if check.Policy != nil {
		run.PolicyRevision = check.Policy.Revision
	}
	return run
}

func stagedGitHubCheckProblem(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, "staged_github_check_required", "Staged release needs a passing GitHub Actions job", detail)
}
