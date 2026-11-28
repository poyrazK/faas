package apidserver

import (
	"context"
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
		if err != nil || secret == nil {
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

// envKeyKindReplace removes the other kind's row after the new value saved.
func (s *server) envKeyKindReplace(ctx context.Context, app state.App, scope, key string, wrotePlain bool) error {
	if wrotePlain {
		return s.store.DeleteAppSecretInScope(ctx, app.AccountID, app.ID, scope, key)
	}
	return s.store.DeleteAppEnvInScope(ctx, app.AccountID, app.ID, scope, key)
}
