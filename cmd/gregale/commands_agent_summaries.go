package main

// `gregale agent summaries` (ADR-20270101112000): what ended runs used.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentSummariesUsage = "usage: gregale agent summaries [--kind KIND] [--name NAME] [--result RESULT] [--reason REASON] [--limit N] [--before CURSOR] [--json]"

func cmdAgentSummaries(args []string) int {
	var q api.RunSummaryQuery
	fs := newFlagSet("agents summaries", flag.ContinueOnError)
	fs.StringVar(&q.Kind, "kind", "", "only runs of this kind")
	fs.StringVar(&q.Name, "name", "", "only this agent, preset or saved job")
	fs.StringVar(&q.Result, "result", "", "only runs with this result")
	fs.StringVar(&q.FailureReason, "reason", "", "only runs that failed for this reason")
	fs.IntVar(&q.Limit, "limit", 20, "how many runs to list")
	fs.StringVar(&q.Before, "before", "", "list runs older than an earlier page")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || q.Limit < 1 || q.Limit > api.AgentListPageMax {
		PrintUsage(os.Stderr, agentSummariesUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListRunSummaries(context.Background(), q)
	if err != nil {
		return printErr("Could not list the run summaries", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No run summaries. They appear a few minutes after a run ends.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ENDED\tKIND\tNAME\tRESULT\tREASON\tTOOK\tMEMORY\tHOSTS\tID")
	for _, s := range list.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.EndedAt.UTC().Format(time.RFC3339), terminalSafe(s.Kind), terminalSafe(orDash(s.Name)),
			terminalSafe(s.Result), terminalSafe(orDash(s.FailureReason)), spanTime(s.StartedAt, s.EndedAt), summaryMemory(s), summaryCount(s.HostsReached), terminalSafe(s.ID))
	}
	_ = tw.Flush()
	if list.NextBefore != "" {
		_, _ = fmt.Fprintf(osStdout, "\nOlder runs: --before %s\n", terminalSafe(list.NextBefore))
	}
	return 0
}

// summaryMemory is a run's peak of its size, such as 410/1024 MB.
func summaryMemory(s api.RunSummary) string {
	peak, size := "-", "-"
	if s.PeakMemoryMB != nil {
		peak = strconv.FormatInt(*s.PeakMemoryMB, 10)
	}
	if s.RAMMB != nil {
		size = strconv.Itoa(*s.RAMMB)
	}
	if peak == "-" && size == "-" {
		return "-"
	}
	return peak + "/" + size + " MB"
}

func summaryCount(n *int) string {
	if n == nil {
		return "-"
	}
	return strconv.Itoa(*n)
}
