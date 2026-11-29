package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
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
func (s *server) restoreOneKindPerKey(ctx context.Context, app state.App, scope string, restore *state.ConfigRestore, variables map[string]string, secrets map[string]state.ConfigSecretFingerprint) error {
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
