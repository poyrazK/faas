// adr: 1451 — config history, rollback and guard reads.
package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/configguard"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/apid/previewconfig"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

const configRevisionsDefaultLimit = 20

func configRevisionDTO(r state.ConfigRevision) api.ConfigRevision {
	return api.ConfigRevision{Revision: r.Revision, Scope: r.Scope, Source: r.Source, Key: r.Key, Actor: r.Actor,
		CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339Nano), VariableCount: len(r.Variables), SecretCount: len(r.Secrets),
		GuardID: r.GuardID, GuardStatus: r.GuardStatus, RestoredRevision: r.RestoredRevision}
}

func formatOptionalConfigTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func configGuardDTO(g state.ConfigGuard) *api.ConfigGuard {
	out := &api.ConfigGuard{ID: g.ID, Scope: g.Scope, Status: g.Status, BaseRevision: g.BaseRevision,
		HeadRevision: g.HeadRevision, Restorable: g.Restorable, OpenedAt: g.OpenedAt.UTC().Format(time.RFC3339Nano),
		LastChangeAt: g.LastChangeAt.UTC().Format(time.RFC3339Nano), WindowEndsAt: formatOptionalConfigTime(g.WindowEndsAt),
		ClosedAt: formatOptionalConfigTime(g.ClosedAt)}
	if len(g.Decision) > 0 {
		var decision api.ConfigGuardDecision
		if err := json.Unmarshal(g.Decision, &decision); err == nil {
			out.Decision = &decision
		}
	}
	return out
}

// configRevisionScope resolves the app and scope of a config request, or
// writes the problem and returns ok=false.
func (s *server) configRevisionScope(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, string, state.ConfigRevisionStore, bool) {
	app, requested, store, ok := s.configRevisionRequestedScope(w, r, acct)
	if !ok {
		return state.App{}, "", nil, false
	}
	// "production" resolves to the scope serving it, as the single-key
	// writes do: their values and revisions live there, so history, undo,
	// rollback and batches must read and write the same scope.
	scope, prob := s.appValueScope(r.Context(), app, requested)
	if prob != nil {
		api.WriteProblem(w, prob)
		return state.App{}, "", nil, false
	}
	return app, scope, store, true
}

// configRevisionRequestedScope is configRevisionScope without resolving
// production: env exec reads the project environment by the name requested.
func (s *server) configRevisionRequestedScope(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, string, state.ConfigRevisionStore, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.App{}, "", nil, false
	}
	scope, _, prob := scopeFromQuery(r, false)
	if prob != nil {
		api.WriteProblem(w, prob)
		return state.App{}, "", nil, false
	}
	// Naming no scope means production's values, which an app in a production
	// release reads from the production scope.
	if r.URL.Query().Get(scopeQueryParam) == "" {
		if scope, prob = s.requestedAppScope(r.Context(), app, ""); prob != nil {
			api.WriteProblem(w, prob)
			return state.App{}, "", nil, false
		}
	}
	store, ok := s.store.(state.ConfigRevisionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("config history is unavailable"))
		return state.App{}, "", nil, false
	}
	return app, scope, store, true
}

// listConfigRevisions serves GET /v1/apps/{slug}/config/revisions.
func (s *server) listConfigRevisions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, scope, store, ok := s.configRevisionScope(w, r, acct)
	if !ok {
		return
	}
	limit := configRevisionsDefaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.ConfigRevisionsListMax {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and "+strconv.Itoa(api.ConfigRevisionsListMax)))
			return
		}
		limit = n
	}
	revisions, err := store.ListConfigRevisions(r.Context(), app.ID, scope, limit)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list config revisions"))
		return
	}
	out := api.ListConfigRevisionsResponse{Revisions: make([]api.ConfigRevision, 0, len(revisions))}
	for _, revision := range revisions {
		out.Revisions = append(out.Revisions, configRevisionDTO(revision))
	}
	if guard, err := store.LatestConfigGuard(r.Context(), app.ID, scope); err == nil {
		out.Guard = configGuardDTO(guard)
	}
	s.setSupabasePreviewCapabilityHeaders(w, r, app)
	writeJSON(w, http.StatusOK, out)
}

// getConfigRevision serves GET /v1/apps/{slug}/config/revisions/{revision}.
func (s *server) getConfigRevision(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, scope, store, ok := s.configRevisionScope(w, r, acct)
	if !ok {
		return
	}
	number, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || number < 1 {
		api.WriteProblem(w, api.ErrValidation("revision must be a positive integer"))
		return
	}
	revision, err := store.GetConfigRevision(r.Context(), app.ID, scope, number)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrConfigRevisionNotFound(scope, number))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read config revision"))
		return
	}
	out := api.ConfigRevisionDetail{ConfigRevision: configRevisionDTO(revision), Variables: revision.Variables,
		SecretVersions: make(map[string]int64, len(revision.Secrets))}
	for key, fp := range revision.Secrets {
		out.SecretVersions[key] = fp.Version
	}
	writeJSON(w, http.StatusOK, out)
}

