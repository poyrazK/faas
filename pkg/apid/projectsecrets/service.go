// Package projectsecrets is apid's surface for secrets shared by every
// service of a project environment (ADR-1139): list, set, rotate, delete and
// purge a key's retained earlier values.
// Values are write-only; responses carry metadata only.
//
// adr: 1139
package projectsecrets

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Sealed is one value sealed for the fleet: a single-key age envelope, the
// recipient that sealed it and the value's HMAC fingerprint.
type Sealed struct {
	Ciphertext     []byte
	Kid, ValueHash string
}

// Host is what the project secrets surface needs from apid.
type Host interface {
	Store() state.Store
	EmitAudit(ctx context.Context, kind string, accountID *string, data map[string]any)
	// Seal seals key's value, or returns the problem to answer with (sealing
	// unavailable, value over maxBytes).
	Seal(accountID, key, value string, maxBytes int) (Sealed, *api.Problem)
}

// ProtectedConfigGuard is the optional Host seam that refuses a value write
// into a protected project environment (ADR-20261019071733 amendment 11).
type ProtectedConfigGuard interface {
	ProtectedConfigProblem(ctx context.Context, accountID, projectID, environment string) *api.Problem
}

// SealedKeyGate is the optional Host seam that refuses a sealed value under a
// new key the platform cannot deliver yet (ADR-20261128195037). exists
// reports whether the key already holds a value.
type SealedKeyGate interface {
	SealedKeyProblem(ctx context.Context, exists func(context.Context) (bool, error), key string) *api.Problem
}

// SyncedKeyGuard is the optional Host seam that refuses a hand edit of a key
// a secret sync owns in the environment (ADR-20261218082208 §4).
type SyncedKeyGuard interface {
	SyncedKeyProblem(ctx context.Context, environmentID, key string) *api.Problem
}

// SyncedKeyLister is the optional Host seam that names the keys secret
// syncs own in an environment, each with its sync's source, for list's
// synced_by.
type SyncedKeyLister interface {
	SyncedKeys(ctx context.Context, environmentID string) map[string]string
}

// syncedKeyProblem asks the SyncedKeyGuard, if the Host has one.
func (s Service) syncedKeyProblem(ctx context.Context, environment state.ProjectEnvironment, key string) *api.Problem {
	if guard, ok := s.Host.(SyncedKeyGuard); ok {
		return guard.SyncedKeyProblem(ctx, environment.ID, key)
	}
	return nil
}

// Service is the project secrets surface.
type Service struct{ Host Host }

// maxBodyBytes bounds a write body: the largest plan value plus JSON framing.
const maxBodyBytes = 64 << 10

func (s Service) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	secrets, project, environment, ok := s.load(w, r, acct)
	if !ok {
		return
	}
	rows, err := secrets.ListProjectEnvironmentSecrets(r.Context(), acct.ID, project.ID, environment.Slug)
	if err != nil {
		writeStoreProblem(w, err, project.Slug, environment.Slug)
		return
	}
	var synced map[string]string
	if lister, ok := s.Host.(SyncedKeyLister); ok {
		synced = lister.SyncedKeys(r.Context(), environment.ID)
	}
	out := make([]api.ProjectEnvironmentSharedSecret, 0, len(rows))
	for _, row := range rows {
		item := s.toAPI(row)
		item.SyncedBy = synced[row.Key]
		out = append(out, item)
	}
	httpkit.WriteJSON(w, http.StatusOK, api.ProjectEnvironmentSharedSecretsResponse{
		ProjectSlug: project.Slug, Environment: environment.Slug, Secrets: out,
		Limit: api.MustLimitsFor(acct.Plan).ProjectSecretCountMax,
	})
}

// Set creates the key or replaces its value.
func (s Service) Set(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.write(w, r, acct, false)
}

// Rotate replaces an existing key's value; an unknown key is 404.
func (s Service) Rotate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.write(w, r, acct, true)
}

