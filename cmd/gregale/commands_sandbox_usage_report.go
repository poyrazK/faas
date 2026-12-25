package main

// ADR-20261223210000: `gregale sandbox session usage --by <label>` reports the
// account's billed sandbox running time by label value (§3), and `gregale
// sandbox session preview-token create` mints a private port's preview token
// carrying the caller's own data about a user (§1).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxUsageUsage = "usage: gregale sandbox session usage <id> | gregale sandbox session usage {--by <label> | --from TIME | --to TIME}..."

func cmdSandboxSessionUsageReport(args []string) int {
	fs := newFlagSet("sandbox session usage", flag.ContinueOnError, os.Stderr)
	by := fs.String("by", "", "group the account's use by this label's values")
	fromRaw := fs.String("from", "", "start, RFC 3339 or YYYY-MM-DD (default the start of this UTC month)")
	toRaw := fs.String("to", "", "end, RFC 3339 or YYYY-MM-DD, exclusive (default now)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	// Without a flag it is a session whose ID is missing, as from an unset
	// variable, not a request for the whole account.
	if fs.NArg() != 0 || fs.NFlag() == 0 {
		PrintUsage(os.Stderr, sandboxUsageUsage, "sandbox-sessions")
		return 1
	}
	from, err := sandboxUsageTime("--from", *fromRaw)
	if err != nil {
		return printErr("Could not read sandbox usage", err)
	}
	to, err := sandboxUsageTime("--to", *toRaw)
	if err != nil {
		return printErr("Could not read sandbox usage", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	report, err := client.SandboxUsageReport(context.Background(), *by, from, to)
	if err != nil {
		return printErr("Could not read sandbox usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	printSandboxUsageReport(report)
	return 0
}

// sandboxUsageTime reads a time or a UTC day; empty is the zero time.
func sandboxUsageTime(name, raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{time.RFC3339, time.DateOnly} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%s must be an RFC 3339 time or YYYY-MM-DD", name)
}

func printSandboxUsageReport(r api.SandboxUsageReport) {
	_, _ = fmt.Fprintf(osStdout, "%s to %s\n", r.From.Format(time.RFC3339), r.To.Format(time.RFC3339))
	line := func(name string, t api.SandboxUsageTotal) {
		_, _ = fmt.Fprintf(osStdout, "%-32s %14.4f %10d %12s\n", name, t.GBHours, t.Sessions, formatOverageUSD(t.ValueMillicents))
	}
	head := "TOTAL"
	if r.GroupBy != "" {
		head = oneLine(r.GroupBy)
	}
	_, _ = fmt.Fprintf(osStdout, "%-32s %14s %10s %12s\n", head, "GB-HOURS", "SESSIONS", "VALUE")
	for _, g := range r.Groups {
		name := oneLine(g.Value)
		if g.Unlabelled {
			name = "(no label)"
		} else if name == "" {
			name = "(empty)"
		}
		line(name, g.SandboxUsageTotal)
	}
	if r.GroupsOmitted > 0 {
		_, _ = fmt.Fprintf(osStdout, "... %d more values, counted in the total\n", r.GroupsOmitted)
	}
	line("total", r.SandboxUsageTotal)
	_, _ = fmt.Fprintf(osStdout, "Value is at %s/GB-hour, before your plan's included GB-hours.\n", formatOverageUSD(r.RateMillicentsPerGBHour))
}

func cmdSandboxSessionPreviewToken(args []string) int {
	fs := newFlagSet("sandbox session preview-token create", flag.ContinueOnError, os.Stderr)
	userData := fs.String("user-data", "", "JSON object the port's app reads from the Gregale-Preview-User-Data header")
	ttl := fs.Duration("ttl", 0, "how long the token lasts, at most 1h (default 1h)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	positional := fs.Args()
	if len(positional) != 2 {
		PrintUsage(os.Stderr, "usage: gregale sandbox session preview-token create <id> <port> [--user-data JSON] [--ttl DURATION]", "sandbox-sessions")
		return 1
	}
	port, req, err := sandboxPreviewTokenRequest(positional[1], *userData, *ttl)
	if err != nil {
		return printErr("Could not mint a preview token", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	token, err := client.CreateSandboxPreviewToken(context.Background(), positional[0], port, req)
	if err != nil {
		return printErr("Could not mint a preview token", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(token))
	}
	_, _ = fmt.Fprintf(osStdout, "open:    %s\ntoken:   %s\nexpires: %s\n", token.OpenURL, token.Token, token.ExpiresAt.UTC().Format(time.RFC3339))
	return 0
}

func sandboxPreviewTokenRequest(rawPort, userData string, ttl time.Duration) (int, api.CreateSandboxPreviewTokenRequest, error) {
	var req api.CreateSandboxPreviewTokenRequest
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return 0, req, errors.New("the port must be 1-65535")
	}
	if ttl < 0 || ttl%time.Second != 0 {
		return 0, req, errors.New("--ttl must be whole seconds")
	}
	if userData != "" {
		if !json.Valid([]byte(userData)) {
			return 0, req, errors.New("--user-data must be a JSON object")
		}
		req.UserData = json.RawMessage(userData)
	}
	req.TTLSeconds = int(ttl / time.Second)
	return port, req, nil
}
