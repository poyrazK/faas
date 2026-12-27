// adr: 20261226173000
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

// issueFixWait covers a full run plus its wait for capacity.
const issueFixWait = 20 * time.Minute

// cmdIssueFix starts a fix of one issue (issues fix), lists the ones it has
// (issues fixes), shows one with its diff (issues fix-show) and opens one as
// a draft pull request (issues fix-open-pr).
func cmdIssueFix(action string, args []string) int {
	fs := newFlagSet("issues "+action, flag.ContinueOnError)
	app := fs.String("app", "", "application slug")
	explanation := fs.String("explanation", "", "fix: explanation UUID; the newest usable one by default")
	integration := fs.String("integration", "", "fix: AI integration UUID; needed when the account has several")
	wait := fs.Bool("wait", false, "fix: wait for the change")
	digest := fs.String("changes-sha256", "", "fix-open-pr: digest of the changes you reviewed")
	yes := fs.Bool("yes", false, "fix-open-pr: do not ask; needs --changes-sha256")
	flags, positionals := normalizeDebugFlagArgs(args, map[string]bool{"app": true, "explanation": true, "integration": true, "changes-sha256": true})
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	want := 1
	if action == "fix-show" || action == "fix-open-pr" {
		want = 2
	}
	if *app == "" || len(positionals) != want {
		return issueCLIUsage()
	}
	if *yes && *digest == "" {
		return printErr("Could not open the pull request", errors.New("--yes needs --changes-sha256, the digest of the changes you reviewed"))
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch action {
	case "fixes":
		return listIssueFixes(ctx, c, *app, positionals[0])
	case "fix-show":
		fix, err := c.GetIssueFix(ctx, *app, positionals[0], positionals[1])
		if err != nil {
			return printErr("Could not read the fix", err)
		}
		return showIssueFix(*app, positionals[0], fix)
	case "fix-open-pr":
		return openIssueFixPR(ctx, c, *app, positionals[0], positionals[1], *digest, *yes)
	}
	return startIssueFix(ctx, c, *app, positionals[0], api.CreateIssueFixRequest{ExplanationID: *explanation, IntegrationID: *integration}, *wait)
}

func startIssueFix(ctx context.Context, c *api.Client, app, issue string, req api.CreateIssueFixRequest, wait bool) int {
	if req.ExplanationID == "" {
		list, err := c.ListIssueExplanations(ctx, app, issue)
		if err != nil {
			return printErr("Could not read the issue's explanations", err)
		}
		for _, e := range list.Items {
			if e.State == api.IssueExplanationSucceeded && e.SourceCommit != "" {
				req.ExplanationID = e.ID
				break
			}
		}
		if req.ExplanationID == "" {
			return printErr("Could not start a fix", fmt.Errorf("no explanation of this issue has read the source; start one: gregale debug issue explain %s --app %s", issue, app))
		}
	}
	fix, err := c.CreateIssueFix(ctx, app, issue, req)
	if err != nil {
		return printErr("Could not start a fix", err)
	}
	if wait {
		if fix, err = waitIssueFix(ctx, c, app, issue, fix); err != nil {
			return printErr("Could not read the fix", err)
		}
	}
	return showIssueFix(app, issue, fix)
}

func showIssueFix(app, issue string, fix api.IssueFix) int {
	if jsonOutput {
		return jsonOut(writeJSON(fix))
	}
	renderIssueFix(osStdout, fix)
	switch {
	case !issueFixEnded(fix):
		_, _ = fmt.Fprintf(osStdout, "\nRead the change: gregale debug issue fix get %s %s --app %s\n", issue, fix.ID, app)
	case fix.PullRequest == nil && fix.ChangesSHA256 != "":
		_, _ = fmt.Fprintf(osStdout, "\nOpen it as a draft pull request: gregale debug issue fix open-pr %s %s --app %s\n", issue, fix.ID, app)
	}
	if fix.State == api.IssueExplanationFailed {
		return 1
	}
	return 0
}

func listIssueFixes(ctx context.Context, c *api.Client, app, issue string) int {
	out, err := c.ListIssueFixes(ctx, app, issue)
	if err != nil {
		return printErr("Could not list fixes", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No fixes yet. Start one: gregale debug issue fix start %s --app %s\n", issue, app)
		return 0
	}
	for i, fix := range out.Items {
		if i > 0 {
			_, _ = fmt.Fprintln(osStdout)
		}
		renderIssueFix(osStdout, fix)
	}
	return 0
}

// openIssueFixPR shows the diff and asks, or takes the digest of one that was
// reviewed before.
func openIssueFixPR(ctx context.Context, c *api.Client, app, issue, id, digest string, yes bool) int {
	if !yes {
		fix, err := c.GetIssueFix(ctx, app, issue, id)
		if err != nil {
			return printErr("Could not read the fix", err)
		}
		if fix.PullRequest != nil {
			return printIssueFixPR(fix)
		}
		if fix.ChangesSHA256 == "" {
			return printErr("Could not open the pull request", errors.New("the fix has no changes that can be shown; read it with debug issue fix get"))
		}
		if digest != "" && digest != fix.ChangesSHA256 {
			return printErr("Could not open the pull request", errors.New("--changes-sha256 is not the digest of this fix's changes"))
		}
		if !jsonOutput {
			renderIssueFix(osStderr, fix)
			_, _ = fmt.Fprintln(osStderr, "\nThis pushes a new branch, so the repository's CI may run this code.")
		}
		if code := confirmYesNo("Open it as a draft pull request?", "--yes --changes-sha256 "+fix.ChangesSHA256, "opening the pull request"); code != 0 {
			return code
		}
		digest = fix.ChangesSHA256
	}
	fix, err := c.OpenIssueFixPullRequest(ctx, app, issue, id, api.OpenIssueFixPullRequestRequest{ChangesSHA256: digest})
	if err != nil {
		return printErr("Could not open the pull request", err)
	}
	return printIssueFixPR(fix)
}

func printIssueFixPR(fix api.IssueFix) int {
	if jsonOutput {
		return jsonOut(writeJSON(fix))
	}
	if fix.PullRequest != nil {
		_, _ = fmt.Fprintf(osStdout, "Draft pull request #%d: %s\n", fix.PullRequest.Number, terminalSafe(fix.PullRequest.URL))
	}
	return 0
}

func issueFixEnded(fix api.IssueFix) bool {
	return fix.State != api.IssueExplanationQueued && fix.State != api.IssueExplanationRunning
}

func waitIssueFix(ctx context.Context, c *api.Client, app, issue string, fix api.IssueFix) (api.IssueFix, error) {
	ctx, cancel := context.WithTimeout(ctx, issueFixWait)
	defer cancel()
	tick := time.NewTicker(issueExplainPoll)
	defer tick.Stop()
	_, _ = fmt.Fprintf(os.Stderr, "Drafting a fix (run %s)...\n", fix.ID)
	for !issueFixEnded(fix) {
		select {
		case <-ctx.Done():
			return fix, errors.New("the fix is still running; read it later with debug issue fix get")
		case <-tick.C:
		}
		next, err := c.GetIssueFix(ctx, app, issue, fix.ID)
		if err != nil {
			// As for an explanation: the run goes on without this command.
			if retryableRolloutPoll(err) {
				continue
			}
			return fix, err
		}
		fix = next
	}
	return fix, nil
}

func renderIssueFix(w io.Writer, fix api.IssueFix) {
	_, _ = fmt.Fprintf(w, "Fix %s (%s, %s)\n", fix.ID, fix.State, fix.RequestedAt.UTC().Format(time.RFC3339))
	_, _ = fmt.Fprintf(w, "  Source:       commit %s\n", fix.SourceCommit)
	if fix.PullRequest != nil {
		_, _ = fmt.Fprintf(w, "  Pull request: #%d %s\n", fix.PullRequest.Number, terminalSafe(fix.PullRequest.URL))
	}
	if fix.Failure != nil {
		_, _ = fmt.Fprintf(w, "  Failed:       %s: %s\n", terminalSafe(fix.Failure.Code), terminalSafe(fix.Failure.Message))
	}
	if fix.Summary != "" {
		_, _ = fmt.Fprintln(w)
		printExplanationText(w, "", fix.Summary)
	}
	if len(fix.Checks) > 0 {
		_, _ = fmt.Fprintln(w, "\nCheck before you merge")
		for _, check := range fix.Checks {
			printExplanationText(w, "  - ", check)
		}
	}
	for _, f := range fix.Files {
		mode := ""
		if f.OldMode != "" {
			mode = fmt.Sprintf(", mode %s to %s", f.OldMode, f.Mode)
		}
		_, _ = fmt.Fprintf(w, "\n%s (%s%s)\n", terminalSafe(f.Path), f.Change, mode)
		if f.PatchOmitted != "" {
			_, _ = fmt.Fprintf(w, "  no diff: %s, %d bytes\n", strings.ReplaceAll(f.PatchOmitted, "_", " "), f.SizeBytes)
			continue
		}
		for _, line := range terminalSafeLines(f.Patch) {
			_, _ = fmt.Fprintln(w, line)
		}
	}
	if len(fix.Files) > 0 {
		_, _ = fmt.Fprintln(w, "\nAn AI model wrote this change and no tests were run. Review it before you use it.")
	}
	if fix.ChangesSHA256 != "" {
		_, _ = fmt.Fprintf(w, "Changes SHA-256: %s\n", fix.ChangesSHA256)
	}
}
