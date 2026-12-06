//go:build !no_pg

package migrations_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

func TestSingleWriterReleaseMigrationStages(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Open(t)
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE apps (id uuid PRIMARY KEY);
CREATE TABLE managed_postgres_databases (id uuid PRIMARY KEY);
CREATE TABLE managed_postgres_bindings (id uuid PRIMARY KEY);
CREATE TABLE deployments (
 id uuid PRIMARY KEY, app_id uuid, status text, traffic_percent int,
 deleted_at timestamptz, rootfs_key text, image_digest text
);
CREATE TABLE instances (app_id uuid, deployment_id uuid, state text, wake_id uuid, node_id uuid);
INSERT INTO apps VALUES ('00000000-0000-0000-0000-000000000001');
INSERT INTO managed_postgres_databases VALUES ('00000000-0000-0000-0000-000000000002');
INSERT INTO managed_postgres_bindings VALUES ('00000000-0000-0000-0000-000000000003');
INSERT INTO deployments (id) VALUES ('00000000-0000-0000-0000-000000000004'), ('00000000-0000-0000-0000-000000000005');`)

	const runtimeInsert = `INSERT INTO single_writer_release_runtime VALUES
 ('00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000006',
  '00000000-0000-0000-0000-000000000002', '00000000-0000-0000-0000-000000000003',
  '00000000-0000-0000-0000-000000000004', '00000000-0000-0000-0000-000000000005', 'fenced')`
	requireClosed := func() {
		t.Helper()
		_, err := pool.Exec(ctx, runtimeInsert)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != "single_writer_release_schema_pending" {
			t.Fatalf("partial migration admitted a writer or failed for the wrong reason: %v", err)
		}
	}

	var ups, downs []string
	for _, name := range []string{
		"20261206084000100_single_writer_releases.sql",
		"20261206124603270_single_writer_deployment_guards.sql",
		"20261206124603956_activate_single_writer_release_guards.sql",
	} {
		b, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		_, body, ok := strings.Cut(string(b), "-- +goose Up\n")
		if !ok {
			t.Fatalf("missing Up in %s", name)
		}
		up, down, ok := strings.Cut(body, "-- +goose Down\n")
		if !ok {
			t.Fatalf("missing Down in %s", name)
		}
		ups, downs = append(ups, up), append(downs, down)
	}
	migrate := func(sql string, countRuntime bool) error {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, sql); err != nil {
			return err
		}
		var locks int
		err = tx.QueryRow(ctx, `SELECT count(DISTINCT l.relation) FROM pg_locks l
 JOIN pg_class c ON c.oid=l.relation
 JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE l.pid=pg_backend_pid() AND l.granted AND n.nspname=current_schema()
 AND l.mode IN ('ShareLock','ShareRowExclusiveLock','ExclusiveLock','AccessExclusiveLock')
 AND (c.relname IN ('apps','managed_postgres_databases','managed_postgres_bindings','deployments','instances')
 OR ($1 AND c.relname='single_writer_release_runtime'))`, countRuntime).Scan(&locks)
		if err != nil {
			t.Fatal(err)
		}
		if locks > 3 {
			t.Fatalf("migration locked %d existing tables for writes, want at most 3", locks)
		}
		return tx.Commit(ctx)
	}
	apply := func(sql string, countRuntime bool) {
		t.Helper()
		if err := migrate(sql, countRuntime); err != nil {
			t.Fatal(err)
		}
	}
	apply(ups[0], false)
	exec(`INSERT INTO single_writer_release_intents VALUES ('00000000-0000-0000-0000-000000000006',
 '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002','fenced','{}')`)
	requireClosed()
	apply(ups[1], true)
	requireClosed()
	apply(ups[2], true)
	exec(runtimeInsert)
	for i, sql := range ups {
		apply(sql, i > 0)
	}
	for i := len(downs) - 1; i >= 0; i-- {
		if err := migrate(downs[i], true); err == nil || !strings.Contains(err.Error(), "require deliberate decommission") {
			t.Fatalf("down stage %d did not preserve an active lane: %v", i+1, err)
		}
	}
	exec("DELETE FROM single_writer_release_runtime")
	apply(downs[2], true)
	requireClosed()
	apply(downs[1], true)
	requireClosed()
	apply(downs[0], false)
	for i, sql := range ups {
		apply(sql, i > 0)
	}
}