func (s Service) write(w http.ResponseWriter, r *http.Request, acct state.Account, rotate bool) {
	key := r.PathValue("key")
	if problem := validKey(key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var req api.SetProjectEnvironmentSharedSecretRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBodyBytes) {
		return
	}
	if req.Value == "" {
		api.WriteProblem(w, api.ErrValidation("value is required"))
		return
	}
	secrets, project, environment, ok := s.load(w, r, acct)
	if !ok {
		return
	}
	if rotate && !s.exists(w, r, secrets, acct, project, environment, key) {
		return
	}
	if problem := s.syncedKeyProblem(r.Context(), environment, key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// Setting a value in a protected environment other than production goes
	// through an approved plan or promotion; rotating stays open for incident
	// response (ADR-20261019071733 amendment 11).
	if guard, ok := s.Host.(ProtectedConfigGuard); ok && !rotate {
		if problem := guard.ProtectedConfigProblem(r.Context(), project.AccountID, project.ID, environment.Slug); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	if gate, ok := s.Host.(SealedKeyGate); ok && !rotate {
		exists := func(ctx context.Context) (bool, error) {
			return keyExists(ctx, secrets, acct, project, environment, key)
		}
		if problem := gate.SealedKeyProblem(r.Context(), exists, key); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	limits := api.MustLimitsFor(acct.Plan)
	sealed, problem := s.Host.Seal(acct.ID, key, req.Value, limits.SecretValueMaxBytes)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	stored, err := secrets.SetProjectEnvironmentSecret(r.Context(), state.ProjectEnvironmentSecret{
		AccountID: acct.ID, ProjectID: project.ID, EnvironmentSlug: environment.Slug, Key: key,
		Ciphertext: sealed.Ciphertext, Kid: sealed.Kid, ValueHash: sealed.ValueHash,
	}, limits.ProjectSecretCountMax)
	if errors.Is(err, state.ErrProjectEnvironmentSecretLimit) {
		api.WriteProblem(w, api.ErrPlanLimitProjectSecrets(limits, limits.ProjectSecretCountMax))
		return
	}
	if err != nil {
		writeStoreProblem(w, err, project.Slug, environment.Slug)
		return
	}
	kind := "project.secret.set"
	if rotate {
		kind = "project.secret.rotated"
	}
	s.audit(r.Context(), kind, acct, project, environment, map[string]any{"key": key, "version": stored.SecretVersion, "kid": stored.Kid})
	httpkit.WriteJSON(w, http.StatusOK, api.ProjectEnvironmentSharedSecretResponse{
		ProjectSlug: project.Slug, Environment: environment.Slug, Secret: s.toAPI(stored),
	})
}

func (s Service) Delete(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key := r.PathValue("key")
	if problem := api.ValidateSecretKey(key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	secrets, project, environment, ok := s.load(w, r, acct)
	if !ok {
		return
	}
	if problem := s.syncedKeyProblem(r.Context(), environment, key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	err := secrets.DeleteProjectEnvironmentSecret(r.Context(), acct.ID, project.ID, environment.Slug, key)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, secretNotFound(project.Slug, environment.Slug, key))
		return
	}
	if err != nil {
		writeStoreProblem(w, err, project.Slug, environment.Slug)
		return
	}
	s.audit(r.Context(), "project.secret.deleted", acct, project, environment, map[string]any{"key": key})
	w.WriteHeader(http.StatusNoContent)
}

// PurgeHistory serves DELETE …/secrets/{key}/versions (ADR-20261128195037,
// amendment 2026-12-15): it destroys every retained earlier value of a shared
// key and keeps the current one, so a leaked value goes without unsetting a
// key the environment's services still read. A key already unset is purged
// too: its retained values outlive it.
func (s Service) PurgeHistory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key := r.PathValue("key")
	if problem := api.ValidateSecretKey(key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	_, project, environment, ok := s.load(w, r, acct)
	if !ok {
		return
	}
	versions, ok := s.Host.Store().(state.ProjectEnvironmentSecretVersionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("secret history is unavailable"))
		return
	}
	purged, err := versions.PurgeProjectEnvironmentSecretVersions(r.Context(), acct.ID, project.ID, environment.Slug, key)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not purge the key's retained versions; retry"))
		return
	}
	s.audit(r.Context(), "project.secret.history_purged", acct, project, environment, map[string]any{"key": key, "versions": purged})
	httpkit.WriteJSON(w, http.StatusOK, api.SecretHistoryPurgeResponse{
		Project: project.Slug, Environment: environment.Slug, Key: key, Purged: purged,
	})
}

func (s Service) load(w http.ResponseWriter, r *http.Request, acct state.Account) (state.ProjectEnvironmentSecretStore, state.Project, state.ProjectEnvironment, bool) {
	store := s.Host.Store()
	secrets, ok := store.(state.ProjectEnvironmentSecretStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("project environment secrets are unavailable"))
		return nil, state.Project{}, state.ProjectEnvironment{}, false
	}
	projectSlug, environmentSlug := r.PathValue("slug"), r.PathValue("environment")
	project, err := store.ProjectBySlug(r.Context(), acct.ID, projectSlug)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Project not found", "no project exists with slug "+projectSlug))
		return nil, state.Project{}, state.ProjectEnvironment{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load project"))
		return nil, state.Project{}, state.ProjectEnvironment{}, false
	}
	environment, err := store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, environmentSlug)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, environmentNotFound(project.Slug, environmentSlug))
		return nil, state.Project{}, state.ProjectEnvironment{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load project environment"))
		return nil, state.Project{}, state.ProjectEnvironment{}, false
	}
	return secrets, project, environment, true
}

