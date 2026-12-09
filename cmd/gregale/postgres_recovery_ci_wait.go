package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const postgresRecoveryCIMaxWait = 3 * time.Minute

type postgresRecoveryCICheckResult struct {
	SchemaVersion int `json:"schema_version"`
	postgresRecoveryCILiveResult
}

type postgresRecoveryCILiveResult struct {
	postgresRecoveryCILiveDecision
	Polling *postgresRecoveryCIPolling `json:"polling,omitempty"`
}

type postgresRecoveryCIPolling struct {
	BudgetSeconds float64 `json:"budget_seconds"`
	Reads         int     `json:"reads"`
	ElapsedMS     int64   `json:"elapsed_ms"`
	StopReason    string  `json:"stop_reason"`
}

func readPostgresRecoveryCILiveResult(project string, source postgresRecoveryCILiveSource, record postgresRecoveryReleaseRecord, wait time.Duration) postgresRecoveryCILiveResult {
	var auth postgresRecoveryCILiveAuth
	var problem *api.APIError
	if api.ValidProjectSlug(project) {
		auth, problem = source.authenticate(record)
	} else {
		problem = postgresRecoveryCICredentialProblem(http.StatusBadRequest, "recovery_ci_live_project_required",
			"Supply --project with the original promotion's project slug.")
	}
	read := func(ctx context.Context) postgresRecoveryCILiveDecision {
		if problem != nil {
			return recoveryCILiveError(time.Now(), problem.Problem.Code, problem.Problem.Detail)
		}
		return readPostgresRecoveryCIHandoff(ctx, project, auth, record)
	}
	if wait == 0 {
		return postgresRecoveryCILiveResult{postgresRecoveryCILiveDecision: read(context.Background())}
	}
	decision, polling := waitForPostgresRecoveryCIHandoff(wait, read)
	return postgresRecoveryCILiveResult{postgresRecoveryCILiveDecision: decision, Polling: polling}
}

func (r postgresRecoveryCILiveResult) printText() {
	r.postgresRecoveryCILiveDecision.printText()
	if r.Polling != nil {
		_, _ = fmt.Fprintf(osStdout, "Polling stopped after %d reads in %s (%s)\n",
			r.Polling.Reads, time.Duration(r.Polling.ElapsedMS)*time.Millisecond, r.Polling.StopReason)
	}
}

func waitForPostgresRecoveryCIHandoff(budget time.Duration, read func(context.Context) postgresRecoveryCILiveDecision) (postgresRecoveryCILiveDecision, *postgresRecoveryCIPolling) {
	started := time.Now()
	budgetDeadline := started.Add(budget)
	deadline, deadlineReason := budgetDeadline, "wait_budget_exhausted"
	polling := &postgresRecoveryCIPolling{BudgetSeconds: budget.Seconds()}
	var latest postgresRecoveryCILiveDecision
	var interval time.Duration
	for {
		polling.StopReason = deadlineReason
		if interval >= time.Until(deadline) {
			break
		}
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		if (interval > 0 && sleepContext(ctx, interval) != nil) || !time.Now().Before(deadline) {
			cancel()
			break
		}
		polling.Reads++
		decision := read(ctx)
		cancel()
		if !time.Now().Before(deadline) {
			break
		}
		latest = decision
		if latest.Outcome != "wait" {
			polling.StopReason = "decision_returned"
			break
		}
		if latest.pollUntil.IsZero() {
			polling.StopReason = "polling_unavailable"
			break
		}
		deadline, deadlineReason = budgetDeadline, "wait_budget_exhausted"
		if latest.pollUntil.Before(deadline) {
			deadline, deadlineReason = latest.pollUntil, "poll_window_closed"
		}
		interval = latest.pollInterval
	}

	now := time.Now()
	polling.ElapsedMS = now.Sub(started).Milliseconds()
	if latest.Outcome == "" {
		latest = recoveryCILiveError(now, polling.StopReason, "Run the recovery check again with enough time for the first live lookup.")
	}
	if latest.Next.Action == "poll" && latest.pollInterval >= latest.pollUntil.Sub(now) {
		latest.Next = postgresRecoveryCINext{Action: "wait"}
	}
	return latest, polling
}
