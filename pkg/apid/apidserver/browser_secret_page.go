package apidserver

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

// renderSecretEntryPage shows the one-time secret form (ADR-20261026174727).
// Only the signed-in member who requested it sees it, while they may still
// manage the app's secrets.
func (h *cliAuthHandlers) renderSecretEntryPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	ticket, err := h.srv.openSecretEntryTicket(r.URL.Query().Get("secret"))
	acct, authenticated := AccountFrom(r.Context())
	if err != nil || !authenticated || ticket.actorID() != acct.ID {
		h.renderSecretEntry(w, r, map[string]any{"Error": "This request is unavailable for the signed-in account or has expired."})
		return
	}
	if _, _, _, ok := h.srv.secretEntryApp(r, acct, ticket); !ok {
		message := "The app changed. Ask the agent for a new request."
		if ticket.FirstGitPreview != nil {
			message = "Preview secret entry is unavailable. Check the current preview review for its next step."
			if ticket.FirstGitPreview.Production {
				message = "Production secret entry is unavailable. Reopen the production staging review."
			}
		}
		h.renderSecretEntry(w, r, map[string]any{"Error": message})
		return
	}
	hash, _ := hex.DecodeString(ticket.ExchangeHash)
	if _, claimed, err := h.srv.store.PeekCliAuthCode(r.Context(), hash); err != nil || claimed != "" {
		h.renderSecretEntry(w, r, map[string]any{"Error": "This request was already used or has expired."})
		return
	}
	csrf, err := middleware.IssueForAuthenticated(h.srv.sessions, secretEntryPurpose, acct.ID+":"+ticket.ExchangeHash)
	if err != nil {
		renderProblem(w, h.log, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: middleware.CookieNameAuthenticated, Value: csrf, Path: "/", HttpOnly: true, Secure: h.domain != "", SameSite: http.SameSiteLaxMode, MaxAge: int(secretEntryTTL.Seconds())})
	h.renderSecretEntry(w, r, map[string]any{"Ticket": r.URL.Query().Get("secret"), "CSRFToken": csrf, "Account": acct.Email, "AccountID": acct.ID, "App": ticket.App, "AppID": ticket.AppID, "Key": ticket.Key, "Scope": ticket.Scope, "Integration": ticket.IntegrationID, "Reason": ticket.Reason, "ExpiresAt": ticket.ExpiresAt, "RequestedBy": h.secretEntryRequester(r, ticket)})
}

// secretEntryRequester describes the credential that asked for the entry:
// any secrets:write key can mint a request with its own reason, so the owner
// is shown which key it was, when it was created and last used (bug hunt
// 2026-10-28 H54).
func (h *cliAuthHandlers) secretEntryRequester(r *http.Request, ticket secretEntryTicket) string {
	if ticket.KeyID == "" {
		return "A signed-in browser session"
	}
	key, err := h.srv.store.GetAPIKey(r.Context(), ticket.KeyAccountID, ticket.KeyID)
	if err != nil {
		return "An API key that no longer exists"
	}
	label := key.Label
	if label == "" {
		label = "unnamed key"
	}
	lastUsed := "never"
	if key.LastUsedAt != nil {
		lastUsed = key.LastUsedAt.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("API key %q (%s), created %s, last used %s", label, key.ID, key.CreatedAt.UTC().Format(time.RFC3339), lastUsed)
}

// postSecretEntryPage stores the value, then consumes the request. A value the
// store refuses leaves the request open, so the owner can correct it.
func (h *cliAuthHandlers) postSecretEntryPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	ticket, err := h.srv.openSecretEntryTicket(r.PostForm.Get("secret"))
	acct, authenticated := AccountFrom(r.Context())
	if err != nil || !authenticated || ticket.actorID() != acct.ID || middleware.VerifyAuthenticated(h.srv.sessions, r, secretEntryPurpose, acct.ID+":"+ticket.ExchangeHash) != nil {
		w.WriteHeader(http.StatusForbidden)
		h.renderSecretEntry(w, r, map[string]any{"Error": "The form is invalid or expired. Reload the request link."})
		return
	}
	app, owner, granted, ok := h.srv.secretEntryApp(r, acct, ticket)
	hash, _ := hex.DecodeString(ticket.ExchangeHash)
	if _, claimed, err := h.srv.store.PeekCliAuthCode(r.Context(), hash); !ok || err != nil || claimed != "" {
		w.WriteHeader(http.StatusConflict)
		h.renderSecretEntry(w, r, map[string]any{"Error": "This request was already used, has expired, or its app changed."})
		return
	}
	value := r.PostForm.Get("value")
	if value == "" {
		w.WriteHeader(http.StatusBadRequest)
		h.renderSecretEntry(w, r, map[string]any{"Error": "Enter a value. Reload the request link to try again."})
		return
	}
	if prob := h.srv.saveSecretEntry(granted, owner, app, ticket, value); prob != nil {
		status := prob.Status
		if status < http.StatusBadRequest {
			status = http.StatusBadRequest
		}
		w.WriteHeader(status)
		h.renderSecretEntry(w, r, map[string]any{"Error": "Gregale could not save the secret: " + prob.Detail + " Reload the request link to try again."})
		return
	}
	// Two concurrent submissions both store a value; one consumes the request.
	if err := h.srv.store.ClaimCliAuthCode(r.Context(), hash, acct.ID); err != nil {
		h.log.Warn("secret entry: request not consumed after save", "app_id", app.ID, "err", err)
	}
	h.srv.audit.Emit(r.Context(), "secret.entry_completed", &acct.ID, map[string]any{"app_id": app.ID, "name": ticket.Key, "scope": ticket.Scope, "integration_id": ticket.IntegrationID})
	h.renderSecretEntry(w, r, map[string]any{"Saved": true, "Integration": ticket.IntegrationID, "App": ticket.App, "Key": ticket.Key, "Scope": ticket.Scope})
}

// saveSecretEntry stores the value where the ticket says.
func (s *server) saveSecretEntry(r *http.Request, owner state.Account, app state.App, ticket secretEntryTicket, value string) *api.Problem {
	if ticket.IntegrationID == "" {
		_, problem := s.setAppSecret(r, owner, app, ticket.Scope, ticket.Key, api.PutAppSecretRequest{Value: value})
		return problem
	}
	value = strings.TrimSpace(value) // a pasted key often ends with a line break
	if !outbound.ValidManagedAuthorization(value) {
		return api.ErrValidation("this is not a key.")
	}
	unavailable := api.NewProblem(http.StatusServiceUnavailable, "outbound_credential_unavailable", http.StatusText(http.StatusServiceUnavailable), "the key could not be saved.")
	store, ok := s.store.(state.OutboundBindingStore)
	if !ok {
		return unavailable
	}
	sealed, err := sealManagedAuthorization(value)
	if err == nil {
		err = store.SetOutboundCredential(r.Context(), owner.ID, ticket.IntegrationID, sealed)
	}
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "the AI integration is gone.")
	}
	if err != nil {
		s.log.ErrorContext(r.Context(), "secret entry: integration key not saved", "integration_id", ticket.IntegrationID, "err", err)
		return unavailable
	}
	return nil
}

func (h *cliAuthHandlers) renderSecretEntry(w http.ResponseWriter, r *http.Request, data map[string]any) {
	page := dashboard.Page{Title: "Set a secret", Body: "mcp_secret", Data: data}
	if err := dashboard.Render(w, h.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, h.log, err)
	}
}
