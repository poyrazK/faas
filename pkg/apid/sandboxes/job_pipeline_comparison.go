package sandboxes

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type pipelineComparisonStore interface {
	SandboxPipelineComparisonReports(context.Context, string, string, string) ([]agentstore.SandboxPipelineReport, error)
}

// ComparePipelines reads retained receipts only. An explicit comparison may
// include failed runs and runs outside the insights history window.
func (h *Handler) ComparePipelines(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) {
		return
	}
	store, ok := h.Jobs.(pipelineComparisonStore)
	if !ok {
		api.WriteProblem(w, api.ErrSandboxUnsupported("pipeline", "pipeline comparison is unavailable"))
		return
	}
	run, err := uuid.Parse(r.PathValue("id"))
	if err != nil || run == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("expected a workflow run UUID"))
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) > 1 || (len(query) == 1 && len(query["baseline"]) != 1) {
		api.WriteProblem(w, api.ErrValidation("expected a single baseline parameter"))
		return
	}
	var baseline string
	if b := query.Get("baseline"); query.Has("baseline") && b != api.SandboxPipelineLastSuccessful {
		id, err := uuid.Parse(b)
		if err != nil || id == uuid.Nil || id == run {
			api.WriteProblem(w, api.ErrValidation("baseline must be last_successful or a different workflow run UUID"))
			return
		}
		baseline = id.String()
	}
	reports, err := store.SandboxPipelineComparisonReports(r.Context(), acct.ID, run.String(), baseline)
	if errors.Is(err, agentstore.ErrNotFound) || err == nil && len(reports) != 2 {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Comparison unavailable", "the requested pipeline or its baseline is unavailable"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, comparePipelineReports(reports[0], reports[1]))
}

type pipelineSummary struct {
	run    api.SandboxPipelineRunSummary
	stages map[string]*api.SandboxPipelineStageSummary
}

// Reuse the insights accounting for ownership, retry charges, cancellation
// and skipped stages. Only complete private-memory samples contribute peaks.
func summarizePipeline(r agentstore.SandboxPipelineReport) pipelineSummary {
	insights := pipelineInsights(r, nil)
	out := pipelineSummary{run: api.SandboxPipelineRunSummary{RunID: r.RunID, Status: r.Status, GateResult: r.GateResult}, stages: make(map[string]*api.SandboxPipelineStageSummary)}
	out.run.Usage = insights.Usage
	out.run.InfrastructureRetries = len(r.Retries)
	complete := true
	for i, stage := range insights.Stages {
		s := &api.SandboxPipelineStageSummary{Status: stage.Status, Plan: r.Estimate.Stages[i]}
		s.Usage = stage.Usage
		s.InfrastructureRetries = len(stage.InfrastructureRetries)
		for _, attempt := range r.Attempts {
			if attempt.Name != stage.Name {
				continue
			}
			if attempt.Usage == nil || attempt.Usage.PeakMB == nil {
				s.PeakMB = nil
				complete = false
				break
			}
			if s.PeakMB == nil || *attempt.Usage.PeakMB > *s.PeakMB {
				s.PeakMB = attempt.Usage.PeakMB
			}
		}
		if s.PeakMB != nil && (out.run.PeakMB == nil || *s.PeakMB > *out.run.PeakMB) {
			out.run.PeakMB = s.PeakMB
		}
		out.stages[stage.Name] = s
	}
	if !complete {
		out.run.PeakMB = nil
	}
	return out
}

func readingDelta(current, baseline api.SandboxPipelineReading) api.SandboxPipelineReading {
	d := current
	d.InfrastructureRetries -= baseline.InfrastructureRetries
	d.PeakMB = nil
	if current.PeakMB != nil && baseline.PeakMB != nil {
		value := *current.PeakMB - *baseline.PeakMB
		d.PeakMB = &value
	}
	u, b := &d.Usage, baseline.Usage
	u.CommandMS -= b.CommandMS
	u.ProvisioningMS -= b.ProvisioningMS
	u.ComputeMBMillis -= b.ComputeMBMillis
	u.ArtifactBytes -= b.ArtifactBytes
	u.Attempts -= b.Attempts
	u.Retries -= b.Retries
	u.Pending -= b.Pending
	u.MissingTimelines -= b.MissingTimelines
	u.Cache.Hits -= b.Cache.Hits
	u.Cache.Misses -= b.Cache.Misses
	u.Cache.Unavailable -= b.Cache.Unavailable
	return d
}

func stageChange(current, baseline string) string {
	switch {
	case current == baseline:
		return "unchanged"
	case current == state.WorkflowStepStatusFailed || current == state.WorkflowStepStatusDead:
		return "newly_failed"
	case current == state.WorkflowStepStatusSucceeded && (baseline == state.WorkflowStepStatusFailed || baseline == state.WorkflowStepStatusDead):
		return "recovered"
	default:
		return "status_changed"
	}
}

func comparePipelineReports(current, baseline agentstore.SandboxPipelineReport) api.SandboxPipelineComparison {
	a, b := summarizePipeline(current), summarizePipeline(baseline)
	out := api.SandboxPipelineComparison{
		WorkflowName: current.WorkflowName, Current: a.run, Baseline: b.run,
		ConfigurationChanged: current.Signature != baseline.Signature,
		Delta:                readingDelta(a.run.SandboxPipelineReading, b.run.SandboxPipelineReading),
	}
	for _, stage := range current.Estimate.Stages {
		now, prior := a.stages[stage.Name], b.stages[stage.Name]
		row := api.SandboxPipelineStageComparison{Name: stage.Name, Current: now, Baseline: prior, Change: "added"}
		if prior != nil {
			row.Change = stageChange(now.Status, prior.Status)
			x, y := now.Plan, prior.Plan
			row.SourceChanged = x.CommitSHA != y.CommitSHA || x.SnapshotID != y.SnapshotID || x.Repository != y.Repository || x.Ref != y.Ref
			// A moving head and filter decisions are observations, not settings.
			x.CommitSHA, y.CommitSHA = "", ""
			x.Decision, y.Decision = api.SandboxPipelineDecision{}, api.SandboxPipelineDecision{}
			row.ConfigurationChanged = x != y
			delta := readingDelta(now.SandboxPipelineReading, prior.SandboxPipelineReading)
			row.Delta = &delta
		}
		out.Stages = append(out.Stages, row)
	}
	for _, stage := range baseline.Estimate.Stages {
		if a.stages[stage.Name] == nil {
			out.Stages = append(out.Stages, api.SandboxPipelineStageComparison{Name: stage.Name, Baseline: b.stages[stage.Name], Change: "removed"})
		}
	}
	return out
}
