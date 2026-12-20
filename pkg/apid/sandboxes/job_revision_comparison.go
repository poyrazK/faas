package sandboxes

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func comparisonRevisions(raw string) (int, int, *api.Problem) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return 0, 0, api.ErrValidation("invalid revision comparison parameters")
	}
	var revision, baseline int
	for key, values := range q {
		n, err := strconv.Atoi(values[0])
		if err != nil || len(values) != 1 || n < 1 || n > api.SandboxJobDefinitionRevisionsMax {
			return 0, 0, api.ErrValidation("provide one positive revision number per selector")
		}
		switch key {
		case "revision":
			revision = n
		case "baseline":
			baseline = n
		default:
			return 0, 0, api.ErrValidation("only revision and baseline are supported")
		}
	}
	return revision, baseline, nil
}

func (h *Handler) CompareJobRevisions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	revision, baseline, prob := comparisonRevisions(r.URL.RawQuery)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	current, base, ok := h.readJobRevisionHistories(w, r, acct, revision, baseline, false)
	if ok {
		httpkit.WriteJSON(w, http.StatusOK, compareJobRevisions(current.def, base.def, current.runs, base.runs))
	}
}

type jobRevisionHistory struct {
	def  api.SandboxJobDefinition
	runs []agentstore.SandboxJobReliabilityRun
}

// The gate can report no_baseline for a first revision. An explicit
// selector must always resolve, including for a gate evaluation.
func (h *Handler) readJobRevisionHistories(w http.ResponseWriter, r *http.Request, acct state.Account, revision, baseline int, allowFirst bool) (current, base jobRevisionHistory, ok bool) {
	current.def, ok = h.readDefinition(w, r, acct, revision)
	if !ok {
		return
	}
	// Resolve the default from the pinned result even if a writer appends
	// another revision between the two reads.
	if baseline == 0 {
		baseline = current.def.PreviousActiveRevision
	}
	if baseline == current.def.Revision || baseline < 1 && !allowFirst {
		api.WriteProblem(w, api.ErrValidation("choose a baseline different from the selected revision"))
		return current, base, false
	}
	if baseline > 0 {
		base.def, ok = h.readDefinition(w, r, acct, baseline)
		if !ok {
			return
		}
	}
	ok = h.loadJobRevisionRuns(w, r, acct, &current, &base)
	return
}

func (h *Handler) loadJobRevisionRuns(w http.ResponseWriter, r *http.Request, acct state.Account, current, base *jobRevisionHistory) bool {
	store, ok := h.Jobs.(jobReliabilityStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("sandbox job reliability history is unavailable"))
		return false
	}
	for _, side := range []*jobRevisionHistory{current, base} {
		if side.def.Revision == 0 {
			continue
		}
		runs, err := store.SandboxJobReliabilityHistory(r.Context(), acct.ID, side.def.SandboxJobDefinitionRef)
		if err != nil {
			api.WriteProblem(w, h.sandboxJobProblem(acct, err))
			return false
		}
		side.runs = runs
	}
	return true
}

func compareJobRevisions(current, base api.SandboxJobDefinition, runs, previous []agentstore.SandboxJobReliabilityRun) api.SandboxJobRevisionComparison {
	out := api.SandboxJobRevisionComparison{
		Window:        api.SandboxJobHistoryWindow,
		Current:       revisionSummary(current, runs).SandboxJobRevisionSummary,
		Baseline:      revisionSummary(base, previous).SandboxJobRevisionSummary,
		ChangedFields: revisionChangedFields(current.Spec, base.Spec),
		Steps:         revisionStepChanges(current.Spec.Steps, base.Spec.Steps),
	}
	a, b := out.Current, out.Baseline
	out.Delta = api.SandboxJobRevisionMetrics{
		SuccessRate: revisionDelta(a.SuccessRate, b.SuccessRate), RetryRate: revisionDelta(a.RetryRate, b.RetryRate),
		MedianCommandMS:      revisionDelta(a.MedianCommandMS, b.MedianCommandMS),
		MeanComputeMBSeconds: revisionDelta(a.MeanComputeMBSeconds, b.MeanComputeMBSeconds),
	}
	out.FailureChanges, out.OmittedFailureChanges = revisionFailureChanges(indexJobFailures(current.Spec, runs), indexJobFailures(base.Spec, previous))
	revisionConfidence(&out, current.Spec, base.Spec, runs, previous)
	return out
}

func revisionDelta(a, b *float64) *float64 {
	if a == nil || b == nil {
		return nil
	}
	d := *a - *b
	return &d
}

