package insights

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// CompareTrendRelease uses two complete, adjacent 24-hour buckets anchored at
// the recorded activation. One scan keeps both sides on the same snapshot of
// the events and any live cohort membership.
func CompareTrendRelease(ctx context.Context, store Store, environmentID string, activation api.ProjectReleaseActivation, req api.InsightTrendReleaseRequest, retentionDays int, now time.Time) (api.InsightTrendReleaseComparison, error) {
	const day = 24 * time.Hour
	var out api.InsightTrendReleaseComparison
	at := activation.RecordedAt.UTC()
	if at.IsZero() {
		return out, invalid("the release has no recorded activation time")
	}
	if retentionDays <= 0 {
		return out, invalid("the plan keeps no events for this query")
	}
	rng := Range{From: at.Add(-day), Until: at.Add(day)}
	if rng.Until.After(now) {
		return out, invalid("the 24-hour window after this release ends at %s", rng.Until.Format(time.RFC3339Nano))
	}
	if rng.From.Before(now.UTC().AddDate(0, 0, -retentionDays)) {
		return out, invalid("the full 24-hour window before this release is outside retained event history")
	}
	if err := RequireHot(rng, now, "an event comparison around a release"); err != nil {
		return out, err
	}

	var pair api.InsightTrendComparison
	var err error
	switch {
	case req.ComparisonCohort != "" && req.ComparisonEvent != "":
		return out, invalid("compare either two events or two cohorts around a release")
	case req.ComparisonCohort != "":
		pair, err = compareEventTrendCohorts(ctx, store, environmentID, api.InsightTrendComparisonRequest{
			Event: req.Event, Cohort: req.Cohort, ComparisonCohort: req.ComparisonCohort, Where: req.Where,
		}, rng, rng.From)
	case req.ComparisonEvent != "":
		pair, err = compareTrendEvents(ctx, store, environmentID, api.InsightTrendEventPairRequest{
			Event: req.Event, ComparisonEvent: req.ComparisonEvent, Cohort: req.Cohort, Where: req.Where,
		}, rng, rng.From)
	default:
		pair.Primary, err = Series(ctx, store, SeriesQuery{
			EnvironmentID: environmentID, Event: req.Event, Cohort: req.Cohort, Where: req.Where, Range: rng,
		})
	}
	if err != nil {
		return out, err
	}
	out.Activation = activation
	out.After.Events, out.Before.Events = splitTrendPeriods(pair.Primary, at)
	if pair.Comparison.Event != "" {
		after, before := splitTrendPeriods(pair.Comparison, at)
		out.After.ComparisonEvents, out.Before.ComparisonEvents = &after, &before
	}
	return out, nil
}
