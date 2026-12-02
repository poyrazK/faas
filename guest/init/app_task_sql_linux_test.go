//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
)

func TestReadAppTaskSQLScript(t *testing.T) {
	script := []byte("CREATE TABLE a (id int);\nCREATE TABLE b (id int);\n")
	args, ok := api.ParseAppTaskSQLCommand(api.AppTaskSQLCommandFor("DATABASE_MIGRATION_URL", script))
	if !ok {
		t.Fatal("admitted command did not parse")
	}
	stdin := func(chunks ...[]byte) []apptaskproto.InputEvent {
		events := make([]apptaskproto.InputEvent, 0, len(chunks)+1)
		for _, chunk := range chunks {
			events = append(events, apptaskproto.InputEvent{Kind: apptaskproto.InputStdin, Data: chunk})
		}
		return append(events, apptaskproto.InputEvent{Kind: apptaskproto.InputStdinClose})
	}
	tests := []struct {
		name    string
		events  []apptaskproto.InputEvent
		failure string
	}{
		{"whole script in chunks", stdin(script[:10], script[10:]), ""},
		{"resize events are ignored", append([]apptaskproto.InputEvent{{Kind: apptaskproto.InputResize, Rows: 1, Cols: 1}}, stdin(script)...), ""},
		{"short script", stdin(script[:10]), "schema_script_incomplete"},
		{"long script", stdin(script, []byte("DROP TABLE a;")), "schema_script_too_large"},
		{"same size, other text", stdin(bytes.ToUpper(script)), "schema_script_mismatch"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := make(chan apptaskproto.InputEvent, len(tc.events))
			for _, event := range tc.events {
				input <- event
			}
			got, failure, err := readAppTaskSQLScript(context.Background(), input, args)
			if err != nil {
				t.Fatal(err)
			}
			if tc.failure == "" {
				if failure != nil || !bytes.Equal(got, script) {
					t.Fatalf("script = %q, failure = %+v", got, failure)
				}
				return
			}
			if failure == nil || failure.FailureCode != tc.failure || got != nil {
				t.Fatalf("failure = %+v, want %s", failure, tc.failure)
			}
		})
	}
}

func TestReadAppTaskSQLScriptStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	args, _ := api.ParseAppTaskSQLCommand(api.AppTaskSQLCommandFor("DATABASE_URL", []byte("SELECT 1")))
	if _, _, err := readAppTaskSQLScript(ctx, make(chan apptaskproto.InputEvent), args); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestAppTaskSQLFailureReportsPostgresErrorWithoutConnectionDetails(t *testing.T) {
	var stderr bytes.Buffer
	pgErr := &pgconn.PgError{Severity: "ERROR", Code: "42P07", Message: `relation "a" already exists`, Hint: "drop it first", Position: 14}
	result, err := appTaskSQLFailure(context.Background(), pgErr, 1, &stderr)
	if err != nil || result.Status != apptaskproto.StatusFailed || result.FailureCode != "sql_error" || result.ExitCode == nil || *result.ExitCode != 1 {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	for _, want := range []string{"ERROR 42P07: relation \"a\" already exists", "HINT: drop it first", "POSITION: character 14"} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr %q lacks %q", stderr.String(), want)
		}
	}

	stderr.Reset()
	result, err = appTaskSQLFailure(context.Background(), errors.New("write tcp 10.0.0.2:5432: broken pipe"), 2, &stderr)
	if err != nil || result.FailureCode != "database_connection_lost" || strings.Contains(stderr.String()+result.FailureMessage, "10.0.0.2") {
		t.Fatalf("result = %+v, stderr = %q, err = %v", result, stderr.String(), err)
	}
}
