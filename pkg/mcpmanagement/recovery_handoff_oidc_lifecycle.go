package mcpmanagement

import (
	"net/http"
	"strings"
	"time"
)

const recoveryOIDCBindingRetention = 15 * time.Minute

// Keep inactive bindings briefly so the owner can diagnose a failed exchange.
func (b recoveryHandoffOIDCBinding) retentionDeadline() time.Time {
	if !b.revokedAt.IsZero() {
		return b.revokedAt.Add(recoveryOIDCBindingRetention)
	}
	return b.credential.expiresAt.Add(recoveryOIDCBindingRetention)
}

func (r *remoteServer) recoveryOIDCBindingLocked(id string, now time.Time) (recoveryHandoffOIDCBinding, bool) {
	binding, found := r.recoveryOIDCBindings[id]
	if found && !now.Before(binding.retentionDeadline()) {
		delete(r.recoveryOIDCBindings, id)
		binding.cancel()
		return recoveryHandoffOIDCBinding{}, false
	}
	return binding, found
}

func (r *remoteServer) recoveryOIDCBindingStateLocked(binding recoveryHandoffOIDCBinding, now time.Time) string {
	if !binding.revokedAt.IsZero() {
		return PostgresRecoveryCIBindingRevoked
	}
	if !now.Before(binding.credential.expiresAt) {
		return PostgresRecoveryCIBindingExpired
	}
	g, _, active := r.accessLeaseLocked(binding.credential.parentAccessHash)
	if !active || g.id != binding.credential.grantID {
		return PostgresRecoveryCIBindingAuthorizationEnded
	}
	return PostgresRecoveryCIBindingActive
}

func (r *remoteServer) pruneRecoveryOIDCBindingsLocked(now time.Time) int {
	var active int
	var oldestID string
	var oldest time.Time
	for id := range r.recoveryOIDCBindings {
		binding, found := r.recoveryOIDCBindingLocked(id, now)
		if !found {
			continue
		}
		if r.recoveryOIDCBindingStateLocked(binding, now) == PostgresRecoveryCIBindingActive {
			active++
			continue
		}
		when := binding.retentionDeadline()
		if oldestID == "" || when.Before(oldest) {
			oldestID, oldest = id, when
		}
	}
	// Retained status can occupy a second set of slots without consuming active capacity.
	if active < maxRecoveryOIDCBindings && len(r.recoveryOIDCBindings) >= 2*maxRecoveryOIDCBindings && oldestID != "" {
		r.recoveryOIDCBindings[oldestID].cancel()
		delete(r.recoveryOIDCBindings, oldestID)
	}
	return active
}

func rejectRecoveryOIDCBinding(w http.ResponseWriter, state string) {
	code, next := PostgresRecoveryCIBindingDecision(state)
	oauthError(w, http.StatusConflict, code, next)
}

func (r *remoteServer) recoveryOIDCBindingLifecycle(w http.ResponseWriter, req *http.Request) {
	g, _ := req.Context().Value(grantContextKey{}).(*oauthGrant)
	if g == nil {
		r.challenge(w)
		return
	}
	id := req.PathValue("binding")
	if !validRecoveryHandoffID(id) {
		oauthError(w, http.StatusBadRequest, "invalid_recovery_oidc_binding_id", "Provide a canonical recovery binding UUID")
		return
	}
	key := tokenHash(strings.Fields(req.Header.Get("Authorization"))[1])

	r.mu.Lock()
	current, _, valid := r.accessLeaseLocked(key)
	if !valid || current != g || req.Context().Err() != nil {
		r.mu.Unlock()
		r.challenge(w)
		return
	}
	now := time.Now()
	binding, found := r.recoveryOIDCBindingLocked(id, now)
	if !found || binding.credential.grantID != g.id {
		r.mu.Unlock()
		oauthError(w, http.StatusNotFound, "recovery_oidc_binding_not_found", "No retained recovery binding was found on this OAuth connection")
		return
	}

	revoked := req.Method == http.MethodDelete && binding.revokedAt.IsZero()
	if revoked {
		binding.revokedAt = now.UTC()
		r.recoveryOIDCBindings[id] = binding
		binding.cancel()
		for hash, credential := range r.recoveryCredentials {
			if credential.oidcBindingID == id {
				delete(r.recoveryCredentials, hash)
			}
		}
	}
	status := r.recoveryOIDCBindingStateLocked(binding, now)
	r.mu.Unlock()

	if revoked {
		r.audit("mcp.recovery_handoff_oidc.revoked", g)
	}
	code, next := PostgresRecoveryCIBindingDecision(status)
	response := PostgresRecoveryCIBindingStatus{
		SchemaVersion: 1, BindingID: id, Audience: recoveryGitHubAudiencePrefix + id,
		ExpiresAt: binding.credential.expiresAt.UTC(), Status: status, Code: code, NextStep: next,
		GitHub: binding.request.GitHub, ReviewedCommitSHA: binding.request.Record.ReviewedCommitSHA,
		Project: binding.credential.scope.args.Project, ReleaseRecord: &binding.request.Record,
		OperationID: binding.request.Record.OperationID,
	}
	if !binding.revokedAt.IsZero() {
		response.RevokedAt = &binding.revokedAt
	}
	writeOAuthJSON(w, http.StatusOK, response)
}
