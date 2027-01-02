package apidserver

import (
	"context"
	"errors"
	"fmt"

	agentcontextsapi "github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	agentcontextstore "github.com/onebox-faas/faas/pkg/state/agentcontexts"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// runAgentContextSuites works context suite trials (ADR-20261218233807
// §7.3, amendment 8): in sandbox sessions when this host can start them
// from checkpoints, as agent runs when it has the agent API. Every replica
// runs it; trial leases keep them apart.
func (s *server) runAgentContextSuites(ctx context.Context) {
	sessions := s.sandboxAPI != nil && s.sandboxAPI.SuiteWorkerReady()
	runs := s.agentAPI != nil && s.agentAPI.Store != nil
	if s.agentContexts == nil || !sessions && !runs {
		return
	}
	st, ok := s.agentContexts.Store.(agentcontextsapi.SuiteWorkStore)
	if !ok {
		return
	}
	w := &agentcontextsapi.SuiteWorker{Store: st, Log: s.log}
	if sessions {
		w.Sessions = suiteSessions(s.sandboxAPI)
	}
	if runs {
		w.Runs = s.suiteAgentRuns(s.agentAPI)
	}
	// Only where suites run: saved tests start them (amendment 18).
	if tests, ok := s.agentContexts.Store.(agentcontextsapi.TestStore); ok {
		go agentcontextsapi.RunTests(ctx, tests, s.agentContextsAllowed, s.log)
	}
	w.Run(ctx)
}

// suiteAgentCases finds the hosted agent a suite runs, for the store.
func suiteAgentCases(h *agents.Handler) func(ctx context.Context, accountID, agent string) (agentcontextstore.SuiteAgent, error) {
	return func(ctx context.Context, accountID, agent string) (agentcontextstore.SuiteAgent, error) {
		version, cases, err := h.SuiteAgentCases(ctx, accountID, agent)
		if errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, agentstore.ErrNotReleased) {
			err = fmt.Errorf("%w: %w", agentcontextstore.ErrSuiteAgent, err)
		}
		return agentcontextstore.SuiteAgent{Version: version, Cases: cases}, err
	}
}

func (s *server) suiteAgentRuns(h *agents.Handler) agentcontextsapi.SuiteAgentRuns {
	return agentcontextsapi.SuiteAgentRuns{
		Retry: agents.ErrSuiteRunRetry,
		Start: func(ctx context.Context, t agentcontextstore.SuiteTrialWork, contextRef string) (string, error) {
			acct, err := s.store.AccountByID(ctx, t.AccountID)
			if err != nil {
				return "", fmt.Errorf("%w: load account: %w", agents.ErrSuiteRunRetry, err)
			}
			trial := agentstore.SuiteTrial{Agent: t.Agent, Version: t.AgentVersion, Key: t.RunKey}
			if t.Case != nil {
				trial.Case, trial.Package, trial.PackageVersion = *t.Case, t.Package, t.Version
			} else {
				trial.Prompt = &t.Task.Prompt
			}
			return h.StartSuiteRun(ctx, acct, trial, contextRef)
		},
		Result: h.SuiteRunResult,
		Cancel: h.CancelSuiteRun,
	}
}

func suiteSessions(h *sandboxes.Handler) agentcontextsapi.SuiteSessions {
	return agentcontextsapi.SuiteSessions{
		Retry:   sandboxes.ErrSuiteSessionRetry,
		Start:   h.StartSuiteSession,
		State:   h.SuiteSessionState,
		Hydrate: h.HydrateSuiteSession,
		Exec:    h.StartSuiteCommand,
		Command: func(ctx context.Context, accountID, sandboxID, handle string) (agentcontextsapi.SuiteCommand, error) {
			c, err := h.SuiteCommandState(ctx, accountID, sandboxID, handle)
			return agentcontextsapi.SuiteCommand{Running: c.Running, ExitCode: c.ExitCode}, err
		},
		Close: h.CloseSuiteSession,
	}
}
