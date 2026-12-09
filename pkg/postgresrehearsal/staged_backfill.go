package postgresrehearsal

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

const maxStagedVerificationBatches = 16

var (
	ErrStagedColumnCatalog     = errors.New("column widening catalog prerequisites do not match")
	ErrStagedColumnTransaction = errors.New("staged backfill requires independently committed batches")
	ErrStagedBackfillParity    = errors.New("staged backfill did not reach parity")
	ErrStagedBackfillFixture   = errors.New("staged backfill needs a non-null fixture row")
)

// StagedBackfill replaces one candidate migration and checks parity after
// the last candidate file. Local replay can wrap Execute with traffic probes.
type StagedBackfill struct {
	Change *StagedColumnChange
	Target int
	Count  int
}

func (s StagedBackfill) Prepare(ctx context.Context, conn *pgx.Conn, index int) error {
	if index != s.Target {
		return nil
	}
	if err := VerifyStagedColumnCatalog(ctx, conn, s.Change); err != nil {
		return err
	}
	if err := ExecuteSQL(ctx, conn, s.Change.Stages[0].SQL); err != nil {
		return err
	}
	table := pgx.Identifier{s.Change.Schema, s.Change.Table}.Sanitize()
	source := pgx.Identifier{s.Change.Column}.Sanitize()
	var eligible bool
	query := fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s WHERE %s IS NOT NULL);", table, source)
	if err := conn.QueryRow(ctx, query).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return ErrStagedBackfillFixture
	}
	return nil
}

func (s StagedBackfill) Execute(ctx context.Context, conn *pgx.Conn, index int, sql string) error {
	if index != s.Target {
		return ExecuteSQL(ctx, conn, sql)
	}
	for batch := 0; batch < maxStagedVerificationBatches; batch++ {
		tag, err := conn.Exec(ctx, s.Change.Stages[2].SQL)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			break
		}
	}
	return nil
}

func (s StagedBackfill) CheckParity(ctx context.Context, conn *pgx.Conn, index int) error {
	if index != s.Count-1 {
		return nil
	}
	var parity bool
	if err := conn.QueryRow(ctx, s.Change.Stages[3].SQL).Scan(&parity); err != nil {
		return err
	}
	if !parity {
		return ErrStagedBackfillParity
	}
	return nil
}

func VerifyStagedColumnCatalog(ctx context.Context, conn *pgx.Conn, staged *StagedColumnChange) error {
	if conn.PgConn().TxStatus() != 'I' {
		return ErrStagedColumnTransaction
	}
	relation := pgx.Identifier{staged.Schema, staged.Table}.Sanitize()
	lookup := relation
	if staged.Unqualified {
		lookup = pgx.Identifier{staged.Table}.Sanitize()
	}
	const check = `SELECT EXISTS (
    SELECT 1 FROM pg_catalog.pg_class c
    JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attname = $2 AND a.attnum > 0 AND NOT a.attisdropped
    JOIN pg_catalog.pg_index i ON i.indrelid = c.oid AND i.indisprimary AND i.indisvalid AND i.indnkeyatts = 1
    JOIN pg_catalog.pg_attribute k ON k.attrelid = c.oid AND k.attnum = i.indkey[0] AND k.attname = $4
    WHERE c.oid = pg_catalog.to_regclass($1) AND c.oid = pg_catalog.to_regclass($5)
      AND c.relkind = 'r' AND c.relpersistence <> 't' AND NOT c.relispartition
      AND NOT c.relrowsecurity AND NOT c.relforcerowsecurity
      AND a.atttypid = 'pg_catalog.int4'::pg_catalog.regtype AND NOT a.attnotnull
      AND NOT a.atthasdef AND a.attidentity = '' AND a.attgenerated = '' AND a.attnum <> k.attnum
      AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute s WHERE s.attrelid = c.oid AND s.attname = $3 AND NOT s.attisdropped)
      AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
          WHERE d.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.refobjid = c.oid AND d.refobjsubid = a.attnum)
      AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_trigger t WHERE t.tgrelid = c.oid AND NOT t.tgisinternal)
      AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_inherits h WHERE h.inhparent = c.oid OR h.inhrelid = c.oid)
)`
	var matches bool
	if err := conn.QueryRow(ctx, check, relation, staged.Column, staged.Shadow, staged.PrimaryKey, lookup).Scan(&matches); err != nil {
		return err
	}
	if !matches {
		return ErrStagedColumnCatalog
	}
	return nil
}
