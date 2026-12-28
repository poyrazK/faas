package postgresexport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/pgarchive"
	"github.com/onebox-faas/faas/pkg/pgexport"
	"github.com/onebox-faas/faas/pkg/pgextension"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/storage"
)

type scheduledDumpSource struct {
	database managedpostgres.Database
	source   *pgxpool.Pool
	captures int
}

func (s *scheduledDumpSource) ExportSource(ctx context.Context, owner, id string) (managedpostgres.Database, error) {
	if id != s.database.ID || owner != s.database.AccountID || managedpostgres.Organization(ctx) != s.database.OrgID {
		return managedpostgres.Database{}, managedpostgres.ErrNotFound
	}
	return s.database, nil
}

func (s *scheduledDumpSource) ExportDatabase(ctx context.Context, owner, id string, generation int64, dst io.Writer) (pgexport.Source, error) {
	if _, err := s.ExportSource(ctx, owner, id); err != nil || generation != s.database.ObservedGeneration {
		return pgexport.Source{}, managedpostgres.ErrNotFound
	}
	s.captures++
	cmd := backupFixtureCommand(ctx, s.source, "pg_dump", "--format=custom", "--no-owner", "--no-acl")
	var stderr bytes.Buffer
	cmd.Stderr, cmd.Stdout = &stderr, dst
	if err := cmd.Run(); err != nil {
		return pgexport.Source{}, fmt.Errorf("pg_dump: %w: %s", err, stderr.String())
	}
	metadata := pgexport.Source{CapturedAt: time.Now(), Extensions: []pgextension.Installed{}}
	err := s.source.QueryRow(ctx, `SELECT current_setting('server_version_num')::int / 10000,
		pg_database_size(current_database())`).Scan(&metadata.Major, &metadata.DatabaseBytes)
	return metadata, err
}

func backupFixtureCommand(ctx context.Context, database *pgxpool.Pool, executable string, options ...string) *exec.Cmd {
	cfg := database.Config().ConnConfig
	args := []string{"--host", cfg.Host, "--port", fmt.Sprint(cfg.Port), "--username", cfg.User, "--dbname", cfg.Database, "--no-password"}
	cmd := exec.CommandContext(ctx, executable, append(args, options...)...)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+cfg.Password)
	return cmd
}

type blockingBackupDestination struct {
	BackupObjects
	bucketID string
	blocked  chan struct{}
	other    chan struct{}
}

func (b blockingBackupDestination) CheckBackupDestination(ctx context.Context, dest BackupDestination) error {
	if dest.BucketID == b.bucketID {
		close(b.blocked)
		<-ctx.Done()
		return ctx.Err()
	}
	close(b.other)
	return managedpostgres.ErrUnavailable
}

type scheduledBackupObjects struct {
	dest              BackupDestination
	objects           map[string][]byte
	puts              int
	lostACK           bool
	interruptRead     string
	archiveReadBudget time.Duration
	archivePutBudget  time.Duration
}

func (b *scheduledBackupObjects) CheckBackupDestination(_ context.Context, dest BackupDestination) error {
	if b.dest != dest {
		return managedpostgres.ErrNotFound
	}
	return nil
}

func (b *scheduledBackupObjects) PutBackupObject(ctx context.Context, dest BackupDestination, key, mediaType, digest string, size int64, openBody func() (io.ReadCloser, error)) error {
	if err := b.CheckBackupDestination(ctx, dest); err != nil {
		return err
	}
	if strings.HasSuffix(key, ".dump") {
		if existing, ok := b.objects[key]; ok {
			sum := sha256.Sum256(existing)
			if int64(len(existing)) != size || hex.EncodeToString(sum[:]) != digest {
				return managedpostgres.ErrConflict
			}
			return nil
		}
		deadline, _ := ctx.Deadline()
		b.archivePutBudget = time.Until(deadline)
	}
	body, err := openBody()
	if err != nil {
		return err
	}
	defer body.Close() //nolint:errcheck
	data, err := io.ReadAll(io.LimitReader(body, size+1))
	sum := sha256.Sum256(data)
	if err != nil || int64(len(data)) != size || hex.EncodeToString(sum[:]) != digest {
		return pgexport.ErrIncomplete
	}
	if old, exists := b.objects[key]; exists {
		if !bytes.Equal(old, data) {
			return managedpostgres.ErrConflict
		}
		return nil
	}
	b.objects[key] = data
	b.puts++
	if mediaType == "application/json" && !b.lostACK {
		b.lostACK = true
		return managedpostgres.ErrUnavailable
	}
	return nil
}

