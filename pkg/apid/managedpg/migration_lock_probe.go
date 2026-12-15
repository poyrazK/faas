package managedpg

import (
	"context"
	"path"
	"strconv"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal/lockrisk"
)

const migrationLockProbeTimeout = 6 * time.Second

type MigrationLockProbePlan struct {
	Migration int                            `json:"migration"`
	Evidence  api.PostgresMigrationLockProbe `json:"evidence"`
}

func hostedLockProbePlan(base, head postgresrehearsal.PRSource, root string, risks []api.PostgresMigrationLockRisk) *MigrationLockProbePlan {
	if !base.LockProbe {
		return nil
	}
	for i, name := range postgresrehearsal.CandidateMigrationNames(base, head) {
		file := path.Join(root, "migrations", name)
		for _, risk := range risks {
			if risk.Path != file || risk.Code != api.PostgresMigrationIndexBuildBlocksWrites || risk.Line <= 0 {
				continue
			}
			if lockrisk.IsStandaloneIndex(head.Migrations[name]) {
				return &MigrationLockProbePlan{Migration: i, Evidence: api.PostgresMigrationLockProbe{
					Path: risk.Path, Line: risk.Line, Schema: risk.Schema, Table: risk.Table,
					LockBudgetMS: api.PostgresMigrationLockBudgetMS, NextAction: risk.NextAction,
				}}
			}
			break
		}
	}
	return &MigrationLockProbePlan{Evidence: api.PostgresMigrationLockProbe{
		Outcome: api.PostgresMigrationLockProbeSkipped, Code: "no_standalone_index",
	}}
}

func probeMigrationIndex(ctx context.Context, result api.PostgresMigrationLockProbe, migration *pgx.Conn, dsn, statement string) api.PostgresMigrationLockProbe {
	result.Outcome = api.PostgresMigrationLockProbeSkipped
	if migration.PgConn().TxStatus() != 'I' {
		result.Code = "migration_transaction_open"
		return result
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 2*migrationLockProbeTimeout {
		result.Code = "probe_time_unavailable"
		return result
	}
	// Use the actual migration session to resolve any search_path set by earlier files.
	identifier := pgx.Identifier{result.Table}
	if result.Schema != "" {
		identifier = pgx.Identifier{result.Schema, result.Table}
	}
	var oid uint32
	var searchPath string
	err := migration.QueryRow(ctx, `
SELECT c.oid, n.nspname, c.relname, current_setting('search_path')
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.oid = to_regclass($1) AND c.relkind = 'r' AND c.relpersistence <> 't'
  AND NOT c.relispartition AND current_user = session_user
`, identifier.Sanitize()).Scan(&oid, &result.Schema, &result.Table, &searchPath)
	if err != nil {
		result.Code = "probe_table_unavailable"
		return result
	}

	ctx, cancel := context.WithTimeout(ctx, migrationLockProbeTimeout)
	defer cancel()
	result.Code = "probe_unavailable"
	// Both connections use the disposable rehearsal database. Isolate probe
	// timeouts and transaction state from the real migration connection.
	_ = withRehearsalConnection(ctx, dsn, managedpostgres.CredentialMigration, func(writer *pgx.Conn) error {
		return withRehearsalConnection(ctx, dsn, managedpostgres.CredentialMigration, func(prober *pgx.Conn) error {
			outcome, code := runIndexLockProbe(ctx, writer, prober, identifier.Sanitize(),
				pgx.Identifier{result.Schema, result.Table}.Sanitize(), oid, searchPath, statement)
			result.Outcome, result.Code = outcome, code
			return nil
		})
	})
	return result
}

func runIndexLockProbe(ctx context.Context, writer, prober *pgx.Conn, sourceName, qualifiedName string, oid uint32, searchPath, statement string) (outcome, code string) {
	skip := api.PostgresMigrationLockProbeSkipped
	index, err := prober.Begin(ctx)
	if err != nil {
		return skip, "probe_unavailable"
	}
	defer postgresrehearsal.RollbackProbeTx(ctx, index)
	if _, err := index.Exec(ctx, "SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', '3s', true)",
		strconv.Itoa(api.PostgresMigrationLockBudgetMS)+"ms"); err != nil {
		return skip, "probe_unavailable"
	}
	if _, err := index.Exec(ctx, "SELECT set_config('search_path', $1, true)", searchPath); err != nil {
		return skip, "probe_unavailable"
	}
	var sameTable bool
	if err := index.QueryRow(ctx, "SELECT COALESCE(to_regclass($1) = $2::oid, false)", sourceName, oid).Scan(&sameTable); err != nil || !sameTable {
		return skip, "probe_table_unavailable"
	}
	blocker, err := writer.Begin(ctx)
	if err != nil {
		return skip, "probe_unavailable"
	}
	defer postgresrehearsal.RollbackProbeTx(ctx, blocker)
	// The catalog-qualified name is quoted as an identifier. ROW EXCLUSIVE is
	// the table lock held by a writer, without needing any application data.
	if _, err := blocker.Exec(ctx, "LOCK TABLE ONLY "+qualifiedName+" IN ROW EXCLUSIVE MODE NOWAIT"); err != nil {
		return skip, "probe_unavailable"
	}

	done := make(chan error, 1)
	proberPID := int32(prober.PgConn().PID())
	go func() {
		_, err := index.Exec(ctx, statement, pgx.QueryExecModeExec)
		done <- err
	}()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	observed := false
	for {
		select {
		case err := <-done:
			switch {
			case observed && postgresrehearsal.SQLState(err) == pgerrcode.LockNotAvailable:
				return api.PostgresMigrationContentionObserved, ""
			case !observed && err == nil:
				var held bool
				err := blocker.QueryRow(ctx, `
SELECT EXISTS (SELECT FROM pg_locks WHERE pid = pg_backend_pid() AND relation = $1::oid
  AND mode = 'RowExclusiveLock' AND granted)
`, oid).Scan(&held)
				if err != nil || !held {
					return skip, "blocker_not_verified"
				}
				return api.PostgresMigrationNoContentionObserved, ""
			case postgresrehearsal.SQLState(err) == pgerrcode.LockNotAvailable:
				return skip, "blocker_not_verified"
			default:
				return skip, "index_probe_failed"
			}
		case <-ticker.C:
			if !observed {
				err := blocker.QueryRow(ctx, "SELECT pg_backend_pid() = ANY(pg_blocking_pids($1))",
					proberPID).Scan(&observed)
				if err != nil {
					<-done
					return skip, "blocker_not_verified"
				}
			}
		}
	}
}
