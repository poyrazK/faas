package main

// `gregale agent context runs` (ADR-20261218233807 §4–5): list context
// runs, show a run's timeline or one turn's segments, compare two runs and
// record a run's outcome.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentContextRunsUsage = "usage: gregale agent context runs <list|show|diff|outcome> [args]"

func cmdAgentContextRuns(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentContextRunsUsage, "agent-contexts")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdAgentContextRunsList(args[1:])
	case "show":
		return cmdAgentContextRunsShow(args[1:])
	case "diff":
		return cmdAgentContextRunsDiff(args[1:])
	case "outcome":
		return cmdAgentContextRunsOutcome(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown agent context runs subcommand %q\n", args[0])
	PrintUsage(os.Stderr, agentContextRunsUsage, "agent-contexts")
	return 1
}

func cmdAgentContextRunsList(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context runs list", flag.ContinueOnError)
	limit := fs.Int("limit", 0, "most runs to show")
	before := fs.String("before", "", "the cursor a previous page printed")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 0 || *limit < 0 || *limit > api.AgentContextRunsListMax {
		PrintUsage(os.Stderr, "usage: gregale agent context runs list [--limit N] [--cursor CURSOR]", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentContextRuns(context.Background(), *before, *limit)
	if err != nil {
		return printErr("Could not list context runs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Runs) == 0 {
		printEmptyResult("context runs", "", "send X-Gregale-Context-Run: <key> on AI gateway calls")
		return 0
	}
	for _, run := range out.Runs {
		_, _ = fmt.Fprintf(osStdout, "%-40s %-10s %-24s %4d turns  %9d in  %7d out  %s  %s\n", run.Key, run.Source,
			orDash(run.Context), run.Turns, run.InputTokens, run.OutputTokens, formatMillicentsUSD(run.CostMillicents), outcomeLabel(run.Outcome))
	}
	if out.Next != "" {
		_, _ = fmt.Fprintf(os.Stderr, "more: gregale agent context runs list --cursor %s\n", out.Next)
	}
	return 0
}

func cmdAgentContextRunsShow(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context runs show", flag.ContinueOnError)
	turn := fs.Int("turn", 0, "show this turn's segments")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *turn < 0 {
		PrintUsage(os.Stderr, "usage: gregale agent context runs show <key> [--turn N]", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *turn > 0 {
		t, err := client.GetAgentContextTurn(context.Background(), positional[0], *turn)
		if err != nil {
			return printErr("Could not read the turn", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(t))
		}
		printAgentContextTurn(t)
		return 0
	}
	d, err := client.GetAgentContextRun(context.Background(), positional[0])
	if err != nil {
		return printErr("Could not read the context run", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	printAgentContextRun(d)
	return 0
}

func printAgentContextRun(d api.AgentContextRunDetail) {
	_, _ = fmt.Fprintf(osStdout, "run:      %s (%s)\ncontext:  %s\nturns:    %d, %d input tokens (%.0f%% cached), %d output, %s\noutcome:  %s\n",
		d.Key, d.Source, orDash(d.Context), d.Turns, d.InputTokens, d.CachedShare*100, d.OutputTokens, formatMillicentsUSD(d.CostMillicents), outcomeLabel(d.Outcome))
	if d.ContextChanges > 0 {
		_, _ = fmt.Fprintf(osStdout, "changes:  the run's context changed %d times\n", d.ContextChanges)
	}
	for _, w := range d.Warnings {
		_, _ = fmt.Fprintf(osStdout, "warning:  %s\n", w)
	}
	if len(d.TurnList) > 0 {
		_, _ = fmt.Fprintln(osStdout, "\n  turn  input     cached    output  segments  +added  -removed  dup tokens  model")
	}
	for _, t := range d.TurnList {
		flags := ""
		if t.OverBudget {
			flags += " over-budget"
		}
		if t.UsageUnknown {
			flags += " usage-unknown"
		}
		_, _ = fmt.Fprintf(osStdout, "  %4d  %-8d  %-8d  %-6d  %-8d  %-6d  %-8d  %-10d  %s%s\n", t.N, t.InputTokens, t.CachedInputTokens,
			t.OutputTokens, t.Segments, t.Added, t.Removed, t.DuplicateTokens, t.Model, flags)
	}
	if len(d.Events) > 0 {
		_, _ = fmt.Fprintln(osStdout, "\nevents:")
	}
	for _, e := range d.Events {
		_, _ = fmt.Fprintf(osStdout, "  %s  %-14s %s@%d %s\n", e.At.UTC().Format("15:04:05"), e.Kind, e.Package, e.Version, e.Path)
	}
	if len(d.Unread) > 0 {
		_, _ = fmt.Fprintf(osStdout, "\nnever read or injected (%d): ", len(d.Unread))
		for i, p := range d.Unread {
			if i > 0 {
				_, _ = fmt.Fprint(osStdout, ", ")
			}
			_, _ = fmt.Fprint(osStdout, p)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
}

func printAgentContextTurn(t api.AgentContextTurn) {
	kept := "text not kept (turn on request capture on the integration to keep it)"
	if t.ContentKept {
		kept = "text kept in the request capture of call " + t.CallID
	}
	_, _ = fmt.Fprintf(osStdout, "turn %d of %s: %d input tokens, %d cached, %d output, %s\n%s\n\n", t.N, t.Run, t.InputTokens,
		t.CachedInputTokens, t.OutputTokens, t.Model, kept)
	for _, seg := range t.Segments {
		printAgentContextSegment(" ", seg)
	}
	for _, seg := range t.RemovedSegments {
		printAgentContextSegment("-", seg)
	}
}

func printAgentContextSegment(mark string, seg api.AgentContextSegment) {
	label := seg.Kind
	if seg.Role != "" {
		label += ":" + seg.Role
	}
	if seg.Name != "" {
		label += " " + seg.Name
	}
	tokens := strconv.FormatInt(seg.Tokens, 10)
	if seg.Estimate {
		tokens = "~" + tokens
	}
	cached := ""
	if seg.Cached {
		cached = "cached"
	}
	_, _ = fmt.Fprintf(osStdout, "%s %-40s %9d bytes  %9s tokens  %-6s  %.12s\n", mark, label, seg.Bytes, tokens, cached, seg.Digest)
}

func cmdAgentContextRunsDiff(args []string) int {
	if len(args) != 2 {
		PrintUsage(os.Stderr, "usage: gregale agent context runs diff <key> <other-key>", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	d, err := client.DiffAgentContextRuns(context.Background(), args[0], args[1])
	if err != nil {
		return printErr("Could not compare the runs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	for _, run := range []api.AgentContextRun{d.Run, d.Against} {
		_, _ = fmt.Fprintf(osStdout, "%-40s %-24s %4d turns  %9d in  %7d out  %s  %s\n", run.Key, orDash(run.Context), run.Turns,
			run.InputTokens, run.OutputTokens, formatMillicentsUSD(run.CostMillicents), outcomeLabel(run.Outcome))
	}
	_, _ = fmt.Fprintf(osStdout, "\nlast turns: %d segments shared, %d only in %s, %d only in %s\n", d.Shared, len(d.OnlyRun), d.Run.Key,
		len(d.OnlyAgainst), d.Against.Key)
	for _, seg := range d.OnlyRun {
		printAgentContextSegment("<", seg)
	}
	for _, seg := range d.OnlyAgainst {
		printAgentContextSegment(">", seg)
	}
	return 0
}

func cmdAgentContextRunsOutcome(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context runs outcome", flag.ContinueOnError)
	score := fs.String("score", "", "a score from 0 to 1")
	note := fs.String("note", "", "a note stored with the outcome")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 {
		PrintUsage(os.Stderr, "usage: gregale agent context outcome set <key> <success|failure|abandoned> [--score S] [--note TEXT]", "agent-contexts")
		return 1
	}
	req := api.AgentContextOutcomeRequest{Result: positional[1], Note: *note}
	if *score != "" {
		v, err := strconv.ParseFloat(*score, 64)
		if err != nil || v < 0 || v > 1 {
			printCommandValidation(os.Stderr, "--score must be a number from 0 to 1, not %q\n", *score)
			return 1
		}
		req.Score = &v
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	run, err := client.SetAgentContextRunOutcome(context.Background(), positional[0], req)
	if err != nil {
		return printErr("Could not record the outcome", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(run))
	}
	PrintOK(osStdout, "Recorded %s for %s", req.Result, run.Key)
	return 0
}

func outcomeLabel(o *api.AgentContextOutcome) string {
	if o == nil {
		return "no outcome"
	}
	if o.Score != nil {
		return fmt.Sprintf("%s (%.2f)", o.Result, *o.Score)
	}
	return o.Result
}
