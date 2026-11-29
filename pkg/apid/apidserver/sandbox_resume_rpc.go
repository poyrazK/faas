package apidserver

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/receivers"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
)

// sandboxResumerForGateways answers gateways' implicit resumes
// (ADR-20261122132055 §1) with the sandbox handler: the token proves the
// caller holds the session's own credential, which apid signed.
type sandboxResumerForGateways struct {
	h      *sandboxes.Handler
	store  state.Store
	tokens *sandboxtoken.Verifier
	now    func() time.Time
}

var _ receivers.SandboxResumer = sandboxResumerForGateways{}

// sandboxResumerForGateways returns nil (the RPC answers Unavailable) on an
// apid without sandbox sessions or a token key.
func (s *server) sandboxResumerForGateways() receivers.SandboxResumer {
	if s.sandboxAPI == nil || s.sandboxAPI.Store == nil || s.sandboxAPI.Tokens == nil || s.store == nil {
		return nil
	}
	return sandboxResumerForGateways{h: s.sandboxAPI, store: s.store,
		tokens: sandboxtoken.NewVerifier(s.sandboxAPI.Tokens.PublicKey()), now: time.Now}
}

// ResumeForCall verifies the token and resumes its session for the call. A
// suspended or deleting account's session is not resumed.
func (r sandboxResumerForGateways) ResumeForCall(ctx context.Context, token string) (receivers.SandboxCallState, error) {
	c, err := r.tokens.Verify(token, r.now())
	if err != nil {
		return receivers.SandboxCallState{}, receivers.ErrSandboxCallGone
	}
	acct, err := r.store.AccountByID(ctx, c.AccountID)
	if errors.Is(err, state.ErrNotFound) {
		return receivers.SandboxCallState{}, receivers.ErrSandboxCallGone
	}
	if err != nil {
		return receivers.SandboxCallState{}, err
	}
	if acct.Status == state.AccountSuspended || acct.Status == state.AccountDeletedPending {
		return receivers.SandboxCallState{}, receivers.ErrSandboxCallGone
	}
	st, err := r.h.ResumeForCall(ctx, acct, c.SandboxID)
	switch {
	case errors.Is(err, sandboxes.ErrCallGone):
		return receivers.SandboxCallState{}, receivers.ErrSandboxCallGone
	case errors.Is(err, sandboxes.ErrResumeOff):
		return receivers.SandboxCallState{}, receivers.ErrSandboxResumeOff
	case errors.Is(err, sandboxes.ErrResumePlan):
		return receivers.SandboxCallState{}, receivers.ErrSandboxResumePlan
	case err != nil:
		return receivers.SandboxCallState{}, err
	}
	return receivers.SandboxCallState{State: st.State, Token: st.Token, TokenExpiresAt: st.TokenExpiresAt}, nil
}