// getConfigGuard serves GET /v1/apps/{slug}/config/guard.
func (s *server) getConfigGuard(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, scope, store, ok := s.configRevisionScope(w, r, acct)
	if !ok {
		return
	}
	guard, err := store.LatestConfigGuard(r.Context(), app.ID, scope)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrConfigGuardNotFound(scope))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read config guard"))
		return
	}
	writeJSON(w, http.StatusOK, configGuardDTO(guard))
}

// rollbackConfig serves POST /v1/apps/{slug}/config/rollback?scope=: it sets and
// deletes variables until the scope matches the revision, as a guarded
// change. A secret whose value at the revision is still retained as a sealed
// version is restored (ADR-20261128195037 §2); the rest are reported.
func (s *server) rollbackConfig(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.ConfigRollbackRequest
	if err := decodeJSON(r, &req); err != nil || req.Revision < 1 {
		api.WriteProblem(w, api.ErrValidation("body must name a positive revision"))
		return
	}
	app, scope, store, ok := s.configRevisionScope(w, r, acct)
	if !ok {
		return
	}
	// A rollback writes variables like a batch (ADR-20261019071733 amendment 11).
	if problem := protectedEnvironmentConfigProblem(r.Context(), s.store, app.AccountID, app.ProjectID, scope); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := validateReviewedConfigRollback(req, app.ID, scope); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.configRollbackRecorded(r.Context(), acct, app, scope, req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	target, err := store.GetConfigRevision(r.Context(), app.ID, scope, req.Revision)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrConfigRevisionNotFound(scope, req.Revision))
		return
	}
	variables, secrets, stateErr := store.ConfigState(r.Context(), acct.ID, app.ID, scope)
	if err != nil || stateErr != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read config"))
		return
	}
	restore, out, problem := s.planConfigRollback(r.Context(), acct, app, scope, req, target, variables, secrets)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// Restoring or removing sealed values takes the secret-write gate.
	if len(restore.Secrets) > 0 && !s.allowSecretWrite(w, r, acct, app) {
		return
	}
	removed := s.pendingSealedRemovals(r.Context(), app, scope, restore, secrets, &out)
	if (len(restore.Variables) > 0 || len(restore.Secrets) > 0 || req.ExpectedRevision != nil) && !s.applyConfigRollback(w, r, acct, app, restore, &out) {
		return
	}
	s.afterRestoreRemovedSecrets(r.Context(), acct, app, removed)
	writeJSON(w, http.StatusOK, out)
}

// sealedRemoval is a sealed value a rollback removes, with the PR preview
// copies to remove after it.
type sealedRemoval struct {
	key       string
	previews  previewconfig.Removal
	hasCopies bool
}

// pendingSealedRemovals lists the sealed values the restore removes and
// reports them as removed rather than not restored.
func (s *server) pendingSealedRemovals(ctx context.Context, app state.App, scope string, restore state.ConfigRestore, current map[string]state.ConfigSecretFingerprint, out *api.ConfigRollbackResponse) []sealedRemoval {
	var removed []sealedRemoval
	for _, sec := range restore.Secrets {
		if _, exists := current[sec.Key]; sec.Existed || !exists {
			continue
		}
		previews, hasCopies := s.pendingPRPreviewRemoval(ctx, app, scope, sec.Key, true)
		removed = append(removed, sealedRemoval{key: sec.Key, previews: previews, hasCopies: hasCopies})
		out.SecretsRemoved = append(out.SecretsRemoved, sec.Key)
		out.SecretsNotRestored = slices.DeleteFunc(out.SecretsNotRestored, func(d api.ConfigSecretDifference) bool { return d.Key == sec.Key })
	}
	return removed
}

// afterRestoreRemovedSecrets runs, for sealed values a rollback removed,
// what every other removal runs: PR preview copies go and Data API access is
// forgotten with its URL. The restore itself recorded the revocation and
// invalidated snapshots.
func (s *server) afterRestoreRemovedSecrets(ctx context.Context, acct state.Account, app state.App, removed []sealedRemoval) {
	for _, rm := range removed {
		if rm.hasCopies {
			s.removeFromPRPreviews(ctx, acct, app, rm.previews)
		}
		if rm.key == "DATA_API_USAGE_URL" {
			s.forgetDataAPIAccess(ctx, acct.ID, app.ID)
		}
	}
}

