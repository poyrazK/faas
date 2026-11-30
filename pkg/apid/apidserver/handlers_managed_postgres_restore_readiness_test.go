package apidserver_test

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

type restoreRetentionAPIProvider struct {
	branchAPIProvider
	seconds int64
	err     error
	reads   int
	oldest  time.Time
}

func (*restoreRetentionAPIProvider) Capabilities() managedpostgres.Capabilities {
	caps := branchAPIProvider{}.Capabilities()
	caps.MaxRestoreWindowSeconds = int64(7 * 24 * time.Hour / time.Second)
	return caps
}

func (p *restoreRetentionAPIProvider) ObserveHistoryRetention(ctx context.Context, resource string) (managedpostgres.HistoryRetentionObservation, error) {
	p.reads++
	if _, hasDeadline := ctx.Deadline(); resource != "PRIVATE_PROJECT" || !hasDeadline {
		return managedpostgres.HistoryRetentionObservation{}, fmt.Errorf("unexpected retention observation")
	}
	return managedpostgres.HistoryRetentionObservation{Scope: "PRIVATE_RETENTION_SCOPE", Seconds: p.seconds, OldestRecoverableAt: p.oldest}, p.err
}

func (*restoreRetentionAPIProvider) SetHistoryRetention(context.Context, string, int64) error {
	panic("restore readiness tried to write retention")
}

