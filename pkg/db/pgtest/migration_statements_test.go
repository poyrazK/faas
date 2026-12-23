package pgtest

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Test packages share one database, and CREATE INDEX CONCURRENTLY waits for
// every snapshot open in it. Another package's slow query must delay a
// migration here, not fail it on the file's own lock_timeout; the statements
// after the index build must still run under that timeout.
func TestExecMigrationWaitsOutOtherPackagesSnapshots(t *testing.T) {
	pool, other := Open(t), Open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tx, err := other.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SELECT 1"); err != nil { // takes the snapshot
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		done <- ExecMigration(ctx, t, pool, `-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '100ms';
CREATE TABLE snapshot_wait (id int);
-- a comment above the build
CREATE INDEX CONCURRENTLY IF NOT EXISTS snapshot_wait_idx ON snapshot_wait (id);
CREATE TABLE snapshot_wait_after AS SELECT current_setting('lock_timeout') AS lock_timeout;
-- +goose Down
DROP TABLE snapshot_wait;
`, true)
	}()
	select {
	case err := <-done:
		t.Fatalf("migration ended while another snapshot was open: %v", err)
	case <-time.After(time.Second):
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("migration failed after the other snapshot closed: %v", err)
	}

	var after string
	if err := pool.QueryRow(ctx, `SELECT lock_timeout FROM snapshot_wait_after`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != "100ms" {
		t.Errorf("lock_timeout after the index build = %s, want the migration's 100ms", after)
	}
}
