package dataimport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Target is the table an owner import writes, and the unique columns an
// upsert merges on (none: plain inserts, where a duplicate fails).
type Target struct {
	Schema, Table string
	Columns       []string
	UpsertOn      []string
}

// Name is the target's schema.table as written.
func (t Target) Name() string { return t.Schema + "." + t.Table }

// CopyOptions shape an owner import.
type CopyOptions struct {
	// DryRun loads every batch inside one transaction that rolls back, and
	// reports each failing row instead of stopping at the first.
	DryRun     bool
	BatchRows  int
	BatchBytes int
	// MaxFailures caps the rows a dry run reports.
	MaxFailures int
	// SkipThrough resumes after this line.
	SkipThrough int
	// Committed runs after each batch commits (not in a dry run), to record
	// progress.
	Committed func(Batch) error
}

// Failure is a row (or, for an upsert's merge, a batch) PostgreSQL refused.
type Failure struct {
	Line     int    `json:"line"`
	LastLine int    `json:"last_line,omitempty"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message"`
}

// CopyResult reports an owner import.
type CopyResult struct {
	Rows      int       `json:"rows"`
	Batches   int       `json:"batches"`
	LastLine  int       `json:"last_line"`
	Failures  []Failure `json:"failures"`
	Truncated bool      `json:"failures_truncated,omitempty"`
}

// TableColumns lists the columns COPY may write: not dropped and not
// generated.
func TableColumns(ctx context.Context, conn *pgx.Conn, schema, table string) ([]string, error) {
	rows, err := conn.Query(ctx, `SELECT a.attname FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''
		ORDER BY a.attnum`, schema, table)
	if err != nil {
		return nil, fmt.Errorf("read the columns of %s.%s: %w", schema, table, err)
	}
	columns, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read the columns of %s.%s: %w", schema, table, err)
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("table %s.%s does not exist", schema, table)
	}
	return columns, nil
}

// CheckTarget refuses input columns the table lacks and upsert keys that are
// not input columns, before any row is sent.
func CheckTarget(target Target, tableColumns []string) error {
	if unknown := UnknownColumns(target.Columns, tableColumns); len(unknown) > 0 {
		return fmt.Errorf("%s has no column %s (it has %s)", target.Name(), strings.Join(unknown, ", "), strings.Join(tableColumns, ", "))
	}
	if missing := UnknownColumns(target.UpsertOn, target.Columns); len(missing) > 0 {
		return fmt.Errorf("--upsert-on names %s, which the file does not have", strings.Join(missing, ", "))
	}
	return nil
}

