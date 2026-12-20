package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"gopkg.in/yaml.v3"
)

// Use the strict JSON contract for both formats. Keep parser errors private
// because they can include literal file contents or environment values.
func readSandboxDocument(path string, limit int, dst any) error {
	data, err := readBoundedFile(path, limit)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc map[string]any
	if dec.Decode(&doc) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) {
		return errors.New("expected one YAML or JSON document")
	}
	raw, err := json.Marshal(doc)
	if err != nil || len(raw) > limit || sandboxproto.DecodeStrict(raw, dst) != nil {
		return errors.New("invalid document, check the field names, value types and size")
	}
	return nil
}

func readSandboxStack(path string) (api.SandboxStackRequest, error) {
	var req api.SandboxStackRequest
	if err := readSandboxDocument(path, 512<<10, &req); err != nil {
		return req, err
	}
	if _, prob := req.Order(); prob != nil {
		return req, prob
	}
	return req, nil
}

func cmdSandboxSessionStack(args []string) int {
	const usage = "usage: gregale sandbox session stack <up|status|wait|retry|down> <id> [--file PATH] [--service NAME | --failed] [--idempotency-key KEY] [--wait] [--timeout DURATION]"
	if len(args) < 2 {
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
	}
	op := args[0]
	fs := newFlagSet("sandbox session stack "+op, flag.ContinueOnError)
	var file string
	var retry api.SandboxStackRetryRequest
	wait := op == "wait"
	timeout := time.Duration(api.SandboxStackMaxWaitMillis) * time.Millisecond
	if op == "up" {
		fs.StringVar(&file, "file", "", "stack YAML or JSON")
	}
	if op == "retry" {
		fs.StringVar(&retry.Service, "service", "", "retry one branch")
		fs.BoolVar(&retry.Failed, "failed", false, "retry failed and blocked services")
		fs.StringVar(&retry.IdempotencyKey, "idempotency-key", "", "replay this recovery attempt")
	}
	if op == "up" || op == "retry" {
		fs.BoolVar(&wait, "wait", false, "wait for startup")
	}
	if op == "wait" || op == "up" || op == "retry" {
		fs.DurationVar(&timeout, "timeout", timeout, "maximum startup wait")
	}
	flags, pos := splitArgsForFlags(args[1:], "wait", "failed")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || (op == "up" && file == "") {
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
	}
	usedTimeout := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			usedTimeout = true
		}
	})
	if (usedTimeout && !wait) || timeout < time.Millisecond || timeout%time.Millisecond != 0 || timeout.Milliseconds() > api.SandboxStackMaxWaitMillis {
		return printErr("Invalid stack timeout", errors.New("use --timeout with a wait and specify 1ms to 60s in whole milliseconds"))
	}
	var ms int64
	if wait {
		ms = timeout.Milliseconds()
	}
	method, path := http.MethodGet, "/stack"
	var query url.Values
	var body any
	switch op {
	case "up":
		req, err := readSandboxStack(file)
		if err != nil {
			return printErr("Invalid sandbox stack", err)
		}
		if wait {
			req.WaitMillis = ms
		}
		wait = req.WaitMillis > 0
		method, body = http.MethodPut, req
	case "retry":
		retry.WaitMillis = ms
		if prob := retry.Validate(); prob != nil {
			return printErr("Invalid stack retry", prob)
		}
		method, path, body = http.MethodPost, "/stack/retry", retry
	case "wait":
		path = "/stack/wait"
		query = url.Values{"wait_ms": {strconv.FormatInt(ms, 10)}}
	case "status":
	case "down":
		method = http.MethodDelete
	default:
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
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
	if err := session.call(ctx, method, path, query, body, &raw); err != nil {
		return printErr("Sandbox stack request failed", err)
	}
	out, err := api.DecodeSandboxStackResult(raw, wait)
	if err != nil {
		return printErr("Invalid stack status", err)
	}
	if err := writeSandboxStack(out); err != nil {
		return jsonOut(err)
	}
	if wait && out.WaitOutcome != "ready" {
		return 1
	}
	return 0
}

func writeSandboxStack(out api.SandboxStack) error {
	if jsonOutput {
		return writeJSON(out)
	}
	header := "Stack " + out.State
	if out.WaitOutcome != "" {
		header += " wait=" + out.WaitOutcome
	}
	if out.Replayed {
		header += " replayed"
	}
	if _, err := fmt.Fprintln(osStdout, header); err != nil {
		return err
	}
	for _, item := range out.Items {
		detail := ""
		if v := item.Service; v != nil {
			detail = v.Handle
			if v.Health != nil {
				detail += " health=" + v.Health.State
			}
			if v.ExitCode != nil {
				detail += fmt.Sprintf(" exit=%d", *v.ExitCode)
			}
		}
		if item.BlockedBy != "" {
			detail = "requires " + item.BlockedBy + " " + item.Condition
		}
		if item.Reason != "" {
			detail += " " + item.Reason
		}
		if item.StartupMillis != nil {
			detail += fmt.Sprintf(" attempt=%d startup=%dms", item.Attempt, *item.StartupMillis)
		}
		if _, err := fmt.Fprintf(osStdout, "%s\t%s\t%s\n", item.Name, item.State, detail); err != nil {
			return err
		}
	}
	return nil
}
