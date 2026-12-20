package insights_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFunnelReleaseComparesFullyObservedEntries(t *testing.T) {
	f := newFixture(t)
	const day = 24 * time.Hour
	const hour = time.Hour
	at := f.now.Add(-2*day - 4*hour + 123456*time.Microsecond)
	activation := api.ProjectReleaseActivation{ID: "activation", ReleaseID: "release", RecordedAt: at}
	alert := api.FunnelAlertSnapshot{
		Funnel: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{
			{Event: "start", Where: map[string]string{"source": "web"}}, {Event: "complete"},
		}},
		Alert: api.SavedInsightAlert{SegmentProperty: "device"},
		Comparison: api.InsightFunnelPeriodComparison{
			RequestedRangeDays: 3,
			Current:            api.InsightFunnel{Window: "24h0m0s"},
		},
	}
	customer := func(name string) string { return f.customer(t, name) }
	prior, crossRelease := customer("prior"), customer("cross")
	later, nonConverter := customer("later"), customer("non-converter")
	differentSource, immature := customer("different-source"), customer("immature")
	event := func(id, name string, offset time.Duration, properties map[string]string) state.FlagConversionEvent {
		e := f.ev(id, name, f.now.Sub(at.Add(offset)), nil)
		e.Properties = properties
		return e
	}
	mobile := map[string]string{"source": "web", "device": "mobile"}
	f.track(t,
		event(prior, "start", -2*day, mobile),
		event(prior, "complete", -day, nil),
		event(crossRelease, "start", -day, mobile), // Too late to finish before the release.
		event(crossRelease, "complete", hour, nil),
		event(nonConverter, "start", 0, mobile), // Activation itself belongs to the after period.
		event(later, "start", day-2*hour, mobile),
		event(later, "complete", day+hour, nil), // After entries close, within this entrant's deadline.
		event(differentSource, "start", hour, map[string]string{"source": "api"}),
		event(immature, "start", day, mobile), // The end of the entry period is exclusive.
	)

	result, err := insights.CompareFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, alert, 30, f.now)
	if err != nil {
		t.Fatal(err)
	}
	pair := result.Comparison
	if pair.RangeDays != 1 || pair.RequestedRangeDays != 3 || result.Activation.ID != activation.ID ||
		!pair.Previous.From.Equal(at.Add(-2*day)) || !pair.Previous.Until.Equal(at.Add(-day)) ||
		!pair.Current.From.Equal(at) || !pair.Current.Until.Equal(at.Add(day)) ||
		!result.ObservationUntil.Equal(at.Add(2*day)) {
		t.Fatalf("unexpected before/after windows: %+v", result)
	}
	if pair.Previous.Steps[0].Units != 1 || pair.Previous.Steps[1].Units != 1 ||
		pair.Current.Steps[0].Units != 2 || pair.Current.Steps[1].Units != 1 {
		t.Fatalf("unexpected entrants or conversions: before %+v, after %+v", pair.Previous.Steps, pair.Current.Steps)
	}
	if pair.Segments == nil || pair.Segments.Property != "device" || len(pair.Segments.Rows) != 1 ||
		pair.Segments.Rows[0].Impact == nil || pair.Segments.Rows[0].Impact.Contribution != -0.5 {
		t.Fatalf("unexpected segment comparison: %+v", pair.Segments)
	}
	if _, err := insights.CompareFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, alert, 30, at.Add(2*day-time.Microsecond)); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("incomplete after window: %v", err)
	}
	if _, err := insights.CompareFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, alert, 3, f.now); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("baseline outside retained history: %v", err)
	}
	saved := api.InsightFunnelPeriodRequest{Funnel: alert.Funnel, RangeDays: 3, SegmentProperty: "device"}
	saved.Funnel.Window = alert.Comparison.Current.Window
	readyAt := at.Add(2 * day)
	_, err = insights.CompareSavedFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, saved, 30, readyAt.Add(-time.Microsecond))
	var pending *insights.FunnelReleaseNotReady
	if !errors.As(err, &pending) || !pending.ReadyAt.Equal(readyAt) {
		t.Fatalf("expected comparison to become ready at %s, got %v", readyAt, err)
	}
	direct, err := insights.CompareSavedFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, saved, 30, readyAt)
	if err != nil || !reflect.DeepEqual(direct, result) {
		t.Fatalf("saved funnel comparison: %+v, %v", direct, err)
	}
}

func TestFunnelReleaseUsesCapturedCohortMembership(t *testing.T) {
	f := newFixture(t)
	cohort, err := f.store.CreateAnalyticsCohort(f.ctx, state.AnalyticsCohort{
		AccountID: f.scope.AccountID, EnvironmentID: f.scope.EnvironmentID, Key: "active",
	}, api.AnalyticsCohortsMaxPerEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	refreshed := cohort.RefreshRequestedAt.Add(time.Minute)
	if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, []string{f.customer(t, "member")}, false, refreshed); err != nil {
		t.Fatal(err)
	}
	activation := api.ProjectReleaseActivation{RecordedAt: f.now.Add(-72 * time.Hour)}
	alert := api.FunnelAlertSnapshot{
		Funnel: api.InsightFunnelRequest{Window: "24h", Cohort: cohort.Key, Steps: []api.InsightStepRequest{{Event: "start"}, {Event: "complete"}}},
		Comparison: api.InsightFunnelPeriodComparison{
			RequestedRangeDays: 1,
			Current:            api.InsightFunnel{Cohort: &api.InsightTrendCohort{RefreshedAt: refreshed.Add(-time.Minute)}},
		},
	}
	if _, err := insights.CompareFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, alert, 30, f.now); !errors.Is(err, insights.ErrTrendCohortChanged) {
		t.Fatalf("expected changed cohort: %v", err)
	}
	alert.Comparison.Current.Cohort.RefreshedAt = refreshed
	evidence, err := insights.CompareFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, alert, 30, f.now)
	if err != nil {
		t.Fatalf("captured cohort remains usable: %v", err)
	}
	if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, nil, false, refreshed.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{Kind: api.AnalyticsReviewFunnelReleaseComparison},
		Query:                         &alert.Funnel,
		ReleaseComparison:             &api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: evidence, EvaluatedAt: f.now},
	}
	if _, err := insights.CompareReleaseFunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, review,
		insights.ReleaseFunnelDropOffRequest{Step: 1}, 30, f.now); !errors.Is(err, insights.ErrTrendCohortChanged) {
		t.Fatalf("drop-offs must use the cohort membership captured in the review: %v", err)
	}
}
