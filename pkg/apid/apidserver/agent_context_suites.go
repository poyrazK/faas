package apidserver

import (
	"context"

	agentcontextsapi "github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
)

// runAgentContextSuites works context suite trials in sandbox sessions
// (ADR-20261218233807 §7.3, amendment 8) when this host can start sessions
// from checkpoints. Every replica runs it; trial leases keep them apart.
func (s *server) runAgentContextSuites(ctx context.Context) {
	if s.agentContexts == nil || s.sandboxAPI == nil || !s.sandboxAPI.SuiteWorkerReady() {
		return
	}
	st, ok := s.agentContexts.Store.(agentcontextsapi.SuiteWorkStore)
	if !ok {
		return
	}
	w := &agentcontextsapi.SuiteWorker{Store: st, Log: s.log, Sessions: suiteSessions(s.sandboxAPI)}
	w.Run(ctx)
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
