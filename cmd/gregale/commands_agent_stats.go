package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentStatsUsage = "usage: gregale agent stats <name> [--days N] [--daily] [--json]"

// cmdAgentStats compares an agent's versions (ADR-20261222121500 amendment 3).
func cmdAgentStats(args []string) int {
	fs := newFlagSet("agents stats", flag.ContinueOnError)
	days := fs.Int("days", api.AgentStatsDaysDefault, "how many days to look back")
	daily := fs.Bool("daily", false, "also show each day")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" || *days < 1 || *days > api.AgentStatsDaysMax {
		PrintUsage(os.Stderr, agentStatsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	read := client.GetAgentStats
	if *daily {
		read = client.GetAgentDailyStats
	}
	stats, err := read(context.Background(), fs.Arg(0), *days)
	if err != nil {
		return printErr("Could not read the agent's statistics", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(stats))
	}
	if stats.Runs == 0 {
		_, _ = fmt.Fprintf(osStdout, "No run of %s finished in the last %d day(s).\n", terminalSafe(fs.Arg(0)), *days)
		return 0
	}
	printAgentStats(stats)
	printAgentDays(stats.Daily)
	return 0
}

func printAgentStats(stats api.AgentStats) {
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "VERSION\tRUNS\tSUCCESS\tFAILED\tLOOPED\tSPEND PER SUCCESS\tMEDIAN\tP95")
	for _, v := range stats.Versions {
		success, spend := "-", "-"
		if percent, ok := v.SuccessPercent(); ok {
			success = fmt.Sprintf("%d%%", percent)
		}
		if each, ok := v.SpendPerSuccess(); ok {
			spend = financialMoney(each)
		}
		_, _ = fmt.Fprintf(tw, "%d\t%d\t%s\t%d\t%d\t%s\t%s\t%s\n", v.Version, v.Runs, success, v.Failed, v.Looped, spend, agentStatsTime(v.P50MS), agentStatsTime(v.P95MS))
	}
	_ = tw.Flush()
	printAgentPresetStats(stats.Presets)
	printAgentScoreStats(stats.Scores)
	if len(stats.Tools) == 0 {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "\nTools in the latest %d run(s)\n", stats.ToolRuns)
	tw = tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TOOL\tWHERE\tCALLS\tFAILED")
	for _, tool := range stats.Tools {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\n", terminalSafe(terminalSafeLine(tool.Name, 60)), terminalSafe(tool.Where), tool.Calls, tool.Failed)
	}
	_ = tw.Flush()
}

// printAgentPresetStats compares the presets that fan-outs tried.
func printAgentPresetStats(presets []api.AgentPresetStats) {
	if len(presets) == 0 {
		return
	}
	_, _ = fmt.Fprintln(osStdout, "\nPresets in runs with several tries")
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PRESET\tTRIES\tPASSED\tWON\tSPEND PER PASS\tMEDIAN")
	for _, p := range presets {
		passed, spend := "-", "-"
		if percent, ok := p.PassPercent(); ok {
			passed = fmt.Sprintf("%d%%", percent)
		}
		if each, ok := p.SpendPerPass(); ok {
			spend = financialMoney(each)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%d of %d runs\t%s\t%s\n", terminalSafe(cmp.Or(p.Preset, "own image")), p.Tries, passed, p.Won, p.Runs, spend, agentStatsTime(p.P50MS))
	}
	_ = tw.Flush()
}

func printAgentScoreStats(scores []api.AgentScoreStats) {
	if len(scores) == 0 {
		return
	}
	_, _ = fmt.Fprintln(osStdout, "\nScores, from 0 to 1")
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "VERSION\tSCORE\tAVERAGE\tSCORED RUNS")
	for _, s := range scores {
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%d\n", s.Version, terminalSafe(s.Name), scoreText(s.Average), s.Runs)
	}
	_ = tw.Flush()
}

func agentStatsTime(ms int64) string {
	return (time.Duration(ms) * time.Millisecond).Round(100 * time.Millisecond).String()
}

// printAgentDays shows how an agent did each day, oldest first. A day's scores
// are of the runs that someone or a model scored.
func printAgentDays(days []api.AgentDayStats) {
	if len(days) == 0 {
		return
	}
	_, _ = fmt.Fprintln(osStdout, "\nBy day, UTC")
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "DAY\tRUNS\tSUCCESS\tFAILED\tLOOPED\tCOST\tMEDIAN\tP95\tSCORES")
	for _, d := range days {
		success := "-"
		if percent, ok := (api.AgentVersionStats{Succeeded: d.Succeeded, Failed: d.Failed}).SuccessPercent(); ok {
			success = fmt.Sprintf("%d%%", percent)
		}
		var scores []string
		for _, s := range d.Scores {
			scores = append(scores, terminalSafe(s.Name)+" "+scoreText(s.Average))
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n", terminalSafe(d.Day), d.Runs, success, d.Failed, d.Looped, financialMoney(d.CostMillicents),
			agentStatsTime(d.P50MS), agentStatsTime(d.P95MS), orDash(strings.Join(scores, ", ")))
	}
	_ = tw.Flush()
}
