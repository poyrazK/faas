package postgresdiagnosis

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	MinQueryCoveragePercent = 80
	minQueryCalls           = 10
	queryChange             = 0.20
)

type QueryComparison = api.PostgresQueryComparison

type QueryComparisonRow = api.PostgresQueryComparisonRow

type QueryComparisonWindow = api.PostgresQueryComparisonWindow

type QueryComparisonMetrics = api.PostgresQueryComparisonMetrics

// CompareQueryInsights compares the observed portions of two saved ranking windows.
func CompareQueryInsights(before, after api.ManagedPostgresQueryInsights) (QueryComparison, error) {
	left, err := queryComparisonWindow(before)
	if err != nil {
		return QueryComparison{}, fmt.Errorf("before report: %w", err)
	}
	right, err := queryComparisonWindow(after)
	if err != nil {
		return QueryComparison{}, fmt.Errorf("after report: %w", err)
	}
	out := QueryComparison{
		SchemaVersion: 1, Before: left, After: right,
		Verdict: "insufficient_evidence", Queries: []QueryComparisonRow{},
	}
	switch {
	case left.DatabaseID != right.DatabaseID:
		out.Code, out.NextStep = "different_databases", "Capture both windows from the same database."
	case !left.Enabled || !right.Enabled:
		out.Code, out.NextStep = "collection_disabled", "Enable Query Insights and capture both windows after it starts collecting."
	case left.ObservedSeconds == 0 || right.ObservedSeconds == 0:
		out.Code, out.NextStep = "no_observations", "Wait for complete Query Insights samples in both windows."
	case left.ObservedThrough.After(right.Since):
		out.Code, out.NextStep = "overlapping_or_reversed_windows", "Pass the earlier report first and use two nonoverlapping windows."
	case left.CoveragePercent < MinQueryCoveragePercent || right.CoveragePercent < MinQueryCoveragePercent:
		out.Code, out.NextStep = "low_coverage", "Capture windows with at least 80% observation coverage."
	case multipleObservedBoots(before) || multipleObservedBoots(after) ||
		(len(before.Queries) > 0 && left.BootAt == nil) || (len(after.Queries) > 0 && right.BootAt == nil):
		out.Code, out.NextStep = "mixed_database_boots", "Use windows from one database boot."
	case left.BootAt != nil && right.BootAt != nil && !left.BootAt.Equal(*right.BootAt):
		out.Code, out.NextStep = "different_database_boots", "Use windows from the same database boot."
	default:
		out.Queries = compareQueryRankings(before, after)
		out.Code, out.NextStep = "no_comparable_queries", "Capture windows with a query ranked in both reports and at least 10 calls in each."
		if slices.ContainsFunc(out.Queries, func(row QueryComparisonRow) bool { return row.Verdict != "insufficient_evidence" }) {
			out.Verdict, out.Code, out.NextStep = "compared", "query_windows_compared", ""
		}
	}
	return out, nil
}

func multipleObservedBoots(report api.ManagedPostgresQueryInsights) bool {
	return report.ObservedBoots != nil && *report.ObservedBoots > 1
}

func queryComparisonWindow(report api.ManagedPostgresQueryInsights) (QueryComparisonWindow, error) {
	id, err := uuid.Parse(report.DatabaseID)
	if err != nil || id == uuid.Nil || report.Since.IsZero() || report.Queries == nil || report.ObservedSeconds < 0 {
		return QueryComparisonWindow{}, errors.New("expected a Query Insights report with a database, window, and query list")
	}
	window := QueryComparisonWindow{
		DatabaseID: id.String(), Enabled: report.Enabled, Since: report.Since,
		LastSampleAt: report.LastSampleAt, ObservedThrough: report.ObservedThrough, ObservedSeconds: report.ObservedSeconds,
		Until: report.Until, ObservedBoots: report.ObservedBoots,
	}
	if window.Until != nil && (!window.Until.After(window.Since) ||
		(window.ObservedThrough != nil && window.ObservedThrough.After(*window.Until))) {
		return QueryComparisonWindow{}, errors.New("invalid requested window")
	}
	if report.ObservedBoots != nil && (*report.ObservedBoots < 0 || (*report.ObservedBoots == 0) != (window.ObservedThrough == nil)) {
		return QueryComparisonWindow{}, errors.New("invalid observation boot count")
	}
	if window.ObservedThrough == nil {
		if window.ObservedSeconds != 0 || len(report.Queries) != 0 {
			return QueryComparisonWindow{}, errors.New("query observations have no end time")
		}
		return window, nil
	}
	span := window.ObservedThrough.Sub(window.Since).Seconds()
	if span <= 0 || float64(window.ObservedSeconds) > math.Ceil(span) {
		return QueryComparisonWindow{}, errors.New("invalid observation window")
	}
	if window.Until != nil {
		span = window.Until.Sub(window.Since).Seconds()
	}
	window.CoveragePercent = min(100, 100*float64(window.ObservedSeconds)/span)
	type queryKey struct {
		id   string
		boot time.Time
	}
	seen := make(map[queryKey]bool, len(report.Queries))
	var firstBoot time.Time
	mixed := false
	for _, row := range report.Queries {
		id, err := strconv.ParseInt(row.QueryID, 10, 64)
		boot := row.BootAt.UTC()
		key := queryKey{row.QueryID, boot}
		if err != nil || id == 0 || strconv.FormatInt(id, 10) != row.QueryID || seen[key] ||
			boot.IsZero() || !boot.Before(*window.ObservedThrough) || row.Calls <= 0 ||
			math.IsNaN(row.TotalExecutionMS) || row.TotalExecutionMS < 0 || row.TotalExecutionMS > math.MaxFloat64/60 {
			return QueryComparisonWindow{}, errors.New("invalid or duplicate query observation")
		}
		seen[key] = true
		if firstBoot.IsZero() {
			firstBoot = boot
		}
		mixed = mixed || !firstBoot.Equal(boot)
	}
	if !firstBoot.IsZero() && !mixed {
		window.BootAt = &firstBoot
	}
	return window, nil
}

