package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// The original environment, app, deployment, instance and retained pins stay
// locked through the runtime/state CAS. Deletion cannot slip between the
// ownership check and publishing a paused or routable instance. A busy
// application-standard fence replays the whole transaction: the VM has
// already booted, and discarding it for a millisecond collision wastes it.
func (s *PgStore) PublishOwnedInstanceRuntime(ctx context.Context, p RuntimeInstancePublication) (Instance, error) {
	if err := validateRuntimeInstancePublication(p); err != nil {
		return Instance{}, err
	}
	return retryRuntimeAdmissionBusy(ctx, func() (Instance, error) {
		return s.publishOwnedInstanceRuntimeOnce(ctx, p)
	})
}

// RuntimePublicationOutcomeUnknown reports whether a failed publication may
// still have committed. A refusal from the database or the store rolled the
// whole transaction back, so only a deadline or transport failure can hide a
// commit whose acknowledgment was lost.
func RuntimePublicationOutcomeUnknown(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return false
	}
	for _, refused := range []error{ErrConflict, ErrNotFound, ErrInvalidArgument, ErrApplicationStandardRuntimeStale,
		ErrApplicationStandardsPending, ErrApplicationStandardRuntimeBusy, ErrNodeCapacity} {
		if errors.Is(err, refused) {
			return false
		}
	}
	return true
}

