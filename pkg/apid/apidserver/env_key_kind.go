package apidserver

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261128195037 §1.3: a key holds one kind per scope. Writing a key in
// the other kind is refused with 409 env_key_kind_conflict unless the request
// passes replace_kind=true; then the other kind's row is removed once the new
// value is saved, so the key never silently exists twice (where the sealed
// value would win). The rules live in pkg/apid/envvars; this file keeps the
// parts bound to the server: config-change bookkeeping, revocation follow-up
// and the secret-write gate.

// replaceKindRequested reports whether the request asked to switch a key's
// kind.
func replaceKindRequested(r *http.Request) bool {
	return r.URL.Query().Get("replace_kind") == "true"
}

// envKeyKindReplace removes the other kind's row after the new value saved,
// as its own config revision (ADR-20261128195037 §1.3), so config history and
// rollback see the key in one kind. Removing a sealed value is a revocation,
// like `env unset`.
func (s *server) envKeyKindReplace(r *http.Request, acct state.Account, app state.App, scope, key string, wrotePlain bool) error {
	ctx := r.Context()
	if !wrotePlain {
		change := s.beginConfigChange(r, acct, app, scope, "")
		if err := s.store.DeleteAppEnvInScope(ctx, app.AccountID, app.ID, scope, key); err != nil {
			s.abandonConfigChange(ctx, change)
			if errors.Is(err, state.ErrNotFound) {
				return nil // removed concurrently: the key is already one kind
			}
			return err
		}
		s.finishConfigChange(ctx, change, state.ConfigSourceEnvDelete, key, false)
		return nil
	}
	previewRemoval, removesPreviewCopy := s.pendingPRPreviewRemoval(ctx, app, scope, key, true)
	change := s.beginConfigChange(r, acct, app, scope, "")
	revocation, err := s.store.DeleteAppSecretInScopeWithRevocation(ctx, app.AccountID, app.ID, scope, key)
	if err != nil {
		s.abandonConfigChange(ctx, change)
		if errors.Is(err, state.ErrNotFound) {
			return nil // removed concurrently: the key is already one kind
		}
		return err
	}
	s.finishConfigChange(ctx, change, state.ConfigSourceSecretDelete, key, true)
	return s.afterSecretRevocation(ctx, acct, app, scope, key, revocation.ID, previewRemoval, removesPreviewCopy)
}

// allowSecretWrite applies the sealed-value write gate (MFA, a secrets-write
// scope and org.manage_app_secrets, as on DELETE /secrets/{key}) to a request
// on a route gated for plain variables, when it would write or remove sealed
// values. It writes the refusal itself.
func (s *server) allowSecretWrite(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) bool {
	passed := false
	s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(func(http.ResponseWriter, *http.Request, state.Account) {
		passed = true
	}))(w, r, acct)
	if !passed {
		return false
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, loadOrgAuditFrom(s.audit), actorAccount(r, acct), app, "DELETE /v1/apps/{slug}/secrets/{key}"); problem != nil {
		api.WriteProblem(w, problem)
		return false
	}
	return true
}

// plainWriteKindPlan answers whether a plain write must replace the key's
// sealed value, refusing the write (409, or the secret-write gate, since
// replacing a sealed value revokes it) when it may not.
func (s *server) plainWriteKindPlan(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, scope, key string) (replace, ok bool) {
	replace, prob := envvars.KindCheck(r.Context(), s.store, app, scope, key, true, replaceKindRequested(r))
	if prob == nil && replace {
		// Replacing the sealed value would remove a synced key by hand.
		prob = s.secretSyncedKeyProblem(r.Context(), app, scope, key)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return false, false
	}
	if replace && !s.allowSecretWrite(w, r, acct, app) {
		return false, false
	}
	return replace, true
}

// replaceSealedAfterPlainWrite removes the key's sealed value once the plain
// one is saved, answering 503 when it cannot.
func (s *server) replaceSealedAfterPlainWrite(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, scope, key string) bool {
	if err := s.envKeyKindReplace(r, acct, app, scope, key, true); err != nil {
		api.WriteProblem(w, api.ErrCapacity("the plain value was saved, but the sealed value of the key could not be removed; remove it with `gregale env unset`"))
		return false
	}
	return true
}
