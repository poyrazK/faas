package apidserver

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/state"
)

func githubCIDeployForbidden() *api.Problem {
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "GitHub CI release does not match", "Use a successful attempt of the configured CI workflow and its exact production branch and commit.")
}

func (s *server) verifyGitHubCIExchange(ctx context.Context, account state.Account, appID string, claims oidc.Claims, input api.GitHubCIRunInput) (state.GitHubPushRunIdentity, *api.Problem) {
	var out state.GitHubPushRunIdentity
	ciRun, ciRunErr := strconv.ParseInt(input.RunID, 10, 64)
	ciAttempt, ciAttemptErr := strconv.ParseInt(input.Attempt, 10, 64)
	repoID, repoErr := strconv.ParseInt(claims.RepositoryID, 10, 64)
	deployRun, deployRunErr := strconv.ParseInt(claims.RunID, 10, 64)
	deployAttempt, deployAttemptErr := strconv.ParseInt(claims.RunAttempt, 10, 64)
	if ciRunErr != nil || ciAttemptErr != nil || repoErr != nil || deployRunErr != nil || deployAttemptErr != nil ||
		ciRun <= 0 || ciAttempt <= 0 || repoID <= 0 || deployRun <= 0 || deployAttempt <= 0 || ciRun == deployRun ||
		!api.ValidSourceConfigurationCommit(input.CommitSHA) {
		return out, githubCIDeployForbidden()
	}
	app, err := s.store.AppByID(ctx, appID)
	if err != nil || app.AccountID != account.ID || app.Type != state.AppTypeApp || app.PreviewOfSlug != "" || app.Status == state.AppDeleted {
		return out, githubCIDeployForbidden()
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, app.AccountID)
	if err != nil || binding.RepoID != repoID || binding.InstallID <= 0 || !strings.EqualFold(binding.RepoFullName, claims.Repository) {
		return out, githubCIDeployForbidden()
	}
	gate, err := state.EffectiveGitHubCIGate(ctx, s.store, app, binding)
	if err != nil {
		return out, api.ErrCapacity("could not read the configured GitHub CI gate")
	}
	if !gate.Valid() || !strings.HasPrefix(claims.Ref, "refs/heads/") ||
		claims.WorkflowRef != claims.Repository+"/"+gate.DeployWorkflow+"@"+claims.Ref {
		return out, githubCIDeployForbidden()
	}
	branch := binding.ProductionBranch
	if branch == "" {
		branch = "main"
	}
	workflow, ok := s.githubd.(githubdgrpc.PushWorkflowService)
	if !ok {
		return out, api.ErrCapacity("GitHub CI verification is unavailable")
	}
	observed, err := workflow.GetPushWorkflowRun(ctx, githubdgrpc.PushWorkflowTarget{
		AccountID: app.AccountID, InstallationID: binding.InstallID, RepositoryID: repoID, Repository: binding.RepoFullName,
		Branch: branch, CommitSHA: input.CommitSHA, Workflow: gate.Workflow, RunID: ciRun, Attempt: ciAttempt,
	})
	if err != nil || observed.Workflow != gate.Workflow {
		return out, api.ErrSourceRefUnavailable("could not verify the configured GitHub CI run")
	}
	if observed.RunID != ciRun || observed.Attempt != ciAttempt || observed.Status != "completed" || observed.Conclusion != "success" {
		return out, githubCIDeployForbidden()
	}
	return state.GitHubPushRunIdentity{RepositoryID: repoID, CIRunID: ciRun, CIAttempt: ciAttempt,
		RunID: deployRun, Attempt: deployAttempt, Branch: branch, Commit: input.CommitSHA, CIWorkflow: gate.Workflow, DeployWorkflow: gate.DeployWorkflow}, nil
}
