package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const (
	recoveryCIPass    = "pass"
	recoveryCIBlock   = "blocked"
	recoveryCIRuntime = "needs_runtime_check"
)

type postgresRecoveryCIPreflightCheck struct {
	Status   string `json:"status"`
	Code     string `json:"code"`
	Input    string `json:"input,omitempty"`
	Detail   string `json:"detail"`
	NextStep string `json:"next_step,omitempty"`
}

type postgresRecoveryCIPreflight struct {
	SchemaVersion     int                                `json:"schema_version"`
	Outcome           string                             `json:"outcome"`
	BindingID         string                             `json:"binding_id"`
	BindingStatus     string                             `json:"binding_status"`
	ExpiresAt         time.Time                          `json:"expires_at"`
	SecondsRemaining  int64                              `json:"seconds_remaining"`
	WorkflowRef       string                             `json:"workflow_ref"`
	ReviewedCommitSHA string                             `json:"reviewed_commit_sha"`
	Job               string                             `json:"job,omitempty"`
	Step              int                                `json:"step,omitempty"`
	Checks            []postgresRecoveryCIPreflightCheck `json:"checks"`
	DispatchPlan      *postgresRecoveryCIDispatchPlan    `json:"dispatch_plan,omitempty"`
}

func (r *postgresRecoveryCIPreflight) check(status, code, detail, next string) {
	r.addCheck(postgresRecoveryCIPreflightCheck{Status: status, Code: code, Detail: detail, NextStep: next})
}

func (r *postgresRecoveryCIPreflight) addCheck(check postgresRecoveryCIPreflightCheck) {
	r.Checks = append(r.Checks, check)
	if check.Status == recoveryCIBlock || check.Status == recoveryCIRuntime && r.Outcome == recoveryCIPass {
		r.Outcome = check.Status
	}
}

func cmdPostgresRecoveryCIPreflight(args []string) int {
	fs := newFlagSet("postgres recovery-ci preflight", flag.ContinueOnError)
	recordPath := fs.String("record", "", "saved version 1 PostgreSQL recovery release record JSON")
	job := fs.String("job", "", "GitHub Actions job ID to inspect when the workflow has multiple recovery checks")
	dispatchPlan := fs.Bool("dispatch-plan", false, "verify the current branch and prepare workflow_dispatch inputs")
	endpoint := fs.String("mcp-url", os.Getenv("GREG_MCP_URL"), "management MCP endpoint (defaults to GREG_MCP_URL or the active profile)")
	tokenEnv := fs.String("token-env", "GREG_MCP_ACCESS_TOKEN", "environment variable holding the originating MCP OAuth access token")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !validPostgresRestoreDrillRunID(fs.Arg(0)) || *recordPath == "" {
		return printPostgresRecoveryCIBindingProblem(http.StatusBadRequest, "invalid_recovery_ci_arguments", "Provide one canonical binding UUID and the saved release record with --record.", "")
	}
	record, err := readPostgresRecoveryCIRecord(*recordPath)
	if err != nil {
		return printErr("Recovery CI preflight", err)
	}
	mcpURL, err := postgresRecoveryCIEndpoint(*endpoint)
	if err != nil {
		return printErr("Recovery CI preflight", err)
	}
	token, err := postgresRecoveryCIToken(*tokenEnv)
	if err != nil {
		return printErr("Recovery CI preflight", err)
	}
	status, err := readPostgresRecoveryCIBindingStatus(mcpURL, token, http.MethodGet, fs.Arg(0))
	if err != nil {
		return printErr("Could not read recovery CI binding", err)
	}
	return buildPostgresRecoveryCIPreflight(status, record, mcpURL.String(), *tokenEnv, *job, *dispatchPlan).render()
}

func buildPostgresRecoveryCIPreflight(status mcpmanagement.PostgresRecoveryCIBindingStatus, record postgresRecoveryReleaseRecord, mcpURL, tokenEnv, job string, dispatchPlan bool) postgresRecoveryCIPreflight {
	report := postgresRecoveryCIPreflight{
		SchemaVersion: 1, Outcome: recoveryCIPass, BindingID: status.BindingID, BindingStatus: status.Status,
		ExpiresAt: status.ExpiresAt, WorkflowRef: status.GitHub.WorkflowRef, ReviewedCommitSHA: status.ReviewedCommitSHA,
	}
	if dispatchPlan {
		report.DispatchPlan = newPostgresRecoveryCIDispatchPlan(status)
		if status.GitHub.EventName != "workflow_dispatch" {
			report.check(recoveryCIBlock, "recovery_ci_dispatch_event_mismatch", "The binding does not authorize workflow_dispatch.", "Use the approved trigger or register a binding for workflow_dispatch.")
		}
	}
	if status.Status != mcpmanagement.PostgresRecoveryCIBindingActive {
		report.check(recoveryCIBlock, status.Code, "The binding cannot be redeemed.", status.NextStep)
	}
	report.checkRecord(status, record)
	if report.Outcome != recoveryCIBlock {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		report.checkReviewedWorkflow(ctx, tokenEnv, job, mcpURL, status, record)
	}
	remaining := time.Until(status.ExpiresAt)
	report.SecondsRemaining = max(0, int64(remaining/time.Second))
	if status.Status == mcpmanagement.PostgresRecoveryCIBindingActive {
		if remaining <= 0 {
			report.check(recoveryCIBlock, "recovery_oidc_binding_expired", "The binding expired during preflight.", "Register a fresh binding on the original connection.")
		} else {
			report.check(recoveryCIPass, status.Code, "The binding has time remaining.", "")
		}
	}
	if report.DispatchPlan != nil {
		report.DispatchPlan.finish(report.Outcome, report.SecondsRemaining)
	}
	return report
}

