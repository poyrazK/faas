// Package outcomechecks runs the outcome checks of agent runs
// (ADR-20261225110748 §3). agentd inserts a finished run's checks and moves
// the run; apid, which alone holds managed Postgres credentials, claims the
// due ones, runs each as its database's agent query login and records only
// the verdict.
package outcomechecks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	poll = time.Second
	// tryTimeout bounds one try, which may wake a sleeping database; the
	// lease outlives it, so no other worker repeats a try that still runs.
	tryTimeout = 45 * time.Second
	lease      = time.Minute
	// busyRetry is the wait when another query of the database was running.
	busyRetry     = time.Second
	recordTimeout = 5 * time.Second
)

// Store is the outcome check state; *agentstore.Store implements it.
type Store interface {
	ClaimOutcomeChecks(ctx context.Context, token string, ttl time.Duration, limit, perAccount int) ([]agentstore.OutcomeCheckClaim, error)
	EndOutcomeCheckTry(ctx context.Context, c agentstore.OutcomeCheckClaim, v agentstore.OutcomeCheckVerdict) error
}

// Databases reads managed Postgres; *managedpostgres.Service implements it.
type Databases interface {
	FindByName(ctx context.Context, accountID, name string) (managedpostgres.Database, error)
	QueryReadOnlyArguments(ctx context.Context, database managedpostgres.Database, sql string, arguments []string, maxRows int) (managedpostgres.ReadOnlyQueryResult, error)
}

// Worker runs due checks, at most api.AgentOutcomeCheckWorkers at once.
type Worker struct {
	Store Store
	// Databases is nil on a host without managed Postgres; its checks then
	// wait for another apid until they are given up.
	Databases Databases
	// Bound reports whether the app holds a live binding to the database.
	Bound func(ctx context.Context, accountID, databaseID, appID string) (bool, error)
	// Audit records that a statement ran, never its text, values or rows.
	Audit   func(ctx context.Context, c agentstore.OutcomeCheckClaim, databaseID string, result managedpostgres.ReadOnlyQueryResult, err error)
	Metrics *Metrics
	Log     *slog.Logger
}

// Run runs due checks until ctx ends, and then waits for the ones running.
func (w *Worker) Run(ctx context.Context) {
	if w.Databases == nil {
		return
	}
	var running sync.WaitGroup
	defer running.Wait()
	slots := make(chan struct{}, api.AgentOutcomeCheckWorkers)
	freed := make(chan struct{}, 1)
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		if free := cap(slots) - len(slots); free > 0 {
			claims, err := w.claim(ctx, free)
			if err != nil && ctx.Err() == nil {
				w.Log.Warn("outcome checks: claim", "err", err)
			}
			for _, c := range claims {
				slots <- struct{}{}
				running.Add(1)
				go func() {
					defer running.Done()
					w.run(ctx, c)
					<-slots
					// The account or database it held may have the next one waiting.
					select {
					case freed <- struct{}{}:
					default:
					}
				}()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-freed:
		case <-ticker.C:
		}
	}
}

// RunOnce runs the checks that are due now and waits for them.
func (w *Worker) RunOnce(ctx context.Context) (int, error) {
	claims, err := w.claim(ctx, api.AgentOutcomeCheckWorkers)
	var running sync.WaitGroup
	for _, c := range claims {
		running.Add(1)
		go func() {
			defer running.Done()
			w.run(ctx, c)
		}()
	}
	running.Wait()
	return len(claims), err
}

func (w *Worker) claim(ctx context.Context, limit int) ([]agentstore.OutcomeCheckClaim, error) {
	return w.Store.ClaimOutcomeChecks(ctx, uuid.NewString(), lease, limit, api.AgentOutcomeCheckWorkersPerAccount)
}

func (w *Worker) run(ctx context.Context, c agentstore.OutcomeCheckClaim) {
	started := time.Now()
	tryCtx, cancel := context.WithTimeout(ctx, tryTimeout)
	verdict, result := w.try(tryCtx, c)
	cancel()
	recordCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer stop()
	if ctx.Err() != nil && verdict.State == api.AgentOutcomeCheckPending {
		verdict.Retry = 0 // this apid stops; let another one try at once
	}
	if err := w.Store.EndOutcomeCheckTry(recordCtx, c, verdict); err != nil {
		// Its lease ends, and the check is tried again.
		w.Log.Warn("outcome checks: record", "check_id", c.ID, "run_id", c.RunID, "err", err)
		return
	}
	w.Metrics.tried(result, time.Since(started))
}

// Results of a try, as agent_outcome_check_tries_total counts them.
const (
	resultPassed      = "passed"
	resultNotMet      = "not_met"
	resultRefused     = "refused"
	resultBusy        = "busy"
	resultUnavailable = "unavailable"
)

