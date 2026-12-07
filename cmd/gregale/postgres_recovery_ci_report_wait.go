package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const postgresRecoveryCIGitHubPollInterval = 5 * time.Second

type postgresRecoveryCIReportQuery struct {
	repo, repositoryID, runID, attempt, workflow, artifact, commit, excludedEnv string
	onVerifiedAttempt                                                           func(string) error
}

type postgresRecoveryCIReportArtifact struct {
	run      postgresRecoveryCIGitHubRun
	artifact string
	raw      []byte
}

func (q postgresRecoveryCIReportQuery) fetch(ctx context.Context, interval time.Duration) (postgresRecoveryCIReportArtifact, error) {
	var result postgresRecoveryCIReportArtifact
	run, err := readRecoveryCIGitHubRun(ctx, q.repo, q.runID, q.attempt, q.workflow, q.commit, q.excludedEnv)
	for interval > 0 && recoveryCIGitHubReadRetryable(err) && sleepContext(ctx, max(recoveryCIGitHubCooldown(err), interval)) == nil {
		run, err = readRecoveryCIGitHubRun(ctx, q.repo, q.runID, q.attempt, q.workflow, q.commit, q.excludedEnv)
	}
	if err != nil && !recoveryCIReportHasCode(err, "recovery_ci_run_pending") {
		return result, err
	}
	if q.repositoryID != "" && run.Repository.ID.String() != q.repositoryID {
		return result, recoveryCIReportProblem(http.StatusConflict, "recovery_ci_run_mismatch",
			"The GitHub run belongs to a different repository than the dispatch.", "Inspect the submitted run and its repository in GitHub.")
	}
	if err != nil && interval == 0 {
		return result, err
	}
	result.run = run
	if q.onVerifiedAttempt != nil {
		if err := q.onVerifiedAttempt(run.Attempt.String()); err != nil {
			return result, err
		}
	}
	result.artifact = q.artifact
	if result.artifact == "" {
		result.artifact = recoveryCIArtifactPrefix + "-" + run.ID.String() + "-" + run.Attempt.String()
	}
	if err != nil {
		run, err = waitForRecoveryCIReportRun(ctx, run, result.artifact, q.excludedEnv, interval)
		if err != nil {
			return result, err
		}
	}
	result.run = run
	for {
		result.raw, err = downloadRecoveryCIReport(ctx, run, result.artifact, q.excludedEnv)
		if err == nil || interval == 0 {
			return result, err
		}
		cooldown := recoveryCIGitHubCooldown(err)
		retryAt := time.Now().Add(cooldown)
		if ctx.Err() == context.DeadlineExceeded && (recoveryCIReportHasCode(err, "recovery_ci_artifact_list_failed") ||
			recoveryCIReportHasCode(err, "recovery_ci_artifact_download_failed")) {
			return result, newRecoveryCIReportPending(run, result.artifact, true, retryAt)
		}
		if !recoveryCIReportHasCode(err, "recovery_ci_report_missing") && !recoveryCIGitHubReadRetryable(err) {
			return result, err
		}
		if sleepContext(ctx, max(cooldown, interval)) != nil {
			return result, newRecoveryCIReportPending(run, result.artifact, true, retryAt)
		}
	}
}

func waitForRecoveryCIReportRun(ctx context.Context, pinned postgresRecoveryCIGitHubRun, artifact, excludedEnv string, interval time.Duration) (postgresRecoveryCIGitHubRun, error) {
	workflow, _, _ := strings.Cut(pinned.Path, "@")
	delay := interval
	var retryAt time.Time
	for sleepContext(ctx, delay) == nil {
		delay = interval
		retryAt = time.Time{}
		run, err := readRecoveryCIGitHubRun(ctx, pinned.Repository.FullName, pinned.ID.String(), pinned.Attempt.String(), workflow, pinned.HeadSHA, excludedEnv)
		if err != nil && !recoveryCIReportHasCode(err, "recovery_ci_run_pending") {
			cooldown := recoveryCIGitHubCooldown(err)
			retryAt = time.Now().Add(cooldown)
			if ctx.Err() == context.DeadlineExceeded && recoveryCIReportHasCode(err, "recovery_ci_run_unavailable") {
				break
			}
			if recoveryCIGitHubReadRetryable(err) {
				delay = max(cooldown, interval)
				continue
			}
			return run, err
		}
		if run.Repository.ID != pinned.Repository.ID {
			return run, recoveryCIReportProblem(http.StatusConflict, "recovery_ci_run_mismatch",
				"The GitHub repository identity changed while reading the pinned run attempt.", "Select the repository and run that checked this release record.")
		}
		if err == nil {
			return run, nil
		}
	}
	return pinned, newRecoveryCIReportPending(pinned, artifact, false, retryAt)
}

