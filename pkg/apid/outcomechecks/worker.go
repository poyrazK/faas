// Package outcomechecks runs the outcome checks of agent runs
// (ADR-20261225110748 §3). agentd inserts a finished run's checks and moves
// the run; apid, which alone holds managed Postgres credentials, claims the
// due ones, runs each and records only the verdict.
package outcomechecks

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	poll = time.Second
	// tryTimeout bounds one try, which may wake a sleeping database or app;
	// the lease outlives it, so no other worker repeats a try that still runs.
	tryTimeout    = 45 * time.Second
	lease         = time.Minute
	recordTimeout = 5 * time.Second
)

// Store is the outcome check state; *agentstore.Store implements it.
type Store interface {
	ClaimOutcomeChecks(ctx context.Context, token string, ttl time.Duration, kinds []string, limit, perAccount int) ([]agentstore.OutcomeCheckClaim, error)
	EndOutcomeCheckTry(ctx context.Context, c agentstore.OutcomeCheckClaim, v agentstore.OutcomeCheckVerdict) error
}

// Worker runs due checks, at most api.AgentOutcomeCheckWorkers at once. The
// checks of a kind that it was not given wait for another apid until they are
// given up.
type Worker struct {
	Store   Store
	SQL     *SQL
	Object  *Objects
	HTTP    *HTTP
	Metrics *Metrics
	Log     *slog.Logger
}

// kinds are the checks this apid can run.
func (w *Worker) kinds() []string {
	var out []string
	if w.SQL != nil {
		out = append(out, api.AgentOutcomeCheckSQL)
	}
	if w.Object != nil {
		out = append(out, api.AgentOutcomeCheckObject)
	}
	if w.HTTP != nil {
		out = append(out, api.AgentOutcomeCheckHTTP)
	}
	return out
}

// Run runs due checks until ctx ends, and then waits for the ones running.
func (w *Worker) Run(ctx context.Context) {
	if len(w.kinds()) == 0 {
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
	return w.Store.ClaimOutcomeChecks(ctx, uuid.NewString(), lease, w.kinds(), limit, api.AgentOutcomeCheckWorkersPerAccount)
}

func (w *Worker) run(ctx context.Context, c agentstore.OutcomeCheckClaim) {
	started := time.Now()
	tryCtx, cancel := context.WithTimeout(ctx, tryTimeout)
	verdict, result := w.try(tryCtx, attempt{c: c, retry: outcomecheck.Backoff(c.Open)})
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
	w.Metrics.tried(c.Check.Kind(), result, time.Since(started))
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
func (w *Worker) try(ctx context.Context, a attempt) (agentstore.OutcomeCheckVerdict, string) {
	switch check := a.c.Check; {
	case check.SQL != nil && w.SQL != nil:
		return w.SQL.try(ctx, a, *check.SQL)
	case check.Object != nil && w.Object != nil:
		return w.Object.try(ctx, a, *check.Object)
	case check.HTTP != nil && w.HTTP != nil:
		return w.HTTP.try(ctx, a, *check.HTTP)
	}
	return a.unavailable("this version of Gregale cannot run this kind of check")
}

// attempt is one try of a claimed check. Its methods are the ways it can end.
type attempt struct {
	c     agentstore.OutcomeCheckClaim
	retry time.Duration
}

// unavailable: Gregale could not run the check, so it says nothing about the
// agent's work.
func (a attempt) unavailable(message string) (agentstore.OutcomeCheckVerdict, string) {
	return agentstore.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPending, Code: api.AgentOutcomeCodeUnavailable, Message: message, Retry: a.retry}, resultUnavailable
}

// refused: the check can never run as it is declared.
func (a attempt) refused(code, message string) (agentstore.OutcomeCheckVerdict, string) {
	return agentstore.OutcomeCheckVerdict{State: api.AgentOutcomeCheckFailed, Code: code, Message: message}, resultRefused
}

// notMet: the check ran and does not hold yet, or for good once its time is up.
func (a attempt) notMet(message string) (agentstore.OutcomeCheckVerdict, string) {
	return a.unmet(api.AgentOutcomeCodeNotMet, message)
}

// unmet is notMet with a code that says why.
func (a attempt) unmet(code, message string) (agentstore.OutcomeCheckVerdict, string) {
	v := agentstore.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPending, Code: code, Message: message, Retry: a.retry}
	if a.c.LastTry {
		v.State, v.Retry = api.AgentOutcomeCheckFailed, 0
	}
	return v, resultNotMet
}

// judged ends a try that read what it had to; failures says what does not
// hold.
func (a attempt) judged(failures []string) (agentstore.OutcomeCheckVerdict, string) {
	if len(failures) > 0 {
		return a.notMet(strings.Join(failures, "; "))
	}
	return agentstore.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPassed}, resultPassed
}
