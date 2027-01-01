package main

// `gregale agent trace` (ADR-20261228150000): traces of agents that run
// outside Gregale. A hosted run's own trace is `gregale agent run trace`.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentTraceUsage         = "usage: gregale agent trace <list|get|delete|stats|scoring|settings> [args]"
	agentTraceListUsage     = "usage: gregale agent trace list [--agent NAME] [--conversation ID] [--failed] " + agentSearchUsage + " [--limit N] [--before TRACE_ID] [--json]"
	agentTraceGetUsage      = "usage: gregale agent trace get <trace-id> [--content] [--json]"
	agentTraceDeleteUsage   = "usage: gregale agent trace delete <trace-id>"
	agentTraceStatsUsage    = "usage: gregale agent trace stats [--agent NAME] [--days N] [--json]"
	agentTraceSettingsUsage = "usage: gregale agent trace settings [--record-content on|off] [--json]"
)

func cmdAgentTrace(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case subList:
			return cmdAgentTraceList(args[1:])
		case "get":
			return cmdAgentTraceGet(args[1:])
		case "delete":
			return cmdAgentTraceDelete(args[1:])
		case "stats":
			return cmdAgentTraceStats(args[1:])
		case "scoring":
			return cmdAgentTraceScoring(args[1:])
		case "settings":
			return cmdAgentTraceSettings(args[1:])
		}
	}
	PrintUsage(os.Stderr, agentTraceUsage, "agents")
	return 1
}

func cmdAgentTraceList(args []string) int {
	var q api.AgentTraceQuery
	fs := newFlagSet("agents trace list", flag.ContinueOnError)
	fs.StringVar(&q.Agent, "agent", "", "only traces of this agent")
	fs.StringVar(&q.Conversation, "conversation", "", "only traces of this conversation")
	failed := fs.Bool("failed", false, "only failed traces")
	addAgentSearchFlags(fs, &q.AgentSearch)
	fs.IntVar(&q.Limit, "limit", 20, "how many traces to list")
	fs.StringVar(&q.Before, "before", "", "list traces older than this one")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || q.Score != "" && q.ScoreBelow == nil || q.Limit < 1 || q.Limit > api.AgentListPageMax {
		PrintUsage(os.Stderr, agentTraceListUsage, "agents")
		return 1
	}
	if *failed {
		q.Failed = failed
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListAgentTraces(context.Background(), q)
	if err != nil {
		return printErr("Could not list the traces", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Items) == 0 && (q.Agent != "" || q.Conversation != "" || q.Failed != nil || q.Before != "" || !q.AgentSearch.IsZero()) {
		_, _ = fmt.Fprintln(osStdout, "No trace matches.")
		return 0
	}
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No traces. Point your agent's OpenTelemetry exporter at "+agentTraceEndpoint(client.BaseURL()))
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TRACE\tAGENT\tSTATUS\tSTARTED\tTOOK\tMODEL CALLS\tTOOL CALLS\tERRORS\tTOKENS\tEST. COST\tLOOP")
	for _, t := range list.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%d\t%d\t%s\t%s\n", terminalSafe(t.ID), terminalSafe(orDash(t.Agent)), agentTraceStatus(t.Failed),
			t.StartedAt.UTC().Format(time.RFC3339), spanTime(t.StartedAt, t.EndedAt), t.ModelCalls, t.ToolCalls, t.Errors, t.InputTokens+t.OutputTokens,
			estimatedCost(t.EstimatedCostMillicents, int64(t.UnpricedModelCalls), int64(t.ModelCalls)), agentTraceLoop(t.Loop))
	}
	_ = tw.Flush()
	if list.NextBefore != "" {
		_, _ = fmt.Fprintf(osStdout, "\nOlder traces: --before %s\n", terminalSafe(list.NextBefore))
	}
	return 0
}

// estimatedCost is the price of model calls: a dash when none has one, and a
// plus when some have none.
func estimatedCost(millicents, unpriced, calls int64) string {
	switch {
	case unpriced >= calls:
		return "-"
	case unpriced > 0:
		return financialMoney(millicents) + "+"
	}
	return financialMoney(millicents)
}

