package main

// `gregale sandbox tool history` (ADR-20261218142233 amendment 3): the
// owner's list of a tool's calls, with their totals.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxToolHistoryUsage = "usage: gregale sandbox tool history <name> [--caller EMAIL|ORG|me] [--state STATE] [--limit N] [--cursor CURSOR]"

func cmdSandboxToolHistory(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox tool history", flag.ContinueOnError)
	var q api.ListSandboxToolCallsQuery
	fs.StringVar(&q.Caller, "caller", "", "only this grantee's calls, or me for your own")
	fs.StringVar(&q.State, "state", "", "only calls in this state")
	fs.IntVar(&q.Limit, "limit", 0, fmt.Sprintf("calls per page (default %d)", api.SandboxToolCallsPageDefault))
	fs.StringVar(&q.Cursor, "cursor", "", "the page after this cursor")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || q.Limit < 0 {
		PrintUsage(os.Stderr, sandboxToolHistoryUsage, "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxToolCalls(context.Background(), positional[0], q)
	if err != nil {
		return printErr("Could not list the sandbox tool's calls", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printSandboxToolHistory(positional[0], out)
	return 0
}

func printSandboxToolHistory(name string, out api.ListSandboxToolCallsResponse) {
	if t := out.Totals; t != nil {
		_, _ = fmt.Fprintf(osStdout, "last %d days: %d calls, %d succeeded, %d failed, %d active; average %s; charged %s\n", t.RetentionDays,
			t.Calls, t.Succeeded, t.Failed, t.Active, time.Duration(t.AverageDurationMS)*time.Millisecond,
			formatMillicents("USD", t.ChargedMillicents))
	}
	if len(out.Calls) == 0 {
		printEmptyResult("calls", "", "gregale sandbox tool call "+name+" --input-json '{}'")
		return
	}
	for _, c := range out.Calls {
		why, charge := "", ""
		if c.Error != nil {
			why = "  " + c.Error.Code
		}
		if c.Charged {
			charge = "  " + formatMillicents("USD", c.PriceMillicents)
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %s  @%-3d %-9s %-32s %8s%s%s\n", c.ID, c.CreatedAt.UTC().Format(time.RFC3339), c.Version, c.State,
			c.Caller.Label, time.Duration(c.DurationMS)*time.Millisecond, charge, why)
	}
	if out.NextCursor != "" {
		_, _ = fmt.Fprintf(osStdout, "more: add --cursor %s\n", out.NextCursor)
	}
}
