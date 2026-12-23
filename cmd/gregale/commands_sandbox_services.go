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
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func sandboxServiceCLI() cliSub {
	return cliSub{Name: "service", Short: "Manage named background services in a sandbox", Subcommands: []cliSub{
		{Name: "start", Short: "Define a service and start it with optional automatic restarts", Positionals: []string{"<id>", "<name>", "--", "<program>", "[args...]"},
			Flags: []cliFlag{
				{Name: "workdir", Value: "PATH", Short: "working directory in the sandbox"},
				{Name: "timeout", Value: "DURATION", Short: "command lifetime, default the plan limit"},
				{Name: "cpu-millicores", Value: "N", Short: "CPU quota for the service and its children (1000 per CPU)"},
				{Name: "memory-mb", Value: "N", Short: "memory ceiling in MiB"},
				{Name: "pids", Value: "N", Short: "maximum tasks including threads"},
				{Name: "port", Value: "N", Short: "wait for this loopback TCP port"},
				{Name: "path", Value: "PATH", Short: "check this HTTP path on the port"},
				{Name: "expected-status", Value: "N", Short: "expected HTTP status, default 200"},
				{Name: "ready-timeout", Value: "DURATION", Short: "startup wait, up to 60s"},
				{Name: "health", Bool: true, Short: "keep checking the readiness target after startup"},
				{Name: "health-interval", Value: "DURATION", Short: "enable checks with this delay (5s to 5m, default 30s)"},
				{Name: "health-timeout", Value: "DURATION", Short: "enable checks with this timeout (100ms to 10s, default 3s)"},
				{Name: "health-failures", Value: "N", Short: "enable checks and mark unhealthy after N consecutive failures (1 to 10, default 3)"},
				{Name: "restart", Value: "MODE", Short: "never, on_edit, on_failure or always (defaults to on_edit with edit paths, otherwise never)"},
				{Name: "restart-on-edit", Value: "PATH", Short: "restart after successful workspace apply or undo under this relative path (repeatable, up to 8)"},
				{Name: "max-restarts", Value: "N", Short: "automatic starts per rolling window (1 to 10, default 3)"},
				{Name: "restart-window", Value: "DURATION", Short: "rolling window (10s to 1h, default 1m)"},
				{Name: "restart-backoff", Value: "DURATION", Short: "first restart delay (250ms to 1m, default 1s)"},
				{Name: "restart-max-backoff", Value: "DURATION", Short: "maximum restart delay (up to 5m, default 30s or first delay if higher)"},
				{Name: "restart-on-oom", Bool: true, Short: "allow automatic restart after a confirmed OOM kill"},
				{Name: "restart-on-unhealthy", Bool: true, Short: "restart unhealthy services within the budget, requires health checks and --restart on_failure or always"},
			},
			Notes:    []string{"A repeated start returns the existing service. Use restart for a new run or rm to forget its definition.", "With resource limits, remaining children stop when the service command exits."},
			Examples: []string{"gregale sandbox session service start $SANDBOX_ID api --restart-on-edit backend/src --restart-on-edit backend/config --port 3000 --path /health -- python -m myapi", "gregale sandbox session service start $SANDBOX_ID api --restart on_failure --port 3000 --path /health --health --restart-on-unhealthy -- npm run dev"}},
		{Name: "list", Short: "List the session's services", Positionals: []string{"<id>"}},
		{Name: "status", Short: "Read a service's state and command handle", Positionals: []string{"<id>", "<name>"}},
		{Name: "stop", Short: "Stop a service and retain its definition", Positionals: []string{"<id>", "<name>"}},
		{Name: "restart", Short: "Restart a service with a new command handle", Positionals: []string{"<id>", "<name>"}},
		{Name: "rm", Short: "Stop a service and forget its definition", Positionals: []string{"<id>", "<name>"}},
	}}
}

