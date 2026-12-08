package postgresexport

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var (
	ErrBackupRefreshPlanChanged = errors.New("PostgreSQL backup refresh plan changed")
	ErrBackupRefreshBusy        = errors.New("PostgreSQL backup schedule or refresh is already active")
)

func ValidBackupRefreshDigest(digest string) bool {
	b, err := hex.DecodeString(digest)
	return err == nil && len(b) == 32 && hex.EncodeToString(b) == digest
}

func backupRefreshPlan(row sqlc.NativePostgresBackupSchedule) api.ManagedPostgresBackupRefreshPlan {
	// Advancing the daily slot does not change the reviewed configuration.
	data := fmt.Sprintf("%s:%s:%s:%s:%s:%s:%s:%d", row.DatabaseID, row.OwnerID, row.OrgID,
		row.ConfigurationID, row.BucketAccountID, row.BucketAppID, row.BucketID, row.UtcMinute)
	schedule := scheduleView(row)
	return api.ManagedPostgresBackupRefreshPlan{
		DatabaseID: schedule.DatabaseID, BucketAppID: schedule.BucketAppID, BucketID: schedule.BucketID,
		DailyAtUTC: schedule.DailyAtUTC, NextRunAt: schedule.NextRunAt, PlanDigest: backupManifestDigest([]byte(data)),
		PromotionReadinessNotice: "Delivery of the new archive can temporarily block promotion until verification and cleanup finish.",
	}
}

func (s *BackupSchedules) PlanRefresh(ctx context.Context, owner, org, database string) (api.ManagedPostgresBackupRefreshPlan, BackupDestination, error) {
	row, err := sqlc.New().GetNativePostgresBackupSchedule(ctx, s.store, sqlc.GetNativePostgresBackupScheduleParams{
		DatabaseID: scheduleUUID(database), OwnerID: owner, OrgID: org,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = managedpostgres.ErrNotFound
	}
	if err != nil {
		return api.ManagedPostgresBackupRefreshPlan{}, BackupDestination{}, err
	}
	return backupRefreshPlan(row), backupRefreshDestination(row), nil
}

func backupRefreshDestination(row sqlc.NativePostgresBackupSchedule) BackupDestination {
	return BackupDestination{
		OrgID: row.OrgID, BucketAccountID: row.BucketAccountID.String(),
		BucketAppID: row.BucketAppID.String(), BucketID: row.BucketID.String(),
	}
}

// PlanReviewedRefresh reads the schedule revision and admission blockers in one snapshot.
func (s *BackupSchedules) PlanReviewedRefresh(ctx context.Context, owner, org, database, revision string) (api.ManagedPostgresBackupRefreshPlan, BackupDestination, error) {
	snapshot, err := sqlc.New().ReadNativePostgresReviewedBackupRefresh(ctx, s.store, sqlc.ReadNativePostgresReviewedBackupRefreshParams{
		DatabaseID: scheduleUUID(database), OwnerID: owner, OrgID: org,
	})
	schedule := snapshot.NativePostgresBackupSchedule
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		err = managedpostgres.ErrNotFound
	case err != nil:
	case schedule.ConfigurationID.String() != revision:
		err = ErrBackupRefreshPlanChanged
	case snapshot.DatabaseState != string(managedpostgres.StateReady):
		err = managedpostgres.ErrUnavailable
	case schedule.RunID.Valid || snapshot.RefreshActive:
		err = ErrBackupRefreshBusy
	default:
		return backupRefreshPlan(schedule), backupRefreshDestination(schedule), nil
	}
	return api.ManagedPostgresBackupRefreshPlan{}, BackupDestination{}, err
}

// StartRefresh atomically reserves a scheduled worker slot without consuming the
// daily slot. The server owns the export and verification identifiers.
func (s *BackupSchedules) StartRefresh(ctx context.Context, owner, org, database, operation, digest string) (api.ManagedPostgresBackupRefresh, error) {
	if !validID(database) || !validID(operation) || !ValidBackupRefreshDigest(digest) {
		return api.ManagedPostgresBackupRefresh{}, managedpostgres.ErrInvalid
	}
	err := pgx.BeginFunc(ctx, s.store, func(tx pgx.Tx) error {
		return startRefreshTx(ctx, tx, owner, org, database, operation, digest, pgtype.UUID{}, "")
	})
	if err != nil {
		return api.ManagedPostgresBackupRefresh{}, err
	}
	return s.GetRefresh(ctx, owner, org, database, operation, digest)
}

