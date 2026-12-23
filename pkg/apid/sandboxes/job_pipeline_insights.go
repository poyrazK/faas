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

type pipelineReportStore interface {
	pipelineCapacityStore
	SandboxPipelineReports(context.Context, string, string) ([]agentstore.SandboxPipelineReport, error)
}

var _ pipelineReportStore = (*agentstore.Store)(nil)

// PipelineInsights never fetches logs or checks out sources. A retained
// run remains readable when new pipeline admissions are disabled.
func (h *Handler) PipelineInsights(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) {
		return
	}
	store, ok := h.Jobs.(pipelineReportStore)
	if !ok {
		api.WriteProblem(w, api.ErrSandboxUnsupported("pipeline", "pipeline insights are unavailable"))
		return
	}
	run, err := uuid.Parse(r.PathValue("id"))
	if err != nil || run == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("expected a workflow run UUID"))
		return
	}
	reports, err := store.SandboxPipelineReports(r.Context(), acct.ID, run.String())
	if errors.Is(err, agentstore.ErrNotFound) || (err == nil && len(reports) == 0) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Sandbox pipeline not found", "the account has no plan for this run"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	capacity, err := store.SandboxPipelineCapacity(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	target := reports[0]
	daily, err := store.SandboxPipelineDailyUsage(r.Context(), acct.ID, target.AppID, target.WorkflowName, target.Estimate.UsagePolicy)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	out := pipelineInsights(target, reports[1:])
	out.DailyUsage = &daily
	out.Capacity = &capacity
	out.CapacityWait = reports[0].CapacityWait
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func addPipelineUsage(total *api.SandboxPipelineUsage, u api.SandboxPipelineUsage) {
	total.Attempts += u.Attempts
	total.Pending += u.Pending
	total.MissingTimelines += u.MissingTimelines
	total.ProvisioningMS += u.ProvisioningMS
	total.CommandMS += u.CommandMS
	total.ComputeMBMillis += u.ComputeMBMillis
	total.ArtifactBytes += u.ArtifactBytes
	total.Retries += u.Retries
	total.Cache.Hits += u.Cache.Hits
	total.Cache.Misses += u.Cache.Misses
	total.Cache.Unavailable += u.Cache.Unavailable
}

// History includes only successful, complete runs with the same resolved
// configuration, the same executed stages and one attempt per active stage.
// A resumed run still reports all its work, but cannot distort the baseline.
func pipelineSample(r agentstore.SandboxPipelineReport) (map[string]*agentstore.SandboxPipelineMeasurement, int64) {
	if r.Status != state.WorkflowRunStatusSucceeded || r.Signature == "" || len(r.Retries) != 0 {
		return nil, 0
	}
	samples := make(map[string]*agentstore.SandboxPipelineMeasurement)
	var total int64
	for _, a := range r.Attempts {
		if a.Usage == nil || a.Usage.MissingTimelines != 0 || a.Usage.CommandMS <= 0 || samples[a.Name] != nil || r.Statuses[a.Name] != state.WorkflowStepStatusSucceeded {
			return nil, 0
		}
		samples[a.Name] = a.Usage
		total += a.Usage.CommandMS
	}
	for _, s := range r.Estimate.Stages {
		if samples[s.Name] == nil && r.Statuses[s.Name] != state.WorkflowStepStatusSkipped {
			return nil, 0
		}
	}
	return samples, total
}

func pipelineInsights(target agentstore.SandboxPipelineReport, history []agentstore.SandboxPipelineReport) api.SandboxPipelineInsights {
	out := api.SandboxPipelineInsights{
		GateResult: target.GateResult,
		RunID:      target.RunID, WorkflowName: target.WorkflowName, Status: target.Status,
		SupersededBy: target.SupersededBy, DebounceUntil: target.DebounceUntil,
		Estimate: target.Estimate, Remaining: target.Balance(),
	}
	current, elapsed := pipelineSample(target)
	commands, peaks := map[string][]int64{}, map[string][]int64{}
	var past []int64
	var observed *int64
	if len(current) > 0 {
		observed = &elapsed
		for _, r := range history {
			if r.Signature != target.Signature || r.RunID == target.RunID {
				continue
			}
			samples, total := pipelineSample(r)
			if len(samples) != len(current) {
				continue
			}
			match := true
			for name := range current {
				if samples[name] == nil {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			past = append(past, total)
			for name, m := range samples {
				commands[name] = append(commands[name], m.CommandMS)
				if m.PeakMB != nil {
					peaks[name] = append(peaks[name], *m.PeakMB)
				}
			}
		}
	}
	out.ComparableRuns = len(past)
	out.CommandMS = jobMetric(observed, past, api.SandboxJobRegressionTimeFloorMS)
	var slowest int64
	for _, s := range target.Estimate.Stages {
		row := api.SandboxPipelineStageInsight{Name: s.Name, Status: target.Statuses[s.Name], Decision: s.Decision}
		if row.Status == "" {
			row.Status = state.WorkflowStepStatusPending
		}
		for _, retry := range target.Retries {
			if retry.Name == s.Name {
				row.InfrastructureRetries = append(row.InfrastructureRetries, retry.SandboxPipelineRetry)
			}
		}
		for _, a := range target.Attempts {
			if a.Name != s.Name {
				continue
			}
			row.LatestJobID = a.JobID
			if a.Usage == nil {
				row.Usage.Attempts++
				row.Usage.Pending++
				continue
			}
			addPipelineUsage(&row.Usage, a.Usage.SandboxPipelineUsage)
		}
		addPipelineUsage(&out.Usage, row.Usage)
		for _, receipt := range target.Receipts {
			if receipt.Name != s.Name {
				continue
			}
			row.Receipts = append(row.Receipts, receipt.SandboxPipelineReceipt)
			row.LatestJobID = receipt.SourceJobID
			if !receipt.Delivered {
				continue
			}
			switch receipt.Mode {
			case api.SandboxPipelineJoined:
				out.JoinedStages++
			case api.SandboxPipelineReused:
				out.ReusedStages++
			default:
				continue
			}
			out.AvoidedMaxComputeMBSeconds += int64(s.RAMMB) * int64(s.TimeoutSeconds)
		}
		if target.SupersededBy != "" && row.Usage.Attempts == 0 && len(row.Receipts) == 0 && !s.Decision.Skip &&
			(row.Status == state.WorkflowStepStatusPending || row.Status == state.WorkflowStepStatusSkipped) {
			row.Status = state.WorkflowStepStatusSkipped
			row.Decision = api.SandboxPipelineDecision{Skip: true, Reason: "superseded"}
			out.SupersededStages++
		}
		if row.Status == state.WorkflowStepStatusSkipped && row.Usage.Attempts == 0 && len(row.Receipts) == 0 {
			out.SkippedStages++
			out.AvoidedMaxComputeMBSeconds += int64(s.RAMMB) * int64(s.TimeoutSeconds)
		}
		if ms := row.Usage.CommandMS; ms > slowest {
			slowest, out.SlowestStage = ms, s.Name
		}
		if m := current[s.Name]; m != nil {
			row.CommandMS = jobMetric(&m.CommandMS, commands[s.Name], api.SandboxJobRegressionTimeFloorMS)
			advice := resourceRecommendations(s.RAMMB, s.TimeoutSeconds, m.MinTimeout, m.Docker, m.PeakMB, row.CommandMS, peaks[s.Name], commands[s.Name])
			if advice.RAMMB > 0 || advice.TimeoutSeconds > 0 {
				row.Recommendations = &advice
			}
		}
		out.Stages = append(out.Stages, row)
	}
	return out
}
