package analyticsarchive_test

import (
	"context"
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
		From: f.now.AddDate(-1, 0, 0), Until: f.now.AddDate(1, 0, 0), Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

// A day another archiver holds is left alone: no parts, no deletes.
func TestArchiveLeavesADayClaimedElsewhere(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	day := f.oldDay(t, 2)
	if ok, err := f.store.ClaimAnalyticsArchiveDay(f.ctx, state.AnalyticsArchivedDay{AccountID: f.scope.AccountID,
		EnvironmentID: f.scope.EnvironmentID, Day: day, ObjectKey: analyticsarchive.DayPrefix(f.scope.AccountID, f.scope.EnvironmentID, day)},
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
	takeover := f.now.Add(analyticsarchive.ClaimStale + time.Minute)
	if err := f.archiver().Run(f.ctx, takeover, retention()); err != nil || len(f.objects.objects) != 1 {
		t.Fatalf("after a stale claim: %v, objects = %d", err, len(f.objects.objects))
	}
	if err := f.archiver().Run(f.ctx, takeover.Add(grace), retention()); err != nil || f.rawCount(t) != 0 {
		t.Fatalf("after the grace: %v, raw = %d", err, f.rawCount(t))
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

// vanishingStore forgets the day just before completion, as a deleted
// account's cascade would.
type vanishingStore struct {
	state.AnalyticsArchiveStore
}

func (v vanishingStore) CompleteAnalyticsArchiveDay(ctx context.Context, c state.AnalyticsArchiveCompletion) (bool, error) {
	if err := v.ForgetAnalyticsArchiveDay(ctx, c.EnvironmentID, c.Day); err != nil {
		return false, err
	}
	return v.AnalyticsArchiveStore.CompleteAnalyticsArchiveDay(ctx, c)
}

// Parts uploaded for a day whose row vanished under the archiver are
// deleted, so nothing is left for erasure to miss (DPA §11).
func TestArchiveDeletesPartsWhenTheDayVanishes(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	f.oldDay(t, 1)
	a := f.archiver()
	a.Store = vanishingStore{f.store}
	if err := a.Run(f.ctx, f.now, retention()); err != nil {
		t.Fatal(err)
	}
	if len(f.objects.objects) != 0 || f.rawCount(t) != 1 {
		t.Fatalf("objects = %v, raw = %d; want parts deleted and raw events kept", f.objects.objects, f.rawCount(t))
	}
}

// A failed day waits RetryAfter before it is tried again.
func TestArchiveBacksOffAFailedDay(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	f.oldDay(t, 1)
	a := f.archiver()
	a.State = &analyticsarchive.RunState{}
	f.objects.failPut = true
	if err := a.Run(f.ctx, f.now, retention()); err != nil || len(a.State.Failed) != 1 {
		t.Fatalf("failed pass = %v, failed = %v", err, a.State.Failed)
	}
	f.objects.failPut = false
	if err := a.Run(f.ctx, f.now.Add(time.Minute), retention()); err != nil || len(f.objects.objects) != 0 {
		t.Fatalf("pass inside the backoff = %v, %d objects; want skipped", err, len(f.objects.objects))
	}
	// The scan moved past the skipped day; it comes back once the scan
	// wraps, after the backoff and the failed attempt's claim went stale.
	later := f.now.Add(analyticsarchive.ClaimStale + time.Minute)
	for range 3 {
		if err := a.Run(f.ctx, later, retention()); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.objects.objects) != 1 || len(a.State.Failed) != 0 {
		t.Fatalf("after the backoff: %d objects, failed = %v", len(f.objects.objects), a.State.Failed)
	}
}

func (f fixture) download(t *testing.T, x analyticsarchive.Export, q state.AnalyticsExportQuery, cur analyticsarchive.Cursor, now time.Time) ([]int64, analyticsarchive.Cursor, bool) {
	t.Helper()
	rows, next, err := x.Page(f.ctx, q, cur, now)
	if err != nil {
		t.Fatal(err)
	}
	var values []int64
	for _, r := range rows {
		values = append(values, r.Value)
	}
	if next == "" {
		return values, analyticsarchive.Cursor{}, false
	}
	c, ok := analyticsarchive.ParseCursor(next)
	if !ok {
		t.Fatalf("cursor %q does not parse", next)
	}
	return values, c, true
}

func sameValues(t *testing.T, got []int64, want ...int64) {
	t.Helper()
	seen := map[int64]int{}
	for _, v := range got {
		seen[v]++
	}
	if len(got) != len(want) {
		t.Fatalf("values = %v; want each of %v once", got, want)
	}
	for _, v := range want {
		if seen[v] != 1 {
			t.Fatalf("values = %v; want each of %v once", got, want)
		}
	}
}

// ADR 20261208165344 §5: the download reads days archived before it began
// from the archive and everything else from Postgres, each event once:
// an old day that failed to archive, and a day archived mid-download.
func TestExportPagesArchiveThenPostgres(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	hot := api.AnalyticsHotStart(f.now)
	f.track(t, state.FlagConversionEvent{CustomerID: f.customer, Name: "signup", At: hot.AddDate(0, 0, -3).Add(time.Hour), Value: 7})
	f.objects.failPut = true
	if err := f.archiver().Run(f.ctx, f.now, retention()); err != nil {
		t.Fatal(err)
	}
	f.objects.failPut = false
	f.oldDay(t, 3) // values 1, 2, 3 on the day before the hot window
	f.track(t, state.FlagConversionEvent{CustomerID: f.customer, Name: "signup", At: f.now.Add(-time.Hour), Value: 100})
	if err := f.archiver().Run(f.ctx, f.now, retention()); err != nil || len(f.objects.objects) != 1 {
		t.Fatalf("archive = %v, %d objects", err, len(f.objects.objects))
	}
	x := analyticsarchive.Export{Archive: f.store, Events: f.store, Reader: f.reader()}
	q := state.AnalyticsExportQuery{EnvironmentID: f.scope.EnvironmentID, From: hot.AddDate(0, 0, -10), Until: f.now, Limit: 2}
	var all []int64
	cur, more := analyticsarchive.Cursor{}, true
	for i := 0; more && i < 10; i++ {
		var values []int64
		values, cur, more = f.download(t, x, q, cur, f.now.Add(time.Second))
		all = append(all, values...)
	}
	sameValues(t, all, 1, 2, 3, 7, 100)

	x.Reader.Objects = nil
	if _, _, err := x.Page(f.ctx, q, analyticsarchive.Cursor{}, f.now.Add(time.Second)); !errors.Is(err, analyticsarchive.ErrUnavailable) {
		t.Fatalf("without a bucket = %v; want ErrUnavailable", err)
	}
	if _, _, err := x.Page(f.ctx, q, analyticsarchive.Cursor{Hot: true, Start: f.now.Add(-api.AnalyticsArchiveDeleteGrace)}, f.now); !errors.Is(err, analyticsarchive.ErrCursorExpired) {
		t.Fatalf("an old cursor = %v; want ErrCursorExpired", err)
	}
	for _, bad := range []string{"a-bad", "a2026-01-01:0:1", "h1", "-1", "x"} {
		if _, ok := analyticsarchive.ParseCursor(bad); ok {
			t.Fatalf("cursor %q parsed", bad)
		}
	}
	// A download begun before the cold tier carries on from Postgres.
	if c, ok := analyticsarchive.ParseCursor("17"); !ok || !c.Hot || c.AfterID != 17 || !c.Start.IsZero() {
		t.Fatalf("legacy cursor = %+v, %v; want a hot cursor after 17", c, ok)
	}
}

func TestExportKeepsADayArchivedMidDownload(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	f.oldDay(t, 3)
	x := analyticsarchive.Export{Archive: f.store, Events: f.store, Reader: f.reader()}
	q := state.AnalyticsExportQuery{EnvironmentID: f.scope.EnvironmentID, From: api.AnalyticsHotStart(f.now).AddDate(0, 0, -5), Until: f.now, Limit: 1}
	first, cur, more := f.download(t, x, q, analyticsarchive.Cursor{}, f.now)
	if !more || !cur.Hot {
		t.Fatalf("first page cursor = %+v, %v", cur, more)
	}
	if err := f.archiver().Run(f.ctx, f.now.Add(time.Minute), retention()); err != nil || len(f.objects.objects) != 1 {
		t.Fatalf("archive mid-download = %v, %d objects", err, len(f.objects.objects))
	}
	all := first
	for i := 0; more && i < 10; i++ {
		var values []int64
		values, cur, more = f.download(t, x, q, cur, f.now.Add(2*time.Minute))
		all = append(all, values...)
	}
	sameValues(t, all, 1, 2, 3)
}
