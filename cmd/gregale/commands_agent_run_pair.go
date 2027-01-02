// adr: 20261224211500
package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/agentrewind"
)

// compareAgentRunPair shows how the run after differs from the run before.
func compareAgentRunPair(ctx context.Context, client *Client, before, after string) int {
	c, err := agentrewind.Compare(ctx, client, before, after)
	if err != nil {
		return printErr("Could not compare the runs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(c))
	}
	printAgentRunPair(osStdout, c)
	return 0
}

// printAgentRunPair prints what each run used, and then what differs in what
// they left. Everything but the numbers is text that agents wrote.
func printAgentRunPair(w io.Writer, c agentrewind.Comparison) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "\tRUN\tVERSION\tSTATE\tOUTCOME\tCHECKS\tTOOK\tSPEND\tMODEL CALLS\tTOOL CALLS")
	row := func(name string, s agentrewind.Side) {
		calls := fmt.Sprint(s.ModelCalls)
		if s.RefusedModelCalls > 0 {
			calls += fmt.Sprintf(" (+%d refused)", s.RefusedModelCalls)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\t%d\n", name, terminalSafe(s.RunID), s.AgentVersion, dash(s.State), dash(s.OutcomeCode),
			dash(s.OutcomeCheckStatus), dash(s.Took), financialMoney(s.ModelSpendMillicents), calls, s.ToolCalls)
	}
	row("before", c.Before)
	row("after", c.After)
	_ = tw.Flush()
	if c.FromStep != nil {
		_, _ = fmt.Fprintf(w, "\nThe second run went back to step %d of the first.", *c.FromStep)
		if r := c.BeforeFromStep; r != nil {
			_, _ = fmt.Fprintf(w, " From there the first took %s, %s and %d model calls.", r.Took, financialMoney(r.ModelSpendMillicents), r.ModelCalls)
		}
		_, _ = fmt.Fprintln(w)
	}
	_, _ = fmt.Fprintln(w, "\nresult.json")
	if len(c.Result) == 0 {
		_, _ = fmt.Fprintln(w, "  same")
	}
	for i, change := range c.Result {
		if i == agentReplayShown {
			_, _ = fmt.Fprintf(w, "  and %d more; --json lists them\n", len(c.Result)-i)
			break
		}
		pointer := change.Pointer
		if pointer == "" {
			pointer = "(all)"
		}
		_, _ = fmt.Fprintf(w, "  %s: %s -> %s\n", terminalSafe(terminalSafeLine(pointer, 80)), replayValue(change.Before), replayValue(change.After))
	}
	printComparedFiles(w, "output files", c.Files)
	printComparedFiles(w, "changed paths", c.Paths)
	if c.PathsError != "" {
		_, _ = fmt.Fprintf(w, "changed paths: %s\n", terminalSafe(terminalSafeLine(c.PathsError, agentRunCompareWidth)))
	}
	if c.Continued && len(c.Files) > 0 {
		_, _ = fmt.Fprintln(w, "A file only the first run has was not deleted: a run that continues another returns what it wrote or changed.")
	}
}

func printComparedFiles(w io.Writer, title string, files []agentrewind.File) {
	if len(files) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, title)
	for _, kind := range [][2]string{{agentrewind.FileChanged, "differ"}, {agentrewind.FileOnlyBefore, "only in the first"},
		{agentrewind.FileOnlyAfter, "only in the second"}, {agentrewind.FileSame, "same"}} {
		var names []string
		for _, f := range files {
			if f.Change == kind[0] {
				names = append(names, f.Name)
			}
		}
		if len(names) > 0 {
			_, _ = fmt.Fprintf(w, "  %s: %s\n", kind[1], terminalSafe(terminalSafeLine(strings.TrimSpace(firstNames(names)), agentRunCompareWidth)))
		}
	}
}
