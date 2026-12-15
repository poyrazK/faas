package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// CutoverAdmissionFence stops new VM admissions across every scope of an app.
// It is not evidence that existing VMs, requests, or database sessions stopped.
type CutoverAdmissionFence struct {
	CutoverID, AppID string
	FencedAt         time.Time
}

// FenceCutoverAdmission is internal controller plumbing. Prepare and Verify
// never call it; no customer activation endpoint is enabled by this primitive.
// The barrier has no lease expiry. Only completed cancellation can lift it in
// this slice, after every staged provider credential has been revoked.
func (s *PostgresStore) FenceCutoverAdmission(ctx context.Context, account, id string) (CutoverAdmissionFence, error) {
	q := sqlc.New()
	initial, err := q.GetManagedPostgresCutover(ctx, s.catalog, sqlc.GetManagedPostgresCutoverParams{AccountID: account, ID: id})
	if err != nil {
		return CutoverAdmissionFence{}, mapPostgresError(err)
	}
	tx, err := s.catalog.Begin(ctx)
	if err != nil {
		return CutoverAdmissionFence{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	owner, err := q.LockManagedPostgresCutoverAccount(ctx, tx, account)
	if err != nil {
		return CutoverAdmissionFence{}, mapPostgresError(err)
	}
	appID := cutoverUUID(initial.AppID)
	app, err := q.LockManagedPostgresCutoverAdmissionApp(ctx, tx, appID)
	if err != nil {
		return CutoverAdmissionFence{}, mapPostgresError(err)
	}
	if app.AccountID != account || owner == "deleted_pending" || (app.Status != "active" && app.Status != "evicted_cold") {
		return CutoverAdmissionFence{}, ErrConflict
	}
	c, err := q.LockManagedPostgresCutoverForVerification(ctx, tx, sqlc.LockManagedPostgresCutoverForVerificationParams{AccountID: account, ID: id})
	if err != nil {
		return CutoverAdmissionFence{}, mapPostgresError(err)
	}
	if c.State != string(CutoverVerified) && c.State != string(CutoverVerifying) {
		return CutoverAdmissionFence{}, ErrConflict
	}
	fence := CutoverAdmissionFence{CutoverID: id, AppID: appID, FencedAt: bindingDeliveryTime(app.ManagedPostgresAdmissionFencedAt)}
	if app.ManagedPostgresAdmissionCutoverID.Valid {
		if cutoverUUID(app.ManagedPostgresAdmissionCutoverID) != id {
			return CutoverAdmissionFence{}, ErrConflict
		}
	} else {
		// Reviewed restore switches pin their source and serving release
		// until admission is fenced. The app lock serializes this check with
		// deployment promotion and new binding reservations.
		if err := checkReviewedRestoreSwitch(ctx, tx, account, c); err != nil {
			return CutoverAdmissionFence{}, err
		}
		// The database trigger checks every member's verification against its
		// own clock after the locks, including time spent waiting for them.
		stamp, err := q.FenceManagedPostgresCutoverAdmission(ctx, tx, sqlc.FenceManagedPostgresCutoverAdmissionParams{AppID: appID, CutoverID: id})
		if err != nil {
			return CutoverAdmissionFence{}, mapPostgresError(err)
		}
		fence.FencedAt = bindingDeliveryTime(stamp)
	}
	return fence, mapPostgresError(tx.Commit(ctx))
}

func checkReviewedRestoreSwitch(ctx context.Context, tx pgx.Tx, account string, cutover sqlc.ManagedPostgresCutover) error {
	id, app, source := cutoverUUID(cutover.ID), cutoverUUID(cutover.AppID), cutoverUUID(cutover.SourceDatabaseID)
	var hash, deployment string
	err := tx.QueryRow(ctx, `
		SELECT reviewed_source_hash, from_deployment_id::text
		FROM release_database_switches
		WHERE id = $1::uuid AND account_id = $2::uuid AND app_id = $3::uuid AND scope = $4
		  AND source_database_id = $5::uuid AND reviewed_source_hash <> ''`, id, account, app, cutover.Scope, source).Scan(&hash, &deployment)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return mapPostgresError(err)
	}
	var releaseMatches bool
	err = tx.QueryRow(ctx, `
		SELECT count(*) = 1 AND coalesce(bool_and(id = $3::uuid), false)
		FROM deployments WHERE app_id = $1::uuid AND scope = $2 AND status = 'live'`, app, cutover.Scope, deployment).Scan(&releaseMatches)
	if err != nil {
		return mapPostgresError(err)
	}
	if !releaseMatches {
		return ErrRestoreSwitchPlanChanged
	}
	q := sqlc.New()
	databases, err := q.LockManagedPostgresCutoverDatabases(ctx, tx, []string{source})
	if err != nil {
		return mapPostgresError(err)
	}
	if len(databases) != 1 {
		return ErrRestoreSwitchPlanChanged
	}
	bindings, err := q.LockManagedPostgresCutoverBindings(ctx, tx, sqlc.LockManagedPostgresCutoverBindingsParams{
		AccountID: account, AppID: app, DatabaseID: source, Scope: cutover.Scope,
	})
	if err != nil {
		return mapPostgresError(err)
	}
	if restoreSwitchSQLSourceHash(databases[0], bindings) != hash {
		return ErrRestoreSwitchPlanChanged
	}
	return nil
}

func restoreSwitchSQLSourceHash(source sqlc.ManagedPostgresDatabase, bindings []sqlc.ManagedPostgresBinding) string {
	members := make([]Binding, 0, len(bindings))
	for _, binding := range bindings {
		members = append(members, bindingFromSQL(binding))
	}
	return RestoreSwitchSourceHash(databaseFromSQL(source), members)
}
