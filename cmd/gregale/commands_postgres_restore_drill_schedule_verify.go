package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type restoreDrillVerifyReceipt struct {
	SchemaVersion      int                                         `json:"schema_version"`
	SourceDatabaseID   string                                      `json:"source_database_id"`
	Organization       string                                      `json:"organization,omitempty"`
	ScheduleRevision   string                                      `json:"schedule_revision"`
	Status             string                                      `json:"status"`
	Code               string                                      `json:"code"`
	Detail             string                                      `json:"detail"`
	Passed             bool                                        `json:"passed"`
	RunOrigin          string                                      `json:"run_origin,omitempty"`
	RunID              string                                      `json:"run_id,omitempty"`
	RequestID          string                                      `json:"request_id,omitempty"`
	Run                *api.ManagedPostgresRestoreDrillRun         `json:"run,omitempty"`
	Evidence           *api.ManagedPostgresRestoreDrillPinnedCheck `json:"evidence,omitempty"`
	CheckCommandArgs   []string                                    `json:"check_command_args"`
	InspectCommandArgs []string                                    `json:"inspect_command_args"`
	ResumeCommandArgs  []string                                    `json:"resume_command_args,omitempty"`
	ReceiptWriteFailed bool                                        `json:"receipt_write_failed,omitempty"`
}

type restoreDrillVerifier struct {
	client                 *api.Client
	receipt                restoreDrillVerifyReceipt
	checkpoint             envPullFile
	commandPrefix          []string
	age, timeout, interval time.Duration
	admissions             *restoreDrillAdmissionBudget
	admissionRequestID     string
	recoveryOnly           bool
	dryRun                 bool
	onWait                 func()
}

func cmdPostgresRestoreDrillScheduleVerify(args []string) int {
	const command = "postgres drill schedule verify"
	fs := newFlagSet(command, flag.ContinueOnError)
	revision := fs.String("schedule-revision", "", "verify this reviewed schedule revision")
	maxAge := fs.String("max-age", "", "maximum age for strict recovery evidence")
	requestID := fs.String("request-id", "", "resume a drill admission with its original request UUID")
	runID := fs.String("run-id", "", "resume waiting for this scheduled run UUID")
	receiptPath := fs.String("receipt-out", "", "save verification checkpoints to a new local JSON file")
	timeout := fs.Duration("timeout", 10*time.Minute, "wait deadline for the drill and cleanup")
	interval := fs.Duration("poll-interval", 2*time.Second, "time between run status reads")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *timeout <= 0 || *interval <= 0 {
		PrintUsage(os.Stderr, "usage: gregale "+command+" DATABASE --schedule-revision UUID --max-age DURATION [--request-id UUID | --run-id UUID]", "postgres")
		return 1
	}
	if !validPostgresRestoreDrillRunID(*revision) {
		return printErr("Invalid schedule verification", api.ErrValidation("--schedule-revision requires a reviewed revision UUID"))
	}
	if flagSet(fs, "run-id") && flagSet(fs, "request-id") ||
		flagSet(fs, "run-id") && !validPostgresRestoreDrillRunID(*runID) ||
		flagSet(fs, "request-id") && !validPostgresRestoreDrillRunID(*requestID) {
		return printErr("Invalid schedule verification resume", api.ErrValidation("supply either --request-id or --run-id with the original UUID"))
	}
	age, err := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAge)
	if err != nil {
		return printErr("Invalid recovery evidence age", err)
	}
	var checkpoint envPullFile
	if flagSet(fs, "receipt-out") {
		checkpoint, err = prepareRestoreDrillReceipt(*receiptPath)
		if err != nil {
			return printErr("Could not prepare schedule verification receipt", err)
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
		return printErr("Invalid schedule verification database", api.ErrValidation("a managed PostgreSQL database UUID is required"))
	}
	verifier := newRestoreDrillVerifier(client, checkpoint, database.String(), *revision, age, *timeout, *interval)
	verifier.verify(ctx, *requestID, *runID)
	if err := verifier.finishReceipt(ctx); err != nil {
		_, _ = fmt.Fprintf(osStderr, "Could not save the schedule verification receipt to %s.\n", checkpoint.path)
	}
	return printRestoreDrillVerifyReceipt(verifier.receipt)
}

func restoreDrillCommandPrefix(org string) []string {
	prefix := []string{"gregale", "--profile", currentProfile()}
	if org != "" {
		prefix = append(prefix, "--org", org)
	}
	return append(prefix, "postgres", "drill")
}

