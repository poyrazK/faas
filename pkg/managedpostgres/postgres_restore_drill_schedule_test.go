package managedpostgres

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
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
	if err := store.setRestoreDrillSchedule(ctx, due[0], false); !errors.Is(err, ErrNotReady) {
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

func TestPostgresScheduledRestoreDrillRequiresCurrentRowEvidence(t *testing.T) {
	store, pool, ctx, account := postgresStoreFixture(t)
	const earlier, later, unexpected = "private-earlier", "private-later", "private-unexpected"
	provider := &restoreDrillTestProvider{fakeProvider: fakeProvider{
		capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true,
	}, rowExists: map[string]bool{earlier: true, unexpected: true}}
	clock := time.Now().UTC().Truncate(time.Microsecond).Add(-3 * time.Hour)
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
		MaxBranchesPerAccount:      func(context.Context, string) (int, error) { return 1, nil },
		AdmitScheduledRestoreDrill: func(context.Context, string, Database) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.Create(ctx, CreateRequest{AccountID: account, Name: "scheduled-markers", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	request := api.SetManagedPostgresRestoreDrillScheduleRequest{EverySeconds: 3600,
		Checks: []api.ManagedPostgresRestoreDrillRowCheck{
			{Name: "earlier", Kind: api.RestoreDrillRowExists, Table: "public.orders", KeyColumn: "id", KeyValue: earlier},
			{Name: "later", Kind: api.RestoreDrillRowAbsent, Table: "public.orders", KeyColumn: "id", KeyValue: later},
		},
	}
	setSchedule := func() api.ManagedPostgresRestoreDrillSchedule {
		t.Helper()
		schedule, err := service.SetRestoreDrillSchedule(ctx, account, source.ID, request)
		if err != nil || schedule.ScheduleRevision == "" || len(schedule.CheckNames) != 2 || schedule.NextDueAt == nil {
			t.Fatalf("schedule: %+v %v", schedule, err)
		}
		return schedule
	}
	gate := func(status, revision string) api.ManagedPostgresRestoreDrillCheck {
		t.Helper()
		check, err := service.CheckScheduledRestoreDrill(ctx, account, source.ID, 48*time.Hour)
		if err != nil || !check.RequireScheduledChecks || check.Status != status ||
			check.Passed != (status == "passed") || check.ScheduleRevision != revision {
			t.Fatalf("strict gate should be %s on %s: %+v %v", status, revision, check, err)
		}
		return check
	}
	sweep := func() {
		t.Helper()
		if err := service.sweepRestoreDrills(ctx, 8); err != nil {
			t.Fatal(err)
		}
	}
	startSlot := func() {
		t.Helper()
		if err := service.sweepRestoreDrillSchedules(ctx, 4); err != nil {
			t.Fatal(err)
		}
	}
	getSchedule := func() api.ManagedPostgresRestoreDrillSchedule {
		t.Helper()
		schedule, err := service.GetRestoreDrillSchedule(ctx, account, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return schedule
	}

	gate("missing", "")
	first := setSchedule()
	if retry := setSchedule(); retry.ScheduleRevision != first.ScheduleRevision || !retry.NextDueAt.Equal(*first.NextDueAt) {
		t.Fatal("identical request changed the schedule revision or slot")
	}
	clock = *first.NextDueAt
	startSlot()
	gate("pending", first.ScheduleRevision)
	sweep()
	passed := gate("passed", first.ScheduleRevision)
	if passed.LatestAttempt == nil || passed.LatestAttempt.Step != "complete" || passed.LatestAttempt.CleanedAt == nil ||
		len(passed.LatestAttempt.CheckResults) != 2 || passed.LatestAttempt.CheckResults[1].Status != "passed" {
		t.Fatalf("scheduled proof did not survive cleanup: %+v", passed.LatestAttempt)
	}
	status := getSchedule()
	if status.LastScheduledAttempt == nil || status.LastScheduledAttempt.RunID != passed.LatestAttempt.RunID {
		t.Fatalf("schedule omitted its latest row verdicts: %+v", status)
	}
	for _, public := range []any{status, passed} {
		encoded, err := json.Marshal(public)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{earlier, later, unexpected, "key_value", "public.orders"} {
			if strings.Contains(string(encoded), value) {
				t.Fatal("scheduled evidence exposed a check definition")
			}
		}
	}

	// An older worker can advance the schedule after a binary rollback. Its
	// unchecked occurrence must supersede the older attempt in the strict gate.
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_restore_drill_schedules SET last_run_id=$1 WHERE source_database_id=$2`, uuid.NewString(), source.ID); err != nil {
		t.Fatalf("legacy worker could not advance the schedule: %v", err)
	}
	gate("unavailable", first.ScheduleRevision)

	// A checked occurrence reserved before rollback remains cleanable when
	// an old worker reports only a successful table check.
	clock = clock.Add(time.Minute)
	legacyReq := api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: uuid.NewString(), ScheduleRevision: first.ScheduleRevision}
	legacyRun, _, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, legacyReq)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_restore_drills
		SET status='passed', step='cleanup', checked_at=statement_timestamp()
		WHERE source_database_id=$1 AND run_id=$2`, source.ID, legacyRun.RunID); err != nil {
		t.Fatalf("legacy worker could not move checked drill to cleanup: %v", err)
	}
	legacyReceipt, err := store.getRestoreDrill(ctx, source, legacyRun.RunID)
	if err != nil || legacyReceipt.Status != "failed" || legacyReceipt.Step != "cleanup" || legacyReceipt.CheckedAt != nil ||
		len(legacyReceipt.CheckResults) != 2 || legacyReceipt.CheckResults[0].Status != "not_run" || legacyReceipt.CheckResults[1].Status != "not_run" {
		t.Fatalf("legacy worker produced an invalid checked receipt: %+v (%v)", legacyReceipt.ManagedPostgresRestoreDrillRun, err)
	}
	sweep()
	gate("failed", first.ScheduleRevision)

	request.Checks[1].KeyValue = unexpected
	edited := setSchedule()
	if edited.ScheduleRevision == first.ScheduleRevision || edited.LastRunID != "" || edited.LastScheduledAttempt != nil {
		t.Fatalf("edited check reused the old evidence slot: %+v", edited)
	}
	gate("missing", edited.ScheduleRevision)
	clock = clock.Add(time.Minute)
	manual := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: clock.Add(-time.Minute)}
	if _, _, err := service.StartRestoreDrill(ctx, account, source.ID, manual, nil); err != nil {
		t.Fatal(err)
	}
	sweep()
	generic, err := service.CheckRestoreDrill(ctx, account, source.ID, 48*time.Hour)
	if err != nil || !generic.Passed || generic.LatestAttempt == nil || generic.LatestAttempt.RunID != manual.RunID {
		t.Fatalf("generic gate should still recognize the manual drill: %+v %v", generic, err)
	}
	gate("missing", edited.ScheduleRevision)

	immediate := api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: uuid.NewString(), ScheduleRevision: edited.ScheduleRevision}
	stale := immediate
	stale.ScheduleRevision = first.ScheduleRevision
	if _, created, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, stale); created || !errors.Is(err, ErrRestoreDrillScheduleRevisionChanged) {
		t.Fatalf("a new request accepted the old revision: created=%t err=%v", created, err)
	}
	type attemptResult struct {
		run     api.ManagedPostgresRestoreDrillRun
		created bool
		err     error
	}
	results := make(chan attemptResult, 3)
	for range cap(results) {
		go func() {
			run, created, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, immediate)
			results <- attemptResult{run, created, err}
		}()
	}
	createdCount := 0
	for range cap(results) {
		result := <-results
		if result.err != nil || result.run.RunID != immediate.RunID(source.ID) || result.run.ScheduleRevision != edited.ScheduleRevision {
			t.Fatalf("scheduled run start or replay: %+v", result)
		}
		if result.created {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("same request created %d runs", createdCount)
	}
	if scheduled := getSchedule(); !scheduled.NextDueAt.Equal(*edited.NextDueAt) || scheduled.LastRunID != immediate.RunID(source.ID) {
		t.Fatalf("run-now moved the next slot or omitted the run: %+v", scheduled)
	}
	gate("pending", edited.ScheduleRevision)
	sweep()
	failure := gate("failed", edited.ScheduleRevision)
	if failure.LatestAttempt == nil || len(failure.LatestAttempt.CheckResults) != 2 ||
		failure.LatestAttempt.CheckResults[1].Code != "restore_drill_row_unexpected" || failure.LastSuccess != nil {
		t.Fatalf("gate used the old revision or hid the failed check: %+v", failure)
	}
	recurring, err := store.getRestoreDrillSchedule(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	retryAt := recurring.nextDue.Add(restoreDrillScheduleRetry)
	if err := store.deferRestoreDrillSchedule(ctx, recurring, retryAt, "restore_drill_branch_limit", "free_branch_slot"); err != nil {
		t.Fatal(err)
	}
	deferred, err := store.getRestoreDrillSchedule(ctx, source)
	if err != nil || deferred.code != "restore_drill_branch_limit" || !deferred.retryAt.Equal(retryAt) {
		t.Fatalf("schedule was not deferred: %+v %v", deferred, err)
	}

	delete(provider.rowExists, unexpected)
	again := immediate
	again.RequestID = uuid.NewString()
	successful, created, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, again)
	if err != nil || !created || successful.ScheduleRevision != edited.ScheduleRevision {
		t.Fatalf("updated scheduled run: %+v created=%t err=%v", successful, created, err)
	}
	// A scheduler that read the blocker before the manual reservation must not restore it.
	if err := store.deferRestoreDrillSchedule(ctx, deferred, retryAt.Add(time.Minute), "restore_drill_branch_limit", "free_branch_slot"); err != nil {
		t.Fatal(err)
	}
	sweep()
	gate("passed", edited.ScheduleRevision)
	if scheduled := getSchedule(); scheduled.Status != "scheduled" || scheduled.Code != "restore_drill_schedule_active" {
		t.Fatalf("successful manual run left the schedule blocked: %+v", scheduled)
	}
	if updated, err := store.getRestoreDrillSchedule(ctx, source); err != nil || !updated.retryAt.Equal(retryAt) {
		t.Fatalf("run-now changed the recurring retry deadline: %+v %v", updated, err)
	}
	if receipt, created, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, again); err != nil || created ||
		receipt.RunID != successful.RunID || receipt.Step != "complete" || receipt.CleanedAt == nil {
		t.Fatalf("completed scheduled replay: %+v created=%t err=%v", receipt, created, err)
	}
	if !getSchedule().NextDueAt.Equal(*edited.NextDueAt) {
		t.Fatal("run-now changed the recurring due time")
	}
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_databases SET data_resource_id='replacement-resource' WHERE id=$1`, source.ID); err != nil {
		t.Fatal(err)
	}
	gate("missing", edited.ScheduleRevision)

	if _, err := service.DisableRestoreDrillSchedule(ctx, account, source.ID); err != nil {
		t.Fatal(err)
	}
	if receipt, created, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, again); err != nil || created || receipt.RunID != successful.RunID {
		t.Fatalf("disabled schedule lost the admitted receipt: %+v created=%t err=%v", receipt, created, err)
	}
	if _, created, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: uuid.NewString()}); created || !errors.Is(err, ErrRestoreDrillScheduleDisabled) {
		t.Fatalf("disabled schedule admitted a new request: created=%t err=%v", created, err)
	}

	legacy, err := service.SetRestoreDrillSchedule(ctx, account, source.ID, api.SetManagedPostgresRestoreDrillScheduleRequest{
		EverySeconds: 3600, ExpectTable: "public.orders",
	})
	if err != nil || legacy.ScheduleRevision == "" {
		t.Fatalf("table-only schedule: %+v %v", legacy, err)
	}
	tableOnly, created, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, api.RunManagedPostgresRestoreDrillScheduleRequest{
		RequestID: uuid.NewString(), ScheduleRevision: legacy.ScheduleRevision,
	})
	if err != nil || !created || tableOnly.ExpectTable != "public.orders" || tableOnly.ScheduleRevision != legacy.ScheduleRevision {
		t.Fatalf("immediate table check: %+v created=%t err=%v", tableOnly, created, err)
	}
	sweep()
	gate("missing", "")
}

func TestPostgresRestoreDrillSchedulePartialUpdate(t *testing.T) {
	store, _, ctx, account := postgresStoreFixture(t)
	const marker = "do-not-export-marker"
	provider := &restoreDrillTestProvider{
		fakeProvider: fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true},
		rowExists:    map[string]bool{marker: true},
	}
	clock := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	var holdAdmission chan struct{}
	arrived := make(chan struct{}, 2)
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
		MaxBranchesPerAccount: func(context.Context, string) (int, error) { return 1, nil },
		AdmitScheduledRestoreDrill: func(ctx context.Context, _ string, _ Database) error {
			if holdAdmission != nil {
				arrived <- struct{}{}
				select {
				case <-holdAdmission:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.Create(ctx, CreateRequest{AccountID: account, Name: "schedule-edit", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	schedule, err := service.SetRestoreDrillSchedule(ctx, account, source.ID, api.SetManagedPostgresRestoreDrillScheduleRequest{
		EverySeconds: 3600, ExpectTable: "public.orders", CreateOnly: true,
		Checks: []api.ManagedPostgresRestoreDrillRowCheck{{Name: "marker", Kind: api.RestoreDrillRowExists,
			Table: "public.orders", KeyColumn: "id", KeyValue: marker}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetRestoreDrillSchedule(ctx, account, source.ID, api.SetManagedPostgresRestoreDrillScheduleRequest{
		EverySeconds: 7200, CreateOnly: true,
	}); !errors.Is(err, ErrRestoreDrillScheduleAlreadyConfigured) {
		t.Fatalf("create-only setup replaced the active schedule: %v", err)
	}
	retained, err := service.GetRestoreDrillSchedule(ctx, account, source.ID)
	if err != nil || retained.ScheduleRevision != schedule.ScheduleRevision || retained.EverySeconds != 3600 ||
		!slices.Equal(retained.CheckNames, []string{"marker"}) {
		t.Fatalf("a conflicting setup changed the active revision: %+v %v", retained, err)
	}
	strict := true
	if _, err := service.SetRecoveryAlertPolicy(ctx, account, source.ID, api.ManagedPostgresRecoveryAlertPolicy{
		MaxAgeSeconds: 86400, BlockedAfterSeconds: 1800, RequireScheduledChecks: &strict,
	}); err != nil {
		t.Fatal(err)
	}
	runAndCheck := func(revision string) string {
		t.Helper()
		run, created, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, api.RunManagedPostgresRestoreDrillScheduleRequest{
			RequestID: uuid.NewString(), ScheduleRevision: revision,
		})
		if err != nil || !created {
			t.Fatalf("run new revision: %+v %t %v", run, created, err)
		}
		if err := service.sweepRestoreDrills(ctx, 4); err != nil {
			t.Fatal(err)
		}
		brief, err := service.ReadRecoveryStatus(ctx, account, source.ID, time.Hour)
		if err != nil || brief.Database.Status != "passed" || brief.Database.ScheduledEvidence == nil ||
			brief.Database.ScheduledEvidence.ScheduleRevision != revision || brief.Database.ScheduledEvidence.LatestAttempt == nil ||
			brief.Database.ScheduledEvidence.LatestAttempt.RunID != run.RunID {
			t.Fatalf("revision failed to verify readiness: %+v %v", brief, err)
		}
		return run.RunID
	}
	run := runAndCheck(schedule.ScheduleRevision)
	legacy := api.SetManagedPostgresRestoreDrillScheduleRequest{EverySeconds: schedule.EverySeconds, ExpectTable: schedule.ExpectTable}
	same, err := service.SetRestoreDrillSchedule(ctx, account, source.ID, legacy)
	if err != nil || same.ScheduleRevision != schedule.ScheduleRevision || same.LastRunID != run ||
		!same.NextDueAt.Equal(*schedule.NextDueAt) || !slices.Equal(same.CheckNames, []string{"marker"}) {
		t.Fatalf("identical legacy PUT invalidated checked evidence: %+v %v", same, err)
	}
	legacy.EverySeconds = 7200
	updatedByLegacy, err := service.SetRestoreDrillSchedule(ctx, account, source.ID, legacy)
	if err != nil || updatedByLegacy.EverySeconds != legacy.EverySeconds ||
		updatedByLegacy.ScheduleRevision == schedule.ScheduleRevision || updatedByLegacy.LastRunID != "" ||
		!slices.Equal(updatedByLegacy.CheckNames, []string{"marker"}) {
		t.Fatalf("legacy cadence edit did not retain row checks and invalidate the old proof: %+v %v", updatedByLegacy, err)
	}
	schedule = updatedByLegacy
	run = runAndCheck(schedule.ScheduleRevision)

	every := 43200
	req := api.UpdateManagedPostgresRestoreDrillScheduleRequest{EverySeconds: &every}
	preview, err := service.PreviewRestoreDrillScheduleUpdate(ctx, account, source.ID, req)
	if err != nil || preview.ScheduleRevision != schedule.ScheduleRevision || preview.UpdatePreview == nil ||
		preview.UpdatePreview.EverySeconds != every || preview.UpdatePreview.StrictEvidence != "fresh_run_required" ||
		!preview.UpdatePreview.NextDueAt.Equal(clock.Add(12*time.Hour)) || !slices.Equal(preview.UpdatePreview.CheckNames, []string{"marker"}) {
		t.Fatalf("unexpected preview: %+v %v", preview, err)
	}
	encoded, err := json.Marshal(preview)
	if err != nil || strings.Contains(string(encoded), marker) || strings.Contains(string(encoded), "key_value") {
		t.Fatalf("preview leaked a marker value: %v", err)
	}
	observed, err := service.GetRestoreDrillSchedule(ctx, account, source.ID)
	if err != nil || observed.ScheduleRevision != schedule.ScheduleRevision || observed.LastRunID != run ||
		!observed.NextDueAt.Equal(*schedule.NextDueAt) {
		t.Fatalf("preview changed the schedule: %+v %v", observed, err)
	}

	// Both editors pass the initial revision check before either can write.
	holdAdmission = make(chan struct{})
	req.ScheduleRevision = preview.ScheduleRevision
	type result struct {
		schedule api.ManagedPostgresRestoreDrillSchedule
		err      error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			updated, err := service.UpdateRestoreDrillSchedule(ctx, account, source.ID, req)
			results <- result{updated, err}
		}()
	}
	for range 2 {
		select {
		case <-arrived:
		case <-time.After(5 * time.Second):
			close(holdAdmission)
			t.Fatal("concurrent editors did not reach admission")
		}
	}
	close(holdAdmission)
	first, second := <-results, <-results
	holdAdmission = nil
	if first.err != nil {
		first, second = second, first
	}
	updated := first.schedule
	if first.err != nil || !errors.Is(second.err, ErrRestoreDrillScheduleRevisionChanged) ||
		updated.ScheduleRevision == "" || updated.ScheduleRevision == schedule.ScheduleRevision ||
		updated.EverySeconds != every || updated.ExpectTable != schedule.ExpectTable ||
		!slices.Equal(updated.CheckNames, []string{"marker"}) || updated.LastRunID != "" {
		t.Fatalf("partial update did not preserve checks or reject the stale writer: %+v %+v", first, second)
	}
	brief, err := service.ReadRecoveryStatus(ctx, account, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "missing" || brief.Database.ScheduledEvidence == nil ||
		brief.Database.ScheduledEvidence.ScheduleRevision != updated.ScheduleRevision {
		t.Fatalf("old proof was reused after the revision changed: %+v %v", brief, err)
	}
	newRun := runAndCheck(updated.ScheduleRevision)
	req.ScheduleRevision = updated.ScheduleRevision
	unchanged, err := service.UpdateRestoreDrillSchedule(ctx, account, source.ID, req)
	if err != nil || unchanged.ScheduleRevision != updated.ScheduleRevision || unchanged.LastRunID != newRun ||
		!unchanged.NextDueAt.Equal(*updated.NextDueAt) {
		t.Fatalf("identical edit changed a valid proof or slot: %+v %v", unchanged, err)
	}
	replacement := api.UpdateManagedPostgresRestoreDrillScheduleRequest{Checks: []api.ManagedPostgresRestoreDrillRowCheck{
		{Name: "marker", Kind: api.RestoreDrillRowAbsent, Table: "public.orders", KeyColumn: "id", KeyValue: "different-private-marker"},
		{Name: "retained", Kind: api.RestoreDrillRowExists, Table: "public.orders", KeyColumn: "id", KeyValue: marker},
	}}
	preview, err = service.PreviewRestoreDrillScheduleUpdate(ctx, account, source.ID, replacement)
	if err != nil || preview.ScheduleRevision != updated.ScheduleRevision || preview.UpdatePreview == nil {
		t.Fatalf("replacement preview did not pin the active schedule: %+v %v", preview, err)
	}
	edit := preview.UpdatePreview
	if edit.StrictEvidence != "fresh_run_required" || !edit.ChangesRevision || edit.ReviewDigest == "" ||
		edit.CheckChanges == nil || !slices.Equal(edit.CheckChanges.Modified, []string{"marker"}) ||
		!slices.Equal(edit.CheckChanges.Added, []string{"retained"}) || len(edit.CheckChanges.Removed) != 0 {
		t.Fatalf("replacement preview did not identify added and modified checks: %+v", edit)
	}
	encoded, err = json.Marshal(preview)
	if err != nil || strings.Contains(string(encoded), marker) || strings.Contains(string(encoded), "different-private-marker") ||
		strings.Contains(string(encoded), "key_value") {
		t.Fatalf("replacement preview leaked inputs: %v", err)
	}
	replacement.ScheduleRevision, replacement.ReviewDigest = preview.ScheduleRevision, edit.ReviewDigest
	changedManifest := replacement
	changedManifest.Checks = slices.Clone(replacement.Checks)
	changedManifest.Checks[0].KeyValue = "unreviewed"
	if _, err := service.UpdateRestoreDrillSchedule(ctx, account, source.ID, changedManifest); !errors.Is(err, ErrRestoreDrillScheduleReviewChanged) {
		t.Fatalf("unreviewed replacement was accepted: %v", err)
	}
	observed, err = service.GetRestoreDrillSchedule(ctx, account, source.ID)
	if err != nil || observed.ScheduleRevision != updated.ScheduleRevision || observed.LastRunID != newRun {
		t.Fatalf("preview or rejected edit changed the schedule: %+v %v", observed, err)
	}
	replaced, err := service.UpdateRestoreDrillSchedule(ctx, account, source.ID, replacement)
	if err != nil || replaced.ScheduleRevision == updated.ScheduleRevision || replaced.EverySeconds != every ||
		replaced.ExpectTable != schedule.ExpectTable || replaced.LastRunID != "" ||
		!slices.Equal(replaced.CheckNames, []string{"marker", "retained"}) {
		t.Fatalf("replacement changed unrelated configuration or retained obsolete evidence: %+v %v", replaced, err)
	}
	if _, err := service.UpdateRestoreDrillSchedule(ctx, account, source.ID, replacement); !errors.Is(err, ErrRestoreDrillScheduleRevisionChanged) {
		t.Fatalf("replacement applied against a stale review: %v", err)
	}
	brief, err = service.ReadRecoveryStatus(ctx, account, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "missing" || brief.Database.ScheduledEvidence == nil ||
		brief.Database.ScheduledEvidence.ScheduleRevision != replaced.ScheduleRevision {
		t.Fatalf("old proof covered replacement checks: %+v %v", brief, err)
	}
	replacedRun := runAndCheck(replaced.ScheduleRevision)
	replacement.ScheduleRevision, replacement.ReviewDigest = "", ""
	preview, err = service.PreviewRestoreDrillScheduleUpdate(ctx, account, source.ID, replacement)
	if err != nil || preview.UpdatePreview == nil || preview.UpdatePreview.ChangesRevision ||
		preview.UpdatePreview.StrictEvidence != "unchanged" {
		t.Fatalf("identical replacement did not preserve the proof: %+v %v", preview, err)
	}
	replacement.ScheduleRevision, replacement.ReviewDigest = preview.ScheduleRevision, preview.UpdatePreview.ReviewDigest
	unchanged, err = service.UpdateRestoreDrillSchedule(ctx, account, source.ID, replacement)
	if err != nil || unchanged.ScheduleRevision != replaced.ScheduleRevision || unchanged.LastRunID != replacedRun ||
		!unchanged.NextDueAt.Equal(*replaced.NextDueAt) {
		t.Fatalf("identical replacement changed a valid proof or slot: %+v %v", unchanged, err)
	}
	clear := api.UpdateManagedPostgresRestoreDrillScheduleRequest{ClearChecks: true}
	preview, err = service.PreviewRestoreDrillScheduleUpdate(ctx, account, source.ID, clear)
	if err != nil || preview.UpdatePreview == nil || preview.UpdatePreview.StrictEvidence != "checks_required" ||
		len(preview.UpdatePreview.CheckNames) != 0 {
		t.Fatalf("clear preview: %+v %v", preview, err)
	}
	clear.ScheduleRevision = replaced.ScheduleRevision
	cleared, err := service.UpdateRestoreDrillSchedule(ctx, account, source.ID, clear)
	if err != nil || cleared.ScheduleRevision == replaced.ScheduleRevision || len(cleared.CheckNames) != 0 ||
		cleared.ExpectTable != schedule.ExpectTable || cleared.EverySeconds != every {
		t.Fatalf("explicit clear lost unrelated configuration: %+v %v", cleared, err)
	}
}

func TestPostgresRestoreDrillScheduleUpdateAfterBillingAdoption(t *testing.T) {
	store, pool, ctx, account := postgresStoreFixture(t)
	owners := state.NewPgStore(pool)
	org, err := owners.CreateOrg(ctx, state.Org{Slug: "schedule-adoption", Name: "Schedule Adoption", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	provider := &restoreDrillTestProvider{fakeProvider: fakeProvider{
		capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true,
	}}
	clock := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
		MaxBranchesPerAccount: func(context.Context, string) (int, error) { return 1, nil },
		AdmitScheduledRestoreDrill: func(ctx context.Context, subject string, source Database) error {
			owner, err := state.AppResourceAccount(ctx, owners, state.App{AccountID: source.AccountID, OrgID: source.OrgID})
			if err != nil {
				return err
			}
			if subject != owner.ResourceOwnerID() {
				return ErrNotInPlan
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	legacyCtx := WithOwnership(ctx, org.ID, account)
	source, err := service.Create(legacyCtx, CreateRequest{AccountID: account, Name: "schedule-adoption", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	const cadence = 3600
	schedule, err := service.SetRestoreDrillSchedule(legacyCtx, account, source.ID, api.SetManagedPostgresRestoreDrillScheduleRequest{
		EverySeconds: cadence, ExpectTable: "public.orders",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := owners.UpdateAccountProviderCustomerID(ctx, org.ID, "cus_"+org.ID); err != nil {
		t.Fatal(err)
	}
	if err := owners.UpdateAccountStripeSubscriptionItem(ctx, org.ID, "si_"+org.ID); err != nil {
		t.Fatal(err)
	}
	adoptedCtx := WithOwnership(ctx, org.ID, org.ID)
	every := cadence
	req := api.UpdateManagedPostgresRestoreDrillScheduleRequest{EverySeconds: &every}
	preview, err := service.PreviewRestoreDrillScheduleUpdate(adoptedCtx, account, source.ID, req)
	if err != nil || preview.UpdatePreview == nil || !preview.UpdatePreview.ChangesRevision {
		t.Fatalf("preview did not recognize the changed billing identity: %+v %v", preview, err)
	}
	req.ScheduleRevision = schedule.ScheduleRevision
	updated, err := service.UpdateRestoreDrillSchedule(adoptedCtx, account, source.ID, req)
	if err != nil || updated.ScheduleRevision == schedule.ScheduleRevision ||
		updated.EverySeconds != cadence || updated.ExpectTable != schedule.ExpectTable {
		t.Fatalf("update did not refresh the billing identity and preserve configuration: %+v %v", updated, err)
	}
	run, created, err := service.RunRestoreDrillSchedule(adoptedCtx, account, source.ID, api.RunManagedPostgresRestoreDrillScheduleRequest{
		RequestID: uuid.NewString(), ScheduleRevision: updated.ScheduleRevision,
	})
	if err != nil || !created || run.ScheduleRevision != updated.ScheduleRevision {
		t.Fatalf("run-now could not use the updated billing identity: %+v %t %v", run, created, err)
	}
}