// configRollbackRecorded refuses a reviewed rollback whose request id already
// has a receipt.
func (s *server) configRollbackRecorded(ctx context.Context, acct state.Account, app state.App, scope string, req api.ConfigRollbackRequest) *api.Problem {
	if req.RequestID == "" {
		return nil
	}
	reader, ok := s.store.(state.ConfigRollbackReceiptReader)
	if !ok {
		return api.ErrCapacity("reviewed rollback recovery is unavailable")
	}
	_, err := reader.ConfigRollbackReceipt(ctx, acct.ID, app.ID, scope, req.RequestID, req.ReceiptProof)
	if err == nil {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Rollback already recorded", "Read the original rollback receipt")
	}
	if !errors.Is(err, state.ErrNotFound) {
		return api.ErrCapacity("reviewed rollback recovery is unavailable")
	}
	return nil
}

// planConfigRollback builds the restore toward target: its variables, the
// sealed values still retained (ADR-20261128195037 §2) and the one-kind-per-
// key removals (§1.3), with the response naming what is and is not restored.
func (s *server) planConfigRollback(ctx context.Context, acct state.Account, app state.App, scope string, req api.ConfigRollbackRequest, target state.ConfigRevision, variables map[string]string, secrets map[string]state.ConfigSecretFingerprint) (state.ConfigRestore, api.ConfigRollbackResponse, *api.Problem) {
	restoredSecrets, notRestored, err := s.secretVersionRestores(ctx, acct.ID, app.ID, scope, target.Secrets, secrets)
	if err != nil {
		return state.ConfigRestore{}, api.ConfigRollbackResponse{}, api.ErrCapacity("could not read retained secret versions")
	}
	out := api.ConfigRollbackResponse{RestoredRevision: target.Revision, Set: []string{}, Deleted: []string{},
		SecretsNotRestored: notRestored, SecretsRestored: []string{}}
	for _, secret := range restoredSecrets {
		out.SecretsRestored = append(out.SecretsRestored, secret.Key)
	}
	restore := state.ConfigRestore{Finish: state.ConfigChangeFinish{AccountID: acct.ID, AppID: app.ID, Scope: scope,
		Source: state.ConfigSourceRollback, RestoredRevision: target.Revision},
		ExpectedVariables: variables, ExpectedSecrets: secrets,
		Variables: configVariableRestores(configguard.VariablesToward(target.Variables, variables)), Secrets: restoredSecrets, ExpectedRevision: req.ExpectedRevision,
		ExpectedAppID: req.ExpectedAppID, ExpectedEnvironmentID: req.ExpectedEnvironmentID, RequestID: req.RequestID, ReceiptProof: req.ReceiptProof}
	if err := envvars.RestoreOneKindPerKey(ctx, s.store, app, scope, &restore, variables, secrets, target.Secrets); err != nil {
		return state.ConfigRestore{}, api.ConfigRollbackResponse{}, api.ErrCapacity("could not read config")
	}
	if problem := envvars.RestoreSecretQuota(ctx, s.store, acct, app, restore, secrets); problem != nil {
		return state.ConfigRestore{}, api.ConfigRollbackResponse{}, problem
	}
	return restore, out, nil
}

func validateReviewedConfigRollback(req api.ConfigRollbackRequest, appID, scope string) *api.Problem {
	if req.RequestID != "" || req.ReceiptProof != "" {
		id, err := uuid.Parse(req.RequestID)
		if req.ExpectedRevision == nil || err != nil || id == uuid.Nil || id.String() != req.RequestID || !api.ValidEnvBatchReceiptProof(req.ReceiptProof) {
			return api.ErrValidation("reviewed rollback requires a request UUID and 256-bit receipt proof")
		}
	}
	if req.ExpectedRevision == nil {
		if req.ExpectedAppID != "" || req.ExpectedEnvironmentID != "" {
			return api.ErrValidation("target identities require expected_revision")
		}
		return nil
	}
	want, err := uuid.Parse(req.ExpectedAppID)
	current, currentErr := uuid.Parse(appID)
	if err != nil || currentErr != nil || want == uuid.Nil || *req.ExpectedRevision < 0 || (scope == state.DefaultEnvScope) != (req.ExpectedEnvironmentID == "") {
		return api.ErrValidation("reviewed rollback requires a non-negative revision and target identities")
	}
	if want != current {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Configuration target changed", "Review the current app before planning another rollback")
	}
	if req.ExpectedEnvironmentID != "" {
		id, err := uuid.Parse(req.ExpectedEnvironmentID)
		if err != nil || id == uuid.Nil {
			return api.ErrValidation("expected_environment_id must be a UUID")
		}
	}
	return nil
}

