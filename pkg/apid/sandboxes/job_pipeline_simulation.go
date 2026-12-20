package sandboxes

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type pipelineGateHistoryStore interface {
	SandboxPipelineGateHistory(context.Context, string, string, int) ([]agentstore.SandboxPipelineGateSample, error)
}

var _ pipelineGateHistoryStore = (*agentstore.Store)(nil)

// SimulatePipelineGate reads retained measurements without admitting work or
// changing any workflow, its recorded gate, or the baseline of a later run.
func (h *Handler) SimulatePipelineGate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) {
		return
	}
	store, ok := h.Jobs.(pipelineGateHistoryStore)
	if !ok {
		api.WriteProblem(w, api.ErrSandboxUnsupported("pipeline", "pipeline gate history is unavailable"))
		return
	}
	run, err := uuid.Parse(r.PathValue("id"))
	if err != nil || run == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("expected a workflow run UUID"))
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide the growth limits and window in the JSON body"))
		return
	}
	var req api.SandboxPipelineGateSimulationRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	gate, window, prob := req.Policy()
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	samples, err := store.SandboxPipelineGateHistory(r.Context(), acct.ID, run.String(), window)
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Pipeline unavailable", "the requested pipeline is unavailable"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	out := api.SandboxPipelineGateSimulation{RunID: run.String(), Window: window, Runs: make([]api.SandboxPipelineGateSimulationRun, 0, len(samples))}
	for _, sample := range samples {
		result := simulatePipelineGate(sample, gate)
		switch result.Outcome {
		case "passed":
			out.Passed++
		case "failed":
			result.Outcome = "would_fail"
			out.WouldFail++
		default:
			out.NotEvaluated++
		}
		for _, check := range result.Checks {
			if check.Outcome != "exceeded" {
				continue
			}
			switch check.Metric {
			case "command_ms":
				out.Violations.Duration++
			case "peak_mb":
				out.Violations.Memory++
			case "artifact_bytes":
				out.Violations.ArtifactSize++
			}
		}
		out.Runs = append(out.Runs, api.SandboxPipelineGateSimulationRun{
			RunID: sample.Current.RunID, Status: sample.Current.Status, SandboxPipelineGateResult: result,
		})
	}
	out.Evaluated = out.Passed + out.WouldFail
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func simulatePipelineGate(sample agentstore.SandboxPipelineGateSample, policy api.SandboxPipelineRegressionGate) api.SandboxPipelineGateResult {
	current := sample.Current
	skipped := api.SandboxPipelineGateResult{Mode: policy.Mode, Outcome: "not_evaluated"}
	if sample.Baseline != nil {
		skipped.BaselineRunID = sample.Baseline.RunID
	}
	if sample.Cancelled {
		skipped.Reason = "cancelled"
		return skipped
	}
	// A live gate fires only after a successful final command and quality
	// check. If that gate alone failed the step, its work is still usable.
	last := ""
	recorded := current.GateResult
	if current.Status != state.WorkflowRunStatusSucceeded {
		stages := current.Estimate.Stages
		if current.Status != state.WorkflowRunStatusFailed || recorded == nil || recorded.Outcome != "failed" ||
			len(stages) == 0 || current.Statuses[stages[len(stages)-1].Name] != state.WorkflowStepStatusFailed {
			skipped.Reason = "workflow_failed"
			return skipped
		}
		last = stages[len(stages)-1].Name
	}
	if recorded != nil && recorded.BaselineRunID != "" && sample.Baseline == nil {
		skipped.Reason = "baseline_unavailable"
		return skipped
	}
	return evaluatePipelineGate(current, sample.Baseline, policy, last)
}
