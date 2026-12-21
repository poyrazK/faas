//go:build !no_pg

package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDashboardPostgresRecoveryInbox(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	acct, store := *e.Acct(), *e.Store()
	if err := store.MarkAccountEmailVerified(ctx, acct.ID); err != nil {
		t.Fatal(err)
	}
	clock := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	provider := &restoreDrillAPIProvider{retentionSeconds: 3600, oldestRecoverable: clock.Add(-time.Minute)}
	service, _, _ := newRestoreDrillAPIService(t, *e.Pool(), provider, func() time.Time { return clock })
	(*e.S()).WithManagedPostgres(service, nil, nil, nil, nil, nil)
	reconciler, err := managedpostgres.NewReconciler(service, managedpostgres.ReconcilerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	create := func(ownerCtx context.Context, name string) managedpostgres.Database {
		t.Helper()
		db, err := service.Create(ownerCtx, managedpostgres.CreateRequest{
			AccountID: acct.ID, Name: name, Spec: graceTestSpec(managedpostgres.ClassDevelopment),
		})
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	alpha := create(ctx, "alpha")
	orders := create(ctx, "orders")
	org, err := store.CreateOrg(ctx, state.Org{Slug: "company", Name: "Company", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, acct.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	// Legacy shared databases use the creator's storage namespace.
	company := create(managedpostgres.WithOwnership(ctx, org.ID, org.ID), "company-database")
	missing := e.DoSession(t, "", http.MethodGet, "/dashboard/postgres?recovery="+orders.ID, nil, nil)
	if missing.Code != http.StatusOK || !strings.Contains(missing.Body.String(), "Plan the first restore drill") ||
		!strings.Contains(missing.Body.String(), "gregale postgres restore-drill-plan "+orders.ID+" --json") {
		t.Fatalf("missing first-drill recovery guidance: %d %s", missing.Code, missing.Body)
	}
	clock = clock.Add(20 * time.Second)
	drill := func(dbID, table string) string {
		t.Helper()
		req := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: clock.Add(-time.Second), ExpectTable: table}
		if _, created, err := service.StartRestoreDrill(ctx, acct.ID, dbID, req, nil); err != nil || !created {
			t.Fatalf("start drill: created=%t err=%v", created, err)
		}
		if err := reconciler.SweepRestoreDrills(ctx); err != nil {
			t.Fatal(err)
		}
		return req.RunID
	}
	drill(alpha.ID, "")
	if _, err := service.SetRecoveryAlertPolicy(ctx, acct.ID, orders.ID, api.ManagedPostgresRecoveryAlertPolicy{
		MaxAgeSeconds: 604800, BlockedAfterSeconds: 1800,
	}); err != nil {
		t.Fatal(err)
	}
	failed := drill(orders.ID, "public.missing")
	schedule, err := service.SetRestoreDrillSchedule(ctx, acct.ID, orders.ID, api.SetManagedPostgresRestoreDrillScheduleRequest{
		EverySeconds: 3600,
	})
	if err != nil || schedule.NextDueAt == nil {
		t.Fatalf("schedule restore drills: %+v %v", schedule, err)
	}
	if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.DeliverRecoveryAlerts(ctx, func(_ context.Context, notice managedpostgres.RecoveryAlertNotice) error {
		if notice.RunID != failed || notice.DatabaseID != orders.ID {
			t.Fatalf("unexpected recovery notice: %+v", notice)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	read := func(databaseID string) string {
		t.Helper()
		rec := e.DoSession(t, "", http.MethodGet, "/dashboard/postgres?recovery="+databaseID, nil, nil)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("dashboard response = %d cache=%q: %s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body)
		}
		return rec.Body.String()
	}
	row := func(body string, db managedpostgres.Database) int {
		t.Helper()
		pos := strings.Index(body, `href="/dashboard/postgres?recovery=`+db.ID+`#recovery-brief"`)
		if pos < 0 {
			t.Fatalf("recovery row for %s missing", db.Name)
		}
		return pos
	}
	body := read(orders.ID)
	if row(body, orders) > row(body, alpha) || !strings.Contains(body, "1 database needs restore drill attention.") ||
		!strings.Contains(body, "Recovery brief for orders") || !strings.Contains(body, "Open · sent") ||
		!strings.Contains(body, schedule.NextDueAt.UTC().Format("2006-01-02 15:04 UTC")) ||
		!strings.Contains(body, "gregale postgres restore-drill-status "+orders.ID+" "+failed+" --json") ||
		!strings.Contains(body, `id="copy-recovery-command"`) || strings.Contains(body, "PRIVATE_") {
		t.Fatalf("failed drill missing from the recovery inbox or brief: %s", body)
	}
	if body := read(company.ID); !strings.Contains(body, "This recovery brief is unavailable.") ||
		strings.Contains(body, company.ID) || strings.Contains(body, company.Name) {
		t.Fatalf("personal recovery dashboard exposed a shared database: %s", body)
	}
	clock = clock.Add(2 * time.Minute)
	passed := drill(orders.ID, "")
	if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	body = read(orders.ID)
	if row(body, alpha) > row(body, orders) || !strings.Contains(body, "0 databases need restore drill attention.") ||
		!strings.Contains(body, "Resolved · sent") || !strings.Contains(body, "<code>verified</code>") ||
		!strings.Contains(body, failed) || !strings.Contains(body, passed) || strings.Contains(body, `id="recovery-command"`) {
		t.Fatalf("passing drill did not clear attention and retain the resolved alert: %s", body)
	}
	oldArchive, newestArchive, backupRun := uuid.NewString(), uuid.NewString(), uuid.NewString()
	oldDelivery, oldCheck := clock.Add(-24*time.Hour), clock.Add(-23*time.Hour)
	latestDelivery := clock.Add(-time.Minute)
	destination, bucketApp := uuid.NewString(), uuid.NewString()
	hash := strings.Repeat("a", 64)
	oldKey := "postgres-backups/" + orders.ID + "/previous/" + oldArchive + ".dump"
	newKey := "postgres-backups/" + orders.ID + "/current/" + newestArchive + ".dump"
	pool := *e.Pool()
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_schedules
		(database_id,owner_id,org_id,bucket_account_id,bucket_app_id,bucket_id,utc_minute,next_run_at,retry_at,
		last_success_at,last_archive_key,last_manifest_archive_key,last_manifest_sha256,verification_policy_subject,verification_pending)
        VALUES ($1,$2,$3,$2::text::uuid,$4,$5,180,$6,$6,$7,$8,$8,$9,$2,true)`,
		orders.ID, orders.AccountID, orders.OrgID, bucketApp, destination, clock, latestDelivery, newKey, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
		(database_id,id,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,
		archive_key,manifest_sha256,delivered_at,created_at,state,checked_at,finished_at)
		VALUES ($1,$2,$3,$4,$3,$3::text::uuid,$5,$6,$7,$8,$9,$10,'passed',$10,$10)`,
		orders.ID, backupRun, orders.AccountID, orders.OrgID, bucketApp, destination, oldKey, hash, oldDelivery, oldCheck); err != nil {
		t.Fatal(err)
	}
	if body := read(orders.ID); !strings.Contains(body, "Delivery awaiting verification") ||
		!strings.Contains(body, "Verification queued") ||
		!strings.Contains(body, newestArchive) || !strings.Contains(body, oldArchive) || !strings.Contains(body, backupRun) ||
		!strings.Contains(body, oldCheck.UTC().Format("2006-01-02 15:04 UTC")) ||
		!strings.Contains(body, "gregale postgres backup status "+orders.ID+" --json") || strings.Contains(body, newKey) ||
		strings.Contains(body, destination) {
		t.Fatalf("dashboard did not retain the older receipt while showing the new delivery: %s", body)
	}
	rec := e.Do(t, http.MethodGet, "/v1/postgres/databases/"+orders.ID+"/restore-drill-runs/recovery-status", nil, nil)
	var brief api.ManagedPostgresRecoveryBrief
	err = json.Unmarshal(rec.Body.Bytes(), &brief)
	backup := brief.Database.PortableBackup
	if rec.Code != http.StatusOK || err != nil || brief.Database.Status != "passed" || backup == nil ||
		backup.State != "delivered_unverified" || backup.VerifiedLatest || backup.LatestArchiveID != newestArchive ||
		!backup.VerifyAfterDelivery || !backup.VerificationPending ||
		backup.LastPassed == nil || backup.LastPassed.RunID != backupRun || backup.LastPassed.ArchiveID != oldArchive ||
		backup.Action == nil || !slices.Equal(backup.Action.CommandArgs, []string{"gregale", "postgres", "backup", "status", orders.ID, "--json"}) ||
		strings.Contains(rec.Body.String(), destination) || strings.Contains(rec.Body.String(), newKey) {
		t.Fatalf("API recovery brief lost the scoped portable backup evidence: %d %s (%v)", rec.Code, rec.Body, err)
	}

	failedBackup := uuid.NewString()
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET verification_pending=false WHERE database_id=$1`, orders.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
        (database_id,id,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,
         archive_key,manifest_sha256,delivered_at,created_at,state,error_code,finished_at)
        VALUES ($1,$2,$3,$4,$3,$3::text::uuid,$5,$6,$7,$8,$9,$10,'failed','archive_restore_failed',$10)`,
		orders.ID, failedBackup, orders.AccountID, orders.OrgID, bucketApp, destination, newKey, hash, latestDelivery, clock); err != nil {
		t.Fatal(err)
	}
	grace := 1800
	if _, err := service.SetRecoveryAlertPolicy(ctx, acct.ID, orders.ID, api.ManagedPostgresRecoveryAlertPolicy{
		MaxAgeSeconds: 604800, BlockedAfterSeconds: 1800, BackupGraceSeconds: &grace,
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	command := "gregale postgres backup status " + orders.ID + " --run-id " + failedBackup + " --json"
	if body := read(orders.ID); !strings.Contains(body, "backup_verification_failed") || !strings.Contains(body, newestArchive) ||
		!strings.Contains(body, oldArchive) || !strings.Contains(body, command) {
		t.Fatalf("dashboard omitted the failed archive, older receipt or exact follow-up: %s", body)
	}
	rec = e.Do(t, http.MethodGet, "/v1/postgres/databases/"+orders.ID+"/restore-drill-runs/alerts", nil, nil)
	var alertView api.ManagedPostgresRecoveryAlerts
	if err := json.Unmarshal(rec.Body.Bytes(), &alertView); rec.Code != http.StatusOK || err != nil ||
		alertView.Policy == nil || alertView.Policy.BackupGraceSeconds == nil || *alertView.Policy.BackupGraceSeconds != grace ||
		len(alertView.Alerts) != 2 || alertView.Alerts[0].ArchiveID != newestArchive || alertView.Alerts[0].RunID != failedBackup ||
		alertView.Alerts[0].Action == nil || strings.Join(alertView.Alerts[0].Action.CommandArgs, " ") != command {
		t.Fatalf("alert endpoint did not return the scoped archive and command: %d %s (%v)", rec.Code, rec.Body, err)
	}

	server := *e.S()
	if err := server.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.WithCapabilityGate(nil) })
	rec = e.Do(t, http.MethodGet, "/v1/postgres/databases/"+orders.ID+"/restore-drill-runs/recovery-status", nil, nil)
	brief = api.ManagedPostgresRecoveryBrief{}
	if err := json.Unmarshal(rec.Body.Bytes(), &brief); rec.Code != http.StatusOK || err != nil ||
		brief.Database.Status != "passed" || brief.Database.PortableBackup != nil ||
		slices.ContainsFunc(brief.Database.Alerts, func(a api.ManagedPostgresRecoveryAlert) bool { return a.ArchiveID != "" }) {
		t.Fatalf("preview data appeared without native operations enabled: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if body := read(orders.ID); !strings.Contains(body, "Recovery brief for orders") || strings.Contains(body, newestArchive) {
		t.Fatalf("dashboard did not respect the native operations flag: %s", body)
	}

}
