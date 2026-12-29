package sandboxes

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxJobSessionFailure translates known session outcomes. Session messages
// can include runtime details, so job diagnostics use customer-facing wording.
func sandboxJobSessionFailure(job *agentstore.SandboxJob, outcome, message string) *api.SandboxJobFailure {
	failure := &api.SandboxJobFailure{Phase: job.View().Phase}
	switch outcome {
	case "workspace_unavailable":
		failure.Code = api.CodeSandboxWorkspaceUnavailable
		failure.Message = "The sandbox could not restore its source snapshot."
		failure.NextAction = "Upload the source again and submit a new job."
	case "vm_lost", "lease_lost":
		failure.Code = api.SandboxJobFailureVMLost
		failure.Message = "The sandbox VM became unavailable."
		failure.NextAction = sandboxJobRetryAction(job)
		if job.State == api.SandboxJobQueued || job.State == api.SandboxJobReady && len(job.Progress.Steps) == 0 {
			failure.Message = "The sandbox VM became unavailable before the command started."
		}
	case "node_evacuated":
		failure.Code = api.SandboxJobFailureNodeEvacuated
		failure.Message = "The sandbox node was taken out of service."
		failure.NextAction = sandboxJobRetryAction(job)
	case "docker_unavailable":
		// The guest's reason names the customer's own image or dockerd.log,
		// so the job shows it (ADR-20261207161113 §8).
		failure.Code = api.CodeSandboxDockerUnavailable
		failure.Message = "Docker did not start in the job's sandbox."
		if message != "" {
			failure.Message += " " + message
		}
		failure.NextAction = "Start from a Gregale base or a template that installs docker-ce, or run the job without docker."
	case "idle", "lifetime":
		failure.Code = api.SandboxJobFailureSessionExpired
		failure.Message = "The sandbox session expired before the job completed."
		failure.NextAction = sandboxJobRetryAction(job)
	default:
		return nil
	}
	return failure
}

func sandboxJobFailure(job *agentstore.SandboxJob, problem *api.Problem) *api.SandboxJobFailure {
	if problem == nil {
		// A completed command can fail independently of a successful report save.
		failure := &api.SandboxJobFailure{
			Phase: api.SandboxJobPhaseCommand, Code: api.SandboxJobFailureCommandExit,
			Message: "The command exited with a nonzero status.", NextAction: "Review the job logs before retrying the command.",
		}
		switch {
		case job.Progress.TimedOut:
			// The guest stops a command at its limit with a signal. Naming
			// the signal ("stopped on signal 15") hid that timeout_seconds
			// was the cause.
			failure.Code = api.SandboxJobFailureTimeBudget
			failure.Message = "The command ran out of the job's time (timeout_seconds) and was stopped."
			failure.NextAction = "Review the job logs, then raise timeout_seconds or make the command faster before rerunning."
		case job.Progress.Signal != 0:
			failure.Code = api.SandboxJobFailureCommandSignaled
			failure.Message = fmt.Sprintf("The command stopped on signal %d.", job.Progress.Signal)
		}
		return failure
	}

	failure := &api.SandboxJobFailure{Phase: job.View().Phase, Code: problem.Code, Message: problem.Detail}
	if failure.Message == "" {
		failure.Message = problem.Title
	}
	switch {
	case problem.Code == api.CodeSandboxJobSecretUnavailable:
		failure.NextAction = "Check that each sandbox job secret is active, then submit a new job."
	case problem.Code == api.CodeSandboxTemplateBuildUnavailable:
		failure.NextAction = "Submit a new job to use the latest ready template build."
	case failure.Phase == api.SandboxJobPhaseSavingReport:
		failure.NextAction = "Check the report path and the account's snapshot storage before trying again."
	case failure.Phase == api.SandboxJobPhasePreparingSource:
		failure.NextAction = "Check the repository connection and source revision before submitting a new job."
	default:
		failure.NextAction = sandboxJobRetryAction(job)
	}
	return failure
}