// Copy streams reader's rows into target with COPY, one transaction per
// batch. A real import stops at the first batch PostgreSQL refuses and
// reports its failing line; batches before it stay committed. A dry run
// reports every failing row up to MaxFailures and commits nothing.
func Copy(ctx context.Context, conn *pgx.Conn, reader Reader, target Target, opts CopyOptions) (CopyResult, error) {
	result := CopyResult{LastLine: opts.SkipThrough, Failures: []Failure{}}
	size := func(r Record) (int, error) {
		row, err := AppendCSVRow(nil, target.Columns, r)
		return len(row), err
	}
	var outer pgx.Tx
	if opts.DryRun {
		tx, err := conn.Begin(ctx)
		if err != nil {
			return result, err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		outer = tx
	}
	errStop := errors.New("stop")
	err := Batches(reader, opts.BatchRows, opts.BatchBytes, opts.SkipThrough, size, func(batch Batch) error {
		if opts.DryRun {
			loaded, failures, err := dryRunBatch(ctx, outer, target, batch, opts.MaxFailures-len(result.Failures))
			result.Rows += loaded
			result.Batches++
			result.LastLine = batch.LastLine()
			result.Failures = append(result.Failures, failures...)
			if err != nil {
				return err
			}
			if len(result.Failures) >= opts.MaxFailures {
				result.Truncated = true
				return errStop
			}
			return nil
		}
		failure, err := commitBatch(ctx, conn, target, batch)
		if err != nil {
			return err
		}
		if failure != nil {
			result.Failures = append(result.Failures, *failure)
			return errStop
		}
		result.Rows += len(batch.Records)
		result.Batches++
		result.LastLine = batch.LastLine()
		if opts.Committed != nil {
			return opts.Committed(batch)
		}
		return nil
	})
	if errors.Is(err, errStop) {
		err = nil
	}
	return result, err
}

// commitBatch loads one batch in its own transaction. A refusal is returned
// as a Failure; other errors (a lost connection) as an error.
func commitBatch(ctx context.Context, conn *pgx.Conn, target Target, batch Batch) (*Failure, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if failure, err := loadBatch(ctx, tx, target, batch.Records); failure != nil || err != nil {
		return failure, err
	}
	if err := tx.Commit(ctx); err != nil {
		return refusal(err, batch.Records, true)
	}
	return nil, nil
}

// dryRunBatch loads a batch under a savepoint. When a row fails, it rolls
// back, leaves that row out and loads the rest again, so every failing row
// is found. It returns the rows that loaded.
func dryRunBatch(ctx context.Context, tx pgx.Tx, target Target, batch Batch, budget int) (int, []Failure, error) {
	records := batch.Records
	var failures []Failure
	for len(records) > 0 && len(failures) < budget {
		savepoint, err := tx.Begin(ctx)
		if err != nil {
			return 0, failures, err
		}
		failure, err := loadBatch(ctx, savepoint, target, records)
		if err != nil {
			_ = savepoint.Rollback(ctx)
			return 0, failures, err
		}
		if failure == nil {
			if err := savepoint.Commit(ctx); err != nil {
				return 0, failures, err
			}
			return len(records), failures, nil
		}
		if err := savepoint.Rollback(ctx); err != nil {
			return 0, failures, err
		}
		failures = append(failures, *failure)
		if failure.LastLine != 0 {
			// A merge failure names no single row: the batch is reported whole.
			return 0, failures, nil
		}
		records = without(records, failure.Line)
	}
	return 0, failures, nil
}

func without(records []Record, line int) []Record {
	out := make([]Record, 0, len(records))
	for _, r := range records {
		if r.Line != line {
			out = append(out, r)
		}
	}
	return out
}

// loadBatch writes records with COPY, or for an upsert COPYs them into a
// temporary table and merges from there.
func loadBatch(ctx context.Context, tx pgx.Tx, target Target, records []Record) (*Failure, error) {
	var buf bytes.Buffer
	for _, r := range records {
		row, err := AppendCSVRow(nil, target.Columns, r)
		if err != nil {
			return nil, err
		}
		buf.Write(row)
	}
	columns := quoteColumns(target.Columns)
	table := pgx.Identifier{target.Schema, target.Table}.Sanitize()
	if len(target.UpsertOn) == 0 {
		_, err := tx.Conn().PgConn().CopyFrom(ctx, &buf, fmt.Sprintf("COPY %s (%s) FROM STDIN WITH (FORMAT csv)", table, columns))
		if err != nil {
			return refusal(err, records, false)
		}
		return nil, nil
	}
	staging := pgx.Identifier{"gregale_import_rows"}.Sanitize()
	if _, err := tx.Exec(ctx, fmt.Sprintf("CREATE TEMP TABLE %s ON COMMIT DROP AS SELECT %s FROM %s WITH NO DATA", staging, columns, table)); err != nil {
		return refusal(err, records, true)
	}
	if _, err := tx.Conn().PgConn().CopyFrom(ctx, &buf, fmt.Sprintf("COPY %s (%s) FROM STDIN WITH (FORMAT csv)", staging, columns)); err != nil {
		return refusal(err, records, false)
	}
	conflict := "DO NOTHING"
	if updates := updateList(target); updates != "" {
		conflict = "DO UPDATE SET " + updates
	}
	_, err := tx.Exec(ctx, fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s ON CONFLICT (%s) %s", table, columns, columns, staging, quoteColumns(target.UpsertOn), conflict))
	if err == nil {
		_, err = tx.Exec(ctx, "DROP TABLE "+staging)
	}
	if err != nil {
		return refusal(err, records, true)
	}
	return nil, nil
}

func quoteColumns(columns []string) string {
	quoted := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = pgx.Identifier{c}.Sanitize()
	}
	return strings.Join(quoted, ", ")
}

func updateList(target Target) string {
	keys := map[string]bool{}
	for _, k := range target.UpsertOn {
		keys[k] = true
	}
	var sets []string
	for _, c := range target.Columns {
		if !keys[c] {
			q := pgx.Identifier{c}.Sanitize()
			sets = append(sets, q+" = EXCLUDED."+q)
		}
	}
	return strings.Join(sets, ", ")
}

// refusal turns a PostgreSQL error into a Failure on the row COPY names, or
// on the whole batch (whole: true, or no row named). Anything that is not a
// PostgreSQL error is returned as an error.
func refusal(err error, records []Record, whole bool) (*Failure, error) {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return nil, err
	}
	message := pgErr.Message
	if pgErr.Detail != "" {
		message += ": " + pgErr.Detail
	}
	if row := CopyErrorRow(pgErr.Where); !whole && row >= 1 && row <= len(records) {
		return &Failure{Line: records[row-1].Line, Code: pgErr.Code, Message: message}, nil
	}
	return &Failure{Line: records[0].Line, LastLine: records[len(records)-1].Line, Code: pgErr.Code, Message: message}, nil
}
