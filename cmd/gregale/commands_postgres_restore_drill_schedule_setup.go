package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type restoreDrillSetupReceipt struct {
	SchemaVersion      int                                               `json:"schema_version"`
	SourceDatabaseID   string                                            `json:"source_database_id"`
	Organization       string                                            `json:"organization,omitempty"`
	Status             string                                            `json:"status"`
	Code               string                                            `json:"code"`
	Detail             string                                            `json:"detail"`
	LastCompletedStep  string                                            `json:"last_completed_step,omitempty"`
	ScheduleRevision   string                                            `json:"schedule_revision,omitempty"`
	RequestID          string                                            `json:"request_id,omitempty"`
	RunID              string                                            `json:"run_id,omitempty"`
	Plan               *api.ManagedPostgresRestoreDrillScheduleSetupPlan `json:"plan,omitempty"`
	Run                *api.ManagedPostgresRestoreDrillRun               `json:"run,omitempty"`
	Evidence           *api.ManagedPostgresRestoreDrillCheck             `json:"evidence,omitempty"`
	ResumeCommandArgs  []string                                          `json:"resume_command_args,omitempty"`
	InspectCommandArgs []string                                          `json:"inspect_command_args,omitempty"`
	CheckCommandArgs   []string                                          `json:"check_command_args,omitempty"`
	ReceiptWriteFailed bool                                              `json:"receipt_write_failed,omitempty"`
}

