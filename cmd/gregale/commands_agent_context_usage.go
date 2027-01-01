package main

// `gregale agent package usage` (ADR-20261218233807 amendment 14): which
// files of a package version its runs used, and what they cost.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentContextUsageUsage = "usage: gregale agent package usage <name> [--version N] [--days N]"

func cmdAgentContextUsage(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent package usage", flag.ContinueOnError)
	version := fs.String("version", "", "version number, or live (default)")
	days := fs.Int("days", 0, "how many days back (default: as long as runs are kept)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *days < 0 {
		PrintUsage(os.Stderr, agentContextUsageUsage, "agent-contexts")
		return 1
	}
	v, err := parseAgentContextVersion(*version)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.GetAgentContextUsage(context.Background(), positional[0], v, *days)
	if err != nil {
		return printErr("Could not report the package's usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printAgentContextUsage(out)
	return 0
}

func printAgentContextUsage(u api.AgentContextUsage) {
	_, _ = fmt.Fprintf(osStdout, "%s@%d: %d runs since %s, %s succeeded (%d reported an outcome), %d tokens, %s\n", u.Package, u.Version, u.Runs,
		u.Since.Local().Format("2006-01-02"), usageRate(u.SuccessRate), u.RunsWithOutcome, u.Tokens, formatMillicentsUSD(u.CostMillicents))
	if u.RunsTruncated {
		_, _ = fmt.Fprintf(osStdout, "  only the newest %d runs are counted; use --days for a shorter time\n", u.Runs)
	}
	if u.Runs == 0 {
		return
	}
	_, _ = fmt.Fprintln(osStdout)
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "FILE\tTOKENS\tRUNS\tINJECTED\tREAD\tTOKENS SENT\tSUCCESS WITH\tWITHOUT\tFINDING")
	for _, f := range u.Files {
		_, _ = fmt.Fprintf(tw, "%s@%d/%s\t%d\t%d\t%d\t%d\t%d\t%s\t%s\t%s\n", f.Package, f.Version, f.Path, f.Tokens, f.Runs, f.RunsInjected, f.RunsRead,
			f.TokensSent, usageRate(f.SuccessRateUsed), usageRate(f.SuccessRateUnused), usageFinding(f))
	}
	_ = tw.Flush()
	if slices.ContainsFunc(u.Files, func(f api.AgentContextFileUsage) bool { return f.Finding == api.AgentContextUsageUnused }) {
		_, _ = fmt.Fprintln(osStdout, "\nReads from a /context drive are not seen: if your agents use one, a file shown as unused may be in use.")
	}
	if len(u.Unanswered) > 0 {
		_, _ = fmt.Fprintln(osStdout, "\nAsked and not answered (gregale agent context needs list):")
		for _, n := range u.Unanswered {
			_, _ = fmt.Fprintf(osStdout, "  %s: %d times in %d runs\n", n.Topic, n.Count, n.Runs)
		}
	}
}

func usageRate(r *float64) string {
	if r == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", *r*100)
}

func usageFinding(f api.AgentContextFileUsage) string {
	switch f.Finding {
	case api.AgentContextUsageUnused:
		return "no run used it"
	case api.AgentContextUsagePin:
		return "most runs read it: consider pinning it"
	case api.AgentContextUsageLarge:
		if !f.Pinned {
			return "large, and sent with every call it joins"
		}
		return "large, and sent with every call"
	}
	return f.Finding
}
