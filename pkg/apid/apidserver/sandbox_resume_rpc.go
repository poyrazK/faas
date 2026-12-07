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

// ResumeForCall verifies the session token and resumes its session for the
// call.
func (r sandboxResumerForGateways) ResumeForCall(ctx context.Context, token string) (receivers.SandboxCallState, error) {
	c, err := r.tokens.Verify(token, r.now())
	if err != nil {
		return receivers.SandboxCallState{}, receivers.ErrSandboxCallGone
	}
	// The fresh token expires no later than the one presented.
	st, err := r.resume(ctx, c.AccountID, c.SandboxID, c.ExpiresAt)
	if err != nil {
		return receivers.SandboxCallState{}, err
	}
	return receivers.SandboxCallState{State: st.State, Token: st.Token, TokenExpiresAt: st.TokenExpiresAt}, nil
}

// ResumeForPreview verifies a preview token and resumes its session for a
// private preview request. It answers the placement only: the preview
// token's holder gets no session token.
func (r sandboxResumerForGateways) ResumeForPreview(ctx context.Context, previewToken string) (receivers.SandboxResumePlacement, error) {
	c, err := r.tokens.VerifyPreview(previewToken, r.now())
	if err != nil {
		return receivers.SandboxResumePlacement{}, receivers.ErrSandboxCallGone
	}
	st, err := r.resume(ctx, c.AccountID, c.SandboxID, time.Time{})
	if err != nil {
		return receivers.SandboxResumePlacement{}, err
	}
	return receivers.SandboxResumePlacement{State: st.State, NodeID: st.NodeID, InstanceID: st.InstanceID}, nil
}

// ResumeForFileLink verifies a file link's token and answers where its
// session runs, resuming a paused one.
func (r sandboxResumerForGateways) ResumeForFileLink(ctx context.Context, fileToken string) (receivers.SandboxResumePlacement, error) {
	c, err := r.tokens.VerifyFile(fileToken, r.now())
	if err != nil {
		return receivers.SandboxResumePlacement{}, receivers.ErrSandboxCallGone
	}
	st, err := r.resume(ctx, c.AccountID, c.SandboxID, time.Time{})
	if err != nil {
		return receivers.SandboxResumePlacement{}, err
	}
	return receivers.SandboxResumePlacement{State: st.State, NodeID: st.NodeID, InstanceID: st.InstanceID}, nil
}

// resume resumes an account's session, answering a fresh token expiring by
// tokenNotAfter for a call (non-zero) and the placement alone otherwise (a
// preview or file link). A suspended or deleting account's session is not
// resumed.
func (r sandboxResumerForGateways) resume(ctx context.Context, accountID, sandboxID string, tokenNotAfter time.Time) (sandboxes.CallState, error) {
	acct, err := r.store.AccountByID(ctx, accountID)
	if errors.Is(err, state.ErrNotFound) {
		return sandboxes.CallState{}, receivers.ErrSandboxCallGone
	}
	if err != nil {
		return sandboxes.CallState{}, err
	}
	if acct.Status == state.AccountSuspended || acct.Status == state.AccountDeletedPending {
		return sandboxes.CallState{}, receivers.ErrSandboxCallGone
	}
	var st sandboxes.CallState
	if tokenNotAfter.IsZero() {
		st, err = r.h.ResumeForPlacement(ctx, acct, sandboxID)
	} else {
		st, err = r.h.ResumeForCall(ctx, acct, sandboxID, tokenNotAfter)
	}
	switch {
	case errors.Is(err, sandboxes.ErrCallGone):
		return sandboxes.CallState{}, receivers.ErrSandboxCallGone
	case errors.Is(err, sandboxes.ErrResumeOff):
		return sandboxes.CallState{}, receivers.ErrSandboxResumeOff
	case errors.Is(err, sandboxes.ErrResumePlan):
		return sandboxes.CallState{}, receivers.ErrSandboxResumePlan
	}
	return st, err
}
