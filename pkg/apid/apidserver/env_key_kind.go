package apidserver

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261128195037 §1.3: a key holds one kind per scope. Writing a key in
// the other kind is refused with 409 env_key_kind_conflict unless the request
// passes replace_kind=true; then the other kind's row is removed once the new
// value is saved, so the key never silently exists twice (where the sealed
// value would win).

// envKeyKindOther reports whether the key exists in the other kind.
func (s *server) envKeyKindOther(ctx context.Context, accountID, appID, scope, key string, writingPlain bool) (bool, error) {
	if writingPlain {
		secret, err := s.store.GetAppSecretInScope(ctx, accountID, appID, scope, key)
		if errors.Is(err, state.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if secret == nil {
			return false, nil
		}
		return secret.ManagedPostgresBindingID == "" && secret.ManagedObjectStorageCredentialID == "", nil
	}
	rows, err := s.store.ListAppEnvInScope(ctx, accountID, appID, scope)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.Key == key {
			return true, nil
		}
	}
	return false, nil
}

// envKeyKindCheck returns the conflict problem, or whether the other kind
// must be removed after the write.
func (s *server) envKeyKindCheck(r *http.Request, app state.App, scope, key string, writingPlain bool) (replace bool, prob *api.Problem) {
	exists, err := s.envKeyKindOther(r.Context(), app.AccountID, app.ID, scope, key, writingPlain)
	if err != nil {
		return false, api.ErrCapacity("could not read config")
	}
	if !exists {
		return false, nil
	}
	if r.URL.Query().Get("replace_kind") != "true" {
		return false, api.ErrEnvKeyKindConflict(key, writingPlain)
	}
	return true, nil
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

// restoreOneKindPerKey keeps a rollback or undo from leaving a key in both
// kinds (ADR-20261128195037 §1.3): a restored sealed value removes the key's
// plain variable, and a restored plain variable removes the key's sealed
// value unless a managed resource owns it. variables and secrets are the
// scope's current state.
//
// target holds the sealed keys of the revision being restored (nil for an
// undo). A revision from before one kind per key may hold a key in both
// kinds; the sealed value is what ran then, so its plain value is not
// restored and the key's current sealed value is kept (reported as not
// restored when the old one is gone). Only when the key holds no sealed
// value now and the old one cannot be restored does the plain value return,
// so the key is not left unset.
func (s *server) restoreOneKindPerKey(ctx context.Context, app state.App, scope string, restore *state.ConfigRestore, variables map[string]string, secrets, target map[string]state.ConfigSecretFingerprint) error {
	restoring := map[string]bool{}
	for _, sec := range restore.Secrets {
		if sec.Existed {
			restoring[sec.Key] = true
		}
	}
	kept := restore.Variables[:0]
	for _, v := range restore.Variables {
		// A key the revision held sealed keeps a sealed value: the restored
		// one, or else the current one, which is never revoked for a plain
		// value that did not run then.
		_, heldSealed := target[v.Key]
		_, sealedNow := secrets[v.Key]
		if heldSealed && !v.Delete && (restoring[v.Key] || sealedNow) {
			continue
		}
		kept = append(kept, v)
	}
	restore.Variables = kept
	touchedVar := map[string]bool{}
	for _, v := range restore.Variables {
		touchedVar[v.Key] = true
	}
	touchedSecret := map[string]bool{}
	for _, sec := range restore.Secrets {
		touchedSecret[sec.Key] = true
	}
	for _, sec := range restore.Secrets {
		if _, plain := variables[sec.Key]; sec.Existed && plain && !touchedVar[sec.Key] {
			restore.Variables = append(restore.Variables, state.ConfigVariableRestore{Key: sec.Key, Delete: true})
			touchedVar[sec.Key] = true
		}
	}
	for _, v := range restore.Variables {
		if _, sealed := secrets[v.Key]; v.Delete || !sealed || touchedSecret[v.Key] {
			continue
		}
		other, err := s.envKeyKindOther(ctx, app.AccountID, app.ID, scope, v.Key, true)
		if err != nil {
			return err
		}
		if other {
			restore.Secrets = append(restore.Secrets, state.ConfigGuardSecret{Key: v.Key})
			touchedSecret[v.Key] = true
		}
	}
	return nil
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

// restoreSecretQuota refuses a rollback or undo that would re-create sealed
// keys beyond the plan's SecretCountMax, as setting them would.
func (s *server) restoreSecretQuota(ctx context.Context, acct state.Account, app state.App, restore state.ConfigRestore, current map[string]state.ConfigSecretFingerprint) *api.Problem {
	net := 0
	for _, sec := range restore.Secrets {
		_, exists := current[sec.Key]
		switch {
		case sec.Existed && !exists:
			net++
		case !sec.Existed && exists:
			net--
		}
	}
	if net <= 0 {
		return nil
	}
	limits := api.MustLimitsFor(acct.Plan)
	n, err := s.store.CountAppSecrets(ctx, acct.ID, app.ID)
	if err != nil {
		return api.ErrCapacity("could not count secrets")
	}
	if n+net > limits.SecretCountMax {
		return api.ErrPlanLimitSecrets(limits, n+net)
	}
	return nil
}

// envBatchKindCheck refuses a batch that sets a key held sealed: a batch
// cannot change a key's kind (ADR-20261128195037 §1.3); use the single-key
// route with replace_kind=true.
func (s *server) envBatchKindCheck(r *http.Request, app state.App, scope string, request api.EnvBatchRequest) *api.Problem {
	keys := slices.Sorted(maps.Keys(request.Values))
	for _, key := range keys {
		sealed, err := s.envKeyKindOther(r.Context(), app.AccountID, app.ID, scope, key, true)
		if err != nil {
			return api.ErrCapacity("could not read config")
		}
		if sealed {
			return api.ErrEnvKeyKindConflict(key, true)
		}
	}
	return nil
}

// plainWriteKindPlan answers whether a plain write must replace the key's
// sealed value, refusing the write (409, or the secret-write gate, since
// replacing a sealed value revokes it) when it may not.
func (s *server) plainWriteKindPlan(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, scope, key string) (replace, ok bool) {
	replace, prob := s.envKeyKindCheck(r, app, scope, key, true)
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