func TestScheduledBackupRetryRestoresPortableArchive(t *testing.T) {
	catalog := pgtest.OpenDatabase(t)
	sourceDB := pgtest.OpenDatabase(t)
	testCtx := t.Context()
	ctx, cancel := context.WithTimeout(testCtx, 3*time.Minute)
	defer cancel()
	if _, err := sourceDB.Exec(ctx, "CREATE TABLE orders (id integer PRIMARY KEY, description text); INSERT INTO orders VALUES (7, 'paid')"); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Exec(ctx, `
		CREATE TABLE managed_postgres_databases (
			id uuid PRIMARY KEY, account_id uuid NOT NULL, org_id uuid NOT NULL, state text NOT NULL
		);
		CREATE TABLE project_environments (
			id uuid PRIMARY KEY,
			promotion_backup_policy_revision bigint NOT NULL DEFAULT 0,
			promotion_backup_max_age_seconds bigint NOT NULL DEFAULT 0,
			promotion_backup_warn_before_seconds bigint NOT NULL DEFAULT 0
		);
		CREATE TABLE projects (id uuid PRIMARY KEY);
		CREATE TABLE project_release_sets (id uuid PRIMARY KEY, project_id uuid, environment_slug text, active boolean);
		CREATE TABLE project_release_members (release_id uuid, app_id uuid, deployment_id uuid);
		CREATE TABLE project_pending_members (app_id uuid PRIMARY KEY, project_id uuid);
		CREATE TABLE deployments (id uuid PRIMARY KEY, app_id uuid, scope text, status text, traffic_percent integer, created_at timestamptz);
		CREATE TABLE app_envs (app_id uuid, scope text);
		CREATE TABLE app_secrets (app_id uuid, scope text);
		CREATE TABLE apps (
			id uuid PRIMARY KEY, project_id uuid NOT NULL, account_id uuid NOT NULL,
			slug text NOT NULL, status text NOT NULL, preview_of_slug text
		);
		CREATE TABLE managed_postgres_bindings (
			id uuid PRIMARY KEY, app_id uuid NOT NULL, account_id uuid NOT NULL, database_id uuid NOT NULL,
			database_account_id uuid NOT NULL, environment_key text NOT NULL, state text NOT NULL,
			deleted_at timestamptz, scope text NOT NULL
		)
	`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"20261126223533217_native_postgres_exports.sql",
		"20261126223533232_native_postgres_backup_schedules.sql",
		"20261208201531020_managed_postgres_recovery_alerts.sql",
		"20261208201531030_managed_postgres_backup_verifications.sql",
		"20261208201531040_managed_postgres_verify_after_delivery.sql",
		"20261208201531050_managed_postgres_backup_alerts.sql",
		"20261208201531090_native_postgres_backup_refreshes.sql",
		"20261208201531100_native_postgres_backup_refresh_batches.sql",
		"20261208201531110_native_postgres_backup_batch_worker.sql",
		"20261208201531130_native_postgres_scheduled_backup_forecasts.sql",
		"20261208201531140_native_postgres_backup_schedule_changes.sql",
		"20261208201531150_native_postgres_reviewed_backup_first_runs.sql",
		"20261208201531190_native_postgres_reviewed_backup_recoveries.sql",
		"20261208201531340_native_postgres_backup_verification_start.sql",
	} {
		raw, err := os.ReadFile("../../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		if _, err := catalog.Exec(ctx, up); err != nil {
			t.Fatal(err)
		}
	}
	owner, org, database := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := catalog.Exec(ctx, "INSERT INTO managed_postgres_databases VALUES ($1, $2, $3, 'ready')", database, owner, org); err != nil {
		t.Fatal(err)
	}
	ctx = managedpostgres.WithOwnership(ctx, org, owner)
	driver := &scheduledDumpSource{source: sourceDB, database: managedpostgres.Database{
		AccountID: owner, OrgID: org, ID: database, ObservedGeneration: 4,
	}}
	staging, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	exports := New(catalog, staging, driver, identity.Recipient, func() []*agekey.Identity { return []*agekey.Identity{identity} })
	dest := BackupDestination{OrgID: org, BucketAccountID: uuid.NewString(), BucketAppID: uuid.NewString(), BucketID: uuid.NewString()}
	objects := &scheduledBackupObjects{dest: dest, objects: map[string][]byte{}}
	schedules := NewBackupSchedules(catalog, exports, objects)

	schedule, err := schedules.Set(ctx, owner, database, "03:00", dest, nil)
	if err != nil || schedule.State != "scheduled" || schedule.VerifyAfterDelivery || schedule.NextRunAt.UTC().Format("15:04") != "03:00" {
		t.Fatalf("set schedule: %+v %v", schedule, err)
	}
	if _, err := schedules.Get(ctx, owner, uuid.NewString(), database); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("unrelated organization read: %v", err)
	}
	foreign := dest
	foreign.OrgID = uuid.NewString()
	if _, err := schedules.Set(ctx, owner, database, "03:00", foreign, nil); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("unrelated destination accepted: %v", err)
	}
	t.Run("a blocked delivery permits another database to advance", func(t *testing.T) {
		blocked, other := uuid.NewString(), uuid.NewString()
		blockedBucket := uuid.NewString()
		for index, db := range []string{blocked, other} {
			if _, err := catalog.Exec(ctx, "INSERT INTO managed_postgres_databases VALUES ($1,$2,$3,'ready')", db, owner, org); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := catalog.Exec(ctx, "DELETE FROM managed_postgres_databases WHERE id=$1", db); err != nil {
					t.Error(err)
				}
			})
			bucketID := dest.BucketID
			if index == 0 {
				bucketID = blockedBucket
			}
			due := time.Now().Add(-time.Duration(2-index) * time.Minute)
			if _, err := catalog.Exec(ctx, `INSERT INTO native_postgres_backup_schedules
				(database_id, owner_id, org_id, bucket_account_id, bucket_app_id, bucket_id, utc_minute, next_run_at, retry_at)
				VALUES ($1, $2, $3, $4, $5, $6, 180, $7, $7)`, db, owner, org, dest.BucketAccountID, dest.BucketAppID, bucketID, due); err != nil {
				t.Fatal(err)
			}
		}
		blocker := blockingBackupDestination{BackupObjects: objects, bucketID: blockedBucket, blocked: make(chan struct{}), other: make(chan struct{})}
		parallel := NewBackupSchedules(catalog, exports, blocker)
		work, stop := context.WithTimeout(testCtx, 8*time.Second)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			parallel.Run(work, slog.New(slog.DiscardHandler))
		}()
		defer func() { stop(); <-stopped }()
		for _, reached := range []chan struct{}{blocker.blocked, blocker.other} {
			select {
			case <-reached:
			case <-work.Done():
				t.Fatal("a second database could not advance while the first delivery was blocked")
			}
		}
	})

	if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_schedules SET next_run_at = now() - interval '1 day', retry_at = now() WHERE database_id=$1", database); err != nil {
		t.Fatal(err)
	}
	sweepNow := func(t *testing.T) {
		t.Helper()
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_schedules SET retry_at = now() WHERE database_id=$1", database); err != nil {
			t.Fatal(err)
		}
		work, cancel := context.WithTimeout(testCtx, 70*time.Minute)
		defer cancel()
		if err := schedules.sweep(work); err != nil {
			t.Fatal(err)
		}
	}
	sweepNow(t)
	claim, err := exports.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := exports.run(ctx, claim); err != nil {
		t.Fatal(err)
	}
	sweepNow(t)
	if objects.archivePutBudget < pgarchive.UploadTimeout {
		t.Fatalf("archive delivery had only %s available", objects.archivePutBudget)
	}
	pending, err := schedules.Get(ctx, owner, org, database)
	if err != nil || pending.LastSuccessAt != nil || pending.ActiveRunID != claim.id || pending.LastError != "delivery_failed" {
		t.Fatalf("uncertain manifest commit: %+v %v", pending, err)
	}
	// Let the normal export retention elapse while delivery is still retryable.
	if _, err := catalog.Exec(ctx, "UPDATE native_postgres_exports SET expires_at=clock_timestamp() WHERE id=$1", claim.id); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Exec(ctx, "UPDATE native_postgres_export_objects SET expires_at=clock_timestamp() WHERE export_id=$1", claim.id); err != nil {
		t.Fatal(err)
	}
	if err := exports.expire(ctx); err != nil {
		t.Fatal(err)
	}
	retained, err := sqlc.New().CountNativePostgresRetainedExports(ctx, catalog, sqlc.CountNativePostgresRetainedExportsParams{OwnerID: owner, OrgID: org})
	if err != nil || retained != 1 {
		t.Fatalf("retained export must still count toward capacity: %d (%v)", retained, err)
	}
	schedules = NewBackupSchedules(catalog, exports, objects)
	replay, err := schedules.Set(ctx, owner, database, "03:00", dest, nil)
	if err != nil || replay.ActiveRunID != claim.id {
		t.Fatalf("configuration replay reset the run: %+v %v", replay, err)
	}
	// The destination already committed the dump. Delivery can use the
	// catalog's manifest even after the temporary copy becomes unavailable.
	if err := staging.Delete(ctx, storageKey(claim.id, claim.token)); err != nil {
		t.Fatal(err)
	}
	sweepNow(t)
	complete, err := schedules.Get(ctx, owner, org, database)
	if err != nil || complete.LastSuccessAt == nil || complete.State != "scheduled" || complete.LastError != "" || !complete.NextRunAt.After(time.Now()) {
		t.Fatalf("completed schedule: %+v %v", complete, err)
	}
	if _, err := exports.Status(ctx, owner, org, database, claim.id); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("delivery completion should release the staging retention: %v", err)
	}
	// Restore the normal retention for the legacy verification fixture below.
	if _, err := catalog.Exec(ctx, "UPDATE native_postgres_exports SET expires_at=clock_timestamp()+interval '1 hour' WHERE id=$1", claim.id); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Exec(ctx, "UPDATE native_postgres_export_objects SET expires_at=clock_timestamp()+interval '1 hour' WHERE export_id=$1", claim.id); err != nil {
		t.Fatal(err)
	}
	if len(objects.objects) != 2 || objects.puts != 2 || driver.captures != 1 {
		t.Fatalf("duplicate backup: objects=%d puts=%d captures=%d", len(objects.objects), objects.puts, driver.captures)
	}
	var manifest api.ManagedPostgresExportManifest
	archive := objects.objects[complete.LastArchive]
	sum := sha256.Sum256(archive)
	if err := json.Unmarshal(objects.objects[complete.LastArchive+".manifest.json"], &manifest); err != nil ||
		manifest.SizeBytes != int64(len(archive)) || manifest.SHA256 != hex.EncodeToString(sum[:]) ||
		!manifest.ArchiveManifest().VerifyReceipt(manifest.RestoreReceipt, identity.String()) {
		t.Fatalf("published manifest mismatch: %+v %v", manifest, err)
	}

	verify := &backupVerificationFixture{catalog: catalog, loseImportACK: true}
	t.Cleanup(func() { verify.closeTarget(context.WithoutCancel(testCtx)) })
	worker := NewBackupVerifications(schedules, objects, verify)
	if err := worker.admitScheduledVerification(ctx); err != nil {
		t.Fatal(err)
	}
	if status, err := worker.Status(ctx, owner, org, database); err != nil || status.LatestRun != nil || status.VerificationPending {
		t.Fatalf("default schedule admitted verification: %+v (%v)", status, err)
	}
	advance := func(t *testing.T, worker *BackupVerifications, id, want string) api.ManagedPostgresBackupVerification {
		t.Helper()
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_verifications SET retry_at=now() WHERE database_id=$1 AND id=$2", database, id); err != nil {
			t.Fatal(err)
		}
		// Observe the worker's own lease budget without the fixture's SQL deadline.
		work, cancel := context.WithTimeout(testCtx, 70*time.Minute)
		defer cancel()
		if err := worker.sweep(work); err != nil {
			t.Fatal(err)
		}
		run, err := worker.Get(ctx, owner, org, database, id)
		if err != nil || run.State != want {
			t.Fatalf("verification state %q: %+v %v", want, run, err)
		}
		return run
	}
	// Older workers delivered the archive without recording its manifest checksum.
	if _, err := catalog.Exec(ctx, `UPDATE native_postgres_backup_schedules
		SET last_manifest_archive_key=NULL, last_manifest_sha256=NULL WHERE database_id=$1`, database); err != nil {
		t.Fatal(err)
	}
	requestID := uuid.NewString()
	run, err := worker.Start(ctx, owner, org, database, requestID)
	if err != nil || run.State != "queued" || run.ArchiveID != claim.id || !run.DeliveredAt.Equal(*complete.LastSuccessAt) {
		t.Fatalf("pin delivered backup: %+v %v", run, err)
	}
	if _, err := worker.Start(ctx, owner, org, database, uuid.NewString()); !errors.Is(err, ErrBackupVerificationBusy) {
		t.Fatalf("admitted concurrent verification: %v", err)
	}
	if _, err := worker.Get(ctx, owner, uuid.NewString(), database, requestID); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("read private receipt from another organization: %v", err)
	}
	if _, err := catalog.Exec(ctx, `UPDATE native_postgres_backup_verifications
		SET created_at = clock_timestamp() - interval '4 hours' WHERE database_id = $1 AND id = $2`,
		database, requestID); err != nil {
		t.Fatal(err)
	}
	objects.interruptRead = complete.LastArchive
	if queued := advance(t, worker, requestID, "queued"); queued.ErrorCode != "" {
		t.Fatalf("queue delay or an interrupted integrity check ended verification: %+v", queued)
	}
	readStart := func() time.Time {
		t.Helper()
		var start time.Time
		if err := catalog.QueryRow(ctx, `SELECT started_at FROM native_postgres_backup_verifications
			WHERE database_id = $1 AND id = $2 AND started_at > created_at + interval '3 hours'`,
			database, requestID).Scan(&start); err != nil {
			t.Fatalf("claim did not start a fresh execution window: %v", err)
		}
		return start
	}
	started := readStart()
	t.Run("verification claim renewal and takeover", func(t *testing.T) {
		q := sqlc.New()
		params := sqlc.ClaimNativePostgresBackupVerificationParams{
			LeaseToken: scheduleUUID(uuid.NewString()), LeaseSeconds: backupClaimLeaseSeconds,
		}
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_verifications SET retry_at=now() WHERE database_id=$1 AND id=$2", database, requestID); err != nil {
			t.Fatal(err)
		}
		claim, err := q.ClaimNativePostgresBackupVerification(ctx, catalog, params)
		if err != nil || claim.ID.String() != requestID || time.Until(claim.LeaseUntil.Time) > 2*time.Minute {
			t.Fatalf("expected a short claim for this run: %+v (%v)", claim, err)
		}
		renew := sqlc.RenewNativePostgresBackupVerificationLeaseParams{
			DatabaseID: claim.DatabaseID, ID: claim.ID, LeaseToken: params.LeaseToken, LeaseSeconds: 120,
		}
		if count, err := q.RenewNativePostgresBackupVerificationLease(ctx, catalog, renew); err != nil || count != 1 {
			t.Fatalf("live claim could not renew: %d (%v)", count, err)
		}
		var extended bool
		if err := catalog.QueryRow(ctx, "SELECT lease_until > $3 FROM native_postgres_backup_verifications WHERE database_id=$1 AND id=$2",
			database, requestID, claim.LeaseUntil).Scan(&extended); err != nil || !extended {
			t.Fatalf("renewal did not extend the claim: %t (%v)", extended, err)
		}
		params.LeaseToken = scheduleUUID(uuid.NewString())
		if _, err := q.ClaimNativePostgresBackupVerification(ctx, catalog, params); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("a second worker reclaimed a live run: %v", err)
		}
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_verifications SET lease_until=now()-interval '1 second' WHERE database_id=$1 AND id=$2",
			database, requestID); err != nil {
			t.Fatal(err)
		}
		if count, err := q.RenewNativePostgresBackupVerificationLease(ctx, catalog, renew); err != nil || count != 0 {
			t.Fatalf("expired owner renewed the lease: %d (%v)", count, err)
		}
		reclaimed, err := q.ClaimNativePostgresBackupVerification(ctx, catalog, params)
		if err != nil || reclaimed.ID != claim.ID || reclaimed.LeaseToken != params.LeaseToken || !reclaimed.StartedAt.Time.Equal(started) {
			t.Fatalf("takeover changed the verification identity or execution window: %+v (%v)", reclaimed, err)
		}
		if count, err := q.RenewNativePostgresBackupVerificationLease(ctx, catalog, renew); err != nil || count != 0 {
			t.Fatalf("previous owner extended the replacement lease: %d (%v)", count, err)
		}
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_verifications SET lease_token=NULL, lease_until=NULL WHERE database_id=$1 AND id=$2",
			database, requestID); err != nil {
			t.Fatal(err)
		}
	})
	if objects.archiveReadBudget < pgarchive.UploadTimeout || pgarchive.UploadTimeout < 45*time.Minute {
		t.Fatalf("maximum-size archive cannot complete a slow transfer: read=%s upload=%s", objects.archiveReadBudget, pgarchive.UploadTimeout)
	}
	advance(t, worker, requestID, "restoring")
	if !readStart().Equal(started) {
		t.Fatal("retry reset the execution window")
	}
	verify.targetCapacityError = managedpostgres.ErrQuotaExceeded
	if restoring := advance(t, worker, requestID, "restoring"); restoring.ErrorCode != "target_capacity_unavailable" || verify.target != nil {
		t.Fatalf("temporary capacity loss did not report a retryable blocker: %+v", restoring)
	}
	var capacityBackoff bool
	if err := catalog.QueryRow(ctx, `SELECT retry_at > clock_timestamp() + interval '30 seconds'
		FROM native_postgres_backup_verifications WHERE database_id=$1 AND id=$2`,
		database, requestID).Scan(&capacityBackoff); err != nil || !capacityBackoff {
		t.Fatalf("temporary capacity loss did not back off: %v", err)
	}
	if !readStart().Equal(started) {
		t.Fatal("capacity retry reset the execution window")
	}
	for _, code := range []string{dbguest.ErrCodeArchivePreflightUnavailable, dbguest.ErrCodeArchiveInspectionInterrupted} {
		verify.importInterruption = code
		if restoring := advance(t, worker, requestID, "restoring"); restoring.ErrorCode != "" ||
			verify.progress.ErrorCode != code || verify.progress.OperationID != requestID ||
			verify.target == nil || verify.imports != 0 {
			t.Fatalf("temporary archive failure ended verification: %+v %+v", restoring, verify.progress)
		}
	}
	objects.interruptRead = complete.LastArchive
	if restoring := advance(t, worker, requestID, "restoring"); restoring.ErrorCode != "" ||
		verify.progress.ErrorCode != dbguest.ErrCodeArchiveUploadInterrupted {
		t.Fatalf("interrupted upload lost its retry status: %+v %+v", restoring, verify.progress)
	}
	if objects.archiveReadBudget < pgarchive.UploadTimeout {
		t.Fatalf("restore upload had only %s available", objects.archiveReadBudget)
	}
	advance(t, worker, requestID, "restoring") // pg_restore committed but acknowledgement was lost.
	if verify.target == nil || verify.imports != 1 {
		t.Fatalf("archive was not restored before restart")
	}
	// Replay after a schedule change must retain the exact run and target.
	if _, err := schedules.Set(ctx, owner, database, "04:00", dest, nil); err != nil {
		t.Fatal(err)
	}
	worker = NewBackupVerifications(NewBackupSchedules(catalog, exports, objects), objects, verify)
	replayedRun, err := worker.Start(ctx, owner, org, database, requestID)
	if err != nil || replayedRun.RunID != requestID || replayedRun.ArchiveID != claim.id {
		t.Fatalf("replayed verification: %+v %v", replayedRun, err)
	}
	advance(t, worker, requestID, "checking")
	verify.smokeError = managedpostgres.ErrUnavailable
	if checking := advance(t, worker, requestID, "checking"); checking.ErrorCode != "" || checking.CheckedAt != nil || verify.target == nil {
		t.Fatalf("temporary SQL failure ended verification: %+v", checking)
	}
	verify.smokeError = nil
	advance(t, worker, requestID, "cleaning_up")
	readCleanupStart := func() time.Time {
		t.Helper()
		var started time.Time
		if err := catalog.QueryRow(ctx, "SELECT cleanup_started_at FROM native_postgres_backup_verifications WHERE database_id=$1 AND id=$2", database, requestID).Scan(&started); err != nil {
			t.Fatal(err)
		}
		return started
	}
	cleanupStart := readCleanupStart()
	pendingCleanup := advance(t, worker, requestID, "cleaning_up")
	if cleanupStart.IsZero() || !readCleanupStart().Equal(cleanupStart) {
		t.Fatal("retry moved the start of cleanup")
	}
	if pendingCleanup.CleanupCode != "target_cleanup_pending" || pendingCleanup.FinishedAt != nil {
		t.Fatalf("cleanup reported as finished: %+v", pendingCleanup)
	}
	passed := advance(t, worker, requestID, "passed")
	if verify.imports != 1 || verify.reservations != 1 || verify.target != nil ||
		passed.CheckedAt == nil || passed.FinishedAt == nil || passed.CapturedAt == nil || passed.CleanupCode != "" {
		t.Fatalf("incomplete receipt or repeated work: %+v targets=%d imports=%d", passed, verify.reservations, verify.imports)
	}
	if _, err := catalog.Exec(ctx, "UPDATE native_postgres_exports SET expires_at=now() WHERE id=$1", claim.id); err != nil {
		t.Fatal(err)
	}
	status, err := worker.Status(ctx, owner, org, database)
	if err != nil || !status.DeliveryVerifiable || !status.VerifiedLatest || status.LastPassed == nil || status.LastPassed.RunID != requestID ||
		status.LastDeliveredAt == nil || !status.LastDeliveredAt.Equal(run.DeliveredAt) {
		t.Fatalf("verification status after legacy export expiry: %+v %v", status, err)
	}
	check, err := managedpostgres.CheckRecordedBackup(ctx, catalog, scheduleUUID(database), time.Now().UTC(), 24*time.Hour)
	if err != nil || !check.Passed || check.LatestArchiveID != claim.id {
		t.Fatalf("legacy backup failed the freshness check after export expiry: %+v %v", check, err)
	}

	t.Run("a later pass of an older archive keeps current delivery proof", func(t *testing.T) {
		olderRun, olderArchive := uuid.NewString(), uuid.NewString()
		olderKey := strings.Replace(complete.LastArchive, claim.id, olderArchive, 1)
		if _, err := catalog.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
			(database_id, id, owner_id, org_id, policy_subject, bucket_account_id, bucket_app_id, bucket_id,
			 archive_key, manifest_sha256, delivered_at, state, captured_at, checked_at, finished_at)
			SELECT database_id, $3, owner_id, org_id, policy_subject, bucket_account_id, bucket_app_id, bucket_id,
			       $4, manifest_sha256, delivered_at - interval '1 minute', 'passed',
			       captured_at - interval '1 minute', clock_timestamp(), clock_timestamp()
			FROM native_postgres_backup_verifications WHERE database_id = $1 AND id = $2`, database, requestID, olderRun, olderKey); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := catalog.Exec(ctx, "DELETE FROM native_postgres_backup_verifications WHERE database_id = $1 AND id = $2", database, olderRun); err != nil {
				t.Error(err)
			}
		})
		status, err := worker.Status(ctx, owner, org, database)
		if err != nil || !status.VerifiedLatest || status.LastPassed == nil || status.LastPassed.RunID != requestID ||
			status.LatestRun == nil || status.LatestRun.RunID != olderRun {
			t.Fatalf("the older archive displaced the current receipt: %+v (%v)", status, err)
		}
		check, err := managedpostgres.CheckRecordedBackup(ctx, catalog, scheduleUUID(database), time.Now().UTC(), 24*time.Hour)
		if err != nil || !check.Passed || check.LastPassed == nil || check.LastPassed.RunID != requestID {
			t.Fatalf("the freshness check lost proof for the current delivery: %+v (%v)", check, err)
		}
	})

	for _, tc := range []struct {
		name, key, code     string
		verifiedBeforeRetry bool
	}{
		{"corrupt dump", complete.LastArchive, "archive_integrity_failed", true},
		{"replaced manifest", complete.LastArchive + ".manifest.json", "manifest_integrity_failed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_verifications SET created_at=created_at - interval '2 minutes' WHERE database_id=$1", database); err != nil {
				t.Fatal(err)
			}
			badID := uuid.NewString()
			if _, err := worker.Start(ctx, owner, org, database, badID); err != nil {
				t.Fatal(err)
			}
			queued, err := worker.Status(ctx, owner, org, database)
			if err != nil || queued.VerifiedLatest != tc.verifiedBeforeRetry || queued.LatestRun == nil ||
				queued.LatestRun.RunID != badID || queued.LastPassed == nil || queued.LastPassed.RunID != requestID {
				t.Fatalf("queuing a retry changed the previous verdict: %+v (%v)", queued, err)
			}
			previous := objects.objects[tc.key]
			bad := bytes.Clone(previous)
			bad[len(bad)-1] ^= 1
			objects.objects[tc.key] = bad
			defer func() { objects.objects[tc.key] = previous }()
			advance(t, worker, badID, "cleaning_up")
			failed := advance(t, worker, badID, "failed")
			if failed.ErrorCode != tc.code || failed.CheckedAt != nil || verify.reservations != 1 || verify.imports != 1 {
				t.Fatalf("invalid delivery reached restore: %+v", failed)
			}
			status, err := worker.Status(ctx, owner, org, database)
			if err != nil || status.VerifiedLatest || status.LastPassed == nil || status.LastPassed.RunID != requestID {
				t.Fatalf("last passing evidence or latest failure lost: %+v %v", status, err)
			}
		})
	}
	t.Run("rejected SQL login starts cleanup", func(t *testing.T) {
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_verifications SET created_at=created_at - interval '2 minutes' WHERE database_id=$1", database); err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		if _, err := worker.Start(ctx, owner, org, database, id); err != nil {
			t.Fatal(err)
		}
		advance(t, worker, id, "restoring")
		advance(t, worker, id, "checking")
		verify.smokeError = pgerrors.ErrAuthenticationFailed
		defer func() { verify.smokeError = nil }()
		advance(t, worker, id, "cleaning_up")
		advance(t, worker, id, "cleaning_up")
		failed := advance(t, worker, id, "failed")
		if failed.ErrorCode != "smoke_check_authentication_failed" || failed.CheckedAt != nil || verify.target != nil {
			t.Fatalf("rejected login did not release the verification target: %+v", failed)
		}
	})

	before, err := schedules.Get(ctx, owner, org, database)
	if err != nil {
		t.Fatal(err)
	}
	on := true
	enabled, err := schedules.Set(ctx, owner, database, before.DailyAtUTC, dest, &on)
	if err != nil || !enabled.VerifyAfterDelivery || !enabled.NextRunAt.Equal(before.NextRunAt) || enabled.LastArchive != before.LastArchive {
		t.Fatalf("enable verification without moving the schedule: %+v (%v)", enabled, err)
	}
	if err := worker.admitScheduledVerification(ctx); err != nil {
		t.Fatal(err)
	}
	if status, err := worker.Status(ctx, owner, org, database); err != nil || status.VerificationPending ||
		status.LatestRun == nil || status.LatestRun.ArchiveID != claim.id {
		t.Fatalf("opt-in backfilled a previous delivery: %+v (%v)", status, err)
	}

	// A deliberate manual recheck of the old archive can still be active
	// when the next delivery completes.
	if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_verifications SET created_at=created_at - interval '2 minutes' WHERE database_id=$1", database); err != nil {
		t.Fatal(err)
	}
	olderRun := uuid.NewString()
	if _, err := worker.Start(ctx, owner, org, database, olderRun); err != nil {
		t.Fatal(err)
	}
	var scheduledDue time.Time
	deliverNext := func(t *testing.T) string {
		t.Helper()
		if err := catalog.QueryRow(ctx, "UPDATE native_postgres_backup_schedules SET next_run_at=now(), retry_at=now() WHERE database_id=$1 RETURNING next_run_at", database).Scan(&scheduledDue); err != nil {
			t.Fatal(err)
		}
		sweepNow(t)
		backup, err := exports.claim(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := exports.run(ctx, backup); err != nil {
			t.Fatal(err)
		}
		sweepNow(t)
		return backup.id
	}
	newest := deliverNext(t)
	status, err = worker.Status(ctx, owner, org, database)
	if err != nil || status.LatestArchiveID != newest || status.VerifiedLatest ||
		!status.VerificationPending || status.VerificationBlocker != "previous_verification_active" ||
		status.LastPassed == nil || status.LastPassed.RunID != requestID || status.LatestRun == nil || status.LatestRun.RunID != olderRun {
		t.Fatalf("new archive should wait for the old run and preserve its proof: %+v (%v)", status, err)
	}
	if err := worker.admitScheduledVerification(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.Start(ctx, owner, org, database, uuid.NewString()); !errors.Is(err, ErrBackupVerificationBusy) {
		t.Fatalf("manual start raced scheduled admission: %v", err)
	}
	advance(t, worker, olderRun, "restoring")
	advance(t, worker, olderRun, "checking")
	advance(t, worker, olderRun, "cleaning_up")
	advance(t, worker, olderRun, "cleaning_up")
	advance(t, worker, olderRun, "passed")

	// Independent workers may race after a restart. The receipt and the
	// consumption of the pending delivery commit together.
	restarted := NewBackupVerifications(NewBackupSchedules(catalog, exports, objects), objects, verify)
	var admissions sync.WaitGroup
	for _, verifier := range []*BackupVerifications{worker, restarted} {
		admissions.Go(func() {
			if err := verifier.admitScheduledVerification(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	admissions.Wait()
	if err := restarted.admitScheduledVerification(ctx); err != nil {
		t.Fatal(err)
	}
	status, err = restarted.Status(ctx, owner, org, database)
	if err != nil || !status.VerifyAfterDelivery || status.VerificationPending || status.VerifiedLatest ||
		status.LastPassed == nil || status.LastPassed.ArchiveID != claim.id ||
		status.LatestRun == nil || status.LatestRun.ArchiveID != newest || status.LatestRun.State != "queued" {
		t.Fatalf("queued verification did not pin the delivered archive: %+v (%v)", status, err)
	}
	newestRun := status.LatestRun.RunID
	advance(t, restarted, newestRun, "restoring")
	advance(t, restarted, newestRun, "checking")
	advance(t, restarted, newestRun, "cleaning_up")
	advance(t, restarted, newestRun, "cleaning_up")
	if status, err := worker.Status(ctx, owner, org, database); err != nil || status.VerifiedLatest ||
		status.LastPassed == nil || status.LastPassed.ArchiveID != claim.id || status.LatestRun == nil || status.LatestRun.RunID != newestRun {
		t.Fatalf("cleanup pending should retain the previous pass: %+v (%v)", status, err)
	}
	advance(t, restarted, newestRun, "passed")
	if err := restarted.admitScheduledVerification(ctx); err != nil {
		t.Fatal(err)
	}
	status, err = worker.Status(ctx, owner, org, database)
	if err != nil || !status.VerifiedLatest || status.LastPassed == nil || status.LastPassed.RunID != newestRun {
		t.Fatalf("newest verified receipt missing: %+v (%v)", status, err)
	}
	var count int
	if err := catalog.QueryRow(ctx, "SELECT count(*) FROM native_postgres_backup_verifications WHERE database_id=$1 AND archive_key LIKE '%/' || $2 || '.dump'", database, newest).Scan(&count); err != nil || count != 1 {
		t.Fatalf("automatic verification count = %d (%v)", count, err)
	}
	timings, err := sqlc.New().ReadNativePostgresScheduledBackupTimings(ctx, catalog, sqlc.ReadNativePostgresScheduledBackupTimingsParams{
		DatabaseIds: []pgtype.UUID{scheduleUUID(database)}, OrgID: org,
		EvaluatedAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil || len(timings) != 1 || len(timings[0].DurationSeconds) != 1 || status.LastPassed.FinishedAt == nil {
		t.Fatalf("expected only the automatic verification in timing history: %+v (%v)", timings, err)
	}
	duration := time.Duration(timings[0].DurationSeconds[0] * float64(time.Second))
	if delta := duration - status.LastPassed.FinishedAt.Sub(scheduledDue); delta < -time.Microsecond || delta > time.Microsecond {
		t.Fatalf("sample did not include the time from scheduled start through cleanup: %s", delta)
	}

	skippedArchive := deliverNext(t)
	before, err = schedules.Get(ctx, owner, org, database)
	if err != nil || !before.VerifyAfterDelivery {
		t.Fatalf("automatic verification policy was lost: %+v (%v)", before, err)
	}
	off := false
	disabled, err := schedules.Set(ctx, owner, database, before.DailyAtUTC, dest, &off)
	if err != nil || disabled.VerifyAfterDelivery || !disabled.NextRunAt.Equal(before.NextRunAt) {
		t.Fatalf("disable future verifications without moving schedule: %+v (%v)", disabled, err)
	}
	if err := restarted.admitScheduledVerification(ctx); err != nil {
		t.Fatal(err)
	}
	status, err = worker.Status(ctx, owner, org, database)
	if err != nil || status.VerificationPending || status.LatestArchiveID != skippedArchive || status.LatestRun == nil || status.LatestRun.RunID != newestRun {
		t.Fatalf("disabled policy admitted pending verification: %+v (%v)", status, err)
	}
	if err := schedules.Delete(ctx, owner, org, database); err != nil {
		t.Fatal(err)
	}
	if _, err := schedules.Get(ctx, owner, org, database); !errors.Is(err, managedpostgres.ErrNotFound) || len(objects.objects) != 6 {
		t.Fatalf("schedule deletion affected backup objects: %v", err)
	}

	t.Run("approved refresh follows its archive through cleanup", func(t *testing.T) {
		if _, err := schedules.Set(ctx, owner, database, "03:00", dest, &on); err != nil {
			t.Fatal(err)
		}
		stale, _, err := schedules.PlanRefresh(ctx, owner, org, database)
		if err != nil {
			t.Fatal(err)
		}
		if err := schedules.Delete(ctx, owner, org, database); err != nil {
			t.Fatal(err)
		}
		if _, err := schedules.Set(ctx, owner, database, "03:00", dest, &on); err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		if _, err := schedules.StartRefresh(ctx, owner, org, database, id, stale.PlanDigest); !errors.Is(err, ErrBackupRefreshPlanChanged) {
			t.Fatalf("accepted approval for a replaced schedule: %v", err)
		}
		plan, pin, err := schedules.PlanRefresh(ctx, owner, org, database)
		if err != nil || pin != dest || !plan.NextRunAt.After(time.Now()) {
			t.Fatalf("refresh plan: %+v %+v (%v)", plan, pin, err)
		}
		if err := schedules.sweep(ctx); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("preview triggered delivery: %v", err)
		}
		var starts sync.WaitGroup
		for range 2 {
			starts.Go(func() {
				run, err := schedules.StartRefresh(ctx, owner, org, database, id, plan.PlanDigest)
				if err != nil || run.OperationID != id || run.State != "exporting" {
					t.Errorf("start or replay refresh: %+v (%v)", run, err)
				}
			})
		}
		starts.Wait()
		if t.Failed() {
			return
		}
		if _, err := schedules.StartRefresh(ctx, owner, org, database, uuid.NewString(), plan.PlanDigest); !errors.Is(err, ErrBackupRefreshBusy) {
			t.Fatalf("second refresh bypassed reservation: %v", err)
		}
		if _, err := schedules.Set(ctx, owner, database, "04:00", dest, &off); !errors.Is(err, managedpostgres.ErrConflict) {
			t.Fatalf("approved delivery destination allowed to drift: %v", err)
		}
		captures, stored := driver.captures, len(objects.objects)
		sweepNow(t)
		refreshExport, err := exports.claim(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := exports.run(ctx, refreshExport); err != nil {
			t.Fatal(err)
		}
		sweepNow(t)
		if driver.captures != captures+1 || len(objects.objects) != stored+2 {
			t.Fatalf("replay did not produce exactly one archive and manifest: captures=%d objects=%d", driver.captures-captures, len(objects.objects)-stored)
		}
		scheduled, err := schedules.Get(ctx, owner, org, database)
		if err != nil || !scheduled.NextRunAt.Equal(plan.NextRunAt) || !scheduled.VerifyAfterDelivery {
			t.Fatalf("refresh changed scheduled cadence: %+v (%v)", scheduled, err)
		}
		read := func(want string) api.ManagedPostgresBackupRefresh {
			t.Helper()
			run, err := schedules.GetRefresh(ctx, owner, org, database, id, "")
			if err != nil || run.State != want || run.ArchiveID != refreshExport.id {
				t.Fatalf("refresh state %s: %+v (%v)", want, run, err)
			}
			return run
		}
		read("awaiting_verification")
		// Make a staging slot available for the later scheduled export. The
		// archived bytes and recorded manifest remain in the private bucket.
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_exports SET expires_at=clock_timestamp() WHERE id=$1", claim.id); err != nil {
			t.Fatal(err)
		}
		nextArchive := deliverNext(t)
		if _, err := sqlc.New().AdmitNativePostgresRefreshVerification(ctx, catalog); err != nil {
			t.Fatal(err)
		}
		run := read("verifying")
		if run.Verification == nil || run.Verification.ArchiveID != refreshExport.id || run.Verification.ArchiveID == nextArchive {
			t.Fatalf("verification moved to the later scheduled archive: %+v", run)
		}
		verifierID := run.Verification.RunID
		advance(t, worker, verifierID, "restoring")
		advance(t, worker, verifierID, "checking")
		advance(t, worker, verifierID, "cleaning_up")
		advance(t, worker, verifierID, "cleaning_up")
		run = read("cleaning_up")
		if run.Done() || run.FinishedAt != nil || run.Verification.CleanupCode != "target_cleanup_pending" {
			t.Fatalf("refresh finished before cleanup: %+v", run)
		}
		advance(t, worker, verifierID, "passed")
		run = read("passed")
		if run.FinishedAt == nil || run.Verification.CheckedAt == nil || verify.target != nil {
			t.Fatalf("refresh success lacks proof or cleanup: %+v", run)
		}
		replay, err := schedules.StartRefresh(ctx, owner, org, database, id, plan.PlanDigest)
		if err != nil || replay.ArchiveID != run.ArchiveID || replay.State != run.State {
			t.Fatalf("replay moved the completed refresh: %+v (%v)", replay, err)
		}
	})

	t.Run("refresh verification admission expires behind older cleanup", func(t *testing.T) {
		db, refreshID, olderID := uuid.NewString(), uuid.NewString(), uuid.NewString()
		if _, err := catalog.Exec(ctx, "INSERT INTO managed_postgres_databases VALUES ($1,$2,$3,'ready')", db, owner, org); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := catalog.Exec(ctx, "DELETE FROM native_postgres_backup_verifications WHERE database_id=$1", db); err != nil {
				t.Error(err)
			}
			if _, err := catalog.Exec(ctx, "DELETE FROM managed_postgres_databases WHERE id=$1", db); err != nil {
				t.Error(err)
			}
		})
		if _, err := catalog.Exec(ctx, "INSERT INTO native_postgres_backup_refreshes "+
			"(database_id, id, owner_id, org_id, policy_subject, configuration_id, plan_digest, bucket_account_id, bucket_app_id, bucket_id, "+
			"state, delivered_at, archive_key, manifest_sha256) "+
			"VALUES ($1,$2,$3,$4,$3,gen_random_uuid(),'digest',$5,$6,$7,'awaiting_verification',now(),'fresh.dump',repeat('a',64))",
			db, refreshID, owner, org, dest.BucketAccountID, dest.BucketAppID, dest.BucketID); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(ctx, "INSERT INTO native_postgres_backup_verifications "+
			"(database_id, id, owner_id, org_id, policy_subject, bucket_account_id, bucket_app_id, bucket_id, "+
			"archive_key, manifest_sha256, delivered_at, state, cleanup_code, cleanup_started_at) "+
			"SELECT database_id,$2,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,"+
			"'older.dump',manifest_sha256,now()-interval '4 hours','cleaning_up','target_cleanup_pending',now()-interval '4 hours' "+
			"FROM native_postgres_backup_refreshes WHERE database_id=$1", db, olderID); err != nil {
			t.Fatal(err)
		}
		q := sqlc.New()
		if err := q.ReconcileNativePostgresBackupRefreshes(ctx, catalog); err != nil {
			t.Fatal(err)
		}
		if _, err := q.AdmitNativePostgresRefreshVerification(ctx, catalog); err != nil {
			t.Fatal(err)
		}
		waiting, err := schedules.GetRefresh(ctx, owner, org, db, refreshID, "")
		if err != nil || waiting.State != "awaiting_verification" || waiting.Verification != nil {
			t.Fatalf("recent refresh did not wait for older cleanup: %+v (%v)", waiting, err)
		}
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_refreshes SET delivered_at=now()-interval '4 hours' WHERE database_id=$1", db); err != nil {
			t.Fatal(err)
		}
		if err := q.ReconcileNativePostgresBackupRefreshes(ctx, catalog); err != nil {
			t.Fatal(err)
		}
		failed, err := schedules.GetRefresh(ctx, owner, org, db, refreshID, "")
		if err != nil || failed.State != "failed" || failed.ErrorCode != "verification_admission_timeout" ||
			failed.FinishedAt == nil || failed.DeliveredAt == nil || failed.ArchiveID != waiting.ArchiveID || failed.Verification != nil {
			t.Fatalf("expired refresh did not retain a terminal delivery receipt: %+v (%v)", failed, err)
		}
		older, err := q.GetNativePostgresBackupVerification(ctx, catalog, sqlc.GetNativePostgresBackupVerificationParams{
			DatabaseID: scheduleUUID(db), ID: scheduleUUID(olderID), OwnerID: owner, OrgID: org,
		})
		if err != nil || older.State != "cleaning_up" || older.FinishedAt.Valid || older.CleanupCode != "target_cleanup_pending" {
			t.Fatalf("refresh deadline disturbed the older verification: %+v (%v)", older, err)
		}
		_, err = q.InsertNativePostgresBackupRefresh(ctx, catalog, sqlc.InsertNativePostgresBackupRefreshParams{
			DatabaseID: scheduleUUID(db), ID: scheduleUUID(uuid.NewString()), OwnerID: owner, OrgID: org, PolicySubject: owner,
			ConfigurationID: scheduleUUID(uuid.NewString()), PlanDigest: "new-digest", BucketAccountID: scheduleUUID(dest.BucketAccountID),
			BucketAppID: scheduleUUID(dest.BucketAppID), BucketID: scheduleUUID(dest.BucketID),
		})
		if err != nil {
			t.Fatalf("expired receipt still held the active refresh slot: %v", err)
		}
	})

	t.Run("waiting backup batch retains its terminal blocker", func(t *testing.T) {
		environment, second := uuid.NewString(), uuid.NewString()
		if _, err := catalog.Exec(ctx, "INSERT INTO project_environments VALUES ($1)", environment); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(ctx, "INSERT INTO managed_postgres_databases VALUES ($1,$2,$3,'ready')", second, owner, org); err != nil {
			t.Fatal(err)
		}
		scope := BackupBatchScope{ID: uuid.NewString(), EnvironmentID: environment, OwnerID: owner, OrgID: org}
		preview := api.ProjectEnvironmentBackupBatchPlan{
			BatchID: scope.ID, EnvironmentID: environment, Environment: "production", PlanDigest: strings.Repeat("a", 64),
			Databases: []api.ProjectEnvironmentBackupBatchDatabase{
				{DatabaseID: database, Action: "refresh"}, {DatabaseID: second, Action: "refresh"},
			},
		}
		authority := &BackupBatchAuthority{KeyID: uuid.NewString()}
		if err := schedules.CreateBackupBatch(ctx, scope, preview, strings.Repeat("b", 64), authority); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_refresh_batches SET created_at=now()-interval '31 days', error_code='schedule_busy' WHERE id=$1", scope.ID); err != nil {
			t.Fatal(err)
		}
		read := func(wantState string) api.ProjectEnvironmentBackupBatch {
			t.Helper()
			batch, _, err := schedules.GetBackupBatch(ctx, scope)
			if err != nil || batch.State != wantState || batch.Code != "schedule_busy" {
				t.Fatalf("expected %s receipt with schedule_busy, got %+v (%v)", wantState, batch, err)
			}
			return batch
		}
		q := sqlc.New()
		if err := q.PruneNativePostgresBackupRefreshBatches(ctx, catalog); err != nil {
			t.Fatal(err)
		}
		waiting := read("waiting")
		childID := waiting.Items[0].OperationID
		if _, err := catalog.Exec(ctx, `INSERT INTO native_postgres_backup_refreshes
			(database_id, id, owner_id, org_id, policy_subject, configuration_id, plan_digest, bucket_account_id, bucket_app_id, bucket_id,
			 batch_id, state, finished_at)
			VALUES ($1,$2,$3,$4,$3,gen_random_uuid(),'digest',$5,$6,$7,$8,'passed',now())`,
			database, childID, owner, org, dest.BucketAccountID, dest.BucketAppID, dest.BucketID, scope.ID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := catalog.Exec(ctx, "DELETE FROM native_postgres_backup_refreshes WHERE database_id=$1 AND id=$2", database, childID); err != nil {
				t.Error(err)
			}
		})
		claimBatch := func() BackupBatchClaim {
			t.Helper()
			claim, found, err := schedules.ClaimBackupBatch(ctx)
			if err != nil || !found || claim.Scope != scope {
				t.Fatalf("claim batch: %+v (%v)", claim, err)
			}
			return claim
		}
		claim := claimBatch()
		if expired, err := schedules.ExpireBackupBatchAdmission(ctx, claim); err != nil || expired {
			t.Fatalf("recent child should reset the admission deadline: expired=%t (%v)", expired, err)
		}
		if err := schedules.RescheduleBackupBatch(ctx, claim, 0, "schedule_busy"); err != nil {
			t.Fatal(err)
		}
		read("waiting")
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_backup_refreshes SET finished_at=now()-interval '4 hours' WHERE database_id=$1 AND id=$2", database, childID); err != nil {
			t.Fatal(err)
		}
		if expired, err := schedules.ExpireBackupBatchAdmission(ctx, claimBatch()); err != nil || !expired {
			t.Fatalf("stalled batch did not expire: expired=%t (%v)", expired, err)
		}
		blocked := read("blocked")
		if !blocked.Done() || blocked.Items[1].Refresh != nil {
			t.Fatalf("admission deadline did not settle the waiting batch: %+v", blocked)
		}
		if err := q.PruneNativePostgresBackupRefreshBatches(ctx, catalog); err != nil {
			t.Fatal(err)
		}
		read("blocked")
	})

	t.Run("approved backup batch resumes between databases", func(t *testing.T) {
		second := uuid.NewString()
		if _, err := catalog.Exec(ctx, "INSERT INTO managed_postgres_databases VALUES ($1, $2, $3, 'ready')", second, owner, org); err != nil {
			t.Fatal(err)
		}
		environment := uuid.NewString()
		if _, err := catalog.Exec(ctx, "INSERT INTO project_environments VALUES ($1)", environment); err != nil {
			t.Fatal(err)
		}
		source := &scheduledDumpSource{source: sourceDB, database: managedpostgres.Database{
			AccountID: owner, OrgID: org, ID: second, ObservedGeneration: 1,
		}}
		batchExports := New(catalog, staging, backupBatchDumpSources{database: driver, second: source}, identity.Recipient, func() []*agekey.Identity { return []*agekey.Identity{identity} })
		batchSchedules := NewBackupSchedules(catalog, batchExports, objects)
		if _, err := batchSchedules.Set(ctx, owner, second, "03:00", dest, nil); err != nil {
			t.Fatal(err)
		}
		scope := BackupBatchScope{ID: uuid.NewString(), EnvironmentID: environment, OwnerID: owner, OrgID: org}
		preview := api.ProjectEnvironmentBackupBatchPlan{
			BatchID: scope.ID, EnvironmentID: environment, Environment: "production", PlanDigest: strings.Repeat("a", 64),
		}
		for _, id := range []string{database, second} {
			plan, _, err := batchSchedules.PlanRefresh(ctx, owner, org, id)
			if err != nil {
				t.Fatal(err)
			}
			preview.Databases = append(preview.Databases, api.ProjectEnvironmentBackupBatchDatabase{DatabaseID: id, Action: "refresh", Plan: &plan})
		}
		preview.ProjectID = uuid.NewString()
		if _, err := catalog.Exec(ctx, "INSERT INTO projects (id) VALUES ($1)", preview.ProjectID); err != nil {
			t.Fatal(err)
		}
		for i, names := range [][]string{{"shop-api", "shop-reports"}, {"shop-worker"}} {
			for _, slug := range names {
				appID, bindingID := uuid.NewString(), uuid.NewString()
				if _, err := catalog.Exec(ctx, "INSERT INTO apps VALUES ($1,$2,$3,$4,'active',NULL)", appID, preview.ProjectID, owner, slug); err != nil {
					t.Fatal(err)
				}
				if _, err := catalog.Exec(ctx, "INSERT INTO managed_postgres_bindings VALUES ($1,$2,$3,$4,$3,'DATABASE_URL','ready',NULL,'default')", bindingID, appID, owner, preview.Databases[i].DatabaseID); err != nil {
					t.Fatal(err)
				}
				preview.Databases[i].Bindings = append(preview.Databases[i].Bindings, api.ProjectPromotionRecoveryBinding{
					WorkloadSlug: slug, AppID: appID, BindingID: bindingID, EnvironmentKey: "DATABASE_URL", State: "ready",
				})
			}
		}
		fingerprint := strings.Repeat("b", 64)
		for range 2 {
			if err := batchSchedules.CreateBackupBatch(ctx, scope, preview, fingerprint, nil); err != nil {
				t.Fatal(err)
			}
		}
		read := func() api.ProjectEnvironmentBackupBatch {
			t.Helper()
			run, digest, err := batchSchedules.GetBackupBatch(ctx, scope)
			if err != nil || digest != fingerprint || len(run.Items) != 2 || len(run.Plan.Databases[0].Bindings) != 2 {
				t.Fatalf("batch did not preserve its scope and deduplicated targets: %+v (%v)", run, err)
			}
			return run
		}
		items := read().Items
		start := func(i int) error {
			item := items[i]
			return batchSchedules.StartBackupBatchItem(ctx, scope, owner, item.DatabaseID, item.OperationID, preview.Databases[i].Plan.PlanDigest)
		}
		if err := start(1); !errors.Is(err, ErrBackupRefreshBusy) {
			t.Fatalf("second database started before the first passed: %v", err)
		}
		for range maxRetainedPostgresExports {
			if _, err := catalog.Exec(ctx, `INSERT INTO native_postgres_exports
				(id,database_id,owner_id,org_id,generation,state,expires_at)
				VALUES ($1,$2,$3,$4,1,'failed',clock_timestamp()+interval '1 hour')`, uuid.NewString(), database, owner, org); err != nil {
				t.Fatal(err)
			}
		}
		if err := start(0); !errors.Is(err, ErrBackupBatchExportCapacity) || read().Items[0].Refresh != nil {
			t.Fatalf("batch started without an export slot: %v", err)
		}
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_exports SET expires_at=clock_timestamp()"); err != nil {
			t.Fatal(err)
		}
		verifier := NewBackupVerifications(batchSchedules, objects, verify)
		runChild := func(i int) {
			t.Helper()
			for range 2 {
				if err := start(i); err != nil {
					t.Fatal(err)
				}
			}
			if read().Items[i].Refresh.State != "exporting" {
				t.Fatal("scheduled child is missing")
			}
			if err := batchSchedules.sweep(ctx); err != nil {
				t.Fatal(err)
			}
			job, err := batchExports.claim(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := batchExports.run(ctx, job); err != nil {
				t.Fatal(err)
			}
			if _, err := catalog.Exec(ctx, `UPDATE native_postgres_backup_schedules SET retry_at=clock_timestamp() WHERE database_id=$1`, items[i].DatabaseID); err != nil {
				t.Fatal(err)
			}
			if err := batchSchedules.sweep(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := sqlc.New().AdmitNativePostgresRefreshVerification(ctx, catalog); err != nil {
				t.Fatal(err)
			}
			for j := range 5 {
				if _, err := catalog.Exec(ctx, `UPDATE native_postgres_backup_verifications SET retry_at=clock_timestamp()
					WHERE database_id=$1 AND finished_at IS NULL`, items[i].DatabaseID); err != nil {
					t.Fatal(err)
				}
				if err := verifier.sweep(ctx); err != nil {
					t.Fatal(err)
				}
				if j == 3 && read().Items[i].Refresh.State != "cleaning_up" {
					t.Fatal("child passed before cleanup")
				}
			}
			if got := read().Items[i].Refresh; got.State != "passed" || got.ArchiveID != job.id {
				t.Fatalf("child did not verify its exact archive: %+v", got)
			}
		}
		// A second approved batch waits while this one produces newer
		// passing evidence. Its first item was selected for early refresh
		// and was already passing when it was reviewed.
		waitingScope := scope
		waitingScope.ID = uuid.NewString()
		waitingPlan := preview
		waitingPlan.BatchID = waitingScope.ID
		waitingPlan.IncludeAtRisk = true
		waitingPlan.Policy = api.ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 3600}
		if _, err := catalog.Exec(ctx, `UPDATE project_environments SET promotion_backup_policy_revision=1,
			promotion_backup_max_age_seconds=3600, promotion_backup_warn_before_seconds=1200 WHERE id=$1`, environment); err != nil {
			t.Fatal(err)
		}
		waitingPlan.Databases = append([]api.ProjectEnvironmentBackupBatchDatabase(nil), preview.Databases...)
		reviewedExpiry := time.Now().Add(15 * time.Minute)
		waitingPlan.Databases[0].FreshUntil = &reviewedExpiry
		if err := batchSchedules.CreateBackupBatch(ctx, waitingScope, waitingPlan, fingerprint, nil); err != nil {
			t.Fatal(err)
		}

		originalCaptures, originalObjects := driver.captures, len(objects.objects)
		runChild(0)
		if err := batchSchedules.FinishBackupBatch(ctx, scope, ""); err != nil || read().Done() {
			t.Fatalf("partial batch reported finished: %v", err)
		}
		batchSchedules = NewBackupSchedules(catalog, batchExports, objects)
		if resumed := read(); resumed.State != "awaiting_resume" || resumed.Items[0].OperationID != items[0].OperationID ||
			resumed.Items[1].OperationID != items[1].OperationID || resumed.Items[1].Refresh != nil {
			t.Fatalf("restart did not retain the approved children: %+v", resumed)
		}
		runChild(1)
		if err := batchSchedules.FinishBackupBatch(ctx, scope, ""); err != nil {
			t.Fatal(err)
		}
		complete := read()
		if !complete.Done() || complete.State != "finished" || driver.captures != originalCaptures+1 ||
			source.captures != 1 || len(objects.objects) != originalObjects+4 {
			t.Fatalf("expected exactly two archives and manifests: %+v", complete)
		}
		readWaiting := func() api.ProjectEnvironmentBackupBatch {
			t.Helper()
			batch, _, err := batchSchedules.GetBackupBatch(ctx, waitingScope)
			if err != nil {
				t.Fatal(err)
			}
			return batch
		}
		waiting := readWaiting()
		bindingID := waitingPlan.Databases[0].Bindings[0].BindingID
		reviewedItem := waiting.Items[0]
		for _, state := range []string{"deleting", "deleted"} {
			if _, err := catalog.Exec(ctx, "UPDATE managed_postgres_bindings SET state=$2 WHERE id=$1", bindingID, state); err != nil {
				t.Fatal(err)
			}
			if err := batchSchedules.StartBackupBatchItem(ctx, waitingScope, owner, reviewedItem.DatabaseID, reviewedItem.OperationID, waitingPlan.Databases[0].Plan.PlanDigest); !errors.Is(err, ErrBackupRefreshPlanChanged) {
				t.Fatalf("batch admitted a child while its reviewed binding was %s: %v", state, err)
			}
		}
		if _, err := catalog.Exec(ctx, "UPDATE managed_postgres_bindings SET state='ready' WHERE id=$1", bindingID); err != nil {
			t.Fatal(err)
		}
		// A first production release replaces the legacy default binding scope
		// without editing any of the binding rows saved in the batch.
		graphID, deploymentID := uuid.NewString(), uuid.NewString()
		appID := waitingPlan.Databases[0].Bindings[0].AppID
		if _, err := catalog.Exec(ctx, "INSERT INTO deployments VALUES ($1,$2,'production','live',0,now())", deploymentID, appID); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(ctx, "INSERT INTO project_release_sets VALUES ($1,$2,'production',true)", graphID, waitingPlan.ProjectID); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(ctx, "INSERT INTO project_release_members VALUES ($1,$2,$3)", graphID, appID, deploymentID); err != nil {
			t.Fatal(err)
		}
		if err := batchSchedules.StartBackupBatchItem(ctx, waitingScope, owner, reviewedItem.DatabaseID, reviewedItem.OperationID, waitingPlan.Databases[0].Plan.PlanDigest); !errors.Is(err, ErrBackupRefreshPlanChanged) {
			t.Fatalf("batch accepted a legacy binding after a production release was activated: %v", err)
		}
		if _, err := catalog.Exec(ctx, "UPDATE project_release_sets SET active=false WHERE id=$1", graphID); err != nil {
			t.Fatal(err)
		}
		for i, item := range waiting.Items {
			digest := waitingPlan.Databases[i].Plan.PlanDigest
			for range 2 {
				if err := batchSchedules.StartBackupBatchItem(ctx, waitingScope, owner, item.DatabaseID, item.OperationID, digest); err != nil {
					t.Fatal(err)
				}
			}
			refreshed, err := batchSchedules.GetRefresh(ctx, owner, org, item.DatabaseID, items[i].OperationID, digest)
			satisfied := readWaiting().Items[i]
			if err != nil || refreshed.Verification == nil || satisfied.SatisfiedByVerificationID != refreshed.Verification.RunID ||
				satisfied.OperationID != item.OperationID || satisfied.Refresh != nil {
				t.Fatalf("batch should retain the newly verified archive without creating a child: %+v, %+v (%v)", satisfied, refreshed, err)
			}
			if err := batchSchedules.FinishBackupBatch(ctx, waitingScope, ""); err != nil || readWaiting().Done() != (i == len(waiting.Items)-1) {
				t.Fatalf("skipped items did not advance or complete in order: %v", err)
			}
		}
		progress := batchSchedules.DescribeBackupBatchProgress(ctx, waitingScope, readWaiting())
		if progress.VerifiedDatabases != 0 || progress.SatisfiedDatabases != 2 || progress.EstimateStatus != "complete" {
			t.Fatalf("satisfied items are missing from completion progress: %+v", progress)
		}
		var refreshes int
		if err := catalog.QueryRow(ctx, "SELECT count(*) FROM native_postgres_backup_refreshes WHERE batch_id=$1", waitingScope.ID).Scan(&refreshes); err != nil || refreshes != 0 {
			t.Fatalf("skipped batch reserved unexpected refreshes: %d, %v", refreshes, err)
		}

		if _, err := catalog.Exec(ctx, `UPDATE native_postgres_backup_refreshes SET finished_at=clock_timestamp()-interval '31 days' WHERE batch_id=$1`, scope.ID); err != nil {
			t.Fatal(err)
		}
		if err := sqlc.New().PruneNativePostgresBackupRefreshes(ctx, catalog); err != nil || read().Items[0].Refresh == nil || read().Items[1].Refresh == nil {
			t.Fatalf("retained batch lost its child receipts: %v", err)
		}

		stillAtRisk := waitingScope
		stillAtRisk.ID = uuid.NewString()
		stillAtRiskPlan := waitingPlan
		stillAtRiskPlan.BatchID = stillAtRisk.ID
		stillAtRiskPlan.Databases = append([]api.ProjectEnvironmentBackupBatchDatabase(nil), waitingPlan.Databases...)
		stillAtRiskPlan.Databases[0].FreshUntil = nil // Stale in the reviewed plan.
		now := time.Now().UTC()
		if _, err := catalog.Exec(ctx, `UPDATE native_postgres_backup_verifications
			SET captured_at=$2 WHERE database_id=$1 AND state='passed'`, database, now.Add(-45*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(ctx, `UPDATE native_postgres_backup_schedules SET next_run_at=$2, retry_at=$2 WHERE database_id=$1`,
			database, now.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(ctx, "UPDATE native_postgres_exports SET expires_at=clock_timestamp()"); err != nil {
			t.Fatal(err)
		}
		if err := batchSchedules.CreateBackupBatch(ctx, stillAtRisk, stillAtRiskPlan, fingerprint, nil); err != nil {
			t.Fatal(err)
		}
		queued, _, err := batchSchedules.GetBackupBatch(ctx, stillAtRisk)
		if err != nil {
			t.Fatal(err)
		}
		item := queued.Items[0]
		if err := batchSchedules.StartBackupBatchItem(ctx, stillAtRisk, owner, item.DatabaseID, item.OperationID, stillAtRiskPlan.Databases[0].Plan.PlanDigest); err != nil {
			t.Fatal(err)
		}
		active, _, err := batchSchedules.GetBackupBatch(ctx, stillAtRisk)
		if err != nil || active.Items[0].SatisfiedByVerificationID != "" || active.Items[0].Refresh == nil {
			t.Fatalf("newer verification still fell within the warning window before the next run. Expected a refresh: %+v (%v)", active, err)
		}
		if err := sqlc.New().ReconcileNativePostgresBackupRefreshes(ctx, catalog); err != nil {
			t.Fatal(err)
		}
		readyRun, err := batchSchedules.GetRefresh(ctx, owner, org, database, item.OperationID, "")
		if err != nil || readyRun.State != "exporting" || readyRun.Done() {
			t.Fatalf("reconciler ended a valid reserved delivery: %+v (%v)", readyRun, err)
		}
		if _, err := catalog.Exec(ctx, "UPDATE managed_postgres_databases SET state='deleted' WHERE id=$1", database); err != nil {
			t.Fatal(err)
		}
		if err := sqlc.New().ReconcileNativePostgresBackupRefreshes(ctx, catalog); err != nil {
			t.Fatal(err)
		}
		deleted, _, err := batchSchedules.GetBackupBatch(ctx, stillAtRisk)
		if err != nil || deleted.Items[0].Refresh == nil || !deleted.Items[0].Refresh.Done() || deleted.Items[0].Refresh.ErrorCode != "source_unavailable" {
			t.Fatalf("deleted source left its batch child active: %+v (%v)", deleted, err)
		}
		released, err := batchSchedules.Get(ctx, owner, org, database)
		if err != nil || released.ActiveRunID != "" || released.State != "scheduled" {
			t.Fatalf("deleted source retained its delivery reservation: %+v (%v)", released, err)
		}
	})

}

type backupBatchDumpSources map[string]*scheduledDumpSource

func (m backupBatchDumpSources) ExportSource(ctx context.Context, owner, database string) (managedpostgres.Database, error) {
	source := m[database]
	if source == nil {
		return managedpostgres.Database{}, managedpostgres.ErrNotFound
	}
	return source.ExportSource(ctx, owner, database)
}

func (m backupBatchDumpSources) ExportDatabase(ctx context.Context, owner, database string, generation int64, dst io.Writer) (pgexport.Source, error) {
	source := m[database]
	if source == nil {
		return pgexport.Source{}, managedpostgres.ErrNotFound
	}
	return source.ExportDatabase(ctx, owner, database, generation, dst)
}

func (b *scheduledBackupObjects) OpenBackupObject(ctx context.Context, dest BackupDestination, key string) (io.ReadCloser, error) {
	if err := b.CheckBackupDestination(ctx, dest); err != nil {
		return nil, err
	}
	raw, ok := b.objects[key]
	if !ok {
		return nil, objectstorage.ErrNotFound
	}
	if strings.HasSuffix(key, ".dump") {
		deadline, _ := ctx.Deadline()
		b.archiveReadBudget = time.Until(deadline)
	}
	if b.interruptRead == key {
		b.interruptRead = ""
		return io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF)), nil
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

type backupVerificationFixture struct {
	catalog                       *pgxpool.Pool
	target                        *pgxpool.Pool
	id                            string
	progress                      managedpostgres.ImportStatus
	loseImportACK, cleanupPending bool
	importInterruption            string
	smokeError                    error
	targetCapacityError           error
	reservations, imports         int
}

func (f *backupVerificationFixture) EnsureBackupVerificationTarget(ctx context.Context, _, _, id string, _ pgarchive.Manifest) (bool, error) {
	if err := f.targetCapacityError; err != nil {
		f.targetCapacityError = nil
		return false, err
	}
	if f.target != nil {
		return f.id == id, nil
	}
	f.id = id
	f.progress = managedpostgres.ImportStatus{}
	f.cleanupPending = false
	f.reservations++
	if _, err := f.catalog.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{id}.Sanitize()); err != nil {
		return false, err
	}
	cfg := f.catalog.Config()
	cfg.ConnConfig.Database = id
	var err error
	f.target, err = pgxpool.NewWithConfig(ctx, cfg)
	return err == nil, err
}

func (f *backupVerificationFixture) BackupVerificationImportStatus(_ context.Context, _, id string) (managedpostgres.ImportStatus, error) {
	if f.target == nil || f.id != id {
		return managedpostgres.ImportStatus{}, managedpostgres.ErrNotFound
	}
	return f.progress, nil
}

func (f *backupVerificationFixture) RestoreBackupVerificationTarget(ctx context.Context, _, id, operation string, manifest pgarchive.Manifest, body io.Reader) (managedpostgres.ImportStatus, error) {
	if f.target == nil || f.id != id {
		return managedpostgres.ImportStatus{}, managedpostgres.ErrNotFound
	}
	if code := f.importInterruption; code != "" {
		f.importInterruption = ""
		f.progress = managedpostgres.ImportStatus{
			OperationID: operation, State: managedpostgres.ImportFailed, ErrorCode: code,
		}
		return f.progress, nil
	}
	restore := backupFixtureCommand(ctx, f.target, "pg_restore", "--single-transaction", "--exit-on-error", "--no-owner", "--no-acl")
	var archive bytes.Buffer
	if err := manifest.Copy(&archive, body); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			f.progress = managedpostgres.ImportStatus{
				OperationID: operation, State: managedpostgres.ImportFailed, ErrorCode: dbguest.ErrCodeArchiveUploadInterrupted,
			}
			return f.progress, nil
		}
		return managedpostgres.ImportStatus{}, err
	}
	f.imports++
	restore.Stdin = &archive
	if output, err := restore.CombinedOutput(); err != nil {
		return managedpostgres.ImportStatus{}, fmt.Errorf("restore scheduled archive: %w: %s", err, output)
	}
	f.progress = managedpostgres.ImportStatus{OperationID: operation, State: managedpostgres.ImportDone}
	if f.loseImportACK {
		f.loseImportACK = false
		return managedpostgres.ImportStatus{}, managedpostgres.ErrUnavailable
	}
	return f.progress, nil
}

func (f *backupVerificationFixture) CheckBackupVerificationTarget(ctx context.Context, _, id string) error {
	if f.target == nil || f.id != id {
		return managedpostgres.ErrNotFound
	}
	if f.smokeError != nil {
		return f.smokeError
	}
	var description string
	if err := f.target.QueryRow(ctx, "SELECT description FROM orders WHERE id=7").Scan(&description); err != nil {
		return err
	}
	if description != "paid" {
		return fmt.Errorf("restored row was %q", description)
	}
	return nil
}

func (f *backupVerificationFixture) DeleteBackupVerificationTarget(ctx context.Context, _, id string) (bool, error) {
	if f.target == nil || f.id != id {
		return true, nil
	}
	if !f.cleanupPending {
		f.cleanupPending = true
		return false, nil
	}
	err := f.closeTarget(ctx)
	return err == nil, err
}

func (f *backupVerificationFixture) closeTarget(ctx context.Context) error {
	if f.target != nil {
		f.target.Close()
		f.target = nil
	}
	if f.id != "" {
		_, err := f.catalog.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{f.id}.Sanitize())
		return err
	}
	return nil
}

func TestBackupVerificationExpiresAfterExecutionStarts(t *testing.T) {
	now := time.Now()
	run := sqlc.NativePostgresBackupVerification{
		State:     "queued",
		StartedAt: pgtype.Timestamptz{Time: now.Add(-backupVerificationExecutionTimeout - time.Minute), Valid: true},
	}
	var worker BackupVerifications
	result := worker.advance(t.Context(), run)
	if result.State != "cleaning_up" || result.ErrorCode != "verification_deadline_exceeded" {
		t.Fatalf("expired execution remained active: %+v", result)
	}

	run.State, run.ErrorCode = "restoring", "target_capacity_unavailable"
	result = worker.advance(t.Context(), run)
	if result.State != "cleaning_up" || result.ErrorCode != run.ErrorCode {
		t.Fatalf("expiration of a capacity-blocked run lost the reason: %+v", result)
	}
}
