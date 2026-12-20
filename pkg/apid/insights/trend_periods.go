package insights

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// CompareTrendPeriods reads the two adjacent windows together, then splits on
// their shared boundary. Both sides use the same event and cohort definitions.
func CompareTrendPeriods(ctx context.Context, store Store, environmentID string, req api.InsightTrendPeriodRequest, retentionDays int, now time.Time) (api.InsightTrendPeriodComparison, error) {
	var out api.InsightTrendPeriodComparison
	interval, width, until, err := trendComparisonBucket(now, req.Interval)
	if err != nil {
		return out, err
	}
	if req.RangeDays < 1 || req.RangeDays > api.AnalyticsQueryMaxDays {
		return out, invalid("range_days is 1 to %d", api.AnalyticsQueryMaxDays)
	}
	if retentionDays <= 0 {
		return out, invalid("the plan keeps no events for this query")
	}
	out.RequestedBuckets = int(time.Duration(req.RangeDays) * 24 * time.Hour / width)
	if out.RequestedBuckets == 0 {
		return out, invalid("the lookback must cover at least one complete UTC %s", interval)
	}
	// Drill-downs require raw events. Keep both windows inside retained raw history.
	oldest := now.UTC().AddDate(0, 0, -retentionDays)
	if hot := api.AnalyticsHotStart(now); oldest.Before(hot) {
		oldest = hot
	}
	out.Buckets = min(out.RequestedBuckets, int(until.Sub(oldest)/width)/2)
	if out.Buckets < 1 {
		return out, invalid("available event history must cover two complete UTC %ss", interval)
	}
	span := time.Duration(out.Buckets) * width
	middle := until.Add(-span)
	rng := Range{From: middle.Add(-span), Until: until}
	if req.ComparisonEvent == "" {
		events, err := Series(ctx, store, SeriesQuery{
			EnvironmentID: environmentID, Event: req.Event, Where: req.Where, Interval: interval, Align: "calendar", Cohort: req.Cohort, Range: rng,
		})
		if err != nil {
			return out, err
		}
		out.Current.Events, out.Previous.Events = splitTrendPeriods(events, middle)
		return out, nil
	}
	pair, err := CompareTrendEvents(ctx, store, environmentID, api.InsightTrendEventPairRequest{
		Event: req.Event, ComparisonEvent: req.ComparisonEvent, Where: req.Where, Interval: interval, Cohort: req.Cohort,
	}, rng)
	if err != nil {
		return out, err
	}
	out.Current.Events, out.Previous.Events = splitTrendPeriods(pair.Primary, middle)
	current, previous := splitTrendPeriods(pair.Comparison, middle)
	out.Current.ComparisonEvents, out.Previous.ComparisonEvents = &current, &previous
	return out, nil
}

func splitTrendPeriods(series api.InsightEventSeries, middle time.Time) (current, previous api.InsightEventSeries) {
	current, previous = series, series
	current.From, previous.Until = middle, middle
	cut := 0
	for cut < len(series.Points) && series.Points[cut].Start.Before(middle) {
		cut++
	}
	current.Points, previous.Points = series.Points[cut:], series.Points[:cut:cut]
	return current, previous
}
