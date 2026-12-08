package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	sandboxExecUsage             = "usage: gregale sandbox session exec <id> [--workdir PATH] [--background] [--timeout DURATION] [--max-output-bytes N] -- <program> [args...]"
	sandboxForegroundExecDefault = 30 * time.Second
	sandboxForegroundExecMax     = time.Minute
	sandboxExecOutputDefault     = 32 << 10
	sandboxExecOutputMax         = 96 << 10
)

type sandboxExecRequest struct {
	Command        []string `json:"cmd"`
	Workdir        string   `json:"workdir,omitempty"`
	Background     bool     `json:"background,omitempty"`
	TimeoutMillis  int64    `json:"timeout_ms"`
	MaxOutputBytes int64    `json:"max_output_bytes,omitempty"`
}

type sandboxCommandStarted struct {
	SandboxID string `json:"sandbox_id"`
	Handle    string `json:"handle"`
}

func cmdSandboxSessionExec(args []string) int {
	id, req, err := parseSandboxExec(args)
	if err != nil {
		return printErr("Invalid sandbox command", err)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	session, err := openSandboxCommandSession(ctx, client, id)
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	if req.Background {
		return runBackgroundSandboxCommand(ctx, session, req)
	}
	var result api.SandboxForegroundExecResult
	if err := session.call(ctx, http.MethodPost, "/exec", nil, req, &result); err != nil {
		return printErr("Could not run the sandbox command", err)
	}
	return renderSandboxExecResult(id, result)
}

func parseSandboxExec(args []string) (string, sandboxExecRequest, error) {
	var req sandboxExecRequest
	fs := newFlagSet("sandbox session exec", flag.ContinueOnError)
	fs.Usage = func() { PrintUsage(os.Stderr, sandboxExecUsage, "sandbox-sessions") }
	fs.StringVar(&req.Workdir, "workdir", "", "working directory inside /workspace")
	fs.BoolVar(&req.Background, "background", false, "return the command handle immediately")
	timeout := fs.Duration("timeout", 0, "command timeout (default 30s in foreground or the plan limit in background)")
	fs.Int64Var(&req.MaxOutputBytes, "max-output-bytes", 0, "foreground output limit in bytes (1024 to 98304, default 32768)")
	end := slices.Index(args, "--")
	if end == -1 || end == len(args)-1 {
		return "", req, errors.New("give a sandbox ID followed by -- and a program to run")
	}
	flags, positional := splitArgsForFlags(args[:end], "background")
	if err := fs.Parse(flags); err != nil {
		return "", req, err
	}
	if len(positional) != 1 {
		return "", req, errors.New("give exactly one sandbox session ID")
	}
	id, err := uuid.Parse(positional[0])
	if err != nil {
		return "", req, errors.New("sandbox session ID must be a UUID")
	}
	req.Command = args[end+1:]
	if err := req.setLimits(*timeout); err != nil {
		return "", req, err
	}
	return id.String(), req, req.validate()
}

func (r *sandboxExecRequest) setLimits(timeout time.Duration) error {
	if timeout < 0 || timeout > time.Duration(sandboxproto.MaxTimeoutMillis)*time.Millisecond {
		return errors.New("--timeout must be between 0 and 1h")
	}
	if r.Background {
		if r.MaxOutputBytes != 0 {
			return errors.New("--max-output-bytes is for foreground commands; use logs to page background output")
		}
	} else {
		if timeout > sandboxForegroundExecMax {
			return errors.New("foreground commands are limited to 60s; use --background for longer commands")
		}
		if timeout == 0 {
			timeout = sandboxForegroundExecDefault
		}
		if r.MaxOutputBytes == 0 {
			r.MaxOutputBytes = sandboxExecOutputDefault
		}
		if r.MaxOutputBytes < 1024 || r.MaxOutputBytes > sandboxExecOutputMax {
			return errors.New("--max-output-bytes must be between 1024 and 98304")
		}
	}
	r.TimeoutMillis = int64((timeout + time.Millisecond - 1) / time.Millisecond)
	return nil
}

func (r sandboxExecRequest) validate() error {
	if _, inside := sandboxproto.WorkspacePath("/workspace", r.Workdir); !inside {
		return errors.New("--workdir must be inside /workspace")
	}
	return (sandboxproto.Request{Op: sandboxproto.OpExec, Argv: r.Command, Workdir: r.Workdir,
		Background: r.Background, TimeoutMillis: max(1, r.TimeoutMillis), MaxOutputBytes: max(1, r.MaxOutputBytes)}).Validate()
}

func runBackgroundSandboxCommand(ctx context.Context, session *sandboxSessionConnection, req sandboxExecRequest) int {
	usePlanLimit := req.TimeoutMillis == 0
	if usePlanLimit {
		req.TimeoutMillis = sandboxproto.MaxTimeoutMillis
	}
	var reply sandboxproto.ExecResult
	err := session.call(ctx, http.MethodPost, "/exec", nil, req, &reply)
	var problem *api.APIError
	if usePlanLimit && errors.As(err, &problem) && problem.Problem.Code == api.CodeAgentLimit &&
		problem.Problem.Limit != nil && *problem.Problem.Limit > 0 && *problem.Problem.Limit < req.TimeoutMillis {
		// The gateway refused this command before starting it.
		req.TimeoutMillis = *problem.Problem.Limit
		err = session.call(ctx, http.MethodPost, "/exec", nil, req, &reply)
	}
	if err != nil {
		return printErr("Could not start the sandbox command", err)
	}
	if !sandboxHandle.MatchString(reply.Handle) {
		return printErr("Could not start the sandbox command", errors.New("the sandbox returned an invalid command handle"))
	}
	id := session.sessionID()
	if jsonOutput {
		return jsonOut(writeJSON(sandboxCommandStarted{SandboxID: id, Handle: reply.Handle}))
	}
	_, _ = fmt.Fprintf(osStderr, "Follow output with gregale sandbox session logs %s %s --follow\n", id, reply.Handle)
	_, err = fmt.Fprintln(osStdout, reply.Handle)
	return jsonOut(err)
}

func renderSandboxExecResult(id string, result api.SandboxForegroundExecResult) int {
	if jsonOutput {
		view := struct {
			SandboxID string `json:"sandbox_id"`
			api.SandboxForegroundExecResult
		}{id, result}
		if code := jsonOut(writeJSON(view)); code != 0 {
			return code
		}
	} else {
		if err := writeSandboxCommandStreams(result.Stdout, result.Stderr); err != nil {
			return printErr("Could not write sandbox command output", err)
		}
		if result.OutputTruncated {
			_, _ = fmt.Fprintln(osStderr, "Sandbox command output reached its limit. Use --background and logs to read longer output.")
		}
		if result.TimedOut {
			_, _ = fmt.Fprintln(osStderr, "Sandbox command timed out.")
		}
	}
	return sandboxCommandExitCode(result.ExitCode, result.Signal, result.TimedOut)
}

func writeSandboxCommandStreams(stdout, stderr string) error {
	if _, err := io.WriteString(osStdout, stdout); err != nil {
		return err
	}
	_, err := io.WriteString(osStderr, stderr)
	return err
}

func sandboxCommandExitCode(exitCode, signal int, timedOut bool) int {
	switch {
	case timedOut:
		return 124
	case signal > 0 && signal < 128:
		return 128 + signal
	case exitCode >= 0 && exitCode <= 255:
		return exitCode
	default:
		return 1
	}
}
