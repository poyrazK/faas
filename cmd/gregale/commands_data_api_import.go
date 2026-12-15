package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dataimport"
	"github.com/onebox-faas/faas/pkg/pgtunnel"
)

// `gregale data-api import NAME TABLE FILE` (ADR-20261208120000). The owner
// path streams rows with COPY through the same tunnel `postgres connect`
// opens, with a migration binding, so RLS does not apply. --as SUBJECT sends
// rows through the Data API with a server key acting as that subject, so the
// table's policies decide each row.

const dataAPIImportUsage = "usage: gregale data-api import NAME [SCHEMA.]TABLE FILE [--format csv|json|ndjson] [--dry-run] [--upsert-on COL[,...]] [--resume] [--as SUBJECT [--server-key-env ENV]] [--migration-app APP] [--env SCOPE]"

var dataAPIImportIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

type dataAPIImportOptions struct {
	app, schema, table, file, scope string
	format                          dataimport.Format
	dryRun, resume                  bool
	upsertOn                        []string
	subject, serverKeyEnv           string
	migrationApp                    string
	waitTimeout                     time.Duration
}

type dataAPIImportReceipt struct {
	App      string `json:"app"`
	Table    string `json:"table"`
	File     string `json:"file"`
	Path     string `json:"path"`
	DryRun   bool   `json:"dry_run"`
	Resumed  int    `json:"resumed_after_line,omitempty"`
	Complete bool   `json:"complete"`
	// noResume: a JSON array is one value, so a failed import cannot
	// continue part way; the user converts it to NDJSON instead.
	noResume bool
	dataimport.CopyResult
}

