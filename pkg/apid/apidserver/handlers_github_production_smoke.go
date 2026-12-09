package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) exchangeGitHubProductionSmoke(ctx context.Context, account state.Account, appID string, claims oidc.Claims, report api.GitHubProductionSmokeReport) *api.Problem {
	deployment, err := uuid.Parse(report.DeploymentID)
	if err != nil || deployment.String() != report.DeploymentID ||
		report.EventID != api.GitHubTaskProductionVerified+":"+report.DeploymentID ||
		!api.ValidDeploymentAttemptID(report.VerificationAttempt) ||
		!api.ValidAgentRepository(claims.Repository) || !api.ValidSourceConfigurationCommit(claims.SHA) {
		return api.ErrValidation("invalid production smoke release identity")
	}
	switch report.Status {
	case api.GitHubProductionSmokeRunning, api.GitHubProductionSmokePassed, api.GitHubProductionSmokeFailed:
	default:
		return api.ErrValidation("invalid production smoke status")
	}
	ids := []string{report.GitHubDeploymentID, claims.RepositoryID, claims.RunID, claims.RunAttempt, claims.CheckRunID}
	numbers := make([]int64, len(ids))
	for i, value := range ids {
		if !api.ValidGitHubActionsRunNumber(value) {
			return api.ErrValidation("invalid GitHub deployment, repository, run, attempt or job ID")
		}
		number, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return api.ErrValidation("invalid GitHub deployment, repository, run, attempt or job ID")
		}
		numbers[i] = number
	}
	store, ok := s.store.(interface {
		RecordGitHubProductionSmoke(context.Context, state.GitHubProductionSmokeTarget) error
		GitHubProductionSmokeStatus(context.Context, state.GitHubProductionSmokeTarget) (string, error)
	})
	if !ok {
		return api.ErrCapacity("production smoke reporting is unavailable")
	}
	target := state.GitHubProductionSmokeTarget{
		AccountID: account.ID, AppID: appID, DeploymentID: report.DeploymentID, Repository: claims.Repository, CommitSHA: claims.SHA,
		VerificationAttempt: report.VerificationAttempt, Status: report.Status,
		GitHubDeploymentID: numbers[0], RepositoryID: numbers[1], RunID: numbers[2], RunAttempt: numbers[3], JobID: numbers[4],
	}
	if target.Status == api.GitHubProductionSmokePassed {
		status, err := store.GitHubProductionSmokeStatus(ctx, target)
		if err != nil {
			return productionSmokeStoreProblem(err)
		}
		if status == api.GitHubProductionSmokeRunning {
			if problem := s.verifyProductionSmokeResponse(ctx, target); problem != nil {
				return problem
			}
		}
	}
	return productionSmokeStoreProblem(store.RecordGitHubProductionSmoke(ctx, target))
}

func (s *server) verifyProductionSmokeResponse(ctx context.Context, target state.GitHubProductionSmokeTarget) *api.Problem {
	app, err := s.store.AppByID(ctx, target.AppID)
	if err != nil {
		return productionSmokeStoreProblem(err)
	}
	deployment, err := s.store.DeploymentByID(ctx, target.DeploymentID)
	if err != nil {
		return productionSmokeStoreProblem(err)
	}
	if deployment.AppID != app.ID || !api.ValidProbePath(deployment.StagedResponsePath()) ||
		api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityPublic || app.PreviewOfSlug != "" ||
		!app.AcceptsRequestInvocations() || app.AppProtocol == api.AppProtocolGRPC {
		return productionSmokeStoreProblem(state.ErrConflict)
	}
	// The ordinary GitHub runner GET has no serving attestation. Ask the
	// canonical gateway for a fresh one using its existing probe protocol.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	proof, err := s.probeProductionURL(ctx, app, deployment.StagedResponsePath())
	if err != nil {
		return api.ErrCapacity("could not verify the production smoke response")
	}
	if proof.DeploymentID != target.DeploymentID || proof.HTTPStatus < 200 || proof.HTTPStatus >= 300 {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Production smoke could not verify the exact release",
			"the canonical production response must return 2xx from this deployment")
	}
	return nil
}

func productionSmokeStoreProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Production smoke report did not match a published event",
			"retry the report for the exact verified release and GitHub job attempt")
	}
	if err != nil {
		return api.ErrCapacity("could not record the production smoke attempt")
	}
	return nil
}
