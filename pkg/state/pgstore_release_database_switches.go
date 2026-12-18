package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ DatabaseSwitchStore = (*PgStore)(nil)

func databaseSwitchFromRow(r sqlc.ReleaseDatabaseSwitch) (DatabaseSwitch, error) {
	sw := DatabaseSwitch{
		ID: pgUUIDString(r.ID), AccountID: pgUUIDString(r.AccountID), AppID: pgUUIDString(r.AppID), Scope: r.Scope,
		FromDeploymentID: dbSwitchUUID(r.FromDeploymentID), TargetDeploymentID: pgUUIDString(r.TargetDeploymentID),
		UndoneDeploymentIDs: pgUUIDStrings(r.UndoneDeploymentIds), SourceDatabaseID: pgUUIDString(r.SourceDatabaseID),
		TargetDatabaseID: dbSwitchUUID(r.TargetDatabaseID), TargetName: r.TargetName, RestorePoint: r.RestorePoint.Time.UTC(), MigrationOperationID: dbSwitchUUID(r.MigrationOperationID),
		CutoverID: dbSwitchUUID(r.CutoverID), RehearsalRunID: dbSwitchUUID(r.RehearsalRunID),
		Phase: r.Phase, FailureCode: r.FailureCode, FailureDetail: r.FailureDetail,
		RequestedBy: r.RequestedBy, ReviewedSourceHash: r.ReviewedSourceHash, CancelRequestedAt: dbSwitchTime(r.CancelRequestedAt), FencedAt: dbSwitchTime(r.FencedAt),
		DrainRequestedAt: dbSwitchTime(r.DrainRequestedAt), ReleaseSwitchedAt: dbSwitchTime(r.ReleaseSwitchedAt),
		ActivatedAt: dbSwitchTime(r.ActivatedAt), FinishedAt: dbSwitchTime(r.FinishedAt), PhaseStartedAt: r.PhaseStartedAt.Time.UTC(),
		Drain:        DatabaseSwitchDrain{Retired: int(r.DrainRetired), Parked: int(r.DrainParked), Pending: int(r.DrainPending), Blocked: int(r.DrainBlocked)},
		AttemptCount: int(r.AttemptCount), LastErrorCode: r.LastErrorCode, HealthStatus: r.HealthStatus,
		RetryAt: r.RetryAt.Time.UTC(), CreatedAt: r.CreatedAt.Time.UTC(), UpdatedAt: r.UpdatedAt.Time.UTC(),
	}
	token, until := r.LeaseToken, r.LeaseUntil
	if r.MigrationOperationID.Valid {
		token, until = r.MigrationLeaseToken, r.MigrationLeaseUntil
	}
	sw.LeaseToken, sw.LeaseUntil = token.String, dbSwitchTime(until)
	if len(r.Verification) > 0 {
		if err := json.Unmarshal(r.Verification, &sw.Verification); err != nil {
			return DatabaseSwitch{}, fmt.Errorf("decode switch verification: %w", err)
		}
	}
	return sw, nil
}

func dbSwitchUUID(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return pgUUIDString(id)
}

func dbSwitchNullUUID(id string) pgtype.UUID {
	if id == "" {
		return pgtype.UUID{}
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}
}

func dbSwitchTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	at := t.Time.UTC()
	return &at
}

func dbSwitchNullTime(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgTimestamptzUTC(*t)
}

