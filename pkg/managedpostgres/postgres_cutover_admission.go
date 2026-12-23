package managedpostgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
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
	review, err := readReviewedRestoreSwitch(ctx, tx, account, initial)
	if err != nil {
		return CutoverAdmissionFence{}, err
	}
	if review.rehearsal != "" {
		// Project configuration writes lock the environment before the app.
		scope := initial.Scope
		if scope == api.DefaultEnvScope {
			scope = "production"
		}
		params := sqlc.LockReviewedEnvironmentParams{AppID: initial.AppID, Scope: scope}
		if _, err := q.LockReviewedEnvironment(ctx, tx, params); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return CutoverAdmissionFence{}, mapPostgresError(err)
		}
	}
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
		if err := checkReviewedRestoreSwitch(ctx, tx, account, c, review); err != nil {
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

type reviewedRestoreSwitch struct {
	sourceHash, deployment, rehearsal string
}

func readReviewedRestoreSwitch(ctx context.Context, tx pgx.Tx, account string, cutover sqlc.ManagedPostgresCutover) (reviewedRestoreSwitch, error) {
	var review reviewedRestoreSwitch
	err := tx.QueryRow(ctx, `
		SELECT reviewed_source_hash, from_deployment_id::text, COALESCE(rehearsal_run_id::text, '')
		FROM release_database_switches
		WHERE id = $1 AND account_id = $2 AND app_id = $3 AND scope = $4
		  AND source_database_id = $5 AND reviewed_source_hash <> ''`,
		cutover.ID, account, cutover.AppID, cutover.Scope, cutover.SourceDatabaseID).
		Scan(&review.sourceHash, &review.deployment, &review.rehearsal)
	if errors.Is(err, pgx.ErrNoRows) {
		return reviewedRestoreSwitch{}, nil
	}
	return review, mapPostgresError(err)
}

func checkReviewedRestoreSwitch(ctx context.Context, tx pgx.Tx, account string, cutover sqlc.ManagedPostgresCutover, expected reviewedRestoreSwitch) error {
	if expected.sourceHash == "" {
		return nil
	}
	q := sqlc.New()
	review, err := q.ReadReleaseReview(ctx, tx, sqlc.ReadReleaseReviewParams{AppID: cutover.AppID, Scope: cutover.Scope})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRestoreSwitchPlanChanged
	}
	if err != nil {
		return mapPostgresError(err)
	}
	if len(review.ServingDeploymentIds) != 1 || review.ServingDeploymentIds[0] != expected.deployment {
		return ErrRestoreSwitchPlanChanged
	}
	var req api.StartPostgresAppRehearsalRequest
	if expected.rehearsal != "" {
		var saved []byte
		var expectedRuntime string
		err := tx.QueryRow(ctx, `
			SELECT a.manifest #> '{api_sandbox_replay,postgres_rehearsal,request}',
				COALESCE(a.manifest #>> '{api_sandbox_replay,postgres_rehearsal,runtime_config_fingerprint}', '')
			FROM api_sandbox_runs r JOIN apps a ON a.id = r.sandbox_app_id
			WHERE r.id = $1 AND r.source_deployment_id = $2 AND r.status = 'passed'
			  AND a.account_id = $3 AND a.status = 'deleted'
			  AND a.manifest #>> '{api_sandbox_replay,parent_app_id}' = $4`,
			expected.rehearsal, expected.deployment, account, review.AppID).Scan(&saved, &expectedRuntime)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return mapPostgresError(err)
		}
		if json.Unmarshal(saved, &req) != nil || !req.Valid() || req.AppID != review.AppID ||
			req.SourceDatabaseID != cutoverUUID(cutover.SourceDatabaseID) || req.DeploymentID != expected.deployment ||
			req.SourceScope() != cutover.Scope || req.ProjectID != review.ProjectID ||
			req.EnvironmentID != review.EnvironmentID || req.ConfigurationHash != review.ConfigurationHash ||
			!api.ValidRestoreIdentityDigest(expectedRuntime) || req.RuntimeConfigFingerprint != "" && req.RuntimeConfigFingerprint != expectedRuntime {
			return ErrRestoreSwitchPlanChanged
		}
		currentRuntime, err := state.ReadRuntimeAppConfigFingerprint(ctx, tx, account, review.AppID, expected.deployment)
		if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) {
			return ErrRestoreSwitchPlanChanged
		}
		if err != nil {
			return err
		}
		if currentRuntime != expectedRuntime {
			return ErrRestoreSwitchPlanChanged
		}
	}
	source, app := cutoverUUID(cutover.SourceDatabaseID), cutoverUUID(cutover.AppID)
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
	if restoreSwitchSQLSourceHash(databases[0], bindings) != expected.sourceHash {
		return ErrRestoreSwitchPlanChanged
	}
	if expected.rehearsal != "" {
		// The rehearsal pins the only runtime binding in the app scope.
		// The app lock also serializes new bindings to other databases.
		members, err := q.AppManagedPostgresBindingInventory(ctx, tx, sqlc.AppManagedPostgresBindingInventoryParams{
			AccountID: cutover.AccountID, AppID: cutover.AppID, ScopeFilter: cutover.Scope,
		})
		if err != nil {
			return mapPostgresError(err)
		}
		count := 0
		for _, member := range members {
			if member.Access == string(CredentialMigration) {
				continue
			}
			if cutoverUUID(member.BindingID) != req.SourceBindingID || member.EnvironmentKey != req.EnvironmentKey ||
				member.State != string(BindingStateReady) || member.RotationPending {
				return ErrRestoreSwitchPlanChanged
			}
			count++
		}
		if count != 1 {
			return ErrRestoreSwitchPlanChanged
		}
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
