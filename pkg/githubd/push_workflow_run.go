package githubd

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *RecoveryService) GetPushWorkflowRun(ctx context.Context, target githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
	service, ok := s.Service.(githubdgrpc.PushWorkflowService)
	if !ok {
		return githubdgrpc.PushWorkflowRun{}, status.Error(codes.Unimplemented, "githubd: push workflow lookup is not configured")
	}
	return service.GetPushWorkflowRun(ctx, target)
}

func (s *RealService) GetPushWorkflowRun(ctx context.Context, target githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
	explicitWorkflow := target.Workflow
	if target.Workflow == "" {
		target.Workflow = api.DefaultPreviewBrowserWorkflow
	}
	if target.AccountID == "" || target.InstallationID <= 0 || target.RepositoryID <= 0 || !api.ValidAgentRepository(target.Repository) ||
		!api.ValidPreviewBrowserWorkflow(target.Workflow) || !api.ValidGitHubPushBranch(target.Branch) || !api.ValidSourceConfigurationCommit(target.CommitSHA) ||
		target.RunID < 0 || target.Attempt < 0 || (target.RunID == 0) != (target.Attempt == 0) {
		return githubdgrpc.PushWorkflowRun{}, api.ErrValidation("invalid GitHub push workflow identity")
	}
	if target.CITriggerTitle != "" && (explicitWorkflow == "" || len(target.CITriggerTitle) > 200 ||
		!strings.HasPrefix(target.CITriggerTitle, api.GitHubCIDeployRunNamePrefix) || !strings.HasSuffix(target.CITriggerTitle, "/"+target.CommitSHA)) {
		return githubdgrpc.PushWorkflowRun{}, api.ErrValidation("invalid GitHub CI deploy workflow identity")
	}
	unavailable := api.ErrSourceRefUnavailable("The GitHub Actions run could not be read. Check that the GitHub installation can read Actions.")
	if err := s.VerifyCIRepository(ctx, target.AccountID, target.InstallationID, target.RepositoryID, target.Repository); err != nil {
		return githubdgrpc.PushWorkflowRun{}, unavailable
	}
	token, err := s.Tokens.Token(ctx, target.InstallationID)
	if err != nil {
		return githubdgrpc.PushWorkflowRun{}, unavailable
	}
	base := GitHubAPI + "/repos/" + target.Repository + "/actions"
	matched, ambiguous, err := s.findPushWorkflowRun(ctx, target, token, base)
	if err != nil {
		return githubdgrpc.PushWorkflowRun{}, unavailable
	}
	run := pushWorkflowResult(matched)
	run.Workflow, run.CITriggerTitle, run.Ambiguous = explicitWorkflow, target.CITriggerTitle, ambiguous
	if target.IncludeFailedJobs && run.Status == "completed" && workflowJobFailed(run.Conclusion) {
		run.Failure = s.pushWorkflowFailure(ctx, token, base, matched.HeadSHA, run)
	}
	return run, nil
}

func (s *RealService) findPushWorkflowRun(ctx context.Context, target githubdgrpc.PushWorkflowTarget, token, base string) (releaseJobRun, bool, error) {
	var out releaseJobRun
	if target.RunID > 0 {
		var run releaseJobRun
		endpoint := fmt.Sprintf("%s/runs/%d/attempts/%d", base, target.RunID, target.Attempt)
		if err := readActionsJSON(ctx, s.Auth.HTTPClient, token, endpoint, &run); err != nil {
			return out, false, err
		}
		if run.ID == target.RunID && run.Attempt == target.Attempt && matchesPushWorkflow(run, target) {
			out = run
		}
		return out, false, nil
	}
	const pageSize, searchLimit = 100, 1000
	query := url.Values{"branch": {target.Branch}, "head_sha": {target.CommitSHA}, "event": {"push"}, "per_page": {strconv.Itoa(pageSize)}}
	if target.CITriggerTitle != "" {
		// The downstream run reports the default branch's SHA and branch.
		query.Del("branch")
		query.Del("head_sha")
		query.Set("event", "workflow_run")
		if since, err := time.Parse(time.RFC3339, target.CreatedSince); err == nil {
			query.Set("created", ">="+since.UTC().Format(time.RFC3339))
		}
	}
	endpoint := base + "/workflows/" + path.Base(target.Workflow) + "/runs?"
	seen := make(map[[2]int64]int)
	for pageNumber, total := 1, 0; ; pageNumber++ {
		query.Set("page", strconv.Itoa(pageNumber))
		var page struct {
			Total int             `json:"total_count"`
			Runs  []releaseJobRun `json:"workflow_runs"`
		}
		if err := readActionsJSON(ctx, s.Auth.HTTPClient, token, endpoint+query.Encode(), &page); err != nil {
			return releaseJobRun{}, false, err
		}
		if pageNumber == 1 {
			total = page.Total
		}
		// GitHub caps filtered workflow searches. At the limit we cannot establish uniqueness.
		if total >= searchLimit {
			return releaseJobRun{}, true, nil
		}
		offset := (pageNumber - 1) * pageSize
		if page.Runs == nil || page.Total != total || len(page.Runs) != min(pageSize, total-offset) {
			return releaseJobRun{}, false, fmt.Errorf("githubd: could not read a complete page of push workflow runs")
		}
		for _, run := range page.Runs {
			key := [2]int64{run.ID, run.Attempt}
			if previousPage := seen[key]; previousPage != 0 && previousPage != pageNumber {
				return releaseJobRun{}, false, fmt.Errorf("githubd: push workflow runs changed while reading pages")
			}
			seen[key] = pageNumber
			if !matchesPushWorkflow(run, target) {
				continue
			}
			if out.ID != 0 && run.ID != out.ID {
				return releaseJobRun{}, true, nil
			}
			if run.Attempt > out.Attempt {
				out = run
			}
		}
		if offset+len(page.Runs) == total {
			return out, false, nil
		}
	}
}

func matchesPushWorkflow(run releaseJobRun, target githubdgrpc.PushWorkflowTarget) bool {
	file, _, _ := strings.Cut(run.Path, "@")
	if run.ID <= 0 || run.Attempt <= 0 || file != target.Workflow ||
		run.Repository.ID != target.RepositoryID || run.HeadRepository.ID != target.RepositoryID {
		return false
	}
	if target.CITriggerTitle != "" {
		return run.Event == "workflow_run" && run.Title == target.CITriggerTitle && api.ValidSourceConfigurationCommit(run.HeadSHA)
	}
	return run.Event == "push" && run.HeadSHA == target.CommitSHA && run.HeadBranch == target.Branch
}

func pushWorkflowResult(run releaseJobRun) githubdgrpc.PushWorkflowRun {
	if run.ID == 0 {
		return githubdgrpc.PushWorkflowRun{}
	}
	out := githubdgrpc.PushWorkflowRun{RunID: run.ID, Attempt: run.Attempt, Status: "queued", StartedAt: run.StartedAt}
	switch run.Status {
	case "in_progress":
		out.Status = "running"
	case "completed":
		out.Status = "completed"
		switch run.Conclusion {
		case "success", "failure", "cancelled", "skipped", "timed_out", "action_required", "startup_failure", "stale", "neutral":
			out.Conclusion = run.Conclusion
		default:
			out.Conclusion = "unknown"
		}
	}
	return out
}
