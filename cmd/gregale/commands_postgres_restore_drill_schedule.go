package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresRestoreDrillSchedule(args []string) int {
	const command = "postgres drill schedule"
	const usage = "usage: gregale " + command + " <plan|setup|verify|set|update|status|disable|run-now> DATABASE"
	if len(args) == 0 {
		PrintUsage(os.Stderr, usage, "postgres")
		return 1
	}
	switch args[0] {
	case "plan":
		return cmdPostgresRestoreDrillSchedulePlan(args[1:])
	case "setup":
		return cmdPostgresRestoreDrillScheduleSetup(args[1:])
	case "verify":
		return cmdPostgresRestoreDrillScheduleVerify(args[1:])
	case "run-now":
		return cmdPostgresRestoreDrillScheduleRunNow(args[1:])
	case "update":
		return cmdPostgresRestoreDrillScheduleUpdate(args[1:])
	}
	fs := newFlagSet(command+" "+args[0], flag.ContinueOnError)
	var req api.SetManagedPostgresRestoreDrillScheduleRequest
	var every, table, checkFile *string
	var createOnly *bool
	switch args[0] {
	case "set":
		every = fs.String("every", "", "cadence from 1h to 30d")
		table = fs.String("expect-table", "", "optional schema.table to check")
		checkFile = fs.String("checks", "", "JSON file with named row checks")
		createOnly = fs.Bool("create-only", false, "return a conflict if a schedule already exists")
	case "status", "disable":
	default:
		PrintUsage(os.Stderr, usage, "postgres")
		return 1
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale "+command+" "+args[0]+" DATABASE", "postgres")
		return 1
	}
	if args[0] == "set" {
		cadence, err := api.ParseManagedPostgresRestoreDrillScheduleCadence(*every)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "--every must be a whole-second duration from 1h to 30d")
			return 1
		}
		if !api.ValidManagedPostgresRestoreDrillTable(*table) {
			_, _ = fmt.Fprintln(os.Stderr, "--expect-table must be an unquoted schema.table name")
			return 1
		}
		req = api.SetManagedPostgresRestoreDrillScheduleRequest{EverySeconds: cadence, ExpectTable: *table, CreateOnly: *createOnly}
		if flagSet(fs, "checks") {
			req.Checks, err = readRestoreDrillChecks(*checkFile)
			if err != nil {
				return printErr("Could not load restore drill checks", err)
			}
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	var schedule api.ManagedPostgresRestoreDrillSchedule
	switch args[0] {
	case "set":
		schedule, err = client.SetManagedPostgresRestoreDrillSchedule(ctx, org, id, req)
	case "disable":
		schedule, err = client.DisableManagedPostgresRestoreDrillSchedule(ctx, org, id)
	case "status":
		schedule, err = client.GetManagedPostgresRestoreDrillSchedule(ctx, org, id)
	}
	if err != nil {
		return printErr("Could not "+args[0]+" restore drill schedule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(schedule))
	}
	printPostgresRestoreDrillSchedule(schedule)
	return 0
}

func cmdPostgresRestoreDrillSchedulePlan(args []string) int {
	const command = "postgres drill schedule plan"
	fs := newFlagSet(command, flag.ContinueOnError)
	every := fs.String("every", "", "cadence from 1h to 30d")
	maxAge := fs.String("max-age", "", "maximum age for strict recovery evidence")
	table := fs.String("expect-table", "", "optional schema.table to check")
	checkFile := fs.String("checks", "", "JSON file with named row checks")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *checkFile == "" {
		PrintUsage(os.Stderr, "usage: gregale "+command+" DATABASE --every DURATION --max-age DURATION --checks FILE", "postgres")
		return 1
	}
	cadence, err := api.ParseManagedPostgresRestoreDrillScheduleCadence(*every)
	if err != nil {
		return printErr("Invalid schedule cadence", err)
	}
	age, err := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAge)
	if err != nil {
		return printErr("Invalid recovery evidence age", err)
	}
	checks, err := readRestoreDrillChecks(*checkFile)
	if err != nil {
		return printErr("Could not load restore drill checks", err)
	}
	req := api.ManagedPostgresRestoreDrillSchedulePlanRequest{
		EverySeconds: cadence, MaxAge: age, ExpectTable: *table, Checks: checks, ChecksFile: *checkFile,
	}
	if err := req.Validate(); err != nil {
		return printErr("Invalid schedule setup", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	plan, err := client.PlanManagedPostgresRestoreDrillSchedule(ctx, org, id, req)
	if err != nil {
		return printErr("Could not plan restore drill schedule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(plan))
	}
	printPostgresRestoreDrillSchedulePlan(plan, age)
	return 0
}

func printPostgresRestoreDrillSchedulePlan(plan api.ManagedPostgresRestoreDrillScheduleSetupPlan, age time.Duration) {
	_, _ = fmt.Fprintf(osStdout, "Restore drill schedule plan for %s  %s (%s)\n%s\n", plan.SourceDatabaseID, plan.Status, plan.Code, plan.Detail)
	_, _ = fmt.Fprintf(osStdout, "  Cadence %s  freshness limit %s\n  Row checks %s\n",
		time.Duration(plan.EverySeconds)*time.Second, age, strings.Join(plan.CheckNames, ", "))
	if plan.ProjectedFirstDueAt != nil {
		_, _ = fmt.Fprintln(osStdout, "  First recurring slot if created now "+plan.ProjectedFirstDueAt.Format(time.RFC3339))
	}
	if capacity := plan.BranchCapacity; capacity != nil {
		_, _ = fmt.Fprintf(osStdout, "  Branch slots available %d of %d\n", capacity.Available, capacity.Limit)
	}
	for _, warning := range plan.Warnings {
		if warning.Code != plan.Code {
			_, _ = fmt.Fprintln(osStdout, "  Warning "+warning.Detail)
		}
	}
	for _, step := range plan.Steps {
		_, _ = fmt.Fprintln(osStdout, "\n"+step.Detail)
		_, _ = fmt.Fprintln(osStdout, "  "+step.CommandLine())
	}
}

func cmdPostgresRestoreDrillScheduleUpdate(args []string) int {
	const command = "postgres drill schedule update"
	fs := newFlagSet(command, flag.ContinueOnError)
	every := fs.String("every", "", "new cadence from 1h to 30d")
	clear := fs.Bool("clear-checks", false, "remove saved row checks")
	checkFile := fs.String("checks", "", "JSON file with replacement named row checks")
	dryRun := fs.Bool("dry-run", false, "preview the schedule update")
	revision := fs.String("schedule-revision", "", "active revision from the preview")
	digest := fs.String("review-digest", "", "digest of the replacement reviewed in the preview")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale "+command+" DATABASE [--every DURATION] [--checks FILE | --clear-checks] [--dry-run | --schedule-revision UUID [--review-digest SHA256]]", "postgres")
		return 1
	}
	req := api.UpdateManagedPostgresRestoreDrillScheduleRequest{ClearChecks: *clear, ScheduleRevision: *revision, ReviewDigest: *digest}
	if flagSet(fs, "checks") {
		if *checkFile == "" {
			return printErr("Invalid schedule update", api.ErrValidation("--checks requires a replacement manifest path"))
		}
		checks, err := readRestoreDrillChecks(*checkFile)
		if err != nil {
			return printErr("Could not load replacement row checks", err)
		}
		req.Checks = checks
	}
	if flagSet(fs, "every") {
		cadence, err := api.ParseManagedPostgresRestoreDrillScheduleCadence(*every)
		if err != nil {
			return printErr("Invalid schedule update", err)
		}
		req.EverySeconds = &cadence
	}
	if err := req.Validate(); err != nil {
		return printErr("Invalid schedule update", err)
	}
	if *dryRun && (flagSet(fs, "schedule-revision") || flagSet(fs, "review-digest")) {
		return printErr("Invalid schedule update", api.ErrValidation("--dry-run reads the active revision and produces the review digest"))
	}
	if !*dryRun && req.ScheduleRevision == "" {
		return printErr("Invalid schedule update", api.ErrValidation("use --dry-run to get the revision, then apply with --schedule-revision"))
	}
	if !*dryRun && len(req.Checks) > 0 && req.ReviewDigest == "" {
		return printErr("Invalid schedule update", api.ErrValidation("use --dry-run to review replacement checks and get --review-digest"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	var schedule api.ManagedPostgresRestoreDrillSchedule
	if *dryRun {
		schedule, err = client.PreviewManagedPostgresRestoreDrillScheduleUpdate(ctx, org, id, req)
		if err == nil {
			err = schedule.UpdatePreview.WithChecksFile(*checkFile)
		}
	} else {
		schedule, err = client.UpdateManagedPostgresRestoreDrillSchedule(ctx, org, id, req)
	}
	if err != nil {
		return printErr("Could not update restore drill schedule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(schedule))
	}
	printPostgresRestoreDrillSchedule(schedule)
	return 0
}

func cmdPostgresRestoreDrillScheduleRunNow(args []string) int {
	fs := newFlagSet("postgres drill schedule run", flag.ContinueOnError)
	requestID := fs.String("request-id", "", "reuse this UUID after an uncertain request")
	revision := fs.String("schedule-revision", "", "require this active schedule revision")
	wait := fs.Bool("wait", false, "wait for the check and cleanup to finish")
	timeout := fs.Duration("timeout", 10*time.Minute, "wait deadline")
	interval := fs.Duration("poll-interval", 2*time.Second, "time between status reads")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *timeout <= 0 || *interval <= 0 {
		PrintUsage(os.Stderr, "usage: gregale postgres drill schedule run DATABASE [--schedule-revision UUID] [--request-id UUID] [--wait]", "postgres")
		return 1
	}
	if *requestID == "" && !flagSet(fs, "request-id") {
		*requestID = uuid.NewString()
	}
	req := api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: *requestID, ScheduleRevision: *revision}
	if err := req.Validate(); err != nil {
		return printErr("Invalid scheduled restore drill request", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, org := context.Background(), client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	run, err := client.RunManagedPostgresRestoreDrillSchedule(ctx, org, id, req)
	if err != nil {
		var apiError *api.APIError
		if errors.As(err, &apiError) && apiError.Problem.Status >= 400 && apiError.Problem.Status < 500 && apiError.Problem.Status != http.StatusRequestTimeout {
			return printErr("Could not start scheduled restore drill", err)
		}
		args := append(restoreDrillCommandPrefix(org), "schedule", "run", id, "--request-id", req.RequestID)
		if req.ScheduleRevision != "" {
			args = append(args, "--schedule-revision", req.ScheduleRevision)
		}
		if *wait {
			args = append(args, "--wait", "--timeout", timeout.String(), "--poll-interval", interval.String())
		}
		return reportUnconfirmedRestoreDrillStart(id, req, append(args, "--json"), err)
	}
	if !*wait {
		return printPostgresRestoreDrill(run)
	}
	return finishPostgresRestoreDrill(ctx, client, org, id, run, *timeout, *interval)
}

func reportUnconfirmedRestoreDrillStart(database string, request api.RunManagedPostgresRestoreDrillScheduleRequest, resume []string, err error) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(struct {
			Status           string   `json:"status"`
			Code             string   `json:"code"`
			SourceDatabaseID string   `json:"source_database_id"`
			RequestID        string   `json:"request_id"`
			RunID            string   `json:"run_id"`
			ScheduleRevision string   `json:"schedule_revision,omitempty"`
			ResumeArgs       []string `json:"resume_command_args"`
		}{
			Status: "interrupted", Code: "restore_drill_schedule_run_unconfirmed",
			SourceDatabaseID: database, RequestID: request.RequestID, RunID: request.RunID(database),
			ScheduleRevision: request.ScheduleRevision, ResumeArgs: resume,
		})); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStderr, "Scheduled restore drill submission is unconfirmed. Retry with %s\n", devSetupShellCommand(resume))
	}
	return printErr("Could not confirm scheduled restore drill submission", err)
}

func printPostgresRestoreDrillSchedule(schedule api.ManagedPostgresRestoreDrillSchedule) {
	_, _ = fmt.Fprintf(osStdout, "Restore drill schedule for %s: %s (%s)\n", schedule.SourceDatabaseID, schedule.Status, schedule.Code)
	if schedule.Enabled {
		_, _ = fmt.Fprintf(osStdout, "  Cadence: %s\n  Next due: %s\n  Billing: standard branch usage\n",
			time.Duration(schedule.EverySeconds)*time.Second, schedule.NextDueAt.Format(time.RFC3339))
	}
	if schedule.ScheduleRevision != "" {
		_, _ = fmt.Fprintf(osStdout, "  Schedule revision %s\n", schedule.ScheduleRevision)
	}
	if schedule.ExpectTable != "" {
		_, _ = fmt.Fprintf(osStdout, "  Expected table: %s\n", schedule.ExpectTable)
	}
	if len(schedule.CheckNames) != 0 {
		_, _ = fmt.Fprintf(osStdout, "  Row checks: %s\n", strings.Join(schedule.CheckNames, ", "))
	}
	if schedule.RetryAt != nil {
		_, _ = fmt.Fprintf(osStdout, "  Retry after: %s\n", schedule.RetryAt.Format(time.RFC3339))
	}
	if schedule.LastRunID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Latest scheduled run: %s\n", schedule.LastRunID)
	}
	if run := schedule.LastScheduledAttempt; run != nil {
		for _, check := range run.CheckResults {
			_, _ = fmt.Fprintf(osStdout, "    %s: %s (%s)\n", check.Name, check.Status, check.Code)
		}
	}
	if schedule.LastSuccess != nil {
		_, _ = fmt.Fprintf(osStdout, "  Latest passing check: %s (%s)\n",
			schedule.LastSuccess.CheckedAt.Format(time.RFC3339), schedule.LastSuccess.RunID)
	}
	_, _ = fmt.Fprintf(osStdout, "  Next action: %s\n", schedule.NextAction)
	if preview := schedule.UpdatePreview; preview != nil {
		_, _ = fmt.Fprintf(osStdout, "\nProposed schedule\n  Cadence %s\n  Next due if applied now %s\n",
			time.Duration(preview.EverySeconds)*time.Second, preview.NextDueAt.Format(time.RFC3339))
		names := strings.Join(preview.CheckNames, ", ")
		if names == "" {
			names = "none"
		}
		_, _ = fmt.Fprintln(osStdout, "  Row checks "+names)
		if changes := preview.CheckChanges; changes != nil {
			for _, group := range []struct {
				label string
				names []string
			}{{"Added", changes.Added}, {"Removed", changes.Removed}, {"Modified", changes.Modified}} {
				if len(group.names) > 0 {
					_, _ = fmt.Fprintln(osStdout, "  "+group.label+" checks "+strings.Join(group.names, ", "))
				}
			}
			if changes.OrderChanged {
				_, _ = fmt.Fprintln(osStdout, "  The retained checks will run in a different order.")
			}
		}
		if !preview.ChangesRevision {
			_, _ = fmt.Fprintln(osStdout, "  Existing schedule revision and next slot are preserved.")
		}
		switch preview.StrictEvidence {
		case "fresh_run_required":
			_, _ = fmt.Fprintln(osStdout, "  Strict recovery requires a passing run on the new revision.")
		case "checks_required":
			_, _ = fmt.Fprintln(osStdout, "  Strict recovery requires row checks to be configured again.")
		}
		_, _ = fmt.Fprintln(osStdout, "  Apply with "+devSetupShellCommand(preview.ApplyCommandArgs))
	}
	if verification := schedule.UpdateVerification; verification != nil {
		_, _ = fmt.Fprintln(osStdout, "  Run the new revision with "+devSetupShellCommand(verification.RunNowCommandArgs))
		_, _ = fmt.Fprintln(osStdout, "  Substitute your freshness limit for <MAX_AGE> in "+devSetupShellCommand(verification.StrictCheckCommandTemplate))
	}
}
