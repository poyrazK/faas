package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	sandboxExecUsage             = "usage: gregale sandbox session exec <id> [--workdir PATH] [--background [--idempotency-key KEY]] [--no-resume] [--timeout DURATION] [--max-output-bytes N] [--cpu-millicores N] [--memory-mb N] [--pids N] -- <program> [args...]"
	sandboxForegroundExecDefault = 30 * time.Second
	sandboxForegroundExecMax     = time.Minute
	sandboxExecOutputDefault     = 32 << 10
	sandboxExecOutputMax         = 96 << 10
)

type sandboxExecRequest struct {
	Command        []string                  `json:"cmd"`
	Workdir        string                    `json:"workdir,omitempty"`
	RunAs          string                    `json:"run_as,omitempty"`
	Background     bool                      `json:"background,omitempty"`
	IdempotencyKey string                    `json:"idempotency_key,omitempty"`
	TimeoutMillis  int64                     `json:"timeout_ms"`
	MaxOutputBytes int64                     `json:"max_output_bytes,omitempty"`
	Limits         *api.SandboxCommandLimits `json:"limits,omitempty"`
	KeepAwake      *api.SandboxKeepAwake     `json:"keep_awake,omitempty"`
	// NoResume keeps exec from resuming a paused session; it is the CLI's
	// own and is not sent.
	NoResume bool `json:"-"`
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
	open := openSandboxSessionResuming
	if req.NoResume {
		open = openSandboxSessionNoResume
	}
	session, err := open(ctx, client, id)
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

// Bind the optional object only when a flag is given so existing commands
// still work on guests that predate resource limits.
func bindSandboxCommandLimits(fs *flag.FlagSet, dst **api.SandboxCommandLimits) {
	var limits api.SandboxCommandLimits
	bind := func(name, help string, field *int) {
		fs.Func(name, help, func(s string) error {
			n, err := strconv.Atoi(s)
			if err != nil || n <= 0 {
				return errors.New("expected a positive integer")
			}
			*field, *dst = n, &limits
			if prob := limits.Validate(""); prob != nil {
				return errors.New(prob.Detail)
			}
			return nil
		})
	}
	bind("cpu-millicores", "CPU quota in millicores", &limits.CPUMillicores)
	bind("memory-mb", "memory ceiling in MiB", &limits.MemoryMB)
	bind("pids", "maximum tasks including threads", &limits.PIDs)
}

func sandboxLimitSummary(l *api.SandboxCommandLimits) string {
	var parts []string
	if l.CPUMillicores > 0 {
		parts = append(parts, fmt.Sprintf("%d millicores", l.CPUMillicores))
	}
	if l.MemoryMB > 0 {
		parts = append(parts, fmt.Sprintf("%d MiB", l.MemoryMB))
	}
	if l.PIDs > 0 {
		parts = append(parts, fmt.Sprintf("%d tasks", l.PIDs))
	}
	return strings.Join(parts, ", ")
}

func parseSandboxExec(args []string) (string, sandboxExecRequest, error) {
	var req sandboxExecRequest
	fs := newFlagSet("sandbox session exec", flag.ContinueOnError)
	bindSandboxCommandLimits(fs, &req.Limits)
	fs.Usage = func() { PrintUsage(os.Stderr, sandboxExecUsage, "sandbox-sessions") }
	fs.StringVar(&req.Workdir, "workdir", "", "working directory inside /workspace")
	fs.BoolVar(&req.Background, "background", false, "return the command handle immediately")
	fs.BoolVar(&req.NoResume, "no-resume", false, "fail on a paused session instead of resuming it")
	fs.Func("idempotency-key", "reuse this key to retry a background command start", func(key string) error {
		if req.IdempotencyKey != "" || !api.ValidSandboxCommandKey(key) {
			return errors.New("supply one key of 1 to 128 visible ASCII characters")
		}
		req.IdempotencyKey = key
		return nil
	})
	keepAwake := fs.Bool("keep-awake", false, "keep the sandbox running for this background command while nobody is connected")
	spend := fs.String("spend-limit", "", "the most the sandbox may cost, in dollars, while a --keep-awake command runs")
	quiet := fs.Duration("quiet-after", 0, "let the sandbox pause, and the command stop with it, once a --keep-awake command has printed nothing for this long")
	timeout := fs.Duration("timeout", 0, "command timeout (default 30s in foreground or the plan limit in background)")
	fs.Int64Var(&req.MaxOutputBytes, "max-output-bytes", 0, "foreground output limit in bytes (1024 to 98304, default 32768)")
	end := slices.Index(args, "--")
	if end == -1 || end == len(args)-1 {
		return "", req, errors.New("give a sandbox ID followed by -- and a program to run")
	}
	flags, positional := splitArgsForFlags(args[:end], "background", "keep-awake", "no-resume")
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
	if req.KeepAwake, err = newSandboxKeepAwake(*keepAwake, req.Background, *spend, *quiet); err != nil {
		return "", req, err
	}
	if err := req.setLimits(*timeout); err != nil {
		return "", req, err
	}
	return id.String(), req, req.validate()
}

func (r *sandboxExecRequest) setLimits(timeout time.Duration) error {
	longest, name := time.Duration(sandboxproto.MaxTimeoutMillis)*time.Millisecond, "1h"
	if r.KeepAwake != nil {
		longest, name = time.Duration(sandboxproto.MaxKeepAwakeMillis)*time.Millisecond, "168h"
	}
	if timeout < 0 || timeout > longest {
		return fmt.Errorf("--timeout must be between 0 and %s", name)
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
	if r.IdempotencyKey != "" && !r.Background {
		return errors.New("--idempotency-key requires --background")
	}
	if _, inside := sandboxproto.WorkspacePath("/workspace", r.Workdir); !inside {
		return errors.New("--workdir must be inside /workspace")
	}
	return (sandboxproto.Request{Op: sandboxproto.OpExec, Argv: r.Command, Workdir: r.Workdir,
		Background: r.Background, KeepAwake: r.KeepAwake != nil, Limits: r.Limits, TimeoutMillis: max(1, r.TimeoutMillis), MaxOutputBytes: max(1, r.MaxOutputBytes)}).Validate()
}

// startBackgroundSandboxCommand starts a command; without a timeout it asks
// for the longest one, then for the plan's when that is refused.
func startBackgroundSandboxCommand(ctx context.Context, session *sandboxSessionConnection, req sandboxExecRequest) (api.SandboxCommandStartResult, error) {
	// A keep_awake command without a timeout gets the limits the gateway
	// works out from the plan and the spend limit.
	usePlanLimit := req.TimeoutMillis == 0 && req.KeepAwake == nil
	if usePlanLimit {
		req.TimeoutMillis = sandboxproto.MaxTimeoutMillis
	}
	var raw json.RawMessage
	err := session.call(ctx, http.MethodPost, "/exec", nil, req, &raw)
	var problem *api.APIError
	if usePlanLimit && errors.As(err, &problem) && problem.Problem.Code == api.CodeAgentLimit &&
		problem.Problem.Limit != nil && *problem.Problem.Limit > 0 && *problem.Problem.Limit < req.TimeoutMillis {
		// The gateway refused this command before starting it.
		req.TimeoutMillis = *problem.Problem.Limit
		err = session.call(ctx, http.MethodPost, "/exec", nil, req, &raw)
	}
	if err != nil {
		return api.SandboxCommandStartResult{}, err
	}
	return api.DecodeSandboxCommandStart(raw, req.IdempotencyKey != "")
}

func runBackgroundSandboxCommand(ctx context.Context, session *sandboxSessionConnection, req sandboxExecRequest) int {
	if req.KeepAwake != nil {
		_, _ = fmt.Fprintln(osStderr, sandboxKeepAwakePrice(session.session.RAMMB, req.KeepAwake.SpendLimitCents))
		if session.session.Kind == api.SandboxKindEphemeral {
			_, _ = fmt.Fprintf(osStderr, "This sandbox is not persistent: it is deleted, with its files, %d minutes after the command ends, and at %s even while it runs.\n",
				api.SandboxIdleExpirySec/60, session.session.ExpiresAt.Local().Format(time.RFC822))
		}
	}
	reply, err := startBackgroundSandboxCommand(ctx, session, req)
	if err != nil {
		return printErr("Could not start the sandbox command", err)
	}
	id := session.sessionID()
	if jsonOutput {
		if req.IdempotencyKey != "" {
			return jsonOut(writeJSON(struct {
				SandboxID string `json:"sandbox_id"`
				api.SandboxCommandStartResult
			}{id, reply}))
		}
		return jsonOut(writeJSON(sandboxCommandStarted{SandboxID: id, Handle: reply.Handle}))
	}
	if reply.Replayed {
		_, _ = fmt.Fprintln(osStderr, "Reused the original command handle.")
	}
	_, _ = fmt.Fprintf(osStderr, "Follow output with gregale sandbox session logs %s %s --follow\n", id, reply.Handle)
	_, err = fmt.Fprintln(osStdout, reply.Handle)
	return jsonOut(err)
}

func sandboxExecHint(r api.SandboxForegroundExecResult) string {
	return api.SandboxCommandHint(api.SandboxCommandEnd{SandboxCommandTermination: r.SandboxCommandTermination,
		ExitCode: r.ExitCode, TimedOut: r.TimedOut, Stdout: r.Stdout, Stderr: r.Stderr})
}

func renderSandboxExecResult(id string, result api.SandboxForegroundExecResult) int {
	if jsonOutput {
		view := struct {
			SandboxID string `json:"sandbox_id"`
			api.SandboxForegroundExecResult
			Hint string `json:"hint,omitempty"`
		}{id, result, sandboxExecHint(result)}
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
		} else if result.TerminationReason == "oom_killed" {
			_, _ = fmt.Fprintln(osStderr, "The sandbox command was killed by the kernel after running out of memory.")
		}
		if hint := sandboxExecHint(result); hint != "" {
			_, _ = fmt.Fprintln(osStderr, hint)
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
