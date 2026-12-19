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
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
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
	app := fs.String("app", "", "app slug for the rehearsal view")
	scope := fs.String("scope", "", "app environment (defaults to the linked environment or default)")
	rehearsalMaxAge := fs.String("rehearsal-max-age", "24h", "maximum age of a passing app rehearsal")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() > 1 || (*app != "" && (fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "")) ||
		(*app == "" && (flagSet(fs, "app") || flagSet(fs, "scope") || flagSet(fs, "rehearsal-max-age"))) {
		PrintUsage(os.Stderr, "usage: gregale "+command+" status [DATABASE] [--max-age DURATION] [--app SLUG [--env SCOPE] [--rehearsal-max-age DURATION]]", "postgres")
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
	if *app != "" {
		return readAppPostgresRecoveryStatus(ctx, client, strings.TrimSpace(fs.Arg(0)), *app, *scope, age, *rehearsalMaxAge)
	}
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

func readAppPostgresRecoveryStatus(ctx context.Context, client *Client, database, app, environment string, maxAge time.Duration, rehearsalMaxAge string) int {
	rehearsalAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(rehearsalMaxAge)
	if err != nil {
		return printErr("Invalid rehearsal evidence age", err)
	}
	if !api.ValidAppSlug(app) || api.IsPreviewAppSlug(app) {
		return printErr("Invalid app", api.ErrValidation("--app must name a parent app by slug"))
	}
	environment, err = resolveEnvironmentFlagOrContext(environment)
	if err != nil {
		return printErr("Could not select an app environment", err)
	}
	scope := postgresdiagnosis.Scope(environment)
	if scope != api.DefaultEnvScope && !api.ValidProjectEnvironmentSlug(scope) {
		return printErr("Invalid scope", api.ErrValidation("select the default scope or a named project environment"))
	}
	target, err := resolveBoundPostgresTarget(ctx, client, app, scope, database)
	if err != nil {
		return printErr("Could not select the app recovery target", err)
	}
	if scope != api.DefaultEnvScope {
		review, err := client.GetAppReleaseReviewInEnvironment(ctx, app, scope)
		if err != nil {
			return printErr("Could not identify the app environment", err)
		}
		if review.AppID != target.AppID || review.ProjectID != target.ProjectID || review.Scope != scope ||
			!api.ValidPostgresAppRehearsalEnvironment(scope, review.ProjectID, review.EnvironmentID) {
			return printErr("Could not identify the app environment", api.ErrValidation("the selected app or environment changed"))
		}
		target.EnvironmentID = review.EnvironmentID
	}
	brief, err := postgresdiagnosis.ReadAppRecoveryBrief(ctx, client, target, maxAge, rehearsalAge)
	if err != nil {
		return printErr("Could not read app recovery status", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(brief))
	}
	printPostgresRecoveryStatus(brief.ManagedPostgresRecoveryBrief)
	_, _ = fmt.Fprintln(osStdout)
	renderPostgresRehearsalCheck(osStdout, brief.Database.Name, brief.AppRehearsal)
	if action := brief.RehearsalAction; action != nil {
		_, _ = fmt.Fprintf(osStdout, "  Rehearsal follow-up  %s\n", strings.Join(action.CommandArgs, " "))
	}
	if action := brief.RehearsalPlanAction; action != nil {
		_, _ = fmt.Fprintf(osStdout, "  Fresh rehearsal plan  %s\n", strings.Join(action.CommandArgs, " "))
	}
	return 0
}

func printPostgresRecoveryStatus(status api.ManagedPostgresRecoveryBrief) {
	db := status.Database
	_, _ = fmt.Fprintf(osStdout, "%s  %s  %s\n", db.Name, db.Status, db.Code)
	if proof := db.ScheduledEvidence; proof != nil {
		_, _ = fmt.Fprintf(osStdout, "Scheduled evidence %s  maximum age %s\n", proof.Status,
			time.Duration(proof.MaxAgeSeconds*float64(time.Second)))
		if proof.ScheduleRevision != "" {
			_, _ = fmt.Fprintf(osStdout, "Schedule revision %s\n", proof.ScheduleRevision)
		}
		if db.ScheduledGraceUntil != nil {
			_, _ = fmt.Fprintf(osStdout, "Awaiting scheduled verification. Alert grace until %s\n",
				db.ScheduledGraceUntil.UTC().Format(time.RFC3339))
		} else if proof.Status != "passed" {
			_, _ = fmt.Fprintln(osStdout, proof.Detail)
		}
	}
	if evidence := db.EffectiveEvidence(); evidence != nil {
		if attempt := evidence.LatestAttempt; attempt != nil {
			_, _ = fmt.Fprintf(osStdout, "Latest drill %s  %s  %s\n", attempt.RunID, attempt.Status, attempt.Step)
			if evidence.RequireScheduledChecks {
				for _, check := range attempt.CheckResults {
					if check.Status == "failed" || check.Status == "error" {
						_, _ = fmt.Fprintf(osStdout, "  %s  %s  %s\n", check.Name, check.Status, check.Code)
					}
				}
			}
		}
		if success := evidence.LastSuccess; success != nil && success.CheckedAt != nil {
			_, _ = fmt.Fprintf(osStdout, "Last passing check %s  %s\n", success.CheckedAt.UTC().Format(time.RFC3339), success.RunID)
		}
		if len(evidence.RunNowCommandArgs) > 0 {
			_, _ = fmt.Fprintln(osStdout, "Run scheduled drill  "+strings.Join(evidence.RunNowCommandArgs, " "))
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
			printPostgresRecoveryAlertAction(alert)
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
		if evidence := item.EffectiveEvidence(); evidence != nil {
			if evidence.LastSuccessAgeSeconds != nil {
				age = (time.Duration(*evidence.LastSuccessAgeSeconds * float64(time.Second))).String()
			}
			if evidence.LatestAttempt != nil {
				runID = evidence.LatestAttempt.RunID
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
