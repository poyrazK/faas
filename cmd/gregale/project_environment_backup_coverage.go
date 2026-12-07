package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdProjectsEnvironmentBackupCoverage(args []string) int {
	fs := newFlagSet("environment backup-coverage", flag.ContinueOnError)
	limit := fs.Int("limit", api.ProjectEnvironmentBackupAlertsDefaultLimit, "page size from 1 to 20")
	cursor := fs.String("cursor", "", "next_cursor from the previous page")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *limit < 1 || *limit > api.ProjectEnvironmentBackupAlertsMaxLimit {
		PrintUsage(os.Stderr, "usage: gregale environment backup-coverage [--limit N] [--cursor CURSOR] [--json]", "projects environments backup-coverage")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	page, err := client.ListProjectEnvironmentBackupCoverage(context.Background(), api.ProjectEnvironmentBackupAlertListOptions{Limit: *limit, Cursor: *cursor})
	if err != nil {
		return printErr("Could not read environment backup coverage", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(page)); code != 0 {
			return code
		}
	} else {
		if len(page.Items) == 0 && page.CoverageComplete {
			_, _ = fmt.Fprintln(osStdout, "No protected environments on this page.")
		}
		for _, item := range page.Items {
			_, _ = fmt.Fprintf(osStdout, "%s/%s  %s (%s)\n", item.Project, item.Environment, item.Status, item.Reason)
			if item.LastSuccessfulCheckAt != nil {
				_, _ = fmt.Fprintf(osStdout, "  Last check  %s\n", item.LastSuccessfulCheckAt.UTC().Format(time.RFC3339))
			}
			if item.NextCheckAt != nil {
				_, _ = fmt.Fprintf(osStdout, "  Next check  %s\n", item.NextCheckAt.UTC().Format(time.RFC3339))
			}
			_, _ = fmt.Fprintf(osStdout, "  %s\n", strings.Join(item.FollowUp.CommandArgs, " "))
		}
		if !page.CoverageComplete {
			_, _ = fmt.Fprintln(osStdout, "Coverage incomplete for this page.")
		}
		if page.NextCursor != "" {
			_, _ = fmt.Fprintf(osStdout, "Next page  --cursor %s\n", page.NextCursor)
		}
	}
	if !page.CoverageComplete {
		return 1
	}
	return 0
}
