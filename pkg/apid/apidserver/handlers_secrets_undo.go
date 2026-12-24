package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/state"
)

// undoAppSecret serves POST /v1/apps/{slug}/secrets/{key}/undo?scope=
// (ADR-20261128195037 §2): it restores the newest retained value of the key
// that differs from the current one, as a guarded rollback to the revision
// that recorded it. Nothing is opened: the stored ciphertext is copied back.
func (s *server) undoAppSecret(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key := r.PathValue("key")
	if prob := api.ValidateSecretKey(key); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	app, scope, store, ok := s.configRevisionScope(w, r, acct)
	if !ok {
		return
	}
	problem := protectedEnvironmentConfigProblem(r.Context(), s.store, app.AccountID, app.ProjectID, scope)
	if problem == nil {
		problem = s.secretSyncedKeyProblem(r.Context(), app, scope, key)
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	variables, secrets, err := store.ConfigState(r.Context(), acct.ID, app.ID, scope)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read config"))
		return
	}
	pick, restored, prob := s.secretUndoTarget(r, store, acct, app, scope, key, secrets[key].ValueHash)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out := api.ConfigRollbackResponse{RestoredRevision: restored, Set: []string{}, Deleted: []string{},
		SecretsNotRestored: []api.ConfigSecretDifference{}, SecretsRestored: []string{key}}
	restore := state.ConfigRestore{Finish: state.ConfigChangeFinish{AccountID: acct.ID, AppID: app.ID, Scope: scope,
		Source: state.ConfigSourceRollback, RestoredRevision: restored},
		ExpectedVariables: variables, ExpectedSecrets: secrets,
		Secrets: []state.ConfigGuardSecret{pick.GuardSecret()}}
	if err := envvars.RestoreOneKindPerKey(r.Context(), s.store, app, scope, &restore, variables, secrets, nil); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read config"))
		return
	}
	if problem := envvars.RestoreSecretQuota(r.Context(), s.store, acct, app, restore, secrets); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if !s.applyConfigRollback(w, r, acct, app, restore, &out) {
		return
	}
	s.audit.Emit(r.Context(), "secret.undo", &acct.ID, map[string]any{
		"app_id": app.ID, "scope": scope, "name": key, "restored_revision": restored,
	})
	writeJSON(w, http.StatusOK, out)
}

// secretUndoTarget picks the newest retained version of key whose value
// differs from current, and the config revision that recorded it.
func (s *server) secretUndoTarget(r *http.Request, store state.ConfigRevisionStore, acct state.Account, app state.App, scope, key, current string) (*state.SecretVersion, int64, *api.Problem) {
	versions, ok := s.store.(state.SecretVersionStore)
	if !ok {
		return nil, 0, api.ErrCapacity("secret history is unavailable")
	}
	return envvars.UndoTarget(r.Context(), versions, store, acct.ID, app.ID, scope, key, current)
}

// purgeSecretHistory serves DELETE …/secrets/{key}?purge_history=true after a
// successful removal: every retained version of the key is deleted, so a
// leaked value cannot be restored or stay stored for 30 days.
func (s *server) purgeSecretHistory(r *http.Request, acct state.Account, app state.App, scope, key string) error {
	if !wantsSecretHistoryPurge(r) {
		return nil
	}
	versions, ok := s.store.(state.SecretVersionStore)
	if !ok {
		return nil
	}
	n, err := versions.PurgeAppSecretVersions(r.Context(), acct.ID, app.ID, scope, key)
	if err != nil {
		return err
	}
	s.audit.Emit(r.Context(), "secret.history_purged", &acct.ID, map[string]any{
		"app_id": app.ID, "scope": scope, "name": key, "versions": n,
	})
	return nil
}

func wantsSecretHistoryPurge(r *http.Request) bool {
	return r.URL.Query().Get("purge_history") == "true"
}

// purgeRemovedSecretHistory answers DELETE …?purge_history=true for a key
// already removed: there is nothing to revoke, only its retained versions to
// delete.
func (s *server) purgeRemovedSecretHistory(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, scope, key string) {
	if err := s.purgeSecretHistory(r, acct, app, scope, key); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not purge the key's retained versions; retry"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// purgeAppSecretHistory serves DELETE /v1/apps/{slug}/secrets/{key}/versions
// (ADR-20261128195037, amendment 2026-12-07) through envvars.PurgeHistory.
// The scope resolves as the other secret writes do (production to the scope
// serving it), so the purge reaches the values those writes retained.
func (s *server) purgeAppSecretHistory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key := r.PathValue("key")
	if prob := api.ValidateSecretKey(key); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	requested, _, prob := scopeFromQuery(r, false)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	scope, prob := s.requestedAppScope(r.Context(), app, r.URL.Query().Get(scopeQueryParam))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	versions, ok := s.store.(state.SecretVersionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("secret history is unavailable"))
		return
	}
	projects, _ := s.store.(envvars.ProjectSecretLister)
	out, err := envvars.PurgeHistory(r.Context(), versions, projects, acct.ID, app, requested, scope, key)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not purge the key's retained versions; retry"))
		return
	}
	s.audit.Emit(r.Context(), "secret.history_purged", &acct.ID, map[string]any{
		"app_id": app.ID, "scope": scope, "name": key, "versions": out.Purged,
	})
	writeJSON(w, http.StatusOK, out)
}
