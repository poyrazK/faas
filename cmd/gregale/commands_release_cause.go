package main

// ADR-20270101150000: which change broke a release.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdDeploymentCause shows the change that likely broke a release, and opens
// a draft revert when asked.
func cmdDeploymentCause(args []string) int {
	fs := newFlagSet("deployment cause", flag.ContinueOnError)
	app := fs.String("app", "", "app slug, to resolve vN revisions (defaults to linked project app)")
	open := fs.Bool("open-revert", false, "open a draft pull request that undoes the likely change")
	commit := fs.String("commit", "", "with --open-revert, the change to undo instead of the likely one")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *commit != "" && !*open {
		PrintUsage(os.Stderr, "usage: gregale release cause <id|vN> [--app <slug>] [--open-revert [--commit <sha>]]", "deployment")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	id, err := resolveDeploymentArg(ctx, client, *app, fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the deployment", err)
	}
	cause, err := client.GetReleaseCause(ctx, id)
	if err != nil {
		return printErr("Could not look for the cause", err)
	}
	if *open {
		return openReleaseRevert(ctx, client, cause, *commit)
	}
	if jsonOutput {
		return jsonOut(writeJSON(cause))
	}
	printReleaseCause(cause)
	return 0
}

func openReleaseRevert(ctx context.Context, client *api.Client, cause api.ReleaseCause, commit string) int {
	sha, err := releaseRevertCommit(cause, commit)
	if err != nil {
		return printErr("No change to undo", err)
	}
	revert, err := client.OpenReleaseRevert(ctx, cause.DeploymentID, api.OpenReleaseRevertRequest{CommitSHA: sha})
	if err != nil {
		return printErr("Could not open the revert", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(revert))
	}
	_, _ = fmt.Fprintf(osStdout, "Draft pull request #%d undoes %s on %s\n  %s\nNothing is merged. Review it, run its tests, and merge it yourself.\n",
		revert.PullRequest, revert.CommitSHA[:min(7, len(revert.CommitSHA))], terminalSafe(revert.BaseBranch), terminalSafe(revert.URL))
	return 0
}

// releaseRevertCommit is the named change or, without a name, the likely one.
func releaseRevertCommit(cause api.ReleaseCause, commit string) (string, error) {
	commit = strings.ToLower(strings.TrimSpace(commit))
	if commit == "" {
		if cause.Status != api.ReleaseCauseLikely || len(cause.Suspects) == 0 {
			return "", errors.New(terminalSafe(cause.Summary) + " Name the change with --commit")
		}
		return cause.Suspects[0].CommitSHA, nil
	}
	if len(commit) >= 7 {
		for _, s := range cause.Suspects {
			if strings.HasPrefix(s.CommitSHA, commit) {
				return s.CommitSHA, nil
			}
		}
	}
	if len(commit) != 40 {
		return "", errors.New("--commit needs the full 40-character commit ID; `gregale release notes` lists the release's commits")
	}
	return commit, nil
}

func printReleaseCause(c api.ReleaseCause) {
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(osStdout, format+"\n", args...) }
	name := c.DeploymentID
	if c.Revision > 0 {
		name = fmt.Sprintf("v%d", c.Revision)
	}
	state := "was not rolled back"
	if c.RolledBack {
		state = "was rolled back"
		if c.Reason != "" {
			state += ": " + terminalSafe(c.Reason)
		}
	}
	line("%s %s %s", terminalSafe(c.App), name, state)
	line("%s", terminalSafe(c.Summary))
	for _, s := range c.Suspects {
		ref := "commit " + s.CommitSHA[:min(7, len(s.CommitSHA))]
		if s.PullRequest != 0 {
			ref = fmt.Sprintf("#%d", s.PullRequest)
		}
		line("\n%s %s%s  [%s]", ref, terminalSafe(s.Title), releaseNotesBy(s.Author), s.Confidence)
		for _, e := range s.Evidence {
			line("  %s", terminalSafe(e.Detail))
		}
		line("  %s", terminalSafe(s.URL))
	}
	if len(c.Failures) > 0 {
		line("\nWhat got worse")
		for _, f := range c.Failures {
			line("  %s", releaseCauseFailure(f))
		}
	}
	if c.OtherChanges != "" && c.Status != api.ReleaseCauseNoCodeChange {
		line("\nSettings changed with the code: %s. They can be the cause too.", terminalSafe(c.OtherChanges))
	}
	if c.Note != "" && c.Status != api.ReleaseCauseUnavailable {
		line("\nNote: %s", terminalSafe(c.Note))
	}
	if c.Status == api.ReleaseCauseLikely {
		line("\nOpen a draft pull request that undoes it: gregale release cause %s --app %s --open-revert", name, terminalSafe(c.App))
	}
}

func releaseCauseFailure(f api.ReleaseCauseFailure) string {
	switch f.Kind {
	case api.ReleaseCauseFailingRoute:
		return fmt.Sprintf("%s: %d of %d requests failed", terminalSafe(f.Route), f.ServerErrors, f.Requests)
	case api.ReleaseCauseSlowRoute:
		return fmt.Sprintf("%s: p95 %d ms, was %d ms", terminalSafe(f.Route), f.P95MS, f.BaselineP95MS)
	}
	at := ""
	if f.File != "" {
		at = fmt.Sprintf(" at %s:%d", terminalSafe(f.File), f.Line)
	}
	return fmt.Sprintf("%s (%d times)%s", terminalSafe(f.Title), f.Events, at)
}