func (s *PgStore) CreateDatabaseSwitch(ctx context.Context, sw DatabaseSwitch) (DatabaseSwitch, error) {
	if sw.RehearsalRunID == "" {
		return insertDatabaseSwitch(ctx, s.pool, sw, false)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DatabaseSwitch{}, fmt.Errorf("state: begin database switch insert: %w", mapErr(err))
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// The key-share lock conflicts with app purge's lock on the copy's runs:
	// either the purge sees this switch and waits, or the switch sees the
	// purged copy (sandbox_app_id nulled) and is refused.
	var held int
	err = tx.QueryRow(ctx, `SELECT 1 FROM api_sandbox_runs WHERE id = $1 AND sandbox_app_id IS NOT NULL FOR KEY SHARE`,
		dbSwitchNullUUID(sw.RehearsalRunID)).Scan(&held)
	if errors.Is(err, pgx.ErrNoRows) {
		return DatabaseSwitch{}, ErrDatabaseSwitchRehearsalGone
	}
	if err != nil {
		return DatabaseSwitch{}, fmt.Errorf("state: lock restore switch rehearsal run: %w", mapErr(err))
	}
	created, err := insertDatabaseSwitch(ctx, tx, sw, false)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return DatabaseSwitch{}, fmt.Errorf("state: commit database switch: %w", mapErr(err))
	}
	return created, nil
}

// ReservedDatabaseSwitchStore admits the switch and its exact target together.
// The callback must only write catalog state, never call the provider. Memory
// stores invoke it under the switch lock with a nil transaction.
type ReservedDatabaseSwitchStore interface {
	DatabaseSwitchReleaseRuns(context.Context, string, string, string) ([]ReleaseRun, error)
	CreateReservedDatabaseSwitch(context.Context, DatabaseSwitch, string, func(pgx.Tx) error) (DatabaseSwitch, error)
}

func validReservedSwitch(sw DatabaseSwitch) bool {
	return !sw.KeepsRelease() && sw.MigrationOperationID == "" && dbSwitchNullUUID(sw.ID).Valid &&
		dbSwitchNullUUID(sw.TargetDatabaseID).Valid && sw.SourceDatabaseID != sw.TargetDatabaseID
}