func parseServiceStart(args []string) ([]string, api.SandboxServiceStartRequest, error) {
	var req api.SandboxServiceStartRequest
	var check api.SandboxCommandReadyRequest
	fs := newFlagSet("sandbox session service start", flag.ContinueOnError)
	bindSandboxCommandLimits(fs, &req.Limits)
	fs.StringVar(&req.Workdir, "workdir", "", "working directory")
	timeout := fs.Duration("timeout", 0, "command lifetime")
	fs.IntVar(&check.Port, "port", 0, "loopback port")
	fs.StringVar(&check.Path, "path", "", "HTTP path")
	fs.IntVar(&check.ExpectedStatus, "expected-status", 0, "expected HTTP status")
	readyTimeout := fs.Duration("ready-timeout", 0, "startup wait")
	monitor := fs.Bool("health", false, "continue checking after startup")
	interval := fs.Duration("health-interval", 0, "delay between checks")
	probeTimeout := fs.Duration("health-timeout", 0, "single check timeout")
	failures := fs.Int("health-failures", 0, "consecutive failure threshold")
	var policy api.SandboxServiceRestartPolicy
	fs.StringVar(&policy.Mode, "restart", "never", "automatic restart mode")
	fs.Func("restart-on-edit", "workspace file or directory", func(path string) error {
		req.RestartOnEdit = append(req.RestartOnEdit, path)
		return nil
	})
	fs.IntVar(&policy.MaxRestarts, "max-restarts", 0, "automatic restart budget")
	window := fs.Duration("restart-window", 0, "rolling restart window")
	delay := fs.Duration("restart-backoff", 0, "initial restart delay")
	ceiling := fs.Duration("restart-max-backoff", 0, "maximum restart delay")
	fs.BoolVar(&policy.RestartOnOOM, "restart-on-oom", false, "restart after OOM kills")
	fs.BoolVar(&policy.RestartOnUnhealthy, "restart-on-unhealthy", false, "restart on repeated health failures")
	end := slices.Index(args, "--")
	if end < 0 || end+1 == len(args) || args[end+1] == "" {
		return nil, req, errors.New("give a service name followed by -- and a program")
	}
	flags, pos := splitArgsForFlags(args[:end], "health", "restart-on-oom", "restart-on-unhealthy")
	if err := fs.Parse(flags); err != nil {
		return nil, req, err
	}
	req.Command = args[end+1:]
	if *timeout < 0 || (*timeout != 0 && *timeout < time.Millisecond) || *timeout > time.Duration(sandboxproto.MaxTimeoutMillis)*time.Millisecond {
		return nil, req, errors.New("invalid service timeout")
	}
	req.TimeoutMillis = timeout.Milliseconds()
	var probe, invalidOption, explicitMode bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "restart":
			explicitMode = true
		case "port", "path", "expected-status", "ready-timeout":
			probe = true
		case "max-restarts":
			invalidOption = invalidOption || policy.MaxRestarts < 1
		case "health-failures":
			*monitor = true
			invalidOption = invalidOption || *failures < 1
		case "health-interval", "health-timeout":
			*monitor = true
			fallthrough
		case "restart-window", "restart-backoff", "restart-max-backoff":
			d := f.Value.(flag.Getter).Get().(time.Duration)
			invalidOption = invalidOption || d <= 0 || d%time.Millisecond != 0
		}
	})
	if invalidOption {
		return nil, req, errors.New("health and restart counts must be positive and durations must be positive whole milliseconds")
	}
	policy.WindowMillis, policy.BackoffMillis, policy.MaxBackoffMillis = window.Milliseconds(), delay.Milliseconds(), ceiling.Milliseconds()
	if *monitor {
		req.HealthCheck = &api.SandboxServiceHealthCheck{IntervalMillis: interval.Milliseconds(), TimeoutMillis: probeTimeout.Milliseconds(), FailureThreshold: *failures}
	}
	if probe {
		if *readyTimeout < time.Millisecond && *readyTimeout != 0 {
			return nil, req, errors.New("invalid readiness timeout")
		}
		check.TimeoutMillis = readyTimeout.Milliseconds()
		if prob := check.ValidateProbe(); prob != nil {
			return nil, req, prob
		}
		if req.TimeoutMillis > 0 && check.TimeoutMillis > req.TimeoutMillis {
			return nil, req, errors.New("readiness timeout exceeds command lifetime")
		}
		req.Readiness = &check
	}
	if len(req.RestartOnEdit) > 0 && !explicitMode {
		policy.Mode = "on_edit"
	}
	health, restart, prob := api.NormalizeSandboxServicePolicies(req.Readiness, req.HealthCheck, &policy, req.RestartOnEdit...)
	if prob != nil {
		return nil, req, prob
	}
	req.HealthCheck, req.RestartPolicy = health, restart
	return pos, req, nil
}

