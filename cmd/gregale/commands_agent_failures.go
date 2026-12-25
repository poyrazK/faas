package main

// `gregale agent failure list` (dispatched as `agents failures`;
// ADR-20261224201600): an agent's failed runs, grouped by how they failed.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentFailuresUsage = "usage: gregale agent failure list <agent> [--days N] [--json]"
	// agentFailureMessageWidth keeps a group on one terminal line.
	agentFailureMessageWidth = 60
)

func cmdAgentFailures(args []string) int {
	fs := newFlagSet("agents failures", flag.ContinueOnError)
	days := fs.Int("days", api.AgentInsightDaysDefault, "days to look back")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentFailuresUsage, "agents")
		return 1
	}
	if *days < 1 || *days > api.AgentInsightDaysMax {
		return printErr("Invalid --days", fmt.Errorf("it must be between 1 and %d", api.AgentInsightDaysMax))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentFailures(context.Background(), fs.Arg(0), *days)
	if err != nil {
		return printErr("Could not list the agent's failures", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printAgentFailures(out)
	return 0
}

func printAgentFailures(out api.AgentRunFailures) {
	_, _ = fmt.Fprintf(osStdout, "%s: %d of %d finished runs failed in the last %d days.\n", terminalSafe(out.Agent), out.FailedRuns, out.FinishedRuns, out.Days)
	if len(out.Groups) == 0 {
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "\nRUNS\tSTATUS\tFAILURE\tTOOL\tVERSIONS\tLAST SEEN\tNEWEST RUN\tMESSAGE")
	for _, g := range out.Groups {
		newest := ""
		if len(g.RunIDs) > 0 {
			newest = g.RunIDs[0]
		}
		// Messages and tool names can hold agent text: one line, no escapes.
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", g.Runs, terminalSafe(g.Status), terminalSafe(agentFailureKind(g)),
			terminalSafe(terminalSafeLine(agentFailureTool(g), 40)), agentFailureVersions(g), g.LastSeenAt.UTC().Format(time.RFC3339),
			terminalSafe(newest), terminalSafe(terminalSafeLine(g.Message, agentFailureMessageWidth)))
	}
	_ = tw.Flush()
	if out.GroupedRuns < out.FailedRuns {
		_, _ = fmt.Fprintf(osStdout, "\nThe groups cover %d of the %d failed runs.\n", out.GroupedRuns, out.FailedRuns)
	}
}

func agentFailureKind(g api.AgentRunFailureGroup) string {
	kind := g.OutcomeCode
	if kind == "" {
		kind = g.State
	}
	if g.ExitCode != nil {
		kind += fmt.Sprintf(" (exit %d)", *g.ExitCode)
	}
	return kind
}

func agentFailureTool(g api.AgentRunFailureGroup) string {
	if g.Tool == "" {
		return "-"
	}
	return g.Tool + " " + g.ToolStatus
}

func agentFailureVersions(g api.AgentRunFailureGroup) string {
	if g.FirstVersion == g.LastVersion {
		return fmt.Sprint(g.LastVersion)
	}
	return fmt.Sprintf("%d-%d", g.FirstVersion, g.LastVersion)
}
