package managedpg

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/credentialdelivery"
	"github.com/onebox-faas/faas/pkg/managedpostgres/credentialprobe"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

const MigrationRehearsalMaxRequestBytes = 1 << 20

var migrationRehearsalSQLState = regexp.MustCompile(`^[0-9A-Z]{5}$`)

func ValidMigrationRunID(value string) bool {
	return postgresrehearsal.ValidRunID(value)
}

func ValidateMigrationRehearsal(p api.PostgresMigrationRehearsalRequest) error {
	return postgresrehearsal.ValidatePlan(p)
}

var errMigrationTransactionOpen = errors.New("migration left a transaction open")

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
	if err != nil {
		r.Status, r.Code, r.SQLState = "failed", rehearsalFailureCode(err), rehearsalSQLState(err)
	} else if r.BaseSmoke.Status == "failed" || r.HeadSmoke.Status == "failed" {
		r.Status, r.Code = "failed", "runtime_incompatible"
		switch {
		case r.BaseSmoke.Status == "failed" && r.BaseSmoke.Code != "rehearsal_unavailable":
			r.Step = "base_smoke"
		case r.HeadSmoke.Status == "failed" && r.HeadSmoke.Code != "rehearsal_unavailable":
			r.Step = "candidate_smoke"
		case r.BaseSmoke.Status == "failed":
			r.Step, r.Code = "base_smoke", r.BaseSmoke.Code
		default:
			r.Code = r.HeadSmoke.Code
		}
	} else {
		r.Status, r.Step = "passed", "complete"
	}
	return w.Store.save(execution, r)
}

func (w *MigrationRehearsalWorker) execute(ctx context.Context, r *rehearsalRun) error {
	ctx, err := w.Ownership(ctx, r.account)
	if err != nil {
		return err
	}
	if err := w.prepareDatabase(ctx, r); err != nil {
		return err
	}
	if err := w.withSQL(ctx, r, managedpostgres.CredentialMigration, func(conn *pgx.Conn) error {
		for _, phase := range []struct {
			name string
			sql  []string
		}{
			{"base_migrations", r.plan.BaseMigrations},
			{"fixtures", []string{r.plan.FixtureSQL}},
			{"candidate_migrations", r.plan.HeadMigrations},
		} {
			r.Step = phase.name
			if err := w.Store.save(ctx, *r); err != nil {
				return err
			}
			for _, migration := range phase.sql {
				if err := executeRehearsalSQL(ctx, conn, migration); err != nil {
					return err
				}
			}
		}
		// The smoke checks use a separate session. Disconnecting with an
		// unfinished transaction would roll back changes before they run.
		if conn.PgConn().TxStatus() != 'I' {
			return errMigrationTransactionOpen
		}
		return nil
	}); err != nil {
		return err
	}
	return w.withSQL(ctx, r, managedpostgres.CredentialReadWrite, func(conn *pgx.Conn) error {
		r.Step = "base_smoke"
		if err := w.Store.save(ctx, *r); err != nil {
			return err
		}
		r.BaseSmoke = runMigrationSmoke(ctx, conn, r.plan.BaseSmokeSQL)
		r.Step = "candidate_smoke"
		if err := w.Store.save(ctx, *r); err != nil {
			return err
		}
		r.HeadSmoke = runMigrationSmoke(ctx, conn, r.plan.HeadSmokeSQL)
		return nil
	})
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
			r.testedMajor = int16(database.Spec.PostgresMajor)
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

func (w *MigrationRehearsalWorker) withSQL(ctx context.Context, r *rehearsalRun, access managedpostgres.CredentialAccess, run func(*pgx.Conn) error) error {
	return w.Databases.WithMigrationRehearsalCredential(ctx, r.account, r.DatabaseID, access, func(material managedpostgres.CredentialMaterial) error {
		dsn, err := credentialdelivery.ConnectionURL(access, material)
		if err != nil {
			return err
		}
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
			if err := executeRehearsalSQL(ctx, conn, "SET statement_timeout = '45s'; SET idle_in_transaction_session_timeout = '30s'"); err != nil {
				return err
			}
		}
		return run(conn)
	})
}

func executeRehearsalSQL(ctx context.Context, conn *pgx.Conn, sql string) error {
	statement, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	_, err := conn.Exec(statement, sql)
	return err
}

func runMigrationSmoke(ctx context.Context, conn *pgx.Conn, query string) *api.PostgresMigrationSmoke {
	smoke, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := conn.BeginTx(smoke, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		// An error starting the transaction precedes the smoke assertion.
		return &api.PostgresMigrationSmoke{Status: "failed", Code: "rehearsal_unavailable", SQLState: rehearsalSQLState(err)}
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	// Extended protocol allows exactly one statement, so the query cannot
	// commit or escape the read-only transaction with a second statement.
	rows, err := tx.Query(smoke, query, pgx.QueryExecModeExec)
	if err != nil {
		return &api.PostgresMigrationSmoke{Status: "failed", Code: rehearsalFailureCode(err), SQLState: rehearsalSQLState(err)}
	}
	defer rows.Close()
	var pass bool
	hasRow := rows.Next()
	columns := rows.FieldDescriptions()
	if !hasRow || len(columns) != 1 || columns[0].DataTypeOID != pgtype.BoolOID || rows.Scan(&pass) != nil || rows.Next() {
		if err := rows.Err(); err != nil {
			return &api.PostgresMigrationSmoke{Status: "failed", Code: rehearsalFailureCode(err), SQLState: rehearsalSQLState(err)}
		}
		return &api.PostgresMigrationSmoke{Status: "failed", Code: "expected_one_boolean"}
	}
	if err := rows.Err(); err != nil {
		return &api.PostgresMigrationSmoke{Status: "failed", Code: rehearsalFailureCode(err), SQLState: rehearsalSQLState(err)}
	}
	if !pass {
		return &api.PostgresMigrationSmoke{Status: "failed", Code: "assertion_failed"}
	}
	return &api.PostgresMigrationSmoke{Status: "passed"}
}

func rehearsalSQLState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && migrationRehearsalSQLState.MatchString(pgErr.Code) {
		return pgErr.Code
	}
	return ""
}

func rehearsalFailureCode(err error) string {
	sqlState := rehearsalSQLState(err)
	switch {
	case errors.Is(err, errMigrationTransactionOpen):
		return "migration_transaction_open"
	case errors.Is(err, context.DeadlineExceeded) || sqlState == pgerrcode.QueryCanceled:
		return "statement_timed_out"
	case errors.Is(err, managedpostgres.ErrQuotaExceeded):
		return "database_quota_exceeded"
	case errors.Is(err, managedpostgres.ErrUnsupported):
		return "provider_unsupported"
	case errors.Is(err, managedpostgres.ErrNotReady):
		return "database_not_ready"
	case errors.Is(err, managedpostgres.ErrProvisioningClosed):
		return "provisioning_closed"
	case strings.HasPrefix(sqlState, "08"), sqlState == pgerrcode.AdminShutdown, sqlState == pgerrcode.CrashShutdown, sqlState == pgerrcode.CannotConnectNow:
		return "rehearsal_unavailable"
	case sqlState != "":
		return "sql_failed"
	default:
		return "rehearsal_unavailable"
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