func (s *PgStore) CreateReservedDatabaseSwitch(ctx context.Context, sw DatabaseSwitch, reviewHash string, reserve func(pgx.Tx) error) (DatabaseSwitch, error) {
	if reserve == nil || !validReservedSwitch(sw) || !api.ValidRollbackPlanHash(reviewHash) {
		return DatabaseSwitch{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Release and schema task starts take this namespace lock before changing
	// their task rows. Take it before the quota owner locks to preserve their
	// namespace-before-org lock order.
	var namespace string
	if err := tx.QueryRow(ctx, lockDatabaseSwitchReleaseNamespace, sw.AppID).Scan(&namespace); err != nil {
		return DatabaseSwitch{}, mapErr(err)
	}
	if err := checkDatabaseSwitchReleaseReview(ctx, tx, sw, reviewHash); err != nil {
		return DatabaseSwitch{}, err
	}
	// Take the regular quota owner locks before the switch's account FK
	// takes a key-share lock. Concurrent approvals must not both try to
	// upgrade that lock. The recovery's switch FK is checked at commit.
	if err := reserve(tx); err != nil {
		return DatabaseSwitch{}, err
	}
	tag, err := tx.Exec(ctx, "UPDATE release_database_switch_recoveries SET release_review_hash=$2 WHERE switch_id=$1", sw.ID, reviewHash)
	if err != nil {
		return DatabaseSwitch{}, mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return DatabaseSwitch{}, ErrNotFound
	}
	created, err := insertDatabaseSwitch(ctx, tx, sw, true)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return DatabaseSwitch{}, err
	}
	return created, nil
}

func insertDatabaseSwitch(ctx context.Context, conn sqlc.DBTX, sw DatabaseSwitch, reserved bool) (DatabaseSwitch, error) {
	if !validNewDatabaseSwitch(sw) {
		return DatabaseSwitch{}, ErrInvalidArgument
	}
	if sw.ID == "" {
		sw.ID = uuid.NewString()
	}
	now := sw.CreatedAt
	if now.IsZero() {
		now = time.Now()
	}
	var restorePoint pgtype.Timestamptz
	var target pgtype.UUID
	if sw.MigrationOperationID == "" {
		restorePoint = pgTimestamptzUTC(sw.RestorePoint)
	}
	if reserved || sw.MigrationOperationID != "" {
		target = dbSwitchNullUUID(sw.TargetDatabaseID)
	}
	verification, err := marshalVerification(sw.Verification)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	row, err := sqlc.New().InsertReleaseDatabaseSwitch(ctx, conn, sqlc.InsertReleaseDatabaseSwitchParams{
		Verification: verification,
		ID:           mustPgUUID(sw.ID), AccountID: mustPgUUID(sw.AccountID), AppID: mustPgUUID(sw.AppID),
		Scope: normalizedDeploymentScope(sw.Scope), FromDeploymentID: dbSwitchNullUUID(sw.FromDeploymentID),
		TargetDeploymentID: mustPgUUID(sw.TargetDeploymentID), UndoneDeploymentIds: pgUUIDList(sw.UndoneDeploymentIDs),
		SourceDatabaseID: mustPgUUID(sw.SourceDatabaseID), TargetName: sw.TargetName,
		RestorePoint: restorePoint, TargetDatabaseID: target, MigrationOperationID: dbSwitchNullUUID(sw.MigrationOperationID),
		RequestedBy: sw.RequestedBy, ReviewedSourceHash: sw.ReviewedSourceHash, RehearsalRunID: dbSwitchNullUUID(sw.RehearsalRunID), Now: pgTimestamptzUTC(now),
		MaxActive: api.DatabaseSwitchesActivePerAccount,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return DatabaseSwitch{}, ErrConflict
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return DatabaseSwitch{}, ErrDatabaseSwitchesActive
		}
		return DatabaseSwitch{}, fmt.Errorf("state: insert database switch: %w", mapErr(err))
	}
	return databaseSwitchFromRow(row)
}

func (s *PgStore) DatabaseSwitch(ctx context.Context, accountID, id string) (DatabaseSwitch, error) {
	if _, err := uuid.Parse(id); err != nil {
		return DatabaseSwitch{}, ErrNotFound
	}
	if _, err := uuid.Parse(accountID); err != nil {
		return DatabaseSwitch{}, ErrNotFound
	}
	row, err := sqlc.New().GetReleaseDatabaseSwitch(ctx, s.pool, sqlc.GetReleaseDatabaseSwitchParams{ID: mustPgUUID(id), AccountID: mustPgUUID(accountID)})
	if err != nil {
		return DatabaseSwitch{}, mapErr(err)
	}
	return databaseSwitchFromRow(row)
}

func (s *PgStore) DatabaseSwitchAdmission(ctx context.Context, accountID, appID string) (appBusy bool, accountActive int, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT coalesce(bool_or(app_id = $2::uuid), false), count(*)::integer
		FROM release_database_switches
		WHERE account_id = $1::uuid AND phase NOT IN ('completed', 'failed', 'cancelled')`, accountID, appID).Scan(&appBusy, &accountActive)
	return appBusy, accountActive, mapErr(err)
}

func (s *PgStore) ListDatabaseSwitches(ctx context.Context, accountID, appID string, migration bool, limit int) ([]DatabaseSwitch, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	rows, err := sqlc.New().ListReleaseDatabaseSwitches(ctx, s.pool, sqlc.ListReleaseDatabaseSwitchesParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), Migration: migration, MaxRows: int32(limit)}) //nolint:gosec // bounded above
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]DatabaseSwitch, 0, len(rows))
	for _, r := range rows {
		sw, err := databaseSwitchFromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, sw)
	}
	return out, nil
}

func (s *PgStore) ClaimDueDatabaseSwitches(ctx context.Context, token string, now, until time.Time, limit int) ([]DatabaseSwitch, error) {
	return s.claimDueDatabaseSwitches(ctx, token, now, until, limit, pgtype.Bool{})
}

func (s *PgStore) ClaimDueDatabaseSwitchSteps(ctx context.Context, token string, now, until time.Time, limit int) ([]DatabaseSwitch, error) {
	return s.claimDueDatabaseSwitches(ctx, token, now, until, limit, pgtype.Bool{Valid: true})
}

func (s *PgStore) ClaimDueDatabaseSwitchChecks(ctx context.Context, token string, now, until time.Time, limit int) ([]DatabaseSwitch, error) {
	return s.claimDueDatabaseSwitches(ctx, token, now, until, limit, pgtype.Bool{Bool: true, Valid: true})
}

func (s *PgStore) claimDueDatabaseSwitches(ctx context.Context, token string, now, until time.Time, limit int, verificationOnly pgtype.Bool) ([]DatabaseSwitch, error) {
	if token == "" || !until.After(now) || limit <= 0 || limit > 1000 {
		return nil, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('faas.database_switch_recovery_worker','on',true)"); err != nil {
		return nil, mapErr(err)
	}
	rows, err := sqlc.New().ClaimDueReleaseDatabaseSwitches(ctx, tx, sqlc.ClaimDueReleaseDatabaseSwitchesParams{
		Token: token, LeaseUntil: pgTimestamptzUTC(until), Now: pgTimestamptzUTC(now), MaxRows: int32(limit), //nolint:gosec // bounded above
		VerificationOnly: verificationOnly,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]DatabaseSwitch, 0, len(rows))
	for _, r := range rows {
		sw, err := databaseSwitchFromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, sw)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

func (s *PgStore) RenewDatabaseSwitchCheckLease(ctx context.Context, id, token string, now, until time.Time) error {
	switchID := dbSwitchNullUUID(id)
	if !switchID.Valid || token == "" || !until.After(now) {
		return ErrInvalidArgument
	}
	rows, err := sqlc.New().RenewReleaseDatabaseSwitchCheckLease(ctx, s.pool, sqlc.RenewReleaseDatabaseSwitchCheckLeaseParams{
		ID: switchID, Token: token, Now: pgTimestamptzUTC(now), LeaseUntil: pgTimestamptzUTC(until),
	})
	if err != nil {
		return mapErr(err)
	}
	if rows == 0 {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) SaveDatabaseSwitch(ctx context.Context, sw DatabaseSwitch, now time.Time) (DatabaseSwitch, error) {
	if err := validDatabaseSwitchProgress(sw); err != nil {
		return DatabaseSwitch{}, err
	}
	if sw.LeaseToken == "" {
		return DatabaseSwitch{}, ErrConflict
	}
	delivery := databaseSwitchHealthDelivery(sw)
	if delivery.ObservedAt.IsZero() {
		return saveDatabaseSwitch(ctx, s.pool, sw, now)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	saved, err := saveDatabaseSwitch(ctx, tx, sw, now)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	if err := enqueueAppRollbackHealth(ctx, tx, delivery); err != nil {
		return DatabaseSwitch{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return DatabaseSwitch{}, err
	}
	return saved, nil
}

func saveDatabaseSwitch(ctx context.Context, conn sqlc.DBTX, sw DatabaseSwitch, now time.Time) (DatabaseSwitch, error) {
	verification, err := marshalVerification(sw.Verification)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	if sw.Phase == DatabaseSwitchCompleted && sw.HealthStatus == "failed" && sw.Verification != nil && len(sw.Verification.History) > 0 {
		if sw.Verification.Current == nil {
			return DatabaseSwitch{}, ErrInvalidArgument
		}
		row, err := sqlc.New().SaveReleaseDatabaseSwitchVerification(ctx, conn, sqlc.SaveReleaseDatabaseSwitchVerificationParams{
			ID: mustPgUUID(sw.ID), Token: sw.LeaseToken, RunID: sw.Verification.Current.ID, Verification: verification,
			Now: pgTimestamptzUTC(now), RetryAt: pgTimestamptzUTC(sw.RetryAt),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return DatabaseSwitch{}, ErrConflict
		}
		if err != nil {
			return DatabaseSwitch{}, mapErr(err)
		}
		return databaseSwitchFromRow(row)
	}
	row, err := sqlc.New().SaveReleaseDatabaseSwitch(ctx, conn, sqlc.SaveReleaseDatabaseSwitchParams{
		Verification:     verification,
		TargetDatabaseID: dbSwitchNullUUID(sw.TargetDatabaseID), CutoverID: dbSwitchNullUUID(sw.CutoverID), Phase: sw.Phase,
		FailureCode: sw.FailureCode, FailureDetail: sw.FailureDetail, LastErrorCode: sw.LastErrorCode, HealthStatus: sw.HealthStatus,
		FencedAt: dbSwitchNullTime(sw.FencedAt), DrainRequestedAt: dbSwitchNullTime(sw.DrainRequestedAt),
		ReleaseSwitchedAt: dbSwitchNullTime(sw.ReleaseSwitchedAt), ActivatedAt: dbSwitchNullTime(sw.ActivatedAt),
		FinishedAt: dbSwitchNullTime(sw.FinishedAt), PhaseStartedAt: pgTimestamptzUTC(sw.PhaseStartedAt),
		DrainRetired: int32(sw.Drain.Retired), DrainParked: int32(sw.Drain.Parked), //nolint:gosec // drain counts are bounded by the plan cap
		DrainPending: int32(sw.Drain.Pending), DrainBlocked: int32(sw.Drain.Blocked), //nolint:gosec // drain counts are bounded by the plan cap
		AttemptCount: int32(min(sw.AttemptCount, 1_000_000)), RetryAt: pgTimestamptzUTC(sw.RetryAt), //nolint:gosec // capped
		Now: pgTimestamptzUTC(now), ID: mustPgUUID(sw.ID), Token: sw.LeaseToken,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return DatabaseSwitch{}, ErrConflict
	}
	if err != nil {
		return DatabaseSwitch{}, fmt.Errorf("state: save database switch: %w", mapErr(err))
	}
	return databaseSwitchFromRow(row)
}

func (s *PgStore) RequestDatabaseSwitchCancel(ctx context.Context, accountID, appID, id string, now time.Time) (DatabaseSwitch, error) {
	if _, err := uuid.Parse(id); err != nil {
		return DatabaseSwitch{}, ErrNotFound
	}
	q := sqlc.New()
	row, err := q.RequestReleaseDatabaseSwitchCancel(ctx, s.pool, sqlc.RequestReleaseDatabaseSwitchCancelParams{
		Now: pgTimestamptzUTC(now), ID: mustPgUUID(id), AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID)})
	if err == nil {
		return databaseSwitchFromRow(row)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return DatabaseSwitch{}, mapErr(err)
	}
	current, err := q.GetReleaseDatabaseSwitchForApp(ctx, s.pool, sqlc.GetReleaseDatabaseSwitchForAppParams{
		ID: mustPgUUID(id), AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID)})
	if err != nil {
		return DatabaseSwitch{}, mapErr(err)
	}
	sw, err := databaseSwitchFromRow(current)
	if err != nil {
		return DatabaseSwitch{}, err
	}
	return sw, ErrConflict
}

func (s *PgStore) DrainingDatabaseSwitches(ctx context.Context, limit int) ([]DatabaseSwitch, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	rows, err := sqlc.New().ListDrainingReleaseDatabaseSwitches(ctx, s.pool, int32(limit)) //nolint:gosec // bounded above
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]DatabaseSwitch, 0, len(rows))
	for _, r := range rows {
		sw, err := databaseSwitchFromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, sw)
	}
	return out, nil
}

func (s *PgStore) ReleasesUndoneByDatabaseSwitches(ctx context.Context, appID, scope string) ([]string, error) {
	if !qualificationRecoveryUUIDValid(appID) {
		return nil, nil
	}
	ids, err := sqlc.New().ListReleasesUndoneByDatabaseSwitches(ctx, s.pool, sqlc.ListReleasesUndoneByDatabaseSwitchesParams{
		AppID: mustPgUUID(appID), Scope: normalizedDeploymentScope(scope)})
	if err != nil {
		return nil, mapErr(err)
	}
	return ids, nil
}
