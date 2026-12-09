//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
)

const (
	appTaskSQLConnectTimeout = 10 * time.Second
	appTaskSQLCloseTimeout   = 2 * time.Second
)

// runAppTaskSQL runs a schema run's script (ADR-20261201151132). The script
// arrives on stdin and must match the size and SHA-256 that apid admitted;
// the credential comes from the one environment variable the task names,
// which schedd delivered alone. The DSN is never printed: a connection
// failure reports only that it failed.
func runAppTaskSQL(ctx context.Context, session *apptaskproto.InteractiveSession, runtime appTaskRuntime) (apptaskproto.Result, error) {
	req := session.Request
	args, ok := api.ParseAppTaskSQLCommand(req.Command)
	if !ok || req.CommandShell || req.TTY {
		return appTaskInfraFailure("builtin_invalid", "the SQL built-in was called with invalid arguments", 2), nil
	}
	script, failure, err := readAppTaskSQLScript(ctx, session.Input, args)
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
		return appTaskInfraFailure("schema_credential_missing", "the migration credential is not set in this deployment scope", 1), nil
	}
	config, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return appTaskInfraFailure("schema_credential_invalid", "the migration credential could not be parsed", 1), nil //nolint:nilerr // parse errors can echo the DSN; report a terminal result instead
	}
	if config.ConnectTimeout <= 0 || config.ConnectTimeout > appTaskSQLConnectTimeout {
		config.ConnectTimeout = appTaskSQLConnectTimeout
	}
	stderr := session.Stderr
	config.OnNotice = func(_ *pgconn.PgConn, notice *pgconn.Notice) {
		_, _ = fmt.Fprintf(stderr, "%s: %s\n", notice.Severity, notice.Message)
	}
	conn, err := pgconn.ConnectConfig(ctx, config)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return apptaskproto.Result{}, ctxErr
		}
		return appTaskInfraFailure("database_unavailable", "the database connection failed; check the binding with `gregale bindings verify --postgres`", 1), nil
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), appTaskSQLCloseTimeout)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	return execAppTaskSQL(ctx, conn.Exec(ctx, string(script)), session.Stdout, stderr)
}

// readAppTaskSQLScript reads a schema run's script (see readTaskSQLScript).
func readAppTaskSQLScript(ctx context.Context, input <-chan apptaskproto.InputEvent, args api.AppTaskSQLCommandArgs) ([]byte, *apptaskproto.Result, error) {
	return readTaskSQLScript(ctx, input, args.Bytes, args.SHA256, "schema")
}

// readTaskSQLScript reads stdin until the client closes it and checks the
// script against the admitted size and digest. It reads at most one byte past
// the admitted size. Failure codes start with prefix: schema for a schema
// run, sql for a database task.
func readTaskSQLScript(ctx context.Context, input <-chan apptaskproto.InputEvent, size int, digest [sha256.Size]byte, prefix string) ([]byte, *apptaskproto.Result, error) {
	fail := func(code, message string) ([]byte, *apptaskproto.Result, error) {
		result := appTaskInfraFailure(prefix+code, message, 2)
		return nil, &result, nil
	}
	var script bytes.Buffer
	for {
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case event, open := <-input:
			if !open || event.Kind == apptaskproto.InputStdinClose {
				if script.Len() != size {
					return fail("_script_incomplete", "the script ended before its admitted size")
				}
				if sha256.Sum256(script.Bytes()) != digest {
					return fail("_script_mismatch", "the script does not match its admitted SHA-256")
				}
				return script.Bytes(), nil, nil
			}
			if event.Kind != apptaskproto.InputStdin {
				continue
			}
			if script.Len()+len(event.Data) > size {
				return fail("_script_too_large", "the script is longer than its admitted size")
			}
			script.Write(event.Data)
		}
	}
}

// drainAppTaskInput discards input after the built-in stopped reading, so the
// session's reader never blocks on a full channel.
func drainAppTaskInput(input <-chan apptaskproto.InputEvent) {
	for range input {
	}
}

// execAppTaskSQL streams each statement's command tag to stdout, discarding
// rows, and reports the first error. A script sent as one simple-protocol
// query runs in one implicit transaction unless it manages its own, so an
// error rolls back the statements before it.
func execAppTaskSQL(ctx context.Context, results *pgconn.MultiResultReader, stdout, stderr io.Writer) (apptaskproto.Result, error) {
	statements := 0
	for results.NextResult() {
		reader := results.ResultReader()
		for reader.NextRow() {
			// Rows are discarded; the command tag reports their count.
		}
		tag, err := reader.Close()
		if err != nil {
			break // Close below reports the same error.
		}
		statements++
		_, _ = fmt.Fprintln(stdout, tag.String())
	}
	if err := results.Close(); err != nil {
		return appTaskSQLFailure(ctx, err, statements, stderr)
	}
	exit := 0
	return apptaskproto.Result{Status: apptaskproto.StatusSucceeded, ExitCode: &exit}, nil
}

func appTaskSQLFailure(ctx context.Context, err error, statements int, stderr io.Writer) (apptaskproto.Result, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return apptaskproto.Result{}, ctxErr
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		_, _ = fmt.Fprintf(stderr, "the database connection was lost after %d statement(s); the script may or may not have committed\n", statements)
		return appTaskInfraFailure("database_connection_lost", "the database connection was lost while the script ran", 1), nil
	}
	writeAppTaskSQLError(stderr, pgErr)
	exit := 1
	return apptaskproto.Result{
		Status: apptaskproto.StatusFailed, ExitCode: &exit,
		FailureCode: "sql_error", FailureMessage: "the script failed with " + pgErr.Code,
	}, nil
}

func writeAppTaskSQLError(w io.Writer, pgErr *pgconn.PgError) {
	_, _ = fmt.Fprintf(w, "%s %s: %s\n", pgErr.Severity, pgErr.Code, pgErr.Message)
	if pgErr.Detail != "" {
		_, _ = fmt.Fprintf(w, "DETAIL: %s\n", pgErr.Detail)
	}
	if pgErr.Hint != "" {
		_, _ = fmt.Fprintf(w, "HINT: %s\n", pgErr.Hint)
	}
	if pgErr.Position > 0 {
		_, _ = fmt.Fprintf(w, "POSITION: character %d of the script\n", pgErr.Position)
	}
}
