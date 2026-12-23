package insights_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR 20261208165344 §3–§4: a series that starts before the hot window is
// day-aligned and reads archived days from their summaries, never twice;
// other shapes and raw-only queries are refused there.
func TestSeriesReadsArchivedDaySummaries(t *testing.T) {
	f := newFixture(t)
	a, b := f.customer(t, "a"), f.customer(t, "b")
	hot := api.AnalyticsHotStart(f.now)
	archivedDay, rawDay := hot.AddDate(0, 0, -5), hot.AddDate(0, 0, -4)
	f.track(t,
		state.FlagConversionEvent{CustomerID: a, Name: "signup", At: archivedDay.Add(time.Hour), Value: 1},
		state.FlagConversionEvent{CustomerID: a, Name: "signup", At: archivedDay.Add(2 * time.Hour), Value: 2, Subject: "user-1"},
		state.FlagConversionEvent{CustomerID: b, Name: "signup", At: rawDay.Add(time.Hour), Value: 4},
		state.FlagConversionEvent{CustomerID: b, Name: "signup", At: hot.Add(time.Hour), Value: 8},
	)
	env := f.scope.EnvironmentID
	if ok, err := f.store.ClaimAnalyticsArchiveDay(f.ctx, state.AnalyticsArchivedDay{AccountID: f.scope.AccountID, EnvironmentID: env,
		Day: archivedDay, ObjectKey: "faas-analytics/x"}, "claim", f.now, f.now); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	if ok, err := f.store.CompleteAnalyticsArchiveDay(f.ctx, state.AnalyticsArchiveCompletion{EnvironmentID: env, Day: archivedDay,
		ClaimID: "claim", Parts: 1, Events: 2, Bytes: 10, At: f.now}); err != nil || !ok {
		t.Fatalf("complete = %v, %v", ok, err)
	}
	// One of the archived day's raw rows is still waiting for deletion.
	if n, err := f.store.DeleteAnalyticsEventsOfDay(f.ctx, env, archivedDay, 1); err != nil || n != 1 {
		t.Fatalf("delete = %d, %v", n, err)
	}
	rng := insights.Range{From: archivedDay.Add(-3 * time.Hour), Until: hot.AddDate(0, 0, 2)}
	out, err := insights.Series(f.ctx, f.store, insights.SeriesQuery{EnvironmentID: env, Event: "signup", Range: rng, Now: f.now, Archive: f.store})
	if err != nil {
		t.Fatal(err)
	}
	if !out.From.Equal(archivedDay) {
		t.Fatalf("from = %v; want rounded up to %v", out.From, archivedDay)
	}
	got := map[time.Time]api.InsightEventPoint{}
	for _, p := range out.Points {
		got[p.Start] = p
	}
	if p := got[archivedDay]; p.Events != 2 || p.Units != 1 || p.Value != 3 {
		t.Fatalf("archived day = %+v; want its summary only", p)
	}
	if p := got[rawDay]; p.Events != 1 || p.Value != 4 {
		t.Fatalf("raw old day = %+v", p)
	}
	if p := got[hot]; p.Events != 1 || p.Value != 8 {
		t.Fatalf("hot day = %+v", p)
	}
	subjects, err := insights.Series(f.ctx, f.store, insights.SeriesQuery{EnvironmentID: env, Event: "signup", Unit: "subject", Range: rng, Now: f.now, Archive: f.store})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range subjects.Points {
		if p.Start.Equal(archivedDay) && (p.Events != 1 || p.Units != 1 || p.Value != 2) {
			t.Fatalf("archived day by subject = %+v; want only the event with a subject", p)
		}
	}

	for name, q := range map[string]insights.SeriesQuery{
		"hourly":    {Interval: "hour", Range: insights.Range{From: hot.Add(-time.Hour), Until: hot.Add(time.Hour)}},
		"weekly":    {Interval: "week", Range: rng},
		"property":  {Property: "plan", Range: rng},
		"breakdown": {By: "property:plan", Range: rng},
		"filter":    {Where: map[string]string{"plan": "pro"}, Range: rng},
	} {
		q.EnvironmentID, q.Event, q.Now, q.Archive = env, "signup", f.now, f.store
		if _, err := insights.Series(f.ctx, f.store, q); !errors.Is(err, insights.ErrArchived) {
			t.Fatalf("%s before the hot window = %v; want ErrArchived", name, err)
		}
	}
	if err := insights.RequireHot(rng, f.now, "a funnel"); !errors.Is(err, insights.ErrArchived) {
		t.Fatalf("require hot on an old range = %v", err)
	}
	if err := insights.RequireHot(insights.Range{From: hot, Until: f.now}, f.now, "a funnel"); err != nil {
		t.Fatalf("require hot on the hot window = %v", err)
	}
}
