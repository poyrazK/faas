package insights

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// CompareFunnelPeriods compares cohorts of entrants from equally long windows.
// Each account can convert through its own deadline, even after its entry window ends.
func CompareFunnelPeriods(ctx context.Context, store Store, environmentID string, req api.InsightFunnelPeriodRequest, retentionDays int, now time.Time) (api.InsightFunnelPeriodComparison, error) {
	const day = 24 * time.Hour
	var result api.InsightFunnelPeriodComparison
	if req.RangeDays < 1 || req.RangeDays > api.AnalyticsQueryMaxDays {
		return result, invalid("range_days is 1 to %d", api.AnalyticsQueryMaxDays)
	}
	if req.Funnel.From != nil || req.Funnel.Until != nil {
		return result, invalid("a funnel period comparison uses range_days for its entry windows")
	}
	if req.Funnel.ComparisonCohort != "" {
		return result, invalid("choose one cohort for a funnel period comparison")
	}
	window, err := funnelWindow(req.Funnel.Window)
	if err != nil {
		return result, err
	}
	if retentionDays <= 0 {
		return result, invalid("the plan keeps no events for this query")
	}
	until := now.UTC().Add(-window).Truncate(time.Microsecond)
	oldest := now.UTC().AddDate(0, 0, -retentionDays)
	if hot := api.AnalyticsHotStart(now); oldest.Before(hot) {
		oldest = hot
	}
	days := min(req.RangeDays, int(until.Sub(oldest)/(2*day)))
	if days < 1 {
		return result, invalid("retained history must cover two days of funnel entries plus the full conversion window")
	}
	span := time.Duration(days) * day
	middle := until.Add(-span)
	query := FunnelQuery{EnvironmentID: environmentID, Request: req.Funnel,
		Range: Range{From: middle, Until: until}, fullConversionWindow: true, entryProperty: req.SegmentProperty}
	return compareFunnelEntryWindows(ctx, store, query, Range{From: middle.Add(-span), Until: middle}, days, req.RangeDays)
}

func compareFunnelEntryWindows(ctx context.Context, store Store, query FunnelQuery, previousRange Range, days, requestedDays int) (api.InsightFunnelPeriodComparison, error) {
	var result api.InsightFunnelPeriodComparison
	current, err := runFunnel(ctx, store, query, false)
	if err != nil {
		return result, err
	}
	query.Range = previousRange
	if current.report.Cohort != nil {
		query.cohortRefreshedAt = &current.report.Cohort.RefreshedAt
	}
	previous, err := runFunnel(ctx, store, query, false)
	if err != nil {
		return result, err
	}
	result = api.InsightFunnelPeriodComparison{
		Current: current.result(query.Request.Steps), Previous: previous.result(query.Request.Steps),
		RangeDays: days, RequestedRangeDays: requestedDays,
	}
	if query.entryProperty != "" {
		result.Segments = funnelPeriodSegments(query.entryProperty, result, current.counts, previous.counts)
	}
	return result, nil
}
