package main

// `gregale agent failure list` (dispatched as `agents failures`;
// ADR-20261224201600): an agent's failed runs, grouped by how they failed,
// and explanations of a group.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentFailuresUsage            = "usage: gregale agent failure list <agent> [--days N] [--json]"
	agentFailureExplainUsage      = "usage: gregale agent failure explain <agent> <group> [--integration UUID] [--wait] [--json]"
	agentFailureExplanationsUsage = "usage: gregale agent failure explanation list <agent> <group> [--json]"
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
	_, _ = fmt.Fprintln(tw, "\nGROUP\tRUNS\tSTATUS\tFAILURE\tTOOL\tVERSIONS\tLAST SEEN\tNEWEST RUN\tMESSAGE")
	for _, g := range out.Groups {
		newest := ""
		if len(g.RunIDs) > 0 {
			newest = g.RunIDs[0]
		}
		// Messages and tool names can hold agent text: one line, no escapes.
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(g.ID), g.Runs, terminalSafe(g.Status), terminalSafe(agentFailureKind(g)),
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

func cmdAgentFailureExplain(args []string) int {
	fs := newFlagSet("agents failures-explain", flag.ContinueOnError)
	integration := fs.String("integration", "", "AI integration UUID; needed when the account has several")
	wait := fs.Bool("wait", false, "wait for the answer")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 {
		PrintUsage(os.Stderr, agentFailureExplainUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, agent, group := context.Background(), fs.Arg(0), fs.Arg(1)
	out, err := client.ExplainAgentFailure(ctx, agent, group, api.ExplainAgentFailureRequest{IntegrationID: *integration})
	if err != nil {
		return printErr("Could not explain the failure", err)
	}
	if *wait {
		if out, err = waitAgentFailureExplanation(ctx, client, agent, group, out); err != nil {
			return printErr("Could not read the explanation", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	renderAgentFailureExplanation(osStdout, out)
	if !agentFailureExplanationEnded(out) {
		_, _ = fmt.Fprintf(osStdout, "\nRead the answer: gregale agent failure explanation list %s %s\n", terminalSafe(agent), terminalSafe(group))
	}
	if out.State == api.IssueExplanationFailed {
		return 1
	}
	return 0
}

func cmdAgentFailureExplanations(args []string) int {
	fs := newFlagSet("agents failures-explanations", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 {
		PrintUsage(os.Stderr, agentFailureExplanationsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentFailureExplanations(context.Background(), fs.Arg(0), fs.Arg(1))
	if err != nil {
		return printErr("Could not list explanations", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No explanations yet. Start one: gregale agent failure explain %s %s\n", terminalSafe(fs.Arg(0)), terminalSafe(fs.Arg(1)))
	}
	for _, e := range out.Items {
		renderAgentFailureExplanation(osStdout, e)
	}
	return 0
}

func agentFailureExplanationEnded(e api.AgentFailureExplanation) bool {
	return e.State != api.IssueExplanationQueued && e.State != api.IssueExplanationRunning
}

func waitAgentFailureExplanation(ctx context.Context, c *api.Client, agent, group string, e api.AgentFailureExplanation) (api.AgentFailureExplanation, error) {
	ctx, cancel := context.WithTimeout(ctx, issueExplainWait)
	defer cancel()
	tick := time.NewTicker(issueExplainPoll)
	defer tick.Stop()
	_, _ = fmt.Fprintf(os.Stderr, "Explaining the failure (run %s)...\n", terminalSafe(e.ID))
	for !agentFailureExplanationEnded(e) {
		select {
		case <-ctx.Done():
			return e, errors.New("the explanation is still running; read it later with agent failure explanation list")
		case <-tick.C:
		}
		list, err := c.ListAgentFailureExplanations(ctx, agent, group)
		if err != nil {
			// The run goes on without this command.
			if retryableRolloutPoll(err) {
				continue
			}
			return e, err
		}
		for _, next := range list.Items {
			if next.ID == e.ID {
				e = next
			}
		}
	}
	return e, nil
}

func renderAgentFailureExplanation(w io.Writer, e api.AgentFailureExplanation) {
	_, _ = fmt.Fprintf(w, "Explanation %s (%s, %s)\n", terminalSafe(e.ID), terminalSafe(e.State), e.RequestedAt.UTC().Format(time.RFC3339))
	if e.Failure != nil {
		_, _ = fmt.Fprintf(w, "  Failed:      %s: %s\n", terminalSafe(e.Failure.Code), terminalSafe(e.Failure.Message))
	}
	a := e.Answer
	if a == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "  Confidence:  %s\n", terminalSafe(a.Confidence))
	if e.MetadataOnly {
		_, _ = fmt.Fprintln(w, "  Based on:    outcomes and tool names only; the runs recorded no content")
	}
	_, _ = fmt.Fprintln(w)
	printExplanationText(w, "", a.Summary)
	_, _ = fmt.Fprintln(w, "\nCause")
	printExplanationText(w, "  ", a.Cause)
	_, _ = fmt.Fprintln(w, "\nEvidence")
	for _, item := range a.Evidence {
		printExplanationText(w, "  - ", item.Reference+": "+item.Detail)
	}
	for _, list := range []struct {
		title string
		items []string
	}{{"Next steps", a.NextSteps}, {"Not known", a.Unknowns}} {
		if len(list.items) == 0 {
			continue
		}
		_, _ = fmt.Fprintf(w, "\n%s\n", list.title)
		for _, item := range list.items {
			printExplanationText(w, "  - ", item)
		}
	}
	if a.SuggestedPrompt != "" {
		_, _ = fmt.Fprintln(w, "\nSuggested prompt (not applied)")
		printExplanationText(w, "  ", a.SuggestedPrompt)
	}
	_, _ = fmt.Fprintln(w, "\nA model wrote this from the failed runs. Check it before you act on it.")
	if e.UntrustedSamples {
		_, _ = fmt.Fprintln(w, "Some of those runs read outside content, which can have shaped this answer and the suggested prompt.")
	}
}
