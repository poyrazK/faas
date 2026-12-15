package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresRecovery(args []string) int {
	const command = "postgres recovery"
	if len(args) > 0 && args[0] == "alerts" {
		return cmdPostgresRecoveryAlerts(args[1:])
	}
	if len(args) == 0 || args[0] != "status" {
		PrintUsage(os.Stderr, "usage: gregale "+command+" <status|alerts>", "postgres")
		return 1
	}
	fs := newFlagSet(command+" status", flag.ContinueOnError)
	maxAge := fs.String("max-age", api.ManagedPostgresRecoveryDefaultMaxAge.String(), "maximum age of a passing restore drill, such as 7d")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() > 1 {
		PrintUsage(os.Stderr, "usage: gregale "+command+" status [DATABASE] [--max-age DURATION]", "postgres")
		return 1
	}
	age, err := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAge)
	if err != nil {
		return printErr("Invalid recovery evidence age", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, org := context.Background(), client.ProjectOrganization()
	if fs.NArg() == 1 {
		id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
		if err != nil {
			return printErr("Could not find managed PostgreSQL database", err)
		}
		status, err := client.GetManagedPostgresRecoveryStatus(ctx, org, id, age)
		if err != nil {
			return printErr("Could not read PostgreSQL recovery status", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(status))
		}
		printPostgresRecoveryStatus(status)
		return 0
	}
	report, err := client.GetManagedPostgresRecoveryReport(ctx, org, age)
	if err != nil {
		return printErr("Could not read PostgreSQL recovery report", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	printPostgresRecoveryReport(report)
	return 0
}

func printPostgresRecoveryStatus(status api.ManagedPostgresRecoveryBrief) {
	db := status.Database
	_, _ = fmt.Fprintf(osStdout, "%s  %s  %s\n", db.Name, db.Status, db.Code)
	if db.Evidence != nil {
		if attempt := db.Evidence.LatestAttempt; attempt != nil {
			_, _ = fmt.Fprintf(osStdout, "Latest drill %s  %s  %s\n", attempt.RunID, attempt.Status, attempt.Step)
		}
		if success := db.Evidence.LastSuccess; success != nil && success.CheckedAt != nil {
			_, _ = fmt.Fprintf(osStdout, "Last passing check %s  %s\n", success.CheckedAt.UTC().Format(time.RFC3339), success.RunID)
		}
	}
	if schedule := db.Schedule; schedule != nil {
		_, _ = fmt.Fprintf(osStdout, "Schedule %s  next due %s\n", schedule.Status, schedule.NextDueAt.UTC().Format(time.RFC3339))
		if schedule.RetryAt != nil {
			_, _ = fmt.Fprintf(osStdout, "Schedule retry %s  %s\n", schedule.RetryAt.UTC().Format(time.RFC3339), schedule.Code)
		}
	}
	for _, alert := range db.Alerts {
		if alert.ResolvedAt == nil {
			_, _ = fmt.Fprintf(osStdout, "Open alert %s  email %s\n", alert.Code, alert.EmailStatus)
			printRecoveryBackupAlertAction(alert)
		}
	}
	if backup := db.PortableBackup; backup != nil {
		_, _ = fmt.Fprintf(osStdout, "Portable backup  %s\n", backup.State)
		if backup.VerificationPending {
			_, _ = fmt.Fprintln(osStdout, "Automatic verification  queued")
			if backup.VerificationBlocker != "" {
				_, _ = fmt.Fprintf(osStdout, "Queue blocker  %s\n", backup.VerificationBlocker)
			}
		}
		if backup.LastDeliveredAt != nil {
			_, _ = fmt.Fprintf(osStdout, "Last delivered %s  archive %s  verified %t\n", backup.LastDeliveredAt.UTC().Format(time.RFC3339), backup.LatestArchiveID, backup.VerifiedLatest)
		}
		if pass := backup.LastPassed; pass != nil && pass.CheckedAt != nil {
			_, _ = fmt.Fprintf(osStdout, "Last verified %s  archive %s  run %s\n", pass.CheckedAt.UTC().Format(time.RFC3339), pass.ArchiveID, pass.RunID)
		}
		if latest := backup.LatestRun; latest != nil {
			_, _ = fmt.Fprintf(osStdout, "Latest verification %s  %s\n", latest.RunID, latest.State)
			if latest.ErrorCode != "" {
				_, _ = fmt.Fprintf(osStdout, "Verification error %s\n", latest.ErrorCode)
			}
			if latest.CleanupCode != "" {
				_, _ = fmt.Fprintf(osStdout, "Verification cleanup %s\n", latest.CleanupCode)
			}
		}
		if fail := backup.FailedRun; fail != nil && (backup.LatestRun == nil || backup.LatestRun.RunID != fail.RunID) {
			_, _ = fmt.Fprintf(osStdout, "Current archive failed verification %s (%s)\n", fail.RunID, fail.ErrorCode)
		}
		if backup.Action != nil {
			_, _ = fmt.Fprintf(osStdout, "Backup follow-up  %s\n", strings.Join(backup.Action.CommandArgs, " "))
		}
	}
	if status.Action != nil {
		_, _ = fmt.Fprintf(osStdout, "Next  %s\n", strings.Join(status.Action.CommandArgs, " "))
	}
}

func printPostgresRecoveryReport(report api.ManagedPostgresRecoveryReport) {
	_, _ = fmt.Fprintf(osStdout, "%d of %d PostgreSQL databases need restore drill attention\n", report.NeedsAttentionCount, len(report.Items))
	if len(report.Items) == 0 {
		return
	}
	w := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	hasBackups := slices.ContainsFunc(report.Items, func(item api.ManagedPostgresRecoveryItem) bool { return item.PortableBackup != nil })
	header := "DATABASE\tDRILL STATUS\tLAST PASS AGE\tNEXT DUE (UTC)\tREASON\tNEXT ACTION\tLATEST RUN"
	if hasBackups {
		header += "\tPORTABLE BACKUP"
	}
	_, _ = fmt.Fprintln(w, header)
	for _, item := range report.Items {
		age, due, runID := "-", "-", "-"
		if item.Evidence != nil {
			if item.Evidence.LastSuccessAgeSeconds != nil {
				age = (time.Duration(*item.Evidence.LastSuccessAgeSeconds) * time.Second).String()
			}
			if item.Evidence.LatestAttempt != nil {
				runID = item.Evidence.LatestAttempt.RunID
			}
		}
		if item.Schedule != nil {
			due = item.Schedule.NextDueAt.UTC().Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s", item.Name, item.Status, age, due, item.Code, item.NextAction, runID)
		if hasBackups {
			backupState := "-"
			if item.PortableBackup != nil {
				backupState = item.PortableBackup.State
				if item.PortableBackup.VerificationPending {
					backupState += " (verification queued)"
				}
			}
			_, _ = fmt.Fprintf(w, "\t%s", backupState)
		}
		_, _ = fmt.Fprintln(w)
	}
	_ = w.Flush()
}
