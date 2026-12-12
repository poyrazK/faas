package managedpg

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/credentialdelivery"
	"github.com/onebox-faas/faas/pkg/managedpostgres/credentialprobe"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

const MigrationRehearsalMaxRequestBytes = 1 << 20

func ValidMigrationRunID(value string) bool {
	return postgresrehearsal.ValidRunID(value)
}

func ValidateMigrationRehearsal(p api.PostgresMigrationRehearsalRequest) error {
	return postgresrehearsal.ValidatePlan(p)
}

type migrationRehearsalDatabases interface {
	CreateMigrationRehearsalDatabase(context.Context, string, string, string, int64) (managedpostgres.Database, error)
	WithMigrationRehearsalCredential(context.Context, string, string, managedpostgres.CredentialAccess, func(managedpostgres.CredentialMaterial) error) error
	DeleteMigrationRehearsalDatabase(context.Context, string, string) (bool, error)
}

type MigrationRehearsalWorker struct {
	Store     *MigrationRehearsalStore
	Databases migrationRehearsalDatabases
	// Ownership restores the account's personal PostgreSQL context on a worker.
	Ownership func(context.Context, string) (context.Context, error)
	Logger    *slog.Logger
}

func (w *MigrationRehearsalWorker) Run(ctx context.Context, admissionEnabled bool) {
	if admissionEnabled {
		go w.poll(ctx, "execute", w.executeNext)
	}
	// Keep cleanup running when starting new rehearsals is disabled.
	w.poll(ctx, "cleanup", w.cleanup)
}

func (w *MigrationRehearsalWorker) poll(ctx context.Context, operation string, work func(context.Context) error) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := work(ctx); err != nil && !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			// A driver or provider error can carry connection details. The
			// run receipt contains only its safe failure code and SQLSTATE.
			w.Logger.Warn("managed PostgreSQL rehearsal worker could not complete its operation", "operation", operation)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *MigrationRehearsalWorker) executeNext(ctx context.Context) error {
	r, err := w.Store.claim(ctx)
	if err != nil {
		return err
	}
	execution, cancel := context.WithDeadline(ctx, r.ExpiresAt)
	defer cancel()
	err = w.execute(execution, &r)
	if execution.Err() != nil {
		// The cleanup worker expires this attempt. A stale worker must never
		// overwrite that outcome, and the consumed SQL is never replayed.
		return execution.Err()
	}
	if r.plan.LockProbe != nil {
		if r.lockProbe.Outcome == "" {
			r.lockProbe = r.plan.LockProbe.Evidence
			if r.lockProbe.Outcome == "" {
				r.lockProbe.Outcome, r.lockProbe.Code = api.PostgresMigrationLockProbeSkipped, "rehearsal_did_not_reach_index"
			}
		}
		if err := w.Store.saveLockProbe(execution, r); err != nil && w.Logger != nil {
			w.Logger.Warn("could not store PostgreSQL migration lock probe", "app_id", r.AppID, "run", r.RunID)
		}
	}
	if r.plan.Traffic != nil || len(r.plan.TrafficWorkloads) != 0 || r.writers != nil {
		if err := w.Store.saveTraffic(execution, r); err != nil && w.Logger != nil {
			w.Logger.Warn("could not store PostgreSQL migration traffic evidence", "app_id", r.AppID, "run", r.RunID)
		}
	}
	if err != nil {
		r.Status, r.Code, r.SQLState = "failed", rehearsalFailureCode(err), postgresrehearsal.SQLState(err)
	} else if phase, code, failure := (postgresrehearsal.SQLExecution{BaseSmoke: r.BaseSmoke, HeadSmoke: r.HeadSmoke}).SmokeFailure(); failure != nil {
		r.Status, r.Step, r.Code = "failed", phase, code
	} else {
		r.Status, r.Step = "passed", "complete"
	}
	return w.Store.save(execution, r)
}

func (w *MigrationRehearsalWorker) execute(ctx context.Context, r *rehearsalRun) error {
	r.initializeWorkloadEvidence()
	r.writers = r.plan.WriterSetup
	ctx, err := w.Ownership(ctx, r.account)
	if err != nil {
		return err
	}
	if r.plan.WriterWork != nil {
		return w.executeWriters(ctx, r)
	}
	if len(r.plan.TrafficWorkloads) != 0 {
		return w.executeWorkloads(ctx, r)
	}
	return w.executeCase(ctx, r, 0)
}

