package managedpostgres

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestPostgresRecoveryReportOrganizationInventory(t *testing.T) {
	store, pool, ctx, account := postgresStoreFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	createdAt := now.Add(-3 * time.Hour)
	org, err := state.NewPgStore(pool).CreateOrg(ctx, state.Org{Slug: "recovery-inventory", Name: "Recovery", Plan: api.PlanFree})
	if err != nil {
		t.Fatal(err)
	}
	orgCtx := WithOwnership(ctx, org.ID, org.ID)
	ready := func(ctx context.Context, namespace, organization, name string) Database {
		t.Helper()
		database := postgresTestDatabase(namespace, name, createdAt)
		database.OrgID = organization
		database, inserted, err := store.Reserve(ctx, database, 10)
		if err != nil || !inserted {
			t.Fatalf("reserve %s: %t %v", name, inserted, err)
		}
		claim, err := store.Claim(ctx, namespace, database.ID, uuid.NewString(), StateProvisioning, createdAt, createdAt.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if err := store.RecordProviderResource(ctx, database.ID, claim.LeaseToken, "private-"+database.ID, createdAt); err != nil {
			t.Fatal(err)
		}
		database, err = store.FinishProvision(ctx, database.ID, claim.LeaseToken, createdAt)
		if err != nil {
			t.Fatal(err)
		}
		return database
	}
	personal := ready(ctx, account, "", "personal")
	passing := ready(orgCtx, account, org.ID, "a-passing")
	failing := ready(orgCtx, org.ID, org.ID, "z-failing")
	record := func(source Database, status, code string, at time.Time) string {
		t.Helper()
		req := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString()}
		run := newRestoreDrillRun(source, org.ID, req, at.Add(-time.Minute))
		if inserted, err := store.insertRestoreDrill(orgCtx, run, 10); err != nil || !inserted {
			t.Fatalf("insert drill: %t %v", inserted, err)
		}
		var checked any
		if status == "passed" {
			checked = at
		}
		if _, err := pool.Exec(ctx, `UPDATE managed_postgres_restore_drills SET status=$1,step='complete',code=$2,
			created_at=$3,checked_at=$4 WHERE source_database_id=$5 AND run_id=$6`,
			status, code, at.Add(-time.Minute), checked, source.ID, run.RunID); err != nil {
			t.Fatal(err)
		}
		return run.RunID
	}
	passID := record(passing, "passed", "", now.Add(-time.Hour))
	oldPassID := record(failing, "passed", "", now.Add(-2*time.Hour))
	failedID := record(failing, "failed", "restore_drill_sql_check_failed", now.Add(-time.Hour))
	service, err := NewService(testRegistry(t, &fakeProvider{capabilities: testCapabilities()}, nil), store, ServiceOptions{
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	fenceChecks := 0
	reportCtx := db.WithIntentFence(orgCtx, func(context.Context, pgx.Tx) error {
		fenceChecks++
		if fenceChecks == 1 {
			return &pgconn.PgError{Code: pgerrcode.SerializationFailure}
		}
		return nil
	})
	report, err := service.ReadRecoveryReport(reportCtx, org.ID, 24*time.Hour)
	if fenceChecks != 2 {
		t.Fatalf("the snapshot retry did not recheck the authorization fence: %d", fenceChecks)
	}
	if err != nil || report.NeedsAttentionCount != 1 || len(report.Items) != 2 {
		t.Fatalf("organization report: %+v %v", report, err)
	}
	failed, passed := report.Items[0], report.Items[1]
	if failed.DatabaseID != failing.ID || failed.Status != "failed" || failed.NextAction != "inspect_restore_drill_run" ||
		failed.Evidence.LatestAttempt.RunID != failedID || failed.Evidence.LastSuccess.RunID != oldPassID ||
		failed.Evidence.LastSuccessAgeSeconds == nil || *failed.Evidence.LastSuccessAgeSeconds != 7200 {
		t.Fatalf("new failure masked passing evidence or did not sort first: %+v", failed)
	}
	if passed.DatabaseID != passing.ID || passed.Status != "passed" || passed.Evidence.LastSuccess.RunID != passID {
		t.Fatalf("organization report omitted a creator-namespaced database: %+v", passed)
	}
	// Today's delivery is pinned independently of yesterday's passing run.
	bucketAccount, bucketApp, bucket := uuid.NewString(), uuid.NewString(), uuid.NewString()
	newArchive, oldArchive, backupRun := uuid.NewString(), uuid.NewString(), uuid.NewString()
	newKey := fmt.Sprintf("postgres-backups/%s/2026-12-01/%s.dump", passing.ID, newArchive)
	oldKey := fmt.Sprintf("postgres-backups/%s/2026-11-30/%s.dump", passing.ID, oldArchive)
	sha := strings.Repeat("a", 64)
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_schedules
		(database_id,owner_id,org_id,bucket_account_id,bucket_app_id,bucket_id,utc_minute,next_run_at,retry_at,
		last_success_at,last_archive_key,last_manifest_sha256,last_manifest_archive_key)
		VALUES ($1,$2,$3,$4,$5,$6,180,$7,$7,$8,$9,$10,$9)`,
		passing.ID, account, org.ID, bucketAccount, bucketApp, bucket, now.Add(24*time.Hour), now, newKey, sha); err != nil {
		t.Fatal(err)
	}
	oldDelivery, oldVerification := now.Add(-24*time.Hour), now.Add(-23*time.Hour)
	insertBackupRun := func(run, owner, archive string, delivered, verified time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
			(database_id,id,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,
			archive_key,manifest_sha256,delivered_at,created_at,state,checked_at,finished_at)
			VALUES ($1,$2,$3,$4,$4,$5,$6,$7,$8,$9,$10,$11,'passed',$11,$11)`,
			passing.ID, run, owner, org.ID, bucketAccount, bucketApp, bucket, archive, sha, delivered, verified); err != nil {
			t.Fatal(err)
		}
	}
	insertBackupRun(backupRun, account, oldKey, oldDelivery, oldVerification)
	insertBackupRun(uuid.NewString(), org.ID, newKey, now, now) // wrong storage namespace for this database
	enhanced := WithPortableBackupEvidence(orgCtx)
	brief, err := service.ReadRecoveryStatus(enhanced, account, passing.ID, 24*time.Hour)
	backup := brief.Database.PortableBackup
	if err != nil || backup == nil || backup.State != "delivered_unverified" || backup.VerifiedLatest ||
		backup.LatestArchiveID != newArchive || backup.LastDeliveredAt == nil || !backup.LastDeliveredAt.Equal(now) ||
		backup.LastPassed == nil || backup.LastPassed.RunID != backupRun || backup.LastPassed.ArchiveID != oldArchive ||
		!backup.LastPassed.CheckedAt.Equal(oldVerification) || backup.LatestRun == nil || backup.LatestRun.RunID != backupRun || brief.Database.Status != "passed" {
		t.Fatalf("brief mixed backup deliveries, ownership, or drill evidence: %+v (%v)", backup, err)
	}
	report, err = service.ReadRecoveryReport(enhanced, org.ID, 24*time.Hour)
	if err != nil || len(report.Items) != 2 || report.Items[0].PortableBackup != nil ||
		report.Items[1].PortableBackup == nil || report.Items[1].PortableBackup.State != backup.State {
		t.Fatalf("fleet report did not project the same scoped backup evidence: %+v (%v)", report, err)
	}
	brief, err = service.ReadRecoveryStatus(orgCtx, account, passing.ID, 24*time.Hour)
	if err != nil || brief.Database.PortableBackup != nil {
		t.Fatalf("portable backup fields leaked into a recovery read without the preview: %+v (%v)", brief, err)
	}
	insertBackupRun(uuid.NewString(), account, newKey, now, now.Add(time.Second))
	brief, err = service.ReadRecoveryStatus(enhanced, account, passing.ID, 24*time.Hour)
	if err != nil || brief.Database.PortableBackup == nil || brief.Database.PortableBackup.State != "verified" ||
		!brief.Database.PortableBackup.VerifiedLatest || brief.Database.PortableBackup.LastPassed.ArchiveID != newArchive {
		t.Fatalf("passing verification did not cover the current delivery: %+v (%v)", brief.Database.PortableBackup, err)
	}

	cleanupRun := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
		(database_id,id,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,
		archive_key,manifest_sha256,delivered_at,created_at,state,error_code,cleanup_code)
		VALUES ($1,$2,$3,$4,$4,$5,$6,$7,$8,$9,$10,$11,'cleaning_up','archive_integrity_failed','target_cleanup_pending')`,
		passing.ID, cleanupRun, account, org.ID, bucketAccount, bucketApp, bucket, oldKey, sha, oldDelivery, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	brief, err = service.ReadRecoveryStatus(enhanced, account, passing.ID, 24*time.Hour)
	backup = brief.Database.PortableBackup
	if err != nil || backup == nil || backup.State != "cleanup_pending" || !backup.VerifiedLatest ||
		backup.LatestRun == nil || backup.LatestRun.CleanupCode != "target_cleanup_pending" ||
		backup.ReadOnlyAction(passing.ID, org.Slug).RunID != cleanupRun {
		t.Fatalf("older cleanup was hidden by a passing current delivery: %+v (%v)", backup, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_verifications
		SET state='failed', cleanup_code='', finished_at=created_at
		WHERE database_id=$1 AND id=$2`, passing.ID, cleanupRun); err != nil {
		t.Fatal(err)
	}
	failedCurrentRun := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
		(database_id,id,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,
		archive_key,manifest_sha256,delivered_at,created_at,state,error_code,finished_at)
		VALUES ($1,$2,$3,$4,$4,$5,$6,$7,$8,$9,$10,$11,'failed','archive_integrity_failed',$11)`,
		passing.ID, failedCurrentRun, account, org.ID, bucketAccount, bucketApp, bucket, newKey, sha, now, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	newestRun := uuid.NewString()
	insertBackupRun(newestRun, account, oldKey, oldDelivery, now.Add(4*time.Second))
	brief, err = service.ReadRecoveryStatus(enhanced, account, passing.ID, 24*time.Hour)
	backup = brief.Database.PortableBackup
	if err != nil || backup == nil || backup.State != "verification_failed" || backup.VerifiedLatest ||
		backup.LatestRun == nil || backup.LatestRun.RunID != newestRun ||
		backup.FailedRun == nil || backup.FailedRun.RunID != failedCurrentRun ||
		backup.ReadOnlyAction(passing.ID, org.Slug).RunID != failedCurrentRun {
		t.Fatalf("a later unrelated pass hid the current delivery's failure: %+v (%v)", backup, err)
	}

	personalReport, err := service.ReadRecoveryReport(WithOwnership(ctx, personal.OrgID, account), account, 24*time.Hour)
	if err != nil || len(personalReport.Items) != 1 || personalReport.Items[0].DatabaseID != personal.ID || personalReport.Items[0].Status != "missing" {
		t.Fatalf("personal report included shared inventory: %+v %v", personalReport, err)
	}

	// Both backup email flows select the earliest eligible owner of a shared organization.
	identities := state.NewPgStore(pool)
	var recipient string
	for i := range 3 {
		owner, err := identities.CreateAccount(ctx, uuid.NewString()+"@owner.test", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := pool.Exec(ctx, "UPDATE accounts SET email_verified_at=NULL WHERE id=$1", owner.ID); err != nil {
				t.Fatal(err)
			}
		} else if err := identities.MarkAccountEmailVerified(ctx, owner.ID); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			recipient = owner.Email
		}
		if _, err := pool.Exec(ctx, `INSERT INTO org_memberships (org_id, account_id, role, joined_at, access_revision)
			VALUES ($1, $2, 'owner', $3, nextval('org_memberships_access_revision_seq'))`, org.ID, owner.ID,
			createdAt.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.SetRecoveryAlertPolicy(orgCtx, org.ID, failing.ID, api.ManagedPostgresRecoveryAlertPolicy{
		MaxAgeSeconds: 24 * 60 * 60, BlockedAfterSeconds: 60,
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	alert, err := store.claimRecoveryAlertDelivery(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if notice, err := store.readRecoveryAlertOwner(ctx, alert); err != nil || notice.Email != recipient || notice.Organization != org.Slug {
		t.Fatalf("recovery alert selected the wrong owner: %+v %v", notice, err)
	}
	project, err := identities.CreateProject(ctx, state.Project{AccountID: account, OrgID: org.ID, Slug: "backup-recipients"})
	if err != nil {
		t.Fatal(err)
	}
	plan, lease := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `WITH change AS (
		INSERT INTO native_postgres_backup_schedule_changes
			(id, project_id, database_id, owner_id, org_id, expires_at, fingerprint, environment_ids, plan, receipt)
		VALUES ($1, $2, $3, $4, $5, $6, 'fixture', '{}', '{}', '{}') RETURNING id
	), first_run AS (
		INSERT INTO native_postgres_reviewed_backup_first_runs
			(plan_id, database_id, configuration_id, scheduled_at, state)
		SELECT id, $3, gen_random_uuid(), $6, 'delivery_failed' FROM change RETURNING plan_id
	)
	INSERT INTO native_postgres_reviewed_backup_notifications (plan_id, lease_token)
	SELECT plan_id, $7 FROM first_run`, plan, project.ID, passing.ID, account, org.ID, now, lease); err != nil {
		t.Fatal(err)
	}
	got, err := sqlc.New().GetProjectBackupScheduleFirstRunNotificationRecipient(ctx, pool, sqlc.GetProjectBackupScheduleFirstRunNotificationRecipientParams{
		PlanID: databaseNullableUUID(plan), Lease: databaseNullableUUID(lease),
	})
	if err != nil || got.Email != recipient || got.OrganizationSlug != org.Slug {
		t.Fatalf("first-run notification selected the wrong owner: %+v %v", got, err)
	}
}
