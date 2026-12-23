package api

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestPostgresTaskSQLCommandShape(t *testing.T) {
	script := []byte("SELECT id FROM notes;\n")
	valid := PostgresTaskSQLCommandFor("DATABASE_URL", PostgresTaskSQLRead, script, 500, 30)
	args, ok := ParsePostgresTaskSQLCommand(valid)
	if !ok || args.EnvKey != "DATABASE_URL" || args.Mode != PostgresTaskSQLRead || args.Bytes != len(script) ||
		args.MaxRows != 500 || args.TimeoutSeconds != 30 {
		t.Fatalf("ParsePostgresTaskSQLCommand(%q) = %+v, %v", valid, args, ok)
	}
	with := func(i int, value string) []string {
		command := append([]string(nil), valid...)
		command[i] = value
		return command
	}
	for name, command := range map[string][]string{
		"bad env key":      with(1, "lower-case"),
		"unknown mode":     with(2, "admin"),
		"upper-case hex":   with(3, strings.ToUpper(valid[3])),
		"short digest":     with(3, valid[3][:62]),
		"zero bytes":       with(4, "0"),
		"leading zero":     with(4, "0"+valid[4]),
		"script too large": with(4, strconv.Itoa(PostgresSchemaRunMaxBytes+1)),
		"zero rows":        with(5, "0"),
		"too many rows":    with(5, strconv.Itoa(PostgresDatabaseTaskMaxRows+1)),
		"zero timeout":     with(6, "0"),
		"timeout too long": with(6, strconv.Itoa(PostgresSchemaRunMaxTimeoutSeconds+1)),
		"signed timeout":   with(6, "+30"),
		"extra argument":   append(append([]string(nil), valid...), "x"),
		"missing argument": valid[:6],
		"schema built-in":  with(0, AppTaskSQLCommand),
		"another built-in": with(0, AppTaskCopyOutCommand),
	} {
		if _, ok := ParsePostgresTaskSQLCommand(command); ok {
			t.Fatalf("%s: %q parsed", name, command)
		}
	}
	write := PostgresTaskSQLCommandFor("DATABASE_URL", PostgresTaskSQLWrite, script, PostgresDatabaseTaskMaxRows, PostgresSchemaRunMaxTimeoutSeconds)
	if args, ok := ParsePostgresTaskSQLCommand(write); !ok || args.Mode != PostgresTaskSQLWrite {
		t.Fatalf("write argv at the caps: %+v, %v", args, ok)
	}
	if !ValidPostgresTaskSQLCommand(valid, false, true, false) {
		t.Fatal("interactive, non-tty, non-shell request refused")
	}
	for name, shape := range map[string][3]bool{"shell": {true, true, false}, "not interactive": {false, false, false}, "tty": {false, true, true}} {
		if ValidPostgresTaskSQLCommand(valid, shape[0], shape[1], shape[2]) {
			t.Fatalf("%s accepted", name)
		}
	}
}

// TestCreateAppTaskRequestRefusesDatabaseTaskSQL: the database task built-in
// never runs as an app task, in any shape (ADR-20261204214006).
func TestCreateAppTaskRequestRefusesDatabaseTaskSQL(t *testing.T) {
	command := PostgresTaskSQLCommandFor("DATABASE_URL", PostgresTaskSQLWrite, []byte("CREATE TABLE t (id int);"), 500, 600)
	for name, request := range map[string]CreateAppTaskRequest{
		"interactive":     {Command: command, Interactive: true},
		"not interactive": {Command: command},
	} {
		if _, problem := request.Resolve(); problem == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestCreatePostgresDatabaseTaskRequestResolve(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	read, problem := CreatePostgresDatabaseTaskRequest{Mode: PostgresTaskSQLRead, ScriptSHA256: sum, ScriptBytes: 10}.Resolve()
	if problem != nil || read.MaxRows != PostgresDatabaseTaskDefaultRows || read.TimeoutSeconds != PostgresDatabaseTaskReadTimeoutSeconds {
		t.Fatalf("read defaults = %+v, %v", read, problem)
	}
	write, problem := CreatePostgresDatabaseTaskRequest{Mode: PostgresTaskSQLWrite, ScriptSHA256: sum, ScriptBytes: 10}.Resolve()
	if problem != nil || write.TimeoutSeconds != PostgresSchemaRunDefaultTimeoutSeconds {
		t.Fatalf("write defaults = %+v, %v", write, problem)
	}
	for name, request := range map[string]CreatePostgresDatabaseTaskRequest{
		"no mode":          {ScriptSHA256: sum, ScriptBytes: 10},
		"upper-case hex":   {Mode: PostgresTaskSQLRead, ScriptSHA256: strings.ToUpper(sum), ScriptBytes: 10},
		"short digest":     {Mode: PostgresTaskSQLRead, ScriptSHA256: sum[:62], ScriptBytes: 10},
		"empty script":     {Mode: PostgresTaskSQLRead, ScriptSHA256: sum},
		"script too large": {Mode: PostgresTaskSQLRead, ScriptSHA256: sum, ScriptBytes: PostgresSchemaRunMaxBytes + 1},
		"too many rows":    {Mode: PostgresTaskSQLRead, ScriptSHA256: sum, ScriptBytes: 10, MaxRows: PostgresDatabaseTaskMaxRows + 1},
		"negative rows":    {Mode: PostgresTaskSQLRead, ScriptSHA256: sum, ScriptBytes: 10, MaxRows: -1},
		"timeout too long": {Mode: PostgresTaskSQLWrite, ScriptSHA256: sum, ScriptBytes: 10, TimeoutSeconds: PostgresSchemaRunMaxTimeoutSeconds + 1},
	} {
		if _, problem := request.Resolve(); problem == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	_, problem = CreatePostgresDatabaseTaskRequest{Mode: PostgresTaskSQLRead, ScriptSHA256: sum, ScriptBytes: 10, MaxRows: PostgresDatabaseTaskMaxRows + 1}.Resolve()
	if !strings.Contains(problem.Detail, strconv.Itoa(PostgresDatabaseTaskMaxRows)) || !strings.Contains(problem.Detail, PostgresDatabaseTaskDocsURL) {
		t.Fatalf("limit problem must name the limit, the value and the docs: %q", problem.Detail)
	}
}

// adr: 20261204214006 — the database task layer's placeholder manifest is
// one guest-init accepts, and it brings no environment of its own.
func TestPostgresDatabaseTaskManifest(t *testing.T) {
	data, err := json.Marshal(PostgresDatabaseTaskManifest())
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadManifest(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if len(got.Env) != 0 || len(got.Entrypoint) != 1 || got.Entrypoint[0] != "/bin/postgres-database-task-placeholder" {
		t.Fatalf("manifest = %+v", got)
	}
}
