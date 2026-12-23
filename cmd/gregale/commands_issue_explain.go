// adr: 20261223090000
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// issueExplainPoll is how often --wait reads the explanation.
var issueExplainPoll = 3 * time.Second

// issueExplainWait covers a full run plus its wait for capacity.
const issueExplainWait = 15 * time.Minute

// cmdIssueExplain starts an explanation of one issue (issues explain) or
// lists the ones it has (issues explanations).
func cmdIssueExplain(action string, args []string) int {
	fs := newFlagSet("issues "+action, flag.ContinueOnError)
	app := fs.String("app", "", "application slug")
	integration := fs.String("integration", "", "explain: AI integration UUID; needed when the account has several")
	noSource := fs.Bool("no-source", false, "explain: use the issue's evidence only, without the repository")
	wait := fs.Bool("wait", false, "explain: wait for the answer")
	flags, positionals := normalizeDebugFlagArgs(args, map[string]bool{"app": true, "integration": true})
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if *app == "" || len(positionals) != 1 {
		return issueCLIUsage()
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if action == "explanations" {
		return listIssueExplanations(ctx, c, *app, positionals[0])
	}
	req := api.CreateIssueExplanationRequest{IntegrationID: *integration}
	if *noSource {
		source := false
		req.Source = &source
	}
	out, err := c.ExplainIssue(ctx, *app, positionals[0], req)
	if err != nil {
		return printErr("Could not explain the issue", err)
	}
	if *wait {
		if out, err = waitIssueExplanation(ctx, c, *app, positionals[0], out); err != nil {
			return printErr("Could not read the explanation", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	renderIssueExplanation(osStdout, out)
	if !issueExplanationEnded(out) {
		_, _ = fmt.Fprintf(osStdout, "\nRead the answer: gregale debug issue explanation list %s --app %s\n", positionals[0], *app)
	}
	if out.State == api.IssueExplanationFailed {
		return 1
	}
	return 0
}

func listIssueExplanations(ctx context.Context, c *api.Client, app, issue string) int {
	out, err := c.ListIssueExplanations(ctx, app, issue)
	if err != nil {
		return printErr("Could not list explanations", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No explanations yet. Start one: gregale debug issue explain %s --app %s\n", issue, app)
		return 0
	}
	for i, e := range out.Items {
		if i > 0 {
			_, _ = fmt.Fprintln(osStdout)
		}
		renderIssueExplanation(osStdout, e)
	}
	return 0
}

func issueExplanationEnded(e api.IssueExplanation) bool {
	return e.State != api.IssueExplanationQueued && e.State != api.IssueExplanationRunning
}

func waitIssueExplanation(ctx context.Context, c *api.Client, app, issue string, e api.IssueExplanation) (api.IssueExplanation, error) {
	ctx, cancel := context.WithTimeout(ctx, issueExplainWait)
	defer cancel()
	tick := time.NewTicker(issueExplainPoll)
	defer tick.Stop()
	_, _ = fmt.Fprintf(os.Stderr, "Explaining the issue (run %s)...\n", e.ID)
	for !issueExplanationEnded(e) {
		select {
		case <-ctx.Done():
			return e, errors.New("the explanation is still running; read it later with debug issue explanation list")
		case <-tick.C:
		}
		next, err := c.GetIssueExplanation(ctx, app, issue, e.ID)
		if err != nil {
			// The run goes on without this command, so a restart or a network
			// drop must not end the wait.
			if retryableRolloutPoll(err) {
				continue
			}
			return e, err
		}
		e = next
	}
	return e, nil
}

func renderIssueExplanation(w io.Writer, e api.IssueExplanation) {
	_, _ = fmt.Fprintf(w, "Explanation %s (%s, %s)\n", e.ID, e.State, e.RequestedAt.UTC().Format(time.RFC3339))
	if e.SourceCommit != "" {
		_, _ = fmt.Fprintf(w, "  Source:      commit %s\n", e.SourceCommit)
	} else {
		_, _ = fmt.Fprintln(w, "  Source:      not read; issue evidence only")
	}
	if e.Failure != nil {
		_, _ = fmt.Fprintf(w, "  Failed:      %s: %s\n", terminalSafe(e.Failure.Code), terminalSafe(e.Failure.Message))
	}
	a := e.Answer
	if a == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "  Confidence:  %s\n", terminalSafe(a.Confidence))
	if a.Location != nil {
		_, _ = fmt.Fprintf(w, "  Location:    %s:%d\n", terminalSafe(a.Location.File), a.Location.Line)
	}
	if a.SuspectDeploymentID != "" {
		_, _ = fmt.Fprintf(w, "  Suspect:     deployment %s\n", terminalSafe(a.SuspectDeploymentID))
	}
	_, _ = fmt.Fprintln(w)
	printExplanationText(w, "", a.Summary)
	_, _ = fmt.Fprintln(w, "\nCause")
	printExplanationText(w, "  ", a.Cause)
	_, _ = fmt.Fprintln(w, "\nEvidence")
	for _, item := range a.Evidence {
		printExplanationText(w, "  - ", fmt.Sprintf("[%s] %s: %s", item.Source, item.Reference, item.Detail))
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
	_, _ = fmt.Fprintln(w, "\nA model wrote this from your app's own error text. Check it before you act on it.")
}

// printExplanationText keeps the answer's line breaks and indents every line
// after the first to match.
func printExplanationText(w io.Writer, prefix, text string) {
	for i, line := range terminalSafeLines(text) {
		if i == 1 {
			prefix = strings.Repeat(" ", len(prefix))
		}
		_, _ = fmt.Fprintln(w, prefix+line)
	}
}
