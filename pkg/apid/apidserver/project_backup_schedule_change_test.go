//go:build !no_pg

package apidserver_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/webhook"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

func TestProjectBackupScheduleChangeHTTP(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	acct, store, pool := *e.Acct(), *e.Store(), *e.Pool()
	now := time.Now().UTC().Truncate(time.Microsecond)
	provider := &restoreDrillAPIProvider{retentionSeconds: 3600, oldestRecoverable: now.Add(-time.Hour)}
	service, catalog, registry := newRestoreDrillAPIService(t, pool, provider, time.Now)
	bindingService, err := managedpostgres.NewBindingService(registry, catalog, catalog, customRolesAPISink{}, managedpostgres.BindingServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	(*e.S()).WithManagedPostgres(service, nil, bindingService, nil, nil, nil)
	database, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "orders", Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
	if err != nil {
		t.Fatal(err)
	}
	exports, schedules, verifications, _ := startEnvironmentBackupRefreshWorkers(t, pool, database)
	e.EnableBackupRefreshForTest(t, exports, schedules, verifications)
	bucketProvider := &environmentBatchBucketProvider{}
	(*e.S()).WithObjectStorage(apidserver.ObjectRegistry(t, bucketProvider, bucketProvider, "external"))

	makeConsumer := func(projectSlug string) (state.ProjectEnvironment, state.App) {
		t.Helper()
		project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: projectSlug, ScanSource: state.ProjectScanSourceCompose})
		if err != nil {
			t.Fatal(err)
		}
		env, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "staging", Protected: true})
		if err != nil {
			t.Fatal(err)
		}
		app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: projectSlug + "-service",
			WorkloadName: "service", Type: state.AppTypeApp, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		if _, created, err := catalog.ReserveBinding(ctx, managedpostgres.Binding{
			ID: uuid.NewString(), AccountID: acct.ID, DatabaseID: database.ID, AppID: app.ID,
			Scope: env.Slug, EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite,
			State: managedpostgres.BindingStateProvisioning, CredentialGeneration: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil || !created {
			t.Fatalf("reserve binding: created=%t err=%v", created, err)
		}
		return env, app
	}
	env, app := makeConsumer("shop")
	setPolicy := func(seconds int64) {
		t.Helper()
		rec := e.Do(t, http.MethodPatch, "/v1/projects/shop/environments/staging", api.UpdateProjectEnvironmentRequest{PromotionBackupMaxAgeSeconds: &seconds}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("set policy: %d %s", rec.Code, rec.Body)
		}
	}
	setPolicy(86400)
	bucket := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/buckets", map[string]any{"name": "backups"}, nil), http.StatusCreated)
	deliver, verify := backupCheckEvidenceFixtureForBucket(ctx, t, pool, database, func() time.Time { return now }, app.ID, bucket.ID)
	archive := uuid.NewString()
	deliver(archive, now.Add(-time.Hour))
	verify(archive, "passed", now.Add(-2*time.Hour), now.Add(-time.Hour), now.Add(-59*time.Minute))
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET verification_policy_subject=owner_id WHERE database_id=$1`, database.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO native_postgres_backup_verifications
		(database_id,id,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,archive_key,
		 manifest_sha256,delivered_at,created_at,state,checked_at,finished_at,scheduled_at,schedule_configuration_id)
		SELECT s.database_id, gen_random_uuid(), s.owner_id, s.org_id, s.verification_policy_subject, s.bucket_account_id, s.bucket_app_id, s.bucket_id,
		       format('postgres-backups/%s/2026-12-01/%s.dump', s.database_id, gen_random_uuid()), repeat('a',64),
		       $2::timestamptz+interval '5 minutes', $2::timestamptz+interval '6 minutes', 'passed',
		       $2::timestamptz+interval '7 minutes', $2::timestamptz+make_interval(mins=>sample.minutes), $2, s.configuration_id
		FROM native_postgres_backup_schedules s CROSS JOIN (VALUES (25), (32), (40)) sample(minutes)
		WHERE s.database_id=$1`, database.ID, now.Add(-72*time.Hour)); err != nil {
		t.Fatal(err)
	}

	proposed := now.Add(2 * time.Hour).Truncate(time.Minute)
	if proposed.Format("15:04") == "03:00" {
		proposed = proposed.Add(time.Minute)
	}
	base := "/v1/projects/shop/backup-schedule-changes"
	request := api.PlanProjectBackupScheduleChangeRequest{Database: database.Name, DailyAtUTC: proposed.Format("15:04"), MinimumHeadroomSeconds: 1800}
	readRow := func() (string, string) {
		t.Helper()
		var snapshot, configuration string
		if err := pool.QueryRow(ctx, "SELECT to_jsonb(s)::text, configuration_id::text FROM native_postgres_backup_schedules s WHERE database_id=$1", database.ID).
			Scan(&snapshot, &configuration); err != nil {
			t.Fatal(err)
		}
		return snapshot, configuration
	}
	plan := func() api.ProjectBackupScheduleChangePlan {
		t.Helper()
		rec := e.Do(t, http.MethodPost, base+"/plan", request, nil)
		var out api.ProjectBackupScheduleChangePlan
		if err := json.Unmarshal(rec.Body.Bytes(), &out); rec.Code != http.StatusOK || err != nil ||
			out.ID == "" || out.BucketID != bucket.ID || out.BucketAppID != app.ID ||
			out.CurrentDailyAtUTC != "03:00" || !out.Impact.VerifyAfterDelivery ||
			len(out.Impact.Environments) != 1 || out.Impact.Environments[0].EnvironmentID != env.ID ||
			!out.Impact.ProposedNextRunAt.Equal(proposed) {
			t.Fatalf("schedule review: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return out
	}
	apply := func(id, name string, notify bool, destination *api.BackupScheduleFirstRunWebhookRef, headers map[string]string) (int, []byte) {
		rec := e.Do(t, http.MethodPost, base+"/"+id+"/apply", api.ApplyProjectBackupScheduleChangeRequest{
			Database: name, NotifyFirstRun: notify, FirstRunWebhook: destination,
		}, headers)
		return rec.Code, rec.Body.Bytes()
	}
	expectProblem := func(id, name string, headers map[string]string, status int, code string) {
		t.Helper()
		got, body := apply(id, name, false, nil, headers)
		var problem api.Problem
		if err := json.Unmarshal(body, &problem); got != status || err != nil || code != "" && problem.Code != code {
			t.Fatalf("apply expected %d %s, got %d %s (%v)", status, code, got, body, err)
		}
	}
	before, oldConfiguration := readRow()
	first := plan()
	expectProblem(first.ID, "some-other-db", nil, http.StatusNotFound, "")
	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, acct.ID, hash, "read-only-review", []string{api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}); err != nil {
		t.Fatal(err)
	}
	expectProblem(first.ID, database.Name, map[string]string{"Authorization": "Bearer " + token}, http.StatusForbidden, "")
	setPolicy(90000)
	expectProblem(first.ID, database.Name, nil, http.StatusConflict, "plan_stale")
	second := plan()
	outside, outsideApp := makeConsumer("billing")
	expectProblem(second.ID, database.Name, nil, http.StatusConflict, "scope_incomplete")
	if got, _ := readRow(); got != before {
		t.Fatal("planning or refusing a plan changed the existing schedule")
	}
	if _, err := pool.Exec(ctx, "UPDATE project_environments SET protected=false WHERE id=$1", outside.ID); err != nil {
		t.Fatal(err)
	}

	third := plan()
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("test-first-run-signing-secret")
	sealed, err := secretbox.SealBytes(identity.Recipient(), api.AppWebhookSecretNamespace, secret, 1024)
	if err != nil {
		t.Fatal(err)
	}
	makeWebhook := func(app state.App, url string) state.AppWebhook {
		t.Helper()
		hook, err := store.CreateAppWebhook(ctx, state.AppWebhook{
			AppID: app.ID, AccountID: app.AccountID, TargetURL: url, SecretSealed: sealed, Enabled: true,
			EventFilter: []string{api.PostgresBackupFirstRunWebhookEvent, api.PostgresBackupFirstRunOverdueWebhookEvent, api.PostgresBackupScheduleRecoveryWebhookEvent},
		})
		if err != nil {
			t.Fatal(err)
		}
		return hook
	}
	outsideHook := makeWebhook(outsideApp, "https://outside.example.test/first-run")
	outsideRef := api.BackupScheduleFirstRunWebhookRef{App: outsideApp.Slug, WebhookID: outsideHook.ID}
	if status, body := apply(third.ID, database.ID, false, &outsideRef, nil); status != http.StatusNotFound {
		t.Fatalf("apply allowed a receiver outside the project: %d %s", status, body)
	}
	hook := makeWebhook(app, "https://receiver.example.test/first-run")
	webhookRef := api.BackupScheduleFirstRunWebhookRef{App: app.Slug, WebhookID: hook.ID}
	compactRef := webhookRef
	compactRef.WebhookID = strings.ReplaceAll(hook.ID, "-", "")
	applyWithOverdue := func(overdueRef api.BackupScheduleFirstRunWebhookRef) (int, []byte) {
		rec := e.Do(t, http.MethodPost, base+"/"+third.ID+"/apply", api.ApplyProjectBackupScheduleChangeRequest{
			Database: database.ID, NotifyFirstRun: true, FirstRunWebhook: &compactRef, FirstRunOverdueWebhook: &overdueRef,
		}, nil)
		return rec.Code, rec.Body.Bytes()
	}
	relay := store.(state.ProjectBackupScheduleFirstRunWebhookStore)
	if _, err := pool.Exec(ctx, `UPDATE accounts SET email_verified_at=now() WHERE id=$1`, acct.ID); err != nil {
		t.Fatal(err)
	}
	mailer := &environmentBackupExpiryTestMailer{failOnce: true}
	*(*e.S()).Mailer() = mailer
	if status, body := applyWithOverdue(outsideRef); status != http.StatusNotFound {
		t.Fatalf("apply allowed an overdue receiver outside the project: %d %s", status, body)
	}
	type applyResult struct {
		status int
		body   []byte
	}
	var results [2]applyResult
	var workers sync.WaitGroup
	for i := range results {
		workers.Go(func() { results[i].status, results[i].body = applyWithOverdue(compactRef) })
	}
	workers.Wait()
	var receipt api.ProjectBackupScheduleChangeReceipt
	for _, result := range results {
		var next api.ProjectBackupScheduleChangeReceipt
		if err := json.Unmarshal(result.body, &next); result.status != http.StatusOK || err != nil ||
			next.PlanID != third.ID || next.DatabaseID != database.ID || next.Status != "applied" || !next.NextRunAt.Equal(proposed) || !next.NotifyFirstRun ||
			next.FirstRunWebhook == nil || *next.FirstRunWebhook != webhookRef ||
			next.FirstRunOverdueWebhook == nil || *next.FirstRunOverdueWebhook != webhookRef ||
			!receipt.AppliedAt.IsZero() && !reflect.DeepEqual(next, receipt) {
			t.Fatalf("schedule apply or retry: %d %s (%v)", result.status, result.body, err)
		}
		receipt = next
	}
	if status, body := applyWithOverdue(outsideRef); status != http.StatusConflict || !strings.Contains(string(body), "schedule_overdue_webhook_changed") {
		t.Fatalf("replayed apply changed its overdue receiver: %d %s", status, body)
	}
	if err := relay.RelayProjectBackupScheduleFirstRunOverdueWebhook(ctx, time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("overdue webhook queued before the deadline: %v", err)
	}
	var bucketID, subject, configuration string
	var nextRunAt time.Time
	if err := pool.QueryRow(ctx, `SELECT bucket_id::text, verification_policy_subject, configuration_id::text, next_run_at
		FROM native_postgres_backup_schedules WHERE database_id=$1`, database.ID).Scan(&bucketID, &subject, &configuration, &nextRunAt); err != nil {
		t.Fatal(err)
	}
	if bucketID != bucket.ID || subject != database.AccountID || configuration == oldConfiguration || !nextRunAt.Equal(proposed) {
		t.Fatalf("apply changed a reviewed setting or lost the new schedule: bucket=%s verify=%s config=%s next=%v", bucketID, subject, configuration, nextRunAt)
	}
	readFirstRun := func(planID, expected string) api.ProjectBackupScheduleFirstRun {
		t.Helper()
		rec := e.Do(t, http.MethodGet, base+"/"+planID+"/first-run?database="+database.Name, nil,
			map[string]string{"Authorization": "Bearer " + token})
		var result api.ProjectBackupScheduleFirstRun
		if err := json.Unmarshal(rec.Body.Bytes(), &result); rec.Code != http.StatusOK || err != nil ||
			result.Status != expected || result.HeadroomGate != result.GateOutcome() || result.PlanID != planID || result.ProjectID != env.ProjectID ||
			len(result.Environments) != 1 || result.Environments[0].EnvironmentID != env.ID {
			t.Fatalf("first run wanted %s: %d %s (%v)", expected, rec.Code, rec.Body, err)
		}
		return result
	}
	readFirstRun(first.ID, "not_applied")
	waiting := readFirstRun(third.ID, "scheduled")
	if waiting.ScheduleRevision != configuration || waiting.ScheduledAt == nil || !waiting.ScheduledAt.Equal(proposed) ||
		waiting.Notification == nil || waiting.Notification.Status != api.BackupScheduleNotificationWaiting ||
		waiting.WebhookDelivery == nil || waiting.WebhookDelivery.Status != api.BackupScheduleWebhookWaiting ||
		waiting.OverdueWebhookDelivery == nil || waiting.OverdueWebhookDelivery.Status != api.BackupScheduleWebhookWaiting {
		t.Fatalf("applied change did not pin its exact slot: %+v", waiting)
	}
	if diagnostic := waiting.PendingDiagnostics; diagnostic == nil || diagnostic.ReasonCode != api.BackupSchedulePendingScheduledStart ||
		diagnostic.PhaseSince == nil || !diagnostic.PhaseSince.Equal(receipt.AppliedAt) ||
		diagnostic.LastProgressCode != "plan_applied" || diagnostic.FollowUp == nil ||
		diagnostic.FollowUp.Code != "recheck_first_run" || diagnostic.FollowUp.APIPath != base+"/"+third.ID+"/first-run?database="+database.ID {
		t.Fatalf("scheduled diagnostics lost the reviewed plan: %+v", diagnostic)
	}
	sweep := (*e.S()).SweepBackupScheduleFirstRunNotifications
	sweep(ctx, time.Now())
	if err := relay.RelayProjectBackupScheduleFirstRunWebhook(ctx, time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("webhook relayed a nonterminal backup: %v", err)
	}
	if len(mailer.messages) != 0 {
		t.Fatal("the worker sent an email before the backup reached a final result")
	}
	if rec := e.Do(t, http.MethodGet, base+"/"+third.ID+"/first-run?database=unrelated", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("first run exposed evidence for a different database: %d %s", rec.Code, rec.Body)
	}

	// Move the fixture's due time into the past and claim the slot in one
	// transaction, before the background test workers can acquire its lease.
	due := now.Add(-time.Minute)
	runID := uuid.NewString()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `UPDATE native_postgres_reviewed_backup_first_runs SET scheduled_at=$2 WHERE plan_id=$1`, third.ID, due); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE native_postgres_backup_schedule_changes SET receipt=jsonb_set(receipt,'{next_run_at}',to_jsonb($2::timestamptz)) WHERE id=$1`, third.ID, due); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE native_postgres_backup_schedules
		SET next_run_at=$2, retry_at=$2, run_id=$3, run_deadline=clock_timestamp()+interval '3 hours',
		    lease_token=gen_random_uuid(), lease_until=clock_timestamp()+interval '17 minutes'
		WHERE database_id=$1`, database.ID, due, runID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if run := readFirstRun(third.ID, "delivering"); run.RunID != runID || run.StartedAt == nil || !run.ScheduledAt.Equal(due) {
		t.Fatalf("first run failed to record the claim: %+v", run)
	}
	if diagnostic := readFirstRun(third.ID, "delivering").PendingDiagnostics; diagnostic == nil ||
		diagnostic.ReasonCode != api.BackupSchedulePendingEvidenceUnavailable || diagnostic.LastProgressCode != "delivery_started" {
		t.Fatalf("delivery without an export claimed an unrecorded cause: %+v", diagnostic)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_exports
		(id,database_id,owner_id,org_id,generation,state,expires_at,lease_until,lease_token)
		SELECT $2::uuid,database_id,owner_id,org_id,1,'running',clock_timestamp()+interval '1 hour',
		    clock_timestamp()+interval '30 minutes',gen_random_uuid()
		FROM native_postgres_backup_schedules WHERE database_id=$1`, database.ID, runID); err != nil {
		t.Fatal(err)
	}
	if diagnostic := readFirstRun(third.ID, "delivering").PendingDiagnostics; diagnostic == nil ||
		diagnostic.ReasonCode != api.BackupSchedulePendingExportRunning || diagnostic.LastProgressCode != "export_created" {
		t.Fatalf("diagnostics did not find the pinned export: %+v", diagnostic)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_exports
		SET state='ready', lease_token=NULL, lease_until=NULL, manifest='{}', artifact_token=gen_random_uuid(),
		    expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, runID); err != nil {
		t.Fatal(err)
	}
	if diagnostic := readFirstRun(third.ID, "delivering").PendingDiagnostics; diagnostic == nil ||
		diagnostic.ReasonCode != api.BackupSchedulePendingArchiveReady || diagnostic.LastProgressCode != "export_created" {
		t.Fatalf("diagnostics lost the ready export before the delivery deadline: %+v", diagnostic)
	}
	archiveKey := "postgres-backups/" + database.ID + "/2026-12-03/" + runID + ".dump"
	deliverFirstRun := func(slot time.Time, key string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules
			SET run_id=NULL, run_deadline=NULL, lease_token=NULL, lease_until=NULL,
			    next_run_at=$4, retry_at=$4, last_success_at=clock_timestamp(), last_archive_key=$3,
			    last_manifest_archive_key=$3, last_manifest_sha256=repeat('a',64),
			    last_scheduled_archive_key=$3, last_scheduled_at=$2, last_scheduled_configuration_id=configuration_id
			WHERE database_id=$1`, database.ID, slot, key, slot.Add(24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	deliverFirstRun(due, archiveKey)
	delivered := readFirstRun(third.ID, "awaiting_verification")
	if delivered.DeliveredAt == nil {
		t.Fatalf("first delivery lost its timestamp: %+v", delivered)
	}
	insertVerification := func(id, revision, key, outcome string, slot time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
			(database_id, id, owner_id, org_id, policy_subject, bucket_account_id, bucket_app_id, bucket_id,
			 archive_key, manifest_sha256, delivered_at, state, retry_at, checked_at, finished_at, scheduled_at, schedule_configuration_id, error_code)
			SELECT database_id,$2,owner_id,org_id,verification_policy_subject,bucket_account_id,bucket_app_id,bucket_id,
			       $3,repeat('a',64),last_success_at,$4,'infinity'::timestamptz,
			       CASE WHEN $4='passed' THEN clock_timestamp() END,
			       CASE WHEN $4 IN ('passed','failed') THEN clock_timestamp() END,$5,$6,
			       CASE WHEN $4='failed' THEN 'restore_failed' ELSE '' END
			FROM native_postgres_backup_schedules WHERE database_id=$1`, database.ID, id, key, outcome, slot, revision); err != nil {
			t.Fatal(err)
		}
	}
	if delivered.PendingDiagnostics == nil || delivered.PendingDiagnostics.PhaseSince == nil ||
		!delivered.PendingDiagnostics.PhaseSince.Equal(*delivered.DeliveredAt) || delivered.PendingDiagnostics.LastProgressCode != "archive_delivered" {
		t.Fatalf("waiting verification lost its delivery progress: %+v", delivered.PendingDiagnostics)
	}
	occupant := uuid.NewString()
	insertVerification(occupant, uuid.NewString(), archiveKey, "queued", due)
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET verification_pending=true WHERE database_id=$1`, database.ID); err != nil {
		t.Fatal(err)
	}
	if diagnostic := readFirstRun(third.ID, "awaiting_verification").PendingDiagnostics; diagnostic == nil ||
		diagnostic.ReasonCode != api.BackupSchedulePendingVerificationOccupied || diagnostic.FollowUp == nil ||
		diagnostic.FollowUp.Code != "recheck_first_run" {
		t.Fatalf("waiting first run lost its occupied verification slot: %+v", diagnostic)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET verification_pending=false WHERE database_id=$1`, database.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_verifications
		SET state='passed', checked_at=clock_timestamp(), finished_at=clock_timestamp()
		WHERE database_id=$1 AND id=$2`, database.ID, occupant); err != nil {
		t.Fatal(err)
	}
	insertVerification(uuid.NewString(), configuration, archiveKey, "passed", due.Add(24*time.Hour))
	readFirstRun(third.ID, "awaiting_verification")
	verificationID := uuid.NewString()
	insertVerification(verificationID, configuration, archiveKey, "queued", due)
	verifying := readFirstRun(third.ID, "verifying")
	if verifying.VerificationRunID != verificationID {
		t.Fatalf("did not follow exact verification: %+v", verifying)
	}
	if diagnostic := verifying.PendingDiagnostics; diagnostic == nil || diagnostic.ReasonCode != api.BackupSchedulePendingVerificationQueued ||
		diagnostic.PhaseSince == nil || diagnostic.LastProgressCode != "verification_admitted" ||
		diagnostic.NextRetryAt != nil || diagnostic.FollowUp == nil ||
		diagnostic.FollowUp.APIPath != "/v1/postgres/databases/"+database.ID+"/backup-verifications/"+verificationID {
		t.Fatalf("verification diagnostics did not point to its exact queued run: %+v", diagnostic)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_verifications
		SET state='passed', checked_at=clock_timestamp(), finished_at=clock_timestamp()
		WHERE database_id=$1 AND id=$2`, database.ID, verificationID); err != nil {
		t.Fatal(err)
	}
	finished := readFirstRun(third.ID, "met_headroom")
	if finished.PendingDiagnostics != nil || finished.CompletedAt == nil || finished.LimitingEnvironmentID != env.ID || finished.MinimumActualHeadroomSeconds == nil ||
		*finished.MinimumActualHeadroomSeconds != third.Impact.Environments[0].FreshUntil.Sub(*finished.CompletedAt).Seconds() {
		t.Fatalf("first run lost its reviewed margin: %+v", finished)
	}
	if finished.Notification == nil || finished.Notification.Status != api.BackupScheduleNotificationQueued {
		t.Fatalf("verified first-run email was not queued: %+v", finished.Notification)
	}
	if finished.WebhookDelivery == nil || finished.WebhookDelivery.Status != api.BackupScheduleWebhookQueued {
		t.Fatalf("verified first-run webhook was not queued: %+v", finished.WebhookDelivery)
	}
	if err := relay.RelayProjectBackupScheduleFirstRunWebhook(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := relay.RelayProjectBackupScheduleFirstRunWebhook(ctx, time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("the terminal result was relayed more than once: %v", err)
	}
	pending := readFirstRun(third.ID, "met_headroom").WebhookDelivery
	if pending == nil || pending.Status != api.BackupScheduleWebhookPending || pending.DeliveryID == "" {
		t.Fatalf("first-run delivery was not visible: %+v", pending)
	}
	recorded, err := store.AppWebhookDeliveryByID(ctx, pending.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	guard := store.(state.ProjectBackupScheduleFirstRunWebhookDeliveryGuard)
	changedHook := hook
	changedHook.TargetURL = "https://different.example.test/first-run"
	if allowed, err := guard.ProjectBackupScheduleFirstRunWebhookDeliveryAllowed(ctx, recorded, changedHook); err != nil || allowed {
		t.Fatalf("dispatcher guard allowed a changed receiver: %t (%v)", allowed, err)
	}
	deliverPostgresFirstRunWebhook(t, store, identity, secret, hook, pending.DeliveryID,
		base+"/"+third.ID+"/first-run?database="+database.ID, finished)
	succeeded := readFirstRun(third.ID, "met_headroom").WebhookDelivery
	if succeeded == nil || succeeded.Status != api.BackupScheduleWebhookSucceeded || succeeded.DeliveredAt == nil ||
		succeeded.DeliveryID != pending.DeliveryID {
		t.Fatalf("first-run acknowledgment was not visible: %+v", succeeded)
	}
	sweepAt := time.Now().UTC()
	sweep(ctx, sweepAt)
	sweep(ctx, sweepAt)
	if queued := readFirstRun(third.ID, "met_headroom").Notification; queued == nil ||
		queued.Status != api.BackupScheduleNotificationQueued || len(mailer.messages) != 1 {
		t.Fatalf("mail failure did not back off: receipt=%+v attempts=%d", queued, len(mailer.messages))
	}
	sweep(ctx, sweepAt.Add(2*time.Minute))
	sweep(ctx, sweepAt.Add(4*time.Minute))
	if sent := readFirstRun(third.ID, "met_headroom").Notification; sent == nil ||
		sent.Status != api.BackupScheduleNotificationSent || sent.SentAt == nil || len(mailer.messages) != 2 {
		t.Fatalf("mail retry did not settle once: receipt=%+v attempts=%d", sent, len(mailer.messages))
	}
	message := mailer.messages[1]
	if len(message.To) != 1 || message.To[0] != acct.Email || message.MessageID == "" || message.MessageID != mailer.messages[0].MessageID ||
		!strings.Contains(message.TextBody, "Headroom gate: passed") || !strings.Contains(message.TextBody, "Limiting environment: staging") ||
		!strings.Contains(message.TextBody, "Measured headroom:") || !strings.Contains(message.TextBody, "--check-plan "+third.ID) {
		t.Fatalf("mail omitted the result or retry identity: %+v", message)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM native_postgres_backup_verifications WHERE database_id=$1 AND id=$2`, database.ID, verificationID); err != nil {
		t.Fatal(err)
	}
	if history := readFirstRun(third.ID, "met_headroom"); history.VerificationRunID != verificationID || !history.CompletedAt.Equal(*finished.CompletedAt) {
		t.Fatalf("pruning a verification changed the first-run result: %+v", history)
	}
	issuesPath := "/v1/projects/shop/backup-schedule-issues"
	issueAuth := map[string]string{"Authorization": "Bearer " + token}
	readIssues := func(query string) api.ProjectBackupScheduleIssuePage {
		t.Helper()
		rec := e.Do(t, http.MethodGet, issuesPath+query, nil, issueAuth)
		var page api.ProjectBackupScheduleIssuePage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); rec.Code != http.StatusOK || err != nil ||
			page.ProjectID != env.ProjectID || page.Project != "shop" || !page.CoverageComplete || page.Items == nil ||
			rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("read backup schedule issues: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return page
	}
	if issues := readIssues(""); len(issues.Items) != 0 || issues.NextCursor != "" {
		t.Fatalf("verified passing schedule appeared in issues: %+v", issues)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_reviewed_backup_first_runs SET scheduled_at=$2 WHERE plan_id=$1`,
		third.ID, due.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if unavailable := readIssues(""); len(unavailable.Items) != 1 || unavailable.Items[0].PlanID != third.ID ||
		unavailable.Items[0].FirstRunStatus != "tracking_unavailable" ||
		unavailable.Items[0].HeadroomGate != api.BackupScheduleHeadroomUnavailable ||
		unavailable.Items[0].ScheduleRevision != configuration {
		t.Fatalf("issues lost unavailable evidence on a current revision: %+v", unavailable)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_reviewed_backup_first_runs SET scheduled_at=$2 WHERE plan_id=$1`, third.ID, due); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_reviewed_backup_first_runs SET completed_at=$2 WHERE plan_id=$1`,
		third.ID, third.Impact.Environments[0].FreshUntil); err != nil {
		t.Fatal(err)
	}
	missed := readFirstRun(third.ID, "missed_headroom")
	if action := missed.FollowUp; action == nil || action.Code != "preview_earlier_backup_schedule" ||
		action.MCPArgs == nil || action.MCPArgs.MinimumHeadroomSeconds != third.MinimumHeadroomSeconds ||
		!slices.Equal(action.MCPArgs.EnvironmentIDs, []string{env.ID}) {
		t.Fatalf("missed headroom lost the reviewed recovery window: %+v", action)
	}

	historyIDs := []string{third.ID}
	readHistory := func(path string) api.ProjectBackupScheduleHistoryPage {
		t.Helper()
		rec := e.Do(t, http.MethodGet, path, nil, map[string]string{"Authorization": "Bearer " + token})
		var page api.ProjectBackupScheduleHistoryPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); rec.Code != http.StatusOK || err != nil ||
			page.ProjectID != env.ProjectID || page.Project != "shop" || !page.CoverageComplete || page.Items == nil ||
			rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("read backup schedule history: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return page
	}
	historyPath := base + "?database=" + database.Name
	active := readHistory(historyPath)
	if len(active.Items) != 1 || active.NextCursor != "" {
		t.Fatalf("history must contain only the applied plan: %+v", active)
	}
	entry := active.Items[0]
	if entry.PlanID != third.ID || entry.ScheduleRevision != configuration || entry.RevisionStatus != api.BackupScheduleRevisionActive ||
		entry.PreviousDailyAtUTC != third.CurrentDailyAtUTC || entry.DailyAtUTC != receipt.DailyAtUTC || !entry.AppliedAt.Equal(receipt.AppliedAt) ||
		entry.FirstRunStatus != "missed_headroom" || entry.HeadroomGate != api.BackupScheduleHeadroomFailed ||
		entry.FirstRun.APIPath != base+"/"+third.ID+"/first-run?database="+database.ID ||
		!slices.Contains(entry.FirstRun.CommandArgs, third.ID) {
		t.Fatalf("history lost the exact plan evidence: %+v", entry)
	}

	pendingDB, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "customers", Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
	if err != nil {
		t.Fatal(err)
	}
	pendingPlan := third
	pendingPlan.ID, pendingPlan.Impact.DatabaseID, pendingPlan.Impact.DatabaseName = uuid.NewString(), pendingDB.ID, pendingDB.Name
	pendingReceipt := receipt
	pendingReceipt.PlanID, pendingReceipt.DatabaseID, pendingReceipt.Database = pendingPlan.ID, pendingDB.ID, pendingDB.Name
	pendingReceipt.AppliedAt, pendingReceipt.NextRunAt = receipt.AppliedAt.Add(time.Second), proposed
	pendingReceipt.NotifyFirstRun, pendingReceipt.FirstRunWebhook = false, nil
	pendingRevision := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_schedules
		(database_id, owner_id, org_id, bucket_account_id, bucket_app_id, bucket_id, utc_minute, next_run_at, retry_at, configuration_id)
		SELECT $2::uuid, owner_id, org_id, bucket_account_id, bucket_app_id, bucket_id, utc_minute, $3::timestamptz, $3::timestamptz, $4::uuid
		FROM native_postgres_backup_schedules WHERE database_id=$1`, database.ID, pendingDB.ID, proposed, pendingRevision); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_schedule_changes
		(id, project_id, database_id, owner_id, org_id, expires_at, fingerprint, plan, receipt, environment_ids)
		VALUES ($1,$2,$3,$4,$5,$6,'pending-fixture',$7,$8,'{}')`,
		pendingPlan.ID, env.ProjectID, pendingDB.ID, acct.ID, pendingDB.OrgID, pendingPlan.ExpiresAt, pendingPlan, pendingReceipt); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_reviewed_backup_first_runs (plan_id, database_id, configuration_id, scheduled_at)
		VALUES ($1,$2,$3,$4)`, pendingPlan.ID, pendingDB.ID, pendingRevision, proposed); err != nil {
		t.Fatal(err)
	}
	empty := readIssues("?limit=1")
	if len(empty.Items) != 0 || empty.NextCursor == "" {
		t.Fatalf("pending schedule should leave an empty page with a cursor: %+v", empty)
	}
	// Move the reviewed freshness deadline into the past while the pinned slot stays scheduled.
	expiry := now.Add(-10 * time.Minute)
	pendingPlan.Impact.Environments = slices.Clone(pendingPlan.Impact.Environments)
	pendingPlan.Impact.Environments[0].FreshUntil = &expiry
	deadline := expiry.Add(-time.Duration(pendingPlan.MinimumHeadroomSeconds) * time.Second)
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedule_changes SET plan=$2 WHERE id=$1`, pendingPlan.ID, pendingPlan); err != nil {
		t.Fatal(err)
	}
	overdue := readIssues("?limit=1")
	if len(overdue.Items) != 1 || overdue.NextCursor != empty.NextCursor {
		t.Fatalf("overdue schedule lost its issue or continuation: %+v", overdue)
	}
	overdueItem := overdue.Items[0]
	if overdueItem.PlanID != pendingPlan.ID || overdueItem.IssueCode != api.BackupScheduleIssueFirstRunOverdue ||
		overdueItem.FirstRunStatus != "scheduled" || overdueItem.HeadroomGate != api.BackupScheduleHeadroomPending ||
		overdueItem.DeadlineAt == nil || !overdueItem.DeadlineAt.Equal(deadline) || overdueItem.ObservedAt == nil ||
		!overdueItem.ObservedAt.After(deadline) || overdueItem.LimitingEnvironmentID != env.ID ||
		overdueItem.FirstRun.APIPath != base+"/"+pendingPlan.ID+"/first-run?database="+pendingDB.ID {
		t.Fatalf("overdue issue lost its reviewed deadline or exact plan: %+v", overdueItem)
	}
	if overdueItem.PendingDiagnostics != nil || overdueItem.FollowUp != nil || overdueItem.ScheduledAt != nil {
		t.Fatalf("issues returned unrequested diagnostics: %+v", overdueItem)
	}
	diagnosed := readIssues("?limit=2&diagnose=true")
	if len(diagnosed.Items) != 2 || diagnosed.NextCursor != "" {
		t.Fatalf("diagnosed page lost its two current issues: %+v", diagnosed)
	}
	pendingIssue, terminalIssue := diagnosed.Items[0], diagnosed.Items[1]
	if diagnostic := pendingIssue.PendingDiagnostics; pendingIssue.PlanID != pendingPlan.ID || diagnostic == nil ||
		diagnostic.ReasonCode != api.BackupSchedulePendingScheduledStart || pendingIssue.ObservedAt == nil ||
		!diagnostic.ObservedAt.Equal(*pendingIssue.ObservedAt) || diagnostic.FollowUp == nil ||
		diagnostic.FollowUp.APIPath != overdueItem.FirstRun.APIPath || pendingIssue.FollowUp != nil {
		t.Fatalf("diagnosed pending issue lost its exact evidence: %+v", pendingIssue)
	}
	if terminalIssue.PlanID != third.ID || terminalIssue.PendingDiagnostics != nil ||
		terminalIssue.FollowUp == nil || !reflect.DeepEqual(terminalIssue.FollowUp, missed.FollowUp) {
		t.Fatalf("diagnosed terminal issue lost its recovery follow-up: %+v", terminalIssue)
	}
	if invalid := e.Do(t, http.MethodGet, issuesPath+"?diagnose=true&diagnose=false", nil, issueAuth); invalid.Code != http.StatusBadRequest {
		t.Fatalf("issues accepted ambiguous diagnostic input: %d %s", invalid.Code, invalid.Body)
	}
	rec := e.Do(t, http.MethodGet, overdueItem.FirstRun.APIPath, nil, issueAuth)
	var stillScheduled api.ProjectBackupScheduleFirstRun
	if err := json.Unmarshal(rec.Body.Bytes(), &stillScheduled); rec.Code != http.StatusOK || err != nil ||
		stillScheduled.Status != "scheduled" || stillScheduled.HeadroomGate != api.BackupScheduleHeadroomPending {
		t.Fatalf("deadline observation changed the exact first-run verdict: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return state.QueueProjectBackupScheduleFirstRunOverdueWebhook(ctx, tx, pendingDB.OrgID, pendingReceipt, pendingPlan,
			state.ProjectBackupScheduleFirstRunWebhookTarget{
				AppID: app.ID, WebhookID: hook.ID, ReceiverSHA256: sha256.Sum256([]byte(hook.TargetURL)),
			})
	}); err != nil {
		t.Fatal(err)
	}
	observed := time.Now().UTC().Truncate(time.Microsecond)
	if err := relay.RelayProjectBackupScheduleFirstRunOverdueWebhook(ctx, observed); err != nil {
		t.Fatal(err)
	}
	if err := relay.RelayProjectBackupScheduleFirstRunOverdueWebhook(ctx, observed); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("overdue webhook relay queued a second event: %v", err)
	}
	readOverdueDelivery := func() api.BackupScheduleFirstRunWebhookDelivery {
		t.Helper()
		response := e.Do(t, http.MethodGet, overdueItem.FirstRun.APIPath, nil, issueAuth)
		var run api.ProjectBackupScheduleFirstRun
		if err := json.Unmarshal(response.Body.Bytes(), &run); response.Code != http.StatusOK || err != nil || run.OverdueWebhookDelivery == nil {
			t.Fatalf("first-run check lost the overdue webhook receipt: %d %s (%v)", response.Code, response.Body, err)
		}
		return *run.OverdueWebhookDelivery
	}
	queuedOverdue := readOverdueDelivery()
	if queuedOverdue.Status != api.BackupScheduleWebhookPending || queuedOverdue.Attempt != 0 || queuedOverdue.DeliveryID == "" {
		t.Fatalf("overdue webhook receipt disagreed with the outbox: %+v", queuedOverdue)
	}
	outboxRow, err := store.AppWebhookDeliveryByID(ctx, queuedOverdue.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	overdueGuard := store.(state.ProjectBackupScheduleFirstRunWebhookDeliveryGuard)
	const updateTrackedState = `UPDATE native_postgres_reviewed_backup_first_runs SET state=$2 WHERE plan_id=$1`
	if _, err := pool.Exec(ctx, updateTrackedState, pendingPlan.ID, "delivery_failed"); err != nil {
		t.Fatal(err)
	}
	if allowed, err := overdueGuard.ProjectBackupScheduleFirstRunWebhookDeliveryAllowed(ctx, outboxRow, hook); err != nil || allowed {
		t.Fatalf("overdue dispatcher allowed a terminal first run: allowed=%t err=%v", allowed, err)
	}
	if _, err := pool.Exec(ctx, updateTrackedState, pendingPlan.ID, "scheduled"); err != nil {
		t.Fatal(err)
	}
	deliverSignedPostgresFirstRunWebhook(ctx, t, store, identity, secret, hook, queuedOverdue.DeliveryID, func(event string, raw json.RawMessage) {
		var data api.PostgresBackupFirstRunOverdueWebhookPayload
		expectedEventID := uuid.NewSHA1(uuid.MustParse(pendingPlan.ID), []byte(api.PostgresBackupFirstRunOverdueWebhookEvent)).String()
		if err := json.Unmarshal(raw, &data); err != nil || event != api.PostgresBackupFirstRunOverdueWebhookEvent ||
			data.EventID != expectedEventID || data.PlanID != pendingPlan.ID || data.DatabaseID != pendingDB.ID ||
			data.ProjectID != env.ProjectID || data.Status != "scheduled" || data.HeadroomGate != api.BackupScheduleHeadroomPending ||
			data.CheckPath != overdueItem.FirstRun.APIPath || data.IssueCode != api.BackupScheduleIssueFirstRunOverdue ||
			!data.DeadlineAt.Equal(deadline) || !data.ObservedAt.Equal(observed) || data.LimitingEnvironmentID != env.ID {
			t.Errorf("unexpected overdue webhook payload: %+v (%v)", data, err)
		}
	})
	if delivered := readOverdueDelivery(); delivered.Status != api.BackupScheduleWebhookSucceeded ||
		delivered.DeliveryID != queuedOverdue.DeliveryID || delivered.Attempt != 2 || delivered.DeliveredAt == nil {
		t.Fatalf("overdue webhook check lost the signed retry receipt: %+v", delivered)
	}
	if other := e.Do(t, http.MethodGet, "/v1/projects/billing/backup-schedule-issues?cursor="+url.QueryEscape(empty.NextCursor),
		nil, issueAuth); other.Code != http.StatusBadRequest {
		t.Fatalf("issues cursor crossed project scope: %d %s", other.Code, other.Body)
	}
	if other := e.Do(t, http.MethodGet, "/v1/projects/billing/backup-schedule-issues",
		nil, issueAuth); other.Code != http.StatusOK || !strings.Contains(other.Body.String(), `"items":[]`) {
		t.Fatalf("issues exposed cross-project evidence: %d %s", other.Code, other.Body)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET configuration_id=gen_random_uuid() WHERE database_id=$1`, pendingDB.ID); err != nil {
		t.Fatal(err)
	}
	reported := readIssues("?limit=1&diagnose=true&cursor=" + url.QueryEscape(empty.NextCursor))
	if len(reported.Items) != 1 || reported.NextCursor != "" || reported.Items[0].PlanID != missed.PlanID ||
		reported.Items[0].HeadroomGate != missed.HeadroomGate || reported.Items[0].FirstRunStatus != missed.Status ||
		!reflect.DeepEqual(reported.Items[0].FirstRun, entry.FirstRun) ||
		!reflect.DeepEqual(reported.Items[0].FollowUp, missed.FollowUp) {
		t.Fatalf("issues lost the exact failure after the cursor revision changed: %+v", reported)
	}

	readRecovery := func(t *testing.T, id, reason string) api.ProjectBackupScheduleRecoveryPreview {
		t.Helper()
		path := base + "/" + id + "/recovery-preview?database=" + database.ID
		res := e.Do(t, http.MethodGet, path, nil, nil)
		var preview api.ProjectBackupScheduleRecoveryPreview
		if err := json.Unmarshal(res.Body.Bytes(), &preview); res.Code != http.StatusOK || err != nil ||
			res.Header().Get("Cache-Control") != "no-store" || preview.PlanID != id || preview.DatabaseID != database.ID ||
			preview.ReasonCode != reason || preview.FirstRun.APIPath != base+"/"+id+"/first-run?database="+database.ID {
			t.Fatalf("recovery preview %s: %d %s (%v)", reason, res.Code, res.Body, err)
		}
		if reason != api.BackupScheduleRecoveryRefreshReady && (preview.RefreshPlan != nil || preview.Approval != nil) {
			t.Fatalf("blocked preview exposed approval: %+v", preview)
		}
		return preview
	}
	if blocked := readRecovery(t, third.ID, api.BackupScheduleRecoveryFirstRunNotRetryable); blocked.Status != api.BackupScheduleRecoveryBlocked {
		t.Fatalf("a headroom result should block refresh approval: %+v", blocked)
	}
	var failedDeliveryPlan string
	var linkedApproval *api.ProjectBackupScheduleRecoveryApproval
	readRecoveryStatus := func(t *testing.T, plan, expected string) api.ProjectBackupScheduleRecoveryStatus {
		t.Helper()
		path := base + "/" + plan + "/recovery-status?database=" + database.ID
		res := e.Do(t, http.MethodGet, path, nil, issueAuth)
		var status api.ProjectBackupScheduleRecoveryStatus
		if err := json.Unmarshal(res.Body.Bytes(), &status); res.Code != http.StatusOK || err != nil ||
			status.PlanID != plan || status.DatabaseID != database.ID || status.Recovery.Status != expected ||
			status.FirstRunStatus != "delivery_failed" || res.Header().Get("Cache-Control") != "no-store" ||
			len(status.PromotionChecks) != 1 || status.PromotionChecks[0].EnvironmentID != env.ID {
			t.Fatalf("recovery status %s: %d %s (%v)", expected, res.Code, res.Body, err)
		}
		return status
	}
	readRecoveryStep := func(t *testing.T, plan, status, code, path string, auth map[string]string) {
		t.Helper()
		rec := e.Do(t, http.MethodGet, base+"/"+plan+"/first-run?database="+database.ID, nil, auth)
		var run api.ProjectBackupScheduleFirstRun
		if err := json.Unmarshal(rec.Body.Bytes(), &run); rec.Code != http.StatusOK || err != nil ||
			run.Recovery == nil || run.Recovery.Status != status ||
			run.FollowUp == nil || run.FollowUp.Code == "plan_backup_refresh" {
			t.Fatalf("first-run recovery evidence: %d %s (%v)", rec.Code, rec.Body, err)
		}
		if code == "" {
			if run.RecoveryNextStep != nil {
				t.Fatalf("read-only caller received a preview action: %+v", run.RecoveryNextStep)
			}
			return
		}
		step := run.RecoveryNextStep
		if step == nil || step.Code != code || step.APIPath != base+"/"+plan+path || step.MCPArgs == nil ||
			step.MCPArgs.PlanID != plan || step.MCPArgs.Database != database.ID || step.MCPArgs.Project != "shop" ||
			step.MCPArgs.CheckPromotion != (code == api.BackupScheduleRecoveryRecheckStep) ||
			slices.Contains(step.CommandArgs, "--yes") {
			t.Fatalf("first-run action did not target the exact read: %+v", step)
		}
	}
	approveRecovery := func(t *testing.T, approval api.ProjectBackupScheduleRecoveryApproval) api.ProjectBackupScheduleRecoveryStatus {
		t.Helper()
		res := e.Do(t, http.MethodPost, approval.APIPath, approval.Request, nil)
		var status api.ProjectBackupScheduleRecoveryStatus
		if err := json.Unmarshal(res.Body.Bytes(), &status); res.Code != http.StatusAccepted || err != nil ||
			status.Recovery.OperationID != approval.OperationID || status.PlanID != failedDeliveryPlan {
			t.Fatalf("approve recovery: %d %s (%v)", res.Code, res.Body, err)
		}
		return status
	}
	// Seed additional reviewed slots to exercise the scheduler's terminal
	// transitions without waiting for new comparable verification history.
	for _, outcome := range []string{"delivery_failed", "verification_failed", "verification_unavailable", "superseded"} {
		t.Run(outcome, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx) //nolint:errcheck
			id, revision, runID := uuid.NewString(), uuid.NewString(), uuid.NewString()
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := tx.Exec(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			historyIDs = append(historyIDs, id)
			fixture := third
			fixture.ID = id
			storedReceipt := receipt
			storedReceipt.PlanID, storedReceipt.NextRunAt = id, due
			storedReceipt.NotifyFirstRun = outcome != "verification_failed"
			storedReceipt.FirstRunWebhook = nil
			if outcome == "superseded" {
				storedReceipt.FirstRunWebhook = &webhookRef
			}
			exec(`INSERT INTO native_postgres_backup_schedule_changes
				(id, project_id, database_id, owner_id, org_id, expires_at, fingerprint, plan, receipt, environment_ids)
				VALUES ($1,$2,$3,$4,$5,$6,'fixture',$7,$8,'{}')`,
				id, env.ProjectID, database.ID, acct.ID, database.OrgID, fixture.ExpiresAt, fixture, storedReceipt)
			if err := state.StartProjectBackupScheduleFirstRunTracking(ctx, tx, storedReceipt, revision); err != nil {
				t.Fatal(err)
			}
			if storedReceipt.FirstRunWebhook != nil {
				target := state.ProjectBackupScheduleFirstRunWebhookTarget{
					AppID: app.ID, WebhookID: hook.ID, ReceiverSHA256: sha256.Sum256([]byte(hook.TargetURL)),
				}
				if err := state.QueueProjectBackupScheduleFirstRunWebhook(ctx, tx, database.OrgID, storedReceipt, target); err != nil {
					t.Fatal(err)
				}
			}
			exec(`UPDATE native_postgres_backup_schedules
				SET configuration_id=$2, next_run_at=$3, retry_at=$3, run_id=$4, run_deadline=clock_timestamp()+interval '3 hours',
				    lease_token=gen_random_uuid(), lease_until=clock_timestamp()+interval '17 minutes'
				WHERE database_id=$1`, database.ID, revision, due, runID)
			key := "postgres-backups/" + database.ID + "/2026-12-03/" + runID + ".dump"
			switch outcome {
			case "superseded":
				exec(`UPDATE native_postgres_backup_schedules SET configuration_id=gen_random_uuid(), next_run_at=$2, retry_at=$2,
					run_id=NULL, run_deadline=NULL, lease_token=NULL, lease_until=NULL WHERE database_id=$1`, database.ID, due.Add(time.Hour))
			case "delivery_failed":
				exec(`UPDATE native_postgres_backup_schedules SET run_id=NULL, run_deadline=NULL, lease_token=NULL, lease_until=NULL,
					next_run_at=$2, retry_at=$2, last_error_code='export_unavailable' WHERE database_id=$1`, database.ID, due.Add(time.Hour))
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if outcome == "verification_failed" || outcome == "verification_unavailable" {
				deliverFirstRun(due, key)
				if outcome == "verification_failed" {
					insertVerification(uuid.NewString(), revision, key, "failed", due)
				} else if _, err := pool.Exec(ctx, "UPDATE native_postgres_backup_schedules SET last_archive_key=$2 WHERE database_id=$1",
					database.ID, key+".replaced"); err != nil {
					t.Fatal(err)
				}
			}
			failure := readFirstRun(id, outcome)
			if failure.ErrorCode == "" || failure.CompletedAt == nil || failure.MinimumActualHeadroomSeconds != nil {
				t.Fatalf("terminal state lost its failure evidence: %+v", failure)
			}
			code := "inspect_backup_schedule"
			if outcome == "verification_failed" {
				code = "inspect_backup_verification"
			}
			if failure.FollowUp == nil || failure.FollowUp.Code != code ||
				outcome == "verification_failed" && !slices.Contains(failure.FollowUp.CommandArgs, failure.VerificationRunID) {
				t.Fatalf("first-run recovery action for %s: %+v", outcome, failure.FollowUp)
			}
			if outcome == "delivery_failed" {
				failedDeliveryPlan = id
				readRecoveryStep(t, id, api.BackupScheduleRecoveryNotStarted, "", "", issueAuth)
				readRecoveryStep(t, id, api.BackupScheduleRecoveryNotStarted, api.BackupScheduleRecoveryPreviewStep,
					"/recovery-preview?database="+database.ID, nil)
				t.Run("recovery_preview", func(t *testing.T) {
					recoveryPath := base + "/" + id + "/recovery-preview?database="
					if denied := e.Do(t, http.MethodGet, recoveryPath+database.ID, nil, issueAuth); denied.Code != http.StatusForbidden {
						t.Fatalf("read token could preview an approved refresh: %d %s", denied.Code, denied.Body)
					}
					if other := e.Do(t, http.MethodGet, recoveryPath+pendingDB.ID, nil, nil); other.Code != http.StatusNotFound {
						t.Fatalf("preview accepted another database: %d %s", other.Code, other.Body)
					}
					update := func(query string, args ...any) {
						t.Helper()
						if _, err := pool.Exec(ctx, query, args...); err != nil {
							t.Fatal(err)
						}
					}
					ready := readRecovery(t, id, api.BackupScheduleRecoveryRefreshReady)
					direct := e.Do(t, http.MethodGet, "/v1/postgres/databases/"+database.ID+"/backup-refreshes/plan", nil, nil)
					var directPlan api.ManagedPostgresBackupRefreshPlan
					if err := json.Unmarshal(direct.Body.Bytes(), &directPlan); direct.Code != http.StatusOK || err != nil ||
						ready.Status != api.BackupScheduleRecoveryReady || ready.ScheduleRevision != revision ||
						ready.FirstRunErrorCode != "export_unavailable" || ready.RefreshPlan == nil || ready.Approval == nil ||
						directPlan.PlanDigest != ready.RefreshPlan.PlanDigest ||
						!reflect.DeepEqual(*ready.Approval, ready.LinkedApproval("", ready.Approval.OperationID, directPlan.PlanDigest)) {
						t.Fatalf("recovery did not reuse the current refresh digest and exact approval: %+v / %d %s (%v)", ready, direct.Code, direct.Body, err)
					}
					var operationCount int
					var deliveryReserved bool
					if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM native_postgres_backup_refreshes WHERE database_id=$1),
						run_id IS NOT NULL FROM native_postgres_backup_schedules WHERE database_id=$1`, database.ID).
						Scan(&operationCount, &deliveryReserved); err != nil || operationCount != 0 || deliveryReserved {
						t.Fatalf("preview reserved work: refreshes=%d delivery=%t (%v)", operationCount, deliveryReserved, err)
					}
					update(`UPDATE native_postgres_backup_schedules SET run_id=$2, run_deadline=clock_timestamp()+interval '3 hours'
						WHERE database_id=$1`, database.ID, uuid.NewString())
					readRecovery(t, id, api.BackupScheduleRecoveryScheduleBusy)
					update(`UPDATE native_postgres_backup_schedules SET run_id=NULL, run_deadline=NULL WHERE database_id=$1`, database.ID)
					update(`INSERT INTO native_postgres_backup_refreshes
						(database_id,id,owner_id,org_id,policy_subject,configuration_id,plan_digest,bucket_account_id,bucket_app_id,bucket_id)
						SELECT database_id,$2,owner_id,org_id,owner_id,configuration_id,$3,bucket_account_id,bucket_app_id,bucket_id
						FROM native_postgres_backup_schedules WHERE database_id=$1`, database.ID, ready.Approval.OperationID, directPlan.PlanDigest)
					readRecovery(t, id, api.BackupScheduleRecoveryScheduleBusy)
					update(`DELETE FROM native_postgres_backup_refreshes WHERE database_id=$1 AND id=$2`, database.ID, ready.Approval.OperationID)
					update(`UPDATE object_buckets SET public_read=true WHERE id=$1`, bucket.ID)
					readRecovery(t, id, api.BackupScheduleRecoveryDestinationUnavailable)
					update(`UPDATE object_buckets SET public_read=false WHERE id=$1`, bucket.ID)
					readRecoveryStatus(t, id, api.BackupScheduleRecoveryNotStarted)
					update(`UPDATE native_postgres_backup_schedules SET configuration_id=gen_random_uuid() WHERE database_id=$1`, database.ID)
					if stale := readRecovery(t, id, api.BackupScheduleRecoveryRevisionChanged); stale.Status != api.BackupScheduleRecoverySuperseded {
						t.Fatalf("old failure reused the replacement revision: %+v", stale)
					}
					if stale := e.Do(t, http.MethodPost, ready.Approval.APIPath, ready.Approval.Request, nil); stale.Code != http.StatusConflict {
						t.Fatalf("approval accepted a replaced revision: %d %s", stale.Code, stale.Body)
					}
					update(`UPDATE native_postgres_backup_schedules SET configuration_id=$2 WHERE database_id=$1`, database.ID, revision)
					if denied := e.Do(t, http.MethodPost, ready.Approval.APIPath, ready.Approval.Request, issueAuth); denied.Code != http.StatusForbidden {
						t.Fatalf("read token admitted a recovery: %d %s", denied.Code, denied.Body)
					}
					linkedApproval = ready.Approval
					start := api.StartProjectBackupScheduleRecoveryRequest{
						StartManagedPostgresBackupRefreshRequest: linkedApproval.Request,
						RecoveryWebhook:                          &outsideRef,
					}
					if denied := e.Do(t, http.MethodPost, linkedApproval.APIPath, start, nil); denied.Code != http.StatusNotFound {
						t.Fatalf("recovery accepted a receiver outside its project: %d %s", denied.Code, denied.Body)
					}
					start.RecoveryWebhook = &webhookRef
					for range 2 {
						admitted := e.Do(t, http.MethodPost, linkedApproval.APIPath, start, nil)
						var result api.ProjectBackupScheduleRecoveryStatus
						if err := json.Unmarshal(admitted.Body.Bytes(), &result); admitted.Code != http.StatusAccepted || err != nil ||
							result.Recovery.Status != api.BackupScheduleRecoveryInProgress || result.Recovery.OperationID != linkedApproval.OperationID ||
							result.Recovery.WebhookDelivery == nil || result.Recovery.WebhookDelivery.Status != api.BackupScheduleWebhookWaiting ||
							result.Recovery.WebhookDelivery.WebhookID != hook.ID {
							t.Fatalf("admission lost the saved webhook or operation: %d %s (%v)", admitted.Code, admitted.Body, err)
						}
					}
					start.RecoveryWebhook = &outsideRef
					if denied := e.Do(t, http.MethodPost, linkedApproval.APIPath, start, nil); denied.Code != http.StatusConflict ||
						!strings.Contains(denied.Body.String(), "recovery_webhook_changed") {
						t.Fatalf("replay changed the approved webhook: %d %s", denied.Code, denied.Body)
					}
					if err := relay.RelayProjectBackupScheduleRecoveryWebhook(ctx, time.Now()); !errors.Is(err, state.ErrNotFound) {
						t.Fatalf("pending recovery was eligible for a completion notification: %v", err)
					}
					approveRecovery(t, *linkedApproval)
					second := ready.LinkedApproval("", uuid.NewString(), directPlan.PlanDigest)
					if denied := e.Do(t, http.MethodPost, second.APIPath, second.Request, nil); denied.Code != http.StatusConflict {
						t.Fatalf("recovery admitted a second operation: %d %s", denied.Code, denied.Body)
					}
					readRecovery(t, id, api.BackupScheduleRecoveryAlreadyStarted)
					status := readRecoveryStatus(t, id, api.BackupScheduleRecoveryInProgress)
					if status.Recovery.OperationID != linkedApproval.OperationID {
						t.Fatalf("status returned an unrelated operation: %+v", status)
					}
					readRecoveryStep(t, id, api.BackupScheduleRecoveryInProgress, api.BackupScheduleRecoveryPollStep,
						"/recovery-status?database="+database.ID, issueAuth)
					// Settle the refresh worker receipt to test its projection and retention.
					update(`UPDATE native_postgres_backup_refreshes SET
						state='passed', delivered_at=clock_timestamp(), finished_at=clock_timestamp()
						WHERE database_id=$1 AND id=$2`, database.ID, linkedApproval.OperationID)
					update(`UPDATE native_postgres_backup_schedules SET refresh_run=false, run_id=NULL, run_deadline=NULL, retry_at=next_run_at
						WHERE database_id=$1`, database.ID)
					verified := readRecoveryStatus(t, id, api.BackupScheduleRecoveryVerified)
					if verified.Recovery.VerificationRunID == "" || verified.Recovery.ArchiveID == "" ||
						verified.Recovery.WebhookDelivery == nil || verified.Recovery.WebhookDelivery.Status != api.BackupScheduleWebhookQueued {
						t.Fatalf("verified receipt lost archive, verification, or queued delivery: %+v", verified)
					}
					if err := relay.RelayProjectBackupScheduleRecoveryWebhook(ctx, time.Now()); err != nil {
						t.Fatalf("could not relay recovery completion: %v", err)
					}
					if err := relay.RelayProjectBackupScheduleRecoveryWebhook(ctx, time.Now()); !errors.Is(err, state.ErrNotFound) {
						t.Fatalf("recovery completion was relayed twice: %v", err)
					}
					receipt := readRecoveryStatus(t, id, api.BackupScheduleRecoveryVerified)
					delivery := receipt.Recovery.WebhookDelivery
					if delivery == nil || delivery.Status != api.BackupScheduleWebhookPending || delivery.DeliveryID == "" {
						t.Fatalf("recovery receipt omitted its delivery: %+v", receipt)
					}
					record, err := store.AppWebhookDeliveryByID(ctx, delivery.DeliveryID)
					if err != nil {
						t.Fatal(err)
					}
					var notice api.PostgresBackupScheduleRecoveryWebhookPayload
					if err := json.Unmarshal(record.Payload, &notice); err != nil || record.Event != state.AppWebhookEventPostgresBackupScheduleRecovery ||
						notice.EventID == "" || notice.PlanID != id || notice.OperationID != linkedApproval.OperationID ||
						notice.ProjectID != env.ProjectID || notice.DatabaseID != database.ID || notice.Status != api.BackupScheduleRecoveryVerified ||
						notice.StatusPath != verified.RecoveryStatusCheck("").APIPath || !notice.FinishedAt.Equal(*verified.Recovery.FinishedAt) {
						t.Fatalf("unexpected recovery completion payload: %s (%v)", record.Payload, err)
					}
					if allowed, err := guard.ProjectBackupScheduleFirstRunWebhookDeliveryAllowed(ctx, record, hook); err != nil || !allowed {
						t.Fatalf("dispatch rejected the saved receiver: %t (%v)", allowed, err)
					}
					if allowed, err := guard.ProjectBackupScheduleFirstRunWebhookDeliveryAllowed(ctx, record, changedHook); err != nil || allowed {
						t.Fatalf("dispatch accepted a replacement URL: %t (%v)", allowed, err)
					}
					deliverSignedPostgresFirstRunWebhook(ctx, t, store, identity, secret, hook, delivery.DeliveryID, func(event string, raw json.RawMessage) {
						var sent api.PostgresBackupScheduleRecoveryWebhookPayload
						if err := json.Unmarshal(raw, &sent); err != nil || event != api.PostgresBackupScheduleRecoveryWebhookEvent ||
							!reflect.DeepEqual(sent, notice) {
							t.Errorf("signed retry changed recovery event: %s (%v)", raw, err)
						}
					})
					if sent := readRecoveryStatus(t, id, api.BackupScheduleRecoveryVerified).Recovery.WebhookDelivery; sent == nil ||
						sent.Status != api.BackupScheduleWebhookSucceeded || sent.Attempt != 2 || sent.DeliveryID != delivery.DeliveryID {
						t.Fatalf("receipt lost the successful retry: %+v", sent)
					}
					readRecoveryStep(t, id, api.BackupScheduleRecoveryVerified, api.BackupScheduleRecoveryRecheckStep,
						"/recovery-status?check_promotion=true&database="+database.ID, issueAuth)
					t.Run("promotion_recheck", func(t *testing.T) {
						path := verified.RecoveryStatusCheck("").APIPath
						read := func(overall, reason string) api.BackupSchedulePromotionEnvironmentCheck {
							t.Helper()
							rec := e.Do(t, http.MethodGet, path+"&check_promotion=true", nil, issueAuth)
							var result api.ProjectBackupScheduleRecoveryStatus
							if err := json.Unmarshal(rec.Body.Bytes(), &result); rec.Code != http.StatusOK || err != nil ||
								result.PromotionRecheck == nil || result.PromotionRecheck.Status != overall ||
								result.Recovery.Status != api.BackupScheduleRecoveryVerified || result.Recovery.OperationID != linkedApproval.OperationID ||
								len(result.PromotionRecheck.Environments) != 1 {
								t.Fatalf("promotion recheck: %d %s (%v)", rec.Code, rec.Body, err)
							}
							row := result.PromotionRecheck.Environments[0]
							if row.EnvironmentID != env.ID || row.Environment != env.Slug || row.ReasonCode != reason {
								t.Fatalf("wrong environment recheck: %+v", row)
							}
							return row
						}
						if verified.PromotionRecheck != nil {
							t.Fatal("ordinary status unexpectedly evaluated promotion policies")
						}
						if invalid := e.Do(t, http.MethodGet, path+"&check_promotion=true&check_promotion=false", nil, issueAuth); invalid.Code != http.StatusBadRequest {
							t.Fatalf("duplicate recheck flag: %d %s", invalid.Code, invalid.Body)
						}
						recoveredArchive := verified.Recovery.ArchiveID
						proofAt := time.Now().UTC()
						deliver(recoveredArchive, proofAt.Add(-time.Minute))
						update(`UPDATE native_postgres_backup_schedules SET last_manifest_sha256=repeat('2',64) WHERE database_id=$1`, database.ID)
						verification := verify(recoveredArchive, "passed", proofAt.Add(-2*time.Minute), proofAt.Add(-time.Minute), proofAt)
						update(`UPDATE native_postgres_backup_refreshes SET verification_id=$3 WHERE database_id=$1 AND id=$2`, database.ID, linkedApproval.OperationID, verification)
						current := read(api.BackupSchedulePromotionReady, "environment_backup_check_passed")
						if current.ReviewedDatabaseBound == nil || !*current.ReviewedDatabaseBound || current.BackupCheck == nil ||
							len(current.BackupCheck.Databases) != 1 || !current.BackupCheck.Databases[0].BackupCheck.Passed ||
							current.BackupCheck.Databases[0].BackupCheck.LatestArchiveID != recoveredArchive {
							t.Fatalf("ready gate did not identify its verified archive: %+v", current)
						}
						staleDB, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "recheck-customers",
							Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
						if err != nil {
							t.Fatal(err)
						}
						bindingID := uuid.NewString()
						_, created, err := catalog.ReserveBinding(ctx, managedpostgres.Binding{
							ID: bindingID, AccountID: acct.ID, DatabaseID: staleDB.ID, AppID: app.ID, Scope: env.Slug,
							EnvironmentKey: "CUSTOMERS_DATABASE_URL", Access: managedpostgres.CredentialReadWrite,
							State: managedpostgres.BindingStateProvisioning, CredentialGeneration: 1, CreatedAt: now, UpdatedAt: now,
						})
						if err != nil || !created {
							t.Fatalf("bind second database: %t (%v)", created, err)
						}
						deliverStale, verifyStale := backupCheckEvidenceFixtureForBucket(ctx, t, pool, staleDB, func() time.Time { return now }, app.ID, bucket.ID)
						staleArchive := uuid.NewString()
						deliverStale(staleArchive, now.Add(-48*time.Hour))
						verifyStale(staleArchive, "passed", now.Add(-49*time.Hour), now.Add(-48*time.Hour), now.Add(-47*time.Hour))
						blocked := read(api.BackupSchedulePromotionBlocked, "environment_backup_check_blocked").BackupCheck
						if blocked == nil || len(blocked.Databases) != 2 || len(blocked.NextSteps) != 1 ||
							blocked.NextSteps[0].DatabaseID != staleDB.ID || blocked.NextSteps[0].Kind != "refresh_delivery" ||
							blocked.NextSteps[0].Action == nil {
							t.Fatalf("recheck lost the other database's blocker: %+v", blocked)
						}
						update(`DELETE FROM managed_postgres_bindings WHERE id=$1`, bindingID)
						setPolicy(0)
						if disabled := read(api.BackupSchedulePromotionIncomplete, api.BackupSchedulePromotionPolicyDisabled); disabled.BackupCheck != nil {
							t.Fatalf("disabled policy returned evidence: %+v", disabled)
						}
						setPolicy(86400)
						const setReviewedEnvironment = `UPDATE native_postgres_backup_schedule_changes
							SET plan=jsonb_set(plan, '{impact,environments,0,environment_id}', to_jsonb($2::text)) WHERE id=$1`
						oldIdentity := uuid.NewString()
						update(setReviewedEnvironment, id, oldIdentity)
						rec := e.Do(t, http.MethodGet, path+"&check_promotion=true", nil, issueAuth)
						var changed api.ProjectBackupScheduleRecoveryStatus
						if err := json.Unmarshal(rec.Body.Bytes(), &changed); rec.Code != http.StatusOK || err != nil ||
							changed.PromotionRecheck == nil || changed.PromotionRecheck.Status != api.BackupSchedulePromotionIncomplete ||
							len(changed.PromotionRecheck.Environments) != 1 ||
							changed.PromotionRecheck.Environments[0].EnvironmentID != oldIdentity ||
							changed.PromotionRecheck.Environments[0].ReasonCode != api.BackupSchedulePromotionEnvironmentChanged ||
							changed.PromotionRecheck.Environments[0].BackupCheck != nil {
							t.Fatalf("recheck accepted the replacement environment: %d %s (%v)", rec.Code, rec.Body, err)
						}
						update(setReviewedEnvironment, id, env.ID)
					})
					found := false
					for _, issue := range readIssues("?diagnose=true").Items {
						if issue.PlanID == id {
							found = true
							if issue.Recovery == nil || issue.Recovery.Status != api.BackupScheduleRecoveryVerified ||
								issue.Recovery.OperationID != linkedApproval.OperationID || issue.RecoveryStatus == nil ||
								issue.RecoveryStatus.APIPath != base+"/"+id+"/recovery-status?database="+database.ID ||
								issue.RecoveryNextStep == nil || issue.RecoveryNextStep.Code != api.BackupScheduleRecoveryRecheckStep ||
								issue.RecoveryNextStep.APIPath != base+"/"+id+"/recovery-status?check_promotion=true&database="+database.ID {
								t.Fatalf("issue lost its verified recovery: %+v", issue)
							}
						}
					}
					if !found {
						t.Fatal("diagnosed issues omitted the recovered first-run issue")
					}
				})
			}
			if !storedReceipt.NotifyFirstRun {
				if failure.Notification != nil {
					t.Fatalf("notification was recorded without opt-in: %+v", failure.Notification)
				}
				status, body := apply(id, database.ID, true, nil, nil)
				var problem api.Problem
				if err := json.Unmarshal(body, &problem); status != http.StatusConflict || err != nil || problem.Code != "schedule_notification_not_requested" {
					t.Fatalf("apply replay changed the notification choice: %d %s (%v)", status, body, err)
				}
				return
			}
			mailCount := len(mailer.messages)
			if outcome == "superseded" {
				if _, err := pool.Exec(ctx, `UPDATE app_webhooks SET target_url=$2 WHERE id=$1`, hook.ID, changedHook.TargetURL); err != nil {
					t.Fatal(err)
				}
				if err := relay.RelayProjectBackupScheduleFirstRunWebhook(ctx, time.Now()); err != nil {
					t.Fatal(err)
				}
				if skipped := readFirstRun(id, outcome).WebhookDelivery; skipped == nil || skipped.Status != api.BackupScheduleWebhookSkipped {
					t.Fatalf("relay queued a webhook after its URL changed: %+v", skipped)
				}
				if _, err := pool.Exec(ctx, `UPDATE accounts SET email_verified_at=NULL WHERE id=$1`, acct.ID); err != nil {
					t.Fatal(err)
				}
				sweep(ctx, time.Now())
				if _, err := pool.Exec(ctx, `UPDATE accounts SET email_verified_at=now() WHERE id=$1`, acct.ID); err != nil {
					t.Fatal(err)
				}
				if skipped := readFirstRun(id, outcome).Notification; skipped == nil ||
					skipped.Status != api.BackupScheduleNotificationSkipped || len(mailer.messages) != mailCount {
					t.Fatalf("worker emailed an unverified owner: %+v", skipped)
				}
				return
			}
			sweep(ctx, time.Now())
			sent := readFirstRun(id, outcome).Notification
			if sent == nil || sent.Status != api.BackupScheduleNotificationSent || len(mailer.messages) != mailCount+1 ||
				!strings.Contains(mailer.messages[mailCount].TextBody, "Reason: "+failure.ErrorCode) {
				t.Fatalf("terminal email lost %s or its reason: %+v", outcome, sent)
			}
		})
	}
	readRecovery(t, failedDeliveryPlan, api.BackupScheduleRecoveryAlreadyStarted)
	if retained := readRecoveryStatus(t, failedDeliveryPlan, api.BackupScheduleRecoveryVerified); retained.Recovery.OperationID != linkedApproval.OperationID {
		t.Fatalf("a schedule revision change lost the admitted operation: %+v", retained)
	}
	if replay := approveRecovery(t, *linkedApproval); replay.Recovery.Status != api.BackupScheduleRecoveryVerified {
		t.Fatalf("a revision change prevented a replay: %+v", replay)
	}

	if issues := readIssues(""); len(issues.Items) != 0 || issues.NextCursor != "" {
		t.Fatalf("issues included a replaced revision: %+v", issues)
	}

	slices.Sort(historyIDs)
	slices.Reverse(historyIDs)
	pagedPath := historyPath + "&limit=1"
	page := readHistory(pagedPath)
	if rec := e.Do(t, http.MethodGet, base+"?database="+database.ID+"&cursor="+url.QueryEscape(page.NextCursor), nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("cursor accepted a different database reference: %d %s", rec.Code, rec.Body)
	}
	if other := e.Do(t, http.MethodGet, "/v1/projects/billing/backup-schedule-changes?database="+database.ID, nil, nil); other.Code != http.StatusOK ||
		!strings.Contains(other.Body.String(), `"items":[]`) {
		t.Fatalf("history leaked a plan across projects: %d %s", other.Code, other.Body)
	}
	for i, id := range historyIDs {
		if len(page.Items) != 1 || page.Items[0].PlanID != id {
			t.Fatalf("history page %d expected %s: %+v", i, id, page)
		}
		if id == third.ID {
			entry := page.Items[0]
			if entry.RevisionStatus != api.BackupScheduleRevisionReplaced || entry.HeadroomGate != api.BackupScheduleHeadroomFailed {
				t.Fatalf("replaced schedule lost its recorded verdict: %+v", entry)
			}
		}
		if last := i == len(historyIDs)-1; last != (page.NextCursor == "") {
			t.Fatalf("history page %d has inconsistent next cursor: %+v", i, page)
		}
		if page.NextCursor != "" {
			page = readHistory(pagedPath + "&cursor=" + url.QueryEscape(page.NextCursor))
		}
	}

	legacy := receipt
	legacy.PlanID, legacy.AppliedAt = second.ID, receipt.AppliedAt.Add(time.Second)
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedule_changes SET receipt=$2 WHERE id=$1`, second.ID, legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM native_postgres_backup_schedules WHERE database_id=$1`, database.ID); err != nil {
		t.Fatal(err)
	}
	page = readHistory(base + "?database=" + database.ID)
	if len(page.Items) != len(historyIDs)+1 || page.Items[0].PlanID != legacy.PlanID {
		t.Fatalf("UUID history did not include the legacy receipt: %+v", page)
	}
	for i, item := range page.Items {
		if i == 0 {
			if item.RevisionStatus != api.BackupScheduleRevisionUnknown || item.ScheduleRevision != "" ||
				item.FirstRunStatus != "tracking_unavailable" || item.HeadroomGate != api.BackupScheduleHeadroomUnavailable {
				t.Fatalf("legacy receipt reported untracked revision evidence: %+v", item)
			}
		} else if item.RevisionStatus != api.BackupScheduleRevisionDisabled {
			t.Fatalf("removed schedule revision reported as %s: %+v", item.RevisionStatus, item)
		}
	}
	t.Run("unavailable source settles the reviewed delivery at its deadline", func(t *testing.T) {
		if _, err := pool.Exec(ctx, `UPDATE managed_postgres_databases SET state='updating' WHERE id=$1`, pendingDB.ID); err != nil {
			t.Fatal(err)
		}
		slot := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
		if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET next_run_at=$2 WHERE database_id=$1`, pendingDB.ID, slot); err != nil {
			t.Fatal(err)
		}
		plan, receipt := pendingPlan, pendingReceipt
		plan.ID = uuid.NewString()
		receipt.PlanID, receipt.NextRunAt = plan.ID, slot
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_schedule_changes
			(id, project_id, database_id, owner_id, org_id, expires_at, fingerprint, plan, receipt, environment_ids)
			VALUES ($1,$2,$3,$4,$5,$6,'unavailable-source-fixture',$7,$8,'{}')`,
			plan.ID, env.ProjectID, pendingDB.ID, acct.ID, pendingDB.OrgID, plan.ExpiresAt, plan, receipt); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_reviewed_backup_first_runs (plan_id, database_id, configuration_id, scheduled_at)
			SELECT $2::uuid, database_id, configuration_id, next_run_at FROM native_postgres_backup_schedules WHERE database_id=$1`,
			pendingDB.ID, plan.ID); err != nil {
			t.Fatal(err)
		}
		runID := uuid.NewString()
		if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules
			SET run_id=$2, run_deadline=statement_timestamp()+interval '1 minute', export_queued=true
			WHERE database_id=$1`, pendingDB.ID, runID); err != nil {
			t.Fatal(err)
		}
		read := func(want string) api.ProjectBackupScheduleFirstRun {
			t.Helper()
			response := e.Do(t, http.MethodGet, base+"/"+plan.ID+"/first-run?database="+pendingDB.ID, nil, issueAuth)
			var run api.ProjectBackupScheduleFirstRun
			if err := json.Unmarshal(response.Body.Bytes(), &run); response.Code != http.StatusOK || err != nil || run.Status != want {
				t.Fatalf("reviewed delivery status = %d %s, want %s (%v)", response.Code, response.Body, want, err)
			}
			return run
		}
		q := sqlc.New()
		reconcile := func() {
			t.Helper()
			if err := q.ExpireUnavailableReviewedBackupFirstRunDeliveries(ctx, pool); err != nil {
				t.Fatal(err)
			}
		}
		reconcile()
		read("delivering")
		if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules
			SET run_deadline=statement_timestamp()-interval '1 second', lease_token=gen_random_uuid(), lease_until=statement_timestamp()+interval '1 minute'
			WHERE database_id=$1`, pendingDB.ID); err != nil {
			t.Fatal(err)
		}
		reconcile()
		read("delivering")
		if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules
			SET lease_until=statement_timestamp()-interval '1 second' WHERE database_id=$1`, pendingDB.ID); err != nil {
			t.Fatal(err)
		}
		reconcile()
		reconcile()
		run := read("delivery_failed")
		if run.RunID != runID || run.ErrorCode != "run_deadline_exceeded" || run.CompletedAt == nil ||
			run.HeadroomGate != api.BackupScheduleHeadroomFailed || run.PendingDiagnostics != nil {
			t.Fatalf("unexpected terminal first-run receipt: %+v", run)
		}
		var nextScheduled bool
		if err := pool.QueryRow(ctx, `SELECT run_id IS NULL AND run_deadline IS NULL AND lease_token IS NULL AND NOT export_queued
			AND next_run_at > statement_timestamp() AND retry_at=next_run_at FROM native_postgres_backup_schedules WHERE database_id=$1`,
			pendingDB.ID).Scan(&nextScheduled); err != nil || !nextScheduled {
			t.Fatalf("expired run did not release its schedule: %v", err)
		}
	})

	checkVerificationDeadline := func(t *testing.T, sourceState, errorCode string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE managed_postgres_databases SET state=$2,
			purge_after=CASE WHEN $2 = 'deleting' THEN statement_timestamp()+interval '7 days' END WHERE id=$1`,
			pendingDB.ID, sourceState); err != nil {
			t.Fatal(err)
		}
		plan, receipt := pendingPlan, pendingReceipt
		plan.ID = uuid.NewString()
		slot := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Microsecond)
		receipt.PlanID, receipt.NotifyFirstRun, receipt.NextRunAt = plan.ID, true, slot
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_schedule_changes
			(id, project_id, database_id, owner_id, org_id, expires_at, fingerprint, plan, receipt, environment_ids)
			VALUES ($1,$2,$3,$4,$5,$6,'verification-source-fixture',$7,$8,'{}')`,
			plan.ID, env.ProjectID, pendingDB.ID, acct.ID, pendingDB.OrgID, plan.ExpiresAt, plan, receipt); err != nil {
			t.Fatal(err)
		}
		archiveID := uuid.NewString()
		archiveKey := "postgres-backups/" + pendingDB.ID + "/" + archiveID + ".dump"
		delivered := slot.Add(time.Minute)
		if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules
			SET verification_pending=true, verification_policy_subject=owner_id, last_success_at=$2,
			    last_archive_key=$3, last_manifest_archive_key=$3, last_manifest_sha256=repeat('a',64),
			    last_scheduled_archive_key=$3, last_scheduled_at=$4, last_scheduled_configuration_id=configuration_id
			WHERE database_id=$1`, pendingDB.ID, delivered, archiveKey, slot); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_reviewed_backup_first_runs
			(plan_id, database_id, configuration_id, scheduled_at, state, run_id, archive_key, started_at, delivered_at)
			SELECT $2, database_id, configuration_id, $3, 'awaiting_verification', $4, $5, $3, $6
			FROM native_postgres_backup_schedules WHERE database_id=$1`,
			pendingDB.ID, plan.ID, slot, archiveID, archiveKey, delivered); err != nil {
			t.Fatal(err)
		}
		q := sqlc.New()
		olderID := uuid.NewString()
		if sourceState == "ready" {
			if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
				(database_id, id, owner_id, org_id, policy_subject, bucket_account_id, bucket_app_id, bucket_id,
				 archive_key, manifest_sha256, delivered_at, state, cleanup_code, cleanup_started_at, retry_at)
				SELECT database_id,$2,owner_id,org_id,owner_id,bucket_account_id,bucket_app_id,bucket_id,
				       'older.dump',repeat('a',64),statement_timestamp()-interval '5 hours','cleaning_up',
				       'target_cleanup_pending',statement_timestamp()-interval '4 hours',statement_timestamp()+interval '1 day'
				FROM native_postgres_backup_schedules WHERE database_id=$1`, pendingDB.ID, olderID); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := pool.Exec(ctx, "DELETE FROM native_postgres_backup_verifications WHERE database_id=$1 AND id=$2", pendingDB.ID, olderID); err != nil {
					t.Error(err)
				}
			})
			if _, err := q.AdmitNativePostgresScheduledBackupVerification(ctx, pool, pgtype.UUID{Bytes: uuid.New(), Valid: true}); err != nil {
				t.Fatal(err)
			}
		}
		if err := q.QueueProjectBackupScheduleFirstRunNotification(ctx, pool, pgtype.UUID{Bytes: uuid.MustParse(plan.ID), Valid: true}); err != nil {
			t.Fatal(err)
		}
		read := func() api.ProjectBackupScheduleFirstRun {
			t.Helper()
			response := e.Do(t, http.MethodGet, base+"/"+plan.ID+"/first-run?database="+pendingDB.ID, nil, issueAuth)
			var run api.ProjectBackupScheduleFirstRun
			if err := json.Unmarshal(response.Body.Bytes(), &run); response.Code != http.StatusOK || err != nil {
				t.Fatalf("reviewed verification receipt: %d %s (%v)", response.Code, response.Body, err)
			}
			return run
		}
		if err := q.ExpireReviewedBackupFirstRunVerificationWaits(ctx, pool); err != nil {
			t.Fatal(err)
		}
		if run := read(); run.Status != "awaiting_verification" || run.CompletedAt != nil ||
			run.Notification == nil || run.Notification.Status != api.BackupScheduleNotificationWaiting {
			t.Fatalf("recent delivery should still be waiting: %+v", run)
		}
		if _, err := pool.Exec(ctx, `UPDATE native_postgres_reviewed_backup_first_runs
			SET delivered_at=statement_timestamp()-interval '4 hours' WHERE plan_id=$1`, plan.ID); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := q.ExpireReviewedBackupFirstRunVerificationWaits(ctx, pool); err != nil {
				t.Fatal(err)
			}
		}
		run := read()
		if run.Status != "verification_unavailable" || run.ErrorCode != errorCode ||
			run.HeadroomGate != api.BackupScheduleHeadroomUnavailable || run.CompletedAt == nil || run.RunID != archiveID ||
			run.Notification == nil || run.Notification.Status != api.BackupScheduleNotificationQueued {
			t.Fatalf("overdue verification should expose a terminal receipt and notification: %+v", run)
		}
		var verificationPending bool
		if err := pool.QueryRow(ctx, `SELECT verification_pending FROM native_postgres_backup_schedules WHERE database_id=$1`,
			pendingDB.ID).Scan(&verificationPending); err != nil || verificationPending {
			t.Fatalf("expired verification did not release its pending schedule entry: %v", err)
		}
		if sourceState == "ready" {
			var cleanupPending bool
			if err := pool.QueryRow(ctx, `SELECT state='cleaning_up' AND finished_at IS NULL AND cleanup_code='target_cleanup_pending'
				FROM native_postgres_backup_verifications WHERE database_id=$1 AND id=$2`, pendingDB.ID, olderID).Scan(&cleanupPending); err != nil || !cleanupPending {
				t.Fatalf("reviewed verification deadline disturbed the older cleanup: %v", err)
			}
		}
	}
	t.Run("reviewed verification expires behind older cleanup", func(t *testing.T) {
		checkVerificationDeadline(t, "ready", "verification_admission_timeout")
	})
	t.Run("unavailable source settles the reviewed verification after three hours", func(t *testing.T) {
		checkVerificationDeadline(t, "deleting", "source_unavailable")
	})

	t.Run("deleted source settles the reviewed first run", func(t *testing.T) {
		plan, receipt := pendingPlan, pendingReceipt
		plan.ID = uuid.NewString()
		receipt.PlanID, receipt.NotifyFirstRun = plan.ID, true
		if err := pool.QueryRow(ctx, `SELECT next_run_at FROM native_postgres_backup_schedules WHERE database_id=$1`,
			pendingDB.ID).Scan(&receipt.NextRunAt); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_schedule_changes
			(id, project_id, database_id, owner_id, org_id, expires_at, fingerprint, plan, receipt, environment_ids)
			VALUES ($1,$2,$3,$4,$5,$6,'deleted-source-fixture',$7,$8,'{}')`,
			plan.ID, env.ProjectID, pendingDB.ID, acct.ID, pendingDB.OrgID, plan.ExpiresAt, plan, receipt); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_reviewed_backup_first_runs (plan_id, database_id, configuration_id, scheduled_at)
			SELECT $2::uuid, database_id, configuration_id, next_run_at
			FROM native_postgres_backup_schedules WHERE database_id=$1`, pendingDB.ID, plan.ID); err != nil {
			t.Fatal(err)
		}
		q := sqlc.New()
		if err := q.QueueProjectBackupScheduleFirstRunNotification(ctx, pool, pgtype.UUID{Bytes: uuid.MustParse(plan.ID), Valid: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE managed_postgres_databases
			SET state='deleted', deleted_at=clock_timestamp(), purge_after=NULL WHERE id=$1`, pendingDB.ID); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := q.SettleDeletedSourceReviewedBackupFirstRuns(ctx, pool); err != nil {
				t.Fatal(err)
			}
		}
		response := e.Do(t, http.MethodGet, base+"/"+plan.ID+"/first-run?database="+pendingDB.ID, nil, issueAuth)
		var run api.ProjectBackupScheduleFirstRun
		if err := json.Unmarshal(response.Body.Bytes(), &run); response.Code != http.StatusOK || err != nil ||
			run.Status != "delivery_failed" || run.ErrorCode != "source_deleted" ||
			run.HeadroomGate != api.BackupScheduleHeadroomFailed || run.CompletedAt == nil ||
			run.PendingDiagnostics != nil || run.FollowUp != nil || run.Notification == nil ||
			run.Notification.Status != api.BackupScheduleNotificationQueued {
			t.Fatalf("deleted source did not expose a terminal first-run receipt and notification: %d %s (%v)", response.Code, response.Body, err)
		}
	})
}

type postgresFirstRunTestTransport func(*http.Request) (*http.Response, error)

func (f postgresFirstRunTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func deliverPostgresFirstRunWebhook(t *testing.T, store state.Store, identity *agekey.Identity, secret []byte,
	hook state.AppWebhook, deliveryID, checkPath string, run api.ProjectBackupScheduleFirstRun) {
	t.Helper()
	deliverSignedPostgresFirstRunWebhook(t.Context(), t, store, identity, secret, hook, deliveryID, func(event string, raw json.RawMessage) {
		var data api.PostgresBackupFirstRunWebhookPayload
		if err := json.Unmarshal(raw, &data); err != nil || event != api.PostgresBackupFirstRunWebhookEvent || data.PlanID != run.PlanID ||
			data.EventID != run.PlanID || data.DatabaseID != run.DatabaseID || data.ProjectID != run.ProjectID ||
			data.Status != run.Status || data.HeadroomGate != run.HeadroomGate || data.CheckPath != checkPath {
			t.Errorf("unexpected first-run webhook payload: %+v (%v)", data, err)
		}
	})
}

func deliverSignedPostgresFirstRunWebhook(ctx context.Context, t *testing.T, store state.Store, identity *agekey.Identity, secret []byte,
	hook state.AppWebhook, deliveryID string, check func(string, json.RawMessage)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	signer := webhookout.NewSigner(secret)
	requests := make(chan string, 2)
	dispatcher := webhook.NewDispatcher(store, nil, slog.Default()).WithTick(10 * time.Millisecond).
		WithBackoffs(map[state.AppWebhookRetryPolicy][]time.Duration{state.AppWebhookRetryDefault: {20 * time.Millisecond}})
	dispatcher.IdentityLoader = func() []*agekey.Identity { return []*agekey.Identity{identity} }
	dispatcher.HTTPClient = &http.Client{Transport: postgresFirstRunTestTransport(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		timestamp, timestampErr := strconv.ParseInt(req.Header.Get("X-Faas-Webhook-Timestamp"), 10, 64)
		id := req.Header.Get("X-Faas-Delivery-Id")
		signature := strings.TrimPrefix(req.Header.Get("X-Faas-Webhook-Signature"), "sha256=")
		if err != nil || timestampErr != nil || req.URL.String() != hook.TargetURL ||
			signer.Verify(timestamp, id, body, signature) != nil {
			t.Error("first-run webhook did not use the signed receiver contract")
		}
		var event struct {
			Name    string `json:"rule_name"`
			Payload struct {
				Data json.RawMessage `json:"data"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(body, &event); err != nil {
			t.Errorf("decode first-run webhook envelope: %v", err)
		} else {
			check(event.Name, event.Payload.Data)
		}
		select {
		case requests <- id:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		status := http.StatusNoContent
		if req.Header.Get("X-Faas-Webhook-Attempt") == "1" {
			status = http.StatusInternalServerError
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: http.NoBody, Request: req}, nil
	})}
	done := make(chan error, 1)
	go func() { done <- dispatcher.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("stop webhook dispatcher: %v", err)
		}
	}()
	for range 2 {
		select {
		case id := <-requests:
			if id != deliveryID {
				t.Errorf("signed delivery ID %q, want %q", id, deliveryID)
			}
		case <-ctx.Done():
			t.Fatal("the webhook dispatcher did not reach the receiver twice")
		}
	}
	for ctx.Err() == nil {
		row, err := store.AppWebhookDeliveryByID(ctx, deliveryID)
		if err == nil && row.Status == state.AppWebhookDeliverySucceeded {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the webhook dispatcher did not record acknowledgment")
}
