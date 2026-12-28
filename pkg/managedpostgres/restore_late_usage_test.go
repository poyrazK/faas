// adr: 20261222122624 — late usage readings do not refuse a customer's restore.
package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"
)

type snapshotUsageStore struct {
	UsageStore
	snapshot UsageSnapshot
}

func (s snapshotUsageStore) UsageSnapshot(context.Context, string, time.Time) (UsageSnapshot, error) {
	return s.snapshot, nil
}

func TestRestoreAdmissionPassesOnlyLateUsage(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 17, 0, 0, time.UTC)
	hour := now.Truncate(time.Hour)
	policy := enabledUsagePolicy() // cost ceiling 100
	backlog := UsageProgress{Window: time.Hour, ObservedAt: now, CollectedUntil: hour.Add(-2 * time.Hour)}
	purged := UsageProgress{CreatedAt: hour.Add(-6 * time.Hour), Terminal: true, EndedAt: hour.Add(-5 * time.Hour)}
	justPurged := UsageProgress{CreatedAt: hour, Terminal: true, EndedAt: now}
	corrected := UsageProgress{Window: time.Hour, ObservedAt: now, Terminal: true, EndedAt: hour.Add(-6 * time.Hour), CollectedUntil: hour.Add(-6 * time.Hour)}
	for _, tc := range []struct {
		name            string
		snapshot        UsageSnapshot
		create, restore error
	}{
		{"fresh", UsageSnapshot{Databases: []UsageProgress{{Window: time.Hour, ObservedAt: now, CollectedUntil: hour}}}, nil, nil},
		{"missing hours", UsageSnapshot{Databases: []UsageProgress{backlog}}, ErrUsageStale, nil},
		{"observation stale", UsageSnapshot{Databases: []UsageProgress{{Window: time.Hour, ObservedAt: now.Add(-7 * time.Hour), CollectedUntil: hour}}}, ErrUsageStale, nil},
		{"never collected", UsageSnapshot{Databases: []UsageProgress{{CreatedAt: hour.Add(-5 * time.Hour)}}}, ErrUsageStale, nil},
		{"latest hour pending near a ceiling", UsageSnapshot{CostMillicents: 95, Databases: []UsageProgress{{Window: time.Hour, ObservedAt: now, CollectedUntil: hour.Add(-time.Hour)}}}, ErrUsageStale, nil},
		{"deleted database's correction overdue", UsageSnapshot{Databases: []UsageProgress{corrected}}, ErrUsageStale, nil},
		{"late and over a ceiling", UsageSnapshot{CostMillicents: 100, Databases: []UsageProgress{backlog}}, ErrUsageStale, ErrUsageLimitReached},
		{"identity unknown", UsageSnapshot{Databases: []UsageProgress{backlog, {Unresolved: true}}}, ErrUsageStale, ErrUsageStale},
		{"window mismatch", UsageSnapshot{Databases: []UsageProgress{{Window: 24 * time.Hour, ObservedAt: now}}}, ErrUsageStale, ErrUsageStale},
		{"shutdown unconfirmed", UsageSnapshot{Databases: []UsageProgress{{Window: time.Hour, ObservedAt: now, Terminal: true}}}, ErrUsageStale, ErrUsageStale},
		{"deleted databases owing readings under the cap", UsageSnapshot{Databases: []UsageProgress{backlog, purged, purged}}, ErrUsageStale, nil},
		{"deleted databases owing readings at the cap", UsageSnapshot{Databases: []UsageProgress{backlog, purged, purged, purged}}, ErrUsageStale, ErrUsageStale},
		{"just deleted databases count too", UsageSnapshot{Databases: []UsageProgress{backlog, purged, purged, justPurged}}, ErrUsageStale, ErrUsageStale},
		{"overdue corrections do not count", UsageSnapshot{Databases: []UsageProgress{backlog, corrected, corrected, corrected}}, ErrUsageStale, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := snapshotUsageStore{snapshot: tc.snapshot}
			if err := policy.AdmitWithCeilings(t.Context(), store, "account-a", now, UsageCeilings{}); !errors.Is(err, tc.create) {
				t.Errorf("create = %v, want %v", err, tc.create)
			}
			if err := policy.AdmitRestoreWithCeilings(t.Context(), store, "account-a", now, UsageCeilings{}); !errors.Is(err, tc.restore) {
				t.Errorf("restore = %v, want %v", err, tc.restore)
			}
		})
	}
}

// Only a restore the customer asked for, alone or as a switch's copy, uses
// the restore admission.
func TestRestoreAdmissionScope(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*RestoreDatabaseRequest, Database)
		want error
	}{
		{"restore", func(*RestoreDatabaseRequest, Database) {}, nil},
		{"switch copy", func(r *RestoreDatabaseRequest, _ Database) { r.WithinLimit = true }, nil},
		{"branch", func(r *RestoreDatabaseRequest, _ Database) { r.TTL = time.Hour }, ErrUsageStale},
		{"environment copy", func(r *RestoreDatabaseRequest, source Database) {
			r.SourceDefinition = &RestoreSourceDefinition{Spec: source.Spec, BackendID: source.BackendID,
				BackendFingerprint: source.BackendFingerprint, ProviderResourceID: source.ProviderResourceID, DataResourceID: source.DataResourceID}
		}, ErrUsageStale},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady}
			now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
			service, err := NewService(testRegistry(t, provider, nil), NewMemoryStore(), ServiceOptions{
				ProvisioningEnabled: func() bool { return true },
				Now:                 func() time.Time { return now },
				AdmitRestore:        func(context.Context, string) error { return nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			source, err := service.Create(t.Context(), CreateRequest{AccountID: "account-a", Name: "orders", Spec: testSpec()})
			if err != nil {
				t.Fatal(err)
			}
			now = now.Add(time.Hour)
			service.admit = func(context.Context, string) error { return ErrUsageStale }
			request := RestoreDatabaseRequest{AccountID: "account-a", SourceDatabaseID: source.ID, Name: "orders-copy", PointInTime: now.Add(-time.Minute)}
			tc.edit(&request, source)
			if _, err := service.Restore(t.Context(), request); !errors.Is(err, tc.want) {
				t.Fatalf("restore = %v, want %v", err, tc.want)
			}
		})
	}
}
