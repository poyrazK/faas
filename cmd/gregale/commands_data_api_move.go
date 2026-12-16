package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/datamove"
)

// `gregale data-api move supabase|postgres NAME` (ADR-20261208120000
// §3). Everything runs on the user's machine: the CLI reads the source with
// pg_dump and COPY and writes the Data API's database through the migration
// binding's tunnel, so source credentials never reach Gregale.

const dataAPIMoveUsage = "usage: gregale data-api move supabase|postgres NAME [--db-url-env ENV] [--verify | --since STATE | --storage --project REF] [--state FILE] [--users-file FILE] [--pg-bin DIR] [--migration-app APP] [--env SCOPE]"

const dataAPIMoveSourceEnv = "GREGALE_MOVE_SOURCE_URL"

type dataAPIMoveOptions struct {
	kind                     datamove.Kind
	app, scope, migrationApp string
	sourceEnv, state, since  string
	usersFile                string
	pgBin                    string
	verify, storage          bool
	project, serviceKeyEnv   string
	serverKeyEnv             string
	anonKeyEnv               string
	waitTimeout              time.Duration
}

type dataAPIMoveReceipt struct {
	App       string        `json:"app"`
	Source    datamove.Kind `json:"source"`
	Mode      string        `json:"mode"`
	StateFile string        `json:"state_file"`
	Tables    int           `json:"tables,omitempty"`
	Rows      int64         `json:"rows,omitempty"`
	Policies  int           `json:"policies,omitempty"`
	// PublicRead: tables the move put on the public-read allowlist.
	PublicRead []string                   `json:"public_read,omitempty"`
	Users      int                        `json:"users,omitempty"`
	UsersFile  string                     `json:"users_file,omitempty"`
	Grants     int                        `json:"grants_not_copied,omitempty"`
	Checks     []datamove.TableCheck      `json:"checks,omitempty"`
	Merged     []string                   `json:"merged,omitempty"`
	Storage    *dataAPIMoveStorageReceipt `json:"storage,omitempty"`
	Reads      []datamove.ReadCheck       `json:"reads,omitempty"`
	Problems   []datamove.Problem         `json:"problems"`
	Match      *bool                      `json:"match,omitempty"`
	// again holds the flags a printed next command repeats (a non-default
	// --env, --db-url-env or --migration-app); state, a non-default --state.
	again, state string
}