func cmdPostgresRestoreDrillScheduleSetup(args []string) int {
	const command = "postgres drill schedule setup"
	fs := newFlagSet(command, flag.ContinueOnError)
	every := fs.String("every", "", "cadence from 1h to 30d")
	maxAge := fs.String("max-age", "", "maximum age for strict recovery evidence")
	table := fs.String("expect-table", "", "optional schema.table to check")
	checkFile := fs.String("checks", "", "JSON file with named row checks")
	revision := fs.String("schedule-revision", "", "resume the setup for this schedule revision")
	requestID := fs.String("request-id", "", "resume with the original run request UUID")
	receiptPath := fs.String("receipt-out", "", "save checkpoints to a new local JSON file")
	timeout := fs.Duration("timeout", 10*time.Minute, "wait deadline for the drill and cleanup")
	interval := fs.Duration("poll-interval", 2*time.Second, "time between run status reads")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *timeout <= 0 || *interval <= 0 {
		PrintUsage(os.Stderr, "usage: gregale "+command+" DATABASE --max-age DURATION (--every DURATION --checks FILE | --schedule-revision UUID --request-id UUID)", "postgres")
		return 1
	}
	age, err := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAge)
	if err != nil {
		return printErr("Invalid recovery evidence age", err)
	}
	resume := flagSet(fs, "schedule-revision") || flagSet(fs, "request-id")
	runRequest := api.RunManagedPostgresRestoreDrillScheduleRequest{ScheduleRevision: *revision, RequestID: *requestID}
	var planRequest api.ManagedPostgresRestoreDrillSchedulePlanRequest
	if resume {
		if !validPostgresRestoreDrillRunID(*revision) || runRequest.Validate() != nil ||
			flagSet(fs, "every") || flagSet(fs, "expect-table") || flagSet(fs, "checks") {
			return printErr("Invalid schedule setup resume", api.ErrValidation("resume with --schedule-revision, --request-id and --max-age from the receipt"))
		}
	} else {
		cadence, err := api.ParseManagedPostgresRestoreDrillScheduleCadence(*every)
		if err != nil {
			return printErr("Invalid schedule cadence", err)
		}
		if *checkFile == "" {
			return printErr("Invalid schedule setup", api.ErrValidation("--checks is required when creating a schedule"))
		}
		checks, err := readRestoreDrillChecks(*checkFile)
		if err != nil {
			return printErr("Could not load restore drill checks", err)
		}
		planRequest = api.ManagedPostgresRestoreDrillSchedulePlanRequest{
			EverySeconds: cadence, MaxAge: age, ExpectTable: *table, Checks: checks, ChecksFile: *checkFile,
		}
		if err := planRequest.Validate(); err != nil {
			return printErr("Invalid schedule setup", err)
		}
		runRequest.RequestID = uuid.NewString()
	}

	var checkpoint envPullFile
	if flagSet(fs, "receipt-out") {
		checkpoint, err = prepareRestoreDrillReceipt(*receiptPath)
		if err != nil {
			return printErr("Could not prepare schedule setup receipt", err)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	org := client.ProjectOrganization()
	ref, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	database, err := uuid.Parse(ref)
	if err != nil || database == uuid.Nil {
		return printErr("Invalid schedule setup database", api.ErrValidation("a managed PostgreSQL database UUID is required"))
	}
	prefix := []string{"gregale", "--profile", currentProfile()}
	if org != "" {
		prefix = append(prefix, "--org", org)
	}
	prefix = append(prefix, "postgres", "drill")
	r := restoreDrillSetupReceipt{
		SchemaVersion: 1, SourceDatabaseID: database.String(), Organization: org,
		InspectCommandArgs: append(slices.Clone(prefix), "schedule", "status", database.String(), "--json"),
	}
	if resume || createRestoreDrillSetupSchedule(ctx, client, &r, planRequest, &runRequest, &checkpoint) {
		r.ScheduleRevision, r.RequestID = runRequest.ScheduleRevision, runRequest.RequestID
		r.RunID = runRequest.RunID(r.SourceDatabaseID)
		r.ResumeCommandArgs = append(slices.Clone(prefix), "schedule", "setup", r.SourceDatabaseID,
			"--schedule-revision", r.ScheduleRevision, "--request-id", r.RequestID, "--max-age", age.String(), "--json")
		r.CheckCommandArgs = append(slices.Clone(prefix), "check", r.SourceDatabaseID,
			"--max-age", age.String(), "--require-scheduled-checks", "--schedule-revision", r.ScheduleRevision, "--json")
		runRestoreDrillSetup(ctx, client, &r, runRequest, age, *timeout, *interval, &checkpoint)
	}
	if !r.ReceiptWriteFailed {
		if err := saveRestoreDrillReceipt(ctx, &checkpoint, r); err != nil {
			r.ReceiptWriteFailed = true
			_, _ = fmt.Fprintf(osStderr, "Could not save the schedule setup receipt to %s.\n", checkpoint.path)
		}
	}
	return printRestoreDrillSetupReceipt(r)
}

func createRestoreDrillSetupSchedule(ctx context.Context, client *api.Client, r *restoreDrillSetupReceipt, req api.ManagedPostgresRestoreDrillSchedulePlanRequest, run *api.RunManagedPostgresRestoreDrillScheduleRequest, checkpoint *envPullFile) bool {
	plan, err := client.PlanManagedPostgresRestoreDrillSchedule(ctx, r.Organization, r.SourceDatabaseID, req)
	if err != nil {
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_setup_plan_unavailable", "Could not read the schedule setup plan. Check access and refresh the plan."
		return false
	}
	r.Plan, r.LastCompletedStep = &plan, "plan"
	if plan.Status != "ready" {
		r.Status, r.Code, r.Detail = "blocked", plan.Code, plan.Detail
		return false
	}

	// A process can stop after the server commits but before the revision reaches this client.
	r.Status, r.Code, r.Detail = "needs_review", "restore_drill_setup_create_unconfirmed", "Inspect the schedule to reconcile creation before starting a drill."
	if err := saveRestoreDrillReceipt(ctx, checkpoint, *r); err != nil {
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_setup_receipt_write_failed", "Could not save the checkpoint before creating the schedule."
		r.ReceiptWriteFailed = true
		return false
	}
	schedule, err := client.SetManagedPostgresRestoreDrillSchedule(ctx, r.Organization, r.SourceDatabaseID,
		api.SetManagedPostgresRestoreDrillScheduleRequest{
			EverySeconds: req.EverySeconds, ExpectTable: req.ExpectTable, Checks: req.Checks, CreateOnly: true,
		})
	if err != nil {
		var problem *api.APIError
		if errors.As(err, &problem) && problem.Problem.Status >= http.StatusBadRequest &&
			problem.Problem.Status < http.StatusInternalServerError && problem.Problem.Status != http.StatusRequestTimeout {
			r.Status, r.Code, r.Detail = "blocked", problem.Problem.Code, "The server rejected schedule creation. Inspect the current schedule and review the request."
		}
		return false
	}
	if !schedule.Enabled || !validPostgresRestoreDrillRunID(schedule.ScheduleRevision) ||
		schedule.EverySeconds != req.EverySeconds || schedule.ExpectTable != req.ExpectTable {
		return false
	}
	run.ScheduleRevision = schedule.ScheduleRevision
	r.LastCompletedStep = "create_schedule"
	return true
}

func runRestoreDrillSetup(ctx context.Context, client *api.Client, r *restoreDrillSetupReceipt, req api.RunManagedPostgresRestoreDrillScheduleRequest, age, timeout, interval time.Duration, checkpoint *envPullFile) {
	r.Status, r.Code, r.Detail = "interrupted", "restore_drill_setup_run_unconfirmed", "Resume with the same request ID to confirm or start this scheduled drill."
	if err := saveRestoreDrillReceipt(ctx, checkpoint, *r); err != nil {
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_setup_receipt_write_failed", "Could not save the checkpoint with the revision and request ID."
		r.ReceiptWriteFailed = true
		return
	}
	run, err := client.RunManagedPostgresRestoreDrillSchedule(ctx, r.Organization, r.SourceDatabaseID, req)
	if err != nil {
		var problem *api.APIError
		if errors.As(err, &problem) {
			r.Code = problem.Problem.Code
			switch r.Code {
			case "restore_drill_schedule_revision_changed", "restore_drill_schedule_disabled":
				r.Status, r.Detail = "blocked", "Inspect the schedule and review its current revision."
				r.ResumeCommandArgs = nil
			}
		}
		return
	}
	if len(run.CheckResults) == 0 || r.Plan != nil && !slices.EqualFunc(r.Plan.CheckNames, run.CheckResults,
		func(name string, result api.ManagedPostgresRestoreDrillRowCheckResult) bool {
			return name == result.Name
		}) {
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_setup_check_names_unconfirmed", "The run receipt did not confirm the scheduled row checks."
		return
	}
	r.Run, r.LastCompletedStep = &run, "start_run"
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	run, err = waitForPostgresRestoreDrill(waitCtx, client, r.Organization, r.SourceDatabaseID, run, interval)
	cancel()
	if err != nil {
		r.Code, r.Detail = "restore_drill_setup_wait_interrupted", "Resume with the same request ID to wait for this drill and its cleanup."
		return
	}
	if run.Status != "passed" {
		r.Status, r.Code, r.Detail = "failed", "restore_drill_setup_run_failed", "The scheduled drill finished with a failed verdict."
		r.ResumeCommandArgs = nil
		return
	}
	if run.CleanedAt == nil || run.CleanedAt.IsZero() {
		r.Code, r.Detail = "restore_drill_setup_cleanup_unconfirmed", "The run receipt did not confirm copy cleanup."
		return
	}

	r.LastCompletedStep = "wait_for_cleanup"
	evidence, err := client.GetManagedPostgresRestoreDrillCheckWithOptions(ctx, r.Organization, r.SourceDatabaseID, age,
		api.ManagedPostgresRestoreDrillCheckOptions{RequireScheduledChecks: true})
	if err != nil {
		r.Code, r.Detail = "restore_drill_setup_evidence_unavailable", "Could not read the strict evidence gate. Resume to check it again."
		return
	}
	r.Evidence = &evidence
	if evidence.ScheduleRevision != r.ScheduleRevision && evidence.Status != "unavailable" {
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_schedule_revision_changed", "The strict evidence gate evaluated a different schedule revision. Inspect the current schedule."
		r.ResumeCommandArgs = nil
		return
	}
	if !evidence.Passed {
		r.Status, r.Code, r.Detail = "blocked", evidence.Code, evidence.Detail
		return
	}
	r.Status, r.Code, r.Detail = "passed", "restore_drill_setup_verified", "The scheduled drill passed, the copy was cleaned up, and strict recovery evidence is fresh."
	r.LastCompletedStep, r.ResumeCommandArgs = "check_strict_evidence", nil
}

func prepareRestoreDrillReceipt(path string) (envPullFile, error) {
	if path == "" || path == "-" {
		return envPullFile{}, api.ErrValidation("use --receipt-out with a new local filename")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return envPullFile{}, err
	}
	if _, err := os.Lstat(abs); !errors.Is(err, os.ErrNotExist) {
		return envPullFile{}, api.ErrValidation("use --receipt-out with a new filename in a writable directory")
	}
	return envPullFile{path: abs}, nil
}

func saveRestoreDrillReceipt(ctx context.Context, checkpoint *envPullFile, receipt any) error {
	if checkpoint.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	staged, err := stageEnvPullFile(*checkpoint, data)
	if err != nil {
		return err
	}
	defer staged.cleanup()
	info, err := os.Stat(staged.temp)
	if err != nil {
		return err
	}
	// Preserve the receipt when a signal interrupts a run with an unknown outcome.
	if err := staged.commit(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	checkpoint.info, checkpoint.data = info, data
	return nil
}

func printRestoreDrillSetupReceipt(r restoreDrillSetupReceipt) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(r)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Restore drill schedule setup for %s  %s (%s)\n%s\n", r.SourceDatabaseID, r.Status, r.Code, r.Detail)
		if r.ScheduleRevision != "" {
			_, _ = fmt.Fprintf(osStdout, "  Schedule revision %s\n  Run %s\n", r.ScheduleRevision, r.RunID)
		}
		if r.ReceiptWriteFailed {
			_, _ = fmt.Fprintln(osStdout, "  Could not save the local receipt checkpoint.")
		}
		switch {
		case len(r.ResumeCommandArgs) != 0:
			_, _ = fmt.Fprintln(osStdout, "  Resume with "+devSetupShellCommand(r.ResumeCommandArgs))
		case r.Status == "passed":
			_, _ = fmt.Fprintln(osStdout, "  Check freshness with "+devSetupShellCommand(r.CheckCommandArgs))
		case r.Run != nil:
			_, _ = fmt.Fprintf(osStdout, "  Run verdict %s (%s)\n", r.Run.Status, r.Run.Code)
		default:
			_, _ = fmt.Fprintln(osStdout, "  Inspect with "+devSetupShellCommand(r.InspectCommandArgs))
		}
	}
	if r.Status != "passed" || r.ReceiptWriteFailed {
		return 1
	}
	return 0
}
