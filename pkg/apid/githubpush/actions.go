package githubpush

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func pushReleaseNotFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, "not_found", "Not found", "no such GitHub push release or workflow attempt")
}

func observeActions(ctx context.Context, store Store, workflow githubdgrpc.PushWorkflowService, target state.GitHubPushReleaseTarget, out api.GitHubPushRelease,
	pin, runID, attempt string) (api.GitHubPushRelease, *api.Problem) {
	runNumber, runErr := strconv.ParseInt(runID, 10, 64)
	attemptNumber, attemptErr := strconv.ParseInt(attempt, 10, 64)
	if runID != "" && (runErr != nil || attemptErr != nil) {
		return api.GitHubPushRelease{}, api.ErrValidation("GitHub run ID and attempt must fit in signed 64-bit integers")
	}
	lookup := githubdgrpc.PushWorkflowTarget{
		AccountID: target.AccountID, InstallationID: target.InstallationID, RepositoryID: target.RepositoryID,
		Repository: target.Repository, Branch: target.Branch, CommitSHA: target.Commit, RunID: runNumber, Attempt: attemptNumber,
	}
	if runNumber > 0 {
		// The authenticated Actions submission derives both deployment and build IDs from this attempt.
		deployment, problem := findActionsDeployment(ctx, store, target, pin, runNumber, attemptNumber)
		if problem != nil {
			return api.GitHubPushRelease{}, problem
		}
		if deployment.DeploymentID != "" {
			out.ActionsRun = githubRunView(target.Repository, retainedActionsRun(ctx, workflow, lookup))
			out.Terminal = false
			describeDeployment(&out, deployment)
			return out, nil
		}
	}
	if workflow == nil {
		return api.GitHubPushRelease{}, pushReleaseNotFound()
	}
	run, err := workflow.GetPushWorkflowRun(ctx, lookup)
	if status.Code(err) == codes.Unimplemented && runID == "" && pin == "" {
		return out, nil
	}
	if err != nil {
		return api.GitHubPushRelease{}, api.ErrSourceRefUnavailable("Could not read the GitHub Actions push workflow.")
	}
	if run.RunID <= 0 || run.Attempt <= 0 {
		if runID != "" || pin != "" {
			return api.GitHubPushRelease{}, pushReleaseNotFound()
		}
		out.Status, out.Terminal, out.Message = "awaiting_actions", false, "Waiting for the GitHub Actions workflow for this push."
		if run.Ambiguous {
			out.Status, out.Terminal, out.Message = "actions_ambiguous", true, "Select a GitHub Actions run ID and attempt for this commit."
		}
		return out, nil
	}
	if runID != "" && (run.RunID != runNumber || run.Attempt != attemptNumber) {
		return api.GitHubPushRelease{}, pushReleaseNotFound()
	}

	out.ActionsRun = githubRunView(target.Repository, run)
	deployment, problem := findActionsDeployment(ctx, store, target, pin, run.RunID, run.Attempt)
	if problem != nil {
		return api.GitHubPushRelease{}, problem
	}
	if deployment.DeploymentID != "" {
		out.Terminal = false
		describeDeployment(&out, deployment)
		return out, nil
	}
	if pin != "" {
		return api.GitHubPushRelease{}, pushReleaseNotFound()
	}
	describeActionsWithoutDeployment(&out, run)
	return out, nil
}

func findActionsDeployment(ctx context.Context, store Store, target state.GitHubPushReleaseTarget, pin string, run, attempt int64) (state.GitHubPushDeployment, *api.Problem) {
	identity := state.GitHubPushRunIdentity{RepositoryID: target.RepositoryID, RunID: run, Attempt: attempt, Branch: target.Branch, Commit: target.Commit}
	deploymentID, buildID := apidsource.OperationIDs(identity.OperationID(), target.AppID)
	if pin != "" && pin != deploymentID {
		return state.GitHubPushDeployment{}, pushReleaseNotFound()
	}
	deployments, err := store.GitHubPushDeployments(ctx, target, []string{deploymentID})
	if err != nil {
		return state.GitHubPushDeployment{}, api.ErrCapacity("could not read the deployment for this GitHub Actions attempt")
	}
	if len(deployments) == 1 && deployments[0].DeploymentID == deploymentID && deployments[0].BuildID == buildID {
		return deployments[0], nil
	}
	return state.GitHubPushDeployment{}, nil
}

func retainedActionsRun(ctx context.Context, workflow githubdgrpc.PushWorkflowService, target githubdgrpc.PushWorkflowTarget) githubdgrpc.PushWorkflowRun {
	if workflow != nil {
		metadataCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		run, err := workflow.GetPushWorkflowRun(metadataCtx, target)
		if err == nil && !run.Ambiguous && run.RunID == target.RunID && run.Attempt == target.Attempt && run.Status != "" {
			return run
		}
	}
	return githubdgrpc.PushWorkflowRun{RunID: target.RunID, Attempt: target.Attempt, Status: "submitted"}
}

func describeActionsWithoutDeployment(out *api.GitHubPushRelease, run githubdgrpc.PushWorkflowRun) {
	out.Terminal = false
	switch run.Status {
	case "queued":
		out.Status, out.Message = "actions_queued", "The GitHub Actions attempt is queued."
	case "running":
		out.Status, out.Message = "actions_running", "The GitHub Actions attempt is running."
	case "completed":
		out.Terminal = true
		switch run.Conclusion {
		case "cancelled":
			out.Status, out.Message = "actions_cancelled", "The GitHub Actions attempt was cancelled before a release was recorded."
		case "skipped", "neutral":
			out.Status, out.Message = "actions_skipped", "The GitHub Actions attempt completed without producing a release."
		case "success", "unknown":
			out.Status, out.Message = "actions_no_deployment", "The GitHub Actions attempt completed without a verified deployment link."
		default:
			out.Status, out.Message = "actions_failed", "The GitHub Actions attempt failed before a release was recorded."
		}
	default:
		out.Status, out.Message = "awaiting_actions", "Waiting for the GitHub Actions workflow to report its status."
	}
}

func githubRunView(repo string, run githubdgrpc.PushWorkflowRun) *api.GitHubPushActionsRun {
	runURL := fmt.Sprintf("https://github.com/%s/actions/runs/%d", repo, run.RunID)
	out := &api.GitHubPushActionsRun{
		ID: strconv.FormatInt(run.RunID, 10), Attempt: strconv.FormatInt(run.Attempt, 10),
		Status: run.Status, Conclusion: run.Conclusion, Workflow: run.Workflow,
		URL: runURL + "/attempts/" + strconv.FormatInt(run.Attempt, 10),
	}
	if failure := run.Failure; failure != nil {
		out.Failure = &api.GitHubPushRunFailure{
			Jobs: make([]api.GitHubPushFailedJob, 0, len(failure.Jobs)), Truncated: failure.Truncated,
		}
		for _, job := range failure.Jobs {
			id := strconv.FormatInt(job.ID, 10)
			out.Failure.Jobs = append(out.Failure.Jobs, api.GitHubPushFailedJob{
				ID: id, Name: job.Name, Conclusion: job.Conclusion, FailedStep: job.FailedStep, URL: runURL + "/job/" + id,
			})
		}
	}
	return out
}
