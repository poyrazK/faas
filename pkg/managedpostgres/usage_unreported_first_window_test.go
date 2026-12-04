package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Production 2026-12-03: an e2e database was created at 14:59:52, eight
// seconds before its first window closed, and Neon reported no frame for that
// hour. Only a deleted database's final window settled at zero, so the first
// window waited for a report that never came: every sweep from 15:04 deferred
// it and, once the database was deleted at 15:52, admission refused the
// account's new databases as stale. A first window now settles like a final
// one, at zero once another database on the backend has reported the hour or,
// with none there, past the correction horizon, but only for a database
// created in the window's last unreportedFirstWindowTail. A database created
// earlier, and windows in between, still wait for a report.
func TestUnreportedFirstWindowSettlesOnlyOncePublished(t *testing.T) {
	first := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	for _, kind := range []string{"memory", "postgres"} {
		for _, test := range []struct {
			name string
			now  time.Time
			// created is when the new database was created; zero means
			// 14:59:52, as in production.
			created time.Time
			// lone leaves out the live database beside it on the backend.
			lone bool
			// deleteAt, when set, deletes the new database (production: 15:52).
			deleteAt time.Time
			// answer is the provider's error for a window; nil reports 60
			// compute seconds. fresh marks the database created at 14:59:52.
			answer  func(fresh bool, window UsageWindow) error
			settles bool
			// until is the new database's coverage once the sweep ends.
			until time.Time
			// compute is the account's total once the sweep ends.
			compute int64
		}{
			{
				name: "another database reported the hour", now: first.Add(65 * time.Minute),
				answer: func(fresh bool, window UsageWindow) error {
					return unreportedIf(fresh && window.From.Equal(first))
				},
				settles: true, until: first.Add(time.Hour), compute: 2 * 60,
			},
			{
				name: "deleted in the next hour", now: first.Add(2*time.Hour + 5*time.Minute), deleteAt: first.Add(time.Hour + 52*time.Minute),
				answer: func(fresh bool, window UsageWindow) error {
					return unreportedIf(fresh && window.From.Equal(first))
				},
				settles: true, until: first.Add(2 * time.Hour), compute: 3*60 + 60,
			},
			{
				name: "provider published nothing for the hour", now: first.Add(65 * time.Minute),
				answer: func(_ bool, window UsageWindow) error { return unreportedIf(window.From.Equal(first)) },
			},
			{
				// A slow report of a first hour the database spent most of
				// is never zero-filled.
				name: "created earlier in the hour", now: first.Add(65 * time.Minute), created: first.Add(30 * time.Minute),
				answer: func(fresh bool, window UsageWindow) error {
					return unreportedIf(fresh && window.From.Equal(first))
				},
			},
			{
				name: "no other database, inside the correction horizon", now: first.Add(65 * time.Minute), lone: true,
				answer: func(fresh bool, window UsageWindow) error {
					return unreportedIf(fresh && window.From.Equal(first))
				},
			},
			{
				// The 15:00 to 18:00 windows follow in the same sweep.
				name: "no other database, past the correction horizon", now: first.Add(4*time.Hour + 5*time.Minute), lone: true,
				answer: func(fresh bool, window UsageWindow) error {
					return unreportedIf(fresh && window.From.Equal(first))
				},
				settles: true, until: first.Add(4 * time.Hour), compute: 3 * 60,
			},
			{
				name: "a later window unreported", now: first.Add(2*time.Hour + 5*time.Minute),
				answer: func(fresh bool, window UsageWindow) error {
					return unreportedIf(fresh && window.From.Equal(first.Add(time.Hour)))
				},
				until: first.Add(time.Hour),
			},
		} {
			t.Run(kind+"/"+test.name, func(t *testing.T) {
				ctx := context.Background()
				created := test.created
				if created.IsZero() {
					created = first.Add(59*time.Minute + 52*time.Second)
				}
				// Alone, the fixture's database is the new one; otherwise it
				// is a live database on the same backend, reporting every hour
				// since 13:00.
				fixtureCreated := first.Add(-time.Hour)
				if test.lone {
					fixtureCreated = created
				}
				store, registry, provider, fresh := retirementFixture(t, kind, fixtureCreated)
				if !test.lone {
					live := fresh
					input := postgresTestDatabase(live.AccountID, "fresh", created)
					input.BackendID, input.BackendFingerprint = live.BackendID, live.BackendFingerprint
					fresh = retirementReadyDatabase(t, store, input)
				}
				if !test.deleteAt.IsZero() {
					fresh = retirementDelete(t, store, fresh, test.deleteAt, true)
				}
				provider.usageErrorFor = func(resource string, window UsageWindow) error {
					return test.answer(resource == fresh.ProviderResourceID, window)
				}
				collector, err := NewUsageCollector(registry, store, UsageCollectorOptions{Now: func() time.Time { return test.now }})
				if err != nil {
					t.Fatal(err)
				}
				summary, err := collector.Collect(ctx)
				progress, progressErr := store.UsageProgress(ctx, fresh.AccountID, fresh.ID, time.Hour)
				if progressErr != nil {
					t.Fatal(progressErr)
				}
				if !progress.CollectedUntil.Equal(test.until) {
					t.Fatalf("coverage until %s, want %s", progress.CollectedUntil, test.until)
				}
				if !test.settles {
					if !errors.Is(err, ErrUnavailable) || summary.Deferred == 0 || summary.SettledUnreported != 0 {
						t.Fatalf("summary = %+v, err %v; want the new database deferred", summary, err)
					}
					return
				}
				if err != nil || summary.Deferred != 0 || summary.SettledUnreported != 1 {
					t.Fatalf("summary = %+v, err %v; want the first window settled", summary, err)
				}
				snapshot, err := store.UsageSnapshot(ctx, fresh.AccountID, test.now)
				if err != nil {
					t.Fatal(err)
				}
				if snapshot.ComputeUnitSeconds != test.compute {
					t.Fatalf("account compute = %d, want %d with the first window at zero", snapshot.ComputeUnitSeconds, test.compute)
				}
				if snapshot.Stale(registry.UsagePolicy(), test.now) {
					t.Fatal("the account stays stale after the new database's first window settled")
				}
			})
		}
	}
}
