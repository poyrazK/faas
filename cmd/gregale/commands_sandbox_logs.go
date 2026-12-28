package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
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
	// timedOut is set when the followed command ended at its timeout.
	timedOut bool
	// capture, when set, keeps the output instead of printing it.
	capture *sandboxCommandCapture
}

type sandboxLogPage struct {
	api.SandboxCommandTermination
	SandboxID    string                   `json:"sandbox_id"`
	Handle       string                   `json:"handle"`
	Running      bool                     `json:"running"`
	ExitCode     *int                     `json:"exit_code,omitempty"`
	Signal       int                      `json:"signal,omitempty"`
	Stdout       string                   `json:"stdout"`
	Stderr       string                   `json:"stderr"`
	StdoutOffset int64                    `json:"stdout_offset"`
	StderrOffset int64                    `json:"stderr_offset"`
	Skipped      bool                     `json:"skipped_output,omitempty"`
	TimedOut     bool                     `json:"timed_out,omitempty"`
	Usage        *api.SandboxCommandUsage `json:"usage,omitempty"`
}

func cmdSandboxSessionCommandStats(args []string) int {
	var opts api.SandboxCommandStatsOptions
	fs := newFlagSet("sandbox session stats", flag.ContinueOnError)
	fs.BoolVar(&opts.Live, "live", false, "sample the running command's process group once")
	flags, args := splitArgsForFlags(args, "live")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(args) != 2 || !api.ValidSandboxCommandHandle(args[1]) {
		PrintUsage(os.Stderr, "usage: gregale sandbox session stats <id> <handle> [--live]", "sandbox-sessions")
		return 1
	}
	id, err := uuid.Parse(args[0])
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
	var raw json.RawMessage
	if err := session.call(ctx, http.MethodGet, "/exec/"+args[1]+"/stats", opts.Query(), nil, &raw); err != nil {
		return printErr("Could not read command statistics", err)
	}
	stats, err := opts.Decode(raw, args[1])
	if err != nil {
		return printErr("Could not read command statistics", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(stats))
	}
	if stats.Limits != nil {
		if _, err := fmt.Fprintln(osStdout, "Limits", sandboxLimitSummary(stats.Limits)); err != nil {
			return jsonOut(err)
		}
	}
	if live := stats.Live; live != nil {
		_, err = fmt.Fprintf(osStdout, "Running\nProcesses %d\nElapsed %d ms\nUser CPU %d ms\nSystem CPU %d ms\nResident memory %d bytes\nPartial sample %t\n",
			live.ProcessCount, live.ElapsedMillis, live.CPUUserMillis, live.CPUSystemMillis, live.RSSBytes, live.Partial)
	} else if stats.Running {
		_, err = fmt.Fprintln(osStdout, "Running. Use --live for a sample or wait for final statistics.")
	} else {
		_, err = fmt.Fprintf(osStdout, "Exit code %d\nTimed out %t\nWall time %d ms\nUser CPU %d ms\nSystem CPU %d ms\nPeak resident memory %d bytes\n",
			*stats.ExitCode, stats.TimedOut, stats.WallTimeMillis, stats.CPUUserMillis, stats.CPUSystemMillis, stats.PeakMemoryBytes)
		if err == nil && stats.TerminationReason != "" {
			_, err = fmt.Fprintln(osStdout, "Termination reason", stats.TerminationReason)
		}
		if d := stats.Diagnostics; err == nil && d != nil {
			for _, field := range []struct {
				format string
				value  *uint64
			}{
				{"Process tree peak memory %d MiB\n", d.PeakMemoryMB},
				{"OOM kills %d\n", d.OOMKills},
				{"CPU throttled periods %d\n", d.CPUThrottledPeriods},
				{"CPU throttled time %d ms\n", d.CPUThrottledMillis},
				{"Task limit hits %d\n", d.PIDsLimitHits},
			} {
				if field.value != nil {
					if _, err = fmt.Fprintf(osStdout, field.format, *field.value); err != nil {
						break
					}
				}
			}
		}
	}
	return jsonOut(err)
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
	code, err := readSandboxLogs(ctx, session, positional[1], &opts)
	if err != nil {
		return printErr("Could not read sandbox command output", err)
	}
	return code
}

// readSandboxLogs reads a command's output, with follow until it exits.
// opts' offsets advance with what was written, so a caller can read on
// after an error.
func readSandboxLogs(ctx context.Context, session *sandboxSessionConnection, handle string, opts *sandboxLogOptions) (int, error) {
	wait := opts.follow
	for {
		out, err := session.readOutput(ctx, handle, opts.stdoutOffset, opts.stderrOffset, wait)
		if err != nil && wait && sandboxWaitsBusy(err) {
			// The session's command waits are all taken by other followers.
			// Poll for the rest of this follow instead of failing it.
			wait = false
			continue
		}
		if err != nil {
			return 1, err
		}
		// A legacy server returns an immediate page without confirming the
		// wait. Keep its original polling interval for the rest of this follow.
		wait = wait && out.WaitedFor == sandboxproto.ExecWaitOutput
		hasOutput := len(out.Stdout) > 0 || len(out.Stderr) > 0
		if (len(out.Stdout) > 0 && out.StdoutOffset <= opts.stdoutOffset) ||
			(len(out.Stderr) > 0 && out.StderrOffset <= opts.stderrOffset) {
			return 1, errors.New("the sandbox returned output without advancing its cursor")
		}
		if !opts.follow || !out.Running || hasOutput || out.SkippedOutput {
			if opts.capture != nil {
				opts.capture.add(out)
			} else if err := writeSandboxLogPage(session.sessionID(), out, opts.follow); err != nil {
				return 1, err
			}
		}
		if !opts.follow {
			return 0, nil
		}
		if !out.Running && !hasOutput {
			opts.timedOut = out.TimedOut
			exitCode, _ := out.Exited()
			return sandboxCommandExitCode(exitCode, out.Signal, false), nil
		}
		opts.stdoutOffset, opts.stderrOffset = out.StdoutOffset, out.StderrOffset
		if !wait && !hasOutput {
			select {
			case <-ctx.Done():
				return 1, ctx.Err()
			case <-time.After(sandboxLogPollInterval):
			}
		}
	}
}

// sandboxWaitsBusy reports a sandbox that refused a waiting read because
// other clients hold all of its waits. A follow then polls instead.
func sandboxWaitsBusy(err error) bool {
	var apiErr *api.APIError
	return errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxBusy
}

func writeSandboxLogPage(id string, out sandboxproto.ExecOutput, follow bool) error {
	if jsonOutput {
		page := sandboxLogPage{SandboxID: id, Handle: out.Handle, Running: out.Running,
			Signal: out.Signal, Stdout: string(out.Stdout), Stderr: string(out.Stderr),
			StdoutOffset: out.StdoutOffset, StderrOffset: out.StderrOffset, Skipped: out.SkippedOutput}
		if !out.Running {
			exitCode, _ := out.Exited()
			page.ExitCode = &exitCode
			page.TimedOut, page.Usage = out.TimedOut, out.Usage
			page.SandboxCommandTermination = out.SandboxCommandTermination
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
