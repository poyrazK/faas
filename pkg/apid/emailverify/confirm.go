// Package emailverify serves POST /v1/auth/verify-email/confirm, the way a
// CLI or agent spends the mailed verification link without a browser
// (ADR-20261109120000 amendment 1). The token proves the mailbox; the
// caller's own credential proves the account, which is what the signed-in
// browser proves on the link page.
package emailverify

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Confirmer spends a verification token for the calling account.
type Confirmer struct {
	// TokenAccount returns the account a token hash was issued to without
	// spending it. Nil when the store cannot look a token up: every token
	// is then refused, because consuming first would spend another
	// account's link.
	TokenAccount func(ctx context.Context, hash []byte) (string, error)
	// Consume spends the token and returns the account it verified.
	Consume func(ctx context.Context, hash []byte) (string, error)
	// LinkHosts are the hosts this server's mails link to. When the caller
	// says which host its link came from and it is not one of these, the
	// token belongs to another Gregale and is refused unspent. Empty means
	// the link host is not known here (no platform domain configured) and
	// is not checked.
	LinkHosts []string
	Audit     func(ctx context.Context, kind string, accountID *string, data map[string]any)
	Log       *slog.Logger
}

// ServeHTTP verifies actor's address with the token in the body. A token
// issued for another account is refused unspent, so the owner of a
// squatted address still cannot verify the squatter's account by passing
// the link on.
func (c Confirmer) ServeHTTP(w http.ResponseWriter, r *http.Request, actor state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var req api.EmailVerificationConfirmRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeBadRequest,
			"Invalid request body", "send {\"token\": \"...\"} with the token from the verification link"))
		return
	}
	if actor.EmailVerified() {
		httpkit.WriteJSON(w, http.StatusOK, api.EmailVerificationConfirmResponse{Status: "already_verified", Email: actor.Email})
		return
	}
	if req.LinkHost != "" && !c.ownLinkHost(req.LinkHost) {
		api.WriteProblem(w, api.ErrVerificationLinkOtherServer(req.LinkHost, c.LinkHosts[0]))
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(req.Token))
	if err != nil || len(raw) != api.EmailVerificationTokenBytes {
		api.WriteProblem(w, api.ErrVerificationLinkInvalid())
		return
	}
	hash := api.HashToken(raw)
	if !c.ownedBy(w, r, hash, actor.ID) {
		return
	}
	accountID, err := c.Consume(r.Context(), hash)
	if err != nil {
		c.log().Info("email_verification.invalid_token", "err", err)
		api.WriteProblem(w, api.ErrVerificationLinkInvalid())
		return
	}
	c.audit(r.Context(), "auth.email_verified", accountID, map[string]any{"method": "email_link_api"})
	httpkit.WriteJSON(w, http.StatusOK, api.EmailVerificationConfirmResponse{Status: "verified", Email: actor.Email})
}

// ownedBy refuses, without spending it, a token that was not issued to
// accountID. Only token refusals answer 403 or 410, the statuses the
// route's per-IP limiter counts; a store that cannot look tokens up (501)
// or fails (500) charges nothing.
func (c Confirmer) ownedBy(w http.ResponseWriter, r *http.Request, hash []byte, accountID string) bool {
	if c.TokenAccount == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, api.CodeNotImplemented,
			"Verification needs a browser here", "open the link in a browser signed in to the account instead"))
		return false
	}
	ownerID, err := c.TokenAccount(r.Context(), hash)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrVerificationLinkInvalid())
		return false
	}
	if err != nil {
		c.log().Error("email_verification.token_lookup", "err", err)
		api.WriteProblem(w, api.ErrInternal("could not check the verification link; try again"))
		return false
	}
	if ownerID != accountID {
		c.audit(r.Context(), "auth.email_verification_refused", accountID, map[string]any{"reason": "other_account"})
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"This link is for a different account", "sign in as the account the link was sent for, then run the command again"))
		return false
	}
	return true
}

// ownLinkHost reports whether a link from host was mailed by this server.
// Loopback names are one server: a local apid links to whichever one the
// request used.
func (c Confirmer) ownLinkHost(host string) bool {
	if len(c.LinkHosts) == 0 {
		return true
	}
	host = normalHost(host)
	for _, h := range c.LinkHosts {
		h = normalHost(h)
		if host == h || (isLoopback(host) && isLoopback(h)) {
			return true
		}
	}
	return false
}

// normalHost lowercases a host and drops a trailing dot and IPv6 brackets,
// so "[::1]" and "::1" compare equal.
func normalHost(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c Confirmer) audit(ctx context.Context, kind, accountID string, data map[string]any) {
	if c.Audit != nil {
		c.Audit(ctx, kind, &accountID, data)
	}
}

func (c Confirmer) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}
