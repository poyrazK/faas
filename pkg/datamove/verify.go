package datamove

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// TableCheck compares one table on both ends.
type TableCheck struct {
	Table          string `json:"table"`
	SourceRows     int64  `json:"source_rows"`
	TargetRows     int64  `json:"target_rows"`
	ChecksumsMatch bool   `json:"checksums_match"`
	// ChangedSinceCopy counts inserts, updates and deletes on the source
	// after the move's snapshot (an upper bound: a write that raced the
	// snapshot counts too).
	ChangedSinceCopy int64 `json:"changed_since_copy"`
}

// Match reports whether the table is identical on both ends.
func (c TableCheck) Match() bool { return c.SourceRows == c.TargetRows && c.ChecksumsMatch }

// checksumSQL hashes every row's text form, order-independent. Both
// sessions run SetSessionSQL, so the text forms agree.
func checksumSQL(rel string, cols []string) string {
	return fmt.Sprintf(`SELECT count(*), coalesce(md5(string_agg(h, '' ORDER BY h)), '') FROM (SELECT md5(ROW(%s)::text) h FROM %s) s`, idents(cols), rel)
}

// Verify compares row counts and checksums of every moved table, and how
// much each changed on the source since the copy.
func Verify(ctx context.Context, source, target *pgx.Conn, state *State) ([]TableCheck, error) {
	counters, err := Counters(ctx, source)
	if err != nil {
		return nil, err
	}
	for _, conn := range []*pgx.Conn{source, target} {
		if _, err := conn.Exec(ctx, SetSessionSQL); err != nil {
			return nil, fmt.Errorf("prepare the session: %w", err)
		}
	}
	out := make([]TableCheck, 0, len(state.Tables))
	for _, t := range state.Tables {
		c := TableCheck{Table: t.String(), ChangedSinceCopy: max(counters[t.String()]-t.Changes, 0)}
		var srcSum, dstSum string
		if err := source.QueryRow(ctx, checksumSQL(t.Source(), t.Columns)).Scan(&c.SourceRows, &srcSum); err != nil {
			return nil, fmt.Errorf("checksum %s on the source: %w", t, err)
		}
		if err := target.QueryRow(ctx, checksumSQL(t.Target(), t.Columns)).Scan(&c.TargetRows, &dstSum); err != nil {
			return nil, fmt.Errorf("checksum %s on Gregale: %w", t, err)
		}
		c.ChecksumsMatch = srcSum == dstSum
		out = append(out, c)
	}
	return out, nil
}

// TopUpResult is what a top-up merged.
type TopUpResult struct {
	Tables   []string
	Problems []Problem
}

