package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdSandboxJobDebug(args []string) int {
	const usage = "usage: gregale sandbox job debug open <id> [--detach] [--key KEY]"
	if sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	fs := newFlagSet("sandbox job debug", flag.ContinueOnError)
	detach := fs.Bool("detach", false, "prepare the debug sandbox without attaching a shell")
	key := fs.String("key", "", "reuse this key to recover the same debug sandbox")
	flags, ids := splitArgsForFlags(args, "detach")
	if fs.Parse(flags) != nil || rejectUnexpectedFlagArgs(fs) || len(ids) != 1 {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return 1
	}
	id, err := uuid.Parse(ids[0])
	if err != nil {
		return printErr("Invalid sandbox job ID", err)
	}
	if *key == "" {
		*key = uuid.NewString()
	}
	if !api.ValidSandboxJobKey(*key) {
		return printErr("Invalid debug key", errors.New("give up to 128 printable ASCII characters without spaces"))
	}
	return openSandboxJobDebug(id.String(), *key, *detach || jsonOutput)
}

func openSandboxJobDebug(jobID, key string, detach bool) int {
	var input *os.File
	if !detach {
		var err error
		input, err = sandboxLocalTerminal()
		if err != nil {
			return printErr("Cannot open an interactive shell", errors.New("run directly in a terminal or use --detach"))
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	debug, err := client.CreateSandboxJobDebugSession(ctx, jobID, key)
	if err != nil {
		printSandboxDebugRetry(jobID, key)
		return printErr("Could not start the debug sandbox", err)
	}
	if !jsonOutput {
		printSandboxTerminalSession(api.Sandbox{ID: debug.SandboxID, ExpiresAt: debug.ExpiresAt})
	}
	debug, err = client.PrepareSandboxJobDebugSession(ctx, debug, time.Duration(api.SandboxMCPWaitMaxSec)*time.Second)
	if err != nil || !debug.Ready {
		printSandboxDebugRetry(jobID, key)
	}
	if jsonOutput {
		debug.Problem = api.SandboxDebugPreparationProblem(err)
		if code := jsonOut(writeJSON(debug)); code != 0 {
			return code
		}
		if errors.Is(err, context.Canceled) {
			return 130
		}
		if debug.Problem != nil {
			return exitCodeForStatus(debug.Problem.Status)
		}
		return 0
	}
	if err != nil {
		return printErr("Could not prepare the debug workspace", err)
	}
	if !debug.Ready {
		_, _ = fmt.Fprintf(osStderr, "Debug sandbox %s is %s. Retry to finish preparing the workspace.\n", debug.SandboxID, debug.State)
		return 0
	}
	if detach {
		_, _ = fmt.Fprintf(osStdout, "%s  workspace %s\n", debug.SandboxID, debug.Workdir)
		return 0
	}
	return attachSandboxJobDebug(ctx, client, debug, input)
}

func printSandboxDebugRetry(jobID, key string) {
	_, _ = fmt.Fprintf(osStderr, "Recover this debug sandbox with gregale sandbox job debug open %s --key=%s\n",
		quoteCLIArg(jobID), quoteCLIArg(key))
}

func attachSandboxJobDebug(ctx context.Context, client *api.Client, debug api.SandboxJobDebugSession, input *os.File) int {
	remaining := time.Until(debug.ExpiresAt).Milliseconds()
	if remaining <= 0 || debug.MaxCommandSeconds <= 0 {
		return printErr("Could not open the debug shell", errors.New("the sandbox has no command time remaining"))
	}
	command := sandboxTTYRequest{
		Argv: []string{"/bin/sh", "-i"}, Workdir: debug.Workdir,
		Env:                  map[string]string{"TERM": "xterm-256color"},
		Timeout:              int(min(remaining, int64(debug.MaxCommandSeconds)*1000)),
		sandboxTerminalInput: sandboxTerminalSize(input),
	}
	session := api.Sandbox{ID: debug.SandboxID}
	terminal, err := startSandboxTTY(ctx, client, session, command)
	if err != nil {
		return printErr("Could not open the debug shell", err)
	}
	return attachSandboxTerminal(ctx, terminal, input, false)
}