func recoveryCIGitHubReadRetryable(err error) bool {
	var problem *api.APIError
	return errors.As(err, &problem) && problem.Problem.Retryable != nil && *problem.Problem.Retryable
}

func recoveryCIGitHubCooldown(err error) time.Duration {
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.RetryAfterSeconds != nil {
		const maxDuration = time.Duration(1<<63 - 1)
		seconds := min(*problem.Problem.RetryAfterSeconds, int64(maxDuration/time.Second))
		return time.Duration(seconds) * time.Second
	}
	return 0
}

func recoveryCIReportHasCode(err error, code string) bool {
	var problem *api.APIError
	return errors.As(err, &problem) && problem.Problem.Code == code
}

type postgresRecoveryCIReportAttempt struct {
	Repository   string `json:"repository"`
	RepositoryID string `json:"repository_id"`
	RunID        string `json:"run_id"`
	RunAttempt   string `json:"run_attempt"`
	Workflow     string `json:"workflow"`
	CommitSHA    string `json:"commit_sha"`
}

type postgresRecoveryCIReportFailure struct {
	api.Problem
	ExitCode int                              `json:"exit_code"`
	Category string                           `json:"category"`
	GitHub   *postgresRecoveryCIReportAttempt `json:"github,omitempty"`
	Artifact string                           `json:"artifact,omitempty"`
}

func newRecoveryCIReportFailure(problem api.Problem) *postgresRecoveryCIReportFailure {
	exit := exitCodeForStatus(problem.Status)
	return &postgresRecoveryCIReportFailure{Problem: problem, ExitCode: exit, Category: exitCategory(exit)}
}

func newRecoveryCIReportPending(run postgresRecoveryCIGitHubRun, artifact string, waitingForArtifact bool, retryAt time.Time) *postgresRecoveryCIReportFailure {
	code, reason := "recovery_ci_run_pending", "is still pending"
	if waitingForArtifact {
		code, reason = "recovery_ci_artifact_pending", "has completed and its report artifact is still pending verification"
	}
	runID, attempt := run.ID.String(), run.Attempt.String()
	retryable := true
	pending := newRecoveryCIReportFailure(api.Problem{
		Status: http.StatusConflict, Code: code, Title: "PostgreSQL recovery CI report",
		Detail:    fmt.Sprintf("The wait budget ended while GitHub run %s attempt %s %s.", runID, attempt, reason),
		Hint:      fmt.Sprintf("Run report again with --run %s --attempt %s and the same record and selectors.", runID, attempt),
		Retryable: &retryable,
	})
	workflow, _, _ := strings.Cut(run.Path, "@")
	pending.GitHub = &postgresRecoveryCIReportAttempt{
		Repository: run.Repository.FullName, RepositoryID: run.Repository.ID.String(),
		RunID: runID, RunAttempt: attempt, Workflow: workflow, CommitSHA: run.HeadSHA,
	}
	pending.Artifact = artifact
	if remaining := time.Until(retryAt); remaining > 0 {
		seconds := int64((remaining-time.Nanosecond)/time.Second) + 1
		pending.RetryAfterSeconds = &seconds
		pending.Hint = pending.resumeHint(pending.Hint)
	}
	return pending
}

func (p *postgresRecoveryCIReportFailure) Error() string { return p.Detail }

func (p *postgresRecoveryCIReportFailure) hintResumeReceipt() {
	if p.GitHub != nil {
		p.Hint = p.resumeHint(fmt.Sprintf("Run report again with the same --receipt and --record and with --attempt %s.", p.GitHub.RunAttempt))
	}
}

func (p *postgresRecoveryCIReportFailure) resumeHint(hint string) string {
	if p.RetryAfterSeconds != nil && *p.RetryAfterSeconds > 0 {
		return fmt.Sprintf("GitHub is rate limiting this request. Wait %d seconds before retrying. %s", *p.RetryAfterSeconds, hint)
	}
	return hint
}

func (p *postgresRecoveryCIReportFailure) render() int {
	if jsonOutput {
		_ = json.NewEncoder(osStderr).Encode(p)
		return p.ExitCode
	}
	return printErr("Recovery CI report", &api.APIError{Problem: p.Problem})
}
