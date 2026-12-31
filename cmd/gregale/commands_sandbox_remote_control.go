package main

// `gregale sandbox session remote-control` (ADR-20261230150000): Claude
// Code's own Remote Control server in a persistent session, kept awake up to
// a spend limit, so the session can be used from the Claude app. The user
// signs in to Claude in the sandbox through Claude Code; Gregale never sees
// or stores the login.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	sandboxRemoteControlUsage = "usage: gregale sandbox session remote-control start <id> --spend-limit USD [--folder DIR]\n       gregale sandbox session remote-control stop <id>"
	// sandboxRemoteControlName is the command's $0, by which any computer
	// finds it among the session's commands.
	sandboxRemoteControlName = "gregale-remote-control"
	// sandboxRemoteControlShell runs the server. Remote Control refuses to
	// start with the preset's traffic setting, with an API key and with
	// another API address, so those are cleared for it alone. The server
	// exits after about 10 minutes without a network, as after a pause; it
	// starts again unless it failed at once.
	sandboxRemoteControlShell = sandboxClaudeReach + `
unset CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC CLAUDE_CODE_DISABLE_FEATURE_FLAGS
unset ANTHROPIC_BASE_URL ANTHROPIC_API_KEY ANTHROPIC_AUTH_TOKEN CLAUDE_CODE_OAUTH_TOKEN
` + sandboxClaudeLogin + `
while :; do
  started=$(date +%s) code=0
  claude remote-control --name "$1" || code=$?
  if [ "$code" -eq 0 ] || [ "$code" -ge 128 ] || [ $(($(date +%s) - started)) -lt 60 ]; then exit "$code"; fi
  echo "Remote Control stopped (exit $code). Starting it again..." >&2
  sleep 5
done
`
)

type sandboxRemoteControlOptions struct {
	id, folder string
	spendCents int64
	stop       bool
}

func parseSandboxRemoteControl(args []string) (sandboxRemoteControlOptions, error) {
	o := sandboxRemoteControlOptions{}
	if len(args) == 0 || (args[0] != "start" && args[0] != "stop") {
		return o, errSandboxHandoffUsage
	}
	o.stop, args = args[0] == "stop", args[1:]
	fs := newFlagSet("sandbox session remote-control", flag.ContinueOnError)
	spend := fs.String("spend-limit", "", "the most the sandbox may cost while Remote Control runs, in dollars")
	fs.StringVar(&o.folder, "folder", "/workspace", "the directory Claude Code works in")
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || (o.stop && len(flags) != 0) {
		return o, errSandboxHandoffUsage
	}
	id, err := uuid.Parse(positional[0])
	if err != nil {
		return o, errors.New("the sandbox session ID must be a UUID")
	}
	o.id = id.String()
	if !sandboxHandoffWorkdir(o.folder) {
		return o, errors.New("--folder must be /workspace or a directory in it")
	}
	if *spend != "" {
		o.spendCents, err = parseSandboxSpendLimit(*spend)
	}
	return o, err
}

