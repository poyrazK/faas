//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
)

// postgresTaskSQLGrace is how long past the statement timeout the client
// waits before it cancels: the server's statement_timeout fires first and
// reports a proper SQL error.
const postgresTaskSQLGrace = 5 * time.Second

// pgSQLStateQueryCanceled is SQLSTATE 57014: a statement_timeout or a cancel
// request stopped the statement.
const pgSQLStateQueryCanceled = "57014"

// runPostgresTaskSQL runs a database task's SQL (ADR-20261204214006). The
// script arrives on stdin and must match the size and SHA-256 that apid
// admitted; the credential comes from the one environment variable the task
// names, which schedd delivered alone. Results print as JSON lines
// (api.PostgresTaskSQLResult). The DSN is never printed: a connection failure
// reports only that it failed.
func runPostgresTaskSQL(ctx context.Context, session *apptaskproto.InteractiveSession, runtime appTaskRuntime) (apptaskproto.Result, error) {
	req := session.Request
	args, ok := api.ParsePostgresTaskSQLCommand(req.Command)
	if !ok || req.CommandShell || req.TTY {
		return appTaskInfraFailure("builtin_invalid", "the SQL built-in was called with invalid arguments", 2), nil
	}
	script, failure, err := readTaskSQLScript(ctx, session.Input, args.Bytes, args.SHA256, "sql")
	if err != nil || failure != nil {
		go drainAppTaskInput(session.Input)
		if failure != nil {
			return *failure, nil
		}
		return apptaskproto.Result{}, err
	}
	env := BuildEnvWithSecrets(os.Environ(), runtime.manifest, runtime.secrets, runtime.apiEnv)
	dsn := appTaskEnvValue(env, args.EnvKey)
	if dsn == "" {
		return appTaskInfraFailure("sql_credential_missing", "the database credential is not set in this task", 1), nil
	}
	config, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return appTaskInfraFailure("sql_credential_invalid", "the database credential could not be parsed", 1), nil //nolint:nilerr // parse errors can echo the DSN; report a terminal result instead
	}
	if config.ConnectTimeout <= 0 || config.ConnectTimeout > appTaskSQLConnectTimeout {
		config.ConnectTimeout = appTaskSQLConnectTimeout
	}
	config.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: conn, DeadlineDelay: postgresTaskSQLGrace}
	}
	stderr := session.Stderr
	notices := newTaskSQLNotices(stderr, api.PostgresDatabaseTaskMaxNoticeBytes)
	config.OnNotice = func(_ *pgconn.PgConn, notice *pgconn.Notice) {
		notices.notice(notice.Severity, notice.Message)
	}
	timeout := time.Duration(args.TimeoutSeconds) * time.Second
	deadline := time.Now().Add(timeout + postgresTaskSQLGrace)
	connectCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	conn, err := pgconn.ConnectConfig(connectCtx, config)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return apptaskproto.Result{}, ctxErr
		}
		return appTaskInfraFailure("database_unavailable", "the database connection failed", 1), nil
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), appTaskSQLCloseTimeout)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	run := postgresTaskSQLRun{deadline: deadline, conn: conn, timeout: timeout, stderr: stderr,
		out: newTaskSQLOutput(session.Stdout, args.MaxRows, api.PostgresDatabaseTaskMaxOutputBytes)}
	if args.Mode == api.PostgresTaskSQLRead {
		return run.read(ctx, string(script))
	}
	return run.write(ctx, string(script))
}

// postgresTaskSQLRun is one database task's connection and output. Its
// methods take the session's context and run the SQL under the client-side
// deadline: the statement timeout plus a grace for the server to report it.
type postgresTaskSQLRun struct {
	deadline time.Time
	conn     *pgconn.PgConn
	timeout  time.Duration
	out      *taskSQLOutput
	stderr   io.Writer
}