func newRestoreDrillVerifier(client *api.Client, checkpoint envPullFile, id, revision string, age, timeout, interval time.Duration) restoreDrillVerifier {
	org := client.ProjectOrganization()
	prefix := restoreDrillCommandPrefix(org)
	return restoreDrillVerifier{
		client: client, checkpoint: checkpoint, commandPrefix: prefix, age: age, timeout: timeout, interval: interval,
		receipt: restoreDrillVerifyReceipt{
			SchemaVersion: 1, SourceDatabaseID: id, Organization: org, ScheduleRevision: revision,
			CheckCommandArgs:   append(slices.Clone(prefix), "check", id, "--max-age", age.String(), "--require-scheduled-checks", "--schedule-revision", revision, "--json"),
			InspectCommandArgs: append(slices.Clone(prefix), "schedule", "status", id, "--json"),
		},
	}
}

func (v *restoreDrillVerifier) verify(ctx context.Context, requestID, runID string) {
	if requestID != "" {
		v.setRequest(requestID, "resumed")
	} else if runID != "" {
		v.receipt.RunID, v.receipt.RunOrigin = runID, "resumed"
		v.setResumeCommand()
	}
	if !v.readEvidence(ctx) {
		return
	}
	switch {
	case requestID != "":
		attempt := v.receipt.Evidence.LatestAttempt
		if attempt != nil && attempt.RunID == v.receipt.RunID {
			v.waitForSavedRun(ctx, *attempt)
			return
		}
		if v.receipt.Evidence.Passed || v.admissions != nil && attempt != nil && attempt.Step != "complete" {
			if v.followEvidence(ctx) {
				return
			}
			// A joined run can finish with stale evidence. Keep the original
			// request available for replay, including when the budget is zero.
			v.setRequest(requestID, "resumed")
		}
		if v.resumeAdmittedRequest(ctx, requestID) {
			return
		}
		v.startAndWait(ctx, requestID, false)
	case runID != "":
		run, err := v.client.GetManagedPostgresRestoreDrillRun(ctx, v.receipt.Organization, v.receipt.SourceDatabaseID, runID)
		if err != nil {
			v.receipt.Status, v.receipt.Code, v.receipt.Detail = "interrupted", "restore_drill_verify_run_unavailable", "Could not read the selected scheduled run. Resume with the same run ID."
			return
		}
		v.waitForSavedRun(ctx, run)
	default:
		if v.followEvidence(ctx) {
			return
		}
		requestID := v.admissionRequestID
		if requestID != "" && v.resumeAdmittedRequest(ctx, requestID) {
			return
		}
		if requestID == "" {
			requestID = uuid.NewString()
		}
		v.startAndWait(ctx, requestID, true)
	}
}

// resumeAdmittedRequest resolves a stable identity without submitting another
// admission. A missing run leaves the original admission path available.
func (v *restoreDrillVerifier) resumeAdmittedRequest(ctx context.Context, requestID string) bool {
	r := &v.receipt
	request := api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: requestID, ScheduleRevision: r.ScheduleRevision}
	runID := request.RunID(r.SourceDatabaseID)
	if attempt := r.Evidence.LatestAttempt; attempt != nil && attempt.RunID == runID {
		v.setRequest(requestID, "resumed")
		v.waitForSavedRun(ctx, *attempt)
		return true
	}
	run, err := v.client.GetManagedPostgresRestoreDrillRun(ctx, r.Organization, r.SourceDatabaseID, runID)
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
		return false
	}
	v.setRequest(requestID, "resumed")
	if err != nil {
		r.Status, r.Code, r.Detail = "interrupted", "restore_drill_verify_run_unavailable", "Could not read the matching scheduled run. Retry with the same request ID."
		return true
	}
	v.waitForSavedRun(ctx, run)
	return true
}

func (v *restoreDrillVerifier) recover(ctx context.Context, requestID, runID string) {
	v.recoveryOnly = true
	r := &v.receipt
	switch {
	case requestID != "":
		v.setRequest(requestID, "recovered")
	case runID != "":
		r.RunID, r.RunOrigin = runID, "recovered"
		v.setResumeCommand()
	default:
		v.setRequest(v.admissionRequestID, "recovered")
	}
	if !v.readEvidence(ctx) {
		return
	}
	run, err := v.client.GetManagedPostgresRestoreDrillRun(ctx, r.Organization, r.SourceDatabaseID, r.RunID)
	if err == nil {
		v.waitForCurrentRun(ctx, run)
		return
	}
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
		// The earlier attempt may have reused evidence or joined a run
		// started outside this verification.
		if attempt := r.Evidence.LatestAttempt; attempt != nil && (r.Evidence.Passed || attempt.Step != "complete") {
			v.followEvidence(ctx)
			return
		}
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_recovery_run_missing", "No matching drill was found for this request, and the reviewed schedule has no fresh passing evidence."
		return
	}
	r.Status, r.Code, r.Detail = "interrupted", "restore_drill_recovery_run_unavailable", "Could not read the matching drill. Retry recovery with the same request key."
}

