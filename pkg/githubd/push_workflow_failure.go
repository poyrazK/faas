package githubd

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

func workflowJobFailed(conclusion string) bool {
	switch conclusion {
	case "failure", "timed_out", "action_required", "startup_failure", "stale":
		return true
	default:
		return false
	}
}

func (s *RealService) pushWorkflowFailure(ctx context.Context, token, base, commit string, run githubdgrpc.PushWorkflowRun) *githubdgrpc.PushWorkflowFailure {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	page, ok := readReleaseJobPage(ctx, s.Auth.HTTPClient, token, base, run.RunID, run.Attempt)
	if !ok {
		return nil
	}
	const maxFailedJobs = 8
	out := &githubdgrpc.PushWorkflowFailure{Truncated: page.Total > len(page.Jobs)}
	seen := make(map[int64]bool, len(page.Jobs))
	for _, job := range page.Jobs {
		if job.ID <= 0 || job.RunID != run.RunID || job.HeadSHA != commit || seen[job.ID] {
			return nil
		}
		seen[job.ID] = true
		if job.Status != "completed" || !workflowJobFailed(job.Conclusion) {
			continue
		}
		if len(out.Jobs) == maxFailedJobs {
			out.Truncated = true
			continue
		}
		out.Jobs = append(out.Jobs, githubdgrpc.PushWorkflowFailedJob{
			ID: job.ID, Name: actionJobLabel(job.Name), Conclusion: job.Conclusion, FailedStep: job.firstFailedStep(),
		})
	}
	if len(out.Jobs) == 0 && !out.Truncated {
		return nil
	}
	return out
}