func (w *MigrationRehearsalWorker) executeCase(ctx context.Context, r *rehearsalRun, expectedMajor int16) error {
	r.traffic = nil
	if err := w.prepareDatabase(ctx, r); err != nil {
		return err
	}
	if expectedMajor != 0 && r.TestedPostgresMajor != expectedMajor {
		return errWorkloadPostgresMajorChanged
	}
	withRole := func(access managedpostgres.CredentialAccess) postgresrehearsal.SQLSession {
		return func(ctx context.Context, run func(*pgx.Conn, string) error) error {
			return w.withSQL(ctx, r, access, run)
		}
	}
	if r.plan.Traffic != nil {
		r.traffic = make(map[int]api.PostgresMigrationTraffic)
	}
	result, err := postgresrehearsal.ExecuteSQLPlan(ctx, r.plan.PostgresMigrationRehearsalRequest, postgresrehearsal.SQLExecutionHooks{
		Migration: withRole(managedpostgres.CredentialMigration),
		Runtime:   withRole(managedpostgres.CredentialReadWrite),
		OnPhase: func(state postgresrehearsal.SQLExecution) error {
			r.Step, r.BaseSmoke, r.HeadSmoke = state.Phase, state.BaseSmoke, state.HeadSmoke
			return w.Store.save(ctx, *r)
		},
		Candidate: func(ctx context.Context, conn *pgx.Conn, dsn string, index int, sql string) error {
			if probe := r.plan.LockProbe; probe != nil && probe.Evidence.Outcome == "" && r.lockProbe.Outcome == "" && probe.Migration == index {
				r.lockProbe = probeMigrationIndex(ctx, probe.Evidence, conn, dsn, sql)
			}
			if r.plan.Traffic != nil {
				return w.executeMigrationWithTraffic(ctx, r, conn, dsn, index, sql)
			}
			return postgresrehearsal.ExecuteSQL(ctx, conn, sql)
		},
	})
	r.BaseSmoke, r.HeadSmoke = result.BaseSmoke, result.HeadSmoke
	return err
}

func (w *MigrationRehearsalWorker) prepareDatabase(ctx context.Context, r *rehearsalRun) error {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		database, err := w.Databases.CreateMigrationRehearsalDatabase(ctx, r.account, r.SourceDatabaseID, r.DatabaseID, api.ManagedPostgresPreviewStorageLimitBytes)
		if err != nil && !errors.Is(err, managedpostgres.ErrUnavailable) {
			return err
		}
		if err == nil && database.ID == r.DatabaseID && database.State == managedpostgres.StateReady {
			r.TestedPostgresMajor = int16(database.Spec.PostgresMajor)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	return ctx.Err()
}

func (w *MigrationRehearsalWorker) withSQL(ctx context.Context, r *rehearsalRun, access managedpostgres.CredentialAccess, run func(*pgx.Conn, string) error) error {
	return w.Databases.WithMigrationRehearsalCredential(ctx, r.account, r.DatabaseID, access, func(material managedpostgres.CredentialMaterial) error {
		dsn, err := credentialdelivery.ConnectionURL(access, material)
		if err != nil {
			return err
		}
		return withRehearsalConnection(ctx, dsn, access, func(conn *pgx.Conn) error { return run(conn, dsn) })
	})
}

func withRehearsalConnection(ctx context.Context, dsn string, access managedpostgres.CredentialAccess, run func(*pgx.Conn) error) error {
	conn, err := credentialprobe.ConnectCredentialSQL(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = conn.Close(cleanup)
	}()
	if access == managedpostgres.CredentialMigration {
		if err := postgresrehearsal.ConfigureMigrationSession(ctx, conn); err != nil {
			return err
		}
	}
	return run(conn)
}

func rehearsalFailureCode(err error) string {
	switch {
	case errors.Is(err, errWorkloadPostgresMajorChanged):
		return "traffic_workload_postgres_major_changed"
	case errors.Is(err, managedpostgres.ErrQuotaExceeded):
		return "database_quota_exceeded"
	case errors.Is(err, managedpostgres.ErrUnsupported):
		return "provider_unsupported"
	case errors.Is(err, managedpostgres.ErrNotReady):
		return "database_not_ready"
	case errors.Is(err, managedpostgres.ErrProvisioningClosed):
		return "provisioning_closed"
	default:
		return postgresrehearsal.SQLFailureCode(err)
	}
}

func (w *MigrationRehearsalWorker) cleanup(ctx context.Context) error {
	r, err := w.Store.claimCleanup(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return w.Store.prune(ctx)
	}
	if err != nil {
		return err
	}
	if r.Status == "expired" && time.Now().Before(r.ExpiresAt.Add(30*time.Second)) {
		// Let an in-flight reservation observe its canceled context before
		// the cleanup worker treats an absent catalog row as final.
		return nil
	}
	ctx, err = w.Ownership(ctx, r.account)
	if err != nil {
		return err
	}
	deleted, err := w.Databases.DeleteMigrationRehearsalDatabase(ctx, r.account, r.DatabaseID)
	if err != nil || !deleted {
		return err
	}
	return w.Store.markCleaned(ctx, r)
}
