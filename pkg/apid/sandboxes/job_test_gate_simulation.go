package sandboxes

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type jobSimulationHistoryStore interface {
	SandboxJobSimulationHistory(context.Context, string, api.SandboxJobDefinitionRef, int) ([]agentstore.SandboxJobReliabilityRun, error)
}

var _ jobSimulationHistoryStore = (*agentstore.Store)(nil)

func (h *Handler) jobSimulationHistory(w http.ResponseWriter, r *http.Request, acct state.Account, ref api.SandboxJobDefinitionRef, window int) ([]agentstore.SandboxJobReliabilityRun, bool) {
	store, ok := h.Jobs.(jobSimulationHistoryStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("sandbox job simulation history is unavailable"))
		return nil, false
	}
	runs, err := store.SandboxJobSimulationHistory(r.Context(), acct.ID, ref, window)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return nil, false
	}
	return runs, true
}

// SimulateJobTestGate only reads retained receipts for the selected revision.
func (h *Handler) SimulateJobTestGate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide the gate, revision and window in the JSON body"))
		return
	}
	var req api.SandboxJobTestGateSimulationRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	window, prob := req.Validate(r.PathValue("name"))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	def, ok := h.readDefinition(w, r, acct, req.Revision)
	if !ok {
		return
	}
	if def.Spec.JUnitFile == "" {
		api.WriteProblem(w, api.ErrValidation("the selected definition revision must declare junit_file"))
		return
	}
	runs, ok := h.jobSimulationHistory(w, r, acct, def.SandboxJobDefinitionRef, window)
	if !ok {
		return
	}
	out := api.SandboxJobTestGateSimulation{Definition: def.SandboxJobDefinitionRef, Mode: req.Mode, Window: window, EvaluatedAt: h.now().UTC(), Jobs: make([]api.SandboxJobTestGateSimulationJob, 0, len(runs))}
	for i := range runs {
		job := simulateTestGateJob(&runs[i], req.SandboxJobTestGate, out.EvaluatedAt)
		switch job.Outcome {
		case "passed":
			out.Passed++
		case "would_warn":
			out.WouldWarn++
		case "would_block":
			out.WouldBlock++
		default:
			out.Inconclusive++
		}
		if job.QuarantineDependent {
			out.QuarantineDependent++
		}
		out.Jobs = append(out.Jobs, job)
	}
	out.Evaluated = out.Passed + out.WouldWarn + out.WouldBlock
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func simulateTestGateJob(run *agentstore.SandboxJobReliabilityRun, gate api.SandboxJobTestGate, now time.Time) api.SandboxJobTestGateSimulationJob {
	job := api.SandboxJobTestGateSimulationJob{JobID: run.ID, JobPath: "/v1/sandbox-jobs/" + url.PathEscape(run.ID), State: run.State, Outcome: "inconclusive"}
	report := run.Progress.JUnit
	if report == nil {
		job.Reason = "missing_evidence"
		return job
	}
	job.ReportStatus = report.Status
	var totals agentstore.SandboxJobJUnitTotals
	var matches []api.SandboxJobQuarantinedTest
	switch report.Status {
	case "unavailable", "invalid", "too_large":
		if !gate.RequireReport {
			job.Reason = "report_not_required"
			return job
		}
	case "parsed":
		totals, matches, job.Reason = historicalGateInputs(run, gate, now)
		if job.Reason != "" {
			return job
		}
	default:
		job.Reason = "missing_evidence"
		return job
	}
	result := evaluateJobTestGate(gate, report.Status, totals, matches, now)
	job.Violations = result.Violations
	switch result.Outcome {
	case "failed":
		job.Outcome = "would_block"
	case "warning":
		job.Outcome = "would_warn"
	case "passed":
		job.Outcome = "passed"
		// Multiple exceptions may expire together, or the maximum may
		// tolerate the first few expirations. Report the first actual change.
		for _, match := range result.Quarantined {
			at := match.ExpiresAt
			if job.ImpactAt != nil && !at.Before(*job.ImpactAt) {
				continue
			}
			after := evaluateJobTestGate(gate, report.Status, totals, matches, at)
			if len(after.Violations) > 0 {
				job.QuarantineDependent = true
				job.ImpactAt = &at
				job.ExpiryViolations = after.Violations
			}
		}
	}
	return job
}

func historicalGateInputs(run *agentstore.SandboxJobReliabilityRun, gate api.SandboxJobTestGate, now time.Time) (agentstore.SandboxJobJUnitTotals, []api.SandboxJobQuarantinedTest, string) {
	report := run.Progress.JUnit
	var totals agentstore.SandboxJobJUnitTotals
	old := recordedTestGate(run)
	maxima := gate.MaxFailures != nil || gate.MaxErrors != nil
	switch {
	case report.Totals != nil:
		totals = *report.Totals
	case old != nil && old.ReportStatus == "parsed":
		totals = agentstore.SandboxJobJUnitTotals{Executed: old.Executed, Skipped: old.Skipped, Failures: old.Failures, Errors: old.Errors}
	default:
		// A complete legacy inventory proves how many cases ran. Its
		// combined failure bit cannot distinguish a failure from an error.
		if report.Omitted > 0 && (maxima || gate.MinTests != nil) {
			return totals, nil, "incomplete_counts"
		}
		totals.Executed = len(report.Cases)
		for _, c := range report.Cases {
			if maxima && c.Failed {
				return totals, nil, "unknown_failure_type"
			}
		}
	}
	if len(gate.Quarantine) == 0 || !maxima || totals.Failures+totals.Errors == 0 {
		return totals, nil, ""
	}
	tests := retainedTestOutcomes(run)
	hidden := totals.Failures + totals.Errors
	for _, outcome := range tests {
		if outcome != ci.JUnitPassed {
			hidden--
		}
	}
	var matches []api.SandboxJobQuarantinedTest
	for _, rule := range gate.Quarantine {
		if !now.Before(rule.ExpiresAt) {
			continue
		}
		outcome := tests[quarantineID(rule)]
		switch outcome {
		case "":
			if hidden > 0 {
				return totals, nil, "incomplete_identities"
			}
			continue
		case ci.JUnitPassed:
			continue
		case unknownTestFailure:
			switch {
			case totals.Errors == 0:
				outcome = ci.JUnitFailed
			case totals.Failures == 0:
				outcome = ci.JUnitErrored
			default:
				return totals, nil, "unknown_failure_type"
			}
		}
		matches = append(matches, api.SandboxJobQuarantinedTest{SandboxJobQuarantine: rule, Outcome: outcome})
	}
	return totals, matches, ""
}
