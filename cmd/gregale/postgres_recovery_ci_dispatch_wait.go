package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func (r *postgresRecoveryCIDispatchResult) waitForReport(budget time.Duration, excludedEnv, recordPath string, record postgresRecoveryReleaseRecord, receipt *recoveryCIDispatchReceiptFile) {
	query := postgresRecoveryCIReportQuery{
		repo: r.Repository, repositoryID: r.repositoryID, runID: r.RunID,
		workflow: r.Workflow, commit: record.ReviewedCommitSHA, excludedEnv: excludedEnv,
	}
	if receipt != nil {
		query.onVerifiedAttempt = func(attempt string) error {
			err := receipt.pinAttempt(attempt)
			if err != nil {
				r.setReceiptError("The workflow was submitted and its verified attempt could not be saved to the receipt file.")
			}
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	fetched, err := query.fetch(ctx, postgresRecoveryCIGitHubPollInterval)
	timedOut := ctx.Err() == context.DeadlineExceeded
	cancel()
	attempt := fetched.run.Attempt.String()
	if r.ReceiptError != nil {
		// A changed receipt might no longer be usable for this run.
		r.ReportArgs = append(r.exactRunReportArgs(recordPath), "--wait-for-run", budget.String(), "--attempt", attempt)
		return
	}
	if err == nil {
		var report postgresRecoveryCIReportResult
		report, err = verifyRecoveryCIReport(fetched.raw, fetched.run, record, fetched.artifact, time.Now())
		if err == nil {
			r.Report = &report
			r.NextStep = report.NextStep
		}
	}
	if err != nil {
		r.ReportError = recoveryCIDispatchReportFailure(err, timedOut)
		if r.ReportError.GitHub != nil {
			attempt = r.ReportError.GitHub.RunAttempt
			if receipt != nil {
				r.ReportError.hintResumeReceipt()
			}
		}
		r.ReportArgs = append(r.ReportArgs, "--wait-for-run", budget.String())
		r.NextStep = r.ReportError.Hint
		if r.NextStep == "" {
			r.NextStep = "Inspect the report error for this submitted run."
		}
	}
	if attempt != "" {
		r.ReportArgs = append(r.ReportArgs, "--attempt", attempt)
	}
}

func recoveryCIDispatchReportFailure(err error, timedOut bool) *postgresRecoveryCIReportFailure {
	var pending *postgresRecoveryCIReportFailure
	if errors.As(err, &pending) {
		return pending
	}
	var problem *api.APIError
	if errors.As(err, &problem) {
		if timedOut && problem.Problem.Code == "recovery_ci_run_unavailable" {
			retryable := true
			pending := newRecoveryCIReportFailure(api.Problem{
				Status: http.StatusConflict, Code: "recovery_ci_run_pending", Title: "PostgreSQL recovery CI report",
				Detail:    "The wait budget ended before the submitted GitHub run could be verified.",
				Retryable: &retryable, RetryAfterSeconds: problem.Problem.RetryAfterSeconds,
			})
			pending.Hint = pending.resumeHint("Resume with the run ID from the dispatch receipt.")
			return pending
		}
		return newRecoveryCIReportFailure(problem.Problem)
	}
	return newRecoveryCIReportFailure(api.Problem{
		Status: http.StatusBadGateway, Code: "recovery_ci_report_unavailable", Title: "PostgreSQL recovery CI report",
		Detail: "Could not read and verify the report for the submitted run.",
	})
}
