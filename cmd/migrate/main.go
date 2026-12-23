// Command migrate — apply all pending migrations against $DATABASE_URL.
//
// Spec §5: schema lives in migrations/*.sql; goose-on-startup is the
// preferred path inside each daemon, but this binary exists so operators
// can apply migrations out-of-band (CI step, manual ops, pre-restart) and
// inspect the schema state.
//
// Modes (PR-2 / audit F2-B / ADR-124 amendment):
//
//	default            — apply every pending migration synchronously,
//	                     then exit. Backwards-compatible behaviour;
//	                     safe for single-box installs and CI steps.
//
//	-leader            — same as default, but log that this process is
//	                     the cluster's migration leader. Used at the
//	                     head of a fleet bootstrap so the other daemons
//	                     (running with -wait-for-migrations) block on
//	                     pg_notify('migrations_applied') before opening
//	                     their own connections. The advisory lock from
//	                     PR-1 still wraps MigrateUp as the safety net
//	                     for parallel boot without a leader.
//
//	-wait-for-migrations — do NOT apply. Block until the leader has
//	                     applied every embedded migration ID.
//	                     Subscribes to db.NotifyMigrationsApplied;
//	                     polls the ledger every waitPollInterval as a
//	                     safety net for notify loss. The non-leader
//	                     box's main() invokes this BEFORE its own
//	                     db.MigrateUp.
//
// Usage:
//
//	DATABASE_URL=postgres://faas@/faas?host=/run/postgresql migrate
//	DATABASE_URL=... migrate -status                 # report, apply nothing
//	DATABASE_URL=... migrate -leader                 # fleet bootstrap
//	DATABASE_URL=... migrate -wait-for-migrations    # non-leader boxes
//	DATABASE_URL=... migrate -leader -status         # report + log "leader"
//	DATABASE_URL=... migrate -prepare-ledger-recovery # audit schema only
//	DATABASE_URL=... migrate -ledger-recovery-plan    # verified repair preview
//	DATABASE_URL=... migrate -ledger-recovery-apply HASH # exact approved repair
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/db"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "migrate: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	options, err := parseMigrationOptions(os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	mode := "apply"
	if options.Leader {
		mode = "leader"
	}
	if options.Wait {
		mode = "wait-for-migrations"
	}
	log = log.With("mode", mode)

	ctx := context.Background()

	pool, err := db.OpenWithAppName(ctx, "", db.MigratorAppName)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer pool.Close()
	if options.Recovery != "" {
		return runLedgerRecovery(ctx, pool, options, os.Stdout)
	}

	st, err := db.Status(ctx, pool)
	if err != nil {
		return fmt.Errorf("status: %w", err)
	}
	log.Info("migration status",
		"db_version", st.DBVersion,
		"max_embedded", st.MaxEmbedded,
		"embedded_count", len(st.EmbeddedVersions),
		"pending_count", len(st.Pending),
		"pending", st.Pending,
	)
	if options.Status {
		return nil
	}

	// Waiter: block on the leader's last migration, then exit.
	// The waiter never calls MigrateUp; if the leader is still
	// running, the advisory lock from PR-1 would serialize the
	// waiter's eventual MigrateUp behind the leader, but the
	// waiter never reaches that path — it exits as soon as the
	// ledger is current. The daemon's own MigrateUp runs after
	// this helper returns, gated by the advisory lock if another
	// box is somehow mid-migration.
	if options.Wait {
		log.Info("migrate: blocking on leader")
		if err := WaitForMigrationsApplied(ctx, pool, st.EmbeddedVersions, log); err != nil {
			return fmt.Errorf("wait-for-migrations: %w", err)
		}
		log.Info("migrate: leader caught up; exiting")
		return nil
	}

	// Leader / default: apply everything synchronously. The
	// advisory lock from PR-1 wraps MigrateUp; if a second box
	// (somehow) races us with -leader and a parallel default
	// run, the second one blocks until we finish.
	if err := migrateUpAfterLegacyRollbacks(ctx, pool, log); err != nil {
		return err
	}
	after, err := db.Status(ctx, pool)
	if err != nil {
		return fmt.Errorf("post-migrate status: %w", err)
	}
	if len(after.Pending) != 0 {
		return fmt.Errorf("post-migrate verification: %d embedded migrations remain pending: %v", len(after.Pending), after.Pending)
	}
	log.Info("migrations applied",
		"db_version", after.DBVersion,
		"embedded_count", len(after.EmbeddedVersions))
	return nil
}

func migrateUpAfterLegacyRollbacks(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	err := db.MigrateUp(ctx, pool)
	var problem *pgconn.PgError
	if !errors.As(err, &problem) || problem.ConstraintName != "legacy_database_switch_release_pending" {
		return err
	}

	log.Info("waiting for legacy database rollbacks before installing the release guard")
	retry, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-retry.Done():
			return err
		case <-ticker.C:
			next := db.MigrateUp(retry, pool)
			if next == nil {
				return nil
			}
			if retry.Err() != nil {
				return err
			}
			if !errors.As(next, &problem) || problem.ConstraintName != "legacy_database_switch_release_pending" {
				return next
			}
			err = next
		}
	}
}
