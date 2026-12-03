package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Production 2026-12-03: a database reserved at 14:59:52 got its Neon project
// after 15:00, and Neon reports nothing for the 14:00 hour. Its first window
// settles at zero once the provider has published that hour for another
// database on the backend; an unpublished hour, or a later window, waits.
func TestUnreportedFirstWindowSettlesOnlyOncePublished(t *testing.T) {
	created := time.Date(2026, 12, 3, 14, 59, 52, 0, time.UTC)
	first := created.Truncate(time.Hour)
	now := time.Date(2026, 12, 3, 16, 5, 0, 0, time.UTC)
	for _, kind := range []string{"memory", "postgres"} {
		for _, test := range []struct {
			name string
			// answer is the provider's error for a resource's window; nil
			// reports 60 compute seconds.
			answer  func(fresh bool, window UsageWindow) error
			settles bool
		}{
			{
				name: "another database reported the hour",
				answer: func(fresh bool, window UsageWindow) error {
					return unreportedIf(fresh && window.From.Equal(first))
				},
				settles: true,
			},
			{
				name:   "provider published nothing for the hour",
				answer: func(_ bool, window UsageWindow) error { return unreportedIf(window.From.Equal(first)) },
			},
			{
				name: "a later window unreported",
				answer: func(fresh bool, window UsageWindow) error {
					return unreportedIf(fresh && window.From.Equal(first.Add(time.Hour)))
				},
			},
		} {
			t.Run(kind+"/"+test.name, func(t *testing.T) {
				ctx := context.Background()
				store, registry, provider, other := retirementFixture(t, kind, first.Add(-3*time.Hour))
				input := postgresTestDatabase(other.AccountID, "fresh", created)
				input.BackendID, input.BackendFingerprint = other.BackendID, other.BackendFingerprint
				fresh := retirementReadyDatabase(t, store, input)
				provider.usageErrorFor = func(resource string, window UsageWindow) error {
					return test.answer(resource == fresh.ProviderResourceID, window)
				}
				collector, err := NewUsageCollector(registry, store, UsageCollectorOptions{Now: func() time.Time { return now }})
				if err != nil {
					t.Fatal(err)
				}
				summary, err := collector.Collect(ctx)
				progress, progressErr := store.UsageProgress(ctx, fresh.AccountID, fresh.ID, time.Hour)
				if progressErr != nil {
					t.Fatal(progressErr)
				}
				if !test.settles {
					if !errors.Is(err, ErrUnavailable) || summary.Deferred == 0 || summary.SettledUnreported != 0 {
						t.Fatalf("summary = %+v, err %v; want the new database deferred", summary, err)
					}
					if progress.CollectedUntil.Equal(now.Truncate(time.Hour)) {
						t.Fatalf("coverage reached %s; an unreported window was recorded", progress.CollectedUntil)
					}
					return
				}
				if err != nil || summary.Deferred != 0 || summary.SettledUnreported != 1 {
					t.Fatalf("summary = %+v, err %v; want the first window settled", summary, err)
				}
				if !progress.CollectedUntil.Equal(now.Truncate(time.Hour)) {
					t.Fatalf("coverage until %s, want %s", progress.CollectedUntil, now.Truncate(time.Hour))
				}
				snapshot, err := store.UsageSnapshot(ctx, fresh.AccountID, now)
				if err != nil {
					t.Fatal(err)
				}
				if snapshot.Stale(registry.UsagePolicy(), now) {
					t.Fatal("the account stays stale after the new database's first window settled")
				}
			})
		}
	}
}
