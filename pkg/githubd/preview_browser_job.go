package githubd

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
)

// ReadPreviewBrowserJob uses an installation token already scoped to the
// preview's repository. Run titles identify the deployment_status event's
// deployment before the Actions job has a chance to report to Gregale.
func ReadPreviewBrowserJob(ctx context.Context, client HTTPClient, token, repository, workflow, commit string,
	triggers map[int64]api.PreviewBrowserWorkload) (*api.PreviewBrowserJob, error) {
	if !api.ValidAgentRepository(repository) || !api.ValidPreviewBrowserWorkflow(workflow) || !ci.ValidCommitSHA(commit) {
		return nil, fmt.Errorf("githubd: invalid preview browser workflow identity")
	}
	if len(triggers) == 0 {
		return nil, nil
	}
	const pageSize = 100
	base := GitHubAPI + "/repos/" + repository + "/actions"
	query := url.Values{"event": {"deployment_status"}, "head_sha": {commit}, "per_page": {"100"}}
	var runs struct {
		Total int             `json:"total_count"`
		Runs  []releaseJobRun `json:"workflow_runs"`
	}
	err := readActionsJSON(ctx, client, token, base+"/workflows/"+path.Base(workflow)+"/runs?"+query.Encode(), &runs)
	if err != nil {
		return nil, err
	}
	if runs.Runs == nil || runs.Total != len(runs.Runs) || len(runs.Runs) > pageSize {
		return nil, fmt.Errorf("githubd: incomplete preview workflow runs")
	}
	var latest releaseJobRun
	var anchor api.PreviewBrowserWorkload
	var anchorProviderID int64
	for _, run := range runs.Runs {
		file, _, _ := strings.Cut(run.Path, "@")
		if run.Event != "deployment_status" || run.HeadSHA != commit || file != workflow ||
			run.Repository.ID <= 0 || run.Repository.ID != run.HeadRepository.ID || !strings.EqualFold(run.Repository.FullName, repository) {
			continue
		}
		id, ok := strings.CutPrefix(run.Title, api.PreviewBrowserRunNamePrefix)
		if !ok || !api.ValidGitHubActionsRunNumber(id) {
			continue
		}
		providerID, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			continue
		}
		workload, belongs := triggers[providerID]
		if belongs && run.ID > 0 && run.Number > latest.Number && run.Attempt > 0 {
			latest, anchor, anchorProviderID = run, workload, providerID
		}
	}
	if latest.ID == 0 {
		return nil, nil
	}
	run := strconv.FormatInt(latest.ID, 10)
	attempt := strconv.FormatInt(latest.Attempt, 10)
	runPath := "/actions/runs/" + run
	web := "https://github.com/" + repository + runPath
	job := &api.PreviewBrowserJob{
		Status: previewBrowserJobStatus(latest.Status, latest.Conclusion), URL: web + "/attempts/" + attempt,
		Attempt: latest.Attempt, DeploymentID: anchor.DeploymentID, ParentApp: anchor.ParentApp, Preview: anchor.Preview,
		RunID: run, GitHubDeploymentID: strconv.FormatInt(anchorProviderID, 10),
	}
	if job.Status == api.PreviewBrowserJobQueued {
		return job, nil
	}

	// An in-progress workflow can still have a queued browser job. When the
	// job is listed, its own state and failing step are more specific.
	var jobs struct {
		Total int                 `json:"total_count"`
		Jobs  []releaseJobAttempt `json:"jobs"`
	}
	endpoint := base + "/runs/" + run + "/attempts/" + attempt + "/jobs?per_page=100"
	if err := readActionsJSON(ctx, client, token, endpoint, &jobs); err != nil {
		return nil, err
	}
	if jobs.Jobs == nil || jobs.Total != len(jobs.Jobs) || len(jobs.Jobs) > pageSize {
		return nil, fmt.Errorf("githubd: incomplete preview workflow jobs")
	}
	var match *releaseJobAttempt
	for i := range jobs.Jobs {
		listed := &jobs.Jobs[i]
		if listed.Name != api.PreviewBrowserJobName {
			continue
		}
		if match != nil || listed.ID <= 0 || listed.RunID != latest.ID || listed.HeadSHA != commit {
			return nil, fmt.Errorf("githubd: ambiguous preview browser job")
		}
		match = listed
	}
	if match == nil {
		return job, nil
	}
	job.Status = previewBrowserJobStatus(match.Status, match.Conclusion)
	job.JobID = strconv.FormatInt(match.ID, 10)
	job.URL = web + "/job/" + job.JobID
	job.FailedStep = match.firstFailedStep()
	return job, nil
}

func previewBrowserJobStatus(status, conclusion string) string {
	switch status {
	case "completed":
		switch conclusion {
		case "cancelled":
			return api.PreviewBrowserJobCancelled
		case "skipped", "neutral":
			return api.PreviewBrowserJobSkipped
		case "success":
			return api.PreviewBrowserJobCompleted
		default:
			return api.PreviewBrowserJobFailed
		}
	case "in_progress":
		return api.PreviewBrowserJobRunning
	default:
		return api.PreviewBrowserJobQueued
	}
}
