//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
)

func TestReadTaskSQLScriptUsesTheCallersCodePrefix(t *testing.T) {
	script := []byte("SELECT 1;")
	input := make(chan apptaskproto.InputEvent, 2)
	input <- apptaskproto.InputEvent{Kind: apptaskproto.InputStdin, Data: script[:4]}
	input <- apptaskproto.InputEvent{Kind: apptaskproto.InputStdinClose}
	_, failure, err := readTaskSQLScript(context.Background(), input, len(script), sha256.Sum256(script), "sql")
	if err != nil || failure == nil || failure.FailureCode != "sql_script_incomplete" {
		t.Fatalf("failure = %+v, err = %v; want sql_script_incomplete", failure, err)
	}
}

func TestPostgresTaskSQLFailures(t *testing.T) {
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	lost := errors.New("read tcp 10.0.0.2:41000->10.1.2.3:5432: connection reset; password=secret")
	pgErr := &pgconn.PgError{Severity: "ERROR", Code: "25006", Message: "cannot execute INSERT in a read-only transaction"}
	timedOut := &pgconn.PgError{Severity: "ERROR", Code: "57014", Message: "canceling statement due to statement timeout"}
	for name, tc := range map[string]struct {
		runCtx context.Context
		err    error
		write  bool
		code   string
		stderr string
	}{
		"read-only refusal":    {context.Background(), pgErr, false, "sql_error", "25006"},
		"server read timeout":  {context.Background(), timedOut, false, "sql_timeout", "57014"},
		"server write timeout": {context.Background(), timedOut, true, "sql_timeout", "statement timeout"},
		"read timeout":         {expired, lost, false, "sql_timeout", "timeout"},
		"write timeout":        {expired, lost, true, "sql_timeout", "may or may not have committed"},
		"read lost":            {context.Background(), lost, false, "database_connection_lost", "writes nothing"},
		"write lost":           {context.Background(), lost, true, "database_connection_lost", "may or may not have committed"},
	} {
		var stderr bytes.Buffer
		run := postgresTaskSQLRun{timeout: 30 * time.Second, stderr: &stderr}
		result, err := run.failure(context.Background(), tc.runCtx, tc.err, 2, tc.write)
		if err != nil || result.FailureCode != tc.code || !strings.Contains(stderr.String(), tc.stderr) {
			t.Fatalf("%s: result = %+v, err = %v, stderr = %q; want %s mentioning %q", name, result, err, stderr.String(), tc.code, tc.stderr)
		}
		if strings.Contains(stderr.String(), "secret") || strings.Contains(result.FailureMessage, "secret") {
			t.Fatalf("%s: connection details leaked: %q / %q", name, stderr.String(), result.FailureMessage)
		}
	}
	var discard io.Writer = io.Discard
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	run := postgresTaskSQLRun{stderr: discard}
	if _, err := run.failure(cancelled, cancelled, lost, 0, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled session: err = %v, want context.Canceled", err)
	}
}
