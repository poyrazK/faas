package githubd

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
)

// ObservePreviewBrowserRetry compares the exact workflow run with the
// reviewed attempt. A later attempt proves the run advanced even if the
// response acknowledging the rerun was lost.
func ObservePreviewBrowserRetry(ctx context.Context, client HTTPClient, token string, p api.PreviewBrowserRetry) (bool, error) {
	if !api.ValidAgentRepository(p.Repository) || !api.ValidPreviewBrowserWorkflow(p.Workflow) ||
		!ci.ValidCommitSHA(p.CommitSHA) || !api.ValidGitHubActionsRunNumber(p.Job.RunID) ||
		!api.ValidGitHubActionsRunNumber(p.Job.GitHubDeploymentID) {
		return false, fmt.Errorf("githubd: invalid preview retry identity")
	}
	var run releaseJobRun
	endpoint := GitHubAPI + "/repos/" + p.Repository + "/actions/runs/" + p.Job.RunID
	if err := readActionsJSON(ctx, client, token, endpoint, &run); err != nil {
		return false, err
	}
	file, _, _ := strings.Cut(run.Path, "@")
	if strconv.FormatInt(run.ID, 10) != p.Job.RunID || file != p.Workflow || run.Event != "deployment_status" ||
		run.HeadSHA != p.CommitSHA || run.Title != api.PreviewBrowserRunNamePrefix+p.Job.GitHubDeploymentID ||
		run.Repository.ID <= 0 || run.Repository.ID != run.HeadRepository.ID ||
		!strings.EqualFold(run.Repository.FullName, p.Repository) || run.Attempt < p.Job.Attempt {
		return false, fmt.Errorf("githubd: preview retry workflow identity changed")
	}
	return run.Attempt >= p.NextAttempt, nil
}

// RequestActionsJobRerun sends one POST. GitHub supplies no idempotency
// key for this API, so callers must reserve their durable receipt first and
// observe the same run if they lose the acknowledgement.
func RequestActionsJobRerun(ctx context.Context, client HTTPClient, token, repository, jobID string) (int, error) {
	if !api.ValidAgentRepository(repository) || !api.ValidGitHubActionsRunNumber(jobID) {
		return 0, fmt.Errorf("githubd: invalid Actions job identity")
	}
	endpoint := GitHubAPI + "/repos/" + repository + "/actions/jobs/" + jobID + "/rerun"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return 0, err
	}
	setGitHubHeaders(req, token)
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, nil
}
