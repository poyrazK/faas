package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresBackupSchedule(args []string) int {
	const command = "postgres backup-schedule"
	fs := newFlagSet(command, flag.ContinueOnError)
	at := fs.String("daily-at", "", "daily UTC time in HH:MM format")
	app := fs.String("bucket-app", "", "app that owns the destination bucket")
	bucket := fs.String("bucket", "", "private destination bucket name or ID")
	verify := fs.Bool("verify-after-delivery", false, "restore delivered backups into temporary databases using standard capacity and usage")
	off := fs.Bool("off", false, "disable the schedule")
	plan := fs.Bool("plan", false, "preview a change to the daily time")
	review := fs.Bool("review", false, "prepare a reviewed project schedule change")
	apply := fs.String("apply", "", "apply a reviewed schedule change by plan UUID")
	notifyFirstRun := fs.Bool("notify-first-run", false, "email the account or organization owner when the first backup reaches a final result")
	firstRunWebhook := fs.String("first-run-webhook", "", "send the first backup result to an existing app webhook (APP/WEBHOOK_ID)")
	firstRunOverdueWebhook := fs.String("first-run-overdue-webhook", "", "send an overdue first-run notice to an existing app webhook (APP/WEBHOOK_ID)")
	checkPlan := fs.String("check-plan", "", "read the first backup result for a reviewed plan UUID")
	requireHeadroom := fs.Bool("require-headroom", false, "fail unless the reviewed plan's first backup met its headroom")
	wait := fs.Bool("wait", false, "wait for the reviewed plan's first backup result")
	timeout := fs.Duration("timeout", 30*time.Minute, "maximum wait for the plan's first backup result")
	history := fs.Bool("history", false, "list applied changes to the project backup schedule")
	historyLimit := fs.Int("limit", api.ProjectBackupScheduleHistoryDefaultLimit, "maximum history entries per page (1–20)")
	historyCursor := fs.String("cursor", "", "next history cursor")
	project := fs.String("project", "", "project slug for a reviewed schedule operation")
	environment := fs.String("environment", "", "named environment for the schedule preview")
	allEnvironments := fs.Bool("all-environments", false, "preview the protected environments in the project")
	var environmentIDs repeatedFlag
	fs.Var(&environmentIDs, "environment-id", "exact protected environment UUID for a window preview (repeatable)")
	window := fs.String("window", "", "compare start times inside a UTC window (HH:MM-HH:MM)")
	minHeadroom := fs.Duration("min-headroom", 0, "minimum time between projected completion and expiry")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if historySet, limitSet, cursorSet := flagWasSet(fs, "history"), flagWasSet(fs, "limit"), flagWasSet(fs, "cursor"); historySet || limitSet || cursorSet {
		historyFlags := 2
		if limitSet {
			historyFlags++
		}
		if cursorSet {
			historyFlags++
		}
		if !*history || fs.NArg() != 1 || !api.ValidProjectSlug(*project) || fs.NFlag() != historyFlags ||
			*historyLimit < 1 || *historyLimit > api.ProjectBackupScheduleHistoryMaxLimit || cursorSet && *historyCursor == "" {
			PrintUsage(os.Stderr, "usage: gregale "+command+" DATABASE --project PROJECT --history [--limit COUNT] [--cursor CURSOR]", "postgres")
			return 1
		}
		return listPostgresBackupScheduleHistory(*project, fs.Arg(0), api.ProjectBackupScheduleHistoryOptions{Limit: *historyLimit, Cursor: *historyCursor})
	}
	var verifyAfterDelivery *bool
	var windowSet, dailyAtSet, minHeadroomSet, applySet, notifyFirstRunSet, firstRunWebhookSet, firstRunOverdueWebhookSet, checkPlanSet, requireHeadroomSet, waitSet, timeoutSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "verify-after-delivery":
			verifyAfterDelivery = verify
		case "window":
			windowSet = true
		case "daily-at":
			dailyAtSet = true
		case "min-headroom":
			minHeadroomSet = true
		case "apply":
			applySet = true
		case "notify-first-run":
			notifyFirstRunSet = true
		case "first-run-webhook":
			firstRunWebhookSet = true
		case "first-run-overdue-webhook":
			firstRunOverdueWebhookSet = true
		case "check-plan":
			checkPlanSet = true
		case "require-headroom":
			requireHeadroomSet = true
		case "wait":
			waitSet = true
		case "timeout":
			timeoutSet = true
		}
	})
	setting := *at != "" || *app != "" || *bucket != ""
	_, clockErr := api.ParseManagedPostgresBackupDailyTime(*at)
	validScope := *allEnvironments && *environment == "" || !*allEnvironments && api.ValidProjectEnvironmentSlug(*environment)
	if windowSet {
		validScope = *environment == "" && (*allEnvironments != (len(environmentIDs) != 0))
	}
	validHeadroom := *minHeadroom >= 0 && *minHeadroom%time.Second == 0
	validTiming := !windowSet && !*review && !minHeadroomSet && clockErr == nil ||
		!*review && windowSet && *window != "" && !dailyAtSet && validHeadroom ||
		*review && !windowSet && *allEnvironments && clockErr == nil && validHeadroom
	invalidPlan := *plan && (!validTiming || !api.ValidProjectSlug(*project) || !validScope ||
		*off || *app != "" || *bucket != "" || verifyAfterDelivery != nil)
	invalidSetting := !*plan && !applySet && !checkPlanSet && (*review || windowSet || minHeadroomSet || *project != "" || *environment != "" || *allEnvironments || *off && setting || verifyAfterDelivery != nil && !setting ||
		setting && (clockErr != nil || !api.ValidAppSlug(*app) || *bucket == ""))
	applyFlags := 2
	if notifyFirstRunSet {
		applyFlags++
	}
	if firstRunWebhookSet {
		applyFlags++
	}
	if firstRunOverdueWebhookSet {
		applyFlags++
	}
	invalidApply := applySet && (*apply == "" || !api.ValidProjectSlug(*project) || fs.NFlag() != applyFlags)
	checkFlags := 2
	if requireHeadroomSet {
		checkFlags++
	}
	if waitSet {
		checkFlags++
	}
	if timeoutSet {
		checkFlags++
	}
	invalidCheck := checkPlanSet && (*checkPlan == "" || !api.ValidProjectSlug(*project) || fs.NFlag() != checkFlags || timeoutSet && (!*wait || *timeout <= 0))
	if fs.NArg() != 1 || invalidPlan || invalidSetting || invalidApply || invalidCheck ||
		len(environmentIDs) != 0 && (!*plan || !windowSet) ||
		!applySet && (notifyFirstRunSet || firstRunWebhookSet || firstRunOverdueWebhookSet) || !checkPlanSet && (requireHeadroomSet || waitSet || timeoutSet) {
		PrintUsage(os.Stderr, "usage: gregale "+command+" DATABASE [--daily-at HH:MM --bucket-app APP --bucket BUCKET [--verify-after-delivery] | --off | --plan --daily-at HH:MM --project PROJECT (--environment ENVIRONMENT | --all-environments) | --plan --window HH:MM-HH:MM --project PROJECT (--all-environments | --environment-id UUID ...) [--min-headroom DURATION] | --plan --review --daily-at HH:MM --project PROJECT --all-environments [--min-headroom DURATION] | --apply PLAN_ID --project PROJECT [--notify-first-run] [--first-run-webhook APP/WEBHOOK_ID] [--first-run-overdue-webhook APP/WEBHOOK_ID] | --check-plan PLAN_ID --project PROJECT [--require-headroom] [--wait [--timeout DURATION]]]", "postgres")
		return 1
	}
	var webhook *api.BackupScheduleFirstRunWebhookRef
	if firstRunWebhookSet {
		destination, err := api.ParseBackupScheduleFirstRunWebhook(*firstRunWebhook)
		if err != nil {
			return printErr("Invalid first-run webhook", err)
		}
		webhook = &destination
	}
	var overdueWebhook *api.BackupScheduleFirstRunWebhookRef
	if firstRunOverdueWebhookSet {
		destination, err := api.ParseBackupScheduleFirstRunWebhook(*firstRunOverdueWebhook)
		if err != nil {
			return printErr("Invalid first-run overdue webhook", err)
		}
		overdueWebhook = &destination
	}
	minimumHeadroomSeconds := int64(*minHeadroom / time.Second)
	if windowSet {
		if _, err := api.ParseProjectBackupScheduleWindow(fs.Arg(0), *window, minimumHeadroomSeconds); err != nil {
			return printErr("Invalid PostgreSQL backup schedule window", err)
		}
		if err := api.ValidateProjectBackupScheduleImpactEnvironmentIDs(environmentIDs); err != nil {
			return printErr("Invalid PostgreSQL backup schedule environment", err)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if checkPlanSet {
		return checkPostgresBackupScheduleFirstRun(ctx, client, *project, *checkPlan, fs.Arg(0), *requireHeadroom, *wait, *timeout)
	}
	if applySet {
		receipt, err := client.ApplyProjectBackupScheduleChange(ctx, *project, *apply, api.ApplyProjectBackupScheduleChangeRequest{
			Database: fs.Arg(0), NotifyFirstRun: *notifyFirstRun, FirstRunWebhook: webhook, FirstRunOverdueWebhook: overdueWebhook,
		})
		if err != nil {
			return printErr("Could not apply the reviewed PostgreSQL backup schedule change", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(receipt))
		}
		_, _ = fmt.Fprintf(osStdout, "Applied plan %s\nDaily UTC start\t%s\nNext run\t%s\n",
			receipt.PlanID, receipt.DailyAtUTC, receipt.NextRunAt.UTC().Format(time.RFC3339))
		if receipt.NotifyFirstRun {
			_, _ = fmt.Fprintln(osStdout, "First-run email\trequested")
		}
		if destination := receipt.FirstRunWebhook; destination != nil {
			_, _ = fmt.Fprintf(osStdout, "First-run webhook\t%s/%s\n", destination.App, destination.WebhookID)
		}
		if destination := receipt.FirstRunOverdueWebhook; destination != nil {
			_, _ = fmt.Fprintf(osStdout, "First-run overdue webhook\t%s/%s\n", destination.App, destination.WebhookID)
		}
		return 0
	}
	if *review {
		result, err := client.PlanProjectBackupScheduleChange(ctx, *project, api.PlanProjectBackupScheduleChangeRequest{
			Database: fs.Arg(0), DailyAtUTC: *at, MinimumHeadroomSeconds: minimumHeadroomSeconds,
		})
		if err != nil {
			return printErr("Could not prepare the reviewed PostgreSQL backup schedule change", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(result))
		}
		_, _ = fmt.Fprintf(osStdout, "Plan\t%s\nExpires\t%s\nDaily UTC start\t%s → %s\nPrivate bucket\t%s (%s)\nVerify after delivery\t%t\n",
			result.ID, result.ExpiresAt.UTC().Format(time.RFC3339), result.CurrentDailyAtUTC, result.Impact.DailyAtUTC,
			result.BucketID, result.BucketAppID, result.Impact.VerifyAfterDelivery)
		renderPostgresBackupScheduleImpact(result.Impact)
		return 0
	}
	if windowSet {
		result, err := client.RecommendProjectBackupSchedule(ctx, *project, fs.Arg(0), *window, minimumHeadroomSeconds, environmentIDs)
		if err != nil {
			return printErr("Could not recommend a PostgreSQL backup schedule", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(result))
		}
		renderPostgresBackupScheduleRecommendations(result)
		return 0
	}
	if *allEnvironments {
		impact, err := client.PreviewProjectBackupScheduleImpact(ctx, *project, fs.Arg(0), *at, nil)
		if err != nil {
			return printErr("Could not preview PostgreSQL backup schedule impact", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(impact))
		}
		renderPostgresBackupScheduleImpact(impact)
		return 0
	}
	if *plan {
		preview, err := client.PreviewProjectEnvironmentBackupSchedule(ctx, *project, *environment, fs.Arg(0), *at)
		if err != nil {
			return printErr("Could not preview PostgreSQL backup schedule", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(preview))
		}
		renderPostgresBackupSchedulePreview(preview)
		return 0
	}
	database, err := postgresConditions.resolveRef(ctx, client, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	org := client.ProjectOrganization()
	if *off {
		if err := client.DeleteManagedPostgresBackupSchedule(ctx, org, database); err != nil {
			return printErr("Could not disable PostgreSQL backup schedule", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]string{"state": "disabled"}))
		}
		_, _ = fmt.Fprintln(osStdout, "Backup schedule disabled.")
		return 0
	}
	var schedule api.ManagedPostgresBackupSchedule
	if setting {
		id, err := resolveBucketRef(ctx, client, *app, *bucket)
		if err != nil {
			return printErr("Could not find destination bucket", err)
		}
		if verifyAfterDelivery != nil && *verifyAfterDelivery {
			_, _ = fmt.Fprintln(os.Stderr, "Verification uses a temporary database with standard provisioning capacity and usage.")
		}
		schedule, err = client.SetManagedPostgresBackupSchedule(ctx, org, database, api.SetManagedPostgresBackupScheduleRequest{
			DailyAtUTC: *at, BucketApp: *app, BucketID: id, VerifyAfterDelivery: verifyAfterDelivery,
		})
		if err != nil {
			return printErr("Could not set PostgreSQL backup schedule", err)
		}
	} else {
		schedule, err = client.GetManagedPostgresBackupSchedule(ctx, org, database)
		if err != nil {
			return printErr("Could not read PostgreSQL backup schedule", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(schedule))
	}
	renderPostgresBackupSchedule(schedule)
	return 0
}

func renderPostgresBackupScheduleRecommendations(result api.ProjectBackupScheduleRecommendations) {
	impact := result.Impact
	_, _ = fmt.Fprintf(osStdout, "%s / %s\nUTC window\t%s\nRequired headroom\t%s\nResult\t%s\n",
		impact.DatabaseName, impact.Project, result.WindowUTC, time.Duration(result.MinimumHeadroomSeconds)*time.Second, result.Status)
	if result.RecommendedDailyAtUTC != "" {
		_, _ = fmt.Fprintf(osStdout, "Recommended UTC start\t%s\n", result.RecommendedDailyAtUTC)
	}
	environments := make(map[string]string, len(impact.Environments))
	for _, row := range impact.Environments {
		environments[row.EnvironmentID] = row.Environment
	}
	_, _ = fmt.Fprintln(osStdout, "\nDaily UTC\tNext start (UTC)\tStatus\tLeast known headroom\tLimiting environment")
	for _, candidate := range result.Candidates {
		headroom := "unknown"
		environment := environments[candidate.LimitingEnvironmentID]
		if candidate.MinimumCompletionSecondsBeforeExpiry != nil {
			headroom = fmt.Sprintf("%.1f min", *candidate.MinimumCompletionSecondsBeforeExpiry/60)
		}
		_, _ = fmt.Fprintf(osStdout, "%s\t%s\t%s\t%s\t%s\n", candidate.DailyAtUTC,
			candidate.ProposedNextRunAt.UTC().Format(time.RFC3339), candidate.Status, headroom, environment)
	}
	_, _ = fmt.Fprintf(osStdout, "\nEnvironment evidence for %s UTC\n", impact.DailyAtUTC)
	renderPostgresBackupScheduleImpactEvidence(impact)
}

func renderPostgresBackupScheduleImpact(impact api.ProjectBackupScheduleImpact) {
	_, _ = fmt.Fprintf(osStdout, "%s / %s\nCurrent next run\t%s\nProposed next run\t%s\nImpact\t%s\n",
		impact.DatabaseName, impact.Project, impact.CurrentNextRunAt.UTC().Format(time.RFC3339),
		impact.ProposedNextRunAt.UTC().Format(time.RFC3339), impact.Status)
	renderPostgresBackupScheduleImpactEvidence(impact)
}

func renderPostgresBackupScheduleImpactEvidence(impact api.ProjectBackupScheduleImpact) {
	_, _ = fmt.Fprintf(osStdout, "Evaluated %d protected environments. %d use this database.\n", impact.EvaluatedEnvironmentCount, len(impact.Environments))
	if !impact.CoverageComplete {
		_, _ = fmt.Fprintln(osStdout, "Coverage incomplete. Some environment evidence could not be evaluated.")
	}
	for _, row := range impact.Environments {
		if row.EnvironmentID == impact.LimitingEnvironmentID {
			_, _ = fmt.Fprintf(osStdout, "Least known completion headroom\t%s (%s)\n",
				row.Environment, row.FreshUntil.Sub(*row.CompletionForecast.LatestCompletionAt))
			break
		}
	}
	for _, row := range impact.Environments {
		_, _ = fmt.Fprintf(osStdout, "\n%s\t%s [%s]\n", row.Environment, row.Status, row.Reason)
		if row.FreshUntil != nil {
			_, _ = fmt.Fprintf(osStdout, "  Fresh until\t%s\n", row.FreshUntil.UTC().Format(time.RFC3339))
		}
		if row.CompletionForecast != nil {
			printEnvironmentBackupCompletionForecast(*row.CompletionForecast)
			if latest := row.CompletionForecast.LatestCompletionAt; latest != nil {
				_, _ = fmt.Fprintf(osStdout, "  Completion headroom\t%s\n", row.FreshUntil.Sub(*latest))
			}
		}
	}
}

func renderPostgresBackupSchedulePreview(preview api.ProjectEnvironmentBackupSchedulePreview) {
	_, _ = fmt.Fprintf(osStdout, "%s / %s/%s\nCurrent next run\t%s\nProposed next run\t%s\nCurrent backup\t%s\n",
		preview.DatabaseName, preview.Project, preview.Environment, preview.CurrentNextRunAt.UTC().Format(time.RFC3339),
		preview.ProposedNextRunAt.UTC().Format(time.RFC3339), preview.BackupStatus)
	if preview.FreshUntil == nil {
		_, _ = fmt.Fprintln(osStdout, "A verified archive is required to compare completion with expiry.")
		return
	}
	_, _ = fmt.Fprintf(osStdout, "Fresh until\t%s\n", preview.FreshUntil.UTC().Format(time.RFC3339))
	if !preview.ProposedNextRunAt.Before(*preview.FreshUntil) {
		_, _ = fmt.Fprintln(osStdout, "The proposed start reaches or follows expiry.")
	}
	if forecast := preview.CompletionForecast; forecast != nil {
		_, _ = fmt.Fprintln(osStdout, "Projection uses timing from the current schedule.")
		printEnvironmentBackupCompletionForecast(*forecast)
		if latest := forecast.LatestCompletionAt; latest != nil {
			_, _ = fmt.Fprintf(osStdout, "Time before expiry at latest estimated completion\t%s\n", preview.FreshUntil.Sub(*latest))
		}
	}
}

func renderPostgresBackupSchedule(schedule api.ManagedPostgresBackupSchedule) {
	_, _ = fmt.Fprintf(osStdout, "State\t%s\nDaily at\t%s UTC\nBucket\t%s\nNext run\t%s\n",
		schedule.State, schedule.DailyAtUTC, schedule.BucketID, schedule.NextRunAt.UTC().Format(time.RFC3339))
	verification := "off"
	if schedule.VerifyAfterDelivery {
		verification = "on"
	}
	_, _ = fmt.Fprintf(osStdout, "Verify after delivery\t%s\n", verification)
	if schedule.LastSuccessAt != nil {
		_, _ = fmt.Fprintf(osStdout, "Last successful backup\t%s\nArchive key\t%s\n", schedule.LastSuccessAt.UTC().Format(time.RFC3339), schedule.LastArchive)
	}
	if schedule.LastError != "" {
		_, _ = fmt.Fprintf(osStdout, "Last error\t%s\n", schedule.LastError)
	}
}
