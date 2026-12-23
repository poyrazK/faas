package managedpostgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
)

// RunReadOnlyStatement runs req.SQL on conn, which a provider opened as the
// database's agent query login, inside a READ ONLY transaction with the
// query timeouts, reads at most req.MaxRows rows and req.MaxBytes of values
// in text form, and rolls back. The extended protocol it uses refuses more
// than one statement. A PostgreSQL error is returned as a *QueryError.
func RunReadOnlyStatement(ctx context.Context, conn *pgx.Conn, req ReadOnlyQueryRequest) (ReadOnlyQueryResult, error) {
	if req.MaxRows < 1 || req.MaxRows > QueryMaxRows || req.MaxBytes < 1 {
		return ReadOnlyQueryResult{}, ErrInvalid
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return ReadOnlyQueryResult{}, ErrUnavailable
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, setting := range []string{
		"SET LOCAL statement_timeout = " + strconv.FormatInt(QueryStatementTimeout.Milliseconds(), 10),
		"SET LOCAL lock_timeout = " + strconv.FormatInt(QueryLockTimeout.Milliseconds(), 10),
		"SET LOCAL idle_in_transaction_session_timeout = " + strconv.FormatInt(QueryIdleInTransaction.Milliseconds(), 10),
	} {
		if _, err := tx.Exec(ctx, setting); err != nil {
			return ReadOnlyQueryResult{}, ErrUnavailable
		}
	}
	// The platform catalog query must not resolve operators or aggregates
	// from a customer-controlled search_path. Keep arbitrary user queries'
	// existing search_path behavior unchanged.
	switch {
	case req.SQL == api.DataAPICatalogPreviewSQL, req.SQL == api.ManagedPostgresSchemaSQL, req.SQL == api.ManagedPostgresRelationSchemaSQL,
		req.SQL == api.ManagedPostgresMigrationSchemaSQL, req.RestoreDrillTable != "":
		if _, err := tx.Exec(ctx, "SET LOCAL search_path = pg_catalog"); err != nil {
			return ReadOnlyQueryResult{}, ErrUnavailable
		}
	}
	// SET takes no snapshot, so until a query runs the statement could still
	// switch the transaction to READ WRITE. A first query pins READ ONLY:
	// PostgreSQL refuses the switch once a snapshot exists.
	if _, err := tx.Exec(ctx, "SELECT 1"); err != nil {
		return ReadOnlyQueryResult{}, ErrUnavailable
	}
	if req.RestoreDrillTable != "" {
		if err := validateRestoreDrillQueryTable(ctx, tx, req.RestoreDrillTable); err != nil {
			return ReadOnlyQueryResult{}, err
		}
		if err := validateRestoreDrillKeyType(ctx, tx, req.RestoreDrillTable, req.RestoreDrillKey); err != nil {
			return ReadOnlyQueryResult{}, err
		}
	}
	// Describe-exec sends the statement with Parse/Bind/Execute: one
	// statement only, no plan cache left behind, every column in text form.
	args := append([]any{pgx.QueryExecModeDescribeExec, pgx.QueryResultFormats{pgx.TextFormatCode}}, req.Args...)
	for _, argument := range req.Arguments {
		args = append(args, argument)
	}
	rows, err := tx.Query(ctx, req.SQL, args...)
	if err != nil {
		return ReadOnlyQueryResult{}, queryError(err)
	}
	defer rows.Close()
	var result ReadOnlyQueryResult
	types := conn.TypeMap()
	for _, field := range rows.FieldDescriptions() {
		name := "oid:" + strconv.FormatUint(uint64(field.DataTypeOID), 10)
		if t, ok := types.TypeForOID(field.DataTypeOID); ok {
			name = t.Name
		}
		result.Columns = append(result.Columns, QueryColumn{Name: field.Name, Type: name})
	}
	result.Rows = [][]*string{}
	bytes := 0
	for rows.Next() {
		if len(result.Rows) == req.MaxRows {
			result.Truncated = true
			break
		}
		raw := rows.RawValues()
		row := make([]*string, len(raw))
		size := 0
		for i, v := range raw {
			if v != nil {
				s := string(v)
				row[i] = &s
				size += len(v)
			}
		}
		if bytes+size > req.MaxBytes {
			result.Truncated = true
			break
		}
		bytes += size
		result.Rows = append(result.Rows, row)
	}
	if result.Truncated {
		// End the statement once a cap is reached: closing rows would
		// otherwise read the rest of the result and hold the database's
		// query slot until statement_timeout. A cancel request keeps the
		// connection usable; the statement ends with 57014, which a
		// truncated result ignores.
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_ = conn.PgConn().CancelRequest(cancelCtx)
		cancel()
	}
	rows.Close()
	if err := rows.Err(); err != nil && !result.Truncated {
		return ReadOnlyQueryResult{}, queryError(err)
	}
	result.RowCount = len(result.Rows)
	return result, nil
}

// The check must see the full local table. PostgreSQL raises an error if
// row-security filtering would hide any rows from this query login.
func validateRestoreDrillQueryTable(ctx context.Context, tx pgx.Tx, table string) error {
	if _, err := tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
		return ErrUnavailable
	}
	var local bool
	err := tx.QueryRow(ctx, `
WITH RECURSIVE tree(oid) AS (
    SELECT pg_catalog.to_regclass($1)::oid
    UNION
    SELECT i.inhrelid FROM pg_catalog.pg_inherits i JOIN tree ON tree.oid = i.inhparent
)
SELECT EXISTS (SELECT 1 FROM tree WHERE oid IS NOT NULL)
   AND NOT EXISTS (SELECT 1 FROM tree JOIN pg_catalog.pg_class c USING (oid) WHERE c.relkind NOT IN ('r', 'p'))
`, table).Scan(&local)
	if err != nil {
		return queryError(err)
	}
	if !local {
		return ErrInvalid
	}
	return nil
}