func cmdDataAPIMove(args []string) int {
	opts, ok := parseDataAPIMove(args)
	if !ok {
		PrintUsage(os.Stderr, dataAPIMoveUsage, "data-api")
		return 1
	}
	sourceURL := os.Getenv(opts.sourceEnv)
	if !strings.HasPrefix(sourceURL, "postgres://") && !strings.HasPrefix(sourceURL, "postgresql://") {
		return printErr("No source database", fmt.Errorf("put the source's postgres:// URL in %s (for Supabase, the direct or session-pooler connection string, not the transaction pooler on port 6543)", opts.sourceEnv))
	}
	if !opts.verify && opts.since == "" && !opts.storage {
		if _, err := os.Stat(opts.state); err == nil {
			return printErr("Already moved", fmt.Errorf("%s already records a move into %s; check it with --verify, or bring it up to date with --since %s", opts.state, opts.app, opts.state))
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	source, err := pgx.Connect(ctx, sourceURL)
	if err != nil {
		return printErr("Could not connect to the source", errors.New(redactDataAPIMoveURL(err.Error(), sourceURL)))
	}
	defer func() { _ = source.Close(context.WithoutCancel(ctx)) }()
	receipt := dataAPIMoveReceipt{App: opts.app, Source: opts.kind, StateFile: opts.state, Problems: []datamove.Problem{}}
	receipt.again, receipt.state = opts.nextFlags()
	switch {
	case opts.verify:
		receipt.Mode = "verify"
		err = verifyDataAPIMove(ctx, client, opts, source, &receipt)
	case opts.storage:
		receipt.Mode = "storage"
		err = moveDataAPIStorage(ctx, client, opts, source, &receipt)
	case opts.since != "":
		receipt.Mode, receipt.StateFile = "top-up", opts.since
		err = topUpDataAPIMove(ctx, client, opts, source, &receipt)
	default:
		receipt.Mode = "copy"
		err = runDataAPIMove(ctx, client, opts, source, sourceURL, &receipt)
	}
	if err != nil {
		return printErr("Move failed", errors.New(redactDataAPIMoveURL(err.Error(), sourceURL)))
	}
	return printDataAPIMove(receipt)
}

// nextFlags returns the flags a printed next command must repeat to act on
// the same move, and the --state flag when the state file is not the default.
func (o dataAPIMoveOptions) nextFlags() (again, state string) {
	if o.scope != api.DefaultEnvScope {
		again += " --env " + o.scope
	}
	if o.sourceEnv != dataAPIMoveSourceEnv {
		again += " --db-url-env " + o.sourceEnv
	}
	if o.migrationApp != "" {
		again += " --migration-app " + o.migrationApp
	}
	if o.state != fmt.Sprintf("gregale-move-%s-%s.json", o.app, o.scope) {
		state = " --state " + o.state
	}
	return again, state
}

func parseDataAPIMove(args []string) (dataAPIMoveOptions, bool) {
	fs := newFlagSet("data-api move", flag.ContinueOnError)
	sourceEnv := fs.String("db-url-env", dataAPIMoveSourceEnv, "environment variable holding the source's postgres:// URL")
	verify := fs.Bool("verify", false, "compare row counts and checksums of every moved table and report source writes since the copy")
	since := fs.String("since", "", "merge what changed on the source since the copy recorded in this state file")
	state := fs.String("state", "", "where the move records its tables (default gregale-move-NAME-SCOPE.json)")
	usersFile := fs.String("users-file", "", "where a Supabase move writes Auth users for auth import (default gregale-move-NAME-SCOPE-users.jsonl)")
	storage := fs.Bool("storage", false, "copy Supabase Storage files into the Data API's file storage (after the database)")
	project := fs.String("project", "", "Supabase project ref, or its API URL for a self-hosted Supabase (with --storage)")
	serviceKeyEnv := fs.String("service-key-env", "SUPABASE_SERVICE_ROLE_KEY", "variable holding the Supabase service-role key (with --storage)")
	serverKeyEnv := fs.String("server-key-env", "GREGALE_DATA_API_SERVER_KEY", "variable holding a Data API server key (with --storage)")
	anonKeyEnv := fs.String("anon-key-env", "SUPABASE_ANON_KEY", "variable holding the Supabase anon key (--verify with --project compares reads)")
	pgBin := fs.String("pg-bin", "", "directory holding pg_dump and pg_restore (default: PATH)")
	migrationApp := fs.String("migration-app", "", "app holding the migration binding, when it is not the Data API app")
	scope := fs.String("scope", api.DefaultEnvScope, "environment scope")
	waitTimeout := fs.Duration("wait-timeout", appExecInteractiveStartupWait, "maximum time to wait for the tunnel's task VM to start")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 {
		return dataAPIMoveOptions{}, false
	}
	kind, err := datamove.ParseKind(fs.Arg(0))
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return dataAPIMoveOptions{}, false
	}
	opts := dataAPIMoveOptions{kind: kind, app: fs.Arg(1), scope: *scope, migrationApp: *migrationApp, sourceEnv: *sourceEnv, state: *state,
		since: *since, pgBin: *pgBin, verify: *verify, waitTimeout: *waitTimeout, usersFile: *usersFile, storage: *storage, project: *project, serviceKeyEnv: *serviceKeyEnv, serverKeyEnv: *serverKeyEnv, anonKeyEnv: *anonKeyEnv}
	if opts.state == "" {
		opts.state = fmt.Sprintf("gregale-move-%s-%s.json", opts.app, opts.scope)
	}
	if opts.usersFile == "" {
		opts.usersFile = fmt.Sprintf("gregale-move-%s-%s-users.jsonl", opts.app, opts.scope)
	}
	valid := api.ValidAppSlug(opts.app) && api.ValidateScope(opts.scope) == nil && (!opts.verify || opts.since == "") &&
		(opts.migrationApp == "" || api.ValidAppSlug(opts.migrationApp)) && opts.sourceEnv != "" &&
		(!opts.storage || (opts.kind == datamove.Supabase && opts.project != "" && !opts.verify && opts.since == "")) &&
		(opts.project == "" || opts.kind == datamove.Supabase)
	return opts, valid
}

func (o dataAPIMoveOptions) target() dataAPIImportOptions {
	return dataAPIImportOptions{app: o.app, scope: o.scope, migrationApp: o.migrationApp, waitTimeout: o.waitTimeout}
}

func runDataAPIMove(ctx context.Context, client *api.Client, opts dataAPIMoveOptions, source *pgx.Conn, sourceURL string, r *dataAPIMoveReceipt) error {
	anonymous, err := copyDataAPIMove(ctx, client, opts, source, sourceURL, r)
	if err != nil || len(anonymous) == 0 {
		return err
	}
	// After the tunnel task ends: the restart below replaces the instance.
	if err := allowDataAPIMoveAnonymousReads(ctx, client, opts, anonymous, r); err != nil {
		return fmt.Errorf("the move committed, but anonymous reads of %s were not allowed: %w", strings.Join(anonymous, ", "), err)
	}
	return nil
}

// allowDataAPIMoveAnonymousReads puts the tables the source let anonymous
// clients read on the public-read allowlist and restarts the API with it, so
// a publishable-key read keeps working after the move; their policies still
// decide the rows. A stored allowlist cannot be read back (settings are
// sealed), so then the move lists the tables to add instead of replacing it.
func allowDataAPIMoveAnonymousReads(ctx context.Context, client *api.Client, opts dataAPIMoveOptions, tables []string, r *dataAPIMoveReceipt) error {
	list := strings.Join(tables, ",")
	if len(tables) > api.DataAPIPublicReadMaxRelations {
		r.Problems = append(r.Problems, datamove.Problem{Object: "public-read allowlist", Reason: fmt.Sprintf("%d tables are readable anonymously on the source, more than the %d the allowlist holds; pick the ones clients read without a token and run gregale data-api configure %s --public-read SCHEMA.TABLE,...", len(tables), api.DataAPIPublicReadMaxRelations, opts.app)})
		return nil
	}
	secrets, err := client.ListSecretsWithScope(ctx, opts.app, opts.scope)
	if err != nil {
		return err
	}
	for _, secret := range secrets.Secrets {
		if secret.Key == "DATA_API_PUBLIC_READ" && (secret.Scope == "" || secret.Scope == opts.scope) {
			r.Problems = append(r.Problems, datamove.Problem{Object: "public-read allowlist", Reason: "is already set, so the move kept it; anonymous clients read " + list + " on the source: add them with gregale data-api configure " + opts.app + " --public-read (your current list)," + list})
			return nil
		}
	}
	if err := client.SetSecretWithScope(ctx, opts.app, "DATA_API_PUBLIC_READ", list, opts.scope); err != nil {
		return err
	}
	if _, _, err := restartDataAPISettings(ctx, client, opts.app); err != nil {
		return err
	}
	r.PublicRead = tables
	return nil
}

// copyDataAPIMove copies the source through the migration tunnel and returns
// the tables anonymous clients could read there.
func copyDataAPIMove(ctx context.Context, client *api.Client, opts dataAPIMoveOptions, source *pgx.Conn, sourceURL string, r *dataAPIMoveReceipt) ([]string, error) {
	tools, err := datamove.FindTools(opts.pgBin)
	if err != nil {
		return nil, err
	}
	target, closeTunnel, err := openDataAPIMigrationConn(ctx, client, opts.target())
	if err != nil {
		return nil, err
	}
	defer closeTunnel()
	res, err := datamove.Move(ctx, source, target, datamove.Options{Kind: opts.kind, SourceURL: sourceURL, Tools: tools, UsersFile: opts.usersFile,
		Progress: func(format string, args ...any) { PrintProgress(osStderr, format, args...) }})
	if err != nil {
		return nil, err
	}
	// The Data API serves the new tables once PostgREST reloads its schema.
	_, _ = target.Exec(ctx, "NOTIFY pgrst, 'reload schema'")
	res.State.App, res.State.Scope = opts.app, opts.scope
	if err := res.State.Save(opts.state); err != nil {
		return nil, fmt.Errorf("the move committed, but its state file could not be written: %w", err)
	}
	r.Tables, r.Rows, r.Policies, r.Grants = len(res.State.Tables), res.Rows, res.Policies, res.Grants
	if res.Users > 0 {
		r.Users, r.UsersFile = res.Users, opts.usersFile
	}
	r.Problems = append(r.Problems, res.State.Problems...)
	return res.AnonymousReads, nil
}

func verifyDataAPIMove(ctx context.Context, client *api.Client, opts dataAPIMoveOptions, source *pgx.Conn, r *dataAPIMoveReceipt) error {
	state, err := loadDataAPIMoveState(opts.state, opts)
	if err != nil {
		return err
	}
	target, closeTunnel, err := openDataAPIMigrationConn(ctx, client, opts.target())
	if err != nil {
		return err
	}
	defer closeTunnel()
	checks, err := datamove.Verify(ctx, source, target, state)
	if err != nil {
		return err
	}
	match := true
	for _, c := range checks {
		match = match && c.Match()
	}
	if opts.kind == datamove.Supabase && opts.project != "" {
		reads, err := compareDataAPIMoveReads(ctx, client, opts, state)
		if err != nil {
			return err
		}
		for _, c := range reads {
			match = match && c.Match
		}
		r.Reads = reads
	}
	r.Checks, r.Match, r.Tables = checks, &match, len(checks)
	r.Problems = append(r.Problems, state.Problems...)
	return nil
}

// compareDataAPIMoveReads replays anonymous reads of the moved tables
// against Supabase (with its anon key) and the Data API (with its
// publishable key).
func compareDataAPIMoveReads(ctx context.Context, client *api.Client, opts dataAPIMoveOptions, state *datamove.State) ([]datamove.ReadCheck, error) {
	supabaseURL, err := supabaseStorageURL(opts.project)
	if err != nil {
		return nil, err
	}
	anonKey := os.Getenv(opts.anonKeyEnv)
	if anonKey == "" {
		return nil, fmt.Errorf("put the Supabase anon (publishable) key in %s to compare reads", opts.anonKeyEnv)
	}
	app, err := client.GetApp(ctx, opts.app)
	if err != nil {
		return nil, err
	}
	keys := dataAPIKeysReceipt{App: opts.app, Scope: opts.scope}
	if err := readDataAPIClientSettings(ctx, client, &keys); err != nil {
		return nil, err
	}
	if keys.PublishableKey == "" || dataAPIAppURL(app) == "" {
		return nil, fmt.Errorf("%s has no publishable key or URL yet; run gregale data-api keys %s --rotate", opts.app, opts.app)
	}
	httpc := &http.Client{Timeout: api.DataAPIMoveReadTimeout}
	return datamove.CompareReads(ctx, httpc, datamove.Endpoint{URL: supabaseURL, Key: anonKey},
		datamove.Endpoint{URL: dataAPIAppURL(app), Key: keys.PublishableKey}, state.Tables, api.DataAPIMoveReadSampleRows)
}

func topUpDataAPIMove(ctx context.Context, client *api.Client, opts dataAPIMoveOptions, source *pgx.Conn, r *dataAPIMoveReceipt) error {
	state, err := loadDataAPIMoveState(opts.since, opts)
	if err != nil {
		return err
	}
	target, closeTunnel, err := openDataAPIMigrationConn(ctx, client, opts.target())
	if err != nil {
		return err
	}
	defer closeTunnel()
	res, err := datamove.TopUp(ctx, source, target, state, func(format string, args ...any) { PrintProgress(osStderr, format, args...) })
	if err != nil {
		return err
	}
	if err := state.Save(opts.since); err != nil {
		return fmt.Errorf("the top-up committed, but %s could not be updated: %w", opts.since, err)
	}
	r.Merged, r.Tables = res.Tables, len(res.Tables)
	r.Problems = append(r.Problems, res.Problems...)
	return nil
}

func loadDataAPIMoveState(path string, opts dataAPIMoveOptions) (*datamove.State, error) {
	state, err := datamove.LoadState(path)
	if err != nil {
		return nil, err
	}
	if state.App != opts.app || state.Scope != opts.scope || state.Kind != opts.kind {
		return nil, fmt.Errorf("%s records a move from %s into %s (scope %s), not this one", path, state.Kind, state.App, state.Scope)
	}
	return state, nil
}

// redactDataAPIMoveURL keeps the source URL (and its password) out of
// errors a driver or pg_dump may echo.
func redactDataAPIMoveURL(msg, sourceURL string) string {
	if sourceURL == "" {
		return msg
	}
	return strings.ReplaceAll(msg, sourceURL, "[source URL]")
}

func printDataAPIMove(r dataAPIMoveReceipt) int {
	// Failed files mean the storage move is not done: a script must not switch
	// traffic on it.
	// A top-up's problems are changed tables it could not merge: the copy is
	// behind the source until they are copied by hand.
	ok := (r.Match == nil || *r.Match) && (r.Storage == nil || r.Storage.Failures == 0) && (r.Mode != "top-up" || len(r.Problems) == 0)
	if jsonOutput {
		if code := jsonOut(writeJSON(r)); code != 0 {
			return code
		}
		if ok {
			return 0
		}
		return 1
	}
	switch r.Mode {
	case "copy":
		PrintOK(osStdout, "Moved %d tables (%d rows) and %d policies into %s; state in %s", r.Tables, r.Rows, r.Policies, r.App, r.StateFile)
		if r.Users > 0 {
			_, _ = fmt.Fprintf(osStdout, "Wrote %d Auth users with their password hashes to %s (keep it private). Import them, keeping their IDs: gregale auth import AUTH_APP --from supabase --file %s --dry-run\n", r.Users, r.UsersFile, r.UsersFile)
		}
		if len(r.PublicRead) > 0 {
			_, _ = fmt.Fprintf(osStdout, "Anonymous clients read %s on the source, so they are on the public-read allowlist now; their policies still decide the rows.\n", strings.Join(r.PublicRead, ", "))
		}
		_, _ = fmt.Fprintf(osStdout, "Next: gregale data-api move %s %s --verify%s%s\n", r.Source, r.App, r.state, r.again)
		if r.Grants > 0 {
			_, _ = fmt.Fprintf(osStdout, "%d grants were not copied: the Data API's login gets the api schema's grants, and policies decide rows.\n", r.Grants)
		}
	case "verify":
		for _, c := range r.Checks {
			changed := ""
			if c.ChangedSinceCopy > 0 {
				changed = fmt.Sprintf(", %d source writes since the copy", c.ChangedSinceCopy)
			}
			mark := PrintOK
			if !c.Match() {
				mark = PrintFail
			}
			mark(osStdout, "%s: %d rows on the source, %d on Gregale%s", c.Table, c.SourceRows, c.TargetRows, changed)
		}
		if ok {
			PrintOK(osStdout, "Every table matches the source")
		} else {
			_, _ = fmt.Fprintf(osStdout, "Some tables differ. Stop writes to the source, then run gregale data-api move %s %s --since %s%s, and verify again.\n", r.Source, r.App, r.StateFile, r.again)
		}
	case "storage":
		s := r.Storage
		PrintOK(osStdout, "Copied %d files (%d bytes) into %s; %d were already there", s.Copied, s.Bytes, r.App, s.Skipped)
		if s.Failures > 0 {
			_, _ = fmt.Fprintf(osStdout, "%d files failed (listed below); run the same command again to retry them.\n", s.Failures)
		}
	case "top-up":
		switch {
		case len(r.Merged) == 0 && len(r.Problems) == 0:
			PrintOK(osStdout, "Nothing changed on the source since the copy")
		case len(r.Merged) == 0:
			PrintFail(osStdout, "Nothing merged: the source changed only in tables listed below")
		default:
			PrintOK(osStdout, "Merged source changes into %s: %s", r.App, strings.Join(r.Merged, ", "))
		}
	}
	if len(r.Problems) > 0 {
		_, _ = fmt.Fprintf(osStdout, "\n%d items need a manual step before you switch traffic:\n", len(r.Problems))
		for _, p := range r.Problems {
			_, _ = fmt.Fprintf(osStdout, "  - %s: %s\n", p.Object, p.Reason)
		}
	}
	if !ok {
		return 1
	}
	return 0
}