// A job without a resolved source cannot use the rerun endpoint. A job that
// already dispatched a command may have side effects even if its VM was lost.
func sandboxJobRetryAction(job *agentstore.SandboxJob) string {
	if len(job.Progress.Steps) != 0 || job.State != api.SandboxJobQueued && job.State != api.SandboxJobReady {
		return "Review the retained logs and check whether the command made changes before retrying."
	}
	if sandboxJobTemplateHooksMayHaveRun(job) {
		return "Review possible template startup effects before rerunning this job."
	}
	if sandboxJobHasPinnedSource(job) {
		return "Rerun this job while its source is retained."
	}
	return "Submit the original source and command as a new job."
}

func sandboxJobHasPinnedSource(job *agentstore.SandboxJob) bool {
	return job.Request.SnapshotID != "" || job.Progress.Checkout != nil && canonicalSandboxSHA(job.Progress.Checkout.CommitSHA)
}

// A template can execute customer code before the job command is dispatched.
func sandboxJobTemplateHooksMayHaveRun(job *agentstore.SandboxJob) bool {
	if build := job.Request.TemplateBuild; build != nil {
		return build.StartCmd != "" || build.ReadyCmd != ""
	}
	// A missing retained build does not prove that the template had no hooks.
	return job.Request.Template != "" || job.Request.TemplateID != ""
}

// Read the durable dispatch checkpoint before cleanup overwrites the state.
// A missing handle in starting does not prove the command was never sent.
func sandboxJobTerminalOutcome(job *agentstore.SandboxJob, state string) *api.SandboxJobOutcome {
	outcome := &api.SandboxJobOutcome{
		Category:         api.SandboxJobOutcomeUnknown,
		CommandStatus:    api.SandboxJobCommandUnknown,
		RetryDisposition: api.SandboxJobRetryReviewRequired,
	}
	switch {
	case job.Progress.ExitCodeObserved && job.Progress.ExitCode != nil || job.Progress.Signal != 0:
		outcome.CommandStatus = api.SandboxJobCommandCompleted
	case job.Progress.Handle != "":
		outcome.CommandStatus = api.SandboxJobCommandStarted
	case len(job.Progress.Steps) > 0 && job.State == api.SandboxJobReady:
		// A prior step may have made changes even between dispatches.
		outcome.CommandStatus = api.SandboxJobCommandStarted
	case job.State == api.SandboxJobQueued || job.State == api.SandboxJobReady:
		outcome.CommandStatus = api.SandboxJobCommandNotStarted
	}
	switch state {
	case api.SandboxJobSucceeded:
		if outcome.CommandStatus == api.SandboxJobCommandCompleted {
			outcome.Category = api.SandboxJobOutcomeSuccess
			outcome.RetryDisposition = api.SandboxJobRetryNotRecommended
		}
	case api.SandboxJobCancelled:
		outcome.Category = api.SandboxJobOutcomeCancelled
		if outcome.CommandStatus == api.SandboxJobCommandNotStarted {
			outcome.RetryDisposition = api.SandboxJobRetryNotRecommended
		}
	case api.SandboxJobFailed:
		failure := job.Progress.Failure
		if failure == nil {
			break
		}
		switch {
		case failure.Code == api.SandboxJobFailureCommandExit || failure.Code == api.SandboxJobFailureCommandSignaled || failure.Code == api.SandboxJobFailureTimeBudget:
			outcome.Category = api.SandboxJobOutcomeCommand
		case failure.Phase == api.SandboxJobPhaseSavingReport:
			outcome.Category = api.SandboxJobOutcomeReport
		case failure.Code == api.SandboxJobFailureVMLost || failure.Code == api.SandboxJobFailureNodeEvacuated:
			outcome.Category = api.SandboxJobOutcomeInfrastructure
			if outcome.CommandStatus == api.SandboxJobCommandNotStarted && sandboxJobHasPinnedSource(job) && !sandboxJobTemplateHooksMayHaveRun(job) {
				outcome.RetryDisposition = api.SandboxJobRetryIfSourceRetained
			}
		case failure.Phase == api.SandboxJobPhasePreparingSource ||
			failure.Code == api.CodeSandboxWorkspaceUnavailable ||
			failure.Code == api.CodeSandboxTemplateBuildUnavailable ||
			failure.Code == api.CodeSandboxDockerUnavailable ||
			failure.Code == api.CodeSandboxJobSecretUnavailable:
			outcome.Category = api.SandboxJobOutcomeSetup
		}
	}
	return outcome
}
