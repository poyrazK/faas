package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

type postgresRecoveryCIDispatchResult struct {
	SchemaVersion     int                                `json:"schema_version"`
	Outcome           string                             `json:"outcome"`
	Code              string                             `json:"code"`
	BindingID         string                             `json:"binding_id"`
	Repository        string                             `json:"repository,omitempty"`
	Workflow          string                             `json:"workflow,omitempty"`
	Ref               string                             `json:"ref,omitempty"`
	ReviewedCommitSHA string                             `json:"reviewed_commit_sha,omitempty"`
	GitHubStatus      int                                `json:"github_status,omitempty"`
	RunID             string                             `json:"run_id,omitempty"`
	RunURL            string                             `json:"run_url,omitempty"`
	ReceiptPath       string                             `json:"receipt_path,omitempty"`
	ReceiptError      *api.Problem                       `json:"receipt_error,omitempty"`
	WorkflowRunsURL   string                             `json:"workflow_runs_url,omitempty"`
	ReportArgs        []string                           `json:"report_args,omitempty"`
	Checks            []postgresRecoveryCIPreflightCheck `json:"checks,omitempty"`
	Report            *postgresRecoveryCIReportResult    `json:"report,omitempty"`
	ReportError       *postgresRecoveryCIReportFailure   `json:"report_error,omitempty"`
	NextStep          string                             `json:"next_step"`
	repositoryID      string
}

func cmdPostgresRecoveryCIDispatch(args []string) int {
	fs := newFlagSet("postgres recovery-ci dispatch", flag.ContinueOnError)
	recordPath := fs.String("record", "", "saved version 1 PostgreSQL recovery release record JSON")
	job := fs.String("job", "", "GitHub Actions job ID to inspect when the workflow has multiple recovery checks")
	endpoint := fs.String("mcp-url", os.Getenv("GREG_MCP_URL"), "management MCP endpoint (defaults to GREG_MCP_URL or the active profile)")
	tokenEnv := fs.String("token-env", "GREG_MCP_ACCESS_TOKEN", "environment variable holding the originating MCP OAuth access token")
	waitForRun := fs.Duration("wait-for-run", 0, "wait for the submitted GitHub run and its verified report (default 0)")
	receiptOut := fs.String("receipt-out", "", "save the dispatch receipt to a new file before waiting")
	yes := fs.Bool("yes", false, "confirm dispatch of the verified GitHub workflow")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !validPostgresRestoreDrillRunID(fs.Arg(0)) || *recordPath == "" {
		return printPostgresRecoveryCIBindingProblem(http.StatusBadRequest, "invalid_recovery_ci_arguments", "Provide one canonical binding UUID and the saved release record with --record.", "")
	}
	if !*yes {
		return printPostgresRecoveryCIBindingProblem(http.StatusBadRequest, "recovery_ci_dispatch_confirmation_required",
			"Use --yes to confirm dispatch of the verified GitHub workflow.", "Use preflight --dispatch-plan to review the inputs.")
	}
	if *waitForRun < 0 {
		return printErr("Recovery CI dispatch", recoveryCIReportProblem(http.StatusBadRequest, "invalid_recovery_ci_report_run_wait",
			"Use a non-negative --wait-for-run duration.", "For example, use --wait-for-run 5m."))
	}
	record, err := readPostgresRecoveryCIRecord(*recordPath)
	if err != nil {
		return printErr("Recovery CI dispatch", err)
	}
	mcpURL, err := postgresRecoveryCIEndpoint(*endpoint)
	if err != nil {
		return printErr("Recovery CI dispatch", err)
	}
	token, err := postgresRecoveryCIToken(*tokenEnv)
	if err != nil {
		return printErr("Recovery CI dispatch", err)
	}
	var receipt *recoveryCIDispatchReceiptFile
	if flagWasSet(fs, "receipt-out") {
		receipt, err = prepareRecoveryCIDispatchReceipt(*receiptOut)
		if err != nil {
			return printErr("Recovery CI dispatch", err)
		}
		defer receipt.cleanup()
	}
	result := dispatchPostgresRecoveryCI(mcpURL, token, *tokenEnv, *job, fs.Arg(0), *recordPath, record)
	if result.Outcome == "submitted" {
		if receipt != nil {
			if err := receipt.publish(result, record); err != nil {
				result.setReceiptError("The workflow was submitted and the receipt file could not be saved.")
				return result.render()
			}
			result.ReceiptPath = *receiptOut
			result.ReportArgs = []string{"gregale", "postgres", "recovery-ci", "report", "--receipt", *receiptOut,
				"--record", *recordPath, "--json"}
		}
		if *waitForRun > 0 {
			result.waitForReport(*waitForRun, *tokenEnv, *recordPath, record, receipt)
		}
	}
	return result.render()
}

