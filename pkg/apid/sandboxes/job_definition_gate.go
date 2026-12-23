package sandboxes

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (h *Handler) EvaluateJobDefinitionGate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide the revision selectors and regression limits in the JSON body"))
		return
	}
	var req api.SandboxJobDefinitionGateRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	if prob := req.Validate(r.PathValue("name")); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	current, base, ok := h.readJobRevisionHistories(w, r, acct, req.Revision, req.Baseline, true)
	if !ok {
		return
	}
	out := evaluateJobDefinitionGate(req, current, base, false)
	// Rollback appends a revision, so a full revision history cannot
	// accept even a valid rollback request.
	breached := out.Outcome == "failed" || out.Outcome == "warning"
	if breached && out.Baseline != nil && out.Baseline.Successes > 0 && !base.def.Draft && !current.def.Draft &&
		base.def.Revision < current.def.Revision && max(current.def.Revision, current.def.LatestRevision) < api.SandboxJobDefinitionRevisionsMax {
		latest := current.def
		if req.Revision != 0 {
			latest, ok = h.readDefinition(w, r, acct, 0)
			if !ok {
				return
			}
		}
		if latest.Revision == current.def.Revision {
			out.SuggestedRollback = &api.SandboxJobDefinitionRollback{Revision: base.def.Revision, ExpectedCurrentRevision: current.def.Revision}
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Only the baseline can shrink. Keep every target job in the summary so
// a missing match (including an unverifiable failure) blocks the gate.
func selectGateBaseline(runs, previous []agentstore.SandboxJobReliabilityRun, pairs map[int]int) ([]agentstore.SandboxJobReliabilityRun, *api.SandboxJobGateMatching) {
	report := &api.SandboxJobGateMatching{Pairs: make([]api.SandboxJobGatePair, 0, len(pairs))}
	used := make([]bool, len(previous))
	for i := range runs {
		r := &runs[i]
		if r.State == api.SandboxJobCancelled {
			report.CancelledCurrent = append(report.CancelledCurrent, r.ID)
		} else if j, ok := pairs[i]; ok {
			used[j] = true
			report.Pairs = append(report.Pairs, api.SandboxJobGatePair{CurrentJobID: r.ID, BaselineJobID: previous[j].ID})
		} else {
			report.UnmatchedCurrent = append(report.UnmatchedCurrent, r.ID)
		}
	}
	selected := make([]agentstore.SandboxJobReliabilityRun, 0, len(pairs))
	for j := range previous {
		switch {
		case used[j]:
			selected = append(selected, previous[j])
		case previous[j].State == api.SandboxJobCancelled:
			report.CancelledBaseline = append(report.CancelledBaseline, previous[j].ID)
		default:
			report.ExcludedBaseline = append(report.ExcludedBaseline, previous[j].ID)
		}
	}
	return selected, report
}

func evaluateJobDefinitionGate(req api.SandboxJobDefinitionGateRequest, current, base jobRevisionHistory, forPromotion bool) api.SandboxJobDefinitionGateResult {
	a := revisionSummary(current.def, current.runs)
	pairs, _ := matchedRevisionRuns(current.def.Spec, base.def.Spec, current.runs, base.runs)
	out := api.SandboxJobDefinitionGateResult{
		Current: a.SandboxJobRevisionSummary, Window: api.SandboxJobHistoryWindow,
		ComparisonMode: req.ComparisonMode, ComparablePairs: len(pairs),
		MinRuns: api.SandboxJobRecommendationMinRuns, Mode: req.Mode, Outcome: "passed",
	}
	if out.ComparisonMode == "" {
		out.ComparisonMode = api.SandboxJobComparisonStrict
	}
	baselineRuns := base.runs
	if out.ComparisonMode == api.SandboxJobComparisonMatched {
		baselineRuns, out.Matching = selectGateBaseline(current.runs, base.runs, pairs)
	}
	b := revisionSummary(base.def, baselineRuns)
	if out.Mode == "" {
		out.Mode = "fail"
	}
	if req.MinRuns != nil {
		out.MinRuns = *req.MinRuns
	}
	if base.def.Revision != 0 {
		out.Baseline = &b.SandboxJobRevisionSummary
	}
	n, m := a.Jobs-a.Cancelled, b.Jobs-b.Cancelled
	// Distinguish too little history from a full window of different work.
	available := m
	if out.Matching != nil {
		available += len(out.Matching.ExcludedBaseline)
	}
	switch {
	case out.Baseline == nil:
		out.Reason = "no_baseline"
	case min(n, available) < out.MinRuns:
		out.Reason = "too_few_runs"
	case out.ComparablePairs != n || n != m:
		out.Reason = "incomparable_work"
	}
	// A full one-to-one match gives both revisions the same denominator.
	// Compare compute totals to avoid rounding the per-job means. Rate
	// changes use count differences, with successes reversed for a drop.
	add := func(metric string, limit *int, unit string, change, divisor int64, complete bool) {
		if limit == nil {
			return
		}
		row := api.SandboxJobDefinitionGateCheck{Metric: metric, Unit: unit, Limit: *limit, Outcome: "not_evaluated"}
		switch {
		case out.Reason != "":
			row.Reason = out.Reason
		case !complete:
			row.Reason = "missing_measurement"
		case divisor == 0:
			row.Reason = "zero_baseline"
		default:
			observed := 100 * float64(change) / float64(divisor)
			row.Observed = &observed
			if exceedsPercent(change, divisor, *limit) {
				row.Outcome, row.Reason = "exceeded", "limit_exceeded"
			} else {
				row.Outcome, row.Reason = "passed", "within_limit"
			}
		}
		out.Checks = append(out.Checks, row)
	}
	add("median_command_ms", req.MaxRuntimeGrowthPercent, "percent", a.twiceMedianMS-b.twiceMedianMS, b.twiceMedianMS, a.TimedJobs == n && b.TimedJobs == m)
	add("mean_compute_mb_seconds", req.MaxComputeGrowthPercent, "percent", a.computeMBMillis-b.computeMBMillis, b.computeMBMillis, a.ComputeJobs == n && b.ComputeJobs == m)
	add("success_rate", req.MaxSuccessRateDropPoints, "percentage_points", int64(b.Successes-a.Successes), int64(n), true)
	add("retry_rate", req.MaxRetryRateGrowthPoints, "percentage_points", int64(a.RetriedJobs-b.RetriedJobs), int64(n), true)

	// An observed breach takes priority. A partial set of passes cannot
	// certify the whole policy when a requested measurement is absent.
	for _, check := range out.Checks {
		switch check.Outcome {
		case "exceeded":
			out.Outcome, out.Reason = "failed", "limit_exceeded"
			if out.Mode == "warn" {
				out.Outcome = "warning"
			}
			return out
		case "not_evaluated":
			out.Outcome = "not_evaluated"
			if out.Reason == "" {
				out.Reason = check.Reason
			}
		}
	}
	// Capture the exact evidence for a successful strict promotion too.
	// Reuse the pairs already evaluated, without shrinking either window.
	if forPromotion && out.Outcome == "passed" && out.Matching == nil {
		_, out.Matching = selectGateBaseline(current.runs, base.runs, pairs)
	}
	return out
}