func (v *restoreDrillVerifier) waitForSavedRun(ctx context.Context, run api.ManagedPostgresRestoreDrillRun) {
	if v.admissions == nil {
		v.waitAndCheck(ctx, run, false)
		return
	}
	v.waitForCurrentRun(ctx, run)
}

func (v *restoreDrillVerifier) waitForCurrentRun(ctx context.Context, run api.ManagedPostgresRestoreDrillRun) {
	v.waitAndCheck(ctx, run, true)
	r := &v.receipt
	if r.Code != "restore_drill_verify_run_superseded" || v.reusePassingEvidence() {
		return
	}
	// Follow the newer attempt once while it runs or cleans up.
	if attempt := r.Evidence.LatestAttempt; attempt != nil {
		r.RunID, r.RunOrigin, r.RequestID = attempt.RunID, "joined", ""
		v.waitAndCheck(ctx, *attempt, true)
		if next := r.Evidence.LatestAttempt; r.Code == "restore_drill_verify_run_superseded" &&
			!v.reusePassingEvidence() && next != nil && validPostgresRestoreDrillRunID(next.RunID) {
			r.RunID, r.RunOrigin, r.RequestID, r.Run = next.RunID, "joined", "", next
			r.Status, r.Code, r.Detail = "interrupted", "restore_drill_verify_wait_interrupted", "Resume to wait for the newer drill and its cleanup."
			v.setResumeCommand()
		}
	}
}

func (v *restoreDrillVerifier) readEvidence(ctx context.Context) bool {
	r := &v.receipt
	check, err := v.client.GetManagedPostgresRestoreDrillCheckWithOptions(ctx, r.Organization, r.SourceDatabaseID, v.age,
		api.ManagedPostgresRestoreDrillCheckOptions{RequireScheduledChecks: true})
	if err != nil {
		r.Status, r.Code, r.Detail = "interrupted", "restore_drill_verify_evidence_unavailable", "Could not read the strict freshness verdict."
		return false
	}
	pinned := check.WithExpectedScheduleRevision(r.ScheduleRevision)
	r.Evidence = &pinned
	if pinned.Code == "restore_drill_schedule_revision_changed" || pinned.Status == "unavailable" {
		r.Status, r.Code, r.Detail = "blocked", pinned.Code, pinned.Detail
		if pinned.Code == "restore_drill_schedule_revision_changed" {
			r.ResumeCommandArgs = nil
		}
		return false
	}
	return true
}

func (v *restoreDrillVerifier) reusePassingEvidence() bool {
	r := &v.receipt
	attempt := r.Evidence.LatestAttempt
	if !r.Evidence.Passed || attempt == nil || !validPostgresRestoreDrillRunID(attempt.RunID) || !restoreDrillCleanupConfirmed(*attempt) {
		return false
	}
	r.RunID, r.RunOrigin, r.Run, r.RequestID = attempt.RunID, "reused", attempt, ""
	v.pass()
	return true
}

// followEvidence returns true when the existing evidence resolved the command
// or a run is in progress. A stale result after joining may need one fresh run.
func (v *restoreDrillVerifier) followEvidence(ctx context.Context) bool {
	if v.reusePassingEvidence() {
		return true
	}
	r := &v.receipt
	evidence := r.Evidence
	attempt := evidence.LatestAttempt
	if attempt != nil && (attempt.Step != "complete" || evidence.Passed) {
		r.RunID, r.RunOrigin, r.RequestID = attempt.RunID, "joined", ""
		v.waitForCurrentRun(ctx, *attempt)
		return r.Code != "restore_drill_evidence_stale"
	}
	switch evidence.Status {
	case "missing", "stale", "failed":
		return false
	default:
		r.Status, r.Code, r.Detail = "blocked", evidence.Code, evidence.Detail
		return true
	}
}

func (v *restoreDrillVerifier) setRequest(requestID, origin string) api.RunManagedPostgresRestoreDrillScheduleRequest {
	r := &v.receipt
	req := api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: requestID, ScheduleRevision: r.ScheduleRevision}
	r.RequestID, r.RunID, r.RunOrigin, r.Run = requestID, req.RunID(r.SourceDatabaseID), origin, nil
	v.setResumeCommand()
	return req
}

