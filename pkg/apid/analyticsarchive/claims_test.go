package analyticsarchive_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsarchive"
	"github.com/onebox-faas/faas/pkg/state"
)

func (f fixture) oldDay(t *testing.T, events int) time.Time {
	t.Helper()
	old := api.AnalyticsHotStart(f.now).AddDate(0, 0, -1).Add(time.Hour)
	for i := range events {
		f.track(t, state.FlagConversionEvent{CustomerID: f.customer, Name: "signup", At: old.Add(time.Duration(i) * time.Minute), Value: int64(i + 1)})
	}
	return state.AnalyticsDay(old)
}

func (f fixture) rawCount(t *testing.T) int {
	t.Helper()
	rows, err := f.store.ExportAnalyticsEvents(f.ctx, state.AnalyticsExportQuery{EnvironmentID: f.scope.EnvironmentID,
		From: f.now.AddDate(-1, 0, 0), Until: f.now, Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

// A day another archiver holds is left alone: no object, no deletes.
func TestArchiveLeavesADayClaimedElsewhere(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	day := f.oldDay(t, 2)
	if ok, err := f.store.ClaimAnalyticsArchiveDay(f.ctx, state.AnalyticsArchivedDay{AccountID: f.scope.AccountID,
		EnvironmentID: f.scope.EnvironmentID, Day: day, ObjectKey: analyticsarchive.Key(f.scope.AccountID, f.scope.EnvironmentID, day)},
		"other-replica", f.now, f.now.Add(-time.Hour)); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	if err := f.archiver().Run(f.ctx, f.now, retention()); err != nil {
		t.Fatal(err)
	}
	if len(f.objects.objects) != 0 || f.rawCount(t) != 2 {
		t.Fatalf("objects = %d, raw = %d; want the claimed day untouched", len(f.objects.objects), f.rawCount(t))
	}
	// Once the claim is stale another archiver takes the day over.
	if err := f.archiver().Run(f.ctx, f.now.Add(analyticsarchive.ClaimStale+time.Minute), retention()); err != nil {
		t.Fatal(err)
	}
	if len(f.objects.objects) != 1 || f.rawCount(t) != 0 {
		t.Fatalf("after a stale claim: objects = %d, raw = %d", len(f.objects.objects), f.rawCount(t))
	}
}

// An account waiting for deletion is not archived, so its erasure has
// nothing to miss (DPA §11).
func TestArchiveSkipsAccountsPendingDeletion(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	f.oldDay(t, 1)
	if err := f.store.MarkAccountDeletionPending(f.ctx, f.scope.AccountID); err != nil {
		t.Fatal(err)
	}
	if err := f.archiver().Run(f.ctx, f.now, retention()); err != nil || len(f.objects.objects) != 0 {
		t.Fatalf("pass = %v, %d objects; want none", err, len(f.objects.objects))
	}
}

// A failed day waits RetryAfter before it is tried again.
func TestArchiveBacksOffAFailedDay(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	f.oldDay(t, 1)
	a := f.archiver()
	a.Failed = map[string]time.Time{}
	f.objects.failPut = true
	if err := a.Run(f.ctx, f.now, retention()); err != nil || len(a.Failed) != 1 {
		t.Fatalf("failed pass = %v, failed = %v", err, a.Failed)
	}
	f.objects.failPut = false
	if err := a.Run(f.ctx, f.now.Add(time.Minute), retention()); err != nil || len(f.objects.objects) != 0 {
		t.Fatalf("pass inside the backoff = %v, %d objects; want skipped", err, len(f.objects.objects))
	}
	// The stale claim from the failed attempt is taken over after ClaimStale.
	if err := a.Run(f.ctx, f.now.Add(analyticsarchive.ClaimStale+time.Minute), retention()); err != nil || len(f.objects.objects) != 1 || len(a.Failed) != 0 {
		t.Fatalf("pass after the backoff = %v, %d objects, failed = %v", err, len(f.objects.objects), a.Failed)
	}
}

// ADR 20261208165344 §5: the download reads archived days, then every raw
// event (an old day that failed to archive included), each once; without a
// bucket it says the archive is unavailable.
func TestExportPagesArchiveThenPostgres(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	hot := api.AnalyticsHotStart(f.now)
	stuck := hot.AddDate(0, 0, -3).Add(time.Hour)
	f.track(t, state.FlagConversionEvent{CustomerID: f.customer, Name: "signup", At: stuck, Value: 7})
	f.objects.failPut = true
	if err := f.archiver().Run(f.ctx, f.now, retention()); err != nil {
		t.Fatal(err)
	}
	f.objects.failPut = false
	f.oldDay(t, 3)
	f.track(t, state.FlagConversionEvent{CustomerID: f.customer, Name: "signup", At: f.now.Add(-time.Hour), Value: 100})
	// The stuck day still holds a live claim, so only the newer old day archives.
	if err := f.archiver().Run(f.ctx, f.now, retention()); err != nil || len(f.objects.objects) != 1 {
		t.Fatalf("archive = %v, %d objects", err, len(f.objects.objects))
	}
	x := analyticsarchive.Export{Archive: f.store, Events: f.store, Reader: f.reader()}
	q := state.AnalyticsExportQuery{EnvironmentID: f.scope.EnvironmentID, From: hot.AddDate(0, 0, -10), Until: f.now, Limit: 2}
	var values []int64
	cur := analyticsarchive.Cursor{}
	for range 10 {
		rows, next, err := x.Page(f.ctx, q, cur, f.now)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			values = append(values, r.Value)
		}
		if next == "" {
			break
		}
		var ok bool
		if cur, ok = analyticsarchive.ParseCursor(next); !ok {
			t.Fatalf("cursor %q does not parse", next)
		}
	}
	want := map[int64]bool{1: true, 2: true, 3: true, 7: true, 100: true}
	if len(values) != len(want) {
		t.Fatalf("values = %v; want each of %v once", values, want)
	}
	for _, v := range values {
		if !want[v] {
			t.Fatalf("values = %v; unexpected %d", values, v)
		}
		delete(want, v)
	}

	x.Reader.Objects = nil
	if _, _, err := x.Page(f.ctx, q, analyticsarchive.Cursor{}, f.now); !errors.Is(err, analyticsarchive.ErrUnavailable) {
		t.Fatalf("without a bucket = %v; want ErrUnavailable", err)
	}
	for _, bad := range []string{"a-bad", "a2026-01-01", "-1", "x"} {
		if _, ok := analyticsarchive.ParseCursor(bad); ok {
			t.Fatalf("cursor %q parsed", bad)
		}
	}
}