// read runs exactly one statement in a READ ONLY transaction that is always
// rolled back. The extended protocol refuses a second statement, so the query
// cannot end the transaction and keep going; that, the rollback and the READ
// ONLY mode are what keep it from writing. Once a cap cuts the result, read
// asks the server to cancel the statement and prints what it kept, without the
// command tag the server never sent.
func (r postgresTaskSQLRun) read(ctx context.Context, query string) (apptaskproto.Result, error) {
	runCtx, cancel := context.WithDeadline(ctx, r.deadline)
	defer cancel()
	begin := "BEGIN READ ONLY; SET LOCAL statement_timeout = " + strconv.FormatInt(r.timeout.Milliseconds(), 10)
	if _, err := r.conn.Exec(runCtx, begin).ReadAll(); err != nil {
		return r.failure(ctx, runCtx, err, 0, false)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), appTaskSQLCloseTimeout)
		defer cancel()
		_, _ = r.conn.Exec(rollbackCtx, "ROLLBACK").ReadAll()
	}()
	reader := r.conn.ExecParams(runCtx, query, nil, nil, nil, nil)
	r.out.begin(reader.FieldDescriptions())
	stopped := false
	for reader.NextRow() {
		r.out.row(reader.Values())
		if !stopped && r.out.truncated() {
			stopped = true
			r.stopRead(runCtx)
		}
	}
	tag, err := reader.Close()
	var pgErr *pgconn.PgError
	if stopped && errors.As(err, &pgErr) && pgErr.Code == pgSQLStateQueryCanceled {
		r.out.end("")
		return postgresTaskSQLSucceeded(), nil
	}
	if err != nil {
		return r.failure(ctx, runCtx, err, 0, false)
	}
	r.out.end(tag.String())
	return postgresTaskSQLSucceeded(), nil
}

// stopRead sends the server a cancel request for the running read: every
// further row would be dropped, and a large result would otherwise stream
// until the statement timeout. Rows keep draining until the cancel lands. If
// the cancel fails, or the statement ends first, the read runs to its end.
func (r postgresTaskSQLRun) stopRead(ctx context.Context) {
	cancelCtx, cancel := context.WithTimeout(ctx, appTaskSQLCloseTimeout)
	defer cancel()
	_ = r.conn.CancelRequest(cancelCtx)
}

// write sends the script as one simple-protocol query, as a schema run does:
// several statements run in one implicit transaction unless the script
// manages its own, and a lone statement that refuses a transaction block
// (CREATE INDEX CONCURRENTLY, VACUUM) runs on its own. A result cut by a cap
// still drains to its end: cancelling it would stop the rest of the script.
func (r postgresTaskSQLRun) write(ctx context.Context, script string) (apptaskproto.Result, error) {
	runCtx, cancel := context.WithDeadline(ctx, r.deadline)
	defer cancel()
	if _, err := r.conn.Exec(runCtx, "SET statement_timeout = "+strconv.FormatInt(r.timeout.Milliseconds(), 10)).ReadAll(); err != nil {
		return r.failure(ctx, runCtx, err, 0, false)
	}
	results := r.conn.Exec(runCtx, script)
	statements := 0
	for results.NextResult() {
		reader := results.ResultReader()
		r.out.begin(reader.FieldDescriptions())
		for reader.NextRow() {
			r.out.row(reader.Values())
		}
		tag, err := reader.Close()
		if err != nil {
			break // Close below reports the same error.
		}
		statements++
		r.out.end(tag.String())
	}
	if err := results.Close(); err != nil {
		return r.failure(ctx, runCtx, err, statements, true)
	}
	return postgresTaskSQLSucceeded(), nil
}

// failure reports a cancelled statement (the server's statement_timeout, or
// the client deadline with no answer from the server) as a timeout, any other
// SQL error with its SQLSTATE, and a lost connection as such. Only write mode
// can have committed part of a script before losing the connection or its
// answer.
func (r postgresTaskSQLRun) failure(ctx, runCtx context.Context, err error, statements int, write bool) (apptaskproto.Result, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return apptaskproto.Result{}, ctxErr
	}
	var pgErr *pgconn.PgError
	isPg := errors.As(err, &pgErr)
	switch {
	case isPg && pgErr.Code == pgSQLStateQueryCanceled:
		writeAppTaskSQLError(r.stderr, pgErr)
		return appTaskInfraFailure("sql_timeout", "the SQL ran past its timeout", 1), nil
	case !isPg && runCtx.Err() != nil:
		uncommitted := ""
		if write {
			uncommitted = fmt.Sprintf("; after %d statement(s) the script may or may not have committed", statements)
		}
		_, _ = fmt.Fprintf(r.stderr, "the SQL ran past its %s timeout and was cancelled%s\n", r.timeout, uncommitted)
		return appTaskInfraFailure("sql_timeout", "the SQL ran past its timeout", 1), nil
	case isPg || write:
		return appTaskSQLFailure(ctx, err, statements, r.stderr)
	default:
		_, _ = fmt.Fprintln(r.stderr, "the database connection was lost; a read-only query writes nothing")
		return appTaskInfraFailure("database_connection_lost", "the database connection was lost while the query ran", 1), nil
	}
}

func postgresTaskSQLSucceeded() apptaskproto.Result {
	exit := 0
	return apptaskproto.Result{Status: apptaskproto.StatusSucceeded, ExitCode: &exit}
}
