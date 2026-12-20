package main

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

const mcpActivityUsage = "usage: gregale mcp connection activity <id> | --self [--org SLUG] [--run RUN_ID] [--before CURSOR] [--limit N] [--json]"

// cmdMCPConnectionActivity lists an agent's write requests of the last 7 days
// (ADR-20261107220000), newest first.
func cmdMCPConnectionActivity(args []string) int {
	fs := newFlagSet("mcp-connections-activity", flag.ContinueOnError)
	self := fs.Bool("self", false, "the calling agent's own activity (with its agent key)")
	org := fs.String("org", "", "an agent acting in this organization, for its owners and admins")
	before := fs.String("before", "", "cursor printed by an earlier page")
	limit := fs.Int("limit", 0, fmt.Sprintf("rows per page, 1 to %d (default %d)", api.MaxAgentActivityPage, api.DefaultAgentActivityPage))
	run := fs.Int64("run", 0, "only the requests of this keyless CI run: the GitHub Actions run ID")
	flags, positional := splitArgsForFlags(args, "self")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	id := ""
	switch {
	case *self && (len(positional) != 0 || *org != ""):
		return printErr("Agent activity", errors.New("--self takes no id and no --org; "+mcpActivityUsage))
	case *self:
		id = "self"
	case len(positional) == 1:
		id = positional[0]
	default:
		return printErr("Agent activity", errors.New("name one connection id, or --self; "+mcpActivityUsage))
	}
	if *limit < 0 || *limit > api.MaxAgentActivityPage {
		return printErr("Agent activity", fmt.Errorf("--limit must be between 1 and %d", api.MaxAgentActivityPage))
	}
	if *run < 0 {
		return printErr("Agent activity", errors.New("--run must be a GitHub Actions run ID"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.AgentActivityResponse
	if *org != "" {
		out, err = client.OrgAgentConnectionActivity(context.Background(), *org, id, *before, *limit, *run)
	} else {
		out, err = client.AgentConnectionActivity(context.Background(), id, *before, *limit, *run)
	}
	if err != nil {
		return printErr("Could not read the agent's activity", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printAgentActivity(out, *run)
	return 0
}

func printAgentActivity(out api.AgentActivityResponse, run int64) {
	if len(out.Activity) == 0 {
		if run > 0 {
			_, _ = fmt.Fprintf(osStdout, "No write requests from run %d in the last 7 days.\n", run)
			return
		}
		_, _ = fmt.Fprintln(osStdout, "No write requests in the last 7 days.")
		return
	}
	_, _ = fmt.Fprintf(osStdout, "%-20s  %-6s  %-6s  %-36s  %-14s  %s\n", "TIME", "METHOD", "STATUS", "APPROVAL", "RUN", "PATH")
	for _, e := range out.Activity {
		approval := e.ApprovalID
		if approval == "" {
			approval = "-"
		}
		runCol := "-"
		if e.Run != nil {
			// The keyless CI run that made it (ADR-20261211105719 am. 2).
			runCol = fmt.Sprintf("%d/%d", e.Run.RunID, e.Run.RunAttempt)
		}
		_, _ = fmt.Fprintf(osStdout, "%-20s  %-6s  %-6d  %-36s  %-14s  %s\n", oneLine(e.CreatedAt), e.Method, e.Status, approval, runCol, oneLine(e.Path))
		if e.Reason != "" {
			// The agent's own words, quoted so they cannot pass for a row.
			_, _ = fmt.Fprintf(osStdout, "%-20s  reason: %q\n", "", oneLine(e.Reason))
		}
		if e.Run != nil {
			_, _ = fmt.Fprintf(osStdout, "%-20s  run: %s @ %s  %s\n", "", oneLine(e.Run.Repository), shortSHA(oneLine(e.Run.SHA)), oneLine(e.Run.URL))
		}
	}
	if out.NextBefore != "" {
		next := "More: gregale mcp connection activity ... --cursor " + out.NextBefore
		if run > 0 {
			next += fmt.Sprintf(" --run %d", run)
		}
		_, _ = fmt.Fprintln(osStdout, next)
	}
}
