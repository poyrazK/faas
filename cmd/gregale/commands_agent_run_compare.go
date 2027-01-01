// adr: 20261224162000
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/agentrewind"
	"github.com/onebox-faas/faas/pkg/agenttries"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentRunCompareUsage = "usage: gregale agent run compare <run-id> [<other-run-id>] [--json]"
	agentRunChooseUsage  = "usage: gregale agent run choose <run-id> <try> [--deliver] [--json]"
	// agentRunCompareWidth and agentRunCompareNames keep one try readable.
	agentRunCompareWidth = 400
	agentRunCompareNames = 10
)

func cmdAgentRunCompare(args []string) int {
	fs := newFlagSet("agents runs compare", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() < 1 || fs.NArg() > 2 || fs.Arg(0) == "" || fs.NArg() == 2 && fs.Arg(1) == "" {
		PrintUsage(os.Stderr, agentRunCompareUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if fs.NArg() == 2 {
		return compareAgentRunPair(ctx, client, fs.Arg(0), fs.Arg(1))
	}
	run, err := client.GetAgentRun(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the run", err)
	}
	if run.Fanout == nil && run.ContinuedFrom != "" {
		return compareAgentRunPair(ctx, client, run.ContinuedFrom, run.ID)
	}
	if run.Fanout == nil && run.FanoutMember == nil {
		return printErr("Could not compare the run", agentrewind.ErrNothingToCompare)
	}
	if err := agenttries.Check(run); err != nil {
		return printErr("Could not read the run", err)
	}
	tries, err := agenttries.Read(ctx, client, run)
	if err != nil {
		return printErr("Could not compare the tries", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			Run   api.AgentRun     `json:"run"`
			Tries []agenttries.Try `json:"tries"`
		}{run, tries}))
	}
	printAgentRunTries(osStdout, run, tries)
	return 0
}

func fannedOutRun(ctx context.Context, client *Client, id string) (api.AgentRun, error) {
	run, err := client.GetAgentRun(ctx, id)
	if err == nil {
		err = agenttries.Check(run)
	}
	return run, err
}

// printAgentRunTries prints a table and then what each try left. Everything
// but the numbers is text that agents wrote.
func printAgentRunTries(w io.Writer, run api.AgentRun, tries []agenttries.Try) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TRY\tPRESET\tSTATE\tVERDICT\tTOOK\tSPEND\tMODEL CALLS\tRUN")
	for _, t := range tries {
		mark := ""
		if t.Winner {
			mark = "*"
		}
		_, _ = fmt.Fprintf(tw, "%d%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", t.Try, mark, dash(t.Preset), dash(t.State), dash(t.Verdict), dash(t.Took),
			financialMoney(t.ModelSpendMillicents), t.ModelCalls, terminalSafe(t.RunID))
	}
	_ = tw.Flush()
	for _, t := range tries {
		_, _ = fmt.Fprintf(w, "\nTry %d\n", t.Try)
		line := func(name, value string) {
			if value != "" {
				_, _ = fmt.Fprintf(w, "  %s: %s\n", name, terminalSafe(terminalSafeLine(value, agentRunCompareWidth)))
			}
		}
		line("reason", t.Reason)
		line("result", string(t.Result))
		line("changed", changedPaths(t.Changes))
		line("changed", t.ChangesError)
		line("files", fileNames(t.Files))
		line("test run", t.TestRunID)
	}
	_, _ = fmt.Fprintln(w)
	if f := run.Fanout; f.WinnerRunID != "" {
		_, _ = fmt.Fprintf(w, "* won, picked by %s", terminalSafe(f.PickedBy))
		if f.Reason != "" {
			_, _ = fmt.Fprintf(w, ": %s", terminalSafe(terminalSafeLine(f.Reason, agentRunCompareWidth)))
		}
		_, _ = fmt.Fprintln(w)
	}
	if run.FinishedAt != nil && run.State != "cancelled" {
		_, _ = fmt.Fprintf(w, "Choose another: gregale agent run choose %s TRY\n", terminalSafe(run.ID))
	}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return terminalSafe(terminalSafeLine(s, 40))
}

func changedPaths(changes []agenttries.Change) string {
	names := make([]string, 0, len(changes))
	for _, c := range changes {
		if c.Deleted {
			c.Path += " (deleted)"
		}
		names = append(names, c.Path)
	}
	return firstNames(names)
}

func fileNames(files []api.AgentOutputFile) string {
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.Name)
	}
	return firstNames(names)
}

func firstNames(names []string) string {
	if more := len(names) - agentRunCompareNames; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:agentRunCompareNames], ", "), more)
	}
	return strings.Join(names, ", ")
}

func cmdAgentRunChoose(args []string) int {
	fs := newFlagSet("agents runs choose", flag.ContinueOnError)
	deliver := fs.Bool("deliver", false, "also send the try's result to where the agent delivers")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 || fs.Arg(0) == "" || fs.Arg(1) == "" {
		PrintUsage(os.Stderr, agentRunChooseUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	run, err := fannedOutRun(ctx, client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the run", err)
	}
	n, err := agenttries.Find(run.Fanout.Candidates, fs.Arg(1))
	if err != nil {
		return printErr("Could not choose that try", err)
	}
	c := run.Fanout.Candidates[n-1]
	if run, err = client.ChooseAgentRunWinner(ctx, run.ID, api.ChooseAgentRunWinnerRequest{RunID: c.RunID, Deliver: *deliver}); err != nil {
		return printErr("Could not choose that try", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(run))
	}
	if c.Verdict != api.AgentFanoutPassed {
		PrintWarn(osStderr, "Try %d did not pass the run's checks: %s", n, dash(c.Reason))
	}
	PrintOK(osStdout, "Try %d is now the winner of run %s", n, terminalSafe(run.ID))
	if *deliver {
		_, _ = fmt.Fprintf(osStdout, "Its result is being delivered; see gregale agent run get %s\n", terminalSafe(c.RunID))
	} else {
		_, _ = fmt.Fprintln(osStdout, "Nothing was delivered again. To send its result too, repeat this with --deliver.")
	}
	return 0
}
