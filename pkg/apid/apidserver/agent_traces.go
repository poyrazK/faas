package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agenttraces"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// configureAgentTraces wires the traces of agents that run outside Gregale
// (ADR-20261228150000).
func (s *server) configureAgentTraces() {
	h := &agenttraces.Handler{
		Enabled:       func(acct state.Account) bool { return s.platformFlagEnabled(platformflags.AgentExternalTraces, acct) },
		ScoresEnabled: func(acct state.Account) bool { return s.platformFlagEnabled(platformflags.AgentRunScores, acct) },
		ScoringEnabled: func(acct state.Account) bool {
			return s.platformFlagEnabled(platformflags.AgentAutoScoring, acct) && s.platformFlagEnabled(platformflags.AgentRunScores, acct)
		},
		Audit: func(ctx context.Context, action, accountID string, fields map[string]any) {
			s.audit.Emit(ctx, action, &accountID, fields)
		},
		Failed: func(ctx context.Context, operation string, err error) *api.Problem {
			s.log.ErrorContext(ctx, "agent traces", "operation", operation, "err", err)
			return api.ErrInternal("")
		}}
	if store, ok := s.agentStore(); ok {
		h.Store = store
	}
	s.agentTraces = h
}

func (s *server) agentTracesRoute(serve func(*agenttraces.Handler, http.ResponseWriter, *http.Request, state.Account)) func(http.ResponseWriter, *http.Request, state.Account) {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.agentTraces == nil {
			api.WriteProblem(w, api.ErrCapacity("the agent API is unavailable on this control-plane host"))
			return
		}
		serve(s.agentTraces, w, r, acct)
	}
}