func (s *PgStore) publishOwnedInstanceRuntimeOnce(ctx context.Context, p RuntimeInstancePublication) (Instance, error) {
	guard, guarded, err := generationGuardedPublication(ctx, p)
	if err != nil {
		return Instance{}, err
	}
	// ADR-1741: a boot's guarded publication is one statement when the
	// database has the admission functions.
	_, prime := ctx.Value(snapshotPrimeAttemptKey{}).(snapshotPrimeAttempt)
	if guarded && !prime && p.RuntimeUpgradeColdBoot == nil && p.ExpectedState != string(StateWarm) &&
		p.ExpectedState != string(StateFrozen) && s.availableAdmissionFunctions(ctx).canPublish() {
		instance, err := s.publishOnGenerationFunction(ctx, p, guard)
		if err == nil {
			return instance, nil
		}
		if !s.publicationOverloadRemoved(ctx, err) {
			return Instance{}, fmt.Errorf("runtime publication on generation: %w", err)
		}
		// Fall through with the original generation guard and reservation.
	}
	thaw := p.ExpectedState == string(StateFrozen) && p.targetState() == string(StateRunning)
	var caps admissionCapabilities
	if thaw {
		caps, err = s.probeAdmissionFunctions(ctx, false)
		if err != nil {
			return Instance{}, fmt.Errorf("runtime publication: probe thaw admission: %w", err)
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Instance{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if !guarded {
		if err := runtimeAppConfigFenceDB(ctx, tx, p); err != nil {
			return Instance{}, fmt.Errorf("runtime publication: app config fence: %w", err)
		}
	}
	if err := checkSnapshotPrimeAttemptTx(ctx, tx, p.AppID, p.Fence.DeploymentID); err != nil {
		return Instance{}, err
	}
	if p.ExpectedState == string(StateWarm) || p.ExpectedState == string(StateFrozen) {
		fresh, err := sqlc.New().InstanceSnapshotRecoveryFresh(ctx, tx, mustPgUUID(p.InstanceID))
		if err != nil {
			return Instance{}, mapErr(err)
		}
		if !fresh {
			return Instance{}, fmt.Errorf("%w: runtime publication: snapshot recovery is no longer fresh", ErrConflict)
		}
	}
	if thaw {
		if err := caps.reserveThawDB(ctx, tx, p.InstanceID, p.NodeID); err != nil {
			return Instance{}, fmt.Errorf("runtime publication: thaw admission: %w", err)
		}
	}
	acceptance, err := prepareRuntimeUpgradeAcceptanceDB(ctx, tx, p)
	if err != nil {
		return Instance{}, fmt.Errorf("runtime publication: runtime upgrade acceptance: %w", err)
	}
	instance, err := publishOwnedRuntimeRow(ctx, tx, p)
	if err != nil {
		return Instance{}, fmt.Errorf("runtime publication: instance row %s→%s: %w", p.ExpectedState, p.targetState(), err)
	}
	saved, err := sqlc.New().SaveRuntimeInstanceConfigProof(ctx, tx, runtimeConfigProofParams(p))
	if err != nil {
		return Instance{}, fmt.Errorf("runtime publication: config proof: %w", err)
	}
	if p.Inputs != nil && p.targetState() == string(StateRunning) {
		if err := recordInstanceRuntimeConfigReceipt(ctx, tx, p.InstanceID, p.WakeID, *p.Inputs); err != nil {
			return Instance{}, fmt.Errorf("runtime publication: config receipt: %w", err)
		}
	}
	if acceptance != nil {
		if err := insertRuntimeUpgradeAcceptanceDB(ctx, tx, *acceptance); err != nil {
			return Instance{}, fmt.Errorf("runtime publication: record runtime upgrade acceptance: %w", err)
		}
	}
	// ADR-1741: the generation stands in for the fence's reads. It is taken
	// after the owner row locks above, so it cannot close a lock cycle with
	// a writer that bumps it after its own row locks.
	if guarded {
		if err := checkRuntimeGenerationTx(ctx, tx, guard); err != nil {
			return Instance{}, fmt.Errorf("runtime publication: generation: %w", err)
		}
	}
	if evidence := publicationReleaseConfigJSON(p); evidence != nil {
		if _, err := tx.Exec(ctx, "SELECT record_deployment_runtime_config($1::uuid, $2::timestamptz, $3::text, $4::jsonb)",
			instance.DeploymentID, instance.StartedAt, instance.Mode, evidence); err != nil {
			return Instance{}, fmt.Errorf("runtime publication: release config evidence: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Instance{}, err
	}
	if p.Bookkeeping != nil {
		p.Bookkeeping.SnapshotBackoffRecorded = saved.SnapshotBackoffRecorded
	}
	return instance, nil
}

// runtimeConfigProofParams saves the publication's config proof and, in the
// same statement, its bookkeeping.
func runtimeConfigProofParams(p RuntimeInstancePublication) sqlc.SaveRuntimeInstanceConfigProofParams {
	params := sqlc.SaveRuntimeInstanceConfigProofParams{
		InstanceID: mustPgUUID(p.InstanceID), EnvironmentID: mustPgUUID(p.Fence.EnvironmentID), Scope: p.Fence.Scope,
		SecretFingerprint: p.Fence.Fingerprint, ConfigFingerprint: p.ConfigFence.Fingerprint,
	}
	if b := p.Bookkeeping; b != nil {
		if b.EventKind != "" {
			params.EventKind = pgtype.Text{String: b.EventKind, Valid: true}
			params.EventData = b.EventData
		}
		if b.NotifyChannel != "" {
			params.NotifyChannel = pgtype.Text{String: b.NotifyChannel, Valid: true}
			params.NotifyPayload = pgtype.Text{String: b.NotifyPayload, Valid: true}
		}
	}
	return params
}

func (s *PgStore) InstanceRuntimeConfigFence(ctx context.Context, accountID, appID, instanceID string) (RuntimeAppConfigFence, error) {
	if err := validateRuntimeAppEnvIDs(accountID, appID, instanceID); err != nil {
		return RuntimeAppConfigFence{}, err
	}
	row, err := sqlc.New().ReadRuntimeInstanceConfigProof(ctx, s.pool, sqlc.ReadRuntimeInstanceConfigProofParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), InstanceID: mustPgUUID(instanceID),
	})
	if err != nil {
		return RuntimeAppConfigFence{}, mapErr(err)
	}
	return RuntimeAppConfigFence{SecretFence: RuntimeAppSecretFence{DeploymentID: row.DeploymentID, EnvironmentID: row.EnvironmentID,
		Scope: row.Scope, Fingerprint: row.SecretFingerprint}, Fingerprint: row.ConfigFingerprint}, nil
}

// Writers serialize on app/deployment parents. Avoid child-row locks here:
// UPDATE can already own a tuple while its BEFORE trigger waits on the parent.
func runtimeAppConfigFenceDB(ctx context.Context, db sqlc.DBTX, p RuntimeInstancePublication) error {
	q, fence := sqlc.New(), p.Fence
	if fence.EnvironmentID != "" {
		if _, err := q.LockRuntimeSecretEnvironment(ctx, db, sqlc.LockRuntimeSecretEnvironmentParams{
			EnvironmentID: mustPgUUID(fence.EnvironmentID), AccountID: mustPgUUID(p.AccountID), AppID: mustPgUUID(p.AppID), Scope: fence.Scope,
		}); err != nil {
			return fmt.Errorf("lock environment: %w", runtimeSecretFenceError(err))
		}
	}
	if _, err := q.LockRuntimeSecretApp(ctx, db, sqlc.LockRuntimeSecretAppParams{AccountID: mustPgUUID(p.AccountID), AppID: mustPgUUID(p.AppID)}); err != nil {
		return fmt.Errorf("lock app: %w", runtimeSecretFenceError(err))
	}
	owner, err := q.LockRuntimeSecretOwner(ctx, db, sqlc.LockRuntimeSecretOwnerParams{
		AccountID: mustPgUUID(p.AccountID), AppID: mustPgUUID(p.AppID), InstanceID: mustPgUUID(p.InstanceID), RequireActive: true,
	})
	if err != nil {
		return fmt.Errorf("lock active instance owner: %w", runtimeSecretFenceError(err))
	}
	if pgUUIDString(owner.DeploymentID) != fence.DeploymentID || owner.Scope != fence.Scope {
		return fmt.Errorf("%w: instance runs deployment %s scope %q, the wake fenced deployment %s scope %q",
			ErrConflict, pgUUIDString(owner.DeploymentID), owner.Scope, fence.DeploymentID, fence.Scope)
	}
	if _, err := q.LockRuntimeConfigWorkloadSpec(ctx, db, owner.DeploymentID); err != nil {
		return fmt.Errorf("lock workload spec: %w", runtimeSecretFenceError(err))
	}
	snapshot, err := runtimeAppValuesDB(ctx, db, p.AccountID, p.AppID, fence.DeploymentID)
	if err != nil {
		return fmt.Errorf("read app values: %w", runtimeSecretFenceError(err))
	}
	current, err := NewRuntimeAppConfigFence(snapshot)
	switch {
	case err != nil:
		return fmt.Errorf("%w: rebuild app config fence: %w", ErrConflict, err)
	case current.SecretFence != fence:
		return fmt.Errorf("%w: secrets changed since the wake read them", ErrRuntimeValuesChanged)
	case current != p.ConfigFence:
		return fmt.Errorf("%w: app config changed since the wake read it", ErrRuntimeValuesChanged)
	}
	return nil
}

// ErrRuntimeValuesChanged is the publication fence's conflict when the app's
// configuration or secrets changed while the instance booted. It is an
// ErrConflict; a deploy's snapshot prime retries it with the new values
// instead of failing the deployment (deploy-path review P3).
var ErrRuntimeValuesChanged = fmt.Errorf("%w (runtime values changed)", ErrConflict)

func instanceFromRuntimePublication(row sqlc.PublishOwnedInstanceRuntimeRow) Instance {
	instance := Instance{ID: row.ID, AppID: row.AppID, DeploymentID: row.DeploymentID,
		State: row.State, Netns: row.Netns, GuestUID: int(row.GuestUid), HostIP: row.HostIp,
		RAMMB: int(row.RamMb), NodeID: row.NodeID, WakeID: row.WakeID, TailCount: int(row.TailCount),
		Mode: row.Mode, RequestCount: row.RequestCount,
		StartupCPUBoostUntil: timestamptzToTimePtr(row.StartupCpuBoostUntil)}
	if row.StartedAt.Valid {
		instance.StartedAt = row.StartedAt.Time
	}
	if row.LastRequestAt.Valid {
		instance.LastRequestAt = row.LastRequestAt.Time
	}
	if row.ParkedAt.Valid {
		instance.ParkedAt = row.ParkedAt.Time
	}
	if row.FrameworkReadyAt.Valid {
		stamp := row.FrameworkReadyAt.Time
		instance.FrameworkReadyAt = &stamp
	}
	return instance
}
