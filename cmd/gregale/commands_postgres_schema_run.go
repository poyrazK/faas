package main

// `gregale postgres schema-run` (ADR-20261201151132): run a SQL script on a
// managed database with an app's migration credential. The script goes to a
// fresh task VM over the session's stdin; the VM receives only that one
// credential and runs the script with guest-init's SQL built-in. The
// credential never reaches this machine.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const postgresSchemaRunUsage = "usage: gregale postgres schema-run <database> (<sql> | --file PATH | --file -) [--app SLUG] [--env KEY] [--timeout D] [--wait-timeout D] [--json]"

type postgresSchemaRunOutput struct {
	Database     string              `json:"database"`
	App          string              `json:"app"`
	Binding      string              `json:"binding"`
	ScriptSHA256 string              `json:"script_sha256"`
	ScriptBytes  int                 `json:"script_bytes"`
	Statements   []string            `json:"statements"`
	Status       api.AppTaskStatus   `json:"status"`
	ExitCode     *int                `json:"exit_code,omitempty"`
	Failure      *api.AppTaskFailure `json:"failure,omitempty"`
}

func cmdPostgresSchemaRun(args []string) int {
	fs := newFlagSet("postgres-schema-run", flag.ContinueOnError)
	appSlug := fs.String("app", "", "app whose migration binding to use")
	envKey := fs.String("env", "", "migration binding environment key")
	file := fs.String("file", "", "read the script from PATH, or - for stdin")
	timeout := fs.Duration("timeout", api.PostgresSchemaRunDefaultTimeoutSeconds*time.Second, "how long the script may run")
	waitTimeout := fs.Duration("wait-timeout", appExecInteractiveStartupWait, "maximum time to wait for the task VM to start")
	flags, positionals := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil || len(positionals) != 1 && len(positionals) != 2 {
		PrintUsage(osStderr, postgresSchemaRunUsage, "postgres")
		return 1
	}
	timeoutSeconds, err := postgresSchemaRunTimeoutSeconds(*timeout)
	if err != nil {
		return printErr("Invalid flags", err)
	}
	text, err := postgresScriptText(positionals[1:], *file, os.Stdin,
		"pass a script, e.g. `gregale postgres schema-run orders --file schema.sql`, or the SQL as an argument")
	if err != nil {
		return printErr("No script", err)
	}
	script := []byte(text + "\n")
	if len(script) > api.PostgresSchemaRunMaxBytes {
		return printErr("Script too large", fmt.Errorf("the script is larger than %d bytes", api.PostgresSchemaRunMaxBytes))
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	databaseID, err := postgresDatabaseID(ctx, client, positionals[0])
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	bindings, err := client.ListManagedPostgresBindings(ctx, databaseID)
	if err != nil {
		return printErr("Could not list PostgreSQL bindings", err)
	}
	apps, err := client.ListApps(ctx)
	if err != nil {
		return printErr("Could not list apps", err)
	}
	binding, slug, err := chooseSchemaRunBinding(bindings.Items, apps, *appSlug, *envKey)
	if err != nil {
		return printErr("No usable migration binding", fmt.Errorf("%w; attach one with `gregale postgres attach %s <app> --env DATABASE_MIGRATION_URL --access migration`", err, positionals[0]))
	}
	sum := sha256.Sum256(script)
	out := postgresSchemaRunOutput{
		Database: positionals[0], App: slug, Binding: binding.EnvironmentKey,
		ScriptSHA256: hex.EncodeToString(sum[:]), ScriptBytes: len(script), Statements: []string{},
	}
	if !jsonOutput {
		PrintProgress(osStderr, "Running %d bytes on %s with %s's %s migration binding", len(script), positionals[0], slug, binding.EnvironmentKey)
	}
	return runPostgresSchemaRun(ctx, client, slug, script, timeoutSeconds, *waitTimeout, out)
}

func runPostgresSchemaRun(ctx context.Context, client *api.Client, slug string, script []byte, timeoutSeconds int, waitTimeout time.Duration, out postgresSchemaRunOutput) int {
	request := api.CreateAppTaskRequest{
		Command: api.AppTaskSQLCommandFor(out.Binding, script), Interactive: true, TimeoutSeconds: timeoutSeconds,
	}
	session, closeSession, err := openAppTaskStreamSessionRequest(ctx, client, slug, request, waitTimeout)
	if err != nil {
		return printErr("Could not start the schema run", err)
	}
	defer closeSession()
	if _, err := session.Write(script); err != nil {
		return printErr("Could not send the script", err)
	}
	if err := session.CloseStdin(); err != nil {
		return printErr("Could not send the script", err)
	}
	lines := bufio.NewScanner(session.stdout)
	for lines.Scan() {
		out.Statements = append(out.Statements, lines.Text())
		if !jsonOutput {
			_, _ = fmt.Fprintln(osStdout, lines.Text())
		}
	}
	terminal, err := session.Wait(ctx)
	if err != nil {
		if ctx.Err() != nil {
			PrintWarn(osStderr, "Interrupted; the script was cancelled or may have committed. Check the database before running it again.")
			return 130
		}
		return printErr("Schema run ended unexpectedly", fmt.Errorf("%w; the script may or may not have committed", err))
	}
	out.Status, out.ExitCode, out.Failure = terminal.Status, terminal.ExitCode, terminal.Failure
	if jsonOutput {
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
		return postgresSchemaRunExitCode(terminal)
	}
	if terminal.Status == api.AppTaskStatusSucceeded {
		PrintOK(osStderr, "Applied %d statement(s)", len(out.Statements))
		return 0
	}
	return appSessionExitCode(terminal)
}

func postgresSchemaRunExitCode(terminal api.AppTaskAttachTerminalMessage) int {
	if terminal.ExitCode != nil {
		return *terminal.ExitCode
	}
	return 1
}

// postgresSchemaRunTimeoutSeconds bounds --timeout to whole seconds within
// the schema-run limit.
func postgresSchemaRunTimeoutSeconds(timeout time.Duration) (int, error) {
	if timeout < time.Second || timeout > api.PostgresSchemaRunMaxTimeoutSeconds*time.Second || timeout%time.Second != 0 {
		return 0, fmt.Errorf("--timeout must be whole seconds between 1s and %s", api.PostgresSchemaRunMaxTimeoutSeconds*time.Second)
	}
	return int(timeout / time.Second), nil
}

// chooseSchemaRunBinding picks the one ready migration binding of the
// database left after --app and --env narrow the list. A schema run never
// guesses between two migration credentials.
func chooseSchemaRunBinding(bindings []api.ManagedPostgresBinding, apps []api.AppResponse, appSlug, envKey string) (api.ManagedPostgresBinding, string, error) {
	slugByID := make(map[string]string, len(apps))
	for _, app := range apps {
		slugByID[app.ID] = app.Slug
	}
	var (
		chosen api.ManagedPostgresBinding
		slug   string
		names  []string
	)
	for _, binding := range bindings {
		bindingSlug := slugByID[binding.AppID]
		if binding.State != "ready" || binding.Access != "migration" || bindingSlug == "" ||
			appSlug != "" && bindingSlug != appSlug || envKey != "" && binding.EnvironmentKey != envKey {
			continue
		}
		chosen, slug = binding, bindingSlug
		names = append(names, bindingSlug+"/"+binding.EnvironmentKey)
	}
	switch len(names) {
	case 0:
		return api.ManagedPostgresBinding{}, "", errors.New("no ready migration binding matches")
	case 1:
		return chosen, slug, nil
	default:
		return api.ManagedPostgresBinding{}, "", fmt.Errorf("%d migration bindings match (%s); pick one with --app and --env", len(names), strings.Join(names, ", "))
	}
}
