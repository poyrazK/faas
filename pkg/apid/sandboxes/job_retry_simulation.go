package sandboxes

import (
	"net/http"
	"net/url"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (h *Handler) SimulateJobRetries(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide the retry policy, revision and window in the JSON body"))
		return
	}
	var req api.SandboxJobRetrySimulationRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	policy, window, prob := req.Policy(r.PathValue("name"))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	def, ok := h.readDefinition(w, r, acct, req.Revision)
	if !ok {
		return
	}
	index := slices.IndexFunc(def.Spec.Steps, func(s api.SandboxJobStep) bool { return s.Name == req.Step })
	if index < 0 {
		api.WriteProblem(w, api.ErrValidation("step must name a step in the selected definition revision"))
		return
	}
	current := def.Spec.Steps[index]
	policy.TimeoutSeconds = current.TimeoutSeconds
	if prob := policy.ValidateRetryBudget(stepTimeoutLimit(api.SandboxExecTimeoutMaxSec[acct.Plan.PlanIndex()], def.Spec.TimeoutSeconds)); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	runs, ok := h.jobSimulationHistory(w, r, acct, def.SandboxJobDefinitionRef, window)
	if !ok {
		return
	}
	out := api.SandboxJobRetrySimulation{Definition: def.SandboxJobDefinitionRef, Step: req.Step, Window: window, Jobs: make([]api.SandboxJobRetrySimulationJob, 0, len(runs))}
	var savedMBMillis int64
	for i := range runs {
		job, cost := simulateJobRetries(&runs[i], policy, current.RetryReserveSeconds)
		switch job.Outcome {
		case "not_run":
			out.NotRun++
		case "inconclusive":
			out.Inconclusive++
		case "unchanged":
			out.Unchanged++
		case "lost_recovery":
			out.LostRecoveries++
		}
		job.SavedComputeMBSeconds = float64(cost.computeMBMillis) / 1000
		job.SavedBackoffMS = cost.backoffMS
		savedMBMillis += cost.computeMBMillis
		out.SavedBackoffMS += job.SavedBackoffMS
		out.AvoidedRetries += job.AvoidedRetries
		out.CappedRetries += job.CappedRetries
		out.Jobs = append(out.Jobs, job)
	}
	out.Evaluated = len(out.Jobs) - out.NotRun - out.Inconclusive
	out.SavedComputeMBSeconds = float64(savedMBMillis) / 1000
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Replay only the observed prefix. Stopping earlier has a known cost.
// Changing the timing or dispatching an extra command has no observed result.
func simulateJobRetries(run *agentstore.SandboxJobReliabilityRun, policy api.SandboxJobStep, previousReserve int) (api.SandboxJobRetrySimulationJob, retryCost) {
	job := api.SandboxJobRetrySimulationJob{JobID: run.ID, JobPath: "/v1/sandbox-jobs/" + url.PathEscape(run.ID), Outcome: "inconclusive"}
	var cost retryCost
	step := recordedStep(run, policy.Name)
	if step == nil || step.State == api.SandboxJobStepSkipped {
		job.Outcome = "not_run"
		return job, cost
	}
	job.StepState, job.Attempts = step.State, step.Attempts
	if problem := attemptEvidenceProblem(step); problem != "" {
		job.Reason = problem
		return job, cost
	}
	progress := run.Progress
	history := step.AttemptHistory
	for i, a := range history {
		if a.State == api.SandboxJobSucceeded || a.Signal != 0 {
			break
		}
		progress.ExitCode = a.ExitCode
		reason, at := jobRetryDecision(policy, &progress, a.Attempt, *a.FinishedAt)
		if (policy.RetryBackoffSeconds > 0 || hasRetryBudget(policy) || previousReserve > 0) && (at != nil || retryBudgetReason(reason)) &&
			(progress.TimeoutSeconds <= 0 || step.StartedAt == nil) {
			job.Reason = "missing_time_budget"
			return job, cost
		}
		if at == nil && (a.RetryAt == nil || a.RetrySkippedAt != nil) {
			continue
		}
		if at != nil && a.RetryAt != nil && at.Equal(*a.RetryAt) {
			reason = replayRetryDispatch(&job, &progress, history[i:], policy, previousReserve)
			if reason == "" {
				continue
			}
			if !retryBudgetReason(reason) {
				job.DecisionAttempt, job.ExitCode, job.Reason = a.Attempt, a.ExitCode, reason
				return job, cost
			}
			job.SkippedAtDispatch = true
			at = nil
		}
		job.DecisionAttempt, job.ExitCode = a.Attempt, a.ExitCode
		switch {
		case a.RetryAt == nil:
			job.Reason = "additional_retry"
		case at != nil:
			job.Reason = "backoff_changed"
		case run.RAMMB <= 0:
			job.Reason = "missing_compute_evidence"
		default:
			job.Outcome = "retries_avoided"
			if step.State == api.SandboxJobSucceeded {
				job.Outcome = "lost_recovery"
			}
			job.Reason = reason
			job.AvoidedRetries = len(history) - i - 1
			cost.add(history, i+1, run.RAMMB)
			if job.SkippedAtDispatch {
				// A late refusal cannot save the delay already spent waiting.
				cost.backoffMS -= a.RetryAt.Sub(*a.FinishedAt).Milliseconds()
			}
		}
		return job, cost
	}
	job.Outcome = "unchanged"
	return job, cost
}

// Matching schedules may still diverge at the actual worker pickup time.
// A completed skip has a timestamp but no following attempt to replay.
func replayRetryDispatch(job *api.SandboxJobRetrySimulationJob, p *agentstore.SandboxJobProgress, history []api.SandboxJobStepAttempt, policy api.SandboxJobStep, previousReserve int) string {
	if skipped := history[0].RetrySkippedAt; skipped != nil {
		if _, reason := retryRuntime(policy, remainingJobBudget(p, p.TimeoutSeconds, *skipped)); hasRetryBudget(policy) && reason != "" {
			return ""
		}
		return "additional_retry"
	}
	if !hasRetryBudget(policy) && previousReserve == 0 {
		return ""
	}
	next := history[1]
	limit, reason := retryRuntime(policy, remainingJobBudget(p, p.TimeoutSeconds, next.StartedAt))
	if reason != "" || policy.RetryReserveSeconds == previousReserve {
		return reason
	}
	if next.TimeoutMS <= 0 {
		return "missing_retry_timeout"
	}
	ms := int(limit.Milliseconds())
	if ms < next.TimeoutMS {
		job.CappedRetries++
	}
	// Observed wall time includes polling. Once a changed cap could
	// affect the exit, the remaining history cannot establish savings.
	if ms != next.TimeoutMS && (next.Signal != 0 || next.DurationMS >= int64(min(ms, next.TimeoutMS))) {
		return "retry_timeout_changed"
	}
	return ""
}
