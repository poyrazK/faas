package managedpostgres

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresRecoveryAlertPortableBackupLifecycle(t *testing.T) {
	store, pool, ctx, account := postgresStoreFixture(t)
	if err := state.NewPgStore(pool).MarkAccountEmailVerified(ctx, account); err != nil {
		t.Fatal(err)
	}
	clock := time.Now().UTC().Truncate(time.Microsecond)
	service, err := NewService(testRegistry(t, &fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady}, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.Create(ctx, CreateRequest{AccountID: account, Name: "backup-alerts", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	preview := WithPortableBackupEvidence(ctx)
	bucket, app := uuid.NewString(), uuid.NewString()
	hash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	key := func(archive string) string {
		return "postgres-backups/" + source.ID + "/2026-12-01/" + archive + ".dump"
	}
	deliver := func(archive string, delivered time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_schedules
			(database_id,owner_id,org_id,bucket_account_id,bucket_app_id,bucket_id,utc_minute,next_run_at,retry_at,
			last_success_at,last_archive_key,last_manifest_archive_key,last_manifest_sha256)
			VALUES ($1,$2,$3,$2::text::uuid,$4,$5,180,$6,$6,$7,$8,$8,$9)
			ON CONFLICT (database_id) DO UPDATE SET last_success_at=EXCLUDED.last_success_at,
			last_archive_key=EXCLUDED.last_archive_key, last_manifest_archive_key=EXCLUDED.last_manifest_archive_key`,
			source.ID, account, source.OrgID, app, bucket, clock.Add(time.Hour), delivered, key(archive), hash); err != nil {
			t.Fatal(err)
		}
	}
	receipt := func(archive, verdict string, delivered time.Time) string {
		t.Helper()
		run := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
			(database_id,id,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,
			 archive_key,manifest_sha256,delivered_at,created_at,state,error_code,checked_at,finished_at,cleanup_started_at)
			VALUES ($1,$2,$3,$4,$3,$3::text::uuid,$5,$6,$7,$8,$9,$10,$11,
			 CASE WHEN $11='failed' THEN 'archive_restore_failed' ELSE '' END,
			 CASE WHEN $11='passed' THEN $10::timestamptz END,
			 CASE WHEN $11 IN ('passed','failed') THEN $10::timestamptz END,
			 CASE WHEN $11='cleaning_up' THEN $10::timestamptz END)`,
			source.ID, run, account, source.OrgID, app, bucket, key(archive), hash, delivered, clock, verdict); err != nil {
			t.Fatal(err)
		}
		return run
	}
	evaluate := func(after time.Duration) {
		t.Helper()
		clock = clock.Add(after)
		if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
			t.Fatal(err)
		}
	}
	view := func(scope context.Context) api.ManagedPostgresRecoveryAlerts {
		t.Helper()
		result, err := service.GetRecoveryAlerts(scope, account, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	policy := api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 1800, BlockedAfterSeconds: 60}
	archiveA, archiveB, archiveC, archiveD := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	aDelivered := clock.Add(-3 * time.Minute)
	deliver(archiveA, aDelivered)
	aChecked := clock
	runA := receipt(archiveA, "passed", aDelivered)
	if _, err := service.SetRecoveryAlertPolicy(preview, account, source.ID, policy); err != nil {
		t.Fatal(err)
	}
	evaluate(0)
	bDelivered := clock.Add(time.Minute)
	evaluate(time.Minute)
	deliver(archiveB, bDelivered)
	runB := receipt(archiveB, "failed", bDelivered)
	evaluate(time.Minute)
	if got := view(preview); len(got.Alerts) != 0 || got.Policy.BackupGraceSeconds != nil {
		t.Fatalf("backup alert must be opt-in: %+v", got)
	}

	grace := 120
	policy.BackupGraceSeconds = &grace
	if _, err := service.SetRecoveryAlertPolicy(preview, account, source.ID, policy); err != nil {
		t.Fatal(err)
	}
	evaluate(0)
	alerts := view(preview).Alerts
	if len(alerts) != 1 || alerts[0].ArchiveID != archiveB || alerts[0].RunID != runB || alerts[0].Code != "backup_verification_failed" ||
		alerts[0].LastSuccessAt == nil || !alerts[0].LastSuccessAt.Equal(aChecked) {
		t.Fatalf("failed backup did not retain the prior check: %+v", alerts)
	}
	failedID := alerts[0].AlertID
	sent := 0
	send := func(_ context.Context, notice RecoveryAlertNotice) error {
		sent++
		action := notice.BackupReadAction(source.ID, notice.Organization)
		if notice.DatabaseID != source.ID || notice.ArchiveID != archiveB || notice.AlertID != failedID ||
			action == nil || !slices.Equal(action.CommandArgs, []string{"gregale", "postgres", "backup", "status", source.ID, "--run-id", runB, "--json"}) {
			t.Fatalf("wrong backup notice or follow-up: %+v", notice)
		}
		return nil
	}
	if err := service.DeliverRecoveryAlerts(ctx, send); err != nil {
		t.Fatal(err)
	}
	evaluate(time.Minute)
	if err := service.DeliverRecoveryAlerts(ctx, send); err != nil || sent != 1 {
		t.Fatalf("duplicate failed backup email: sent %d, %v", sent, err)
	}
	brief, err := service.ReadRecoveryStatus(preview, account, source.ID, time.Hour)
	backup := brief.Database.PortableBackup
	if err != nil || backup == nil || backup.VerifiedLatest || backup.LastPassed == nil || backup.LastPassed.RunID != runA ||
		len(brief.Database.Alerts) != 1 || brief.Database.Alerts[0].AlertID != failedID {
		t.Fatalf("recovery brief lost older proof or the alert: %+v (%v)", brief, err)
	}
	if got := view(ctx); len(got.Alerts) != 0 || got.Policy.BackupGraceSeconds != nil {
		t.Fatalf("preview alert appeared on a non-preview read: %+v", got)
	}

	cDelivered := clock
	deliver(archiveC, cDelivered)
	evaluate(time.Minute)
	if got := view(preview).Alerts; len(got) != 1 || got[0].ResolvedAt != nil {
		t.Fatalf("a newer delivery alone resolved the failure: %+v", got)
	}
	receipt(archiveC, "passed", cDelivered)
	evaluate(time.Minute)
	if got := view(preview).Alerts; len(got) != 1 || got[0].AlertID != failedID || got[0].Resolution != "verified" ||
		got[0].EmailStatus != "sent" || got[0].ResolvedAt == nil {
		t.Fatalf("newer passing archive lost the failed archive's history: %+v", got)
	}

	dDelivered := clock
	deliver(archiveD, dDelivered)
	evaluate(time.Minute)
	if got := view(preview).Alerts; len(got) != 1 {
		t.Fatalf("routine queueing opened an early alert: %+v", got)
	}
	evaluate(time.Minute)
	got := view(preview).Alerts
	if len(got) != 2 || got[0].Code != "backup_verification_overdue" || got[0].ArchiveID != archiveD || got[0].RunID != "" {
		t.Fatalf("overdue archive should be actionable before it has a run: %+v", got)
	}

	cleanupRun := receipt(archiveC, "cleaning_up", cDelivered)
	evaluate(2 * time.Minute)
	got = view(preview).Alerts
	if len(got) != 3 || got[0].Code != "backup_verification_cleanup_stalled" || got[0].ArchiveID != archiveC ||
		got[0].RunID != cleanupRun || got[0].ResolvedAt != nil || got[1].ResolvedAt == nil {
		t.Fatalf("cleanup alert should identify the older run blocking the latest delivery: %+v", got)
	}

	policy.BackupGraceSeconds = nil
	if got, err := service.SetRecoveryAlertPolicy(preview, account, source.ID, policy); err != nil || got.Policy.BackupGraceSeconds == nil {
		t.Fatalf("a legacy policy edit cleared backup alerts: %+v (%v)", got, err)
	}
	off := 0
	policy.BackupGraceSeconds = &off
	gotPolicy, err := service.SetRecoveryAlertPolicy(preview, account, source.ID, policy)
	if err != nil || gotPolicy.Policy == nil || gotPolicy.Policy.BackupGraceSeconds != nil || len(gotPolicy.Alerts) != 3 ||
		slices.ContainsFunc(gotPolicy.Alerts, func(a api.ManagedPostgresRecoveryAlert) bool { return a.ResolvedAt == nil }) {
		t.Fatalf("disabling only backup alerts did not retain history and the drill policy: %+v (%v)", gotPolicy, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_verifications
		SET state = 'failed', error_code = 'archive_restore_failed', finished_at = $3 WHERE database_id = $1 AND id = $2`,
		source.ID, cleanupRun, clock); err != nil {
		t.Fatal(err)
	}
	policy.BackupGraceSeconds = &grace
	if _, err := service.SetRecoveryAlertPolicy(preview, account, source.ID, policy); err != nil {
		t.Fatal(err)
	}
	retriedArchive, retriedDelivery := uuid.NewString(), clock
	deliver(retriedArchive, retriedDelivery)
	receipt(retriedArchive, "passed", retriedDelivery)
	evaluate(time.Minute)
	failure := receipt(retriedArchive, "failed", retriedDelivery)
	evaluate(time.Minute)
	retry := receipt(retriedArchive, "queued", retriedDelivery)
	evaluate(time.Minute)
	findFailure := func() api.ManagedPostgresRecoveryAlert {
		t.Helper()
		for _, alert := range view(preview).Alerts {
			if alert.ArchiveID == retriedArchive && alert.Code == "backup_verification_failed" {
				return alert
			}
		}
		t.Fatal("missing failed verification alert")
		return api.ManagedPostgresRecoveryAlert{}
	}
	if active := findFailure(); active.RunID != failure || active.ResolvedAt != nil {
		t.Fatalf("a queued retry resolved or replaced the failure: %+v", active)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_verifications
		SET state = 'passed', checked_at = $3, finished_at = $3 WHERE database_id = $1 AND id = $2`,
		source.ID, retry, clock); err != nil {
		t.Fatal(err)
	}
	evaluate(time.Minute)
	if closed := findFailure(); closed.RunID != failure || closed.ResolvedAt == nil || closed.Resolution != "verified" {
		t.Fatalf("the passing retry did not resolve the failure: %+v", closed)
	}
}