func cmdDataAPIImport(args []string) int {
	opts, ok := parseDataAPIImport(args)
	if !ok {
		PrintUsage(os.Stderr, dataAPIImportUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	columns, err := dataAPIImportColumns(opts)
	if err != nil {
		return printErr("Could not read "+opts.file, err)
	}
	target := dataimport.Target{Schema: opts.schema, Table: opts.table, Columns: columns, UpsertOn: opts.upsertOn}
	progressKey := fmt.Sprintf("%s/%s/%s", opts.app, opts.scope, target.Name())
	receipt := dataAPIImportReceipt{App: opts.app, Table: target.Name(), File: opts.file, Path: "owner", DryRun: opts.dryRun, noResume: opts.format == dataimport.JSON}
	if opts.subject != "" {
		receipt.Path = "as " + opts.subject
	}
	skip, committedRows := 0, 0
	if opts.resume {
		progress, err := dataimport.LoadProgress(opts.file, progressKey, openDataAPIImportFile)
		if err != nil {
			return printErr("Cannot resume", err)
		}
		skip, receipt.Resumed, committedRows = progress.CommittedLine, progress.CommittedLine, progress.CommittedRows
	}
	prefixFile, err := openCustomerFile(opts.file)
	if err != nil {
		return printErr("Could not read "+opts.file, err)
	}
	prefix := dataimport.NewPrefixHasher(prefixFile)
	defer func() { _ = prefix.Close() }()
	committed := func(b dataimport.Batch) error {
		committedRows += len(b.Records)
		sum, err := prefix.Through(b.LastLine())
		if err != nil {
			return err
		}
		return dataimport.SaveProgress(dataimport.Progress{Target: progressKey, File: opts.file, PrefixSHA256: sum, CommittedLine: b.LastLine(), CommittedRows: committedRows})
	}
	// JSON records carry their position in the array, not a file line, so
	// there is no line prefix to record; --resume is refused for JSON.
	if opts.dryRun || opts.format == dataimport.JSON {
		committed = nil
	}
	file, err := openCustomerFile(opts.file)
	if err != nil {
		return printErr("Could not read "+opts.file, err)
	}
	defer func() { _ = file.Close() }()
	reader, err := dataimport.NewReader(file, opts.format, columns)
	if err != nil {
		return printErr("Could not read "+opts.file, err)
	}
	if opts.subject != "" {
		receipt.CopyResult, err = importDataAPIAsSubject(ctx, client, opts, target, reader, skip, committed)
	} else {
		receipt.CopyResult, err = importDataAPIAsOwner(ctx, client, opts, target, reader, skip, committed)
	}
	if err != nil {
		return printErr("Import failed", err)
	}
	receipt.Complete = len(receipt.Failures) == 0 && !receipt.Truncated
	if receipt.Complete && !opts.dryRun {
		_ = dataimport.ClearProgress(opts.file, progressKey)
	}
	return printDataAPIImport(receipt)
}

func parseDataAPIImport(args []string) (dataAPIImportOptions, bool) {
	fs := newFlagSet("data-api import", flag.ContinueOnError)
	format := fs.String("format", "", "csv, json (an array of objects) or ndjson; default from the file extension")
	dryRun := fs.Bool("dry-run", false, "load inside a transaction that rolls back and report every refused row")
	upsertOn := fs.String("upsert-on", "", "comma-separated unique columns to merge on; without it a duplicate fails the import")
	resume := fs.Bool("resume", false, "continue after the last line a previous import committed")
	subject := fs.String("as", "", "send rows through the Data API as this subject, so RLS decides each row")
	serverKeyEnv := fs.String("server-key-env", "GREGALE_DATA_API_SERVER_KEY", "environment variable holding a server key (with --as)")
	migrationApp := fs.String("migration-app", "", "app holding the migration binding, when it is not the Data API app")
	scope := fs.String("scope", api.DefaultEnvScope, "environment scope")
	waitTimeout := fs.Duration("wait-timeout", appExecInteractiveStartupWait, "maximum time to wait for the tunnel's task VM to start")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 3 {
		return dataAPIImportOptions{}, false
	}
	opts := dataAPIImportOptions{app: fs.Arg(0), schema: "api", table: fs.Arg(1), file: fs.Arg(2), scope: *scope, dryRun: *dryRun, resume: *resume,
		subject: *subject, serverKeyEnv: *serverKeyEnv, migrationApp: *migrationApp, waitTimeout: *waitTimeout}
	if schema, table, ok := strings.Cut(opts.table, "."); ok {
		opts.schema, opts.table = schema, table
	}
	if *upsertOn != "" {
		opts.upsertOn = strings.Split(*upsertOn, ",")
	}
	var err error
	if opts.format, err = dataimport.ParseFormat(*format, opts.file); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return opts, false
	}
	if opts.resume && opts.format == dataimport.JSON {
		_, _ = fmt.Fprintln(os.Stderr, "--resume needs CSV or NDJSON: a JSON array is one value, so an import of it cannot continue part way")
		return opts, false
	}
	valid := api.ValidAppSlug(opts.app) && api.ValidateScope(opts.scope) == nil && dataAPIImportIdentifier.MatchString(opts.schema) && dataAPIImportIdentifier.MatchString(opts.table) &&
		(!opts.dryRun || !opts.resume) && (opts.migrationApp == "" || (api.ValidAppSlug(opts.migrationApp) && opts.subject == ""))
	for _, c := range opts.upsertOn {
		valid = valid && dataAPIImportIdentifier.MatchString(c)
	}
	return opts, valid
}

// openDataAPIImportFile opens the import file through the customer-path guard.
func openDataAPIImportFile(path string) (io.ReadCloser, error) { return openCustomerFile(path) }

// dataAPIImportColumns reads the CSV header, or scans JSON and NDJSON rows
// for the keys they use.
func dataAPIImportColumns(opts dataAPIImportOptions) ([]string, error) {
	file, err := openCustomerFile(opts.file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if opts.format == dataimport.CSV {
		reader, err := dataimport.NewReader(file, opts.format, nil)
		if err != nil {
			return nil, err
		}
		return reader.Columns(), nil
	}
	columns, rows, err := dataimport.Scan(file, opts.format)
	if err == nil && rows == 0 {
		err = errors.New("the file has no rows")
	}
	return columns, err
}

func importDataAPIAsOwner(ctx context.Context, client *api.Client, opts dataAPIImportOptions, target dataimport.Target, reader dataimport.Reader, skip int, committed func(dataimport.Batch) error) (dataimport.CopyResult, error) {
	conn, closeTunnel, err := openDataAPIMigrationConn(ctx, client, opts)
	if err != nil {
		return dataimport.CopyResult{}, err
	}
	defer closeTunnel()
	tableColumns, err := dataimport.TableColumns(ctx, conn, target.Schema, target.Table)
	if err != nil {
		return dataimport.CopyResult{}, err
	}
	if err := dataimport.CheckTarget(target, tableColumns); err != nil {
		return dataimport.CopyResult{}, err
	}
	return dataimport.Copy(ctx, conn, reader, target, dataimport.CopyOptions{DryRun: opts.dryRun, BatchRows: api.DataAPIImportBatchRows, BatchBytes: api.DataAPIImportBatchBytes,
		MaxFailures: api.DataAPIImportMaxFailures, SkipThrough: skip, Committed: committed})
}

func importDataAPIAsSubject(ctx context.Context, client *api.Client, opts dataAPIImportOptions, target dataimport.Target, reader dataimport.Reader, skip int, committed func(dataimport.Batch) error) (dataimport.CopyResult, error) {
	key := os.Getenv(opts.serverKeyEnv)
	if !strings.HasPrefix(key, "gdsk_") {
		return dataimport.CopyResult{}, fmt.Errorf("--as needs a server key in %s (create one with gregale data-api server-key create %s)", opts.serverKeyEnv, opts.app)
	}
	app, err := client.GetApp(ctx, opts.app)
	if err != nil {
		return dataimport.CopyResult{}, err
	}
	baseURL := dataAPIAppURL(app)
	if baseURL == "" {
		return dataimport.CopyResult{}, fmt.Errorf("%s has no URL yet; deploy it first", opts.app)
	}
	rest := dataimport.RESTTarget{Target: target, BaseURL: baseURL, ServerKey: key, Subject: opts.subject}
	return dataimport.Post(ctx, reader, rest, dataimport.RESTOptions{DryRun: opts.dryRun, BatchRows: api.DataAPIMaxRows, BatchBytes: api.DataAPIImportRESTBatchBytes,
		MaxFailures: api.DataAPIImportMaxFailures, SkipThrough: skip, Committed: committed})
}

// openDataAPIMigrationConn connects to the API's database with the
// migration binding over a migration tunnel (ADR-20261201151132 amendment
// 1): a schema task whose VM holds the credential and authenticates for us,
// so the credential never reaches this machine. Only release and schema
// tasks receive migration credentials (ADR-1448), so reading the binding
// from an ordinary task VM cannot work.
func openDataAPIMigrationConn(ctx context.Context, client *api.Client, opts dataAPIImportOptions) (*pgx.Conn, func(), error) {
	slug := opts.migrationApp
	if slug == "" {
		slug = opts.app
	}
	bindings, err := client.ListAppPostgresBindings(ctx, slug)
	if err != nil {
		return nil, nil, err
	}
	key := ""
	for _, b := range bindings.Items {
		if b.Access == "migration" && b.Scope == opts.scope && b.State == "ready" && (key == "" || b.EnvironmentKey == dataAPIMigrationEnv) {
			key = b.EnvironmentKey
		}
	}
	if key == "" {
		return nil, nil, fmt.Errorf("%s has no ready migration binding in scope %s; pass --migration-app with the app that runs your migrations, or import under RLS with --as", slug, opts.scope)
	}
	PrintProgress(osStderr, "Opening a migration tunnel with %s's %s binding", slug, key)
	request := api.CreateAppTaskRequest{Command: api.AppTaskPgTunnelCommandFor(key), Interactive: true, TimeoutSeconds: api.PostgresMigrationTunnelMaxTimeoutSeconds}
	session, closeSession, err := openAppTaskStreamSessionRequest(ctx, client, slug, request, opts.waitTimeout)
	if err != nil {
		return nil, nil, migrationTunnelError(err)
	}
	tunnelCtx, cancel := context.WithCancel(ctx)
	stopSession := context.AfterFunc(tunnelCtx, closeSession)
	tunnel := pgtunnel.NewClient(tunnelCtx, session, session.stdout)
	stopTunnel := func() {
		cancel()
		stopSession()
		_ = session.CloseStdin()
		closeSession()
		_ = tunnel.Close()
	}
	// The tunnel authenticates upstream; this side's user, database and
	// password are ignored, and TLS runs from the task VM to the database.
	cfg, err := pgx.ParseConfig("postgres://gregale@pgtunnel/postgres?sslmode=disable")
	if err != nil {
		stopTunnel()
		return nil, nil, err
	}
	cfg.DialFunc = tunnel.Dial
	cfg.LookupFunc = func(context.Context, string) ([]string, error) { return []string{"127.0.0.1"}, nil }
	cfg.RuntimeParams["application_name"] = "gregale-data-api-import"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		stopTunnel()
		return nil, nil, fmt.Errorf("connect through the migration tunnel: %w", err)
	}
	return conn, func() {
		_ = conn.Close(context.WithoutCancel(ctx))
		stopTunnel()
	}, nil
}

// migrationTunnelError explains a refused tunnel: a control plane without
// migration tunnels for the account refuses the built-in as an invalid task.
func migrationTunnelError(err error) error {
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusBadRequest {
		return fmt.Errorf("migration tunnels are not available to this account yet (%w); import under RLS with --as instead, or ask support to enable postgres_migration_tunnels", err)
	}
	return fmt.Errorf("start the migration tunnel: %w", err)
}

func printDataAPIImport(r dataAPIImportReceipt) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(r)); code != 0 {
			return code
		}
		if r.Complete {
			return 0
		}
		return 1
	}
	verb := "Imported"
	if r.DryRun {
		verb = "Dry run: would import"
	}
	if r.Resumed > 0 {
		_, _ = fmt.Fprintf(osStderr, "Resumed after line %d.\n", r.Resumed)
	}
	writeFailures(osStdout, r.Failures)
	switch {
	case r.Complete:
		PrintOK(osStdout, "%s %d rows into %s (%s, %d batches)", verb, r.Rows, r.Table, r.Path, r.Batches)
		return 0
	case r.DryRun:
		more := ""
		if r.Truncated {
			more = fmt.Sprintf(" (stopped after %d; there may be more)", len(r.Failures))
		}
		_, _ = fmt.Fprintf(osStdout, "%s %d rows into %s; %d rows refused%s. Nothing was committed.\n", verb, r.Rows, r.Table, len(r.Failures), more)
		return 1
	default:
		f := r.Failures[0]
		if r.noResume {
			_, _ = fmt.Fprintf(osStdout, "Stopped at item %d of the JSON array. %d rows before it are committed; a JSON array cannot be resumed, so convert the rest to NDJSON (one object per line) and import that, or use --upsert-on to rerun the whole file.\n", f.Line, r.Rows)
			return 1
		}
		_, _ = fmt.Fprintf(osStdout, "Stopped at line %d. %d rows before it are committed; fix the file and run the same command with --resume to continue (--dry-run lists every refused row).\n", f.Line, r.Rows)
		return 1
	}
}

func writeFailures(w io.Writer, failures []dataimport.Failure) {
	for _, f := range failures {
		where := fmt.Sprintf("line %d", f.Line)
		if f.LastLine != 0 && f.LastLine != f.Line {
			where = fmt.Sprintf("lines %d–%d", f.Line, f.LastLine)
		}
		code := ""
		if f.Code != "" {
			code = " [" + f.Code + "]"
		}
		_, _ = fmt.Fprintf(w, "%s%s: %s\n", where, code, f.Message)
	}
}