func cmdSandboxSessionRemoteControl(args []string) int {
	o, err := parseSandboxRemoteControl(args)
	if errors.Is(err, errSandboxHandoffUsage) {
		PrintUsage(os.Stderr, sandboxRemoteControlUsage, "sandbox-sessions")
		return 1
	}
	if err != nil {
		return printErr("Invalid Remote Control options", err)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if o.stop {
		return stopSandboxRemoteControl(ctx, client, o.id)
	}
	input, err := sandboxLocalTerminal()
	if err != nil {
		return printErr("Cannot open a sandbox terminal", err)
	}
	terminal, running, err := openSandboxRemoteControl(ctx, client, o, sandboxTerminalSize(input))
	if err != nil {
		return printErr("Could not start Remote Control", err)
	}
	if running {
		_, _ = fmt.Fprintln(osStderr, "Remote Control is already running there. Its spend limit has not changed.")
	} else {
		_, _ = fmt.Fprintln(osStderr, sandboxKeepAwakePrice(terminal.session.RAMMB, o.spendCents))
		_, _ = fmt.Fprintln(osStderr, "Sign in and answer Claude Code's questions here. When it shows a link, press Ctrl+] to leave it running.")
	}
	return attachSandboxTerminal(ctx, terminal, input, running)
}

// openSandboxRemoteControl answers the terminal of the running server, or
// starts one.
func openSandboxRemoteControl(ctx context.Context, client *Client, o sandboxRemoteControlOptions, size sandboxTerminalInput) (*sandboxTerminal, bool, error) {
	session, err := client.GetSandbox(ctx, o.id)
	if err != nil {
		return nil, false, err
	}
	if session.Kind != api.SandboxKindPersistent {
		return nil, false, errors.New("this sandbox is not persistent, which Remote Control needs: it is deleted, with the work in it, when its lifetime ends. Create one with --kind persistent")
	}
	if session.Preset != api.AgentPresetClaudeCode {
		return nil, false, errors.New("this sandbox does not have Claude Code. Create one with --preset claude-code")
	}
	session, err = resumePausedSandbox(ctx, client, session, "")
	if err == nil {
		session, err = sandboxReadyForCommands(ctx, client, session)
	}
	if err != nil {
		return nil, false, err
	}
	connection := &sandboxSessionConnection{client: client, session: session}
	handle, err := runningSandboxRemoteControl(ctx, connection)
	if err != nil {
		return nil, false, err
	}
	var terminal *sandboxTerminal
	if handle != "" {
		terminal = &sandboxTerminal{sandboxSessionConnection: connection, handle: handle, awake: true}
	} else if terminal, err = startSandboxRemoteControl(ctx, client, session, o, size); err != nil {
		return nil, false, err
	}
	terminal.reconnect = "gregale sandbox session remote-control start " + o.id
	terminal.detached = "Remote Control goes on, and the sandbox stays awake and billed until its limit. Stop it with: gregale sandbox session remote-control stop " + o.id
	return terminal, handle != "", nil
}

func startSandboxRemoteControl(ctx context.Context, client *Client, session api.Sandbox, o sandboxRemoteControlOptions, size sandboxTerminalInput) (*sandboxTerminal, error) {
	if o.spendCents == 0 {
		return nil, errors.New("--spend-limit is required: the sandbox stays awake, and billed, while Remote Control runs")
	}
	preset, _ := agentpresets.Lookup(api.AgentPresetClaudeCode)
	// No quiet time: a sandbox that paused would drop out of the Claude app.
	return startSandboxTTY(ctx, client, session, sandboxTTYRequest{
		Argv:    []string{"/bin/bash", "-c", sandboxRemoteControlShell, sandboxRemoteControlName, sandboxRemoteControlTitle(session)},
		Workdir: o.folder, Env: sandboxClaudeEnv(preset),
		KeepAwake: &api.SandboxKeepAwake{SpendLimitCents: o.spendCents}, sandboxTerminalInput: size,
	})
}

// sandboxRemoteControlTitle is the name shown in the Claude app.
func sandboxRemoteControlTitle(session api.Sandbox) string {
	if session.Name != "" {
		return session.Name
	}
	return "Gregale sandbox " + session.ID[:min(8, len(session.ID))]
}

// runningSandboxRemoteControl answers the handle of the session's Remote
// Control server, or "".
func runningSandboxRemoteControl(ctx context.Context, connection *sandboxSessionConnection) (string, error) {
	var list sandboxproto.ExecList
	if err := connection.call(ctx, http.MethodGet, "/exec", nil, nil, &list); err != nil {
		return "", err
	}
	for _, command := range list.Commands {
		// The name counts only as the shell's $0, where start puts it.
		if argv := command.Argv; command.Running && len(argv) > 3 && argv[1] == "-c" && argv[3] == sandboxRemoteControlName && sandboxHandle.MatchString(command.Handle) {
			return command.Handle, nil
		}
	}
	return "", nil
}

// stopSandboxRemoteControl leaves a paused session paused: nothing runs, or
// is billed, there.
func stopSandboxRemoteControl(ctx context.Context, client *Client, id string) int {
	session, err := client.GetSandbox(ctx, id)
	if err != nil {
		return printErr("Could not find the sandbox session", err)
	}
	if session.State == "paused" || session.State == "pausing" {
		return printErr("Could not stop Remote Control", errors.New("the sandbox is paused, so Remote Control is not running now, but it goes on when the sandbox resumes. Resume it first to stop it for good"))
	}
	connection := &sandboxSessionConnection{client: client, session: session}
	handle, err := runningSandboxRemoteControl(ctx, connection)
	if err == nil && handle == "" {
		PrintOK(osStdout, "Remote Control is not running in sandbox %s", id)
		return 0
	}
	if err == nil {
		err = connection.call(ctx, http.MethodDelete, "/exec/"+handle, nil, nil, nil)
	}
	if err != nil {
		return printErr("Could not stop Remote Control", err)
	}
	PrintOK(osStdout, "Stopped Remote Control in sandbox %s", id)
	return 0
}