func compareQueryRankings(before, after api.ManagedPostgresQueryInsights) []QueryComparisonRow {
	byID := make(map[string]QueryComparisonRow, len(before.Queries)+len(after.Queries))
	for _, q := range before.Queries {
		byID[q.QueryID] = QueryComparisonRow{QueryID: q.QueryID, Before: queryComparisonMetrics(q, before.ObservedSeconds)}
	}
	for _, q := range after.Queries {
		row := byID[q.QueryID]
		row.QueryID = q.QueryID
		row.After = queryComparisonMetrics(q, after.ObservedSeconds)
		byID[q.QueryID] = row
	}
	rows := make([]QueryComparisonRow, 0, len(byID))
	for _, row := range byID {
		row.Verdict, row.Code = compareQueryMetrics(row.Before, row.After)
		if row.Verdict != "insufficient_evidence" {
			row.LatencyIncreased = increasedQueryMetric(row.Before.MeanExecutionMS, row.After.MeanExecutionMS)
			row.CallRateIncreased = increasedQueryMetric(row.Before.CallsPerMinute, row.After.CallsPerMinute)
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b QueryComparisonRow) int {
		if order := cmp.Compare(queryExecutionChange(b), queryExecutionChange(a)); order != 0 {
			return order
		}
		return cmp.Compare(a.QueryID, b.QueryID)
	})
	return rows
}

func queryComparisonMetrics(q api.ManagedPostgresQueryInsight, seconds int64) *QueryComparisonMetrics {
	return &QueryComparisonMetrics{
		Calls: q.Calls, CallsPerMinute: float64(q.Calls) / float64(seconds) * 60,
		MeanExecutionMS: q.TotalExecutionMS / float64(q.Calls), ExecutionMSPerMinute: q.TotalExecutionMS / float64(seconds) * 60,
	}
}

func compareQueryMetrics(before, after *QueryComparisonMetrics) (verdict, code string) {
	switch {
	case before == nil:
		return "insufficient_evidence", "not_ranked_before"
	case after == nil:
		return "insufficient_evidence", "not_ranked_after"
	case before.Calls < minQueryCalls || after.Calls < minQueryCalls:
		return "insufficient_evidence", "low_call_count"
	case increasedQueryMetric(before.MeanExecutionMS, after.MeanExecutionMS):
		return "slower", "mean_execution_time_increased"
	case increasedQueryMetric(before.CallsPerMinute, after.CallsPerMinute) &&
		!decreasedQueryMetric(before.MeanExecutionMS, after.MeanExecutionMS):
		return "more_traffic", "call_rate_increased"
	case decreasedQueryMetric(before.MeanExecutionMS, after.MeanExecutionMS):
		return "faster", "mean_execution_time_decreased"
	case decreasedQueryMetric(before.CallsPerMinute, after.CallsPerMinute):
		return "less_traffic", "call_rate_decreased"
	default:
		return "stable", "below_change_threshold"
	}
}

func increasedQueryMetric(before, after float64) bool {
	return after > before && after >= before*(1+queryChange)
}

func decreasedQueryMetric(before, after float64) bool {
	return after < before && after <= before*(1-queryChange)
}

func queryExecutionChange(row QueryComparisonRow) float64 {
	if row.Verdict == "insufficient_evidence" {
		return -1
	}
	return math.Abs(row.After.ExecutionMSPerMinute - row.Before.ExecutionMSPerMinute)
}
