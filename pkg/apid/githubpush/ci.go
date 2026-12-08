package githubpush

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func observeCI(ctx context.Context, store Store, handoffs state.GitHubCIReleaseStore, workflow githubdgrpc.PushWorkflowService,
	target state.GitHubPushReleaseTarget, out api.GitHubPushRelease, pin string, selection api.GitHubPushRunSelection) (api.GitHubPushRelease, *api.Problem) {
	upstream, upstreamOK := parseCIWorkflowAttempt(selection.RunID, selection.RunAttempt)
	downstream, downstreamOK := parseCIWorkflowAttempt(selection.DeployRunID, selection.DeployRunAttempt)
	if !upstreamOK || !downstreamOK {
		return api.GitHubPushRelease{}, api.ErrValidation("GitHub run ID and attempt must fit in signed 64-bit integers")
	}
	out.Terminal = false
	if upstream.run != 0 && (pin != "" || downstream.run != 0) {
		// The handoff was authenticated against a successful upstream attempt.
		// The deployment ID and build must still match the saved handoff.
		ci := githubdgrpc.PushWorkflowRun{RunID: upstream.run, Attempt: upstream.number, Status: "completed", Conclusion: "success"}
		retained := out
		retained.CIRun = githubRunView(target.Repository, ci)
		resolved, problem := observeCIHandoffs(ctx, store, handoffs, target, retained, ci, pin, downstream)
		if problem != nil || resolved.Status != "awaiting_ci_deploy" {
			if resolved.DeploymentID != "" {
				resolved = enrichRetainedCI(ctx, workflow, target, upstream, resolved)
			}
			return resolved, problem
		}
	}
	if workflow == nil {
		return api.GitHubPushRelease{}, api.ErrSourceRefUnavailable("could not read the configured GitHub CI workflow")
	}
	run, err := readCIWorkflow(ctx, workflow, target, upstream)
	if err != nil || run.Workflow != target.CIGate.Workflow {
		return api.GitHubPushRelease{}, api.ErrSourceRefUnavailable("could not read the configured GitHub CI workflow")
	}
	if upstream.run != 0 && (run.RunID != upstream.run || run.Attempt != upstream.number) {
		return api.GitHubPushRelease{}, pushReleaseNotFound()
	}
	if run.Ambiguous {
		out.Status, out.Terminal, out.Message = "ci_ambiguous", true, "Select a run and attempt of the configured CI workflow on GitHub."
		return out, nil
	}
	if run.RunID <= 0 || run.Attempt <= 0 {
		if pin != "" || downstream.run != 0 {
			return api.GitHubPushRelease{}, pushReleaseNotFound()
		}
		out.Status, out.Message = "awaiting_ci", "Waiting for the configured GitHub CI workflow."
		return out, nil
	}
	out.CIRun = githubRunView(target.Repository, run)
	if run.Status != "completed" || run.Conclusion != "success" {
		if pin != "" || downstream.run != 0 {
			return api.GitHubPushRelease{}, pushReleaseNotFound()
		}
		describeCIGate(&out, run)
		return out, nil
	}
	resolved, problem := observeCIHandoffs(ctx, store, handoffs, target, out, run, pin, downstream)
	if problem != nil || resolved.Status != "awaiting_ci_deploy" {
		return resolved, problem
	}
	return observeCIDownstream(ctx, store, handoffs, workflow, target, resolved, run, downstream)
}

func readCIWorkflow(ctx context.Context, workflow githubdgrpc.PushWorkflowService, target state.GitHubPushReleaseTarget, attempt ciWorkflowAttempt) (githubdgrpc.PushWorkflowRun, error) {
	return workflow.GetPushWorkflowRun(ctx, githubdgrpc.PushWorkflowTarget{
		AccountID: target.AccountID, InstallationID: target.InstallationID, RepositoryID: target.RepositoryID,
		Repository: target.Repository, Branch: target.Branch, CommitSHA: target.Commit, RunID: attempt.run, Attempt: attempt.number,
		Workflow: target.CIGate.Workflow, IncludeFailedJobs: true,
	})
}

func enrichRetainedCI(ctx context.Context, workflow githubdgrpc.PushWorkflowService, target state.GitHubPushReleaseTarget,
	upstream ciWorkflowAttempt, out api.GitHubPushRelease) api.GitHubPushRelease {
	// The retained handoff has run identities, but no workflow filenames.
	out.ActionsRun.Workflow = ""
	if workflow != nil {
		metadataCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		run, err := readCIWorkflow(metadataCtx, workflow, target, upstream)
		if err == nil && run.Workflow == target.CIGate.Workflow && run.RunID == upstream.run && run.Attempt == upstream.number &&
			run.Status == "completed" && run.Conclusion == "success" {
			out.CIRun = githubRunView(target.Repository, run)
			out.ActionsRun.Workflow = target.CIGate.DeployWorkflow
		}
	}
	return out
}

type ciWorkflowAttempt struct{ run, number int64 }

func parseCIWorkflowAttempt(run, attempt string) (ciWorkflowAttempt, bool) {
	if run == "" {
		return ciWorkflowAttempt{}, true
	}
	id, idErr := strconv.ParseInt(run, 10, 64)
	number, numberErr := strconv.ParseInt(attempt, 10, 64)
	return ciWorkflowAttempt{id, number}, idErr == nil && numberErr == nil
}