// TopUp brings every table that changed since the copy up to the source's
// current state in one target transaction: rows gone from the source are
// deleted (children first), the rest are merged on the table's key
// (parents first). A changed table without a key is reported, not touched.
func TopUp(ctx context.Context, source, target *pgx.Conn, state *State, say Progress) (*TopUpResult, error) {
	if say == nil {
		say = func(string, ...any) {}
	}
	counters, err := Counters(ctx, source)
	if err != nil {
		return nil, err
	}
	stx, _, err := exportSnapshot(ctx, source)
	if err != nil {
		return nil, err
	}
	defer stx.Rollback(ctx) //nolint:errcheck // read-only
	inv := &Inventory{Tables: state.Tables}
	res := &TopUpResult{}
	if _, err := target.Exec(ctx, SetSessionSQL); err != nil {
		return nil, fmt.Errorf("prepare the target session: %w", err)
	}
	var changed []Table
	for _, t := range inv.LoadOrder() {
		if counters[t.String()] == t.Changes {
			// Counters arrive late (each session flushes its own, up to seconds
			// after a write) and TRUNCATE moves none: compare the rows themselves.
			differ, err := contentDiffers(ctx, stx, target, t)
			if err != nil {
				return nil, err
			}
			if !differ {
				continue
			}
		}
		if len(t.Key) == 0 {
			res.Problems = append(res.Problems, Problem{Object: t.String(), Reason: "changed since the copy but has no primary or unique key to merge on; copy it by hand"})
			continue
		}
		changed = append(changed, t)
	}
	if len(changed) == 0 {
		return res, nil
	}
	ttx, err := target.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin on the target: %w", err)
	}
	defer ttx.Rollback(ctx) //nolint:errcheck // committed below on success
	for i, t := range changed {
		say("Reading %s", t)
		stage := fmt.Sprintf("gregale_move_%d", i)
		if _, err := ttx.Exec(ctx, fmt.Sprintf("CREATE TEMP TABLE %s ON COMMIT DROP AS SELECT %s FROM %s WITH NO DATA", stage, idents(t.Columns), t.Target())); err != nil {
			return nil, fmt.Errorf("stage %s: %w", t, err)
		}
		if _, err := copyTable(ctx, stx, ttx, t, stage); err != nil {
			return nil, err
		}
	}
	var resume strings.Builder
	for _, t := range changed {
		enable, err := pauseTriggers(ctx, ttx, t)
		if err != nil {
			return nil, err
		}
		resume.WriteString(enable)
	}
	for i := len(changed) - 1; i >= 0; i-- {
		t := changed[i]
		if _, err := ttx.Exec(ctx, fmt.Sprintf("DELETE FROM %s t WHERE NOT EXISTS (SELECT 1 FROM gregale_move_%d s WHERE %s)", t.Target(), i, keyMatch(t.Key))); err != nil {
			return nil, fmt.Errorf("remove rows deleted from %s: %w", t, err)
		}
	}
	for i, t := range changed {
		say("Merging %s", t)
		if _, err := ttx.Exec(ctx, mergeSQL(t, fmt.Sprintf("gregale_move_%d", i))); err != nil {
			return nil, fmt.Errorf("merge %s: %w", t, err)
		}
		res.Tables = append(res.Tables, t.String())
	}
	if resume.Len() > 0 {
		if _, err := ttx.Exec(ctx, resume.String()); err != nil {
			return nil, fmt.Errorf("turn triggers back on: %w", err)
		}
	}
	if err := copySequencesTo(ctx, stx, ttx, state.Sequences); err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit the top-up: %w", err)
	}
	// Only merged tables are in sync now; a changed table the top-up could
	// not merge keeps its old counter, so the next run reports it again.
	for i := range state.Tables {
		if slices.Contains(res.Tables, state.Tables[i].String()) {
			state.Tables[i].Changes = counters[state.Tables[i].String()]
		}
	}
	state.CopiedAt = time.Now().UTC()
	return res, nil
}

// contentDiffers compares a table's rows in the source snapshot with the
// target's, by count and checksum as Verify does.
func contentDiffers(ctx context.Context, src pgx.Tx, target *pgx.Conn, t Table) (bool, error) {
	var a, b int64
	var srcSum, dstSum string
	if err := src.QueryRow(ctx, checksumSQL(t.Source(), t.Columns)).Scan(&a, &srcSum); err != nil {
		return false, fmt.Errorf("checksum %s on the source: %w", t, err)
	}
	if err := target.QueryRow(ctx, checksumSQL(t.Target(), t.Columns)).Scan(&b, &dstSum); err != nil {
		return false, fmt.Errorf("checksum %s on Gregale: %w", t, err)
	}
	return a != b || srcSum != dstSum, nil
}

func keyMatch(key []string) string {
	parts := make([]string, len(key))
	for i, k := range key {
		parts[i] = fmt.Sprintf("s.%s IS NOT DISTINCT FROM t.%s", ident(k), ident(k))
	}
	return strings.Join(parts, " AND ")
}

