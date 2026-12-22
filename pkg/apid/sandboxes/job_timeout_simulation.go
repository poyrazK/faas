package sandboxes

import (
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// SimulateJobTimeouts only reads retained receipts for one saved revision.
func (h *Handler) SimulateJobTimeouts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide the step timeout, revision and window in the JSON body"))
		return
	}
	var req api.SandboxJobTimeoutSimulationRequest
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
	index := slices.IndexFunc(def.Spec.Steps, func(s api.SandboxJobStep) bool { return s.Name == req.Step })
	if index < 0 {
		api.WriteProblem(w, api.ErrValidation("step must name a step in the selected definition revision"))
		return
	}
	seconds := *req.TimeoutSeconds
	policy := def.Spec.Steps[index]
	if seconds > 0 && seconds < policy.RetryMinRuntimeSeconds {
		api.WriteProblem(w, api.ErrValidation("timeout_seconds must allow retry_min_runtime_seconds"))
		return
	}
	if seconds > stepTimeoutLimit(api.SandboxExecTimeoutMaxSec[acct.Plan.PlanIndex()], def.Spec.TimeoutSeconds) {
		api.WriteProblem(w, api.ErrValidation("timeout_seconds must fit the job timeout and plan limit"))
		return
	}
	runs, ok := h.jobSimulationHistory(w, r, acct, def.SandboxJobDefinitionRef, window)
	if !ok {
		return
	}
	out := api.SandboxJobTimeoutSimulation{Definition: def.SandboxJobDefinitionRef, Step: req.Step, Window: window,
		CurrentTimeoutSeconds: policy.TimeoutSeconds, TimeoutSeconds: seconds, Jobs: make([]api.SandboxJobTimeoutSimulationJob, 0, len(runs))}
	for i := range runs {
		job := simulateStepTimeout(&runs[i], policy, seconds)
		switch job.Outcome {
		case "unchanged":
			out.Unchanged++
		case "at_risk":
			out.AtRisk++
			if job.StepState == api.SandboxJobSucceeded {
				out.SuccessesAtRisk++
			}
			if job.RecoveryAtRisk {
				out.RecoveriesAtRisk++
			}
		case "not_run":
			out.NotRun++
		default:
			out.Inconclusive++
		}
		out.Jobs = append(out.Jobs, job)
	}
	out.Evaluated = out.Unchanged + out.AtRisk
	httpkit.WriteJSON(w, http.StatusOK, out)
}