func cmdSandboxSessionService(args []string) int {
	const usage = "usage: gregale sandbox session service <start|list|status|stop|restart|rm> <id> [name] [flags] [-- program args...]"
	if len(args) < 2 {
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
	}
	verb, pos := args[0], args[1:]
	method, suffix := http.MethodGet, ""
	var body any
	switch verb {
	case "start":
		var err error
		pos, body, err = parseServiceStart(pos)
		if err != nil {
			return printErr("Invalid sandbox service", err)
		}
		method = http.MethodPut
	case "list", "status":
	case "stop", "restart":
		method, suffix = http.MethodPost, "/"+verb
	case "rm":
		method = http.MethodDelete
	default:
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
	}
	path := "/services"
	if verb == "list" {
		if len(pos) != 1 {
			PrintUsage(os.Stderr, usage, "sandbox-sessions")
			return 1
		}
	} else {
		if len(pos) != 2 || !api.ValidSandboxServiceName(pos[1]) {
			PrintUsage(os.Stderr, usage, "sandbox-sessions")
			return 1
		}
		path += "/" + pos[1] + suffix
	}
	id, err := uuid.Parse(pos[0])
	if err != nil {
		return printErr("Invalid sandbox session ID", err)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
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
	if err := session.call(ctx, method, path, nil, body, &raw); err != nil {
		return printErr("Sandbox service request failed", err)
	}
	var items []api.SandboxService
	if verb == "list" {
		list, err := api.DecodeSandboxServiceList(raw)
		if err != nil {
			return printErr("Invalid service list", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(list))
		}
		items = list.Items
	} else {
		item, err := api.DecodeSandboxService(raw, pos[1])
		if err != nil {
			return printErr("Invalid service status", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(item))
		}
		items = []api.SandboxService{item}
	}
	for _, item := range items {
		var limits string
		if item.Limits != nil {
			limits = "\t" + sandboxLimitSummary(item.Limits)
		}
		if h := item.Health; h != nil {
			limits += fmt.Sprintf("\thealth=%s failures=%d", h.State, h.ConsecutiveFailures)
			if h.CheckedAtUnix != 0 {
				limits += fmt.Sprintf(" checked=%s latency=%dms", time.UnixMilli(h.CheckedAtUnix).UTC().Format(time.RFC3339Nano), h.LatencyMillis)
			}
			if h.LastStatus != 0 {
				limits += fmt.Sprintf(" http=%d", h.LastStatus)
			}
			if h.LastError != "" {
				limits += " error=" + h.LastError
			}
			if h.RecoveryBlockedReason != "" {
				limits += " recovery_blocked=" + h.RecoveryBlockedReason
			}
		}
		if p := item.RestartPolicy; p != nil {
			limits += fmt.Sprintf("\trestart=%s restarts=%d", p.Mode, item.RestartCount)
			if len(item.RestartOnEdit) > 0 {
				limits += " restart_on_edit=" + terminalSafe(strings.Join(item.RestartOnEdit, ","))
			}
			if item.NextRestartAtUnix != 0 {
				limits += " next=" + time.UnixMilli(item.NextRestartAtUnix).UTC().Format(time.RFC3339Nano)
			}
			if item.RestartBlockedReason != "" {
				limits += " blocked=" + item.RestartBlockedReason
			}
		}
		if _, err := fmt.Fprintf(osStdout, "%s\t%s\t%s%s\n", item.Name, item.State, item.Handle, limits); err != nil {
			return jsonOut(err)
		}
		if verb == "status" {
			if item.Health != nil {
				for _, change := range item.Health.History {
					if _, err := fmt.Fprintf(osStdout, "Health %s  %s  %s\n", change.Handle, change.State, time.UnixMilli(change.AtUnix).UTC().Format(time.RFC3339Nano)); err != nil {
						return jsonOut(err)
					}
				}
			}
			for _, run := range item.RestartHistory {
				trigger := ""
				if run.RestartedUnhealthy {
					trigger = "  trigger=unhealthy"
				} else if run.RestartedOnEdit {
					trigger = "  trigger=edit"
				}
				if _, err := fmt.Fprintf(osStdout, "Previous %s  %s  exit=%d  automatic=%t%s\n", run.Handle, run.TerminationReason, run.ExitCode, run.Automatic, trigger); err != nil {
					return jsonOut(err)
				}
			}
			for _, h := range item.EditRestartHistory {
				detail := " paths=" + terminalSafe(strings.Join(h.Paths, ","))
				if h.RestartID != "" {
					detail += " restart_id=" + h.RestartID
				}
				if h.Truncated {
					detail += " (truncated)"
				}
				if h.Replacement != "" {
					detail += " replacement=" + h.Replacement
				}
				if h.Reason != "" {
					detail += " reason=" + h.Reason
				}
				if h.State == "scheduled" {
					detail += " next=" + time.UnixMilli(h.ScheduledAtUnix).UTC().Format(time.RFC3339Nano)
				}
				if _, err := fmt.Fprintf(osStdout, "Edit %s  %s  %s  %s%s\n", h.Handle, h.Operation, h.State, time.UnixMilli(h.AtUnix).UTC().Format(time.RFC3339Nano), detail); err != nil {
					return jsonOut(err)
				}
			}
		}
	}
	return 0
}