func (s *server) applyConfigRollback(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, restore state.ConfigRestore, out *api.ConfigRollbackResponse) bool {
	restoreStore, ok := s.store.(state.ConfigRestoreStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("atomic config restoration is unavailable"))
		return false
	}
	var change *configChange
	if restore.ExpectedRevision != nil {
		restore.Finish.Actor = configActor(r, acct)
		restore.ReviewedGuard = configGuardRequested(r) && s.configGuardHasTraffic(r.Context(), app.ID, restore.Finish.Scope)
	} else {
		change = s.beginConfigChange(r, acct, app, restore.Finish.Scope, "")
		if change == nil {
			api.WriteProblem(w, api.ErrCapacity("could not begin config restoration"))
			return false
		}
		restore.Finish.Actor, restore.Finish.GuardID = change.actor, change.ticket.GuardID
	}
	restore.Finish.Now = time.Now().UTC()
	var revision state.ConfigRevision
	var err error
	if restore.ExpectedRevision != nil {
		reviewed, ok := s.store.(state.ReviewedConfigRollbackStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("reviewed atomic config restoration is unavailable"))
			return false
		}
		revision, err = reviewed.ApplyReviewedConfigRollback(r.Context(), restore)
	} else {
		revision, err = restoreStore.ApplyConfigRestore(r.Context(), restore)
	}
	if err != nil {
		if errors.Is(err, state.ErrConfigRollbackRecorded) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Rollback already recorded", "Read the original rollback receipt"))
		} else if errors.Is(err, state.ErrEnvBatchRequestConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Request ID already used", "Inspect the original request before planning again"))
		} else if errors.Is(err, state.ErrConfigRestoreChanged) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Configuration changed", "Refresh configuration history and retry the rollback."))
		} else if !writeEnvironmentGitOpsOwnershipProblem(w, err) {
			api.WriteProblem(w, api.ErrCapacity("could not restore config"))
		}
		return false
	}
	for _, write := range restore.Variables {
		kind := "set"
		if write.Delete {
			out.Deleted = append(out.Deleted, write.Key)
			kind = "delete"
		} else {
			out.Set = append(out.Set, write.Key)
		}
		s.notifyRuntimeConfigChange(r.Context(), db.NotifyAppEnvChanged, acct, app, kind, restore.Finish.Scope, write.Key)
	}
	if restore.ExpectedRevision != nil {
		if len(restore.Variables) > 0 {
			out.Change = &api.ConfigChangeReceipt{Revision: revision.Revision, Guard: revision.RestoreGuard}
		}
	} else {
		out.Change = configChangeReceipt(change, &revision)
	}
	s.audit.Emit(r.Context(), "config.rollback", &acct.ID, map[string]any{"app_id": app.ID, "scope": restore.Finish.Scope,
		"restored_revision": restore.Finish.RestoredRevision, "set": out.Set, "deleted": out.Deleted})
	return true
}

func configVariableRestores(writes []configguard.VariableWrite) []state.ConfigVariableRestore {
	out := make([]state.ConfigVariableRestore, 0, len(writes))
	for _, write := range writes {
		out = append(out, state.ConfigVariableRestore{Key: write.Key, Value: write.Value, Delete: write.Delete})
	}
	return out
}

// secretVersionRestores splits the secrets that differ from a revision into
// those a retained sealed version restores (the version whose value hash
// matches the revision's) and those it cannot: no hash recorded, the version
// expired or was purged, or the key did not exist at the revision (removing
// it stays a reported difference, since platform-managed keys cannot be
// removed).
func (s *server) secretVersionRestores(ctx context.Context, accountID, appID, scope string, target, current map[string]state.ConfigSecretFingerprint) ([]state.ConfigGuardSecret, []api.ConfigSecretDifference, error) {
	differing := secretDifferences(target, current)
	versions, ok := s.store.(state.SecretVersionStore)
	if !ok {
		return nil, differing, nil
	}
	var restores []state.ConfigGuardSecret
	notRestored := make([]api.ConfigSecretDifference, 0, len(differing))
	for _, diff := range differing {
		want, inTarget := target[diff.Key]
		if !inTarget || want.ValueHash == "" {
			notRestored = append(notRestored, diff)
			continue
		}
		list, err := versions.ListAppSecretVersions(ctx, accountID, appID, scope, diff.Key)
		if err != nil {
			return nil, nil, err
		}
		found := false
		for _, v := range list {
			if v.ValueHash == want.ValueHash {
				restores = append(restores, v.GuardSecret())
				found = true
				break
			}
		}
		if !found {
			notRestored = append(notRestored, diff)
		}
	}
	return restores, notRestored, nil
}

func secretDifferences(target, current map[string]state.ConfigSecretFingerprint) []api.ConfigSecretDifference {
	keys := configguard.SecretsDiffering(target, current)
	out := make([]api.ConfigSecretDifference, 0, len(keys))
	for _, key := range keys {
		out = append(out, api.ConfigSecretDifference{Key: key, TargetVersion: target[key].Version, CurrentVersion: current[key].Version})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}
