package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillScheduleReservations(t *testing.T) {
	store, _, ctx, account := postgresStoreFixture(t)
	provider := &restoreDrillTestProvider{policyOnly: true, fakeProvider: fakeProvider{
		capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true,
	}}
	now := time.Now().UTC().Truncate(time.Microsecond)
	clock := now.Add(-2 * time.Hour)
	var admitErr error
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
		MaxBranchesPerAccount: func(context.Context, string) (int, error) { return 1, nil },
		AdmitScheduledRestoreDrill: func(_ context.Context, subject string, source Database) error {
			if subject != account || source.AccountID != account {
				t.Errorf("incorrect scheduled owner %s for %s", subject, source.AccountID)
				return ErrNotFound
			}
			return admitErr
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.Create(ctx, CreateRequest{AccountID: account, Name: "scheduled-drill", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	status := func() api.ManagedPostgresRestoreDrillSchedule {
		t.Helper()
		value, err := service.GetRestoreDrillSchedule(ctx, account, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	set := func() api.ManagedPostgresRestoreDrillSchedule {
		t.Helper()
		value, err := service.SetRestoreDrillSchedule(ctx, account, source.ID, api.SetManagedPostgresRestoreDrillScheduleRequest{
			EverySeconds: 3600, ExpectTable: "public.orders",
		})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	if initial := status(); initial.Enabled || initial.Status != "disabled" {
		t.Fatalf("initial schedule: %+v", initial)
	}
	first := set()
	firstDue := clock.Add(time.Hour)
	if !first.Enabled || first.NextDueAt == nil || !first.NextDueAt.Equal(firstDue) {
		t.Fatalf("wrong first slot: %+v", first)
	}
	clock = firstDue.Add(-time.Minute)
	if retry := set(); !retry.NextDueAt.Equal(firstDue) {
		t.Fatalf("identical write changed the next slot: %+v", retry)
	}
	if err := service.sweepRestoreDrillSchedules(ctx, 4); err != nil || status().LastRunID != "" {
		t.Fatalf("enqueued before the due time: %v", err)
	}
	clock = firstDue
	admitErr = ErrNotInPlan
	if err := service.sweepRestoreDrillSchedules(ctx, 4); err != nil {
		t.Fatal(err)
	}
	blocked := status()
	if blocked.Code != "restore_drill_plan_limit" || blocked.RetryAt == nil ||
		!blocked.RetryAt.Equal(firstDue.Add(restoreDrillScheduleRetry)) || blocked.LastRunID != "" {
		t.Fatalf("schedule ignored changed entitlements: %+v", blocked)
	}
	admitErr = nil
	clock = now.Add(time.Minute)
	candidates, err := store.dueRestoreDrillSchedules(ctx, clock, 4)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("due candidates: %+v %v", candidates, err)
	}

	// Each replica sees the same due slot. Only one can save it and reserve work.
	errorsByReplica := make(chan error, 4)
	for range cap(errorsByReplica) {
		go func() { errorsByReplica <- service.enqueueScheduledRestoreDrill(ctx, store, candidates[0]) }()
	}
	for range cap(errorsByReplica) {
		if err := <-errorsByReplica; err != nil {
			t.Fatal(err)
		}
	}
	scheduled := status()
	if scheduled.Status != "scheduled" || scheduled.LastRunID == "" || !scheduled.NextDueAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("successful reservation did not skip missed slots: %+v", scheduled)
	}
	history, err := service.ListRestoreDrills(ctx, account, source.ID, 0, "")
	if err != nil || len(history.Items) != 1 || history.Items[0].RunID != scheduled.LastRunID ||
		history.Items[0].ExpectTable != "public.orders" || history.Items[0].Step != "restore" {
		t.Fatalf("reservation history: %+v %v", history, err)
	}
	disabled, err := service.DisableRestoreDrillSchedule(ctx, account, source.ID)
	if err != nil || disabled.Enabled {
		t.Fatalf("disable: %+v %v", disabled, err)
	}
	revision := set()
	if err := service.enqueueScheduledRestoreDrill(ctx, store, candidates[0]); err != nil {
		t.Fatal(err)
	}
	if still := status(); still.LastRunID != "" || !still.NextDueAt.Equal(*revision.NextDueAt) {
		t.Fatalf("stale worker changed replacement schedule: %+v", still)
	}
	if err := service.sweepRestoreDrills(ctx, 4); err != nil {
		t.Fatal(err)
	}
	passing := status()
	if passing.LastSuccess == nil || passing.LastSuccess.RunID != scheduled.LastRunID ||
		passing.LastSuccess.Step != "complete" || passing.LastSuccess.CleanedAt == nil {
		t.Fatalf("disabled work did not finish normally: %+v", passing)
	}
	if _, err := service.GetRestoreDrillSchedule(WithOwnership(ctx, source.ID, account), account, source.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("schedule escaped organization scope: %v", err)
	}
}