func (v *restoreDrillVerifier) startAndWait(ctx context.Context, requestID string, auto bool) {
	r := &v.receipt
	if v.dryRun {
		r.Code = "restore_drill_preflight_replay_required"
		if auto {
			r.Code = "restore_drill_preflight_start_required"
		}
		return
	}
	origin := "resumed"
	if auto {
		origin = "started"
	}
	req, ok := v.prepareAdmission(ctx, requestID, origin)
	if !ok {
		return
	}
	run, err := v.client.RunManagedPostgresRestoreDrillSchedule(ctx, r.Organization, r.SourceDatabaseID, req)
	if err == nil {
		if auto {
			v.waitForCurrentRun(ctx, run)
		} else {
			v.waitForSavedRun(ctx, run)
		}
		return
	}
	var problem *api.APIError
	if !errors.As(err, &problem) {
		return
	}
	r.Code = problem.Problem.Code
	switch r.Code {
	case "restore_drill_schedule_revision_changed", "restore_drill_schedule_disabled":
		// The admission guard may detect a change after the first read.
		if v.readEvidence(ctx) {
			r.Status, r.Code, r.Detail = "blocked", problem.Problem.Code, "The schedule changed during admission. Review the current schedule."
		}
		r.ResumeCommandArgs = nil
	case "restore_drill_source_busy":
		if auto && v.readEvidence(ctx) {
			evidence := r.Evidence
			if evidence.Passed || evidence.LatestAttempt != nil && evidence.LatestAttempt.Step != "complete" {
				if v.followEvidence(ctx) {
					return
				}
			}
			v.setRequest(requestID, origin)
			r.Status, r.Code, r.Detail = "blocked", problem.Problem.Code, "A drill is already using this source. Resume after the active drill finishes."
		}
	default:
		if problem.Problem.Status == http.StatusForbidden {
			r.Status, r.Detail = "blocked", "Starting a scheduled drill requires a regular credential with postgres:manage."
		}
	}
}

func (v *restoreDrillVerifier) prepareAdmission(ctx context.Context, requestID, origin string) (api.RunManagedPostgresRestoreDrillScheduleRequest, bool) {
	r := &v.receipt
	if v.admissions != nil {
		// Keep the capacity check and durable request checkpoint together.
		// The network request runs after releasing the budget lock.
		v.admissions.mu.Lock()
		defer v.admissions.mu.Unlock()
		if v.admissions.remaining == 0 {
			r.Status, r.Code, r.Detail = "blocked", "restore_drill_policy_admission_limit_reached", "The batch reached its limit for starting drills."
			return api.RunManagedPostgresRestoreDrillScheduleRequest{}, false
		}
	}
	req := v.setRequest(requestID, origin)
	r.Status, r.Code, r.Detail = "interrupted", "restore_drill_verify_run_unconfirmed", "Resume with the same request ID to recover this drill."
	if !v.saveCheckpoint(ctx) || ctx.Err() != nil {
		return req, false
	}
	if v.admissions != nil {
		v.admissions.remaining--
	}
	return req, true
}

func (v *restoreDrillVerifier) waitAndCheck(ctx context.Context, run api.ManagedPostgresRestoreDrillRun, followCurrent bool) {
	r := &v.receipt
	if !strings.EqualFold(run.SourceDatabaseID, r.SourceDatabaseID) || run.RunID != r.RunID ||
		!validPostgresRestoreDrillRunID(run.RunID) || run.ScheduleRevision != r.ScheduleRevision ||
		len(run.CheckResults) == 0 || !run.RestoreDrillRowChecksConsistent() ||
		run.MatchesCurrentSource != nil && !*run.MatchesCurrentSource {
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_verify_run_mismatch", "The receipt did not identify a scheduled run for the reviewed revision and source."
		r.ResumeCommandArgs = nil
		return
	}
	r.Run = &run
	v.setResumeCommand()
	if run.Step != "complete" {
		r.Status, r.Code, r.Detail = "interrupted", "restore_drill_verify_wait_interrupted", "Resume to wait for this drill and its cleanup."
		if v.dryRun {
			return
		}
		if r.RequestID == "" && !v.saveCheckpoint(ctx) {
			return
		}
		if v.onWait != nil {
			v.onWait()
		}
		waitCtx, cancel := context.WithTimeout(ctx, v.timeout)
		completed, err := waitForPostgresRestoreDrill(waitCtx, v.client, r.Organization, r.SourceDatabaseID, run, v.interval)
		cancel()
		run = completed
		if err != nil {
			if ctx.Err() == nil {
				v.readEvidence(ctx)
			}
			return
		}
	}
	if !v.dryRun && !v.readEvidence(ctx) {
		return
	}
	latest := r.Evidence.LatestAttempt
	followNewer := followCurrent && latest != nil && latest.RunID != run.RunID && restoreDrillCleanupConfirmed(run) &&
		(r.Evidence.Passed || r.Evidence.Status == "pending" && latest.Step != "complete")
	switch {
	case followNewer:
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_verify_run_superseded", "The strict gate evaluated a newer run. Verify the latest evidence for this revision."
		r.ResumeCommandArgs = nil
	case run.Status != "passed":
		r.Status, r.Code, r.Detail = "failed", "restore_drill_verify_run_failed", "The scheduled drill finished with a failed verdict."
		r.ResumeCommandArgs = nil
	case !restoreDrillCleanupConfirmed(run):
		r.Status, r.Code, r.Detail = "interrupted", "restore_drill_verify_cleanup_unconfirmed", "The run receipt did not confirm copy cleanup."
	case !r.Evidence.Passed:
		r.Status, r.Code, r.Detail = "blocked", r.Evidence.Code, r.Evidence.Detail
		if r.Evidence.Status == "stale" || r.Evidence.Status == "failed" {
			r.ResumeCommandArgs = nil
		}
	case r.Evidence.LatestAttempt == nil || r.Evidence.LatestAttempt.RunID != run.RunID:
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_verify_run_superseded", "The strict gate evaluated a newer run. Verify the latest evidence for this revision."
		r.ResumeCommandArgs = nil
	default:
		v.pass()
	}
}

