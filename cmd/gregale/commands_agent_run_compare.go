// adr: 20261224162000
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentRunCompareUsage = "usage: gregale agent run compare <run-id> [--json]"
	agentRunChooseUsage  = "usage: gregale agent run choose <run-id> <try> [--deliver] [--json]"
	// agentRunCompareWidth and agentRunCompareNames keep one try readable.
	agentRunCompareWidth = 400
	agentRunCompareNames = 10
)

// agentRunTry is one try of a run that fans out, with what it left.
type agentRunTry struct {
	Try int `json:"try"`
	api.AgentRunFanoutCandidate
	Winner     bool                  `json:"winner,omitempty"`
	Took       string                `json:"took,omitempty"`
	ModelCalls int64                 `json:"model_calls"`
	Result     json.RawMessage       `json:"result,omitempty"`
	Files      []api.AgentOutputFile `json:"files"`
	// Changes are the paths it changed in the checkout, which only an agent
	// that opens pull requests returns.
	Changes      []agentRunChange `json:"changes,omitempty"`
	ChangesError string           `json:"changes_error,omitempty"`
	Kept         bool             `json:"files_kept"`
}

type agentRunChange struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted,omitempty"`
}

func cmdAgentRunCompare(args []string) int {
	fs := newFlagSet("agents runs compare", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentRunCompareUsage, "agents")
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
	tries := make([]agentRunTry, 0, len(run.Fanout.Candidates))
	for i, c := range run.Fanout.Candidates {
		try, err := readAgentRunTry(ctx, client, i+1, c)
		if err != nil {
			return printErr(fmt.Sprintf("Could not read try %d", i+1), err)
		}
		try.Winner = c.RunID == run.Fanout.WinnerRunID
		tries = append(tries, try)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			Run   api.AgentRun  `json:"run"`
			Tries []agentRunTry `json:"tries"`
		}{run, tries}))
	}
	printAgentRunTries(osStdout, run, tries)
	return 0
}

func fannedOutRun(ctx context.Context, client *Client, id string) (api.AgentRun, error) {
	run, err := client.GetAgentRun(ctx, id)
	if err == nil && run.Fanout == nil {
		if run.FanoutMember != nil {
			return run, fmt.Errorf("it is one part of run %s; use that ID", terminalSafe(run.FanoutMember.RunID))
		}
		err = errors.New("it tried its task once, so there is nothing to compare")
	}
	return run, err
}

func readAgentRunTry(ctx context.Context, client *Client, n int, c api.AgentRunFanoutCandidate) (agentRunTry, error) {
	try := agentRunTry{Try: n, AgentRunFanoutCandidate: c, Files: []api.AgentOutputFile{}}
	run, err := client.GetAgentRun(ctx, c.RunID)
	if err != nil {
		return try, err
	}
	try.Kept = run.Workspace != nil && run.Workspace.Status == api.AgentRunWorkspaceKept
	if run.Usage != nil {
		try.ModelCalls = run.Usage.ModelCalls
	}
	if run.FinishedAt == nil {
		return try, nil // it has no outputs yet
	}
	try.Took = agentRunTook(run)
	out, err := client.GetAgentRunOutputs(ctx, c.RunID)
	if err != nil {
		return try, err
	}
	try.Result = out.Result
	for _, f := range out.Files {
		if f.Name != api.AgentRepositoryChangesFile {
			try.Files = append(try.Files, f)
			continue
		}
		if try.Changes, err = readAgentRunChanges(ctx, client, c.RunID); err != nil {
			try.ChangesError = err.Error() // the rest can still be compared
		}
	}
	return try, nil
}

func readAgentRunChanges(ctx context.Context, client *Client, runID string) ([]agentRunChange, error) {
	raw, err := client.GetAgentRunOutputFile(ctx, runID, api.AgentRepositoryChangesFile)
	if err != nil {
		return nil, err
	}
	var changes agentrunproto.RepositoryChanges
	if err := json.Unmarshal(raw, &changes); err != nil {
		return nil, errors.New("the list of changes is unreadable")
	}
	if changes.Error != "" {
		return nil, errors.New(changes.Error)
	}
	out := make([]agentRunChange, 0, len(changes.Files))
	for _, f := range changes.Files {
		out = append(out, agentRunChange{Path: f.Path, Deleted: f.Deleted})
	}
	return out, nil
}

// printAgentRunTries prints a table and then what each try left. Everything
// but the numbers is text that agents wrote.
func printAgentRunTries(w io.Writer, run api.AgentRun, tries []agentRunTry) {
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

func changedPaths(changes []agentRunChange) string {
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
	n, err := chosenTry(run.Fanout.Candidates, fs.Arg(1))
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

// chosenTry finds a try by its number or run ID.
func chosenTry(candidates []api.AgentRunFanoutCandidate, arg string) (int, error) {
	for i, c := range candidates {
		if arg == c.RunID || arg == strconv.Itoa(i+1) {
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("the run has tries 1 to %d; give a number or a try's run ID", len(candidates))
}
