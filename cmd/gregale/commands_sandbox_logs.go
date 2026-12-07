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
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	sandboxLogsUsage       = "usage: gregale sandbox session logs <id> <handle> [--follow] [--stdout-offset N] [--stderr-offset N]"
	sandboxLogPollInterval = 500 * time.Millisecond
)

type sandboxLogOptions struct {
	follow       bool
	stdoutOffset int64
	stderrOffset int64
}

type sandboxLogPage struct {
	SandboxID    string `json:"sandbox_id"`
	Handle       string `json:"handle"`
	Running      bool   `json:"running"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	Signal       int    `json:"signal,omitempty"`
	Stdout       string `json:"stdout"`
	Stderr       string `json:"stderr"`
	StdoutOffset int64  `json:"stdout_offset"`
	StderrOffset int64  `json:"stderr_offset"`
	Skipped      bool   `json:"skipped_output,omitempty"`
}

func cmdSandboxSessionLogs(args []string) int {
	var opts sandboxLogOptions
	fs := newFlagSet("sandbox session logs", flag.ContinueOnError)
	fs.BoolVar(&opts.follow, "follow", false, "follow the command until it exits and return its exit status")
	fs.Int64Var(&opts.stdoutOffset, "stdout-offset", 0, "read stdout from this byte offset")
	fs.Int64Var(&opts.stderrOffset, "stderr-offset", 0, "read stderr from this byte offset")
	flags, positional := splitArgsForFlags(args, "follow")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 2 || opts.stdoutOffset < 0 || opts.stderrOffset < 0 || !sandboxHandle.MatchString(positional[1]) {
		PrintUsage(os.Stderr, sandboxLogsUsage, "sandbox-sessions")
		return 1
	}
	id, err := uuid.Parse(positional[0])
	if err != nil {
		return printErr("Invalid sandbox session ID", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	session, err := openSandboxCommandSession(ctx, client, id.String())
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	code, err := readSandboxLogs(ctx, session, positional[1], opts)
	if err != nil {
		return printErr("Could not read sandbox command output", err)
	}
	return code
}

func readSandboxLogs(ctx context.Context, session *sandboxSessionConnection, handle string, opts sandboxLogOptions) (int, error) {
	for {
		out, err := session.readOutput(ctx, handle, opts.stdoutOffset, opts.stderrOffset)
		if err != nil {
			return 1, err
		}
		hasOutput := len(out.Stdout) > 0 || len(out.Stderr) > 0
		if (len(out.Stdout) > 0 && out.StdoutOffset <= opts.stdoutOffset) ||
			(len(out.Stderr) > 0 && out.StderrOffset <= opts.stderrOffset) {
			return 1, errors.New("the sandbox returned output without advancing its cursor")
		}
		if !opts.follow || !out.Running || hasOutput || out.SkippedOutput {
			if err := writeSandboxLogPage(session.sessionID(), out, opts.follow); err != nil {
				return 1, err
			}
		}
		if !opts.follow {
			return 0, nil
		}
		if !out.Running && !hasOutput {
			exitCode, _ := out.Exited()
			return sandboxCommandExitCode(exitCode, out.Signal, false), nil
		}
		opts.stdoutOffset, opts.stderrOffset = out.StdoutOffset, out.StderrOffset
		if !hasOutput {
			select {
			case <-ctx.Done():
				return 1, ctx.Err()
			case <-time.After(sandboxLogPollInterval):
			}
		}
	}
}

func writeSandboxLogPage(id string, out sandboxproto.ExecOutput, follow bool) error {
	if jsonOutput {
		page := sandboxLogPage{SandboxID: id, Handle: out.Handle, Running: out.Running,
			Signal: out.Signal, Stdout: string(out.Stdout), Stderr: string(out.Stderr),
			StdoutOffset: out.StdoutOffset, StderrOffset: out.StderrOffset, Skipped: out.SkippedOutput}
		if !out.Running {
			exitCode, _ := out.Exited()
			page.ExitCode = &exitCode
		}
		if follow {
			return writeNDJSON([]sandboxLogPage{page})
		}
		return writeJSON(page)
	}
	if out.SkippedOutput {
		_, _ = fmt.Fprintln(os.Stderr, "The sandbox no longer has some earlier output. Showing the retained output.")
	}
	return writeSandboxCommandStreams(string(out.Stdout), string(out.Stderr))
}
