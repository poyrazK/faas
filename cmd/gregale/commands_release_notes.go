package main

// ADR-20261225190000: release notes.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const releaseNotesPollInterval = 2 * time.Second

// cmdDeploymentNotes prints what a release brought since the one before it.
func cmdDeploymentNotes(args []string) int {
	fs := newFlagSet("deployment notes", flag.ContinueOnError)
	app := fs.String("app", "", "app slug, to resolve vN revisions (defaults to linked project app)")
	against := fs.String("against", "", "release to start from (default: the release that served before it)")
	markdown := fs.Bool("markdown", false, "print Markdown for a changelog or a GitHub release")
	summary := fs.Bool("summary", false, "ask an AI model for a short summary of the commits, paid from the account's AI allowance")
	regenerate := fs.Bool("regenerate", false, "with --summary, write a new summary when one exists")
	integration := fs.String("integration", "", "with --summary, use this AI integration instead of Gregale's models")
	model := fs.String("model", "", "with --summary, the model that writes it")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !*summary && (*regenerate || *integration != "" || *model != "") {
		PrintUsage(os.Stderr, "usage: gregale release notes <id|vN> [--against <id|vN>] [--app <slug>] [--markdown] [--summary [--regenerate] [--integration <id>] [--model <name>]]", "deployment")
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
	base := ""
	if *against != "" {
		if base, err = resolveDeploymentArg(ctx, client, *app, *against); err != nil {
			return printErr("Could not resolve --against", err)
		}
	}
	if *summary {
		if err := requestReleaseNotesSummary(ctx, client, id, api.CreateReleaseNotesSummaryRequest{Against: base,
			IntegrationID: *integration, Model: *model, Regenerate: *regenerate}); err != nil {
			return printErr("Could not write the summary", err)
		}
	}
	notes, err := client.GetReleaseNotes(ctx, id, base)
	if err != nil {
		return printErr("Could not read the release notes", err)
	}
	switch {
	case jsonOutput:
		return jsonOut(writeJSON(notes))
	case *markdown:
		_, _ = fmt.Fprint(osStdout, notes.Markdown())
	default:
		printReleaseNotes(notes)
	}
	return 0
}

// requestReleaseNotesSummary asks for a summary and waits until it is written.
func requestReleaseNotesSummary(ctx context.Context, client *api.Client, id string, req api.CreateReleaseNotesSummaryRequest) error {
	out, err := client.CreateReleaseNotesSummary(ctx, id, req)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(2*api.ReleaseNotesSummaryCallTimeoutSecs*time.Second + releaseNotesPollInterval)
	for out.State == api.ReleaseNotesSummaryWriting {
		if time.Now().After(deadline) {
			again := "gregale release notes " + id
			if req.Against != "" {
				again += " --against " + req.Against
			}
			return fmt.Errorf("the summary is not written yet, which can take up to %d minutes when many are waiting; run `%s` later to see it",
				api.ReleaseNotesSummaryQueueMinutes, again)
		}
		time.Sleep(releaseNotesPollInterval)
		if out, err = client.GetReleaseNotesSummary(ctx, id, req.Against); err != nil {
			return err
		}
	}
	if out.State == api.ReleaseNotesSummaryFailed && out.ErrorCode == api.ReleaseNotesSummaryNotStarted {
		return errors.New("Gregale could not start the summary in time; it cost nothing and does not count toward your daily limit. Run the command again")
	}
	if out.State == api.ReleaseNotesSummaryFailed {
		return fmt.Errorf("model %s wrote no summary (%s); check the AI allowance with `gregale ai credit`, or name another --model", out.Model, out.ErrorCode)
	}
	if req.Model != "" && out.Model != req.Model {
		_, _ = fmt.Fprintf(os.Stderr, "%s was already writing a summary; run again with --regenerate for one by %s\n", terminalSafe(out.Model), req.Model)
	}
	return nil
}

func printReleaseNotes(n api.ReleaseNotes) {
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(osStdout, format+"\n", args...) }
	from := "its first release"
	if n.Changes.From != nil {
		from = "since " + releaseNotesSideName(*n.Changes.From)
	}
	line("%s %s, %s", n.App, releaseNotesSideName(n.Changes.To), from)
	if n.Summary != nil && n.Summary.State == api.ReleaseNotesSummaryReady {
		line("\n%s\n(written by %s from the commit messages)", terminalSafe(n.Summary.Text), terminalSafe(n.Summary.Model))
	}
	if len(n.PullRequests) > 0 {
		line("\nPull requests")
		for _, p := range n.PullRequests {
			line("  #%d %s%s", p.Number, terminalSafe(p.Title), releaseNotesBy(p.Author))
		}
	}
	printReleaseNotesCommits(line, "Commits", n.Commits)
	if more := n.TotalCommits - len(n.Commits); more > 0 {
		line("  and %d older commits", more)
	}
	printReleaseNotesCommits(line, "No longer included", n.RemovedCommits)
	if !n.CommitsKnown {
		line("\nCommits: %s", n.CommitsNote)
	}
	line("\nChanges: %s", n.Changes.Summary)
	if url := n.Changes.Code.CompareURL; url != "" {
		line("Compare: %s", url)
	}
}

func printReleaseNotesCommits(line func(string, ...any), title string, commits []api.ReleaseNotesCommit) {
	if len(commits) == 0 {
		return
	}
	line("\n%s", title)
	for _, c := range commits {
		line("  %s %s%s", c.SHA[:min(7, len(c.SHA))], terminalSafe(c.Subject), releaseNotesBy(c.Author))
	}
}

func releaseNotesBy(author string) string {
	if author == "" {
		return ""
	}
	return " (" + terminalSafe(author) + ")"
}

func releaseNotesSideName(side api.ReleaseDiffSide) string {
	if side.Revision > 0 {
		return fmt.Sprintf("v%d", side.Revision)
	}
	return side.DeploymentID
}
