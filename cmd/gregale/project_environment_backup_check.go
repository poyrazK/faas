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

func cmdProjectsEnvironmentBackupCheck(args []string) int {
	const command = "environment backup-check"
	fs := newFlagSet(command, flag.ContinueOnError)
	var maxAge time.Duration
	fs.Func("max-age", "explicit maximum archive capture age (defaults to the destination's saved policy)", func(value string) error {
		var err error
		maxAge, err = api.ParseManagedPostgresRestoreDrillMaxAge(value)
		return err
	})
	database := fs.String("database-id", "", "database UUID for the refresh")
	operation := fs.String("refresh-id", "", "backup refresh operation UUID to follow")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 || !api.ValidProjectSlug(fs.Arg(0)) || !api.ValidProjectEnvironmentSlug(fs.Arg(1)) {
		PrintUsage(os.Stderr, "usage: gregale "+command+" <project> <environment> [--max-age DURATION] [--database-id UUID --refresh-id UUID] [--json]", "projects environments backup-check")
		return 1
	}
	follow, err := api.ParseProjectEnvironmentBackupRefreshRef(*database, *operation)
	if err != nil {
		return printErr("Invalid backup refresh reference", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var report api.ProjectEnvironmentBackupCheckResponse
	if follow != nil {
		report, err = client.GetProjectEnvironmentBackupCheckForRefresh(ctx, fs.Arg(0), fs.Arg(1), maxAge, *follow)
	} else {
		report, err = client.GetProjectEnvironmentBackupCheck(ctx, fs.Arg(0), fs.Arg(1), maxAge)
	}
	if err != nil {
		return printErr("Could not check destination backups", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		renderEnvironmentBackupCheck(report, maxAge)
	}
	if !report.Ready() {
		return 1
	}
	return 0
}

func renderEnvironmentBackupCheck(report api.ProjectEnvironmentBackupCheckResponse, maxAge time.Duration) {
	if maxAge == 0 {
		maxAge = time.Duration(report.Policy.MaxAgeSeconds) * time.Second
	}
	_, _ = fmt.Fprintf(osStdout, "Portable backup check for %s/%s — %s [%s]\n  Maximum capture age %s (%s)\n",
		report.ProjectSlug, report.Environment, report.Status, report.Code, maxAge, report.MaxAgeSource)
	if report.FreshUntil != nil {
		_, _ = fmt.Fprintf(osStdout, "  Fresh until %s (%s remaining at check time, first expiring database %s)\n",
			report.FreshUntil.UTC().Format(time.RFC3339Nano), report.FreshUntil.Sub(report.EvaluatedAt), report.FirstExpiringDatabaseID)
	}
	if alert := report.ActiveAlert; alert != nil {
		_, _ = fmt.Fprintf(osStdout, "  Backup expiry alert %s [%s]\n", alert.Status, alert.Code)
		for _, database := range alert.Databases {
			_, _ = fmt.Fprintf(osStdout, "    %s archive %s reaches the age limit at %s\n      %s\n",
				database.DatabaseID, database.ArchiveID, database.FreshUntil.Format(time.RFC3339Nano), strings.Join(database.Action.CommandArgs, " "))
		}
	}
	if action := report.BatchFollowUp; action != nil {
		_, _ = fmt.Fprintf(osStdout, "  Review one backup refresh batch for %d databases\n    %s\n",
			action.EligibleDatabaseCount, strings.Join(action.CommandArgs, " "))
	}
	if action := report.ProactiveBatchFollowUp; action != nil {
		_, _ = fmt.Fprintf(osStdout, "  Review one early backup refresh batch for %d at-risk databases\n    %s\n",
			action.EligibleDatabaseCount, strings.Join(action.CommandArgs, " "))
	}
	steps := make(map[string]api.ProjectEnvironmentBackupNextStep, len(report.NextSteps))
	for _, step := range report.NextSteps {
		steps[step.DatabaseID] = step
	}
	for _, row := range report.Databases {
		check := row.BackupCheck
		_, _ = fmt.Fprintf(osStdout, "  %s  %s [%s]\n    %s\n", check.DatabaseID, check.Status, check.Code, check.Detail)
		for _, binding := range row.Bindings {
			_, _ = fmt.Fprintf(osStdout, "    %s / %s (%s)\n", binding.WorkloadSlug, binding.EnvironmentKey, binding.State)
		}
		if timing := row.ScheduleTiming; timing != nil {
			renderEnvironmentBackupScheduleTiming(timing, report.EvaluatedAt)
			if action := timing.FollowUp; action != nil && (report.ProactiveBatchFollowUp == nil || !row.CanPlanAtRiskRefresh()) {
				_, _ = fmt.Fprintf(osStdout, "    %s\n", strings.Join(action.CommandArgs, " "))
			}
		}
		if refresh := row.Refresh; refresh != nil {
			_, _ = fmt.Fprintf(osStdout, "    Backup refresh %s [%s]\n", refresh.OperationID, refresh.State)
			if refresh.ArchiveID != "" {
				_, _ = fmt.Fprintf(osStdout, "    Refresh archive %s\n", refresh.ArchiveID)
			}
			if refresh.ErrorCode != "" {
				_, _ = fmt.Fprintf(osStdout, "    Refresh failure [%s]\n", refresh.ErrorCode)
			}
		}
		if step, ok := steps[check.DatabaseID]; ok {
			_, _ = fmt.Fprintf(osStdout, "    Next step [%s] — %s\n", step.Kind, step.Instruction)
			if step.FailureCode != "" {
				_, _ = fmt.Fprintf(osStdout, "    Recorded failure [%s]\n", step.FailureCode)
			}
			if step.FollowUp != nil && (report.BatchFollowUp == nil || step.FollowUp.Code != "plan_backup_refresh") {
				_, _ = fmt.Fprintf(osStdout, "    %s\n", strings.Join(step.FollowUp.CommandArgs, " "))
			}
			check.Action = step.Action
		}
		renderPostgresBackupCheckEvidence("    ", maxAge, check)
	}
	if len(report.NextSteps) > 0 {
		if report.NextSteps[0].RetryWhen == "saved_policy_ready" {
			_, _ = fmt.Fprintln(osStdout, "  Retry promotion after the environment backup check is ready under the saved policy.")
		} else {
			_, _ = fmt.Fprintln(osStdout, "  Repeat the backup check with the same --max-age to confirm readiness.")
		}
	}
}

func renderEnvironmentBackupScheduleTiming(timing *api.ProjectEnvironmentBackupScheduleTiming, evaluatedAt time.Time) {
	_, _ = fmt.Fprintf(osStdout, "    Schedule timing [%s]\n", timing.Code)
	if timing.FreshUntil != nil {
		_, _ = fmt.Fprintf(osStdout, "    Current archive fresh until %s\n", timing.FreshUntil.UTC().Format(time.RFC3339Nano))
	}
	if timing.NextRunAt == nil {
		_, _ = fmt.Fprintln(osStdout, "    No backup schedule is configured.")
	} else {
		start := *timing.NextRunAt
		_, _ = fmt.Fprintf(osStdout, "    Scheduled start %s", start.UTC().Format(time.RFC3339Nano))
		if timing.FreshUntil != nil {
			switch headroom := timing.FreshUntil.Sub(start); {
			case headroom < 0:
				_, _ = fmt.Fprintf(osStdout, " (%s after expiry)", start.Sub(*timing.FreshUntil))
			case headroom == 0:
				_, _ = fmt.Fprint(osStdout, " (at expiry)")
			default:
				_, _ = fmt.Fprintf(osStdout, " (%s before expiry)", headroom)
			}
		}
		if !start.After(evaluatedAt) {
			_, _ = fmt.Fprint(osStdout, " [due]")
		}
		_, _ = fmt.Fprintln(osStdout)
		if timing.VerifyAfterDelivery != nil && !*timing.VerifyAfterDelivery {
			_, _ = fmt.Fprintln(osStdout, "    The scheduled archive requires manual verification after delivery.")
		}
	}
	if timing.ActiveRefreshID != "" {
		_, _ = fmt.Fprintf(osStdout, "    Active backup refresh %s\n", timing.ActiveRefreshID)
	}
	if forecast := timing.CompletionForecast; forecast != nil {
		printEnvironmentBackupCompletionForecast(*forecast)
	}
}

func printEnvironmentBackupCompletionForecast(forecast api.ProjectEnvironmentBackupCompletionForecast) {
	if forecast.Status == "estimated" {
		_, _ = fmt.Fprintf(osStdout, "    Estimated completion %s to %s (%d comparable runs) [%s]\n",
			forecast.EarliestCompletionAt.UTC().Format(time.RFC3339), forecast.LatestCompletionAt.UTC().Format(time.RFC3339),
			forecast.SampleCount, forecast.Reason)
	} else {
		_, _ = fmt.Fprintf(osStdout, "    Completion forecast unknown (%d comparable runs) [%s]\n", forecast.SampleCount, forecast.Reason)
	}
	if forecast.FollowUp != nil {
		_, _ = fmt.Fprintf(osStdout, "    %s\n", strings.Join(forecast.FollowUp.CommandArgs, " "))
	}
}
