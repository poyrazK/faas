package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SandboxKeyGuardStore is the sandbox store part the key guard uses.
type SandboxKeyGuardStore = sandboxKeyGuardStore

// SetSandboxKeyGuardForTest gives the server the sandbox key guard's store.
func (s *server) SetSandboxKeyGuardForTest(st SandboxKeyGuardStore) { s.sandboxKeys = st }

// GuardSandboxKeysForTest runs one sandbox key guard pass.
func (s *server) GuardSandboxKeysForTest(ctx context.Context) { s.guardSandboxKeys(ctx) }

// SandboxBudgetExhaustedForTest is the budget refusal a sandbox create by
// key on acct would get, or nil.
func (s *server) SandboxBudgetExhaustedForTest(ctx context.Context, acct state.Account, key *state.APIKey) *api.Problem {
	return s.sandboxBudgetExhausted(authmw.WithPrincipal(ctx, acct, key, nil), acct)
}

// SandboxOutcomeKeyRevoked and SandboxOutcomeBudgetExceeded are the close
// outcomes of a dead or over-budget key's sessions.
const (
	SandboxOutcomeKeyRevoked     = agentstore.SandboxOutcomeKeyRevoked
	SandboxOutcomeBudgetExceeded = agentstore.SandboxOutcomeBudgetExceeded
)

// CloseAccountSandboxesForTest is the operator route's handler.
func (s *server) CloseAccountSandboxesForTest(w http.ResponseWriter, r *http.Request, operator state.Account) {
	s.closeAccountSandboxes(w, r, operator)
}

// SandboxOutcomeOperatorClosed is the close outcome of an operator close.
const SandboxOutcomeOperatorClosed = agentstore.SandboxOutcomeOperatorClosed
