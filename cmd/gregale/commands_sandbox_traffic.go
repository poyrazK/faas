package main

// `gregale sandbox session traffic list` and `network suggest`
// (ADR-20261228185458): what a session connected to, what it was refused,
// and the allow rules that would cover what it reached.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxSessionTrafficUsage = "usage: gregale sandbox session traffic list <id> [--refusals] [--limit N] [--cursor CURSOR]"
	sandboxSessionSuggestUsage = "usage: gregale sandbox session network suggest <id>"
)

func cmdSandboxSessionTraffic(args []string) int {
	flags, positional := splitArgsForFlags(args, "refusals")
	fs := newFlagSet("sandbox session traffic", flag.ContinueOnError)
	refusals := fs.Bool("refusals", false, "list each refused connection and lookup with its reason")
	limit := fs.Int("limit", 0, "the most entries in the page")
	cursor := fs.String("cursor", "", "the page after this cursor")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *limit < 0 {
		PrintUsage(os.Stderr, sandboxSessionTrafficUsage, "sandbox-sessions")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *refusals {
		out, err := client.GetSandboxTrafficRefusals(context.Background(), positional[0], *cursor, *limit)
		if err != nil {
			return printErr("Could not list the session's refused connections", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		printSandboxRefusals(out)
		return 0
	}
	out, err := client.GetSandboxTraffic(context.Background(), positional[0], *cursor, *limit)
	if err != nil {
		return printErr("Could not list the session's traffic", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printSandboxTraffic(out)
	return 0
}

func printSandboxTraffic(out api.SandboxTraffic) {
	if len(out.Traffic) == 0 {
		printEmptyResult("connections", "", "")
		return
	}
	for _, e := range out.Traffic {
		result := e.Result
		if e.WouldRefuse {
			result += " (would refuse)"
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %-48s %5d  up %-10s down %-10s %s\n", e.Minute.UTC().Format(time.RFC3339),
			sandboxDestinationText(e.Host, e.Port, e.Protocol), e.Connections, formatIECBytes(e.BytesUp), formatIECBytes(e.BytesDown), result)
	}
	printNextCursor(out.NextCursor)
}

func printSandboxRefusals(out api.SandboxTrafficRefusals) {
	if len(out.Refusals) == 0 {
		printEmptyResult("refused connections", "", "")
		return
	}
	for _, r := range out.Refusals {
		destination := "(no hostname)"
		if r.Host != "" {
			destination = sandboxDestinationText(r.Host, r.Port, r.Protocol)
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %-48s %s\n", r.At.UTC().Format(time.RFC3339), destination, r.Reason)
	}
	printNextCursor(out.NextCursor)
}

func printNextCursor(cursor string) {
	if cursor != "" {
		_, _ = fmt.Fprintf(osStdout, "more: add --cursor %s\n", cursor)
	}
}

// sandboxDestinationText is HOST:PORT, with /udp for UDP. Port 0 is a
// lookup, and an empty host stands for the hosts not named one by one.
func sandboxDestinationText(host string, port int, protocol string) string {
	if host == "" {
		return "(other hosts)"
	}
	if port != 0 {
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		host += ":" + strconv.Itoa(port)
	}
	if protocol == "udp" {
		host += "/udp"
	}
	return host
}

func cmdSandboxSessionNetworkSuggest(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		PrintUsage(os.Stderr, sandboxSessionSuggestUsage, "sandbox-sessions")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.GetSandboxEgressSuggestion(context.Background(), args[0])
	if err != nil {
		return printErr("Could not suggest rules for the sandbox session", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printSandboxSuggestion(out)
	return 0
}

func printSandboxSuggestion(out api.SandboxEgressSuggestion) {
	if len(out.Allow) == 0 {
		printEmptyResult("destinations", "", "")
		return
	}
	_, _ = fmt.Fprintln(osStdout, "Reached:")
	for _, d := range out.Destinations {
		note := ""
		if d.WouldRefuse {
			note = "  would refuse"
		}
		_, _ = fmt.Fprintf(osStdout, "  %-48s %5d  up %-10s down %s%s\n", sandboxDestinationText(d.Host, d.Port, d.Protocol),
			d.Connections, formatIECBytes(d.BytesUp), formatIECBytes(d.BytesDown), note)
	}
	if out.Widened {
		_, _ = fmt.Fprintln(osStdout, "\nNames were joined under their domain to fit the rule limit.")
	}
	if out.Incomplete {
		_, _ = fmt.Fprintln(osStdout, "\nThe rules do not cover every destination.")
	}
	_, _ = fmt.Fprintf(osStdout, "\nRead the list, then try it without enforcing it:\n  gregale sandbox session network update %s --allow %s --report-only\n",
		out.SandboxID, strings.Join(out.Allow, " --allow "))
}
