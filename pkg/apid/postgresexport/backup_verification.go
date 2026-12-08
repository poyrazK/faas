package postgresexport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/pgarchive"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var (
	ErrNoBackupDelivery       = errors.New("no scheduled backup has been delivered to the current destination")
	ErrBackupDeliveryUnpinned = errors.New("wait for the next scheduled delivery with a recorded manifest checksum")
	ErrBackupVerificationBusy = errors.New("read the current verification status and wait before starting another run")
)

const (
	backupVerificationWorkers          = 3
	backupVerificationPollInterval     = 5 * time.Second
	backupVerificationExecutionTimeout = 3 * time.Hour
	backupVerificationCapacityCode     = "target_capacity_unavailable"
	backupVerificationCapacityRetry    = 60
)

type BackupVerificationObjects interface {
	OpenBackupObject(context.Context, BackupDestination, string) (io.ReadCloser, error)
}

type BackupVerificationDatabases interface {
	EnsureBackupVerificationTarget(context.Context, string, string, string, pgarchive.Manifest) (bool, error)
	BackupVerificationImportStatus(context.Context, string, string) (managedpostgres.ImportStatus, error)
	RestoreBackupVerificationTarget(context.Context, string, string, string, pgarchive.Manifest, io.Reader) (managedpostgres.ImportStatus, error)
	CheckBackupVerificationTarget(context.Context, string, string) error
	DeleteBackupVerificationTarget(context.Context, string, string) (bool, error)
}

type BackupVerifications struct {
	schedules *BackupSchedules
	objects   BackupVerificationObjects
	databases BackupVerificationDatabases
}

func NewBackupVerifications(schedules *BackupSchedules, objects BackupVerificationObjects, databases BackupVerificationDatabases) *BackupVerifications {
	return &BackupVerifications{schedules: schedules, objects: objects, databases: databases}
}

func backupVerificationTargetID(run sqlc.NativePostgresBackupVerification) string {
	return uuid.NewSHA1(uuid.UUID(run.DatabaseID.Bytes), []byte("portable-backup-verification:"+run.ID.String())).String()
}

