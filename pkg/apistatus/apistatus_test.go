package apistatus_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apistatus"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	appA = "11111111-1111-4111-8111-111111111111"
	appB = "22222222-2222-4222-8222-222222222222"
	acct = "33333333-3333-4333-8333-333333333333"
)

var t0 = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func call(app string, at time.Time, outcome string, ms int) apistatus.Call {
	return apistatus.Call{AccountID: acct, AppID: app, At: at, Outcome: outcome, LatencyMS: ms}
}

// adr: 20261209184217
func TestAggregatorSumsPerAppHour(t *testing.T) {
	a := apistatus.NewAggregator(2)
	for _, c := range []apistatus.Call{
		call(appA, t0.Add(time.Minute), api.APICallOutcomeOK, 15),
		call(appA, t0.Add(30*time.Minute), api.APICallOutcomeAppError, 900),
		call(appA, t0.Add(59*time.Minute), api.APICallOutcomePlatformError, 0),
		call(appA, t0.Add(40*time.Minute), api.APICallOutcomeRefused, 0),
		call(appB, t0, api.APICallOutcomeOK, 0), // served by the gateway: no latency
	} {
		if !a.Add(c) {
			t.Fatalf("Add(%+v) dropped", c)
		}
	}
	if a.Add(call(appA, t0.Add(time.Hour), api.APICallOutcomeOK, 5)) {
		t.Fatal("a third app-hour fit in a two-row aggregator")
	}
	if a.Add(call(appA, t0, "bogus", 5)) || a.Add(apistatus.Call{AppID: appA, At: t0, Outcome: api.APICallOutcomeOK}) {
		t.Fatal("an invalid call was counted")
	}
	if a.Dropped() != 1 {
		t.Fatalf("dropped = %d, want 1", a.Dropped())
	}
	rows := a.Take()
	if len(rows) != 2 || len(a.Take()) != 0 {
		t.Fatalf("take = %d rows, then not empty", len(rows))
	}
	var got state.APIStatusHour
	for _, r := range rows {
		if r.AppID == appA {
			got = r
		}
	}
	if got.Calls != 4 || got.AppErrors != 1 || got.PlatformErrors != 1 || got.Refusals != 1 || got.LatencyMaxMS != 900 || !got.HourStart.Equal(t0) {
		t.Fatalf("app A hour = %+v", got)
	}
	var answered int64
	for _, c := range got.LatencyHist {
		answered += c
	}
	if answered != 2 {
		t.Fatalf("histogram holds %d calls, want the 2 answered", answered)
	}
}

// adr: 20261209184217
func TestSummarize(t *testing.T) {
	hist := func(ms int, n int64) []int64 {
		h := make([]int64, api.RequestAnalyticsLatencyBuckets)
		a := apistatus.NewAggregator(1)
		a.Add(call(appA, t0, api.APICallOutcomeOK, ms))
		for i, c := range a.Take()[0].LatencyHist {
			h[i] = c * n
		}
		return h
	}
	day1 := t0.Truncate(24 * time.Hour)
	day2 := day1.Add(24 * time.Hour)
	hours := []state.APIStatusHour{
		{AppID: appA, HourStart: day1.Add(3 * time.Hour), Calls: 110, PlatformErrors: 2, AppErrors: 3, Refusals: 10, LatencyHist: hist(40, 95), LatencyMaxMS: 40},
		{AppID: appA, HourStart: day2.Add(5 * time.Hour), Calls: 5, LatencyHist: hist(400, 5), LatencyMaxMS: 400},
		{AppID: appA, HourStart: day2.Add(48 * time.Hour), Calls: 99}, // after until
	}
	s := apistatus.Summarize(hours, nil, day1.Add(7*time.Hour), day2.Add(24*time.Hour))
	if len(s.Days) != 2 || !s.Start.Equal(day1) {
		t.Fatalf("days = %d start %v", len(s.Days), s.Start)
	}
	d1 := s.Days[0]
	if d1.Calls != 110 || d1.Counted != 100 || !d1.Enough || math.Abs(d1.AvailabilityPercent-98) > 1e-9 || math.Abs(d1.ErrorPercent-5) > 1e-9 {
		t.Fatalf("day 1 = %+v", d1)
	}
	if d1.P95MS <= 30 || d1.P95MS > 40 {
		t.Fatalf("day 1 p95 = %d, want within the 40 ms bucket", d1.P95MS)
	}
	if d2 := s.Days[1]; d2.Enough || d2.Counted != 5 {
		t.Fatalf("day 2 = %+v, want not enough calls", d2)
	}
	if s.Calls != 115 || s.Counted != 105 || !s.Enough {
		t.Fatalf("window = %+v", s.Window)
	}
	if empty := apistatus.Summarize(nil, nil, day2, day1); len(empty.Days) != 0 || empty.Calls != 0 {
		t.Fatalf("empty = %+v", empty)
	}
}