func (s Service) exists(w http.ResponseWriter, r *http.Request, secrets state.ProjectEnvironmentSecretStore, acct state.Account, project state.Project, environment state.ProjectEnvironment, key string) bool {
	found, err := keyExists(r.Context(), secrets, acct, project, environment, key)
	if err != nil {
		writeStoreProblem(w, err, project.Slug, environment.Slug)
		return false
	}
	if !found {
		api.WriteProblem(w, secretNotFound(project.Slug, environment.Slug, key))
	}
	return found
}

func keyExists(ctx context.Context, secrets state.ProjectEnvironmentSecretStore, acct state.Account, project state.Project, environment state.ProjectEnvironment, key string) (bool, error) {
	rows, err := secrets.ListProjectEnvironmentSecrets(ctx, acct.ID, project.ID, environment.Slug)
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

func (s Service) audit(ctx context.Context, kind string, acct state.Account, project state.Project, environment state.ProjectEnvironment, data map[string]any) {
	data["project_id"], data["project_slug"] = project.ID, project.Slug
	data["environment_id"], data["environment_slug"] = environment.ID, environment.Slug
	s.Host.EmitAudit(ctx, kind, &acct.ID, data)
}

// validKey is the app secret key rule plus the platform identity names, which
// a shared value must never shadow.
func validKey(key string) *api.Problem {
	if problem := api.ValidateSecretKey(key); problem != nil {
		return problem
	}
	if api.IsPlatformIdentityEnvKey(key) {
		return api.ErrSecretInvalidKey(key + " is reserved for platform identity")
	}
	return nil
}

// valueHashDisplayer re-keys a stored fingerprint per owner, so responses
// cannot be compared across tenants (bug hunt 2026-10-28 H37).
type valueHashDisplayer interface {
	DisplayValueHash(ownerID, stored string) string
}

func (s Service) toAPI(secret state.ProjectEnvironmentSecret) api.ProjectEnvironmentSharedSecret {
	hash := secret.ValueHash
	if d, ok := s.Host.(valueHashDisplayer); ok {
		hash = d.DisplayValueHash(secret.AccountID, hash)
	}
	return api.ProjectEnvironmentSharedSecret{
		Key: secret.Key, Version: secret.SecretVersion, Kid: secret.Kid, ValueHash: hash,
		CreatedAt: secret.CreatedAt.UTC().Format(time.RFC3339Nano), UpdatedAt: secret.UpdatedAt.UTC().Format(time.RFC3339Nano),
		ValueChangedAt: api.SecretValueChangedAt(secret.ValueChangedAt, secret.UpdatedAt),
	}
}

func writeStoreProblem(w http.ResponseWriter, err error, projectSlug, environmentSlug string) {
	switch {
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, environmentNotFound(projectSlug, environmentSlug))
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Secret could not be stored",
			"the sealing key is being retired; retry in a few seconds"))
	default:
		api.WriteProblem(w, api.ErrCapacity("could not store project environment secret"))
	}
}

func environmentNotFound(projectSlug, environmentSlug string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound,
		"Project environment not found", "no environment "+environmentSlug+" exists in project "+projectSlug)
}

func secretNotFound(projectSlug, environmentSlug, key string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound,
		"Project secret not found", "no secret "+key+" exists in environment "+environmentSlug+" of project "+projectSlug)
}
