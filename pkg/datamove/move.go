package datamove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// State is what a move records locally for --verify and --since. It holds
// no credentials.
type State struct {
	Version   int       `json:"version"`
	Kind      Kind      `json:"kind"`
	App       string    `json:"app"`
	Scope     string    `json:"scope"`
	CopiedAt  time.Time `json:"copied_at"`
	Tables    []Table   `json:"tables"`
	Sequences []string  `json:"sequences,omitempty"`
	Problems  []Problem `json:"problems,omitempty"`
}

// LoadState reads a state file a move wrote.
func LoadState(path string) (*State, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the move state %s: %w", path, err)
	}
	var s State
	if err := json.Unmarshal(raw, &s); err != nil || s.Version != 1 {
		return nil, fmt.Errorf("%s is not a move state file", path)
	}
	return &s, nil
}

// Save writes the state file, readable only by the user.
func (s *State) Save(path string) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o600)
}

// Progress reports what a move is doing.
type Progress func(format string, args ...any)

// Options shape a move.
type Options struct {
	Kind      Kind
	SourceURL string
	Tools     Tools
	Progress  Progress
	// UsersFile receives a Supabase source's Auth users for `auth import
	// --from supabase`; empty skips them.
	UsersFile string
}

// Result is what a move did.
type Result struct {
	State    *State
	Rows     int64
	Policies int
	Grants   int
	Users    int
	// AnonymousReads are the moved api tables an anonymous client could
	// read on the source (AnonymousReadTables).
	AnonymousReads []string
}

// Move copies the source into target in one transaction: on any error the
// target is left as it was, and the move can run again.
func Move(ctx context.Context, source, target *pgx.Conn, opts Options) (*Result, error) {
	say := opts.Progress
	if say == nil {
		say = func(string, ...any) {}
	}
	counters, err := Counters(ctx, source)
	if err != nil {
		return nil, err
	}
	stx, snapshot, err := exportSnapshot(ctx, source)
	if err != nil {
		return nil, err
	}
	defer stx.Rollback(ctx) //nolint:errcheck // read-only
	inv, err := Inspect(ctx, stx, opts.Kind)
	if err != nil {
		return nil, err
	}
	for i := range inv.Tables {
		inv.Tables[i].Changes = counters[inv.Tables[i].String()]
	}
	say("Reading the schema of %d tables in %s", len(inv.Tables), strings.Join(inv.Schemas, ", "))
	schema, err := opts.Tools.DumpSchema(ctx, opts.SourceURL, snapshot, inv)
	if err != nil {
		return nil, err
	}
	if _, err := target.Exec(ctx, SetSessionSQL); err != nil {
		return nil, fmt.Errorf("prepare the target session: %w", err)
	}
	ttx, err := target.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin on the target: %w", err)
	}
	defer ttx.Rollback(ctx) //nolint:errcheck // committed below on success
	res := &Result{Grants: schema.Grants}
	settings, err := targetSettings(ctx, ttx)
	if err != nil {
		return nil, err
	}
	schema.PreData, schema.PostData = DropUnknownSettings(schema.PreData, settings), DropUnknownSettings(schema.PostData, settings)
	if _, err := ttx.Exec(ctx, KeepExistingSQL); err != nil {
		return nil, fmt.Errorf("record what public and api already hold on Gregale: %w", err)
	}
	if err := prepareTarget(ctx, ttx, inv); err != nil {
		return nil, err
	}
	if _, err := ttx.Exec(ctx, schema.PreData); err != nil {
		return nil, fmt.Errorf("create the schema on Gregale: %w", err)
	}
	for _, t := range inv.LoadOrder() {
		say("Copying %s", t)
		n, err := copyTable(ctx, stx, ttx, t, t.Source())
		if err != nil {
			return nil, err
		}
		res.Rows += n
	}
	if err := copySequences(ctx, stx, ttx, inv.Sequences); err != nil {
		return nil, err
	}
	say("Adding indexes, constraints and triggers")
	if _, err := ttx.Exec(ctx, schema.PostData); err != nil {
		return nil, fmt.Errorf("add indexes, constraints and triggers on Gregale: %w", err)
	}
	var anonymous []Policy
	if res.Policies, anonymous, err = applyPolicies(ctx, ttx, inv); err != nil {
		return nil, err
	}
	if slices.Contains(inv.Schemas, "public") {
		if _, err := ttx.Exec(ctx, MoveSchemaSQL); err != nil {
			return nil, fmt.Errorf("move public into api: %w", err)
		}
	}
	if _, err := ttx.Exec(ctx, GrantDefaultsSQL); err != nil {
		return nil, fmt.Errorf("grant the Data API's login: %w", err)
	}
	if opts.Kind == Supabase && opts.UsersFile != "" {
		say("Exporting Auth users")
		if res.Users, err = ExportUsers(ctx, stx, opts.UsersFile); err != nil {
			return nil, err
		}
	}
	if err := ttx.Commit(ctx); err != nil {
		// The users file holds password hashes for a move that did not land.
		if opts.Kind == Supabase && opts.UsersFile != "" {
			_ = os.Remove(opts.UsersFile)
		}
		return nil, fmt.Errorf("commit the move: %w", err)
	}
	res.AnonymousReads = AnonymousReadTables(anonymous, inv.Tables)
	res.State = &State{Version: 1, Kind: opts.Kind, CopiedAt: time.Now().UTC(), Tables: inv.Tables, Sequences: inv.Sequences, Problems: inv.Problems}
	return res, nil
}