func (s *BackupVerifications) Start(ctx context.Context, owner, org, database, request string) (api.ManagedPostgresBackupVerification, error) {
	run, err := s.Get(ctx, owner, org, database, request)
	if !errors.Is(err, managedpostgres.ErrNotFound) {
		return run, err
	}
	store := s.schedules.store
	q := sqlc.New()
	delivery, err := q.GetNativePostgresBackupSchedule(ctx, store, sqlc.GetNativePostgresBackupScheduleParams{DatabaseID: scheduleUUID(database), OwnerID: owner, OrgID: org})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !delivery.LastSuccessAt.Valid {
		return run, ErrNoBackupDelivery
	}
	if err != nil {
		return run, err
	}
	digest, err := s.deliveryDigest(ctx, delivery)
	if err != nil {
		return run, err
	}
	row, err := q.StartNativePostgresBackupVerification(ctx, store, sqlc.StartNativePostgresBackupVerificationParams{
		DatabaseID: delivery.DatabaseID, ID: scheduleUUID(request), OwnerID: owner, OrgID: org,
		BucketID: delivery.BucketID, ArchiveKey: delivery.LastArchiveKey, DeliveredAt: delivery.LastSuccessAt,
		PolicySubject: managedpostgres.PolicySubject(ctx, owner), LegacyManifestSha256: digest,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Another request may have admitted this ID or pinned a newer delivery.
		run, err := s.Get(ctx, owner, org, database, request)
		if errors.Is(err, managedpostgres.ErrNotFound) {
			return run, ErrBackupVerificationBusy
		}
		return run, err
	}
	if err != nil {
		return run, err
	}
	return managedpostgres.BackupVerificationReceipt(sqlc.NativePostgresBackupVerification(row)), nil
}

// deliveryDigest also handles backups delivered by older workers while their
// authenticated export record still exists. Never derive trust from the
// companion object, which customers can replace in their own bucket.
func (s *BackupVerifications) deliveryDigest(ctx context.Context, row sqlc.NativePostgresBackupSchedule) (string, error) {
	if digest, err := managedpostgres.BackupDeliveryManifestDigest(row, nil); digest != "" || err != nil {
		return digest, err
	}
	id := managedpostgres.BackupArchiveID(row.LastArchiveKey.String)
	if !validID(id) {
		return "", ErrBackupDeliveryUnpinned
	}
	export, err := s.schedules.exports.Status(ctx, row.OwnerID, row.OrgID, row.DatabaseID.String(), id)
	if errors.Is(err, managedpostgres.ErrNotFound) || err == nil && export.Manifest == nil {
		return "", ErrBackupDeliveryUnpinned
	}
	if err != nil {
		return "", err
	}
	return managedpostgres.BackupDeliveryManifestDigest(row, export.Manifest)
}

func (s *BackupVerifications) Get(ctx context.Context, owner, org, database, request string) (api.ManagedPostgresBackupVerification, error) {
	if !validID(database) || !validID(request) {
		return api.ManagedPostgresBackupVerification{}, managedpostgres.ErrInvalid
	}
	row, err := sqlc.New().GetNativePostgresBackupVerification(ctx, s.schedules.store, sqlc.GetNativePostgresBackupVerificationParams{
		DatabaseID: scheduleUUID(database), ID: scheduleUUID(request), OwnerID: owner, OrgID: org,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = managedpostgres.ErrNotFound
	}
	if err != nil {
		return api.ManagedPostgresBackupVerification{}, err
	}
	return managedpostgres.BackupVerificationReceipt(row), nil
}

func (s *BackupVerifications) Status(ctx context.Context, owner, org, database string) (api.ManagedPostgresBackupVerificationStatus, error) {
	q := sqlc.New()
	var latest, passed, deliveryVerdict sqlc.NativePostgresBackupVerification
	var delivery sqlc.NativePostgresBackupSchedule
	// Keep the request's membership and credential fence while reading both
	// sides of the queue-to-run transition from the same snapshot.
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead}
	err := pgx.BeginTxFunc(ctx, s.schedules.store, opts, func(tx pgx.Tx) error {
		params := sqlc.LatestNativePostgresBackupVerificationParams{DatabaseID: scheduleUUID(database), OwnerID: owner, OrgID: org}
		var err error
		latest, err = q.LatestNativePostgresBackupVerification(ctx, tx, params)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		passed = latest
		if latest.State != "passed" {
			params.PassedOnly = true
			passed, err = q.LatestNativePostgresBackupVerification(ctx, tx, params)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		delivery, err = q.GetNativePostgresBackupSchedule(ctx, tx, sqlc.GetNativePostgresBackupScheduleParams{
			DatabaseID: params.DatabaseID, OwnerID: owner, OrgID: org,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		params.PassedOnly = false
		params.DeliveryVerdict = true
		deliveryVerdict, err = q.LatestNativePostgresBackupVerification(ctx, tx, params)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return api.ManagedPostgresBackupVerificationStatus{}, err
	}
	var digest string
	if delivery.LastSuccessAt.Valid {
		digest, err = s.deliveryDigest(ctx, delivery)
		if err != nil && !errors.Is(err, ErrBackupDeliveryUnpinned) {
			return api.ManagedPostgresBackupVerificationStatus{}, err
		}
	}
	return managedpostgres.BackupVerificationStatus(database, latest, passed, deliveryVerdict, delivery, digest), nil
}

func (s *BackupVerifications) Run(ctx context.Context, log *slog.Logger) {
	var workers sync.WaitGroup
	for range backupVerificationWorkers {
		workers.Go(func() { s.runWorker(ctx, log) })
	}
	defer workers.Wait()

	ticker := time.NewTicker(backupVerificationPollInterval)
	defer ticker.Stop()
	var pruneAt time.Time
	for ctx.Err() == nil {
		if time.Now().After(pruneAt) {
			err := sqlc.New().PruneNativePostgresBackupVerifications(ctx, s.schedules.store)
			if err != nil && ctx.Err() == nil {
				log.Warn("PostgreSQL backup verification pruning failed", "err", err)
			}
			if err := sqlc.New().PruneNativePostgresBackupRefreshBatches(ctx, s.schedules.store); err != nil && ctx.Err() == nil {
				log.Warn("PostgreSQL backup refresh batch pruning failed", "err", err)
			}
			if err := sqlc.New().PruneNativePostgresBackupRefreshes(ctx, s.schedules.store); err != nil && ctx.Err() == nil {
				log.Warn("PostgreSQL backup refresh pruning failed", "err", err)
			}
			if err := sqlc.New().FailUnavailableNativePostgresBackupRefreshes(ctx, s.schedules.store); err != nil && ctx.Err() == nil {
				log.Warn("PostgreSQL backup refresh reconciliation failed", "err", err)
			}
			if err := sqlc.New().ExpireUnavailableReviewedBackupFirstRunDeliveries(ctx, s.schedules.store); err != nil && ctx.Err() == nil {
				log.Warn("PostgreSQL reviewed backup first-run deadline reconciliation failed", "err", err)
			}
			if err := sqlc.New().ExpireUnavailableReviewedBackupFirstRunVerifications(ctx, s.schedules.store); err != nil && ctx.Err() == nil {
				log.Warn("PostgreSQL reviewed backup verification deadline reconciliation failed", "err", err)
			}
			if err := sqlc.New().SettleDeletedSourceReviewedBackupFirstRuns(ctx, s.schedules.store); err != nil && ctx.Err() == nil {
				log.Warn("PostgreSQL reviewed backup first-run reconciliation failed", "err", err)
			}
			pruneAt = time.Now().Add(time.Minute)
		}
		if _, err := sqlc.New().AdmitNativePostgresRefreshVerification(ctx, s.schedules.store); err != nil && ctx.Err() == nil {
			log.Warn("PostgreSQL backup refresh verification admission failed", "err", err)
		}
		if err := s.admitScheduledVerification(ctx); err != nil && ctx.Err() == nil {
			log.Warn("PostgreSQL scheduled backup verification admission failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Keep archive streams and their leases independent of schedule admission.
func (s *BackupVerifications) runWorker(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(backupVerificationPollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := s.sweep(ctx); err != nil && !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			log.Warn("PostgreSQL backup verification sweep failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *BackupVerifications) admitScheduledVerification(ctx context.Context) error {
	_, err := sqlc.New().AdmitNativePostgresScheduledBackupVerification(ctx, s.schedules.store, scheduleUUID(uuid.NewString()))
	return err
}

func (s *BackupVerifications) sweep(ctx context.Context) error {
	store := s.schedules.store
	q := sqlc.New()
	run, err := q.ClaimNativePostgresBackupVerification(ctx, store, sqlc.ClaimNativePostgresBackupVerificationParams{
		LeaseToken: scheduleUUID(uuid.NewString()), LeaseSeconds: backupClaimLeaseSeconds,
	})
	if err != nil {
		return err
	}
	return runBackupClaim(ctx, func(renewCtx context.Context) (int64, error) {
		return q.RenewNativePostgresBackupVerificationLease(renewCtx, store, sqlc.RenewNativePostgresBackupVerificationLeaseParams{
			DatabaseID: run.DatabaseID, ID: run.ID, LeaseToken: run.LeaseToken, LeaseSeconds: backupClaimLeaseSeconds,
		})
	}, func(claimCtx context.Context) error {
		return s.advanceClaim(claimCtx, run)
	})
}

func (s *BackupVerifications) advanceClaim(ctx context.Context, run sqlc.NativePostgresBackupVerification) error {
	store := s.schedules.store
	q := sqlc.New()
	work, cancel := context.WithDeadline(managedpostgres.WithOwnership(ctx, run.OrgID, run.PolicySubject), backupVerificationWorkDeadline(run))
	change := s.advance(work, run)
	workErr := work.Err()
	cancel()
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if workErr != nil {
		// Effects may have committed. Keep the stage and reconcile the same
		// reserved database and import identity on the next claim.
		change = retryVerification(run)
	}
	if change.State != "passed" && change.State != "failed" {
		count, err := q.AdvanceNativePostgresBackupVerification(save, store, change)
		return settleBackupLease(count, err)
	}
	return pgx.BeginFunc(save, store, func(tx pgx.Tx) error {
		count, err := q.AdvanceNativePostgresBackupVerification(save, tx, change)
		if err := settleBackupLease(count, err); err != nil {
			return err
		}
		return q.FinishNativePostgresBackupRefreshVerification(save, tx, sqlc.FinishNativePostgresBackupRefreshVerificationParams{
			DatabaseID: run.DatabaseID, VerificationID: run.ID, State: change.State, ErrorCode: change.ErrorCode,
		})
	})
}

func backupVerificationWorkDeadline(run sqlc.NativePostgresBackupVerification) time.Time {
	now := time.Now()
	workDeadline := now.Add(32 * time.Minute)
	if run.State == "queued" || run.State == "restoring" {
		workDeadline = now.Add(64 * time.Minute)
	}
	executionDeadline := run.StartedAt.Time.Add(backupVerificationExecutionTimeout)
	if run.State != "cleaning_up" && executionDeadline.After(now) && executionDeadline.Before(workDeadline) {
		return executionDeadline
	}
	return workDeadline
}

func retryVerification(run sqlc.NativePostgresBackupVerification) sqlc.AdvanceNativePostgresBackupVerificationParams {
	retrySeconds := float64(10)
	if run.State == "restoring" && run.ErrorCode == backupVerificationCapacityCode {
		retrySeconds = backupVerificationCapacityRetry
	}
	return sqlc.AdvanceNativePostgresBackupVerificationParams{
		DatabaseID: run.DatabaseID, ID: run.ID, LeaseToken: run.LeaseToken,
		State: run.State, ErrorCode: run.ErrorCode, CleanupCode: run.CleanupCode, RetrySeconds: retrySeconds,
	}
}

func (s *BackupVerifications) advance(ctx context.Context, run sqlc.NativePostgresBackupVerification) sqlc.AdvanceNativePostgresBackupVerificationParams {
	change := retryVerification(run)
	target := backupVerificationTargetID(run)
	if run.State == "cleaning_up" {
		ok, err := s.databases.DeleteBackupVerificationTarget(ctx, run.OwnerID, target)
		if err != nil || !ok {
			change.CleanupCode = "target_cleanup_pending"
			change.RetrySeconds = 30
			return change
		}
		change.CleanupCode = ""
		change.State = "passed"
		if run.ErrorCode != "" {
			change.State = "failed"
		}
		return change
	}
	if time.Since(run.StartedAt.Time) >= backupVerificationExecutionTimeout {
		if change.ErrorCode != backupVerificationCapacityCode {
			change.ErrorCode = "verification_deadline_exceeded"
		}
		change.State = "cleaning_up"
		return change
	}
	if run.State == "checking" {
		err := s.databases.CheckBackupVerificationTarget(ctx, run.OwnerID, target)
		switch {
		case err == nil:
			change.CheckedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		case errors.Is(err, pgerrors.ErrAuthenticationFailed):
			change.ErrorCode = "smoke_check_authentication_failed"
		case errors.Is(err, managedpostgres.ErrUnavailable), errors.Is(err, managedpostgres.ErrNotReady),
			errors.Is(err, context.DeadlineExceeded):
			return change
		default:
			change.ErrorCode = "smoke_check_failed"
		}
		change.State = "cleaning_up"
		return change
	}

	dest := BackupDestination{OrgID: run.OrgID, BucketAccountID: run.BucketAccountID.String(), BucketAppID: run.BucketAppID.String(), BucketID: run.BucketID.String()}
	var code string
	switch run.State {
	case "queued":
		var manifest pgarchive.Manifest
		manifest, code = s.readManifest(ctx, dest, run)
		if code == "" {
			code = s.checkArchive(ctx, dest, run.ArchiveKey, manifest)
		}
		if code == "" {
			change.CapturedAt = pgtype.Timestamptz{Time: manifest.CapturedAt, Valid: true}
			change.State = "restoring"
		}
	case "restoring":
		change.State, code = s.restore(ctx, dest, run, target)
	}
	switch code {
	case "capacity_retry":
		change.ErrorCode = backupVerificationCapacityCode
		change.RetrySeconds = backupVerificationCapacityRetry
	case "", "retry":
		change.ErrorCode = ""
		change.RetrySeconds = 10
	default:
		change.State, change.ErrorCode = "cleaning_up", code
	}
	return change
}

func (s *BackupVerifications) readManifest(ctx context.Context, dest BackupDestination, run sqlc.NativePostgresBackupVerification) (pgarchive.Manifest, string) {
	var manifest api.ManagedPostgresExportManifest
	body, err := s.objects.OpenBackupObject(ctx, dest, run.ArchiveKey+".manifest.json")
	if err != nil {
		return pgarchive.Manifest{}, backupObjectFailure(err)
	}
	defer body.Close() //nolint:errcheck
	raw, err := io.ReadAll(io.LimitReader(body, pgarchive.ManifestLimit+1))
	if err != nil {
		return pgarchive.Manifest{}, "retry"
	}
	if len(raw) > pgarchive.ManifestLimit || backupManifestDigest(raw) != run.ManifestSha256 ||
		json.Unmarshal(raw, &manifest) != nil || !manifest.ArchiveManifest().Valid() {
		return pgarchive.Manifest{}, "manifest_integrity_failed"
	}
	return manifest.ArchiveManifest(), ""
}

func (s *BackupVerifications) checkArchive(ctx context.Context, dest BackupDestination, key string, manifest pgarchive.Manifest) string {
	body, err := s.objects.OpenBackupObject(ctx, dest, key)
	if err != nil {
		return backupObjectFailure(err)
	}
	defer body.Close() //nolint:errcheck
	if err := manifest.Copy(io.Discard, body); err != nil {
		if errors.Is(err, pgarchive.ErrArchive) {
			return "archive_integrity_failed"
		}
		return "retry"
	}
	return ""
}

func backupObjectFailure(err error) string {
	switch {
	case errors.Is(err, objectstorage.ErrNotFound), errors.Is(err, state.ErrNotFound):
		return "backup_object_missing"
	case errors.Is(err, objectstorage.ErrInvalid):
		return "backup_destination_unavailable"
	default:
		return "retry"
	}
}

func (s *BackupVerifications) restore(ctx context.Context, dest BackupDestination, run sqlc.NativePostgresBackupVerification, target string) (string, string) {
	const restoring = "restoring"
	operation := run.ID.String()
	progress, err := s.databases.BackupVerificationImportStatus(ctx, run.OwnerID, target)
	switch {
	case err == nil && progress.State != managedpostgres.ImportNone:
		if progress.OperationID != operation || progress.State != managedpostgres.ImportFailed || !retryableBackupArchiveImport(progress.ErrorCode) {
			return backupImportVerificationProgress(progress, operation)
		}
	case err != nil && !errors.Is(err, managedpostgres.ErrNotFound) && !errors.Is(err, managedpostgres.ErrNotReady):
		return restoring, "retry"
	}
	manifest, code := s.readManifest(ctx, dest, run)
	if code != "" {
		return restoring, code
	}
	ready, err := s.databases.EnsureBackupVerificationTarget(ctx, run.OwnerID, run.DatabaseID.String(), target, manifest)
	switch {
	case errors.Is(err, managedpostgres.ErrUsageLimitReached):
		return restoring, backupVerificationCapacityCode
	case errors.Is(err, managedpostgres.ErrQuotaExceeded), errors.Is(err, managedpostgres.ErrBranchLimit):
		// Another verification may release its temporary database slot.
		return restoring, "capacity_retry"
	case errors.Is(err, managedpostgres.ErrBackupVerificationTargetTooSmall):
		return restoring, dbguest.ErrCodeTargetTooSmall
	case errors.Is(err, managedpostgres.ErrUnsupported), errors.Is(err, managedpostgres.ErrInvalid):
		return restoring, "target_configuration_unsupported"
	case errors.Is(err, managedpostgres.ErrNotFound):
		return restoring, "source_unavailable"
	case err != nil || !ready:
		return restoring, "retry"
	}

	body, err := s.objects.OpenBackupObject(ctx, dest, run.ArchiveKey)
	if err != nil {
		return restoring, backupObjectFailure(err)
	}
	defer body.Close() //nolint:errcheck
	// The native importer verifies the stream again before invoking
	// pg_restore. The bucket object may have changed since preflight.
	progress, err = s.databases.RestoreBackupVerificationTarget(ctx, run.OwnerID, target, operation, manifest, body)
	if errors.Is(err, pgarchive.ErrArchive) {
		return restoring, "archive_integrity_failed"
	}
	if err != nil {
		return restoring, "retry"
	}
	return backupImportVerificationProgress(progress, operation)
}

func backupImportVerificationProgress(progress managedpostgres.ImportStatus, operation string) (string, string) {
	const restoring = "restoring"
	if progress.OperationID != operation {
		return restoring, "import_identity_conflict"
	}
	switch progress.State {
	case managedpostgres.ImportDone:
		return "checking", ""
	case managedpostgres.ImportFailed:
		if retryableBackupArchiveImport(progress.ErrorCode) {
			return restoring, "retry"
		}
		switch progress.ErrorCode {
		case "target_too_small", "missing_extensions", "incompatible_extensions", "invalid_archive":
			return restoring, progress.ErrorCode
		}
		return restoring, "archive_restore_failed"
	default:
		return restoring, "retry"
	}
}

func retryableBackupArchiveImport(code string) bool {
	switch code {
	case dbguest.ErrCodeArchiveUploadInterrupted, dbguest.ErrCodeArchivePreflightUnavailable, dbguest.ErrCodeArchiveInspectionInterrupted:
		return true
	default:
		return false
	}
}
