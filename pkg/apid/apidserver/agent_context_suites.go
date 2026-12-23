package apidserver

import (
	"context"
	"fmt"

	agentcontextsapi "github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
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
	w.Run(ctx)
}

func (s *server) suiteAgentRuns(h *agents.Handler) agentcontextsapi.SuiteAgentRuns {
	return agentcontextsapi.SuiteAgentRuns{
		Retry: agents.ErrSuiteRunRetry,
		Start: func(ctx context.Context, accountID, agent, prompt, contextRef, dedupeKey string) (string, error) {
			acct, err := s.store.AccountByID(ctx, accountID)
			if err != nil {
				return "", fmt.Errorf("%w: load account: %w", agents.ErrSuiteRunRetry, err)
			}
			return h.StartSuiteRun(ctx, acct, agent, prompt, contextRef, dedupeKey)
		},
		State:  h.SuiteRunState,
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