// ErrRestoreDrillKeyTypeUnsupported means a row check's key column has a
// type whose equality operator lives outside pg_catalog, such as citext.
// Row checks run with search_path = pg_catalog, so PostgreSQL would compare
// such a key through an implicit cast (citext as case-sensitive text) and
// could return a wrong verdict.
var ErrRestoreDrillKeyTypeUnsupported = errors.New("restore drill key column type is not supported")

// validateRestoreDrillKeyType refuses a key column whose (domain base) type is
// a non-array base type defined outside pg_catalog. Arrays, ranges, enums and
// composites compare through pg_catalog operators or the type cache, which
// uses the element type's default operator class and not the search_path.
// A missing column is left to the row query, which reports it.
func validateRestoreDrillKeyType(ctx context.Context, tx pgx.Tx, table, column string) error {
	if column == "" {
		return nil
	}
	var unsupported bool
	err := tx.QueryRow(ctx, `
WITH RECURSIVE base(oid, depth) AS (
    SELECT a.atttypid, 0 FROM pg_catalog.pg_attribute a
     WHERE a.attrelid = pg_catalog.to_regclass($1) AND a.attname = $2 AND a.attnum > 0 AND NOT a.attisdropped
    UNION ALL
    SELECT t.typbasetype, base.depth + 1 FROM base JOIN pg_catalog.pg_type t ON t.oid = base.oid
     WHERE t.typtype = 'd' AND base.depth < 32
)
SELECT EXISTS (
    SELECT 1 FROM base JOIN pg_catalog.pg_type t ON t.oid = base.oid
     WHERE t.typtype = 'b' AND t.typcategory <> 'A'
       AND t.typnamespace <> 'pg_catalog'::pg_catalog.regnamespace)
`, table, column).Scan(&unsupported)
	if err != nil {
		return queryError(err)
	}
	if unsupported {
		return ErrRestoreDrillKeyTypeUnsupported
	}
	return nil
}

// queryError keeps what PostgreSQL said about the statement and hides
// everything else, such as a dropped connection.
func queryError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		message := pgErr.Message
		if pgErr.Hint != "" {
			message += "; hint: " + pgErr.Hint
		}
		if pgErr.Position > 0 {
			message += fmt.Sprintf(" (at character %d)", pgErr.Position)
		}
		return &QueryError{SQLState: pgErr.Code, Message: message}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return &QueryError{SQLState: "57014", Message: "canceling statement due to timeout"}
	}
	return ErrUnavailable
}
