package insights

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

func validLiveCohortPair(primary, comparison string) error {
	if !flags.ValidKey(primary) || !flags.ValidKey(comparison) || primary == comparison {
		return invalid("choose two different live cohorts")
	}
	return nil
}

func trendComparisonBucket(from time.Time, interval string) (string, time.Duration, time.Time, error) {
	const day = 24 * time.Hour
	switch interval {
	case "", "day":
		return "day", day, from.UTC().Truncate(day), nil
	case "week":
		return "week", 7 * day, periodStart(from, true), nil
	default:
		return "", 0, time.Time{}, invalid("a trend comparison interval is day or week")
	}
}

func CompareEventTrendCohorts(ctx context.Context, store Store, environmentID string, req api.InsightTrendComparisonRequest, rng Range) (api.InsightTrendComparison, error) {
	return compareEventTrendCohorts(ctx, store, environmentID, req, rng, time.Time{})
}

func compareEventTrendCohorts(ctx context.Context, store Store, environmentID string, req api.InsightTrendComparisonRequest, rng Range, origin time.Time) (api.InsightTrendComparison, error) {
	if err := validLiveCohortPair(req.Cohort, req.ComparisonCohort); err != nil {
		return api.InsightTrendComparison{}, err
	}
	if err := validStep(api.InsightStepRequest{Event: req.Event, Where: req.Where}); err != nil {
		return api.InsightTrendComparison{}, err
	}
	interval, bucket, calendarOrigin, err := trendComparisonBucket(rng.From, req.Interval)
	if err != nil {
		return api.InsightTrendComparison{}, err
	}
	if origin.IsZero() {
		origin = calendarOrigin
	}
	seriesStore, ok := store.(state.AnalyticsTrendComparisonStore)
	if !ok {
		return api.InsightTrendComparison{}, errors.New("analytics trend comparison unavailable")
	}
	primary, err := liveAnalyticsCohort(ctx, store, environmentID, req.Cohort)
	if err != nil {
		return api.InsightTrendComparison{}, err
	}
	comparison, err := liveAnalyticsCohort(ctx, store, environmentID, req.ComparisonCohort)
	if err != nil {
		return api.InsightTrendComparison{}, err
	}
	query := state.AnalyticsSeriesQuery{
		AnalyticsMatch: state.AnalyticsMatch{EnvironmentID: environmentID, Name: req.Event, From: rng.From, Until: rng.Until, Properties: req.Where},
		Bucket:         bucket, Origin: origin, Unit: state.AnalyticsUnitCustomer,
	}
	series, err := seriesStore.CompareAnalyticsTrendCohorts(ctx, query, primary.ID, comparison.ID)
	if err != nil {
		return api.InsightTrendComparison{}, err
	}
	for _, cohort := range []*state.AnalyticsCohort{primary, comparison} {
		if err := checkLiveAnalyticsCohort(ctx, store, cohort); err != nil {
			return api.InsightTrendComparison{}, err
		}
	}
	plot := func(cohort *state.AnalyticsCohort) api.InsightEventSeries {
		return comparisonTrendSeries(req.Event, interval, rng, series[cohort.ID], liveAnalyticsCohortInfo(cohort))
	}
	return api.InsightTrendComparison{Primary: plot(primary), Comparison: plot(comparison)}, nil
}

func comparisonTrendSeries(event, interval string, rng Range, rows []state.AnalyticsSeriesRow, cohort *api.InsightTrendCohort) api.InsightEventSeries {
	points := make([]api.InsightEventPoint, 0, len(rows))
	for _, row := range rows {
		points = append(points, api.InsightEventPoint{Start: row.BucketStart, Events: row.Events, Units: row.Units, Value: row.ValueSum})
	}
	return api.InsightEventSeries{Event: event, Unit: state.AnalyticsUnitCustomer, Interval: interval,
		From: rng.From, Until: rng.Until, Points: points, Cohort: cohort}
}

func validTrendEventPair(primary, comparison string) error {
	if primary == comparison {
		return invalid("choose two different events")
	}
	return validStep(api.InsightStepRequest{Event: comparison})
}

func CompareTrendEvents(ctx context.Context, store Store, environmentID string, req api.InsightTrendEventPairRequest, rng Range) (api.InsightTrendComparison, error) {
	return compareTrendEvents(ctx, store, environmentID, req, rng, time.Time{})
}

func compareTrendEvents(ctx context.Context, store Store, environmentID string, req api.InsightTrendEventPairRequest, rng Range, origin time.Time) (api.InsightTrendComparison, error) {
	if err := validStep(api.InsightStepRequest{Event: req.Event, Where: req.Where}); err != nil {
		return api.InsightTrendComparison{}, err
	}
	if err := validTrendEventPair(req.Event, req.ComparisonEvent); err != nil {
		return api.InsightTrendComparison{}, err
	}
	interval, bucket, calendarOrigin, err := trendComparisonBucket(rng.From, req.Interval)
	if err != nil {
		return api.InsightTrendComparison{}, err
	}
	if origin.IsZero() {
		origin = calendarOrigin
	}
	seriesStore, ok := store.(state.AnalyticsTrendEventPairStore)
	if !ok {
		return api.InsightTrendComparison{}, errors.New("analytics event comparison unavailable")
	}
	cohort, err := liveAnalyticsCohort(ctx, store, environmentID, req.Cohort)
	if err != nil {
		return api.InsightTrendComparison{}, err
	}
	query := state.AnalyticsSeriesQuery{
		AnalyticsMatch: state.AnalyticsMatch{EnvironmentID: environmentID, Name: req.Event, From: rng.From, Until: rng.Until, Properties: req.Where},
		Bucket:         bucket, Origin: origin, Unit: state.AnalyticsUnitCustomer,
	}
	var info *api.InsightTrendCohort
	if cohort != nil {
		query.LiveCohortID, info = cohort.ID, liveAnalyticsCohortInfo(cohort)
	}
	series, err := seriesStore.CompareAnalyticsTrendEvents(ctx, query, req.ComparisonEvent)
	if err != nil {
		return api.InsightTrendComparison{}, err
	}
	if err := checkLiveAnalyticsCohort(ctx, store, cohort); err != nil {
		return api.InsightTrendComparison{}, err
	}
	return api.InsightTrendComparison{
		Primary:    comparisonTrendSeries(req.Event, interval, rng, series[req.Event], info),
		Comparison: comparisonTrendSeries(req.ComparisonEvent, interval, rng, series[req.ComparisonEvent], info),
	}, nil
}