func TestManagedPostgresRestoreReadinessUsesProviderMetadata(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	provider := &restoreRetentionAPIProvider{}
	registry, err := managedpostgres.NewRegistry(managedpostgres.Config{
		DefaultRegion: "us-east-1", MaxDatabasesPerAccount: 3,
		Defaults: map[string]string{"us-east-1": "fixture"},
		Backends: []managedpostgres.BackendConfig{{ID: "fixture", Driver: "fixture", Region: "us-east-1", Namespace: "test"}},
	}, func(string) string { return "" }, map[string]managedpostgres.Factory{
		"fixture": func(managedpostgres.BackendConfig, func(string) string) (managedpostgres.Provider, error) {
			return provider, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	now := created
	store := managedpostgres.NewMemoryStore()
	service, err := managedpostgres.NewService(registry, store, managedpostgres.ServiceOptions{
		ProvisioningEnabled: func() bool { return true }, Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	const day = 24 * time.Hour
	const daySeconds = int64(day / time.Second)
	spec := graceTestSpec(managedpostgres.ClassDevelopment)
	spec.RestoreWindowSeconds = 7 * daySeconds
	database, err := service.Create(t.Context(), managedpostgres.CreateRequest{
		AccountID: (*e.Acct()).ID, Name: "orders", Spec: spec,
	})
	if err != nil || database.State != managedpostgres.StateReady {
		t.Fatalf("seed database: %s %v", database.State, err)
	}
	(*(*e.S()).ManagedPostgres()) = service
	endpoint := "/v1/postgres/databases/" + database.ID
	withoutEvidence := e.Do(t, http.MethodGet, endpoint, nil, nil)
	initial := decodeManagedPostgresDatabase(t, withoutEvidence.Body.Bytes()).LatestRestoreVerification
	if withoutEvidence.Code != http.StatusOK || initial == nil || initial.Status != "no_evidence" || initial.TargetDatabaseID != "" {
		t.Fatalf("database before restore verification: %d %s", withoutEvidence.Code, withoutEvidence.Body)
	}
	point := created.Add(time.Minute)
	target, _, err := store.Reserve(t.Context(), managedpostgres.Database{
		ID: uuid.NewString(), AccountID: database.AccountID, OrgID: database.OrgID, Name: "orders-restored", Spec: spec,
		BackendID: database.BackendID, BackendFingerprint: database.BackendFingerprint,
		RestoreSourceDatabaseID: database.ID, RestoreSourceResourceID: database.DataResourceID, RestorePointInTime: point,
		State: managedpostgres.StateProvisioning, DesiredGeneration: 1, CreatedAt: point, UpdatedAt: point,
	}, 3)
	if err != nil {
		t.Fatal(err)
	}
	at := point.Add(time.Second)
	target, err = store.Claim(t.Context(), target.AccountID, target.ID, "restore-worker", managedpostgres.StateProvisioning, at, at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	const targetResource = "PRIVATE_TARGET"
	if err := store.RecordProviderResource(t.Context(), target.ID, target.LeaseToken, targetResource, at); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordRestoreVerification(t.Context(), target, managedpostgres.RestoreVerification{
		ProviderResourceID: targetResource, SourceResourceID: database.DataResourceID, PointInTime: point, Evidence: "PRIVATE_VERIFICATION",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishProvision(t.Context(), target.ID, target.LeaseToken, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimDelete(t.Context(), target.AccountID, target.ID, "cleanup-worker", at.Add(2*time.Second), at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishDelete(t.Context(), target.ID, "cleanup-worker", at.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, status, code  string
		age                 time.Duration
		observed, effective int64
		oldest              time.Time
		readErr             error
	}{
		{"24 hour cap", "limited", "restore_history_limited", 8 * day, daySeconds, daySeconds, created, nil},
		{"other short window", "limited", "restore_history_shorter_than_configured", 8 * day, 2 * daySeconds, 2 * daySeconds, created, nil},
		{"creation clips bounds", "available", "restore_window_available", time.Hour, 7 * daySeconds, 7 * daySeconds, created.Add(-day), nil},
		{"configured window bounds longer history", "available", "restore_window_available", 10 * day, 9 * daySeconds, 7 * daySeconds, created, nil},
		{"raising retention does not recover dropped history", "limited", "restore_history_shorter_than_policy", 8 * day, 7 * daySeconds, 7 * daySeconds, created.Add(7 * day), nil},
		{"retention policy without a history boundary", "unknown", "restore_history_bounds_unverified", 8 * day, 7 * daySeconds, 7 * daySeconds, time.Time{}, nil},
		{"no provider history", "unavailable", "restore_history_disabled", 8 * day, 0, 0, time.Time{}, nil},
		{"failed observation", "unknown", "restore_window_unknown", 8 * day, 0, 0, time.Time{}, fmt.Errorf("PRIVATE_PROVIDER_ERROR")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now = created.Add(tc.age)
			provider.seconds, provider.oldest, provider.err = tc.observed, tc.oldest, tc.readErr
			before := provider.reads
			rec := e.Do(t, http.MethodGet, endpoint, nil, nil)
			if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || provider.reads != before+1 {
				t.Fatalf("readiness read: status=%d calls=%d body=%s", rec.Code, provider.reads-before, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "PRIVATE_") {
				t.Fatalf("provider metadata leaked: %s", rec.Body)
			}
			db := decodeManagedPostgresDatabase(t, rec.Body.Bytes())
			if v := db.LatestRestoreVerification; v == nil || v.Status != "verified" || v.Code != "restore_lineage_verified" ||
				v.TargetDatabaseID != target.ID || v.TargetState != "deleted" || v.PointInTime != point.Format(time.RFC3339Nano) || v.VerifiedAt == "" {
				t.Fatalf("unexpected restore lineage verification: %+v", v)
			}
			got := db.RestoreReadiness
			if got == nil || got.Status != tc.status || got.Code != tc.code || got.Detail == "" ||
				db.RestoreWindowSeconds != spec.RestoreWindowSeconds || got.ConfiguredWindowSeconds != spec.RestoreWindowSeconds {
				t.Fatalf("unexpected readiness: %+v", got)
			}
			if tc.readErr != nil {
				if got.Range != nil || got.EffectiveWindowSeconds != nil || got.ObservedAt != "" {
					t.Fatalf("reported observed bounds without evidence: %+v", got)
				}
				if db.RestoreRange == nil || db.RestoreRange.Earliest == "" || db.RestoreRange.Latest == "" {
					t.Fatalf("provider lookup erased the configured bounds: %+v", db)
				}
				return
			}
			if got.EffectiveWindowSeconds == nil || *got.EffectiveWindowSeconds != tc.effective ||
				got.ObservedAt != now.Format(time.RFC3339Nano) || !reflect.DeepEqual(got.Range, db.RestoreRange) {
				t.Fatalf("inconsistent restore bounds: readiness=%+v legacy_range=%+v", got, db.RestoreRange)
			}
			if tc.effective == 0 || tc.oldest.IsZero() {
				if got.Range != nil {
					t.Fatalf("reported bounds without confirmed history: %+v", got)
				}
				return
			}
			earliest := now.Add(-time.Duration(tc.effective) * time.Second)
			if earliest.Before(created) {
				earliest = created
			}
			if earliest.Before(tc.oldest) {
				earliest = tc.oldest
			}
			if got.Range == nil || got.Range.Earliest != earliest.Format(time.RFC3339Nano) || got.Range.Latest != now.Format(time.RFC3339Nano) {
				t.Fatalf("incorrect time bounds: %+v", got.Range)
			}
		})
	}
}
