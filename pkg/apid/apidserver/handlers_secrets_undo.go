package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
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
	if problem := protectedEnvironmentConfigProblem(r.Context(), s.store, app.AccountID, app.ProjectID, scope); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	versions, ok := s.store.(state.SecretVersionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("secret history is unavailable"))
		return
	}
	variables, secrets, err := store.ConfigState(r.Context(), acct.ID, app.ID, scope)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read config"))
		return
	}
	list, err := versions.ListAppSecretVersions(r.Context(), acct.ID, app.ID, scope, key)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read retained secret versions"))
		return
	}
	current := secrets[key].ValueHash
	var pick *state.SecretVersion
	for i := range list {
		if list[i].ValueHash != "" && list[i].ValueHash != current {
			pick = &list[i]
			break
		}
	}
	if pick == nil {
		api.WriteProblem(w, api.ErrSecretVersionNotRetained(key))
		return
	}
	revisions, err := store.ListConfigRevisions(r.Context(), app.ID, scope, api.ConfigRevisionsRetained)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read config history"))
		return
	}
	var restored int64
	for _, rev := range revisions {
		if rev.Secrets[key].ValueHash == pick.ValueHash {
			restored = rev.Revision
			break
		}
	}
	if restored == 0 {
		api.WriteProblem(w, api.ErrSecretVersionNotRetained(key))
		return
	}
	out := api.ConfigRollbackResponse{RestoredRevision: restored, Set: []string{}, Deleted: []string{},
		SecretsNotRestored: []api.ConfigSecretDifference{}, SecretsRestored: []string{key}}
	restore := state.ConfigRestore{Finish: state.ConfigChangeFinish{AccountID: acct.ID, AppID: app.ID, Scope: scope,
		Source: state.ConfigSourceRollback, RestoredRevision: restored},
		ExpectedVariables: variables, ExpectedSecrets: secrets,
		Secrets: []state.ConfigGuardSecret{pick.GuardSecret()}}
	if !s.applyConfigRollback(w, r, acct, app, restore, &out) {
		return
	}
	s.audit.Emit(r.Context(), "secret.undo", &acct.ID, map[string]any{
		"app_id": app.ID, "scope": scope, "name": key, "restored_revision": restored,
	})
	writeJSON(w, http.StatusOK, out)
}

// purgeSecretHistory serves DELETE …/secrets/{key}?purge_history=true after a
// successful removal: every retained version of the key is deleted, so a
// leaked value cannot be restored or stay stored for 30 days.
func (s *server) purgeSecretHistory(r *http.Request, acct state.Account, app state.App, scope, key string) error {
	if r.URL.Query().Get("purge_history") != "true" {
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