func agentTraceLoop(l *api.AgentTraceLoop) string {
	if l == nil {
		return "-"
	}
	return fmt.Sprintf("%s x%d", terminalSafe(terminalSafeLine(l.Tool, 40)), l.Repeats)
}

func agentTraceEndpoint(base string) string {
	return strings.TrimSuffix(base, "/") + "/v1/agent-traces"
}

func agentTraceStatus(failed bool) string {
	if failed {
		return "failed"
	}
	return "ok"
}

func spanTime(start, end time.Time) string {
	took := end.Sub(start)
	if took < time.Second {
		return took.Round(time.Millisecond).String()
	}
	return took.Round(100 * time.Millisecond).String()
}

func cmdAgentTraceGet(args []string) int {
	fs := newFlagSet("agents trace get", flag.ContinueOnError)
	content := fs.Bool("content", false, "also print what each step read and wrote")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentTraceGetUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	trace, err := client.GetAgentTrace(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the trace", err)
	}
	contents := map[string]api.AgentTraceSpanContent{}
	for _, s := range trace.Spans {
		if !*content || !s.HasContent {
			continue
		}
		if contents[s.ID], err = client.GetAgentTraceSpanContent(ctx, trace.ID, s.ID); err != nil {
			return printErr("Could not read what a step read and wrote", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.AgentTraceDetail
			Contents map[string]api.AgentTraceSpanContent `json:"contents,omitempty"`
		}{trace, contents}))
	}
	printAgentTrace(osStdout, trace, contents)
	return 0
}

func printAgentTrace(w io.Writer, trace api.AgentTraceDetail, contents map[string]api.AgentTraceSpanContent) {
	_, _ = fmt.Fprintf(w, "%s  %s  %s  %s  %d input + %d output tokens\n", terminalSafe(orDash(trace.Agent)), agentTraceStatus(trace.Failed),
		trace.StartedAt.UTC().Format(time.RFC3339), spanTime(trace.StartedAt, trace.EndedAt), trace.InputTokens, trace.OutputTokens)
	if trace.ModelCalls > 0 {
		_, _ = fmt.Fprintf(w, "Estimated cost: %s, by public list prices", estimatedCost(trace.EstimatedCostMillicents, int64(trace.UnpricedModelCalls), int64(trace.ModelCalls)))
		if trace.UnpricedModelCalls > 0 {
			_, _ = fmt.Fprintf(w, "; %d of %d model calls have no known price", trace.UnpricedModelCalls, trace.ModelCalls)
		}
		_, _ = fmt.Fprintln(w)
	}
	if l := trace.Loop; l != nil {
		_, _ = fmt.Fprintf(w, "Loop: the same %d tool call(s), ending with %s, %d times in a row with the same results\n", l.Calls, terminalSafe(l.Tool), l.Repeats)
	}
	_, _ = fmt.Fprintln(w)
	depth := agentTraceDepths(trace.Spans)
	for _, s := range trace.Spans {
		indent := strings.Repeat("  ", depth[s.ID])
		line := fmt.Sprintf("%8s  %s%-5s %s  %s", "+"+spanTime(trace.StartedAt, s.StartedAt), indent, terminalSafe(s.Kind), terminalSafe(s.Name), spanTime(s.StartedAt, s.EndedAt))
		if s.InputTokens+s.OutputTokens > 0 {
			line += fmt.Sprintf("  %d+%d tokens", s.InputTokens, s.OutputTokens)
		}
		if s.EstimatedCostMillicents != nil {
			line += "  ~" + financialMoney(*s.EstimatedCostMillicents)
		}
		if s.Failed {
			line += "  FAILED"
			if s.ErrorType != "" {
				line += " " + terminalSafe(s.ErrorType)
			}
		}
		_, _ = fmt.Fprintln(w, line)
		c := contents[s.ID]
		for _, part := range []struct{ label, text string }{{"in", c.Input}, {"out", c.Output}, {"error", c.Error}} {
			if part.text != "" {
				_ = printTerminalSafeLines(w, "          "+indent+part.label+": ", part.text)
			}
		}
	}
}

