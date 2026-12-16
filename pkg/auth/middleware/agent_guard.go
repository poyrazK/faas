package middleware

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// AgentWriteGuard limits an agent connection's writes (ADR-20261213183141).
type AgentWriteGuard interface {
	// AdmitAgentWrite refuses a write of a paused connection, or one past
	// its write rate, with a 429; nil lets it through.
	AdmitAgentWrite(ctx context.Context, acct state.Account, key state.APIKey) *api.Problem
	// RecordAgentWrite tells the guard how a write ended, for the failure
	// breaker.
	RecordAgentWrite(ctx context.Context, acct state.Account, key state.APIKey, method, path string, status int)
}

// refuseAgentWrite answers an agent connection's write the guard refuses.
func (m *Middleware) refuseAgentWrite(w http.ResponseWriter, r *http.Request, acct state.Account, key state.APIKey) bool {
	if m.AgentGuard == nil || !ProjectLimitable(key) || !agentWrite(r.Method) {
		return false
	}
	prob := m.AgentGuard.AdmitAgentWrite(r.Context(), acct, key)
	if prob == nil {
		return false
	}
	api.WriteProblem(w, prob)
	return true
}

// recordAgentWrite reports a finished agent write to the guard. The store
// write a trip makes outlives the request, as the activity row does.
func (m *Middleware) recordAgentWrite(r *http.Request, acct state.Account, key state.APIKey, status int) {
	if m.AgentGuard == nil || status == 0 || !agentWrite(r.Method) {
		return
	}
	//nolint:contextcheck // detached on purpose: a canceled client still counts
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	m.AgentGuard.RecordAgentWrite(ctx, acct, key, r.Method, agentActivityPath(r), status)
}
