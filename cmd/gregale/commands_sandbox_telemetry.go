package main

// `gregale sandbox telemetry` (ADR-20261226103000 §1): the OpenTelemetry
// endpoints an account's sandbox metrics and lifecycle events go to. Headers
// carry credentials, so they come from a file or stdin, never an argument.

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxTelemetryUsage       = "usage: gregale sandbox telemetry <list|add|update|rm> [args]"
	sandboxTelemetryListUsage   = "usage: gregale sandbox telemetry list"
	sandboxTelemetryAddUsage    = "usage: gregale sandbox telemetry create <name> --endpoint URL [--headers-file FILE|-] [--signal metrics|logs]..."
	sandboxTelemetryUpdateUsage = "usage: gregale sandbox telemetry update <name> [--endpoint URL] [--headers-file FILE|-|--no-headers] [--signal metrics|logs]... [--enable|--disable]"
	sandboxTelemetryRmUsage     = "usage: gregale sandbox telemetry delete <name>"
)

func cmdSandboxTelemetry(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxTelemetryUsage, "sandbox-telemetry")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdSandboxTelemetryList(args[1:])
	case "add":
		return cmdSandboxTelemetryAdd(args[1:])
	case "update":
		return cmdSandboxTelemetryUpdate(args[1:])
	case subRm:
		return cmdSandboxTelemetryRm(args[1:])
	}
	PrintUsage(os.Stderr, sandboxTelemetryUsage, "sandbox-telemetry")
	return 1
}

func cmdSandboxTelemetryList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, sandboxTelemetryListUsage, "sandbox-telemetry")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.SandboxTelemetry(context.Background())
	if err != nil {
		return printErr("Could not list telemetry destinations", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Destinations))
	}
	if len(out.Destinations) == 0 {
		printEmptyResult("telemetry destinations", "add one with gregale sandbox telemetry create <name> --endpoint https://otel.example.com --headers-file headers.txt", "")
		return 0
	}
	for _, d := range out.Destinations {
		_, _ = fmt.Fprintf(osStdout, "%-24s %-13s %s  %s\n", d.Name, strings.Join(d.Signals, ","), d.Endpoint, sandboxTelemetryState(d))
		if d.LastError != "" {
			_, _ = fmt.Fprintf(osStdout, "  last error: %s\n", d.LastError)
		}
		if d.DroppedTotal > 0 {
			_, _ = fmt.Fprintf(osStdout, "  dropped: %d records\n", d.DroppedTotal)
		}
	}
	return 0
}

func sandboxTelemetryState(d api.SandboxTelemetryDestination) string {
	switch {
	case !d.Enabled:
		return "disabled"
	case d.FailingSince != nil:
		return "failing since " + d.FailingSince.Local().Format(time.DateTime)
	case d.LastSuccessAt == nil:
		return "nothing sent yet"
	}
	return "last sent " + d.LastSuccessAt.Local().Format(time.DateTime)
}

func cmdSandboxTelemetryAdd(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox telemetry add", flag.ContinueOnError)
	endpoint := fs.String("endpoint", "", "the https base URL of an OTLP/HTTP receiver; /v1/metrics and /v1/logs are appended")
	headersFile := fs.String("headers-file", "", "a file of request headers, one `Name: value` per line, or - for stdin")
	var signals multiFlag
	fs.Var(&signals, "signal", "what to send: metrics or logs (repeatable; default both)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *endpoint == "" {
		PrintUsage(os.Stderr, sandboxTelemetryAddUsage, "sandbox-telemetry")
		return 1
	}
	req := api.CreateSandboxTelemetryRequest{Name: positional[0], Endpoint: *endpoint, Signals: signals}
	if *headersFile != "" {
		headers, err := readTelemetryHeaders(*headersFile)
		if err != nil {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
		req.Headers = headers
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	d, err := client.CreateSandboxTelemetry(context.Background(), req)
	if err != nil {
		return printErr("Could not add the telemetry destination", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	PrintOK(osStdout, "Added telemetry destination %s (%s to %s)", d.Name, strings.Join(d.Signals, ", "), d.Endpoint)
	_, _ = fmt.Fprintln(osStdout, "The first delivery is within a minute; check it with gregale sandbox telemetry list")
	return 0
}

func cmdSandboxTelemetryUpdate(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-headers", "enable", "disable")
	fs := newFlagSet("sandbox telemetry update", flag.ContinueOnError)
	endpoint := fs.String("endpoint", "", "the new https base URL; give the headers again with it")
	headersFile := fs.String("headers-file", "", "replace every header from a file of `Name: value` lines, or - for stdin")
	noHeaders := fs.Bool("no-headers", false, "remove every header")
	enable := fs.Bool("enable", false, "send again")
	disable := fs.Bool("disable", false, "stop sending and drop what is waiting")
	var signals multiFlag
	fs.Var(&signals, "signal", "replace what is sent: metrics or logs (repeatable)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *enable && *disable || *noHeaders && *headersFile != "" {
		PrintUsage(os.Stderr, sandboxTelemetryUpdateUsage, "sandbox-telemetry")
		return 1
	}
	req := api.UpdateSandboxTelemetryRequest{Signals: signals}
	if *endpoint != "" {
		req.Endpoint = endpoint
	}
	if *enable || *disable {
		req.Enabled = enable
	}
	if *noHeaders {
		req.Headers = &map[string]string{}
	}
	if *headersFile != "" {
		headers, err := readTelemetryHeaders(*headersFile)
		if err != nil {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
		req.Headers = &headers
	}
	if req.Endpoint == nil && req.Enabled == nil && req.Headers == nil && len(req.Signals) == 0 {
		printCommandValidation(os.Stderr, "nothing to change; give --endpoint, --headers-file, --no-headers, --signal, --enable or --disable\n")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	d, err := client.UpdateSandboxTelemetry(context.Background(), positional[0], req)
	if err != nil {
		return printErr("Could not change the telemetry destination", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	PrintOK(osStdout, "Changed telemetry destination %s", d.Name)
	return 0
}

func cmdSandboxTelemetryRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, sandboxTelemetryRmUsage, "sandbox-telemetry")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxTelemetry(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the telemetry destination", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted telemetry destination %s", args[0])
	}
	return 0
}

// readTelemetryHeaders reads `Name: value` lines from a file, or stdin for
// "-". Blank lines and lines starting with # are skipped. Errors name the
// line, never its text, which may be a credential.
func readTelemetryHeaders(path string) (map[string]string, error) {
	r := io.Reader(osStdin)
	if path != "-" {
		f, err := openCustomerFile(path)
		if err != nil {
			return nil, fmt.Errorf("open the headers file: %w", err)
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	headers := map[string]string{}
	sc := bufio.NewScanner(io.LimitReader(r, 64<<10))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || value == "" {
			return nil, fmt.Errorf("headers line %d is not `Name: value`", n)
		}
		if _, twice := headers[name]; twice {
			return nil, fmt.Errorf("headers line %d repeats a header", n)
		}
		headers[name] = value
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read the headers: %w", err)
	}
	if len(headers) == 0 {
		return nil, errors.New("the headers file has no headers")
	}
	return headers, nil
}
