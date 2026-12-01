package analyticsrollup

import (
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const executionPathComparisonHours = 24

const (
	historyTotal = iota
	historyWarm
	historyRestore
	historyFreshBoot
	historyUnknown
	historyCohorts
)

var historyPaths = [historyCohorts]string{
	historyWarm: "warm", historyRestore: "snapshot_restore",
	historyFreshBoot: "fresh_boot", historyUnknown: "unknown",
}

type executionPathHistograms [historyCohorts]historyHistogram

type historyHistogram struct {
	requests int64
	maxMS    int32
	counts   [api.RequestAnalyticsLatencyBuckets]int64
}

func (h *historyHistogram) add(requests int64, maxMS int32, counts []int64) {
	h.requests += requests
	h.maxMS = max(h.maxMS, maxMS)
	for i, n := range counts {
		h.counts[i] += n
	}
}

func (h *historyHistogram) stats(budget int) api.ExecutionPathHistoryStats {
	out := api.ExecutionPathHistoryStats{Requests: h.requests}
	if h.requests == 0 {
		return out
	}
	p95 := state.RequestAnalyticsHistPercentile(h.counts[:], h.maxMS, 0.95)
	out.P95MS = &p95
	if int(h.maxMS) <= budget {
		return out
	}
	knownFrom, ambiguousBucket := ExecutionPathBudgetBuckets(budget)
	for _, count := range h.counts[knownFrom-1:] {
		out.OverBudgetMin += count
	}
	out.OverBudgetMax = out.OverBudgetMin
	if ambiguousBucket > 0 {
		out.OverBudgetMax += h.counts[ambiguousBucket-1]
	}
	return out
}

// ExecutionPathBudgetBuckets returns one-based histogram positions shared
// by the popup and workspace SQL. Zero means no ambiguous bucket.
func ExecutionPathBudgetBuckets(budget int) (knownFrom, ambiguousBucket int) {
	bucket, exact := slices.BinarySearch(api.RequestAnalyticsLatencyBoundsMS[:], budget)
	if !exact {
		ambiguousBucket = bucket + 1
	}
	return bucket + 2, ambiguousBucket
}

func ExecutionPathComparisonStarts(until time.Time) (previous, current time.Time) {
	current = until.Add(-executionPathComparisonHours * time.Hour)
	return current.Add(-executionPathComparisonHours * time.Hour), current
}

func (h *executionPathHistograms) window(from, until time.Time, budget int) api.ExecutionPathHistoryWindow {
	out := api.ExecutionPathHistoryWindow{
		From: from, Until: until, Total: h[historyTotal].stats(budget),
		Paths: make([]api.ExecutionPathHistoryCohort, 0, historyCohorts-1),
	}
	for i := historyWarm; i < historyCohorts; i++ {
		stats := h[i].stats(budget)
		out.Paths = append(out.Paths, api.ExecutionPathHistoryCohort{
			Path: historyPaths[i], ExecutionPathHistoryStats: stats,
		})
		out.PathRequests += stats.Requests
	}
	out.PathCoverageComplete = out.PathRequests == out.Total.Requests
	return out
}

// ExecutionPathHistoryBounds returns whole UTC hours within retention, ending
// before the ingestion settlement lag. The comparison uses the last two
// complete 24-hour windows, which fit any plan that retains this telemetry.
func ExecutionPathHistoryBounds(now time.Time, retention time.Duration) (time.Time, time.Time) {
	until := now.UTC().Add(-api.RequestAnalyticsSettleLag).Truncate(time.Hour)
	from := until.Add(-7 * 24 * time.Hour)
	retentionStart := ceilHour(now.Add(-retention))
	if retentionStart.After(from) {
		from = retentionStart
	}
	return from, until
}

// ExecutionPathHistory merges histograms before calculating window p95s. The
// path counts and ordinary route totals come from the same database snapshot.
func ExecutionPathHistory(rows []sqlc.RequestAnalyticsExecutionPathHoursRow, from, until time.Time, budget int) api.ExecutionPathHistoryResponse {
	hourCount := int(until.Sub(from) / time.Hour)
	histograms := make([]executionPathHistograms, hourCount)
	for _, row := range rows {
		if row.BucketStart.Time.Before(from) || !row.BucketStart.Time.Before(until) {
			continue
		}
		index := historyTotal
		if row.DimensionKind != "route" {
			path := state.RequestAnalyticsExecutionPath(row.DimensionKind)
			index = historyUnknown
			for i := historyWarm; i < historyUnknown; i++ {
				if historyPaths[i] == path {
					index = i
					break
				}
			}
		}
		hour := int(row.BucketStart.Time.Sub(from) / time.Hour)
		histograms[hour][index].add(row.Requests, row.LatencyMaxMs, row.LatencyHist)
	}

	previousFrom, currentFrom := ExecutionPathComparisonStarts(until)
	out := api.ExecutionPathHistoryResponse{
		From: from, Until: until, BudgetMS: budget,
		Hours: make([]api.ExecutionPathHistoryWindow, 0, hourCount),
	}
	var current, previous executionPathHistograms
	currentCovered, previousCovered := true, true
	for i := range histograms {
		hour := from.Add(time.Duration(i) * time.Hour)
		h := &histograms[i]
		point := h.window(hour, hour.Add(time.Hour), budget)
		if point.PathRequests > 0 && out.FirstObservedHour == nil {
			out.FirstObservedHour = &hour
		}
		out.Hours = append(out.Hours, point)
		switch {
		case !hour.Before(currentFrom):
			for k, histogram := range h {
				current[k].add(histogram.requests, histogram.maxMS, histogram.counts[:])
			}
			currentCovered = currentCovered && point.PathCoverageComplete
		case !hour.Before(previousFrom):
			for k, histogram := range h {
				previous[k].add(histogram.requests, histogram.maxMS, histogram.counts[:])
			}
			previousCovered = previousCovered && point.PathCoverageComplete
		}
	}
	out.Current = current.window(currentFrom, until, budget)
	out.Current.PathCoverageComplete = currentCovered && !currentFrom.Before(from)
	out.Previous = previous.window(previousFrom, currentFrom, budget)
	out.Previous.PathCoverageComplete = previousCovered && !previousFrom.Before(from)
	return out
}
