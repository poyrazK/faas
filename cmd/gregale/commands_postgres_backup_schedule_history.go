package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func listPostgresBackupScheduleHistory(project, database string, options api.ProjectBackupScheduleHistoryOptions) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	page, err := client.ListProjectBackupScheduleHistory(context.Background(), project, database, options)
	if err != nil {
		return printErr("Could not read PostgreSQL backup schedule history", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(page))
	}
	if len(page.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No applied schedule changes for this database.")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%s / %s\n", page.Project, page.Items[0].Database)
	for _, item := range page.Items {
		_, _ = fmt.Fprintf(osStdout, "\n%s\t%s → %s UTC\tRevision %s\nFirst backup\t%s (headroom %s)\n  %s\n",
			item.AppliedAt.UTC().Format(time.RFC3339), item.PreviousDailyAtUTC, item.DailyAtUTC, item.RevisionStatus,
			item.FirstRunStatus, item.HeadroomGate, strings.Join(item.FirstRun.CommandArgs, " "))
	}
	if page.NextCursor != "" {
		_, _ = fmt.Fprintf(osStdout, "\nNext page\t--cursor %s\n", page.NextCursor)
	}
	return 0
}