func restoreDrillCleanupConfirmed(run api.ManagedPostgresRestoreDrillRun) bool {
	return run.Step == "complete" && run.CleanedAt != nil && !run.CleanedAt.IsZero()
}

func (v *restoreDrillVerifier) setResumeCommand() {
	r := &v.receipt
	flag, value := "--run-id", r.RunID
	if r.RequestID != "" && !v.recoveryOnly {
		flag, value = "--request-id", r.RequestID
	}
	r.ResumeCommandArgs = append(slices.Clone(v.commandPrefix), "schedule", "verify", r.SourceDatabaseID,
		"--schedule-revision", r.ScheduleRevision, "--max-age", v.age.String(), flag, value, "--json")
}

func (v *restoreDrillVerifier) saveCheckpoint(ctx context.Context) bool {
	r := &v.receipt
	if err := saveRestoreDrillReceipt(ctx, &v.checkpoint, *r); err != nil {
		r.Status, r.Code, r.Detail = "blocked", "restore_drill_verify_receipt_write_failed", "Could not save the verification checkpoint."
		r.ReceiptWriteFailed = true
		return false
	}
	return true
}

func (v *restoreDrillVerifier) finishReceipt(ctx context.Context) error {
	if v.receipt.ReceiptWriteFailed {
		return nil
	}
	err := saveRestoreDrillReceipt(ctx, &v.checkpoint, v.receipt)
	v.receipt.ReceiptWriteFailed = err != nil
	return err
}

func (v *restoreDrillVerifier) pass() {
	r := &v.receipt
	r.Status, r.Code, r.Detail = "passed", "restore_drill_schedule_verified", "The reviewed revision has fresh passing row checks and confirmed copy cleanup."
	r.Passed, r.ResumeCommandArgs = true, nil
}

func printRestoreDrillVerifyReceipt(r restoreDrillVerifyReceipt) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(r)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Restore drill schedule verification for %s  %s (%s)\n%s\n", r.SourceDatabaseID, r.Status, r.Code, r.Detail)
		_, _ = fmt.Fprintln(osStdout, "  Reviewed revision "+r.ScheduleRevision)
		if r.Evidence != nil && r.Evidence.ScheduleRevision != "" {
			_, _ = fmt.Fprintln(osStdout, "  Observed revision "+r.Evidence.ScheduleRevision)
		}
		if r.RunID != "" {
			_, _ = fmt.Fprintf(osStdout, "  Run %s (%s)\n", r.RunID, r.RunOrigin)
		}
		switch {
		case len(r.ResumeCommandArgs) != 0:
			_, _ = fmt.Fprintln(osStdout, "  Resume with "+devSetupShellCommand(r.ResumeCommandArgs))
		case r.Passed:
			_, _ = fmt.Fprintln(osStdout, "  Check freshness with "+devSetupShellCommand(r.CheckCommandArgs))
		default:
			_, _ = fmt.Fprintln(osStdout, "  Inspect with "+devSetupShellCommand(r.InspectCommandArgs))
		}
	}
	if !r.Passed || r.ReceiptWriteFailed {
		return 1
	}
	return 0
}