func (r *postgresRecoveryCIPreflight) checkRecord(status mcpmanagement.PostgresRecoveryCIBindingStatus, record postgresRecoveryReleaseRecord) {
	if record.ReviewedCommitSHA != status.ReviewedCommitSHA || record.OperationID != status.OperationID ||
		status.ReleaseRecord != nil && record != postgresRecoveryReleaseRecord(*status.ReleaseRecord) {
		r.check(recoveryCIBlock, "recovery_oidc_record_mismatch", "The saved release record differs from the approved binding.", "Use the exact record supplied when registering this binding.")
		return
	}
	if status.ReleaseRecord == nil {
		r.check(recoveryCIRuntime, "recovery_ci_binding_record_unavailable", "The bridge confirmed the commit and operation but omitted the full approved record.", "Use the saved record from binding registration. The Action exchange checks all record fields.")
		return
	}
	r.check(recoveryCIPass, "recovery_ci_record_matches", "The saved record matches the approved binding.", "")
}

func (r *postgresRecoveryCIPreflight) checkReviewedWorkflow(ctx context.Context, tokenEnv, job, mcpURL string, status mcpmanagement.PostgresRecoveryCIBindingStatus, record postgresRecoveryReleaseRecord) {
	github := status.GitHub
	if !validPostgresRecoveryCIGitHub(github) {
		r.check(recoveryCIBlock, "invalid_recovery_oidc_binding", "The binding has an invalid GitHub workflow identity.", "Review the GitHub repository and workflow when registering a fresh binding.")
		return
	}
	defaultBranch, err := lookupPostgresRecoveryCIRepository(ctx, &github, tokenEnv)
	if err != nil {
		code := "recovery_ci_github_lookup_failed"
		var problem *api.APIError
		if errors.As(err, &problem) {
			code = problem.Problem.Code
		}
		r.check(recoveryCIBlock, code, "Could not resolve the GitHub repository for this binding.", "Install and authenticate gh for github.com with access to the exact repository.")
		return
	}
	if github != status.GitHub {
		r.check(recoveryCIBlock, "recovery_oidc_repository_mismatch", "GitHub returned a different repository identity.", "Register a binding for the current repository and owner IDs.")
		return
	}
	path := strings.TrimSuffix(strings.TrimPrefix(github.WorkflowRef, github.Repository+"/"), "@"+github.Ref)
	if r.DispatchPlan != nil && !r.checkDispatchBranch(ctx, tokenEnv, github) {
		return
	}
	raw, err := fetchPostgresRecoveryCIWorkflow(ctx, tokenEnv, github.Repository, path, status.ReviewedCommitSHA)
	if err != nil {
		r.check(recoveryCIBlock, "recovery_ci_workflow_unavailable", "Could not read the bound workflow at the reviewed commit.", "Check gh access, the workflow path, and the reviewed commit.")
		return
	}
	r.checkWorkflow(raw, defaultBranch, job, mcpURL, status, record)
	if r.DispatchPlan != nil && r.Outcome != recoveryCIBlock {
		r.checkDispatchDefaultWorkflow(ctx, tokenEnv, github, path, defaultBranch)
	}
}

func fetchPostgresRecoveryCIWorkflow(ctx context.Context, tokenEnv, repository, path, commit string) ([]byte, error) {
	query := url.Values{"ref": {commit}}
	return readPostgresRecoveryCIGitHub(ctx, tokenEnv, 512<<10, "--method", "GET", "-H", "Accept: application/vnd.github.raw+json",
		"repos/"+repository+"/contents/"+path+"?"+query.Encode())
}

func (r postgresRecoveryCIPreflight) render() int {
	if jsonOutput {
		if code := jsonOut(writeJSON(r)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Recovery CI preflight %s\nBinding %s (%d seconds remaining, expires %s)\nWorkflow %q\nReviewed commit %s\n",
			r.Outcome, r.BindingID, r.SecondsRemaining, r.ExpiresAt.Format(time.RFC3339), r.WorkflowRef, r.ReviewedCommitSHA)
		if r.Job != "" {
			_, _ = fmt.Fprintf(osStdout, "Job %q, step %d\n", r.Job, r.Step)
		}
		if r.DispatchPlan != nil {
			r.DispatchPlan.printText()
		}
		for _, check := range r.Checks {
			_, _ = fmt.Fprintf(osStdout, "  %s %s — %s\n", check.Status, check.Code, check.Detail)
			if check.NextStep != "" {
				_, _ = fmt.Fprintf(osStdout, "    %s\n", check.NextStep)
			}
		}
	}
	switch r.Outcome {
	case recoveryCIBlock:
		return 1
	case recoveryCIRuntime:
		return 2
	default:
		return 0
	}
}
