package sandboxes

import (
	"context"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type jobReliabilityStore interface {
	SandboxJobReliabilityHistory(context.Context, string, api.SandboxJobDefinitionRef) ([]agentstore.SandboxJobReliabilityRun, error)
}

var _ jobReliabilityStore = (*agentstore.Store)(nil)

func (h *Handler) JobReliability(w http.ResponseWriter, r *http.Request, acct state.Account) {
	revision, prob := definitionRevision(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var opts api.SandboxJobReliabilityOptions
	if values, ok := r.URL.Query()["headroom_percent"]; ok {
		n, err := strconv.Atoi(values[0])
		if err != nil || len(values) != 1 {
			api.WriteProblem(w, api.ErrValidation("provide one integer headroom_percent"))
			return
		}
		opts.HeadroomPercent = &n
	}
	headroom, prob := opts.TimeoutHeadroom()
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	def, ok := h.readDefinition(w, r, acct, revision)
	if !ok {
		return
	}
	store, ok := h.Jobs.(jobReliabilityStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("sandbox job reliability history is unavailable"))
		return
	}
	runs, err := store.SandboxJobReliabilityHistory(r.Context(), acct.ID, def.SandboxJobDefinitionRef)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	out := jobReliability(def, runs, headroom, api.SandboxExecTimeoutMaxSec[acct.Plan.PlanIndex()])
	if out.JUnit != nil {
		out.JUnit.Quarantine = quarantineHealth(def.Spec.TestGate, runs, h.now().UTC())
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Keep quality checks, cancellation and retry counting identical in
// reliability reports and cross-revision comparisons.
func jobOutcomeCounts(def api.SandboxJobDefinition, runs []agentstore.SandboxJobReliabilityRun) (api.SandboxJobReliability, int) {
	retriedJobs := 0
	out := api.SandboxJobReliability{Definition: def.SandboxJobDefinitionRef, Window: api.SandboxJobHistoryWindow, Jobs: len(runs),
		Steps: make([]api.SandboxJobStepReliability, len(def.Spec.Steps))}
	steps := make(map[string]*api.SandboxJobStepReliability)
	for i, step := range def.Spec.Steps {
		out.Steps[i].Name = step.Name
		steps[step.Name] = &out.Steps[i]
	}
	for i := range runs {
		run := &runs[i]
		if run.State == api.SandboxJobCancelled {
			out.Cancelled++
			continue
		}
		if run.InfrastructureRetry > 0 {
			out.InfrastructureRetries++
		}
		retried := recordJobAttempts(&out, steps, run)
		if retried || run.InfrastructureRetry > 0 {
			retriedJobs++
		}
		switch {
		case run.State == api.SandboxJobFailed:
			recordJobFailure(&out.Failures, run.Progress.Outcome)
		case run.Progress.Quality != nil && !run.Progress.Quality.Passed:
			out.Failures.Quality++
		case def.Spec.MissingQuality(run.Progress.Quality):
			out.Failures.Unknown++
		default:
			out.Successes++
			if !retried && run.InfrastructureRetry == 0 {
				out.FirstPasses++
			}
		}
	}
	if n := out.Jobs - out.Cancelled; n > 0 {
		first, eventual := float64(out.FirstPasses)/float64(n), float64(out.Successes)/float64(n)
		out.FirstAttemptSuccessRate = &first
		out.EventualSuccessRate = &eventual
	}
	return out, retriedJobs
}

func jobReliability(def api.SandboxJobDefinition, runs []agentstore.SandboxJobReliabilityRun, headroom, planLimit int) api.SandboxJobReliability {
	out, _ := jobOutcomeCounts(def, runs)
	for i := range out.Steps {
		summarizeStepRetries(&out.Steps[i], runs)
		out.Steps[i].Timeout = stepTimeoutStats(def.Spec.Steps[i], runs, headroom, stepTimeoutLimit(planLimit, def.Spec.TimeoutSeconds))
	}
	out.FailureGroups, out.OmittedFailureGroups = jobFailureGroups(def.Spec, runs)
	if def.Spec.JUnitFile != "" {
		out.JUnit = jobTestReliability(runs)
	}
	return out
}

func recordJobFailure(f *api.SandboxJobReliabilityFailures, outcome *api.SandboxJobOutcome) {
	if outcome == nil {
		f.Unknown++
		return
	}
	switch outcome.Category {
	case api.SandboxJobOutcomeCommand:
		f.Command++
	case api.SandboxJobOutcomeInfrastructure:
		f.Infrastructure++
	case api.SandboxJobOutcomeSetup:
		f.Setup++
	case api.SandboxJobOutcomeReport:
		f.Report++
	default:
		f.Unknown++
	}
}

// A retry proves the preceding exit failed. Legacy durations include every
// attempt and the wait between dispatches, so never split a combined duration.
func recordJobAttempts(out *api.SandboxJobReliability, steps map[string]*api.SandboxJobStepReliability, run *agentstore.SandboxJobReliabilityRun) bool {
	p := &run.Progress
	retried := false
	failures := 0
	var legacyMS int64
	legacyMeasured := 0
	for _, s := range p.Steps {
		row := steps[s.Name]
		if row == nil || s.Attempts == 0 || s.State == api.SandboxJobStepSkipped {
			continue
		}
		row.Executions++
		if s.Attempts > 1 {
			retried = true
			row.RetriedJobs++
			row.Retries += s.Attempts - 1
			failures += s.Attempts - 1
			if s.State == api.SandboxJobSucceeded {
				row.Recoveries++
			}
		}
		if s.State == api.SandboxJobFailed {
			row.Failures++
			if failedExit(s.ExitCode, s.Signal) {
				failures++
				if s.Attempts == 1 && s.StartedAt != nil && s.FinishedAt != nil && !s.FinishedAt.Before(*s.StartedAt) {
					legacyMeasured++
					legacyMS += s.DurationMS
				}
			}
		}
	}
	if len(steps) == 0 && failedExit(p.ExitCode, p.Signal) {
		failures++
		for _, phase := range p.Timeline {
			if phase.Name == api.SandboxJobPhaseCommand && phase.FinishedAt != nil && !phase.FinishedAt.Before(phase.StartedAt) {
				legacyMS = phase.FinishedAt.Sub(phase.StartedAt).Milliseconds()
				legacyMeasured = 1
				break
			}
		}
	}
	measured, ms := len(p.FailedAttemptMS), int64(0)
	if measured == 0 {
		measured, ms = legacyMeasured, legacyMS
	} else {
		for _, duration := range p.FailedAttemptMS {
			ms += duration
		}
	}
	if run.RAMMB > 0 {
		out.FailedAttemptComputeMBMillis += int64(run.RAMMB) * ms
	} else {
		measured = 0
	}
	out.UnmeasuredFailedAttempts += max(0, failures-measured)
	return retried
}