func dispatchPostgresRecoveryCI(mcpURL *url.URL, token, tokenEnv, job, bindingID, recordPath string, record postgresRecoveryReleaseRecord) postgresRecoveryCIDispatchResult {
	result := postgresRecoveryCIDispatchResult{SchemaVersion: 1, BindingID: bindingID, Outcome: "rejected"}
	binding, err := readPostgresRecoveryCIBindingStatus(mcpURL, token, http.MethodGet, bindingID)
	if err != nil {
		result.Code = "recovery_ci_dispatch_binding_unavailable"
		result.NextStep = "Check the binding and originating OAuth connection before dispatch."
		return result
	}
	preflight := buildPostgresRecoveryCIPreflight(binding, record, mcpURL.String(), tokenEnv, job, true)
	plan := preflight.DispatchPlan
	result.Repository, result.Workflow, result.Ref = plan.Repository, plan.Workflow, plan.Ref
	result.repositoryID = binding.GitHub.RepositoryID
	result.ReviewedCommitSHA = plan.ReviewedCommitSHA
	result.WorkflowRunsURL = "https://github.com/" + plan.Repository + "/actions/workflows/" + url.PathEscape(path.Base(plan.Workflow))
	if plan.Status != "ready" || plan.Payload == nil {
		result.Code = "recovery_ci_dispatch_preflight_blocked"
		if plan.Status == "needs_review" {
			result.Code = "recovery_ci_dispatch_needs_review"
		}
		result.Checks = preflight.Checks
		result.NextStep = "Resolve the preflight checks and review the dispatch plan again."
		return result
	}

	latest, err := readPostgresRecoveryCIBindingStatus(mcpURL, token, http.MethodGet, bindingID)
	if err != nil {
		result.Code = "recovery_ci_dispatch_binding_unavailable"
		result.NextStep = "Check the binding and originating OAuth connection before dispatch."
		return result
	}
	if latest.Status != mcpmanagement.PostgresRecoveryCIBindingActive || !time.Now().Before(latest.ExpiresAt) {
		result.Code, result.NextStep = latest.Code, latest.NextStep
		if latest.Status == mcpmanagement.PostgresRecoveryCIBindingActive {
			result.Code, result.NextStep = mcpmanagement.PostgresRecoveryCIBindingDecision(mcpmanagement.PostgresRecoveryCIBindingExpired)
		}
		return result
	}
	if latest.GitHub != binding.GitHub || latest.Project != binding.Project ||
		latest.ReleaseRecord == nil || postgresRecoveryReleaseRecord(*latest.ReleaseRecord) != record {
		result.Code = "recovery_ci_dispatch_binding_changed"
		result.NextStep = "Review the current binding and exact release record before dispatch."
		return result
	}
	ctx, cancel := context.WithDeadline(context.Background(), minRecoveryCIDispatchDeadline(latest.ExpiresAt))
	defer cancel()
	branchMatches := preflight.checkDispatchBranch(ctx, tokenEnv, latest.GitHub)
	if !time.Now().Before(latest.ExpiresAt) {
		result.Code, result.NextStep = mcpmanagement.PostgresRecoveryCIBindingDecision(mcpmanagement.PostgresRecoveryCIBindingExpired)
		return result
	}
	if !branchMatches {
		check := preflight.Checks[len(preflight.Checks)-1]
		result.Code, result.NextStep = check.Code, check.NextStep
		return result
	}
	return result.submit(ctx, tokenEnv, recordPath, *plan.Payload)
}

func minRecoveryCIDispatchDeadline(lease time.Time) time.Time {
	deadline := time.Now().Add(30 * time.Second)
	if lease.Before(deadline) {
		return lease
	}
	return deadline
}

