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

func TestPostgresRecoveryAlertFailedDrillDeliveryAndResolution(t *testing.T) {
	store, pool, ctx, accountID := postgresStoreFixture(t)
	identities := state.NewPgStore(pool)
	if err := identities.MarkAccountEmailVerified(ctx, accountID); err != nil {
		t.Fatal(err)
	}
	account, err := identities.AccountByID(ctx, accountID)
	if err != nil {
		t.Fatal(err)
	}
	provider := &restoreDrillTestProvider{fakeProvider: fakeProvider{
		capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true,
	}}
	now := time.Now().UTC().Truncate(time.Microsecond)
	clock := now.Add(-5 * time.Minute)
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
		MaxBranchesPerAccount: func(context.Context, string) (int, error) { return 1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.Create(ctx, CreateRequest{AccountID: accountID, Name: "alerted-drill", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	clock = now
	runDrill := func(queryErr error) string {
		t.Helper()
		provider.queryErr = queryErr
		req := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: clock.Add(-time.Minute)}
		if _, created, err := service.StartRestoreDrill(ctx, accountID, source.ID, req, nil); err != nil || !created {
			t.Fatalf("start drill: %t %v", created, err)
		}
		if err := service.sweepRestoreDrills(ctx, 4); err != nil {
			t.Fatal(err)
		}
		return req.RunID
	}
	evaluate := func() {
		t.Helper()
		if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
			t.Fatal(err)
		}
	}
	status := func() api.ManagedPostgresRecoveryAlerts {
		t.Helper()
		view, err := service.GetRecoveryAlerts(ctx, accountID, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	failure := runDrill(ErrInvalid)
	evaluate()
	if view := status(); view.Policy != nil || len(view.Alerts) != 0 {
		t.Fatalf("disabled monitoring recorded an alert: %+v", view)
	}
	policy := api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 1800, BlockedAfterSeconds: 60}
	if view, err := service.SetRecoveryAlertPolicy(ctx, accountID, source.ID, policy); err != nil || view.Policy == nil {
		t.Fatalf("enable: %+v %v", view, err)
	}
	evaluate()
	alerts := status().Alerts
	if len(alerts) != 1 || alerts[0].Condition != "failed" || alerts[0].RunID != failure {
		t.Fatalf("failed drill did not open one alert: %+v", alerts)
	}
	brief, err := service.ReadRecoveryStatus(ctx, accountID, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "failed" || brief.Database.NextAction != "inspect_restore_drill_run" ||
		brief.Database.Evidence == nil || brief.Database.Evidence.LatestAttempt == nil ||
		brief.Database.Evidence.LatestAttempt.RunID != failure || len(brief.Database.Alerts) != 1 ||
		brief.Database.Alerts[0].AlertID != alerts[0].AlertID {
		t.Fatalf("recovery brief omitted the failed drill or open alert: %+v %v", brief, err)
	}
	if _, err := service.ReadRecoveryStatus(WithOwnership(ctx, uuid.NewString(), accountID), accountID, source.ID, time.Hour); !errors.Is(err, ErrNotFound) {
		t.Fatalf("recovery brief escaped organization scope: %v", err)
	}
	var attempts, sent int
	send := func(_ context.Context, notice RecoveryAlertNotice) error {
		attempts++
		if notice.Email != account.Email || notice.AlertID != alerts[0].AlertID ||
			notice.DatabaseID != source.ID || notice.RunID != failure {
			t.Fatalf("delivery lost the recipient or durable evidence: %+v", notice)
		}
		if attempts == 1 {
			return errors.New("fixture transport unavailable")
		}
		sent++
		return nil
	}
	if err := service.DeliverRecoveryAlerts(ctx, send); err == nil || status().Alerts[0].EmailStatus != "pending" {
		t.Fatalf("transient delivery did not stay pending: %v", err)
	}
	clock = clock.Add(time.Minute)
	evaluate()
	if err := service.DeliverRecoveryAlerts(ctx, send); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	evaluate()
	if err := service.DeliverRecoveryAlerts(ctx, send); err != nil || attempts != 2 || sent != 1 {
		t.Fatalf("re-evaluation duplicated a notification: attempts=%d sent=%d err=%v", attempts, sent, err)
	}

	success := runDrill(nil)
	clock = clock.Add(time.Minute)
	evaluate()
	report, err := service.ReadRecoveryReport(ctx, accountID, time.Hour)
	if err != nil || len(report.Items) != 1 || len(report.Items[0].Alerts) != 1 {
		t.Fatalf("recovery report did not include alert history: %+v %v", report, err)
	}
	resolved := report.Items[0].Alerts[0]
	if resolved.AlertID != alerts[0].AlertID || resolved.ResolvedAt == nil || resolved.Resolution != "verified" || resolved.EmailStatus != "sent" {
		t.Fatalf("passing drill did not resolve the delivered alert: %+v", resolved)
	}
	brief, err = service.ReadRecoveryStatus(ctx, accountID, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "passed" || brief.Database.NextAction != "none" ||
		brief.Database.Evidence == nil || brief.Database.Evidence.LatestAttempt == nil ||
		brief.Database.Evidence.LatestAttempt.RunID != success || len(brief.Database.Alerts) != 1 ||
		brief.Database.Alerts[0].AlertID != resolved.AlertID || brief.Database.Alerts[0].ResolvedAt == nil ||
		brief.Database.Alerts[0].Resolution != "verified" {
		t.Fatalf("recovery brief disagreed with the passing fleet verdict: %+v %v", brief, err)
	}
	if disabled, err := service.DisableRecoveryAlertPolicy(ctx, accountID, source.ID); err != nil ||
		disabled.Policy != nil || len(disabled.Alerts) != 1 || disabled.Alerts[0].Resolution != "verified" {
		t.Fatalf("disable lost verified history: %+v %v", disabled, err)
	}
}

func TestRecoveryAlertBlockedGraceRestartsForNewSlot(t *testing.T) {
	now := time.Now().UTC()
	policy := recoveryAlertPolicy{ManagedPostgresRecoveryAlertPolicy: api.ManagedPostgresRecoveryAlertPolicy{BlockedAfterSeconds: 60}}
	slot := restoreDrillSchedule{id: uuid.NewString(), nextDue: now.Add(-time.Hour), code: "restore_drill_branch_limit", nextAction: "free_branch_slot"}
	if got := blockedRecoveryAlert(&policy, &slot, now); got.code != "" || !policy.blockedSince.Equal(now) {
		t.Fatalf("first observation ignored the grace period: %+v", got)
	}
	if got := blockedRecoveryAlert(&policy, &slot, now.Add(time.Minute)); got.code != slot.code {
		t.Fatalf("persistent blocker did not open an alert: %+v", got)
	}
	slot.nextDue = now
	if got := blockedRecoveryAlert(&policy, &slot, now.Add(2*time.Minute)); got.code != "" || got.resolution != "condition_cleared" ||
		!policy.blockedSince.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("new slot inherited the previous slot's blocker: %+v", got)
	}
}

func TestRecoveryAlertStaleEvidenceAfterOptIn(t *testing.T) {
	now := time.Now().UTC()
	policy := recoveryAlertPolicy{
		ManagedPostgresRecoveryAlertPolicy: api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 300},
		enabledAt:                          now,
	}
	if got := staleRecoveryAlert(policy, nil, now.Add(5*time.Minute)); got.code != "" {
		t.Fatalf("missing evidence interrupted the opt-in grace period: %+v", got)
	}
	at := now.Add(6 * time.Minute)
	if got := staleRecoveryAlert(policy, nil, at); got.code != "restore_drill_evidence_missing" {
		t.Fatalf("missing evidence did not become stale: %+v", got)
	}
	success := api.ManagedPostgresRestoreDrillRun{Status: "passed", RunID: uuid.NewString(), CheckedAt: &now}
	if got := staleRecoveryAlert(policy, &success, at); got.code != "restore_drill_evidence_stale" || got.runID != success.RunID {
		t.Fatalf("stale evidence omitted the last passing run: %+v", got)
	}
	success.CheckedAt = &at
	if got := staleRecoveryAlert(policy, &success, at); got.resolution != "verified" {
		t.Fatalf("fresh evidence did not resolve staleness: %+v", got)
	}
}

func TestPostgresRecoveryAlertsRequireCurrentScheduledChecks(t *testing.T) {
	store, pool, ctx, account := postgresStoreFixture(t)
	const marker = "private-order-marker"
	provider := &restoreDrillTestProvider{
		fakeProvider: fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true},
		rowExists:    map[string]bool{},
	}
	clock := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
		MaxBranchesPerAccount:      func(context.Context, string) (int, error) { return 1, nil },
		AdmitScheduledRestoreDrill: func(context.Context, string, Database) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.Create(ctx, CreateRequest{AccountID: account, Name: "scheduled-alerts", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	scheduleRequest := api.SetManagedPostgresRestoreDrillScheduleRequest{
		EverySeconds: 3600, Checks: []api.ManagedPostgresRestoreDrillRowCheck{
			{Name: "order_marker", Kind: api.RestoreDrillRowExists, Table: "public.orders", KeyColumn: "id", KeyValue: marker},
		},
	}
	setSchedule := func() string {
		t.Helper()
		schedule, err := service.SetRestoreDrillSchedule(ctx, account, source.ID, scheduleRequest)
		if err != nil || schedule.ScheduleRevision == "" {
			t.Fatalf("set schedule: %+v %v", schedule, err)
		}
		return schedule.ScheduleRevision
	}
	revision := setSchedule()
	setPolicy := func(value *bool) api.ManagedPostgresRecoveryAlerts {
		t.Helper()
		policy := api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 300, BlockedAfterSeconds: 60, RequireScheduledChecks: value}
		view, err := service.SetRecoveryAlertPolicy(ctx, account, source.ID, policy)
		if err != nil || view.Policy == nil {
			t.Fatalf("set policy: %+v %v", view, err)
		}
		return view
	}
	required := true
	setPolicy(&required)
	if view := setPolicy(nil); view.Policy.RequireScheduledChecks == nil || !*view.Policy.RequireScheduledChecks {
		t.Fatalf("omitting the mode reset the policy: %+v", view.Policy)
	}
	evaluate := func() api.ManagedPostgresRecoveryAlerts {
		t.Helper()
		if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
			t.Fatal(err)
		}
		view, err := service.GetRecoveryAlerts(ctx, account, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	sweep := func() {
		t.Helper()
		if err := service.sweepRestoreDrills(ctx, 8); err != nil {
			t.Fatal(err)
		}
	}
	runSchedule := func() string {
		t.Helper()
		run, created, err := service.RunRestoreDrillSchedule(ctx, account, source.ID, api.RunManagedPostgresRestoreDrillScheduleRequest{
			RequestID: uuid.NewString(), ScheduleRevision: revision,
		})
		if err != nil || !created {
			t.Fatalf("run schedule: %+v %t %v", run, created, err)
		}
		sweep()
		return run.RunID
	}
	gate := func(status, runID string) {
		t.Helper()
		check, err := service.CheckScheduledRestoreDrill(ctx, account, source.ID, 5*time.Minute)
		if err != nil || check.Status != status || check.Passed != (status == "passed") ||
			check.ScheduleRevision != revision || check.LatestAttempt == nil || check.LatestAttempt.RunID != runID {
			t.Fatalf("strict gate wanted %s on %s: %+v %v", status, runID, check, err)
		}
	}

	if view := evaluate(); len(view.Alerts) != 0 {
		t.Fatalf("initial grace period opened an alert: %+v", view.Alerts)
	}
	clock = clock.Add(time.Minute)
	failedRun := runSchedule()
	gate("failed", failedRun)
	view := evaluate()
	if len(view.Alerts) != 1 {
		t.Fatalf("expected one failed alert: %+v", view.Alerts)
	}
	failure := view.Alerts[0]
	if !failure.ScheduledChecks || failure.ScheduleRevision != revision || failure.RunID != failedRun ||
		failure.Condition != "failed" || failure.ResolvedAt != nil || !slices.Equal(failure.FailedCheckNames, []string{"order_marker"}) {
		t.Fatalf("wrong failure evidence: %+v", failure)
	}
	if command := failure.FollowUpAction(source.ID, "orders-team"); command == nil ||
		!slices.Equal(command.CommandArgs, []string{"gregale", "--org", "orders-team", "postgres", "drill", "status", source.ID, failedRun, "--json"}) {
		t.Fatalf("wrong failure command: %+v", command)
	}
	encoded, err := json.Marshal(view)
	if err != nil || strings.Contains(string(encoded), marker) || strings.Contains(string(encoded), "public.orders") {
		t.Fatalf("alert receipt exposed a check definition: %v", err)
	}

	clock = clock.Add(time.Minute)
	manual := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: clock.Add(-time.Minute)}
	if _, created, err := service.StartRestoreDrill(ctx, account, source.ID, manual, nil); err != nil || !created {
		t.Fatalf("manual drill: %t %v", created, err)
	}
	sweep()
	generic, err := service.CheckRestoreDrill(ctx, account, source.ID, 5*time.Minute)
	if err != nil || !generic.Passed || generic.LatestAttempt == nil || generic.LatestAttempt.RunID != manual.RunID {
		t.Fatalf("manual drill should pass general checks: %+v %v", generic, err)
	}
	gate("failed", failedRun)
	brief, err := service.ReadRecoveryStatus(ctx, account, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "failed" || !brief.Database.NeedsAttention ||
		brief.Database.Evidence == nil || !brief.Database.Evidence.Passed || brief.Database.Evidence.LatestAttempt.RunID != manual.RunID {
		t.Fatalf("the manual pass masked the failure or the general receipt was lost: %+v %v", brief, err)
	}
	proof := brief.Database.ScheduledEvidence
	if proof == nil || proof.Passed || proof.ScheduleRevision != revision || proof.MaxAgeSeconds != 300 ||
		proof.LatestAttempt == nil || proof.LatestAttempt.RunID != failedRun || len(proof.LatestAttempt.CheckResults) != 1 ||
		proof.LatestAttempt.CheckResults[0].Name != "order_marker" {
		t.Fatalf("brief lost the scheduled evidence or policy age: %+v", proof)
	}
	action := RecoveryAction(brief.Database, "orders-team")
	if action == nil || !slices.Equal(action.CommandArgs,
		[]string{"gregale", "--org", "orders-team", "postgres", "drill", "status", source.ID, failedRun, "--json"}) {
		t.Fatalf("brief did not link the failed scheduled run: %+v", action)
	}
	report, err := service.ReadRecoveryReport(ctx, account, time.Hour)
	if err != nil || report.NeedsAttentionCount != 1 || len(report.Items) != 1 || report.Items[0].Status != "failed" ||
		report.Items[0].ScheduledEvidence == nil || report.Items[0].ScheduledEvidence.ScheduleRevision != revision {
		t.Fatalf("fleet report masked the failure: %+v %v", report, err)
	}
	if view := evaluate(); len(view.Alerts) != 1 || view.Alerts[0].AlertID != failure.AlertID || view.Alerts[0].ResolvedAt != nil {
		t.Fatalf("manual pass cleared the scheduled alert: %+v", view.Alerts)
	}

	clock = clock.Add(time.Minute)
	provider.rowExists[marker] = true
	passedRun := runSchedule()
	gate("passed", passedRun)
	brief, err = service.ReadRecoveryStatus(ctx, account, source.ID, time.Hour)
	if err != nil || brief.Database.NeedsAttention || brief.Database.Status != "passed" || brief.Database.ScheduledEvidence == nil ||
		!brief.Database.ScheduledEvidence.Passed || brief.Database.ScheduledEvidence.LatestAttempt.RunID != passedRun ||
		RecoveryAction(brief.Database, "") != nil {
		t.Fatalf("passing scheduled run did not verify readiness: %+v %v", brief, err)
	}
	if view := evaluate(); len(view.Alerts) != 1 || view.Alerts[0].AlertID != failure.AlertID ||
		view.Alerts[0].ResolvedAt == nil || view.Alerts[0].Resolution != "verified" {
		t.Fatalf("current scheduled pass did not clear the alert: %+v", view.Alerts)
	}

	clock = clock.Add(6 * time.Minute)
	// Older API replicas update the cadence and revision without writing the
	// strict evidence pointers or the revision's alert grace timestamp.
	legacyRevision := uuid.NewString()
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_restore_drill_schedules
		SET schedule_id=$2, every_seconds=7200, next_due_at=$3, retry_at=$3, code='', next_action=''
		WHERE source_database_id=$1`, source.ID, legacyRevision, clock.Add(2*time.Hour)); err != nil {
		t.Fatalf("legacy cadence update rejected the checked schedule: %v", err)
	}
	legacySchedule, err := store.getRestoreDrillSchedule(ctx, source)
	if err != nil || legacySchedule.id != legacyRevision || len(legacySchedule.checkDefinitions) == 0 ||
		legacySchedule.lastRunID != "" || !legacySchedule.revisionStartedAt.Equal(clock) {
		t.Fatalf("legacy cadence update left stale revision metadata: %+v (%v)", legacySchedule, err)
	}
	brief, err = service.ReadRecoveryStatus(ctx, account, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "missing" || brief.Database.ScheduledEvidence == nil ||
		brief.Database.ScheduledEvidence.ScheduleRevision != legacyRevision || brief.Database.ScheduledEvidence.LatestAttempt != nil ||
		brief.Database.ScheduledGraceUntil == nil || !brief.Database.ScheduledGraceUntil.Equal(clock.Add(5*time.Minute)) {
		t.Fatalf("legacy cadence update reused evidence or lost the new grace period: %+v (%v)", brief, err)
	}
	if view := evaluate(); len(view.Alerts) != 1 || view.Alerts[0].ResolvedAt == nil {
		t.Fatalf("legacy cadence update opened a stale alert before the new grace period: %+v", view.Alerts)
	}

	clock = clock.Add(time.Minute)
	scheduleRequest.Checks[0].KeyValue = "edited-marker"
	edited := setSchedule()
	if edited == revision || setSchedule() != edited {
		t.Fatal("schedule revision must change only on edit")
	}
	brief, err = service.ReadRecoveryStatus(ctx, account, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "missing" || !brief.Database.NeedsAttention ||
		brief.Database.ScheduledGraceUntil == nil || !brief.Database.ScheduledGraceUntil.Equal(clock.Add(5*time.Minute)) ||
		brief.Database.ScheduledEvidence == nil || brief.Database.ScheduledEvidence.ScheduleRevision != edited ||
		brief.Database.ScheduledEvidence.LatestAttempt != nil {
		t.Fatalf("edited schedule reused proof or lost its grace deadline: %+v %v", brief, err)
	}
	if view := evaluate(); len(view.Alerts) != 1 || view.Alerts[0].ResolvedAt == nil {
		t.Fatalf("schedule edit did not start a fresh grace period: %+v", view.Alerts)
	}
	clock = clock.Add(6 * time.Minute)
	brief, err = service.ReadRecoveryStatus(ctx, account, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "missing" || brief.Database.ScheduledGraceUntil != nil {
		t.Fatalf("expired grace remained visible: %+v %v", brief, err)
	}
	view = evaluate()
	if len(view.Alerts) != 2 || view.Alerts[0].Condition != "stale" || view.Alerts[0].ScheduleRevision != edited || view.Alerts[0].ResolvedAt != nil {
		t.Fatalf("missing current proof did not alert after grace expired: %+v", view.Alerts)
	}
	if command := view.Alerts[0].FollowUpAction(source.ID, ""); command == nil ||
		!slices.Equal(command.CommandArgs, []string{"gregale", "postgres", "drill", "schedule", "run-now", source.ID, "--schedule-revision", edited, "--wait", "--json"}) {
		t.Fatalf("wrong stale-evidence command: %+v", command)
	}
	// The old policy writer changes the legacy deadline alongside the policy.
	// Keep the new evaluator active when that request hits an older replica.
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_recovery_alert_policies
		SET max_age_seconds=900, backup_grace_seconds=120, evaluate_at=$2
		WHERE source_database_id=$1`, source.ID, clock); err != nil {
		t.Fatalf("legacy settings update rejected the strict policy: %v", err)
	}
	var legacyBlocked bool
	var scheduledAt time.Time
	var backupGrace int
	if err := pool.QueryRow(ctx, `SELECT evaluate_at='infinity'::timestamptz, scheduled_evaluate_at, backup_grace_seconds
		FROM managed_postgres_recovery_alert_policies WHERE source_database_id=$1`, source.ID).Scan(&legacyBlocked, &scheduledAt, &backupGrace); err != nil ||
		!legacyBlocked || !scheduledAt.Equal(clock) || backupGrace != 120 {
		t.Fatalf("legacy write did not preserve the strict deadline and backup grace: %t %s %d (%v)", legacyBlocked, scheduledAt, backupGrace, err)
	}
	view = evaluate()
	if view.Policy == nil || !view.Policy.RequiresScheduledChecks() || view.Policy.MaxAgeSeconds != 900 {
		t.Fatalf("legacy write lost the requested policy or strict mode: %+v", view.Policy)
	}
	required = false
	view = setPolicy(&required)
	if view.Policy.RequireScheduledChecks != nil && *view.Policy.RequireScheduledChecks ||
		len(view.Alerts) != 2 || view.Alerts[0].Resolution != "condition_cleared" {
		t.Fatalf("disabling strict mode left its alert open: %+v", view)
	}
}