// targetSettings names the settings the target server knows.
func targetSettings(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT name FROM pg_settings`)
	if err != nil {
		return nil, fmt.Errorf("list the target's settings: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list the target's settings: %w", err)
	}
	known := make(map[string]bool, len(names))
	for _, n := range names {
		known[strings.ToLower(n)] = true
	}
	return known, nil
}

// exportSnapshot opens the read-only transaction every read of a move runs
// in and exports its snapshot for pg_dump.
func exportSnapshot(ctx context.Context, source *pgx.Conn) (pgx.Tx, string, error) {
	if _, err := source.Exec(ctx, SetSessionSQL); err != nil {
		return nil, "", fmt.Errorf("prepare the source session: %w", err)
	}
	tx, err := source.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, "", fmt.Errorf("begin on the source: %w", err)
	}
	var snapshot string
	if err := tx.QueryRow(ctx, `SELECT pg_export_snapshot()`).Scan(&snapshot); err != nil {
		_ = tx.Rollback(ctx)
		return nil, "", fmt.Errorf("export a snapshot of the source (use a direct or session-mode connection, not a transaction pooler): %w", err)
	}
	return tx, snapshot, nil
}

// prepareTarget installs the auth shim and the source's extensions. A plain
// PostgreSQL source that has its own auth schema brings its own auth.uid()
// and friends with the schema, so the shim would collide with them. An
// extension Gregale does not offer is reported; the schema load then names
// what needed it.
func prepareTarget(ctx context.Context, tx pgx.Tx, inv *Inventory) error {
	if (inv.Kind == Supabase || needsShim(inv.Policies)) && !ownAuthSchema(inv) {
		if _, err := tx.Exec(ctx, AuthShimSQL); err != nil {
			return fmt.Errorf("create the auth compatibility functions: %w", err)
		}
	}
	for _, s := range inv.Schemas {
		if _, err := tx.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+ident(s)); err != nil {
			return fmt.Errorf("create schema %s: %w", s, err)
		}
	}
	for _, ext := range inv.Extensions {
		name, schema, _ := strings.Cut(ext, "@")
		sql := fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS %s; CREATE EXTENSION IF NOT EXISTS %s WITH SCHEMA %s", ident(schema), ident(name), ident(schema))
		if err := savepoint(ctx, tx, sql); err != nil {
			inv.problem("extension "+name, "not available on Gregale: "+pgMessage(err))
		}
	}
	return nil
}

// ownAuthSchema reports whether the move copies the source's auth schema.
func ownAuthSchema(inv *Inventory) bool {
	return Copied(inv.Kind, "auth") && slices.Contains(inv.Schemas, "auth")
}

func needsShim(policies []Policy) bool {
	for _, p := range policies {
		for _, r := range p.Roles {
			if supabaseRoles[r] {
				return true
			}
		}
	}
	return false
}

// applyPolicies translates each policy; one that fails to apply (it reads a
// table the move did not copy, say) is reported, not fatal. It returns the
// applied policies too.
func applyPolicies(ctx context.Context, tx pgx.Tx, inv *Inventory) (int, []Policy, error) {
	applied := 0
	var done []Policy
	for _, p := range inv.Policies {
		sql, problem := TranslatePolicy(p, inv.Kind)
		if problem != nil {
			inv.Problems = append(inv.Problems, *problem)
			continue
		}
		if err := savepoint(ctx, tx, sql); err != nil {
			inv.problem(p.String(), "did not apply: "+pgMessage(err))
			continue
		}
		applied++
		done = append(done, p)
	}
	if inv.Kind != Supabase {
		return applied, done, nil
	}
	for _, t := range inv.Tables {
		if !t.RLS {
			continue
		}
		if err := savepoint(ctx, tx, ServiceRolePolicySQL(t)); err != nil {
			inv.problem(t.String(), "service_role policy did not apply: "+pgMessage(err))
		}
	}
	return applied, done, nil
}

// AnonymousReadTables names, as api.TABLE, the moved tables an anonymous
// client could read on the source: row-level security on and a permissive
// SELECT or ALL policy for anon or PUBLIC among policies. The Data API serves
// a request without a token only for relations on its public-read allowlist,
// so the move puts these there and the policies still decide the rows. A
// table outside public (so outside api) is left out: the Data API serves api.
func AnonymousReadTables(policies []Policy, tables []Table) []string {
	rls := map[string]bool{}
	for _, t := range tables {
		rls[t.String()] = t.RLS
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range policies {
		name := TargetSchema(p.Schema) + "." + p.Table
		if seen[name] || !p.Permissive || (p.Command != "SELECT" && p.Command != "ALL") || TargetSchema(p.Schema) != "api" || !rls[p.Schema+"."+p.Table] {
			continue
		}
		if slices.Contains(p.Roles, "anon") || slices.Contains(p.Roles, "public") {
			seen[name] = true
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func savepoint(ctx context.Context, tx pgx.Tx, sql string) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if _, err := sp.Exec(ctx, sql); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	return sp.Commit(ctx)
}

// copyTable streams one table's rows from the source snapshot into dest.
func copyTable(ctx context.Context, src, dst pgx.Tx, t Table, dest string) (int64, error) {
	if len(t.Columns) == 0 {
		return 0, nil
	}
	cols := idents(t.Columns)
	pr, pw := io.Pipe()
	read := make(chan error, 1)
	go func() {
		_, err := src.Conn().PgConn().CopyTo(ctx, pw, fmt.Sprintf("COPY (SELECT %s FROM %s) TO STDOUT", cols, t.Source()))
		_ = pw.CloseWithError(err)
		read <- err
	}()
	tag, err := dst.Conn().PgConn().CopyFrom(ctx, pr, fmt.Sprintf("COPY %s (%s) FROM STDIN", dest, cols))
	_ = pr.CloseWithError(errors.New("copy ended"))
	readErr := <-read
	// A refused write ends the pipe, which the reader then reports as its
	// own failure: the write error is the one that explains it. A failed read
	// also ends the write, with the read's own error: then that one explains it.
	if err != nil && readErr != nil && (errors.Is(err, readErr) || strings.Contains(err.Error(), readErr.Error())) {
		return 0, fmt.Errorf("read %s from the source: %w", t, readErr)
	}
	if err != nil {
		return 0, fmt.Errorf("write %s on Gregale: %w", t, err)
	}
	if readErr != nil {
		return 0, fmt.Errorf("read %s from the source: %w", t, readErr)
	}
	return tag.RowsAffected(), nil
}

// copySequences carries each sequence's position over, so new rows do not
// collide with copied ones.
func copySequences(ctx context.Context, src, dst pgx.Tx, seqs []string) error {
	for _, seq := range seqs {
		var last int64
		var called bool
		if err := src.QueryRow(ctx, "SELECT last_value, is_called FROM "+seq).Scan(&last, &called); err != nil {
			return fmt.Errorf("read sequence %s: %w", seq, err)
		}
		if _, err := dst.Exec(ctx, "SELECT pg_catalog.setval($1::regclass, $2, $3)", seq, last, called); err != nil {
			return fmt.Errorf("set sequence %s: %w", seq, err)
		}
	}
	return nil
}

// targetSequence is where a source sequence lives after the move.
func targetSequence(seq string) string {
	if rest, ok := strings.CutPrefix(seq, "public."); ok {
		return "api." + rest
	}
	return seq
}

func pgMessage(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, " (SQLSTATE"); i > 0 {
		msg = msg[:i]
	}
	return strings.TrimPrefix(msg, "ERROR: ")
}