// flakyStore fails the first add.
type flakyStore struct {
	state.APIStatusStore
	fail    bool
	deleted []time.Time
}

func (f *flakyStore) AddAPIStatusHours(ctx context.Context, rows []state.APIStatusHour) error {
	if f.fail {
		f.fail = false
		return errors.New("db down")
	}
	return f.APIStatusStore.AddAPIStatusHours(ctx, rows)
}

func (f *flakyStore) DeleteAPIStatusHoursBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	f.deleted = append(f.deleted, cutoff)
	return f.APIStatusStore.DeleteAPIStatusHoursBefore(ctx, cutoff)
}

// adr: 20261209184217
func TestFlusherRetriesAndTrims(t *testing.T) {
	ctx := context.Background()
	mem := state.NewMemStore()
	store := &flakyStore{APIStatusStore: mem, fail: true}
	now := t0
	agg := apistatus.NewAggregator(0)
	f := &apistatus.Flusher{Agg: agg, Store: store, Now: func() time.Time { return now }}
	agg.Add(call(appA, t0, api.APICallOutcomeOK, 20))
	f.Flush(ctx) // fails; the row goes back
	agg.Add(call(appA, t0, api.APICallOutcomeOK, 20))
	now = now.Add(time.Minute)
	f.Flush(ctx)
	got, err := mem.ListAPIStatusHours(ctx, appA, t0, t0.Add(time.Hour))
	if err != nil || len(got) != 1 || got[0].Calls != 2 {
		t.Fatalf("stored = %+v, %v; want both calls in one hour", got, err)
	}
	if len(store.deleted) != 1 {
		t.Fatalf("retention ran %d times in the first hour, want 1", len(store.deleted))
	}
	if want := t0.Add(-api.APIStatusRetentionDays * 24 * time.Hour); !store.deleted[0].Equal(want) {
		t.Fatalf("cutoff = %v, want %v", store.deleted[0], want)
	}
	now = now.Add(time.Hour)
	f.Flush(ctx)
	if len(store.deleted) != 2 {
		t.Fatalf("retention ran %d times after an hour, want 2", len(store.deleted))
	}
}

// adr: 20261209184217 — hours that overlap a readiness maintenance window
// are shown as maintenance and
// left out of availability; their calls still count as errors.
func TestSummarizeLeavesMaintenanceOutOfAvailability(t *testing.T) {
	day := t0.Truncate(24 * time.Hour)
	hours := []state.APIStatusHour{
		{AppID: appA, HourStart: day.Add(1 * time.Hour), Calls: 100, PlatformErrors: 1},
		{AppID: appA, HourStart: day.Add(2 * time.Hour), Calls: 50, PlatformErrors: 40, Refusals: 10},
		{AppID: appA, HourStart: day.Add(5 * time.Hour), Calls: 10, PlatformErrors: 10},
	}
	maint := []state.APIStatusMaintenance{
		// 02:30–02:45 overlaps the 02:00 hour only.
		{Start: day.Add(150 * time.Minute), End: day.Add(165 * time.Minute)},
		// A window cancelled at 06:00: 05:00–06:00.
		{Start: day.Add(5 * time.Hour), End: day.Add(6 * time.Hour)},
	}
	s := apistatus.Summarize(hours, maint, day, day.Add(24*time.Hour))
	d := s.Days[0]
	if d.MaintenanceHours != 2 || s.MaintenanceHours != 2 {
		t.Fatalf("maintenance hours day=%d window=%d, want 2", d.MaintenanceHours, s.MaintenanceHours)
	}
	// Outside maintenance: 100 counted, 1 platform error.
	if math.Abs(d.AvailabilityPercent-99) > 1e-9 {
		t.Fatalf("availability = %v, want 99", d.AvailabilityPercent)
	}
	// Errors keep every hour: 51 / 150 counted.
	if d.Counted != 150 || math.Abs(d.ErrorPercent-100*51.0/150) > 1e-9 {
		t.Fatalf("errors = %+v", d)
	}
	all := apistatus.Summarize(hours[1:2], maint, day, day.Add(24*time.Hour))
	if all.AvailabilityPercent != 100 {
		t.Fatalf("all counted calls in maintenance: availability = %v, want 100", all.AvailabilityPercent)
	}
}
