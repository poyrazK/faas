package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentguard"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// wireAgentGuard gives the auth middleware the agent write guard
// (ADR-20261213183141 §3–§4).
func (s *server) wireAgentGuard() {
	store, ok := s.store.(state.AgentGuardrailStore)
	if !ok {
		return
	}
	s.agentGuard = &agentguard.Guard{Store: store, Log: s.log}
	s.authMw.AgentGuard = agentWriteGuard{guard: s.agentGuard}
}

// agentWriteGuard adapts the guard to the middleware's interface.
type agentWriteGuard struct{ guard *agentguard.Guard }

func (g agentWriteGuard) AdmitAgentWrite(ctx context.Context, acct state.Account, key state.APIKey) *api.Problem {
	return g.guard.AdmitWrite(ctx, acct, key)
}

func (g agentWriteGuard) RecordAgentWrite(ctx context.Context, acct state.Account, key state.APIKey, method, path string, status int) {
	g.guard.RecordWrite(ctx, agentguard.WriteOutcome{
		Account: acct, Key: key, AgentName: key.Label, Method: method, Path: path, Status: status,
	})
}

// sandboxCreatorCaps returns the open-session caps of the calling agent
// connection (ADR-20261213183141 §1–§2).
func (s *server) sandboxCreatorCaps(ctx context.Context, acct state.Account) (agentstore.CreatorCaps, *api.Problem) {
	if s.agentGuard == nil {
		return agentstore.CreatorCaps{}, nil
	}
	_, key, ok := authmw.AccountFromCtx(ctx)
	if !ok || key == nil {
		return agentstore.CreatorCaps{}, nil
	}
	caps, err := s.agentGuard.SandboxCaps(ctx, acct, *key)
	if err != nil {
		s.log.Warn("agent_guard.sandbox_caps", "key_id", key.ID, "err", err)
		return agentstore.CreatorCaps{}, api.ErrCapacity("could not load the agent's sandbox limits; retry shortly").WithHeader("Retry-After", "1")
	}
	return caps, nil
}