// try runs the check once. Whatever keeps it from running is tried again
// until the store gives the check up.
func (w *Worker) try(ctx context.Context, c agentstore.OutcomeCheckClaim) (agentstore.OutcomeCheckVerdict, string) {
	retry := outcomecheck.Backoff(c.Open)
	unavailable := func(message string) (agentstore.OutcomeCheckVerdict, string) {
		return agentstore.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPending, Code: api.AgentOutcomeCodeDatabaseUnavailable, Message: message, Retry: retry}, resultUnavailable
	}
	failed := func(code, message, result string) (agentstore.OutcomeCheckVerdict, string) {
		return agentstore.OutcomeCheckVerdict{State: api.AgentOutcomeCheckFailed, Code: code, Message: message}, result
	}
	notMet := func(message string) (agentstore.OutcomeCheckVerdict, string) {
		if c.LastTry {
			return failed(api.AgentOutcomeCodeNotMet, message, resultNotMet)
		}
		return agentstore.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPending, Code: api.AgentOutcomeCodeNotMet, Message: message, Retry: retry}, resultNotMet
	}
	check := c.Check.SQL
	if check == nil {
		return unavailable("this version of Gregale cannot run this kind of check")
	}
	notFound := fmt.Sprintf("no managed Postgres database named %q is bound to the agent's app", check.Database)
	database, err := w.Databases.FindByName(ctx, c.AccountID, check.Database)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return failed(api.AgentOutcomeCodeDatabaseNotFound, notFound, resultRefused)
	}
	if err != nil {
		return unavailable("the database could not be looked up")
	}
	// A check reads only a database bound to its agent's app, so whoever may
	// change this app cannot reach another app's data through one.
	bound, err := w.Bound(ctx, c.AccountID, database.ID, c.AppID)
	if err != nil {
		return unavailable("the database's bindings could not be read")
	}
	if !bound {
		return failed(api.AgentOutcomeCodeDatabaseNotFound, notFound, resultRefused)
	}
	result, err := w.Databases.QueryReadOnlyArguments(ctx, database, check.Query, c.Params, rowsToRead(check.Expect))
	if errors.Is(err, managedpostgres.ErrQueryBusy) {
		verdict, _ := unavailable("another query of the database was running")
		verdict.Retry = busyRetry
		return verdict, resultBusy
	}
	w.Audit(ctx, c, database.ID, result, err)
	var refused *managedpostgres.QueryError
	switch {
	case errors.As(err, &refused):
		switch sqlstateKind(refused.SQLState) {
		case sqlstateSlow:
			return notMet(fmt.Sprintf("the query did not finish within %s", managedpostgres.QueryStatementTimeout))
		case sqlstateServer:
			return unavailable(fmt.Sprintf("the database could not run the query (SQLSTATE %s)", refused.SQLState))
		}
		return failed(api.AgentOutcomeCodeQueryRefused, fmt.Sprintf("PostgreSQL refused the query (SQLSTATE %s)", refused.SQLState), resultRefused)
	case errors.Is(err, managedpostgres.ErrNotReady):
		return unavailable("the database is not ready")
	case errors.Is(err, managedpostgres.ErrUnsupported):
		return unavailable("the database does not support read-only queries")
	case err != nil:
		return unavailable("the query could not run")
	}
	if failures := evaluate(*check, result); len(failures) > 0 {
		return notMet(strings.Join(failures, "; "))
	}
	return agentstore.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPassed}, resultPassed
}

// rowsToRead is one row more than the check expects, enough to see that there
// are too many.
func rowsToRead(expect api.AgentOutcomeSQLExpect) int {
	if expect.Rows == nil {
		return 1
	}
	return min(*expect.Rows+1, managedpostgres.QueryMaxRows)
}

func evaluate(check api.AgentOutcomeSQLCheck, result managedpostgres.ReadOnlyQueryResult) []string {
	rows, counted := 1, check.Expect.Rows != nil
	if counted {
		rows = *check.Expect.Rows
	}
	switch {
	case result.Truncated && result.RowCount < rows:
		return []string{"the query returned more data than a check reads; select fewer columns"}
	case counted && (result.Truncated || result.RowCount > rows):
		return []string{fmt.Sprintf("query returned more than %d rows", rows)}
	}
	var first *string
	hasFirst := len(result.Rows) > 0 && len(result.Rows[0]) > 0
	if hasFirst {
		first = result.Rows[0][0]
	}
	return outcomecheck.Evaluate(check, result.RowCount, hasFirst, first)
}

type sqlstate int

const (
	sqlstateRefused sqlstate = iota // the statement cannot succeed
	sqlstateSlow                    // it was not answered in time
	sqlstateServer                  // the server could not run it now
)

// sqlstateKind sorts PostgreSQL's error codes. A statement that ran out of
// time or waited for a lock does not hold yet. Connection, rollback, resource,
// operator and system errors say nothing about the statement.
func sqlstateKind(code string) sqlstate {
	if code == "57014" || code == "55P03" {
		return sqlstateSlow
	}
	if len(code) == 5 {
		switch code[:2] {
		case "08", "40", "53", "57", "58", "XX":
			return sqlstateServer
		}
	}
	return sqlstateRefused
}
