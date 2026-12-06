//go:build !no_pg

package migrations_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

// The whole migration set runs in a second isolated schema of a database
// where it already ran in another. pgtest.Open gives every test its own
// schema in one shared database, so a guard that looks a constraint up by
// name alone (pg_constraint matches every schema) skips its ADD in the second
// schema and a later VALIDATE fails with "constraint ... does not exist",
// breaking every Postgres test after the first in a package. Guards must also
// match conrelid = '<table>'::regclass.
func TestMigrationsRunInASecondSchema(t *testing.T) {
	ctx := t.Context()
	for i := range 2 {
		pool := pgtest.Open(t)
		if err := db.MigrateUp(ctx, pool); err != nil {
			t.Fatalf("schema %d: db.MigrateUp: %v", i, err)
		}
		for _, table := range []string{
			"stored_workflow_live_suites", "stored_workflow_live_verifications",
			"stored_workflow_live_baseline_promotions", "stored_workflow_live_baseline_retirements",
		} {
			var n int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE conname = $1 AND conrelid = to_regclass($2)`,
				table+"_workflow_fkey", table).Scan(&n); err != nil || n != 1 {
				t.Fatalf("schema %d: %s_workflow_fkey = %d (%v), want 1", i, table, n, err)
			}
		}
		pool.Close()
	}
}
