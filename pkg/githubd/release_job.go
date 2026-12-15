package githubd

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/safetext"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *RecoveryService) GetReleaseJob(ctx context.Context, target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
	service, ok := s.Service.(githubdgrpc.ReleaseJobService)
	if !ok {
		return githubdgrpc.ReleaseJob{}, status.Error(codes.Unimplemented, "githubd: release job lookup is not configured")
	}
	return service.GetReleaseJob(ctx, target)
}

type releaseJobRun struct {
	ID         int64  `json:"id"`
	Number     int64  `json:"run_number"`
	Title      string `json:"display_title"`
	Attempt    int64  `json:"run_attempt"`
	StartedAt  string `json:"run_started_at"`
	Path       string `json:"path"`
	Event      string `json:"event"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HeadSHA    string `json:"head_sha"`
	HeadBranch string `json:"head_branch"`
	Repository struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repository"`
	HeadRepository struct{ ID int64 } `json:"head_repository"`
}

type releaseJobAttempt struct {
	ID          int64  `json:"id"`
	RunID       int64  `json:"run_id"`
	HeadSHA     string `json:"head_sha"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	CheckRunURL string `json:"check_run_url"`
	Steps       []struct {
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
}

type releaseJobPage struct {
	Total int                 `json:"total_count"`
	Jobs  []releaseJobAttempt `json:"jobs"`
}

func (j releaseJobAttempt) firstFailedStep() string {
	for _, step := range j.Steps {
		if step.Conclusion == "failure" || step.Conclusion == "timed_out" {
			return actionJobLabel(step.Name)
		}
	}
	return ""
}

func actionJobLabel(value string) string {
	plain := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, value)
	return safetext.Truncate(strings.Join(strings.Fields(plain), " "), 120)
}

func (s *RealService) GetReleaseJob(ctx context.Context, target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
	unavailable := api.ErrSourceRefUnavailable("The required GitHub Actions job could not be verified.")
	workflow, name, valid := api.ParseGitHubReleaseCheck(target.Selector)
	if !valid || !api.ValidSourceConfigurationCommit(target.CommitSHA) || !api.ValidAgentRepository(target.Repository) ||
		target.AccountID == "" || target.InstallationID <= 0 || target.RepositoryID <= 0 || target.Branch == "" || target.GitHubDeploymentID < 0 {
		return githubdgrpc.ReleaseJob{}, api.ErrValidation("invalid GitHub release job identity")
	}
	if err := s.VerifyCIRepository(ctx, target.AccountID, target.InstallationID, target.RepositoryID, target.Repository); err != nil {
		return githubdgrpc.ReleaseJob{}, unavailable
	}
	token, err := s.Tokens.Token(ctx, target.InstallationID)
	if err != nil {
		return githubdgrpc.ReleaseJob{}, unavailable
	}
	const pageSize = 100
	base := GitHubAPI + "/repos/" + target.Repository + "/actions"
	query := url.Values{"branch": {target.Branch}, "head_sha": {target.CommitSHA}, "exclude_pull_requests": {"true"}, "per_page": {"100"}}
	if target.GitHubDeploymentID > 0 {
		query.Del("branch") // Deployments created from a SHA may have no branch ref.
		query.Set("event", "deployment_status")
	}
	var runs struct {
		Total int             `json:"total_count"`
		Runs  []releaseJobRun `json:"workflow_runs"`
	}
	if err := readActionsJSON(ctx, s.Auth.HTTPClient, token, base+"/workflows/"+path.Base(workflow)+"/runs?"+query.Encode(), &runs); err != nil ||
		runs.Runs == nil || runs.Total != len(runs.Runs) || len(runs.Runs) > pageSize {
		return githubdgrpc.ReleaseJob{}, unavailable
	}
	var latest releaseJobRun
	for _, run := range runs.Runs {
		if run.HeadSHA != target.CommitSHA || run.HeadRepository.ID != target.RepositoryID || !matchesReleaseJobTrigger(target, run) {
			continue
		}
		file, _, _ := strings.Cut(run.Path, "@")
		if file != workflow || run.Repository.ID != target.RepositoryID || run.ID <= 0 || run.Number <= 0 || run.Attempt <= 0 {
			return githubdgrpc.ReleaseJob{}, unavailable
		}
		if run.Number > latest.Number {
			latest = run
		}
	}
	if latest.ID == 0 {
		return githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPending}, nil
	}
	result := githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPending, RunID: latest.ID, Attempt: latest.Attempt}
	// An attempt still running may schedule another job with the same name.
	if latest.Status != "completed" && target.GitHubDeploymentID == 0 {
		return result, nil
	}
	var match releaseJobAttempt
	const maxAttemptLookback = 5
	for attempt := latest.Attempt; attempt > 0; attempt-- {
		// A targeted rerun can omit jobs that already passed on this same
		// deployment's workflow run. Never look back while it can still
		// schedule more jobs, or across different workflow runs.
		if latest.Attempt-attempt >= maxAttemptLookback {
			result.Status = api.GitHubReleaseCheckUnavailable
			return result, nil
		}
		var ok bool
		match, ok = readExactReleaseJobAttempt(ctx, s.Auth.HTTPClient, token, base, latest.ID, attempt, target.CommitSHA, name)
		if !ok {
			result.Status = api.GitHubReleaseCheckUnavailable
			return result, nil
		}
		if match.ID > 0 {
			result.Attempt = attempt
			break
		}
		if target.GitHubDeploymentID == 0 || latest.Status != "completed" {
			break
		}
	}
	if target.GitHubDeploymentID > 0 {
		result.JobID = match.ID
		checkRun, _ := strings.CutPrefix(strings.ToLower(match.CheckRunURL), strings.ToLower(GitHubAPI+"/repos/"+target.Repository+"/check-runs/"))
		result.CheckRunID, _ = strconv.ParseInt(checkRun, 10, 64)
	}
	if latest.Status == "completed" {
		if match.ID == 0 || match.Status == "completed" {
			result.Status = api.GitHubReleaseCheckFailed
		}
		if match.Status == "completed" && match.Conclusion == "success" {
			result.Status = api.GitHubReleaseCheckPassed
		}
	}
	return result, nil
}

func readExactReleaseJobAttempt(ctx context.Context, client HTTPClient, token, base string, run, attempt int64, sha, name string) (releaseJobAttempt, bool) {
	jobs, ok := readReleaseJobPage(ctx, client, token, base, run, attempt)
	if !ok || jobs.Total != len(jobs.Jobs) {
		return releaseJobAttempt{}, false
	}
	var match releaseJobAttempt
	for _, job := range jobs.Jobs {
		if job.Name != name {
			continue
		}
		if match.ID != 0 || job.ID <= 0 || job.RunID != run || job.HeadSHA != sha {
			return releaseJobAttempt{}, false
		}
		match = job
	}
	return match, true
}

func readReleaseJobPage(ctx context.Context, client HTTPClient, token, base string, run, attempt int64) (releaseJobPage, bool) {
	var jobs releaseJobPage
	endpoint := base + "/runs/" + strconv.FormatInt(run, 10) + "/attempts/" + strconv.FormatInt(attempt, 10) + "/jobs?per_page=100"
	err := readActionsJSON(ctx, client, token, endpoint, &jobs)
	return jobs, err == nil && jobs.Jobs != nil && jobs.Total >= len(jobs.Jobs) && len(jobs.Jobs) <= 100
}

func matchesReleaseJobTrigger(target githubdgrpc.ReleaseJobTarget, run releaseJobRun) bool {
	if target.GitHubDeploymentID > 0 {
		return run.Event == "deployment_status" &&
			run.Title == api.StagedDeploymentCheckRunPrefix+strconv.FormatInt(target.GitHubDeploymentID, 10)
	}
	return run.HeadBranch == target.Branch && (run.Event == "push" || run.Event == "workflow_dispatch")
}

func readActionsJSON(ctx context.Context, client HTTPClient, token, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	setGitHubHeaders(req, token)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := ciGitHubStatus(resp); err != nil {
		return err
	}
	return decodeGitHubJSON(resp.Body, out)
}