// Retain integer measurements for exact threshold comparisons. Twice the
// median preserves half milliseconds for an even number of samples.
type revisionMeasurements struct {
	api.SandboxJobRevisionSummary
	twiceMedianMS   int64
	computeMBMillis int64
}

func revisionSummary(def api.SandboxJobDefinition, runs []agentstore.SandboxJobReliabilityRun) revisionMeasurements {
	counts, retries := jobOutcomeCounts(def, runs)
	out := api.SandboxJobRevisionSummary{Definition: def.SandboxJobDefinitionRef, RAMMB: def.Spec.RAMMB, TimeoutSeconds: def.Spec.TimeoutSeconds, Docker: def.Spec.Docker,
		Jobs: counts.Jobs, Cancelled: counts.Cancelled, Successes: counts.Successes, RetriedJobs: retries}
	out.SuccessRate = counts.EventualSuccessRate
	if n := out.Jobs - out.Cancelled; n > 0 {
		rate := float64(retries) / float64(n)
		out.RetryRate = &rate
	}
	var times []int64
	var twiceMedian, compute int64
	for i := range runs {
		run := &runs[i]
		if run.State == api.SandboxJobCancelled {
			continue
		}
		for _, phase := range run.Progress.Timeline {
			if phase.Name != api.SandboxJobPhaseCommand || phase.StartedAt.IsZero() || phase.FinishedAt == nil || phase.FinishedAt.Before(phase.StartedAt) {
				continue
			}
			ms := phase.FinishedAt.Sub(phase.StartedAt).Milliseconds()
			times = append(times, ms)
			if run.RAMMB > 0 && run.RAMMB <= api.SandboxEphemeralRAMMBBound {
				compute += ms * int64(run.RAMMB)
				out.ComputeJobs++
			}
			break
		}
	}
	out.TimedJobs = len(times)
	if n := len(times); n > 0 {
		slices.Sort(times)
		twiceMedian = times[(n-1)/2] + times[n/2]
		median := float64(twiceMedian) / 2
		out.MedianCommandMS = &median
	}
	if out.ComputeJobs > 0 {
		mean := float64(compute) / 1000 / float64(out.ComputeJobs)
		out.MeanComputeMBSeconds = &mean
	}
	return revisionMeasurements{SandboxJobRevisionSummary: out, twiceMedianMS: twiceMedian, computeMBMillis: compute}
}

// Match the observed workload mix one-to-one. The summary always describes
// the complete window, so unmatched jobs reduce confidence in its deltas.
func revisionConfidence(out *api.SandboxJobRevisionComparison, current, base api.CreateSandboxJobRequest, runs, previous []agentstore.SandboxJobReliabilityRun) {
	a, b := out.Current.Jobs-out.Current.Cancelled, out.Baseline.Jobs-out.Baseline.Cancelled
	out.Confidence = "sufficient"
	if min(a, b) < api.SandboxJobRecommendationMinRuns {
		out.Reasons = append(out.Reasons, "too_few_runs")
	}
	if out.Current.ComputeJobs < a || out.Baseline.ComputeJobs < b {
		out.Reasons = append(out.Reasons, "incomplete_measurements")
	}
	if len(out.Reasons) > 0 {
		out.Confidence = "insufficient"
	}
	if min(a, b) == 0 {
		return
	}
	pairs, unknown := matchedRevisionRuns(current, base, runs, previous)
	out.ComparablePairs = len(pairs)
	if unknown {
		out.Reasons = append(out.Reasons, "unverified_inputs")
	}
	if len(pairs) < max(a, b) {
		out.Confidence = "incomparable"
		out.Reasons = append(out.Reasons, "unmatched_runs")
	}
}

// Map target indices to baseline indices. Both histories arrive newest
// first, so each workload's queue selects the newest unused receipt.
// Neither metrics nor the order of map iteration affect the selection.
func matchedRevisionRuns(current, base api.CreateSandboxJobRequest, runs, previous []agentstore.SandboxJobReliabilityRun) (pairs map[int]int, unknown bool) {
	pairs = make(map[int]int)
	available := make(map[jobTestEnvironment][]int)
	for side, history := range [][]agentstore.SandboxJobReliabilityRun{previous, runs} {
		for i := range history {
			if history[i].State == api.SandboxJobCancelled {
				continue
			}
			env, ok := testEnvironment(&history[i])
			if !ok || len(current.Secrets) > 0 || len(base.Secrets) > 0 {
				unknown = true
				continue
			}
			if side == 0 {
				available[env] = append(available[env], i)
			} else if queue := available[env]; len(queue) > 0 && current.Docker == base.Docker {
				pairs[i] = queue[0]
				available[env] = queue[1:]
			}
		}
	}
	return pairs, unknown
}
