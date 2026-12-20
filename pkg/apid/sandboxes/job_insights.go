package sandboxes

import (
	"net/http"
	"reflect"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// JobInsights reads a bounded page of earlier receipts. It does not open
// archives, fetch logs, start a sandbox or write back a changing baseline.
func (h *Handler) JobInsights(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) {
		return
	}
	job, err := h.Jobs.SandboxJob(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	target := job.View()
	if target.Definition == nil || !target.Done() {
		api.WriteProblem(w, api.ErrValidation("insights require a completed run of a saved definition"))
		return
	}
	page, err := h.Jobs.ListSandboxJobs(r.Context(), acct.ID, api.SandboxJobListParams{
		Before: target.ID, Definition: target.Definition.Name, Revision: target.Definition.Revision, Repository: target.Repository,
		State: api.SandboxJobSucceeded, Limit: api.SandboxJobHistoryWindow,
	})
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	minTimeout := api.SandboxJobRecommendationTimeoutFloorSec
	for _, step := range job.Request.Steps {
		minTimeout = max(minTimeout, step.TimeoutSeconds, step.RetryReserveSeconds+max(step.RetryMinRuntimeSeconds, 1))
	}
	httpkit.WriteJSON(w, http.StatusOK, jobInsights(target, page.Items, minTimeout))
}

func jobInsights(target api.SandboxJob, history []api.SandboxJob, minTimeout int) api.SandboxJobInsights {
	out := api.SandboxJobInsights{JobID: target.ID, Definition: *target.Definition, Window: api.SandboxJobHistoryWindow}
	var commands, peaks []int64
	durations := make(map[string][]int64)
	recovered := make(map[string]int)
	misses, hits := make(map[string]int), make(map[string]bool)
	for _, prior := range history {
		if prior.State != api.SandboxJobSucceeded || prior.Definition == nil || *prior.Definition != *target.Definition ||
			prior.ID == target.ID || prior.UpdatedAt.After(target.CreatedAt) || prior.Repository != target.Repository ||
			prior.RAMMB != target.RAMMB || prior.TemplateBuildID != target.TemplateBuildID || prior.Docker != target.Docker || !reflect.DeepEqual(prior.Network, target.Network) {
			continue
		}
		out.ComparableRuns++
		if value := commandMillis(prior); value != nil {
			commands = append(commands, *value)
		}
		if value := peakMemory(prior); value != nil {
			peaks = append(peaks, *value)
		}
		for _, step := range prior.Steps {
			if step.State != api.SandboxJobSucceeded {
				continue
			}
			durations[step.Name] = append(durations[step.Name], step.DurationMS)
			if step.Attempts > 1 {
				recovered[step.Name]++
			}
		}
		for _, entry := range prior.Cache {
			switch entry.Status {
			case api.SandboxJobCacheHit:
				out.Cache.Hits++
				hits[entry.Path] = true
			case api.SandboxJobCacheMiss:
				out.Cache.Misses++
				misses[entry.Path]++
			case api.SandboxJobCacheUnavailable:
				out.Cache.Unavailable++
			}
		}
	}
	out.CommandMS = jobMetric(commandMillis(target), commands, api.SandboxJobRegressionTimeFloorMS)
	out.PeakPrivateMB = jobMetric(peakMemory(target), peaks, api.SandboxJobRegressionMemoryFloorMB)
	if target.State == api.SandboxJobSucceeded && (target.Quality == nil || target.Quality.Passed) {
		advice := resourceRecommendations(target.RAMMB, target.TimeoutSeconds, minTimeout, target.Docker, out.PeakPrivateMB.Current, out.CommandMS, peaks, commands)
		for _, entry := range target.Cache {
			if entry.Path != "" && entry.Status == api.SandboxJobCacheMiss && !hits[entry.Path] && misses[entry.Path] >= api.SandboxJobRecommendationMinRuns {
				advice.ColdCachePaths = append(advice.ColdCachePaths, entry.Path)
			}
		}
		slices.Sort(advice.ColdCachePaths)
		if advice.RAMMB > 0 || advice.TimeoutSeconds > 0 || len(advice.ColdCachePaths) > 0 {
			out.Recommendations = &advice
		}
	}
	for _, step := range target.Steps {
		var current *int64
		if step.State == api.SandboxJobSucceeded {
			current = &step.DurationMS
		}
		out.Steps = append(out.Steps, api.SandboxJobStepInsight{Name: step.Name, RetriedThisRun: step.Attempts > 1, RecoveredRuns: recovered[step.Name],
			DurationMS: jobMetric(current, durations[step.Name], api.SandboxJobRegressionTimeFloorMS)})
	}
	return out
}

// Include the target in each high-water mark without counting it toward
// the history floor. Job and pipeline advice use the same sample policy.
func resourceRecommendations(ramMB, timeout, minTimeout int, docker bool, peak *int64, command api.SandboxJobMetric, peaks, commands []int64) api.SandboxJobRecommendations {
	advice := api.SandboxJobRecommendations{MemorySamples: len(peaks), CommandSamples: len(commands)}
	if peak != nil && *peak > 0 && len(peaks) >= api.SandboxJobRecommendationMinRuns && slices.Min(peaks) > 0 && ramMB > 0 {
		ram := paddedUnits(max(*peak, slices.Max(peaks)), api.AgentRunRAMMBMin) * api.AgentRunRAMMBMin
		if docker {
			ram = max(ram, api.SandboxDockerRAMMBMin)
		}
		if ram > 0 && ram < ramMB {
			advice.RAMMB = ram
			if command.Median != nil && len(commands) >= api.SandboxJobRecommendationMinRuns {
				advice.ReservedMBMillisSaved = int64(ramMB-ram) * *command.Median
			}
		}
	}
	if ms := command.Current; ms != nil && len(commands) >= api.SandboxJobRecommendationMinRuns {
		seconds := max(minTimeout, paddedUnits(max(*ms, slices.Max(commands)), 1000))
		if seconds < timeout {
			advice.TimeoutSeconds = seconds
		}
	}
	return advice
}

// Round up after applying the safety margin, including fractional units.
func paddedUnits(value, unit int64) int {
	return int((value*(100+api.SandboxJobRecommendationMarginPercent) + unit*100 - 1) / (unit * 100))
}

func commandMillis(j api.SandboxJob) *int64 {
	if j.State != api.SandboxJobSucceeded || j.Usage == nil || j.Usage.CommandMS <= 0 {
		return nil
	}
	return &j.Usage.CommandMS
}

func peakMemory(j api.SandboxJob) *int64 {
	if j.State != api.SandboxJobSucceeded || j.Usage == nil {
		return nil
	}
	m := j.Usage.Memory
	if m == nil || !m.Final || m.Samples <= 0 || m.Samples != m.ExpectedSamples {
		return nil
	}
	return &m.PeakPrivateMB
}

// Require both an absolute and a relative increase. Round the median of an
// even sample down to whole units, and keep a missing verdict distinct.
func jobMetric(current *int64, baseline []int64, floor int64) api.SandboxJobMetric {
	result := api.SandboxJobMetric{Current: current, Samples: len(baseline)}
	if len(baseline) == 0 {
		return result
	}
	slices.Sort(baseline)
	lo, hi := baseline[(len(baseline)-1)/2], baseline[len(baseline)/2]
	median := lo + (hi-lo)/2
	result.Median = &median
	if current != nil && len(baseline) >= api.SandboxJobRegressionMinSamples {
		delta := *current - median
		regressed := delta >= floor && float64(delta)*100 >= float64(median)*api.SandboxJobRegressionPercent
		result.Regression = &regressed
	}
	return result
}
