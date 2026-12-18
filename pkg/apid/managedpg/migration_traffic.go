package managedpg

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func hostedTrafficPlan(base, head postgresrehearsal.PRSource, root string, risks []api.PostgresMigrationLockRisk, truncated bool) *postgresrehearsal.TrafficPlan {
	return postgresrehearsal.PlanTraffic(base.Traffic, postgresrehearsal.CandidateMigrationNames(base, head), root, risks, truncated)
}

func (w *MigrationRehearsalWorker) executeMigrationWithTraffic(ctx context.Context, r *rehearsalRun, migration *pgx.Conn, migrationDSN string, index int, sql string) error {
	// The observer shares the migration identity so it can see the active
	// backend. Both workloads use the same runtime credential as smoke.
	return r.plan.Traffic.ExecuteCandidate(ctx, migration, index, sql, r.traffic, func(setup context.Context, measure func(observer, read, write *pgx.Conn)) error {
		return withRehearsalConnection(setup, migrationDSN, managedpostgres.CredentialMigration, func(observer *pgx.Conn) error {
			return w.withSQL(setup, r, managedpostgres.CredentialReadWrite, func(read *pgx.Conn, dsn string) error {
				return withRehearsalConnection(setup, dsn, managedpostgres.CredentialReadWrite, func(write *pgx.Conn) error {
					measure(observer, read, write)
					return nil
				})
			})
		})
	})
}
