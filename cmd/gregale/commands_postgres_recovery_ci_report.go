package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

var recoveryCIDecisionCode = regexp.MustCompile(`^[a-z0-9_]{1,100}$`)

type postgresRecoveryCIReportTarget struct {
	CommitSHA       string `json:"commit_sha,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	SchedulePlanID  string `json:"plan_id,omitempty"`
	DatabaseID      string `json:"database_id,omitempty"`
	OperationID     string `json:"operation_id,omitempty"`
	PromotionPlanID string `json:"promotion_plan_id,omitempty"`
	EnvironmentID   string `json:"environment_id,omitempty"`
}

type postgresRecoveryCIRunStamp struct {
	Repository   string `json:"repository"`
	RepositoryID string `json:"repository_id"`
	WorkflowRef  string `json:"workflow_ref"`
	RunID        string `json:"run_id"`
	RunAttempt   string `json:"run_attempt"`
	CommitSHA    string `json:"commit_sha"`
}

type postgresRecoveryCIActionReport struct {
	SchemaVersion int                        `json:"schema_version"`
	Source        string                     `json:"evidence_source"`
	GitHub        postgresRecoveryCIRunStamp `json:"github"`
	Outcome       string                     `json:"outcome"`
	Code          string                     `json:"code"`
	CheckedAt     *time.Time                 `json:"checked_at"`
	Project       string                     `json:"project"`
	postgresRecoveryCIReportTarget
	Destination struct {
		EnvironmentID string `json:"environment_id"`
	} `json:"destination"`
	Handoff struct {
		PlanID        string     `json:"plan_id"`
		EnvironmentID string     `json:"environment_id"`
		Action        string     `json:"action"`
		Code          string     `json:"code"`
		RetryUntil    *time.Time `json:"retry_until"`
	} `json:"promotion_handoff"`
}

type postgresRecoveryCIReportResult struct {
	SchemaVersion  int                        `json:"schema_version"`
	GitHub         postgresRecoveryCIRunStamp `json:"github"`
	Artifact       string                     `json:"artifact"`
	RecordVerified bool                       `json:"record_verified"`
	postgresRecoveryCIReportTarget
	Outcome      string                        `json:"outcome"`
	Code         string                        `json:"code"`
	DecisionCode string                        `json:"decision_code"`
	CheckedAt    *time.Time                    `json:"checked_at,omitempty"`
	RetryWindow  string                        `json:"retry_window,omitempty"`
	RetryUntil   *time.Time                    `json:"retry_until,omitempty"`
	NextStep     string                        `json:"next_step"`
	Live         *postgresRecoveryCILiveResult `json:"live,omitempty"`
	project      string
}

func cmdPostgresRecoveryCIReport(args []string) int {
	fs := newFlagSet("postgres recovery-ci report", flag.ContinueOnError)
	repo := fs.String("repo", "", "GitHub repository as OWNER/REPO")
	runID := fs.String("run", "", "GitHub workflow run ID")
	receiptPath := fs.String("receipt", "", "saved dispatch receipt (selects repository, run, and workflow)")
	attempt := fs.String("attempt", "", "exact run attempt (defaults to the receipt attempt or the latest attempt)")
	workflow := fs.String("workflow", "", "expected workflow filename under .github/workflows")
	artifact := fs.String("artifact", "", "exact artifact name (defaults to the run and attempt scoped name)")
	recordPath := fs.String("record", "", "saved version 1 PostgreSQL recovery release record JSON")
	refresh := fs.Bool("refresh", false, "read the current recovery handoff through management MCP")
	project := fs.String("project", "", "project slug for refresh (defaults to the verified Action report)")
	mcpURL := fs.String("mcp-url", os.Getenv("GREG_MCP_URL"), "management MCP endpoint for refresh (defaults to GREG_MCP_URL or the active profile)")
	tokenEnv := fs.String("token-env", "GREG_MCP_ACCESS_TOKEN", "environment variable holding the MCP access token for refresh")
	credentialFile := fs.String("credential-file", "", "read-only recovery credential file for refresh")
	waitForRun := fs.Duration("wait-for-run", 0, "wait for the verified GitHub attempt and report artifact (default 0)")
	wait := fs.Duration("wait", 0, "maximum live polling time after GitHub verification (0 to 3m, requires --refresh)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	useReceipt := flagWasSet(fs, "receipt")
	if fs.NArg() != 0 || *recordPath == "" ||
		(!useReceipt && (!validRecoveryCIReportRepo(*repo) || !validRecoveryCIGitHubNumber(*runID))) ||
		(useReceipt && (*receiptPath == "" || flagWasSet(fs, "repo") || flagWasSet(fs, "run") || flagWasSet(fs, "workflow"))) ||
		(*attempt != "" && !validRecoveryCIGitHubNumber(*attempt)) ||
		(*workflow != "" && recoveryCIWorkflowPath(*workflow) == "") ||
		(*artifact != "" && !recoveryCIArtifactPattern.MatchString(*artifact)) {
		return printErr("Recovery CI report", recoveryCIReportProblem(http.StatusBadRequest, "invalid_recovery_ci_report_arguments",
			"Provide --record and either --receipt or --repo OWNER/REPO with a numeric --run.", "Omit --repo, --run, and --workflow when using --receipt."))
	}
	if !*refresh && (flagWasSet(fs, "project") || flagWasSet(fs, "mcp-url") || flagWasSet(fs, "token-env") || flagWasSet(fs, "credential-file") || flagWasSet(fs, "wait")) {
		return printErr("Recovery CI report", recoveryCIReportProblem(http.StatusBadRequest, "recovery_ci_refresh_required",
			"Use --refresh with --project, --mcp-url, --token-env, --credential-file, or --wait.", "Run report --refresh to request a live recovery handoff."))
	}
	if *wait < 0 || *wait > postgresRecoveryCIMaxWait {
		return printErr("Recovery CI report", recoveryCIReportProblem(http.StatusBadRequest, "invalid_recovery_ci_report_wait",
			"Use a --wait duration between 0 and 3m.", "The poll budget begins after the GitHub report is verified."))
	}
	if *waitForRun < 0 {
		return printErr("Recovery CI report", recoveryCIReportProblem(http.StatusBadRequest, "invalid_recovery_ci_report_run_wait",
			"Use a non-negative --wait-for-run duration.", "For example, use --wait-for-run 5m."))
	}
	if flagWasSet(fs, "project") && !api.ValidProjectSlug(*project) {
		return printErr("Recovery CI report", recoveryCIReportProblem(http.StatusBadRequest, "recovery_ci_live_project_invalid",
			"Provide the original promotion's project slug.", "Use the project slug from the saved promotion plan."))
	}
	source, err := resolvePostgresRecoveryCILiveSource(fs, *mcpURL, *tokenEnv, *credentialFile)
	if err != nil {
		return printErr("Recovery CI report", err)
	}
	record, err := readPostgresRecoveryCIRecord(*recordPath)
	if err != nil {
		return printErr("Recovery CI report", err)
	}
	budget, interval := 30*time.Second, time.Duration(0)
	if *waitForRun > 0 {
		budget, interval = *waitForRun, postgresRecoveryCIGitHubPollInterval
	}
	gitHubExcludedEnv := ""
	if *refresh {
		gitHubExcludedEnv = *tokenEnv
	}
	query := postgresRecoveryCIReportQuery{
		repo: *repo, runID: *runID, attempt: *attempt, workflow: recoveryCIWorkflowPath(*workflow),
		artifact: *artifact, commit: record.ReviewedCommitSHA, excludedEnv: gitHubExcludedEnv,
	}
	if useReceipt {
		receipt, err := readRecoveryCIDispatchReceipt(*receiptPath, record)
		if err != nil {
			return printErr("Recovery CI report", err)
		}
		if receipt.RunAttempt != "" && *attempt != "" && receipt.RunAttempt != *attempt {
			return printErr("Recovery CI report", recoveryCIReportProblem(http.StatusConflict, "recovery_ci_dispatch_receipt_attempt_mismatch",
				"The requested run attempt differs from the dispatch receipt.", "Omit --attempt to use the verified attempt from the receipt."))
		}
		query.repo, query.repositoryID, query.runID, query.workflow = receipt.Repository, receipt.RepositoryID, receipt.RunID, receipt.Workflow
		if receipt.RunAttempt != "" {
			query.attempt = receipt.RunAttempt
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	fetched, err := query.fetch(ctx, interval)
	cancel()
	if err != nil {
		var pending *postgresRecoveryCIReportFailure
		if errors.As(err, &pending) {
			if useReceipt {
				pending.hintResumeReceipt()
			}
			return pending.render()
		}
		return printErr("Recovery CI report", err)
	}
	result, err := verifyRecoveryCIReport(fetched.raw, fetched.run, record, fetched.artifact, time.Now())
	if err != nil {
		return printErr("Recovery CI report", err)
	}
	if *refresh {
		liveProject := *project
		if liveProject == "" {
			liveProject = result.project
		}
		live := readPostgresRecoveryCILiveResult(liveProject, source, record, *wait)
		result.Live = &live
	}
	return result.render()
}

func verifyRecoveryCIReport(raw []byte, run postgresRecoveryCIGitHubRun, record postgresRecoveryReleaseRecord, artifact string, now time.Time) (postgresRecoveryCIReportResult, error) {
	var empty postgresRecoveryCIReportResult
	var report postgresRecoveryCIActionReport
	if json.Unmarshal(raw, &report) != nil || report.SchemaVersion != 1 || report.Source != "receipt" || !recoveryCIDecisionCode.MatchString(report.Code) {
		return empty, invalidRecoveryCIReport("The archive does not contain a version 1 recovery receipt report.")
	}
	workflow, runRef, hasRunRef := strings.Cut(run.Path, "@")
	reportWorkflow, reportRef, hasRef := strings.Cut(report.GitHub.WorkflowRef, "@")
	if !strings.EqualFold(report.GitHub.Repository, run.Repository.FullName) || report.GitHub.RepositoryID != run.Repository.ID.String() ||
		report.GitHub.RunID != run.ID.String() || report.GitHub.RunAttempt != run.Attempt.String() || report.GitHub.CommitSHA != run.HeadSHA ||
		reportWorkflow != report.GitHub.Repository+"/"+workflow || !hasRef || reportRef == "" || (hasRunRef && runRef != reportRef) {
		return empty, recoveryCIReportProblem(http.StatusConflict, "recovery_ci_report_run_mismatch", "The report does not identify the selected workflow run attempt.", "Upload a report from the current recovery Action with an artifact name unique to the attempt.")
	}
	target := postgresRecoveryCIReportTarget{
		CommitSHA: record.ReviewedCommitSHA, ProjectID: record.ProjectID, SchedulePlanID: record.SchedulePlanID,
		DatabaseID: record.DatabaseID, OperationID: record.OperationID, PromotionPlanID: record.PromotionPlanID, EnvironmentID: record.EnvironmentID,
	}
	got := report.postgresRecoveryCIReportTarget
	fullRecord := got == target
	if !fullRecord && (report.Outcome != "error" || !got.matchesPresent(target)) ||
		(report.Destination.EnvironmentID != "" && report.Destination.EnvironmentID != record.EnvironmentID) {
		return empty, recoveryCIReportProblem(http.StatusConflict, "recovery_ci_report_record_mismatch", "The report differs from the saved release record.", "Use the report for the exact reviewed promotion, recovery operation, and destination.")
	}
	result := postgresRecoveryCIReportResult{
		SchemaVersion: 1, GitHub: report.GitHub, Artifact: artifact, RecordVerified: fullRecord,
		Outcome: report.Outcome, Code: report.Code, DecisionCode: report.Code, CheckedAt: report.CheckedAt,
	}
	if fullRecord {
		result.postgresRecoveryCIReportTarget = target
		if api.ValidProjectSlug(report.Project) {
			result.project = report.Project
		}
	}
	result.NextStep = recoveryCIDecisionNextStep(report.Outcome)
	if result.NextStep == "" {
		return empty, invalidRecoveryCIReport("The recovery report has an unknown outcome.")
	}
	if report.Outcome == "error" {
		return result, nil
	}
	handoff := report.Handoff
	if report.CheckedAt == nil || report.CheckedAt.IsZero() || handoff.PlanID != record.PromotionPlanID ||
		handoff.EnvironmentID != record.EnvironmentID || handoff.Action != report.Outcome || handoff.Code != report.Code {
		return empty, invalidRecoveryCIReport("The promotion handoff does not match the recovery decision.")
	}
	if report.Outcome == "retry" {
		if handoff.RetryUntil == nil || !handoff.RetryUntil.After(*report.CheckedAt) {
			return empty, invalidRecoveryCIReport("The retry decision is missing a valid retry deadline.")
		}
		result.RetryUntil = handoff.RetryUntil
		result.RetryWindow = "open"
		if !handoff.RetryUntil.After(now) {
			result.Code, result.RetryWindow = "recovery_ci_report_stale", "expired"
			result.NextStep = "Run the recovery check again for a current promotion decision."
		}
	}
	return result, nil
}

func recoveryCIDecisionNextStep(outcome string) string {
	switch outcome {
	case "retry":
		return "Retry the original promotion within this window using its existing approval."
	case "wait":
		return "Check the linked recovery again when fresh backup evidence is available."
	case "replan":
		return "Review a fresh promotion plan for the destination."
	case "renew_approval":
		return "Renew the promotion approval and check the linked recovery again."
	case "error":
		return "Review the failure code and rerun the recovery check for this release record."
	default:
		return ""
	}
}

func (got postgresRecoveryCIReportTarget) matchesPresent(expected postgresRecoveryCIReportTarget) bool {
	return (got.CommitSHA == "" || got.CommitSHA == expected.CommitSHA) &&
		(got.ProjectID == "" || got.ProjectID == expected.ProjectID) &&
		(got.SchedulePlanID == "" || got.SchedulePlanID == expected.SchedulePlanID) &&
		(got.DatabaseID == "" || got.DatabaseID == expected.DatabaseID) &&
		(got.OperationID == "" || got.OperationID == expected.OperationID) &&
		(got.PromotionPlanID == "" || got.PromotionPlanID == expected.PromotionPlanID) &&
		(got.EnvironmentID == "" || got.EnvironmentID == expected.EnvironmentID)
}

func (r postgresRecoveryCIReportResult) render() int {
	if jsonOutput {
		if code := jsonOut(writeJSON(r)); code != 0 {
			return code
		}
	} else {
		r.printText()
	}
	if r.Live != nil {
		return recoveryCIReportExitCode(r.Live.Outcome, r.Live.RetryWindow)
	}
	return recoveryCIReportExitCode(r.Outcome, r.RetryWindow)
}

func (r postgresRecoveryCIReportResult) printText() {
	workflow, _, _ := strings.Cut(r.GitHub.WorkflowRef, "@")
	label := "Outcome"
	if r.Live != nil {
		label = "GitHub outcome"
	}
	_, _ = fmt.Fprintf(osStdout, "Recovery CI run %s attempt %s\nWorkflow %q\nReviewed commit %s\n%s %s (%s)\n",
		r.GitHub.RunID, r.GitHub.RunAttempt, workflow, r.GitHub.CommitSHA, label, r.Outcome, r.Code)
	if r.RecordVerified {
		_, _ = fmt.Fprintf(osStdout, "Recovery operation %s\nDestination %s\n", r.OperationID, r.EnvironmentID)
	} else {
		_, _ = fmt.Fprintln(osStdout, "The run failed before producing a complete recovery record.")
	}
	if r.RetryUntil != nil {
		_, _ = fmt.Fprintf(osStdout, "Retry window %s (deadline %s)\n", r.RetryWindow, r.RetryUntil.Format(time.RFC3339))
	}
	if r.Live == nil {
		_, _ = fmt.Fprintln(osStdout, r.NextStep)
	} else {
		r.Live.printText()
	}
}

func recoveryCIReportExitCode(outcome, retryWindow string) int {
	switch {
	case outcome == "error":
		return 2
	case retryWindow == "open":
		return 0
	default:
		return 1
	}
}
