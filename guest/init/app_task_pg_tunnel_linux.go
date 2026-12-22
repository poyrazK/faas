//go:build linux

package main

import (
	"context"
	"io"
	"os"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
	"github.com/onebox-faas/faas/pkg/pgtunnel"
)

// runAppTaskPgTunnel serves a migration tunnel (ADR-20261201151132
// amendment 1): every apptaskmux stream on the session becomes a PostgreSQL
// connection that guest-init authenticates with the credential in the one
// environment variable the task names, which schedd delivered alone. The
// client never receives the DSN or the password, and a failed upstream
// connection is reported to the client without the driver's error.
func runAppTaskPgTunnel(ctx context.Context, session *apptaskproto.InteractiveSession, runtime appTaskRuntime) (apptaskproto.Result, error) {
	req := session.Request
	envKey, ok := api.ParseAppTaskPgTunnelCommand(req.Command)
	if !ok || req.CommandShell || req.TTY {
		go drainAppTaskInput(session.Input)
		return appTaskInfraFailure("builtin_invalid", "the tunnel built-in was called with invalid arguments", 2), nil
	}
	env := BuildEnvWithSecrets(os.Environ(), runtime.manifest, runtime.secrets, runtime.apiEnv)
	dsn := appTaskEnvValue(env, envKey)
	if dsn == "" {
		go drainAppTaskInput(session.Input)
		return appTaskInfraFailure("schema_credential_missing", "the migration credential is not set in this deployment scope", 1), nil
	}
	base, err := pgconn.ParseConfig(dsn)
	if err != nil {
		go drainAppTaskInput(session.Input)
		return appTaskInfraFailure("schema_credential_invalid", "the migration credential could not be parsed", 1), nil //nolint:nilerr // parse errors can echo the DSN; report a terminal result instead
	}
	if base.ConnectTimeout <= 0 || base.ConnectTimeout > appTaskSQLConnectTimeout {
		base.ConnectTimeout = appTaskSQLConnectTimeout
	}
	connect := func(ctx context.Context, applicationName string) (*pgconn.PgConn, error) {
		cfg := base.Copy()
		if applicationName != "" {
			cfg.RuntimeParams["application_name"] = applicationName
		}
		return pgconn.ConnectConfig(ctx, cfg)
	}
	frames, frameWriter := io.Pipe()
	go func() {
		defer func() { _ = frameWriter.Close() }()
		for event := range session.Input {
			switch event.Kind {
			case apptaskproto.InputStdin:
				if _, err := frameWriter.Write(event.Data); err != nil {
					go drainAppTaskInput(session.Input)
					return
				}
			case apptaskproto.InputStdinClose:
				go drainAppTaskInput(session.Input)
				return
			}
		}
	}()
	err = pgtunnel.Serve(ctx, frames, session.Stdout, connect)
	_ = frames.Close()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return apptaskproto.Result{}, ctxErr
	}
	if err != nil {
		return appTaskInfraFailure("tunnel_failed", "the tunnel's stream was malformed", 1), nil //nolint:nilerr // relay errors are terminal protocol results
	}
	exit := 0
	return apptaskproto.Result{Status: apptaskproto.StatusSucceeded, ExitCode: &exit}, nil
}
