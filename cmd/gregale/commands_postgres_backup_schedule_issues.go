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

func cmdPostgresBackupScheduleIssues(args []string) int {
	fs := newFlagSet("postgres backup-schedule-issues", flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	limit := fs.Int("limit", api.ProjectBackupScheduleHistoryDefaultLimit, "maximum schedule candidates per page (1–20)")
	cursor := fs.String("cursor", "", "next_cursor from the previous page")
	diagnose := fs.Bool("diagnose", false, "include pending diagnostics and terminal follow-ups for this page")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || !api.ValidProjectSlug(*project) || *limit < 1 || *limit > api.ProjectBackupScheduleHistoryMaxLimit ||
		flagWasSet(fs, "cursor") && *cursor == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres backup-schedule-issues --project PROJECT [--limit COUNT] [--cursor CURSOR] [--diagnose] [--json]", "postgres")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	page, err := client.ListProjectBackupScheduleIssues(context.Background(), *project, api.ProjectBackupSchedulePageOptions{
		Limit: *limit, Cursor: *cursor, Diagnose: *diagnose,
	})
	if err != nil {
		return printErr("Could not read PostgreSQL backup schedule issues", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(page))
	}
	if len(page.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No backup schedule issues on this page.")
	}
	for _, item := range page.Items {
		environments := make([]string, 0, len(item.Environments))
		limitingEnvironment := ""
		for _, environment := range item.Environments {
			environments = append(environments, environment.Environment)
			if environment.EnvironmentID == item.LimitingEnvironmentID {
				limitingEnvironment = environment.Environment
			}
		}
		status := item.FirstRunStatus
		if item.IssueCode == api.BackupScheduleIssueFirstRunOverdue {
			status = "overdue (" + status + ")"
		}
		_, _ = fmt.Fprintf(osStdout, "%s\t%s\t%s UTC\n  Environments\t%s\n",
			item.Database, status, item.DailyAtUTC, strings.Join(environments, ", "))
		if item.IssueCode == api.BackupScheduleIssueFirstRunOverdue {
			_, _ = fmt.Fprintf(osStdout, "  Reviewed deadline\t%s (%s)\n  Overdue by\t%s\n",
				item.DeadlineAt.UTC().Format(time.RFC3339Nano), limitingEnvironment,
				item.ObservedAt.Sub(*item.DeadlineAt).Truncate(time.Second))
		}
		if item.PendingDiagnostics != nil {
			renderPostgresBackupPendingDiagnostics(item.PendingDiagnostics, "  ")
		}
		renderPostgresBackupScheduleRecoveryReceipt(item.Recovery, "  ")
		if action := item.RecoveryNextStep; action != nil {
			_, _ = fmt.Fprintf(osStdout, "  Next step\t%s\n", strings.Join(action.CommandArgs, " "))
		} else if item.RecoveryStatus != nil {
			_, _ = fmt.Fprintf(osStdout, "  Inspect recovery\t%s\n", strings.Join(item.RecoveryStatus.CommandArgs, " "))
		} else if action := item.FollowUp; action != nil {
			_, _ = fmt.Fprintf(osStdout, "  Next step\t%s\n", strings.Join(action.CommandArgs, " "))
		}
		_, _ = fmt.Fprintf(osStdout, "  %s\n", strings.Join(item.FirstRun.CommandArgs, " "))
	}
	if page.NextCursor != "" {
		_, _ = fmt.Fprintf(osStdout, "Next page\t--cursor %s\n", page.NextCursor)
	}
	return 0
}
