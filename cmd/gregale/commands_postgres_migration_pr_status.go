package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

const postgresMigrationPRPollInterval = 5 * time.Second

var errPostgresMigrationPRMismatch = errors.New("the result does not match the requested pull request and commits")

type postgresMigrationPRStatusResult struct {
	api.PostgresMigrationPullRequest
	Readiness *postgresrehearsal.PullRequestReadiness `json:"readiness,omitempty"`
	Wait      *postgresMigrationPRWaitOutcome         `json:"wait,omitempty"`
}

type postgresMigrationPRWaitOutcome struct {
	Status string `json:"status"`
	Code   string `json:"code"`
}

func cmdPostgresMigrationPRStatus(app string, pr int64, baseSHA, headSHA string, requirePass bool, waitTimeout time.Duration) int {
	if !api.ValidAppSlug(app) || (baseSHA == "") != (headSHA == "") {
		return printErr("Invalid flags", errors.New("choose a valid app slug and supply both expected SHAs together"))
	}
	if requirePass && !postgresrehearsal.ValidExpectedPair(baseSHA, headSHA) {
		return printErr("Invalid flags", errors.New("--require-pass needs both expected commits as full lowercase Git SHAs"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}

	ctx := context.Background()
	wait := waitTimeout > 0
	if wait {
		signalCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(signalCtx, waitTimeout)
		defer cancel()
	}
	read := func(ctx context.Context) (postgresMigrationPRStatusResult, error) {
		result, err := client.GetPostgresMigrationPullRequest(ctx, app, pr)
		if err != nil {
			return postgresMigrationPRStatusResult{}, err
		}
		if !result.Matches(app, pr, "", "") || !requirePass && !result.Matches(app, pr, baseSHA, headSHA) {
			return postgresMigrationPRStatusResult{}, errPostgresMigrationPRMismatch
		}
		out := postgresMigrationPRStatusResult{PostgresMigrationPullRequest: result}
		if requirePass {
			assessment := postgresrehearsal.AssessPullRequest(result, baseSHA, headSHA)
			out.Readiness = &assessment.Readiness
		}
		return out, nil
	}
	out, err := observePostgresMigrationPRStatus(ctx, read, wait)
	if err == nil {
		return renderPostgresMigrationPRStatus(out)
	}
	if wait && ctx.Err() != nil {
		return renderPostgresMigrationPRWaitStopped(out, app, pr, ctx.Err())
	}
	if errors.Is(err, errPostgresMigrationPRMismatch) {
		return printErr("Could not confirm rehearsal result", err)
	}
	return printErr("Could not read the pull request rehearsal", err)
}

// Only pending verdicts are polled. Retain the last complete observation if
// the caller's deadline or interrupt stops a later request mid-flight.
func observePostgresMigrationPRStatus(ctx context.Context, read func(context.Context) (postgresMigrationPRStatusResult, error), wait bool) (postgresMigrationPRStatusResult, error) {
	var last postgresMigrationPRStatusResult
	announced := false
	for ctx.Err() == nil {
		out, err := read(ctx)
		if err != nil {
			return last, err
		}
		if ctx.Err() != nil {
			break
		}
		last = out
		if !wait || out.Readiness == nil || out.Readiness.Status != "pending" {
			return out, nil
		}
		if !announced {
			PrintProgress(osStderr, "Waiting for PostgreSQL rehearsal for %s PR #%d…", out.App, out.PR)
			announced = true
		}
		if err := sleepContext(ctx, postgresMigrationPRPollInterval); err != nil {
			return last, err
		}
	}
	return last, ctx.Err()
}

func renderPostgresMigrationPRWaitStopped(out postgresMigrationPRStatusResult, app string, pr int64, err error) int {
	if out.Readiness == nil {
		out.PostgresMigrationPullRequest = api.PostgresMigrationPullRequest{
			App: app, PR: pr, Status: "unverified", Code: "rehearsal_status_unobserved",
		}
		out.Readiness = &postgresrehearsal.PullRequestReadiness{Status: out.Status, Code: out.Code}
	}
	out.Wait = &postgresMigrationPRWaitOutcome{Status: "interrupted", Code: "rehearsal_wait_interrupted"}
	if errors.Is(err, context.DeadlineExceeded) {
		out.Wait = &postgresMigrationPRWaitOutcome{Status: "timed_out", Code: "rehearsal_wait_timeout"}
	}
	return renderPostgresMigrationPRStatus(out)
}

func renderPostgresMigrationPRStatus(result postgresMigrationPRStatusResult) int {
	exit := 0
	if result.Readiness != nil && !result.Readiness.Passed {
		exit = 1
	}
	if result.Wait != nil {
		exit = 130
		if result.Wait.Status == "timed_out" {
			exit = 3
		}
	}
	if jsonOutput {
		if code := jsonOut(json.NewEncoder(osStdout).Encode(result)); code != 0 {
			return code
		}
		return exit
	}
	if result.Wait != nil {
		_, _ = fmt.Fprintf(osStdout, "Wait: %s (%s)\n", result.Wait.Status, result.Wait.Code)
	}
	if result.Readiness != nil {
		_, _ = fmt.Fprintf(osStdout, "CI verdict: %s (%s)\n", result.Readiness.Status, result.Readiness.Code)
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL rehearsal for %s PR #%d: %s\n", result.App, result.PR, result.Status)
	if result.Code != "" {
		_, _ = fmt.Fprintf(osStdout, "Reason: %s\n", result.Code)
	}
	if result.BaseSHA != "" {
		_, _ = fmt.Fprintf(osStdout, "Base: %s\nCandidate: %s\n", result.BaseSHA, result.HeadSHA)
	}
	if result.Run != nil {
		_, _ = fmt.Fprintf(osStdout, "Run: %s\nStep: %s\n", result.Run.RunID, result.Run.Step)
		printManagedMigrationRunChecks(*result.Run)
	}
	return exit
}
