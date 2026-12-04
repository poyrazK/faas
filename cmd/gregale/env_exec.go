package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"

	"golang.org/x/term"

	"github.com/onebox-faas/faas/pkg/api"
)

// envExec runs a local command with a non-production environment's
// variables, sealed values included (ADR-20261128195037 §3). Values live only
// in this process's memory and the child's environment: nothing is written
// to disk or cached. Production and protected environments are refused by
// apid and again by secretd.
func envExec(args []string) int {
	const usage = "usage: gregale env exec [--app <slug>] [--env <name>] [--mfa-code <code>] -- <command> [args...]"
	fs := newFlagSet("env exec", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	scope := fs.String("env", "", "environment (defaults to linked project environment)")
	fs.StringVar(scope, "scope", "", "alias for --env")
	code := fs.String("mfa-code", "", "current authenticator code (asked for in a terminal)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	command := fs.Args()
	if len(command) == 0 {
		PrintUsage(osStderr, usage, "env")
		return 1
	}
	if !configTarget(app, scope, usage) {
		return 1
	}
	// Refuse production before asking for a code; apid and secretd refuse
	// it again, along with protected environments.
	if *scope == "" || *scope == api.DefaultEnvScope || *scope == "production" {
		name := *scope
		if name == "" {
			name = api.DefaultEnvScope
		}
		return printErr("Production values stay on the platform", &api.APIError{Problem: *api.ErrEnvExecProductionRefused(name)})
	}
	mfa, err := envExecCode(*code)
	if err != nil {
		return printErr("Authenticator code required", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.OpenAppEnvForExec(context.Background(), *app, *scope, mfa)
	if err != nil {
		return printErr("Could not open the environment's values", err)
	}
	_, _ = fmt.Fprintf(osStderr, "Running with %d variables from %s/%s (%d sealed).\n", len(out.Variables), out.App, out.Scope, len(out.SealedKeys))
	return runWithEnv(command, out.Variables)
}

// envExecCode returns the authenticator code from --mfa-code, or asks for
// it without echo when stdin is a terminal. It never reads piped stdin: that
// belongs to the child.
func envExecCode(flagValue string) (string, error) {
	if code := strings.TrimSpace(flagValue); code != "" {
		return code, nil
	}
	f, ok := osStdin.(*os.File)
	if nonInteractive || !ok || !term.IsTerminal(int(f.Fd())) {
		return "", errors.New("pass --mfa-code with the current code from your authenticator app")
	}
	_, _ = fmt.Fprint(osStderr, "Authenticator code: ")
	raw, err := term.ReadPassword(int(f.Fd()))
	_, _ = fmt.Fprintln(osStderr)
	if err != nil {
		return "", err
	}
	if code := strings.TrimSpace(string(raw)); code != "" {
		return code, nil
	}
	return "", errors.New("no code entered")
}

// runWithEnv runs command with vars merged over this process's environment
// and returns its exit code. Ctrl-C reaches the child through the terminal;
// this process waits for it instead of exiting first.
func runWithEnv(command []string, vars map[string]string) int {
	cmd := exec.CommandContext(context.Background(), command[0], command[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = osStdin, osStdout, osStderr
	cmd.Env = mergeEnv(os.Environ(), vars)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	defer signal.Stop(signals)
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	if err != nil {
		return printErr("Could not run "+command[0], err)
	}
	return 0
}

// mergeEnv returns base with vars set; a key in vars replaces base's.
func mergeEnv(base []string, vars map[string]string) []string {
	out := make([]string, 0, len(base)+len(vars))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if _, ok := vars[key]; !ok {
			out = append(out, kv)
		}
	}
	for k, v := range vars {
		out = append(out, k+"="+v)
	}
	return out
}
