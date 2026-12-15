package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillScheduleReservations(t *testing.T) {
	store, pool, ctx, account := postgresStoreFixture(t)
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
	provider.queryErr = ErrUnavailable
	if err := service.sweepRestoreDrills(ctx, 4); err != nil {
		t.Fatal(err)
	}
	pending, err := service.GetRestoreDrill(ctx, account, source.ID, scheduled.LastRunID)
	if err != nil || pending.Status != "running" || pending.Step != "check" || pending.CheckedAt != nil || provider.deleteCalls != 0 {
		t.Fatalf("temporary SQL outage ended the scheduled drill: %+v (%v)", pending, err)
	}
	var delayed bool
	if err := pool.QueryRow(ctx, `UPDATE managed_postgres_restore_drills SET retry_at=statement_timestamp()
		WHERE source_database_id=$1 AND run_id=$2 AND retry_at > statement_timestamp()
		RETURNING true`, source.ID, scheduled.LastRunID).Scan(&delayed); err != nil || !delayed {
		t.Fatalf("the worker did not defer the same run: %t (%v)", delayed, err)
	}
	provider.queryErr = nil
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

	clock = *revision.NextDueAt
	due, err := store.dueRestoreDrillSchedules(ctx, clock, 4)
	if err != nil || len(due) != 1 {
		t.Fatalf("expected a due schedule before deletion: %+v %v", due, err)
	}
	deleting, err := store.ClaimDelete(ctx, account, source.ID, "delete-source", clock, clock.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.setRestoreDrillSchedule(ctx, due[0]); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a schedule write admitted before deletion reported success after deletion began: %v", err)
	}
	clock = clock.Add(time.Second)
	if deleted, err := store.FinishDelete(ctx, source.ID, deleting.LeaseToken, clock); err != nil || deleted.State != StateDeleted {
		t.Fatalf("finish source deletion: %+v %v", deleted, err)
	}
	if err := service.enqueueScheduledRestoreDrill(ctx, store, due[0]); err != nil {
		t.Fatal(err)
	}
	if after, err := store.dueRestoreDrillSchedules(ctx, clock.Add(24*time.Hour), 4); err != nil || len(after) != 0 {
		t.Fatalf("a deleted source still has due work: %+v %v", after, err)
	}
	var retained bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM managed_postgres_restore_drill_schedules WHERE source_database_id=$1)", source.ID).Scan(&retained); err != nil || retained {
		t.Fatalf("deleted source retained its schedule: %v (err=%v)", retained, err)
	}
	if after := status(); after.Enabled || after.LastSuccess == nil || after.LastSuccess.RunID != scheduled.LastRunID {
		t.Fatalf("deletion should retire the schedule and retain the previous drill evidence: %+v", after)
	}
}
