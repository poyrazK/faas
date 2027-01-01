//go:build !no_pg

// adr: 20261203090749
package migrations_test

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

type checkConstraint struct{ Name, Definition, Column string }

var repeatCount = regexp.MustCompile(`\{(\d*),?(\d*)\}`)

// Postgres reads a CHECK's pattern when it checks a row, so a migration that
// adds a bad one to an empty table passes and every later write fails.
func TestCheckPatternsWorkOnRealRows(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := t.Context()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `
		SELECT c.conname, pg_get_constraintdef(c.oid),
		       CASE WHEN cardinality(c.conkey) = 1 THEN a.attname::text ELSE '' END
		  FROM pg_constraint c
		  LEFT JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		 WHERE c.contype = 'c' AND c.connamespace = current_schema()::regnamespace
		   AND pg_get_constraintdef(c.oid) LIKE '%~%'`)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := pgx.CollectRows(rows, pgx.RowToStructByPos[checkConstraint])
	if err != nil {
		t.Fatal(err)
	}
	keyIDs := 0
	for _, c := range checks {
		for _, m := range repeatCount.FindAllStringSubmatch(c.Definition, -1) {
			for _, digits := range m[1:] {
				if n, _ := strconv.Atoi(digits); n > 255 {
					t.Errorf("%s: Postgres refuses a repeat count over 255, so no row can be written: %s", c.Name, c.Definition)
				}
			}
		}
		if c.Column == "" || !strings.Contains(c.Definition, "|pq1") {
			continue
		}
		keyIDs++
		column := pgx.Identifier{c.Column}.Sanitize()
		insert := func(value string) error {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, `CREATE TEMP TABLE probe (`+column+` text, `+c.Definition+`)`); err != nil {
				t.Fatalf("%s: %v", c.Name, err)
			}
			_, err = tx.Exec(ctx, `INSERT INTO probe VALUES ($1)`, value)
			return err
		}
		for name, key := range map[string]string{"X25519": "age1" + strings.Repeat("q", 58), "hybrid": "age1pq1" + strings.Repeat("q", 1952)} {
			if err := insert(key); err != nil {
				t.Errorf("%s refuses an %s key: %v", c.Name, name, err)
			}
		}
		for _, bad := range []string{"", "age1short", "age1pq1", "age1pq1" + strings.Repeat("q", 2042)} {
			var pgErr *pgconn.PgError
			if err := insert(bad); !errors.As(err, &pgErr) || pgErr.Code != "23514" {
				t.Errorf("%s: a %d-character bad key: %v, want a CHECK violation", c.Name, len(bad), err)
			}
		}
	}
	if keyIDs < 14 {
		t.Errorf("found %d key-id CHECKs, want at least 14", keyIDs)
	}
}
