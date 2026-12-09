package postgresrehearsal

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	PhaseBaseMigrations      = "base_migrations"
	PhaseFixtures            = "fixtures"
	PhaseCandidateMigrations = "candidate_migrations"
	PhaseBaseSmoke           = "base_smoke"
	PhaseCandidateSmoke      = "candidate_smoke"
)

var (
	ErrMigrationTransactionOpen = errors.New("migration left a transaction open")
	sqlStatePattern             = regexp.MustCompile(`^[0-9A-Z]{5}$`)
)

type SQLSession func(context.Context, func(*pgx.Conn, string) error) error

type SQLExecution struct {
	Phase     string
	Index     int
	BaseSmoke *api.PostgresMigrationSmoke
	HeadSmoke *api.PostgresMigrationSmoke
}

// SmokeFailure selects the actionable assertion before a secondary connection
// error when both smoke checks fail.
func (r SQLExecution) SmokeFailure() (string, string, *api.PostgresMigrationSmoke) {
	baseFailed := r.BaseSmoke != nil && r.BaseSmoke.Status == "failed"
	headFailed := r.HeadSmoke != nil && r.HeadSmoke.Status == "failed"
	switch {
	case baseFailed && r.BaseSmoke.Code != "rehearsal_unavailable":
		return PhaseBaseSmoke, "runtime_incompatible", r.BaseSmoke
	case headFailed && r.HeadSmoke.Code != "rehearsal_unavailable":
		return PhaseCandidateSmoke, "runtime_incompatible", r.HeadSmoke
	case baseFailed:
		return PhaseBaseSmoke, r.BaseSmoke.Code, r.BaseSmoke
	case headFailed:
		return PhaseCandidateSmoke, r.HeadSmoke.Code, r.HeadSmoke
	default:
		return "", "", nil
	}
}

type SQLExecutionHooks struct {
	Migration SQLSession
	Runtime   SQLSession
	// OnPhase records progress before starting each SQL phase.
	OnPhase func(SQLExecution) error
	// Candidate optionally wraps a candidate statement with hosted probes.
	Candidate func(context.Context, *pgx.Conn, string, int, string) error
}

// ExecuteSQLPlan runs the committed SQL in the same order for local and
// hosted rehearsals. Migration and runtime sessions are provided by the caller.
func ExecuteSQLPlan(ctx context.Context, plan api.PostgresMigrationRehearsalRequest, hooks SQLExecutionHooks) (SQLExecution, error) {
	result := SQLExecution{Index: -1}
	advance := func(phase string) error {
		result.Phase, result.Index = phase, -1
		if hooks.OnPhase != nil {
			return hooks.OnPhase(result)
		}
		return nil
	}
	err := hooks.Migration(ctx, func(conn *pgx.Conn, dsn string) error {
		for _, batch := range []struct {
			name string
			sql  []string
		}{
			{PhaseBaseMigrations, plan.BaseMigrations},
			{PhaseFixtures, []string{plan.FixtureSQL}},
			{PhaseCandidateMigrations, plan.HeadMigrations},
		} {
			if err := advance(batch.name); err != nil {
				return err
			}
			for i, sql := range batch.sql {
				result.Index = i
				var err error
				if batch.name == PhaseCandidateMigrations && hooks.Candidate != nil {
					err = hooks.Candidate(ctx, conn, dsn, i, sql)
				} else {
					err = ExecuteSQL(ctx, conn, sql)
				}
				if err != nil {
					return err
				}
			}
		}
		// The smoke checks use a separate session. An open transaction would
		// roll back before they see its changes.
		if conn.PgConn().TxStatus() != 'I' {
			return ErrMigrationTransactionOpen
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	err = hooks.Runtime(ctx, func(conn *pgx.Conn, _ string) error {
		if err := advance(PhaseBaseSmoke); err != nil {
			return err
		}
		result.BaseSmoke = runSmoke(ctx, conn, plan.BaseSmokeSQL)
		if err := advance(PhaseCandidateSmoke); err != nil {
			return err
		}
		result.HeadSmoke = runSmoke(ctx, conn, plan.HeadSmokeSQL)
		return nil
	})
	return result, err
}

func ConfigureMigrationSession(ctx context.Context, conn *pgx.Conn) error {
	return ExecuteSQL(ctx, conn, "SET statement_timeout = '45s'; SET idle_in_transaction_session_timeout = '30s'")
}

func ExecuteSQL(ctx context.Context, conn *pgx.Conn, sql string) error {
	statement, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	_, err := conn.Exec(statement, sql)
	return err
}

func runSmoke(ctx context.Context, conn *pgx.Conn, query string) *api.PostgresMigrationSmoke {
	smoke, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := conn.BeginTx(smoke, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return &api.PostgresMigrationSmoke{Status: "failed", Code: "rehearsal_unavailable", SQLState: SQLState(err)}
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	return runSQLAssertion(smoke, tx, query)
}

// runSQLAssertion requires exactly one boolean result from one SQL statement.
func runSQLAssertion(ctx context.Context, tx pgx.Tx, query string) *api.PostgresMigrationSmoke {
	rows, err := tx.Query(ctx, query, pgx.QueryExecModeExec)
	if err != nil {
		return &api.PostgresMigrationSmoke{Status: "failed", Code: SQLFailureCode(err), SQLState: SQLState(err)}
	}
	defer rows.Close()
	var pass bool
	hasRow := rows.Next()
	columns := rows.FieldDescriptions()
	if !hasRow || len(columns) != 1 || columns[0].DataTypeOID != pgtype.BoolOID || rows.Scan(&pass) != nil || rows.Next() {
		if err := rows.Err(); err != nil {
			return &api.PostgresMigrationSmoke{Status: "failed", Code: SQLFailureCode(err), SQLState: SQLState(err)}
		}
		return &api.PostgresMigrationSmoke{Status: "failed", Code: "expected_one_boolean"}
	}
	if err := rows.Err(); err != nil {
		return &api.PostgresMigrationSmoke{Status: "failed", Code: SQLFailureCode(err), SQLState: SQLState(err)}
	}
	if !pass {
		return &api.PostgresMigrationSmoke{Status: "failed", Code: "assertion_failed"}
	}
	return &api.PostgresMigrationSmoke{Status: "passed"}
}

func SQLState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && sqlStatePattern.MatchString(pgErr.Code) {
		return pgErr.Code
	}
	return ""
}

func SQLFailureCode(err error) string {
	state := SQLState(err)
	switch {
	case errors.Is(err, ErrMigrationTransactionOpen):
		return "migration_transaction_open"
	case errors.Is(err, context.DeadlineExceeded) || state == pgerrcode.QueryCanceled:
		return "statement_timed_out"
	case state == "", strings.HasPrefix(state, "08"), state == pgerrcode.AdminShutdown, state == pgerrcode.CrashShutdown, state == pgerrcode.CannotConnectNow:
		return "rehearsal_unavailable"
	default:
		return "sql_failed"
	}
}
