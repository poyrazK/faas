package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresBackupScheduleRecovery(args []string) int {
	fs := newFlagSet("postgres backup-schedule-recovery", flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	planID := fs.String("plan-id", "", "reviewed schedule plan UUID")
	status := fs.Bool("status", false, "read the recovery receipt for this reviewed plan")
	checkPromotion := fs.Bool("check-promotion", false, "recheck the current backup policies of reviewed environments with --status")
	wait := fs.Bool("wait", false, "wait for the linked recovery to finish with --status")
	timeout := fs.Duration("timeout", 30*time.Minute, "maximum recovery wait time")
	yes := fs.Bool("yes", false, "approve the exact reviewed recovery")
	operationID := fs.String("operation-id", "", "operation UUID from the recovery preview")
	digest := fs.String("plan-digest", "", "digest from the recovery preview")
	webhook := fs.String("recovery-webhook", "", "same-project APP/WEBHOOK_ID to notify when recovery finishes")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidProjectSlug(*project) || !validPostgresRestoreDrillRunID(*planID) ||
		(*checkPromotion || *wait) && !*status || *status && *yes || *yes && (!validPostgresRestoreDrillRunID(*operationID) || *digest == "") ||
		*timeout <= 0 || flagWasSet(fs, "timeout") && !*wait ||
		!*yes && (flagWasSet(fs, "operation-id") || flagWasSet(fs, "plan-digest") || flagWasSet(fs, "recovery-webhook")) {
		PrintUsage(os.Stderr, "usage: gregale postgres backup schedule recover <database> --project PROJECT --plan-id PLAN_ID [--status [--check-promotion] [--wait [--timeout DURATION]] | --yes --operation-id UUID --plan-digest DIGEST [--recovery-webhook APP/WEBHOOK_ID]] [--json]", "postgres")
		return 1
	}
	start := api.StartProjectBackupScheduleRecoveryRequest{
		StartManagedPostgresBackupRefreshRequest: api.StartManagedPostgresBackupRefreshRequest{PlanDigest: *digest},
	}
	if flagWasSet(fs, "recovery-webhook") {
		ref, err := api.ParseBackupScheduleFirstRunWebhook(*webhook)
		if err != nil {
			return printErr("Invalid recovery webhook", api.ErrValidation("use APP/WEBHOOK_ID with an app slug and webhook UUID"))
		}
		start.RecoveryWebhook = &ref
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *wait {
		database := fs.Arg(0)
		if !api.ValidManagedPostgresDatabaseName(database) && !validPostgresRestoreDrillRunID(database) {
			return printErr("Invalid database", api.ErrValidation("a database name or canonical UUID is required"))
		}
		return runPostgresBackupScheduleRecoveryWait(client, *project, *planID, database, *checkPromotion, *timeout)
	}
	if *status || *yes {
		var result api.ProjectBackupScheduleRecoveryStatus
		if *yes {
			result, err = client.StartProjectBackupScheduleRecoveryWithWebhook(context.Background(), *project, *planID, fs.Arg(0), *operationID, start)
		} else {
			result, err = client.GetProjectBackupScheduleRecoveryStatusWithOptions(context.Background(), *project, *planID, fs.Arg(0),
				api.ProjectBackupScheduleRecoveryStatusOptions{CheckPromotion: *checkPromotion})
		}
		if err != nil {
			return printErr("Could not read or admit PostgreSQL backup schedule recovery", err)
		}
		setBackupScheduleRecoveryStatusProfile(&result)
		code := printPostgresBackupScheduleRecoveryStatus(result)
		if code == 0 && result.PromotionRecheck != nil && result.PromotionRecheck.Status != api.BackupSchedulePromotionReady {
			return 1
		}
		return code
	}
	preview, err := client.PreviewProjectBackupScheduleRecovery(context.Background(), *project, *planID, fs.Arg(0))
	if err != nil {
		return printErr("Could not preview PostgreSQL backup schedule recovery", err)
	}
	preview.FirstRun.CommandArgs = devSetupProfileArgs(preview.FirstRun.CommandArgs)
	if preview.Approval != nil {
		preview.Approval.CommandArgs = devSetupProfileArgs(preview.Approval.CommandArgs)
	}
	if jsonOutput {
		return jsonOut(writeJSON(preview))
	}
	_, _ = fmt.Fprintf(osStdout, "%s (%s)\n  Reviewed plan\t%s\n  Recovery\t%s (%s)\n  First run\t%s",
		preview.Database, preview.DatabaseID, preview.PlanID, preview.Status, preview.ReasonCode, preview.FirstRunStatus)
	if preview.FirstRunErrorCode != "" {
		_, _ = fmt.Fprintf(osStdout, " (%s)", preview.FirstRunErrorCode)
	}
	_, _ = fmt.Fprintln(osStdout)
	if plan := preview.RefreshPlan; plan != nil {
		_, _ = fmt.Fprintf(osStdout, "  Private bucket\t%s/%s\n  Daily schedule\t%s UTC\n  %s\n  Approve refresh\t%s\n",
			plan.BucketAppID, plan.BucketID, plan.DailyAtUTC, plan.PromotionReadinessNotice, devSetupShellCommand(preview.Approval.CommandArgs))
	} else if preview.ReasonCode == api.BackupScheduleRecoveryAlreadyStarted {
		follow := preview.RecoveryStatusCheck(client.ProjectOrganization())
		_, _ = fmt.Fprintf(osStdout, "  Inspect recovery	%s\n", devSetupShellCommand(devSetupProfileArgs(follow.CommandArgs)))
	} else {
		_, _ = fmt.Fprintf(osStdout, "  Inspect first run\t%s\n", devSetupShellCommand(preview.FirstRun.CommandArgs))
	}
	return 0
}

type postgresBackupScheduleRecoveryWaitResult struct {
	*api.ProjectBackupScheduleRecoveryStatus
	Wait postgresBackupScheduleRecoveryWaitOutcome `json:"wait"`
}

type postgresBackupScheduleRecoveryWaitOutcome struct {
	Status            string   `json:"status"`
	Message           string   `json:"message,omitempty"`
	ResumeCommandArgs []string `json:"resume_command_args,omitempty"`
}

func runPostgresBackupScheduleRecoveryWait(client *api.Client, project, planID, database string, checkPromotion bool, timeout time.Duration) int {
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, timeout)
	defer cancel()

	status, err := waitForPostgresBackupScheduleRecovery(ctx, client, project, planID, database, checkPromotion, 3*time.Second)
	result := postgresBackupScheduleRecoveryWaitResult{}
	scope := api.ProjectBackupScheduleRecoveryScope{Project: project, PlanID: planID, DatabaseID: database}
	if status.Recovery.Status != "" {
		setBackupScheduleRecoveryStatusProfile(&status)
		result.ProjectBackupScheduleRecoveryStatus = &status
		scope = status.ProjectBackupScheduleRecoveryScope
	}
	exit := 1
	switch {
	case err != nil && ctx.Err() == context.DeadlineExceeded:
		result.Wait.Status, exit = "timed_out", 3
	case err != nil && ctx.Err() == context.Canceled:
		result.Wait.Status, exit = "interrupted", 130
	case err != nil:
		result.Wait.Status, result.Wait.Message = "read_failed", redactErrorText(err.Error())
	case status.Recovery.Status == api.BackupScheduleRecoveryNotStarted:
		result.Wait.Status = api.BackupScheduleRecoveryNotStarted
		result.Wait.Message = "Preview and approve the recovery before waiting."
	case status.Recovery.Status == api.BackupScheduleRecoveryFailed:
		result.Wait.Status = api.BackupScheduleRecoveryFailed
	case status.Recovery.Status == api.BackupScheduleRecoveryVerified:
		result.Wait.Status, exit = api.BackupScheduleRecoveryVerified, 0
		if status.PromotionRecheck != nil && status.PromotionRecheck.Status != api.BackupSchedulePromotionReady {
			result.Wait.Status, exit = "promotion_blocked", 1
		}
	}
	if err != nil {
		statusArgs := scope.RecoveryStatusCheck(client.ProjectOrganization()).CommandArgs
		result.Wait.ResumeCommandArgs = devSetupProfileArgs(statusArgs)
		result.Wait.ResumeCommandArgs = append(result.Wait.ResumeCommandArgs, "--wait", "--timeout", timeout.String())
		if checkPromotion {
			result.Wait.ResumeCommandArgs = append(result.Wait.ResumeCommandArgs, "--check-promotion")
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
		return exit
	}
	if result.ProjectBackupScheduleRecoveryStatus != nil {
		printPostgresBackupScheduleRecoveryStatus(status)
	}
	_, _ = fmt.Fprintf(osStdout, "  Wait\t%s\n", result.Wait.Status)
	if result.Wait.Message != "" {
		_, _ = fmt.Fprintln(osStdout, result.Wait.Message)
	}
	if len(result.Wait.ResumeCommandArgs) != 0 {
		_, _ = fmt.Fprintf(osStdout, "  Resume\t%s\n", devSetupShellCommand(result.Wait.ResumeCommandArgs))
	}
	return exit
}

func waitForPostgresBackupScheduleRecovery(ctx context.Context, client *api.Client, project, planID, database string, checkPromotion bool, interval time.Duration) (api.ProjectBackupScheduleRecoveryStatus, error) {
	latest, err := readPostgresOperationWithRetry(ctx, interval, func(ctx context.Context) (api.ProjectBackupScheduleRecoveryStatus, error) {
		return client.GetProjectBackupScheduleRecoveryStatus(ctx, project, planID, database)
	})
	if err != nil {
		return api.ProjectBackupScheduleRecoveryStatus{}, err
	}
	readLinked := func(check bool) (api.ProjectBackupScheduleRecoveryStatus, error) {
		next, err := readPostgresOperationWithRetry(ctx, interval, func(ctx context.Context) (api.ProjectBackupScheduleRecoveryStatus, error) {
			return client.GetProjectBackupScheduleRecoveryStatusWithOptions(ctx, project, planID, latest.DatabaseID,
				api.ProjectBackupScheduleRecoveryStatusOptions{CheckPromotion: check})
		})
		if err != nil {
			return latest, err
		}
		if next.ProjectID != latest.ProjectID || next.Recovery.OperationID != latest.Recovery.OperationID ||
			check && next.Recovery.Status != api.BackupScheduleRecoveryVerified {
			return latest, api.ErrValidation("the linked recovery changed while waiting")
		}
		return next, nil
	}
	for latest.Recovery.Status == api.BackupScheduleRecoveryInProgress {
		if err := sleepContext(ctx, interval); err != nil {
			return latest, err
		}
		latest, err = readLinked(false)
		if err != nil {
			return latest, err
		}
	}
	if !checkPromotion || latest.Recovery.Status != api.BackupScheduleRecoveryVerified {
		return latest, nil
	}
	for {
		latest, err = readLinked(true)
		if err != nil || !retryBackupSchedulePromotionRecheck(latest.PromotionRecheck) {
			return latest, err
		}
		if err := sleepContext(ctx, interval); err != nil {
			return latest, err
		}
	}
}

func retryBackupSchedulePromotionRecheck(recheck *api.BackupSchedulePromotionRecheck) bool {
	if recheck == nil || recheck.Status != api.BackupSchedulePromotionIncomplete {
		return false
	}
	retry := false
	for _, environment := range recheck.Environments {
		if environment.Status != api.BackupSchedulePromotionIncomplete {
			continue
		}
		switch environment.ReasonCode {
		case api.BackupSchedulePromotionCheckUnavailable, api.BackupSchedulePromotionEvidenceIncomplete:
			retry = true
		default:
			return false
		}
	}
	return retry
}

func setBackupScheduleRecoveryStatusProfile(result *api.ProjectBackupScheduleRecoveryStatus) {
	result.FirstRun.CommandArgs = devSetupProfileArgs(result.FirstRun.CommandArgs)
	for i := range result.PromotionChecks {
		check := &result.PromotionChecks[i]
		check.CommandArgs = devSetupProfileArgs(check.CommandArgs)
	}
	if result.PromotionRecheck == nil {
		return
	}
	for _, environment := range result.PromotionRecheck.Environments {
		check := environment.BackupCheck
		if check == nil {
			continue
		}
		for _, database := range check.Databases {
			if action := database.BackupCheck.Action; action != nil {
				action.CommandArgs = devSetupProfileArgs(action.CommandArgs)
			}
		}
		for _, step := range check.NextSteps {
			if step.Action != nil {
				step.Action.CommandArgs = devSetupProfileArgs(step.Action.CommandArgs)
			}
		}
	}
}

func printPostgresBackupScheduleRecoveryStatus(result api.ProjectBackupScheduleRecoveryStatus) int {
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	receipt := result.Recovery
	_, _ = fmt.Fprintf(osStdout, "%s (%s)\n  Reviewed plan\t%s\n  First run\t%s\n  Recovery\t%s\n",
		result.Database, result.DatabaseID, result.PlanID, result.FirstRunStatus, receipt.Status)
	if receipt.OperationID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Operation\t%s (%s)\n", receipt.OperationID, receipt.RefreshState)
	}
	if receipt.ErrorCode != "" {
		_, _ = fmt.Fprintf(osStdout, "  Refresh error\t%s\n", receipt.ErrorCode)
	}
	if receipt.VerificationRunID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Verification run\t%s\n", receipt.VerificationRunID)
	}
	if delivery := receipt.WebhookDelivery; delivery != nil {
		_, _ = fmt.Fprintf(osStdout, "  Recovery webhook\t%s (%d attempts)\n", delivery.Status, delivery.Attempt)
		if delivery.DeliveryID != "" {
			_, _ = fmt.Fprintf(osStdout, "  Webhook delivery\t%s\n", delivery.DeliveryID)
		}
	}
	if recheck := result.PromotionRecheck; recheck != nil {
		_, _ = fmt.Fprintf(osStdout, "  Promotion backup gate\t%s\n", recheck.Status)
		for _, row := range recheck.Environments {
			_, _ = fmt.Fprintf(osStdout, "  %s\t%s (%s)\n", row.Environment, row.Status, row.ReasonCode)
			if row.ReviewedDatabaseBound != nil && !*row.ReviewedDatabaseBound {
				_, _ = fmt.Fprintln(osStdout, "    The reviewed database is absent from the current inventory.")
			}
			if check := row.BackupCheck; check != nil {
				for _, database := range check.Databases {
					evidence := database.BackupCheck
					if evidence.Passed {
						_, _ = fmt.Fprintf(osStdout, "    %s\tverified archive %s\n", evidence.DatabaseID, evidence.LatestArchiveID)
					} else {
						_, _ = fmt.Fprintf(osStdout, "    %s\t%s (%s)\n", evidence.DatabaseID, evidence.Status, evidence.Code)
						if evidence.Action != nil {
							_, _ = fmt.Fprintf(osStdout, "      %s\n", devSetupShellCommand(evidence.Action.CommandArgs))
						}
					}
				}
			}
		}
	}
	for _, check := range result.PromotionChecks {
		_, _ = fmt.Fprintf(osStdout, "  Check %s\t%s\n", check.Environment, devSetupShellCommand(check.CommandArgs))
	}
	return 0
}