// mergeSQL inserts the staged rows and updates those whose key exists.
// Identity-always columns take the source's values on insert and are never
// updated. Rows whose values did not change are left untouched.
func mergeSQL(t Table, stage string) string {
	var set []string
	for _, c := range t.Columns {
		if !slices.Contains(t.Key, c) && !slices.Contains(t.Identity, c) {
			set = append(set, fmt.Sprintf("%s = EXCLUDED.%s", ident(c), ident(c)))
		}
	}
	conflict := "DO NOTHING"
	if len(set) > 0 {
		// Rows that did not change stay untouched. Compared as text: json
		// and a few other types have no equality operator.
		conflict = fmt.Sprintf("DO UPDATE SET %s WHERE ROW(%s)::text IS DISTINCT FROM ROW(%s)::text", strings.Join(set, ", "), prefixed("t", t.Columns), prefixed("EXCLUDED", t.Columns))
	}
	return fmt.Sprintf("INSERT INTO %s AS t (%s) OVERRIDING SYSTEM VALUE SELECT %s FROM %s ON CONFLICT (%s) %s", t.Target(), idents(t.Columns), idents(t.Columns), stage, idents(t.Key), conflict)
}

// copySequencesTo carries positions to where the sequences live after the
// move (public → api).
func copySequencesTo(ctx context.Context, src, dst pgx.Tx, seqs []string) error {
	for _, seq := range seqs {
		var last int64
		var called bool
		if err := src.QueryRow(ctx, "SELECT last_value, is_called FROM "+seq).Scan(&last, &called); err != nil {
			return fmt.Errorf("read sequence %s: %w", seq, err)
		}
		// Never move a sequence back: when the target is ahead (or level and
		// already handed out its value), its own position and is_called stay.
		if _, err := dst.Exec(ctx, "SELECT pg_catalog.setval($1::regclass, CASE WHEN t.last_value > $2 THEN t.last_value ELSE $2 END, CASE WHEN t.last_value > $2 THEN t.is_called WHEN t.last_value = $2 THEN t.is_called OR $3 ELSE $3 END) FROM "+targetSequence(seq)+" t", targetSequence(seq), last, called); err != nil {
			return fmt.Errorf("set sequence %s: %w", seq, err)
		}
	}
	return nil
}

func prefixed(alias string, columns []string) string {
	parts := make([]string, len(columns))
	for i, c := range columns {
		parts[i] = alias + "." + ident(c)
	}
	return strings.Join(parts, ", ")
}

// pauseTriggers turns off t's enabled user triggers for the rest of tx and
// returns the SQL that turns them back on as they were. A top-up replays
// rows the source already processed: updated_at stamps, audit rows and
// change events must not fire for them, just as they did not during the
// first copy, which ran before the triggers existed. Foreign-key triggers
// are internal and stay on.
func pauseTriggers(ctx context.Context, tx pgx.Tx, t Table) (string, error) {
	rows, err := tx.Query(ctx, `SELECT tgname::text, tgenabled::text FROM pg_trigger
		WHERE tgrelid = $1::regclass AND NOT tgisinternal AND tgenabled <> 'D' ORDER BY tgname`, t.Target())
	if err != nil {
		return "", fmt.Errorf("list triggers on %s: %w", t, err)
	}
	type trigger struct{ name, state string }
	var triggers []trigger
	for rows.Next() {
		var tr trigger
		if err := rows.Scan(&tr.name, &tr.state); err != nil {
			rows.Close()
			return "", fmt.Errorf("list triggers on %s: %w", t, err)
		}
		triggers = append(triggers, tr)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("list triggers on %s: %w", t, err)
	}
	var enable strings.Builder
	for _, tr := range triggers {
		if _, err := tx.Exec(ctx, fmt.Sprintf("ALTER TABLE %s DISABLE TRIGGER %s", t.Target(), ident(tr.name))); err != nil {
			return "", fmt.Errorf("pause trigger %s on %s: %w", tr.name, t, err)
		}
		mode := map[string]string{"A": " ALWAYS", "R": " REPLICA"}[tr.state]
		fmt.Fprintf(&enable, "ALTER TABLE %s ENABLE%s TRIGGER %s;\n", t.Target(), mode, ident(tr.name))
	}
	return enable.String(), nil
}
