package apidserver

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// confirmEmailVerification is POST /v1/auth/verify-email/confirm, the way a
// CLI or agent spends the mailed link without a browser. The token proves
// the mailbox; the caller's own credential proves the account, which is
// what the signed-in browser proves on the link page (ADR 20261109120000).
// A token issued for another account is refused unspent, so the owner of a
// squatted address still cannot verify the squatter's account by passing
// the link on.
func (s *server) confirmEmailVerification(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var req api.EmailVerificationConfirmRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeBadRequest,
			"Invalid request body", "send {\"token\": \"...\"} with the token from the verification link"))
		return
	}
	actor := actorAccount(r, acct)
	if actor.EmailVerified() {
		writeJSON(w, http.StatusOK, api.EmailVerificationConfirmResponse{Status: "already_verified", Email: actor.Email})
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(req.Token))
	if err != nil || len(raw) != api.EmailVerificationTokenBytes {
		api.WriteProblem(w, api.ErrVerificationLinkInvalid())
		return
	}
	hash := api.HashToken(raw)
	if !s.verificationTokenOwnedBy(w, r, hash, actor.ID) {
		return
	}
	accountID, err := s.store.ConsumeEmailVerificationToken(r.Context(), hash)
	if err != nil {
		s.log.Info("email_verification.invalid_token", "err", err)
		api.WriteProblem(w, api.ErrVerificationLinkInvalid())
		return
	}
	s.audit.Emit(r.Context(), "auth.email_verified", &accountID, map[string]any{"method": "email_link_api"})
	writeJSON(w, http.StatusOK, api.EmailVerificationConfirmResponse{Status: "verified", Email: actor.Email})
}

// verificationTokenOwnedBy refuses, without spending it, a token that was
// not issued to accountID. Without a store that can look a token up it
// refuses every token: consuming first would spend another account's link.
func (s *server) verificationTokenOwnedBy(w http.ResponseWriter, r *http.Request, hash []byte, accountID string) bool {
	peek, ok := s.store.(state.EmailVerificationPeekStore)
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Verification needs a browser here", "open the link in a browser signed in to the account instead"))
		return false
	}
	ownerID, err := peek.EmailVerificationTokenAccount(r.Context(), hash)
	if err != nil {
		api.WriteProblem(w, api.ErrVerificationLinkInvalid())
		return false
	}
	if ownerID != accountID {
		s.audit.Emit(r.Context(), "auth.email_verification_refused", &accountID, map[string]any{"reason": "other_account"})
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"This link is for a different account", "sign in as the account the link was sent for, then run the command again"))
		return false
	}
	return true
}
