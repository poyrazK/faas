package api

import (
	"strconv"
	"strings"
	"testing"
)

func TestAppTaskSQLCommandShape(t *testing.T) {
	script := []byte("CREATE TABLE t (id int);\n")
	valid := AppTaskSQLCommandFor("DATABASE_MIGRATION_URL", script)
	args, ok := ParseAppTaskSQLCommand(valid)
	if !ok || args.EnvKey != "DATABASE_MIGRATION_URL" || args.Bytes != len(script) {
		t.Fatalf("ParseAppTaskSQLCommand(%q) = %+v, %v", valid, args, ok)
	}
	with := func(i int, value string) []string {
		command := append([]string(nil), valid...)
		command[i] = value
		return command
	}
	for name, command := range map[string][]string{
		"bad env key":      with(1, "lower-case"),
		"upper-case hex":   with(2, strings.ToUpper(valid[2])),
		"short digest":     with(2, valid[2][:62]),
		"zero bytes":       with(3, "0"),
		"leading zero":     with(3, "0"+valid[3]),
		"over the limit":   with(3, strconv.Itoa(PostgresSchemaRunMaxBytes+1)),
		"extra argument":   append(append([]string(nil), valid...), "x"),
		"another built-in": with(0, AppTaskCopyOutCommand),
	} {
		if _, ok := ParseAppTaskSQLCommand(command); ok {
			t.Fatalf("%s: %q parsed", name, command)
		}
	}
	if !ValidAppTaskSQLCommand(valid, false, true, false) {
		t.Fatal("interactive, non-tty, non-shell request refused")
	}
	for name, shape := range map[string][3]bool{"shell": {true, true, false}, "not interactive": {false, false, false}, "tty": {false, true, true}} {
		if ValidAppTaskSQLCommand(valid, shape[0], shape[1], shape[2]) {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestCreateAppTaskRequestSchemaRunTimeouts(t *testing.T) {
	command := AppTaskSQLCommandFor("DATABASE_MIGRATION_URL", []byte("SELECT 1;"))
	resolved, problem := CreateAppTaskRequest{Command: command, Interactive: true}.Resolve()
	if problem != nil || resolved.TimeoutSeconds != PostgresSchemaRunDefaultTimeoutSeconds {
		t.Fatalf("default timeout = %d, %v; want %d", resolved.TimeoutSeconds, problem, PostgresSchemaRunDefaultTimeoutSeconds)
	}
	if _, problem := (CreateAppTaskRequest{Command: command, Interactive: true, TimeoutSeconds: PostgresSchemaRunMaxTimeoutSeconds + 1}).Resolve(); problem == nil {
		t.Fatal("timeout over the schema-run maximum accepted")
	}
	for name, request := range map[string]CreateAppTaskRequest{
		"not interactive": {Command: command},
		"tty":             {Command: command, Interactive: true, TTY: true},
		"shell":           {Command: command, Interactive: true, CommandShell: true},
	} {
		if _, problem := request.Resolve(); problem == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

// adr: 20261201151132 amendment 1 — the migration tunnel built-in.
func TestAppTaskPgTunnelCommand(t *testing.T) {
	valid := AppTaskPgTunnelCommandFor("MIGRATION_DATABASE_URL")
	if key, ok := ParseAppTaskPgTunnelCommand(valid); !ok || key != "MIGRATION_DATABASE_URL" {
		t.Fatalf("ParseAppTaskPgTunnelCommand(%q) = %q, %v", valid, key, ok)
	}
	if key, ok := AppTaskSchemaCommandEnvKey(valid); !ok || key != "MIGRATION_DATABASE_URL" || !IsAppTaskSchemaCommand(valid) {
		t.Fatalf("schema env key = %q, %v", key, ok)
	}
	for name, command := range map[string][]string{
		"no key":         {AppTaskPgTunnelCommand},
		"bad key":        {AppTaskPgTunnelCommand, "lower-case"},
		"extra argument": {AppTaskPgTunnelCommand, "MIGRATION_DATABASE_URL", "x"},
	} {
		if _, ok := ParseAppTaskPgTunnelCommand(command); ok {
			t.Fatalf("%s: %q parsed", name, command)
		}
	}
	resolved, problem := CreateAppTaskRequest{Command: valid, Interactive: true}.Resolve()
	if problem != nil || resolved.TimeoutSeconds != PostgresMigrationTunnelDefaultTimeoutSeconds {
		t.Fatalf("default timeout = %d, %v", resolved.TimeoutSeconds, problem)
	}
	if resolved, problem := (CreateAppTaskRequest{Command: valid, Interactive: true, TimeoutSeconds: PostgresMigrationTunnelMaxTimeoutSeconds}).Resolve(); problem != nil || resolved.TimeoutSeconds != PostgresMigrationTunnelMaxTimeoutSeconds {
		t.Fatalf("max timeout = %d, %v", resolved.TimeoutSeconds, problem)
	}
	for name, request := range map[string]CreateAppTaskRequest{
		"over the maximum": {Command: valid, Interactive: true, TimeoutSeconds: PostgresMigrationTunnelMaxTimeoutSeconds + 1},
		"not interactive":  {Command: valid},
		"tty":              {Command: valid, Interactive: true, TTY: true},
		"shell":            {Command: valid, Interactive: true, CommandShell: true},
		"malformed":        {Command: []string{AppTaskPgTunnelCommand}, Interactive: true},
	} {
		if _, problem := request.Resolve(); problem == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}