func startRefreshTx(ctx context.Context, tx pgx.Tx, owner, org, database, operation, digest string, batchID pgtype.UUID, recoveryRevision string) error {
	q := sqlc.New()
	params := sqlc.GetNativePostgresBackupRefreshParams{
		DatabaseID: scheduleUUID(database), OwnerID: owner, OrgID: org, ID: scheduleUUID(operation),
	}
	row, err := q.GetNativePostgresBackupRefresh(ctx, tx, params)
	if !errors.Is(err, pgx.ErrNoRows) {
		if err == nil && (recoveryRevision != "" || batchID.Valid && row.BatchID != batchID) {
			return ErrBackupRefreshPlanChanged
		}
		return matchRefreshDigest(row, err, digest)
	}
	schedule, lockErr := q.LockNativePostgresBackupRefreshSchedule(ctx, tx, sqlc.LockNativePostgresBackupRefreshScheduleParams{
		DatabaseID: params.DatabaseID, OwnerID: owner, OrgID: org,
	})
	if lockErr != nil && !errors.Is(lockErr, pgx.ErrNoRows) {
		return lockErr
	}
	// Another retry could have admitted this request while we waited.
	row, err = q.GetNativePostgresBackupRefresh(ctx, tx, params)
	if !errors.Is(err, pgx.ErrNoRows) {
		if err == nil && (recoveryRevision != "" || batchID.Valid && row.BatchID != batchID) {
			return ErrBackupRefreshPlanChanged
		}
		return matchRefreshDigest(row, err, digest)
	}
	if errors.Is(lockErr, pgx.ErrNoRows) || backupRefreshPlan(schedule).PlanDigest != digest ||
		recoveryRevision != "" && schedule.ConfigurationID.String() != recoveryRevision {
		return ErrBackupRefreshPlanChanged
	}
	if schedule.RunID.Valid {
		return ErrBackupRefreshBusy
	}
	row, err = q.InsertNativePostgresBackupRefresh(ctx, tx, sqlc.InsertNativePostgresBackupRefreshParams{
		DatabaseID: params.DatabaseID, ID: params.ID, OwnerID: owner, OrgID: org,
		PolicySubject: managedpostgres.PolicySubject(ctx, owner), ConfigurationID: schedule.ConfigurationID,
		PlanDigest: digest, BatchID: batchID, BucketAccountID: schedule.BucketAccountID, BucketAppID: schedule.BucketAppID, BucketID: schedule.BucketID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBackupRefreshBusy
	}
	if err != nil {
		return err
	}
	count, err := q.ReserveNativePostgresBackupRefreshSchedule(ctx, tx, sqlc.ReserveNativePostgresBackupRefreshScheduleParams{
		DatabaseID: row.DatabaseID, ArchiveID: row.ArchiveID, ConfigurationID: row.ConfigurationID,
	})
	return settleBackupLease(count, err)
}

func matchRefreshDigest(row sqlc.NativePostgresBackupRefresh, err error, digest string) error {
	if err != nil {
		return err
	}
	if digest != "" && digest != row.PlanDigest {
		return ErrBackupRefreshPlanChanged
	}
	return nil
}

func (s *BackupSchedules) GetRefresh(ctx context.Context, owner, org, database, operation, digest string) (api.ManagedPostgresBackupRefresh, error) {
	if !validID(database) || !validID(operation) {
		return api.ManagedPostgresBackupRefresh{}, managedpostgres.ErrInvalid
	}
	q := sqlc.New()
	row, err := q.GetNativePostgresBackupRefresh(ctx, s.store, sqlc.GetNativePostgresBackupRefreshParams{
		DatabaseID: scheduleUUID(database), OwnerID: owner, OrgID: org, ID: scheduleUUID(operation),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ManagedPostgresBackupRefresh{}, managedpostgres.ErrNotFound
	}
	if err := matchRefreshDigest(row, err, digest); err != nil {
		return api.ManagedPostgresBackupRefresh{}, err
	}
	out := api.ManagedPostgresBackupRefresh{
		OperationID: row.ID.String(), DatabaseID: row.DatabaseID.String(), PlanDigest: row.PlanDigest,
		State: row.State, CreatedAt: row.CreatedAt.Time, ErrorCode: row.ErrorCode,
	}
	if row.FinishedAt.Valid {
		out.FinishedAt = &row.FinishedAt.Time
	}
	if row.State == "delivering" {
		export, err := s.exports.Status(ctx, owner, org, database, row.ArchiveID.String())
		switch {
		case err != nil && !errors.Is(err, managedpostgres.ErrNotFound):
			return api.ManagedPostgresBackupRefresh{}, err
		case export.State != "ready":
			out.State = "exporting"
		}
	}
	if !row.DeliveredAt.Valid {
		return out, nil
	}
	out.ArchiveID = row.ArchiveID.String()
	out.DeliveredAt = &row.DeliveredAt.Time
	if row.State == "awaiting_verification" {
		return out, nil
	}
	run, err := q.GetNativePostgresBackupVerification(ctx, s.store, sqlc.GetNativePostgresBackupVerificationParams{
		DatabaseID: row.DatabaseID, ID: row.VerificationID, OwnerID: owner, OrgID: org,
	})
	if errors.Is(err, pgx.ErrNoRows) && out.Done() {
		return out, nil
	}
	if err != nil {
		return api.ManagedPostgresBackupRefresh{}, err
	}
	receipt := managedpostgres.BackupVerificationReceipt(run)
	if !out.Done() && receipt.State == "cleaning_up" {
		out.State = receipt.State
	}
	// The verification may finish between the reads; the persisted operation
	// state remains the source of truth for completion.
	out.Verification = &receipt
	return out, nil
}