func observeCIDownstream(ctx context.Context, store Store, handoffs state.GitHubCIReleaseStore, workflow githubdgrpc.PushWorkflowService,
	target state.GitHubPushReleaseTarget, out api.GitHubPushRelease, ci githubdgrpc.PushWorkflowRun, selection ciWorkflowAttempt) (api.GitHubPushRelease, *api.Problem) {
	title := fmt.Sprintf("%s%s/%d/%d/%s", api.GitHubCIDeployRunNamePrefix, out.App, ci.RunID, ci.Attempt, target.Commit)
	run, err := workflow.GetPushWorkflowRun(ctx, githubdgrpc.PushWorkflowTarget{
		AccountID: target.AccountID, InstallationID: target.InstallationID, RepositoryID: target.RepositoryID,
		Repository: target.Repository, Branch: target.Branch, CommitSHA: target.Commit, Workflow: target.CIGate.DeployWorkflow,
		RunID: selection.run, Attempt: selection.number, IncludeFailedJobs: true, CITriggerTitle: title, CreatedSince: ci.StartedAt,
	})
	if err != nil || run.CITriggerTitle != title || run.Workflow != target.CIGate.DeployWorkflow {
		if selection.run != 0 {
			return api.GitHubPushRelease{}, api.ErrSourceRefUnavailable("could not read the selected downstream GitHub workflow attempt")
		}
		out.Status = "actions_unavailable"
		out.Message = fmt.Sprintf("Could not read %s on GitHub. If this persists, check that the deploy workflow exists and the GitHub App can read Actions.", target.CIGate.DeployWorkflow)
		return out, nil
	}
	if run.Ambiguous && selection.run == 0 {
		out.Status, out.Terminal, out.Message = "actions_ambiguous", true, "Select the downstream run and attempt for this GitHub CI attempt."
		return out, nil
	}
	if selection.run != 0 && (run.RunID != selection.run || run.Attempt != selection.number) {
		return api.GitHubPushRelease{}, pushReleaseNotFound()
	}
	if run.RunID <= 0 || run.Attempt <= 0 {
		return out, nil
	}
	if run.Status == "completed" {
		// The workflow may have submitted between the first handoff read and this GitHub snapshot.
		again, problem := observeCIHandoffs(ctx, store, handoffs, target, out, ci, "", ciWorkflowAttempt{run.RunID, run.Attempt})
		if problem != nil || again.Status != "awaiting_ci_deploy" {
			return again, problem
		}
	}
	out.ActionsRun = githubRunView(target.Repository, run)
	describeActionsWithoutDeployment(&out, run)
	return out, nil
}

func describeCIGate(out *api.GitHubPushRelease, run githubdgrpc.PushWorkflowRun) {
	switch run.Status {
	case "queued":
		out.Status, out.Message = "ci_queued", "The required GitHub CI attempt is queued."
	case "running":
		out.Status, out.Message = "ci_running", "The required GitHub CI attempt is running."
	case "completed":
		out.Terminal = true
		switch run.Conclusion {
		case "cancelled":
			out.Status, out.Message = "ci_cancelled", "The required GitHub CI attempt was cancelled."
		case "skipped", "neutral":
			out.Status, out.Message = "ci_skipped", "The required GitHub CI attempt completed without a successful result."
		default:
			out.Status, out.Message = "ci_failed", "The required GitHub CI attempt failed."
		}
	default:
		out.Status, out.Message = "awaiting_ci", "Waiting for the required GitHub CI attempt to report its status."
	}
}

func observeCIHandoffs(ctx context.Context, store Store, handoffs state.GitHubCIReleaseStore, target state.GitHubPushReleaseTarget,
	out api.GitHubPushRelease, ci githubdgrpc.PushWorkflowRun, pin string, deploy ciWorkflowAttempt) (api.GitHubPushRelease, *api.Problem) {
	runs, err := handoffs.GitHubCIReleaseHandoffs(ctx, target, ci.RunID, ci.Attempt, deploy.run, deploy.number)
	if err != nil {
		return api.GitHubPushRelease{}, api.ErrCapacity("could not read deployments submitted for this CI attempt")
	}
	type attempt struct {
		run, number int64
		build       string
	}
	attempts := make(map[string]attempt, len(runs))
	ids := make([]string, 0, len(runs))
	for _, run := range runs {
		id, build := apidsource.OperationIDs(run.OperationID(), target.AppID)
		if pin == "" || id == pin {
			ids = append(ids, id)
			attempts[id] = attempt{run: run.RunID, number: run.Attempt, build: build}
		}
	}
	var matches []state.GitHubPushDeployment
	if len(ids) > 0 {
		deployments, err := store.GitHubPushDeployments(ctx, target, ids)
		if err != nil {
			return api.GitHubPushRelease{}, api.ErrCapacity("could not read the exact deployment from GitHub CI")
		}
		for _, deployment := range deployments {
			if identity, ok := attempts[deployment.DeploymentID]; ok && identity.build == deployment.BuildID {
				matches = append(matches, deployment)
			}
		}
	}
	switch {
	case pin != "" && len(matches) == 0:
		return api.GitHubPushRelease{}, pushReleaseNotFound()
	case len(matches) > 1 || pin == "" && len(runs) > state.GitHubPushDeliveryLimit:
		out.Status, out.Terminal, out.Message = "ambiguous", true, "Select the exact deployment submitted for this CI attempt."
		for _, deployment := range matches {
			out.DeploymentIDs = append(out.DeploymentIDs, deployment.DeploymentID)
		}
		sort.Strings(out.DeploymentIDs)
	case len(matches) == 1:
		attempt := attempts[matches[0].DeploymentID]
		out.ActionsRun = githubRunView(target.Repository, githubdgrpc.PushWorkflowRun{RunID: attempt.run, Attempt: attempt.number, Status: "submitted", Workflow: target.CIGate.DeployWorkflow})
		describeDeployment(&out, matches[0])
	default:
		out.Status, out.Message = "awaiting_ci_deploy", "The required CI attempt passed. Waiting for the downstream workflow to submit its deployment."
	}
	return out, nil
}