// agentTraceDepths says how deep each step is. A step whose parent did not
// arrive is at the top, and a loop of parents ends at 20.
func agentTraceDepths(spans []api.AgentTraceSpan) map[string]int {
	parent := make(map[string]string, len(spans))
	for _, s := range spans {
		parent[s.ID] = s.ParentID
	}
	depth := make(map[string]int, len(spans))
	for _, s := range spans {
		for id := s.ParentID; depth[s.ID] < 20; id = parent[id] {
			if _, known := parent[id]; !known {
				break
			}
			depth[s.ID]++
		}
	}
	return depth
}

func cmdAgentTraceDelete(args []string) int {
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		PrintUsage(os.Stderr, agentTraceDeleteUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteAgentTrace(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the trace", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted trace %s", terminalSafe(args[0]))
	}
	return 0
}

func cmdAgentTraceStats(args []string) int {
	fs := newFlagSet("agents trace stats", flag.ContinueOnError)
	days := fs.Int("days", api.AgentStatsDaysDefault, "how many days to look back")
	agent := fs.String("agent", "", "only this agent, also by day")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *days < 1 || *days > api.AgentStatsDaysMax {
		PrintUsage(os.Stderr, agentTraceStatsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var stats api.AgentTraceStatsList
	if *agent == "" {
		stats, err = client.GetAgentTraceStats(context.Background(), *days)
	} else {
		stats, err = client.GetAgentTraceDailyStats(context.Background(), *agent, *days)
	}
	if err != nil {
		return printErr("Could not read the statistics", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(stats))
	}
	if len(stats.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No traces in the last %d day(s).\n", *days)
		return 0
	}
	printAgentTraceStats(stats)
	return 0
}

func printAgentTraceStats(stats api.AgentTraceStatsList) {
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "AGENT\tTRACES\tFAILED\tLOOPED\tMODEL CALLS\tTOOL CALLS\tFAILED STEPS\tINPUT TOKENS\tOUTPUT TOKENS\tEST. COST\tMEDIAN\tP95\tSCORES")
	for _, a := range stats.Items {
		var scores []string
		for _, s := range a.Scores {
			scores = append(scores, fmt.Sprintf("%s %s (%d)", terminalSafe(s.Name), scoreText(s.Average), s.Traces))
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%s\t%s\t%s\t%s\n", terminalSafe(orDash(a.Agent)), a.Traces, a.Failed, a.Loops, a.ModelCalls, a.ToolCalls, a.Errors,
			a.InputTokens, a.OutputTokens, estimatedCost(a.EstimatedCostMillicents, a.UnpricedModelCalls, a.ModelCalls), agentStatsTime(a.P50MS), agentStatsTime(a.P95MS),
			orDash(strings.Join(scores, ", ")))
	}
	_ = tw.Flush()
	printAgentDays(stats.Daily)
}

func cmdAgentTraceSettings(args []string) int {
	fs := newFlagSet("agents trace settings", flag.ContinueOnError)
	record := fs.String("record-content", "", "on or off: keep what later steps read and wrote")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *record != "" && *record != "on" && *record != "off" {
		PrintUsage(os.Stderr, agentTraceSettingsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.AgentTraceSettings
	if *record == "" {
		out, err = client.GetAgentTraceSettings(context.Background())
	} else {
		on := *record == "on"
		out, err = client.UpdateAgentTraceSettings(context.Background(), api.UpdateAgentTraceSettingsRequest{RecordContent: &on})
	}
	if err != nil {
		return printErr("Could not read or change the trace settings", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	recording := "off"
	if out.RecordContent {
		recording = "on"
	}
	_, _ = fmt.Fprintf(osStdout, "Send traces to:  %s\nRecord content:  %s\nSteps used:      %d of %d (resets %s)\n", terminalSafe(agentTraceEndpoint(client.BaseURL())), recording,
		out.Spans, out.SpansLimit, out.ResetsAt.UTC().Format(time.DateOnly))
	if out.RecordContent {
		_, _ = fmt.Fprintf(osStdout, "Recorded text:   %d of %d MB\n", out.ContentBytes>>20, out.ContentMaxBytes>>20)
	}
	if out.RefusedSpans > 0 {
		PrintWarn(osStdout, "%d step(s) were refused this month because the quota was used", out.RefusedSpans)
	}
	return 0
}
