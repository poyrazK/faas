package main

// ADR-20261227090000: migration check.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdDeploymentMigrations prints what a release's new SQL migrations can break.
func cmdDeploymentMigrations(args []string) int {
	fs := newFlagSet("deployment migrations", flag.ContinueOnError)
	app := fs.String("app", "", "app slug, to resolve vN revisions (defaults to linked project app)")
	check := fs.Bool("check", false, "exit 1 when the check found risks nobody accepted")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale release migrations <id|vN> [--app <slug>] [--check]", "deployment")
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
	result, err := client.GetMigrationCheck(ctx, id)
	if err != nil {
		return printErr("Could not read the migration check", err)
	}
	code := 0
	if jsonOutput {
		code = jsonOut(writeJSON(result))
	} else {
		renderMigrationCheck(osStdout, result)
	}
	if code == 0 && *check && result.Status == api.MigrationCheckRisky && !result.Accepted {
		return 1
	}
	return code
}

func renderMigrationCheck(w io.Writer, c api.MigrationCheck) {
	if c.Note != "" {
		_, _ = fmt.Fprintf(w, "Migrations: %s.\n", c.Note)
		return
	}
	_, _ = fmt.Fprintf(w, "Migrations: %d new, %d risk(s)\n", len(c.NewMigrations), len(c.Risks))
	for _, path := range c.NewMigrations {
		_, _ = fmt.Fprintf(w, "  %s\n", path)
	}
	renderMigrationRisks(w, c)
	if c.Accepted && len(c.Risks) > 0 {
		_, _ = fmt.Fprintln(w, "The deploy was told to go on with these risks.")
	}
}

func renderMigrationRisks(w io.Writer, c api.MigrationCheck) {
	for _, group := range []struct{ effect, title string }{
		{api.MigrationRiskBreaksServing, "Can break the release that is serving:"},
		{api.MigrationRiskLocksTable, "Can lock a table it uses:"},
	} {
		title := group.title
		for _, risk := range c.Risks {
			if risk.Effect != group.effect {
				continue
			}
			if title != "" {
				_, _ = fmt.Fprintln(w, title)
				title = ""
			}
			_, _ = fmt.Fprintf(w, "  %s\n    %s\n", risk.Summary(), risk.NextAction)
		}
	}
	for _, path := range c.Unread {
		_, _ = fmt.Fprintf(w, "  %s could not be read as PostgreSQL; review it yourself.\n", path)
	}
	if c.Truncated {
		_, _ = fmt.Fprintln(w, "  More were found than are listed.")
	}
}

// warnMigrationRisks shows a submitted deploy's risks while it can still be
// canceled. The check is a preview: without it, or on any error, it is silent.
func warnMigrationRisks(ctx context.Context, client *Client, deploymentID string) {
	if jsonOutput {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := client.GetMigrationCheck(ctx, deploymentID)
	if err != nil || result.Status != api.MigrationCheckRisky || result.Accepted {
		return
	}
	PrintWarn(osStderr, "%d risk(s) in this release's SQL migrations", len(result.Risks))
	renderMigrationRisks(osStderr, result)
}
