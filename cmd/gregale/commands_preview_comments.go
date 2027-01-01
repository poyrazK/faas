package main

// ADR-20270101170000: comments on the pages of a preview.

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const previewCommentsUsage = "usage: gregale preview comments [list] [--app <slug>] [--pr <number>] [--all] | link --pr <number> [--external] | resolve <id> | reopen <id> | revoke [--pr <number>]"

// cmdPreviewComments lists, resolves and reopens reviewers' notes, and makes
// or ends the links they write them with.
func cmdPreviewComments(args []string) int {
	verb := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb, args = args[0], args[1:]
	}
	switch verb {
	case "list":
		return cmdPreviewCommentsList(args)
	case "link":
		return cmdPreviewCommentsLink(args)
	case "resolve":
		return cmdPreviewCommentsState(verb, api.PreviewCommentResolved, args)
	case "reopen":
		return cmdPreviewCommentsState(verb, api.PreviewCommentOpen, args)
	case "revoke":
		return cmdPreviewCommentsRevoke(args)
	}
	PrintUsage(osStderr, previewCommentsUsage, "preview")
	return 1
}

func previewCommentsClient(app string) (*api.Client, string, bool) {
	slug, ok := approvalsApp(app, previewCommentsUsage)
	if !ok {
		return nil, "", false
	}
	client, err := authedClient()
	if err != nil {
		printErr("Not logged in", err)
		return nil, "", false
	}
	return client, slug, true
}

func cmdPreviewCommentsList(args []string) int {
	fs := newFlagSet("preview comments list", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	pr := fs.Int("pr", 0, "only this pull request")
	all := fs.Bool("all", false, "resolved comments too")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *pr < 0 {
		PrintUsage(osStderr, previewCommentsUsage, "preview")
		return 1
	}
	client, slug, ok := previewCommentsClient(*app)
	if !ok {
		return 1
	}
	state := api.PreviewCommentOpen
	if *all {
		state = ""
	}
	list, err := client.ListPreviewComments(context.Background(), slug, *pr, state)
	if err != nil {
		return printErr("Could not list the comments", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Comments) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No open comments. Make a link to comment with `gregale preview comments link --app "+slug+" --pr <number>`.")
		return 0
	}
	for i, c := range list.Comments {
		if i > 0 {
			_, _ = fmt.Fprintln(osStdout)
		}
		printPreviewComment(c)
	}
	return 0
}

func printPreviewComment(c api.PreviewComment) {
	who := terminalSafe(c.Author)
	if c.External {
		who += " (invited)"
	}
	_, _ = fmt.Fprintf(osStdout, "%s  #%d  %s  %s\n  %s: %s\n", c.ID, c.PullRequest, c.State, terminalSafe(c.Page), who, terminalSafe(c.Body))
	if c.ElementText != "" {
		_, _ = fmt.Fprintf(osStdout, "  On: %s\n", terminalSafe(c.ElementText))
	}
	if c.Selector != "" {
		_, _ = fmt.Fprintf(osStdout, "  Element: %s\n", terminalSafe(c.Selector))
	}
	if c.ResolvedBy != "" {
		_, _ = fmt.Fprintf(osStdout, "  Resolved by %s\n", terminalSafe(c.ResolvedBy))
	}
}

func cmdPreviewCommentsLink(args []string) int {
	fs := newFlagSet("preview comments link", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	pr := fs.Int("pr", 0, "pull request number")
	external := fs.Bool("external", false, "a link to share with reviewers who have no account")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *pr < 1 {
		PrintUsage(osStderr, previewCommentsUsage, "preview")
		return 1
	}
	client, slug, ok := previewCommentsClient(*app)
	if !ok {
		return 1
	}
	create := client.CreatePreviewCommentLink
	if *external {
		create = client.CreateExternalPreviewCommentLink
	}
	link, err := create(context.Background(), slug, api.CreatePreviewCommentLinkRequest{PullRequest: *pr})
	if err != nil {
		return printErr("Could not make the link", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(link))
	}
	_, _ = fmt.Fprintln(osStdout, link.URL)
	who := "Comments appear as " + terminalSafe(link.Author) + ", so keep the link to yourself."
	if link.External {
		who = "Everyone who has the link can open the preview and comment."
	}
	_, _ = fmt.Fprintf(osStderr, "%s It works until %s, while the preview serves this release.\n", who, link.ExpiresAt.Local().Format("2006-01-02 15:04"))
	return 0
}

func cmdPreviewCommentsState(verb, state string, args []string) int {
	fs := newFlagSet("preview comments "+verb, flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(osStderr, previewCommentsUsage, "preview")
		return 1
	}
	client, slug, ok := previewCommentsClient(*app)
	if !ok {
		return 1
	}
	c, err := client.UpdatePreviewComment(context.Background(), slug, fs.Arg(0), api.UpdatePreviewCommentRequest{State: state})
	if err != nil {
		return printErr("Could not change the comment", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(c))
	}
	printPreviewComment(c)
	return 0
}

func cmdPreviewCommentsRevoke(args []string) int {
	fs := newFlagSet("preview comments revoke", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	pr := fs.Int("pr", 0, "only the links of this pull request")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *pr < 0 {
		PrintUsage(osStderr, previewCommentsUsage, "preview")
		return 1
	}
	client, slug, ok := previewCommentsClient(*app)
	if !ok {
		return 1
	}
	out, err := client.RevokePreviewCommentLinks(context.Background(), slug, *pr)
	if err != nil {
		return printErr("Could not revoke the links", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "Revoked %d comment links. Their comments stay.\n", out.Revoked)
	return 0
}
