//go:build !no_pg

package state

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

// A failed or server-cancelled optional read must leave the enclosing
// repeatable-read transaction usable, and must not leak its timeout.
func TestWithOptionalReadKeepsTransactionUsable(t *testing.T) {
	pool := pgtest.Open(t)
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	failures := map[string]func(pgx.Tx) error{
		"error": func(child pgx.Tx) error {
			_, err := child.Exec(ctx, "select 1/0")
			return err
		},
		"bad cast": func(child pgx.Tx) error {
			_, err := child.Exec(ctx, "select ('{\"peak_mb\":\"12.5\"}'::jsonb->>'peak_mb')::int")
			return err
		},
		"server timeout": func(child pgx.Tx) error {
			_, err := child.Exec(ctx, "select pg_sleep(1)")
			return err
		},
	}
	for name, read := range failures {
		if err := withOptionalRead(ctx, tx, 50*time.Millisecond, read); err == nil {
			t.Fatalf("%s: want error", name)
		}
		var one int
		if err := tx.QueryRow(ctx, "select 1").Scan(&one); err != nil || one != 1 {
			t.Fatalf("%s: transaction unusable after optional read: %v", name, err)
		}
	}
	var timeout string
	if err := tx.QueryRow(ctx, "show statement_timeout").Scan(&timeout); err != nil || timeout != "0" {
		t.Fatalf("statement_timeout leaked: %q %v", timeout, err)
	}
}
