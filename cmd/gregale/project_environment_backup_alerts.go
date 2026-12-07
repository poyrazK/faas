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

func cmdProjectsEnvironmentBackupAlerts(args []string) int {
	fs := newFlagSet("environment backup-alerts", flag.ContinueOnError)
	limit := fs.Int("limit", api.ProjectEnvironmentBackupAlertsDefaultLimit, "candidate page size from 1 to 20")
	cursor := fs.String("cursor", "", "next_cursor from the previous page")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *limit < 1 || *limit > api.ProjectEnvironmentBackupAlertsMaxLimit {
		PrintUsage(os.Stderr, "usage: gregale environment backup-alerts [--limit N] [--cursor CURSOR] [--json]", "projects environments backup-alerts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	page, err := client.ListProjectEnvironmentBackupAlerts(context.Background(), api.ProjectEnvironmentBackupAlertListOptions{Limit: *limit, Cursor: *cursor})
	if err != nil {
		return printErr("Could not list environment backup alerts", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(page)); code != 0 {
			return code
		}
	} else {
		if len(page.Items) == 0 && page.CoverageComplete {
			_, _ = fmt.Fprintln(osStdout, "No active backup alerts on this page.")
		}
		for _, item := range page.Items {
			_, _ = fmt.Fprintf(osStdout, "%s/%s  %s  %s\n", item.Project, item.Environment,
				item.Status, item.FreshUntil.UTC().Format(time.RFC3339))
			for _, forecast := range item.CompletionForecasts {
				_, _ = fmt.Fprintf(osStdout, "  Database %s  expires %s\n",
					forecast.DatabaseName, forecast.FreshUntil.UTC().Format(time.RFC3339))
				printEnvironmentBackupCompletionForecast(forecast.Forecast)
			}
			_, _ = fmt.Fprintf(osStdout, "  %s\n", strings.Join(item.FollowUp.CommandArgs, " "))
			if check := item.BackupCheckFollowUp; check != nil {
				_, _ = fmt.Fprintf(osStdout, "  %s\n", strings.Join(check.CommandArgs, " "))
			}
		}
		if !page.CoverageComplete {
			_, _ = fmt.Fprintln(osStdout, "Coverage incomplete. Some backup alert candidates could not be evaluated.")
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