func (r postgresRecoveryCIDispatchResult) submit(ctx context.Context, tokenEnv, recordPath string, payload postgresRecoveryCIDispatchPayload) postgresRecoveryCIDispatchResult {
	r.Code = "recovery_ci_dispatch_request_unavailable"
	r.NextStep = "Check gh access and review preflight before dispatch."
	body, err := json.Marshal(payload)
	if err != nil {
		return r
	}
	workflow := path.Base(r.Workflow)
	target := "repos/" + r.Repository + "/actions/workflows/" + url.PathEscape(workflow) + "/dispatches"
	cmd, err := postgresRecoveryCIGitHubCommand(ctx, tokenEnv, "--method", "POST", "--include",
		"-H", "Accept: application/vnd.github+json", "-H", "Content-Type: application/json",
		"-H", "X-GitHub-Api-Version: 2026-03-10", "--input", "-", target)
	if err != nil {
		return r
	}
	cmd.Env = append(cmd.Env, "NO_COLOR=1")
	cmd.Stdin = bytes.NewReader(body)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return r
	}
	if err := cmd.Start(); err != nil {
		return r
	}
	const maxDispatchResponse = 64 << 10
	raw, readErr := io.ReadAll(io.LimitReader(stdout, maxDispatchResponse+1))
	if readErr != nil || len(raw) > maxDispatchResponse {
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
	r.Outcome, r.Code = "outcome_unknown", "recovery_ci_dispatch_outcome_unknown"
	r.NextStep = "Check the GitHub workflow runs for this dispatch before submitting again."
	if readErr != nil || len(raw) > maxDispatchResponse {
		return r
	}
	response, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(raw)), &http.Request{Method: http.MethodPost})
	if err != nil {
		return r
	}
	defer func() { _ = response.Body.Close() }()
	r.GitHubStatus = response.StatusCode
	switch response.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound,
		http.StatusMethodNotAllowed, http.StatusConflict, http.StatusGone, http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		r.Outcome, r.Code = "rejected", "recovery_ci_dispatch_github_rejected"
		r.NextStep = "Check the workflow inputs and GitHub Actions permissions, then run preflight again."
		return r
	case http.StatusOK:
		var receipt struct {
			RunID json.Number `json:"workflow_run_id"`
		}
		data, err := io.ReadAll(response.Body)
		if err == nil && json.Unmarshal(data, &receipt) == nil && validRecoveryCIGitHubNumber(receipt.RunID.String()) {
			r.Outcome, r.Code = "submitted", "recovery_ci_dispatch_submitted"
			r.RunID = receipt.RunID.String()
			r.RunURL = "https://github.com/" + r.Repository + "/actions/runs/" + r.RunID
			r.ReportArgs = r.exactRunReportArgs(recordPath)
			r.NextStep = "Read the verified recovery report after this GitHub run finishes."
		}
	}
	return r
}

func (r postgresRecoveryCIDispatchResult) exactRunReportArgs(recordPath string) []string {
	return []string{"gregale", "postgres", "recovery-ci", "report", "--repo", r.Repository, "--run", r.RunID,
		"--workflow", path.Base(r.Workflow), "--record", recordPath, "--json"}
}

func (r postgresRecoveryCIDispatchResult) render() int {
	if jsonOutput {
		if code := jsonOut(writeJSON(r)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Recovery CI dispatch %s (%s)\n", r.Outcome, r.Code)
		if r.RunURL != "" {
			_, _ = fmt.Fprintf(osStdout, "GitHub run %s\n", r.RunURL)
			var command []string
			for _, arg := range r.ReportArgs {
				if strings.IndexFunc(arg, unicode.IsControl) >= 0 {
					command = nil
					break
				}
				command = append(command, recoveryArgument(arg))
			}
			if command != nil {
				_, _ = fmt.Fprintln(osStdout, strings.Join(command, " "))
			}
		} else if r.WorkflowRunsURL != "" {
			_, _ = fmt.Fprintf(osStdout, "GitHub workflow %s\n", r.WorkflowRunsURL)
		}
		if r.ReceiptPath != "" {
			_, _ = fmt.Fprintf(osStdout, "Dispatch receipt saved to %q\n", r.ReceiptPath)
		}
		if r.Report != nil {
			r.Report.printText()
		} else {
			_, _ = fmt.Fprintln(osStdout, r.NextStep)
		}
		if r.ReportError != nil {
			return r.ReportError.render()
		}
		if r.ReceiptError != nil {
			_, _ = fmt.Fprintln(osStdout, r.ReceiptError.Detail)
		}
	}
	if r.ReceiptError != nil {
		return 1
	}
	if r.ReportError != nil {
		return r.ReportError.ExitCode
	}
	if r.Report != nil {
		return recoveryCIReportExitCode(r.Report.Outcome, r.Report.RetryWindow)
	}
	switch r.Outcome {
	case "submitted":
		return 0
	case "outcome_unknown":
		return 2
	default:
		return 1
	}
}

func (r *postgresRecoveryCIDispatchResult) setReceiptError(detail string) {
	r.NextStep = "Use report_args to resume reading the submitted run."
	r.ReceiptError = &api.Problem{
		Status: http.StatusConflict, Code: "recovery_ci_dispatch_receipt_write_failed", Title: "PostgreSQL recovery CI dispatch",
		Detail: detail, Hint: r.NextStep,
	}
}
