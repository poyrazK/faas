package insights_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestTrendReleaseComparesExactWindowsWithTheSameFilters(t *testing.T) {
	f := newFixture(t)
	selected, other := f.customer(t, "selected"), f.customer(t, "other")
	const failed, attempted = "export_failed", "export_attempted"
	const day = 24 * time.Hour
	at := f.now.Add(-2*day - 4*time.Hour + 123456*time.Microsecond)
	activation := api.ProjectReleaseActivation{ID: "activation", ReleaseID: "release", RecordedAt: at}
	where := map[string]string{"format": "csv"}
	event := func(customer, name string, fromActivation time.Duration, props map[string]string) state.FlagConversionEvent {
		item := f.ev(customer, name, f.now.Sub(at.Add(fromActivation)), nil)
		item.Properties = props
		return item
	}
	f.track(t,
		event(selected, failed, -day-time.Microsecond, where), event(selected, failed, -day, where),
		event(selected, failed, -time.Microsecond, where), event(selected, failed, 0, where),
		event(selected, failed, day, where), event(selected, failed, time.Hour, nil),
		event(other, failed, time.Hour, where),
		event(selected, attempted, -time.Hour, where), event(selected, attempted, 0, where),
		event(selected, attempted, day-time.Microsecond, where), event(selected, attempted, time.Hour, nil),
	)
	createCohort := func(key, member string) string {
		t.Helper()
		cohort, err := f.store.CreateAnalyticsCohort(f.ctx, state.AnalyticsCohort{
			AccountID: f.scope.AccountID, EnvironmentID: f.scope.EnvironmentID, Key: key,
		}, api.AnalyticsCohortsMaxPerEnvironment)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, []string{member}, false, cohort.RefreshRequestedAt.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		return cohort.Key
	}
	req := api.InsightTrendReleaseRequest{
		Activation: activation.ID, Event: failed, ComparisonEvent: attempted, Where: where, Cohort: createCohort("csv-exporters", selected),
	}
	got, err := insights.CompareTrendRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, req, 30, f.now)
	if err != nil || got.Activation.ID != activation.ID || !got.Before.Events.From.Equal(at.Add(-day)) ||
		!got.Before.Events.Until.Equal(at) || !got.After.Events.From.Equal(at) || !got.After.Events.Until.Equal(at.Add(day)) {
		t.Fatalf("comparison windows = %+v, %v", got, err)
	}
	check := func(series api.InsightEventSeries, n int64) {
		t.Helper()
		if len(series.Points) != 1 || series.Points[0].Events != n || series.Points[0].Units != 1 || !series.Points[0].Start.Equal(series.From) || series.Cohort == nil {
			t.Fatalf("expected %d events from one account in the exact window: %+v", n, series)
		}
	}
	check(got.Before.Events, 2)
	check(got.After.Events, 1)
	check(*got.Before.ComparisonEvents, 1)
	check(*got.After.ComparisonEvents, 2)
	if got.Before.Events.Cohort.RefreshedAt != got.After.Events.Cohort.RefreshedAt {
		t.Fatal("both windows should use the same cohort version")
	}
	req.ComparisonEvent = ""
	single, err := insights.CompareTrendRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, req, 30, f.now)
	if err != nil || single.After.ComparisonEvents != nil {
		t.Fatalf("single event comparison = %+v, %v", single, err)
	}
	check(single.Before.Events, 2)
	check(single.After.Events, 1)
	req.ComparisonCohort = createCohort("other-exporters", other)
	cohorts, err := insights.CompareTrendRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, req, 30, f.now)
	if err != nil || cohorts.Before.ComparisonEvents == nil || len(cohorts.Before.ComparisonEvents.Points) != 0 || cohorts.After.ComparisonEvents == nil {
		t.Fatalf("cohort comparison = %+v, %v", cohorts, err)
	}
	check(*cohorts.After.ComparisonEvents, 1)
	if _, err := insights.CompareTrendRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, req, 30, at.Add(day-time.Microsecond)); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("incomplete after window = %v", err)
	}
	if _, err := insights.CompareTrendRelease(f.ctx, f.store, f.scope.EnvironmentID, activation, req, 1, at.Add(day)); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("window outside retention = %v", err)
	}
}
