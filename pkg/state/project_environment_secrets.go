// adr: 1139
package state

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ErrProjectEnvironmentSecretLimit is returned when a new key would exceed the
// plan's ProjectSecretCountMax for one project environment.
var ErrProjectEnvironmentSecretLimit = errors.New("state: project environment secret limit reached")

// ProjectEnvironmentSecret is one sealed secret shared by every service of a
// project environment (ADR-1139). Ciphertext is a single-key age envelope; it
// is set on writes and runtime reads and left empty in listings.
type ProjectEnvironmentSecret struct {
	AccountID, ProjectID, EnvironmentSlug, Key string
	Ciphertext                                 []byte
	Kid, ValueHash                             string
	SecretVersion                              int64
	CreatedAt, UpdatedAt                       time.Time
	// ValueChangedAt is when the value last changed (ADR-20261205144951);
	// zero for a value last written before it.
	ValueChangedAt time.Time
	// Source is empty for a project environment secret and "group:NAME" for
	// a linked secret group's value in a runtime snapshot
	// (ADR-20261130214124).
	Source string
}

// ProjectEnvironmentSecretStore keeps project environment secrets. A set
// creates the key or replaces its value and advances its version; a new key
// fails with ErrProjectEnvironmentSecretLimit once the environment holds max
// keys. A missing project or environment is ErrNotFound.
type ProjectEnvironmentSecretStore interface {
	SetProjectEnvironmentSecret(ctx context.Context, secret ProjectEnvironmentSecret, max int) (ProjectEnvironmentSecret, error)
	DeleteProjectEnvironmentSecret(ctx context.Context, accountID, projectID, environmentSlug, key string) error
	ListProjectEnvironmentSecrets(ctx context.Context, accountID, projectID, environmentSlug string) ([]ProjectEnvironmentSecret, error)
}

func validProjectEnvironmentSecret(secret ProjectEnvironmentSecret, max int) bool {
	return secret.AccountID != "" && secret.ProjectID != "" && secret.EnvironmentSlug != "" &&
		api.ValidateEnvKey(secret.Key) == nil && len(secret.Ciphertext) > 0 &&
		secret.Kid != "" && secret.ValueHash != "" && max > 0
}

func projectEnvironmentSecretKey(projectID, environmentSlug, key string) string {
	return projectID + "\x00" + environmentSlug + "\x00" + key
}

func (m *MemStore) SetProjectEnvironmentSecret(_ context.Context, secret ProjectEnvironmentSecret, max int) (ProjectEnvironmentSecret, error) {
	if !validProjectEnvironmentSecret(secret, max) {
		return ProjectEnvironmentSecret{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	env, err := m.ownedProjectEnvironmentLocked(secret.AccountID, secret.ProjectID, secret.EnvironmentSlug)
	if err != nil {
		return ProjectEnvironmentSecret{}, err
	}
	if !m.secretEncryptionKeyAllowedLocked(secret.Kid) {
		return ProjectEnvironmentSecret{}, ErrConflict
	}
	if m.projectEnvironmentSecrets == nil {
		m.projectEnvironmentSecrets = map[string]ProjectEnvironmentSecret{}
	}
	id := projectEnvironmentSecretKey(secret.ProjectID, secret.EnvironmentSlug, secret.Key)
	now := time.Now().UTC()
	previous, exists := m.projectEnvironmentSecrets[id]
	if exists {
		secret.SecretVersion, secret.CreatedAt = previous.SecretVersion+1, previous.CreatedAt
		changed := sealedValueChanged(previous.ValueHash, secret.ValueHash, previous.Ciphertext, secret.Ciphertext, previous.Kid, secret.Kid)
		switch {
		case !changed:
			secret.ValueChangedAt = previous.ValueChangedAt
		case secret.ValueChangedAt.IsZero() || secret.ValueChangedAt.Equal(previous.ValueChangedAt):
			secret.ValueChangedAt = m.priorProjectEnvironmentSecretAgeLocked(id, secret.ValueHash, now)
		}
		m.rememberProjectEnvironmentSecretAgeLocked(id, previous)
	} else {
		if len(m.projectEnvironmentSecretsLocked(secret.ProjectID, secret.EnvironmentSlug)) >= max {
			return ProjectEnvironmentSecret{}, ErrProjectEnvironmentSecretLimit
		}
		secret.SecretVersion, secret.CreatedAt = 1, now
		if secret.ValueChangedAt.IsZero() {
			// A copy carries its source's time; anything else may be a value
			// the key held before.
			secret.ValueChangedAt = m.priorProjectEnvironmentSecretAgeLocked(id, secret.ValueHash, now)
		}
	}
	secret.UpdatedAt = now
	secret.Ciphertext = append([]byte(nil), secret.Ciphertext...)
	m.projectEnvironmentSecrets[id] = secret
	switch {
	case !exists:
		m.recordProjectEnvironmentSecretChangeLocked(env.ID, secret.Key, "added", now)
	case previous.ValueHash != secret.ValueHash:
		m.recordProjectEnvironmentSecretChangeLocked(env.ID, secret.Key, "rotated", now)
	}
	m.advanceProjectSharedSecretGenerationLocked(secret.ProjectID, secret.EnvironmentSlug)
	m.projectRuntimeChangeLocked(secret.ProjectID, secret.EnvironmentSlug, now)
	listed := secret
	listed.Ciphertext = nil
	return listed, nil
}

func (m *MemStore) DeleteProjectEnvironmentSecret(_ context.Context, accountID, projectID, environmentSlug, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	env, err := m.ownedProjectEnvironmentLocked(accountID, projectID, environmentSlug)
	if err != nil {
		return err
	}
	id := projectEnvironmentSecretKey(projectID, environmentSlug, key)
	secret, ok := m.projectEnvironmentSecrets[id]
	if !ok || secret.AccountID != accountID {
		return ErrNotFound
	}
	now := time.Now().UTC()
	m.rememberProjectEnvironmentSecretAgeLocked(id, secret)
	delete(m.projectEnvironmentSecrets, id)
	m.recordProjectEnvironmentSecretChangeLocked(env.ID, key, "removed", now)
	m.advanceProjectSharedSecretGenerationLocked(projectID, environmentSlug)
	m.projectRuntimeChangeLocked(projectID, environmentSlug, now)
	return nil
}

func (m *MemStore) ListProjectEnvironmentSecrets(_ context.Context, accountID, projectID, environmentSlug string) ([]ProjectEnvironmentSecret, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.projectEnvironmentOwnedLocked(accountID, projectID, environmentSlug); err != nil {
		return nil, err
	}
	secrets := m.projectEnvironmentSecretsLocked(projectID, environmentSlug)
	for i := range secrets {
		secrets[i].Ciphertext = nil
	}
	return secrets, nil
}

func (m *MemStore) projectEnvironmentOwnedLocked(accountID, projectID, environmentSlug string) error {
	_, err := m.ownedProjectEnvironmentLocked(accountID, projectID, environmentSlug)
	return err
}

func (m *MemStore) ownedProjectEnvironmentLocked(accountID, projectID, environmentSlug string) (ProjectEnvironment, error) {
	project, ok := m.projects[projectID]
	if !ok || project.AccountID != accountID {
		return ProjectEnvironment{}, ErrNotFound
	}
	return m.projectEnvironmentBySlugLocked(projectID, environmentSlug)
}

// projectEnvironmentSecretsLocked returns copies, ciphertext included, ordered
// by key.
func (m *MemStore) projectEnvironmentSecretsLocked(projectID, environmentSlug string) []ProjectEnvironmentSecret {
	var out []ProjectEnvironmentSecret
	for _, secret := range m.projectEnvironmentSecrets {
		if secret.ProjectID == projectID && secret.EnvironmentSlug == environmentSlug {
			secret.Ciphertext = append([]byte(nil), secret.Ciphertext...)
			out = append(out, secret)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// projectSecretRekeyRow is the reseal document of one project secret, the
// shape release_secret_project_document builds in Postgres.
type projectSecretRekeyRow struct {
	Key           string    `json:"key"`
	Kid           string    `json:"kid"`
	Ciphertext    []byte    `json:"ciphertext"`
	ValueHash     string    `json:"value_hash"`
	SecretVersion int64     `json:"secret_version"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func projectSecretRekeyRowOf(p ProjectEnvironmentSecret) projectSecretRekeyRow {
	return projectSecretRekeyRow{p.Key, p.Kid, p.Ciphertext, p.ValueHash, p.SecretVersion, p.CreatedAt, p.UpdatedAt}
}

// copyProjectEnvironmentSharedSecretsLocked mirrors CopyProjectEnvironmentSecrets
// for an environment clone.
func (m *MemStore) copyProjectEnvironmentSharedSecretsLocked(clone ProjectEnvironmentClone, target ProjectEnvironment) int {
	at := target.CreatedAt
	copied := 0
	for _, secret := range m.projectEnvironmentSecretsLocked(clone.ProjectID, clone.SourceSlug) {
		if secret.AccountID != clone.AccountID {
			continue
		}
		secret.EnvironmentSlug, secret.CreatedAt, secret.UpdatedAt = clone.TargetSlug, at, at
		if m.projectEnvironmentSecrets == nil {
			m.projectEnvironmentSecrets = map[string]ProjectEnvironmentSecret{}
		}
		m.projectEnvironmentSecrets[projectEnvironmentSecretKey(clone.ProjectID, clone.TargetSlug, secret.Key)] = secret
		m.recordProjectEnvironmentSecretChangeLocked(target.ID, secret.Key, "added", at)
		m.advanceProjectSharedSecretGenerationLocked(clone.ProjectID, clone.TargetSlug)
		copied++
	}
	if copied > 0 {
		m.projectRuntimeChangeLocked(clone.ProjectID, clone.TargetSlug, at)
	}
	// Mirrors CopyProjectEnvironmentSecretGroupLinks (ADR-20261130214124
	// amendment 1).
	m.linkCloneSecretGroupsLocked(clone, m.environmentSecretGroupIDsLocked(clone.AccountID, clone.ProjectID, clone.SourceSlug), at)
	return copied
}

func (m *MemStore) deleteProjectEnvironmentSecretsLocked(projectID, environmentSlug string) {
	for id, secret := range m.projectEnvironmentSecrets {
		if secret.ProjectID == projectID && secret.EnvironmentSlug == environmentSlug {
			delete(m.projectEnvironmentSecrets, id)
		}
	}
	// Mirrors secret_group_links_follow_environment (ADR-20261130214124).
	for id, link := range m.secretGroupLinks {
		if link.Target.Kind == SecretGroupTargetEnvironment && link.Target.ProjectID == projectID &&
			link.Target.EnvironmentSlug == environmentSlug {
			delete(m.secretGroupLinks, id)
		}
	}
}

// dropAppSecretGroupLinksLocked mirrors secret_group_links_follow_app: an
// app's secret group links leave when it is deleted (ADR-20261130214124).
func (m *MemStore) dropAppSecretGroupLinksLocked(appID string) {
	for id, link := range m.secretGroupLinks {
		if link.Target.Kind == SecretGroupTargetApp && link.Target.AppID == appID {
			delete(m.secretGroupLinks, id)
		}
	}
}

// rememberProjectEnvironmentSecretAgeLocked records when the value a key is
// leaving was first set, so the value coming back keeps that time.
func (m *MemStore) rememberProjectEnvironmentSecretAgeLocked(id string, old ProjectEnvironmentSecret) {
	if old.ValueHash == "" {
		return
	}
	if m.projectEnvironmentSecretAges == nil {
		m.projectEnvironmentSecretAges = map[string]map[string]time.Time{}
	}
	if m.projectEnvironmentSecretAges[id] == nil {
		m.projectEnvironmentSecretAges[id] = map[string]time.Time{}
	}
	m.projectEnvironmentSecretAges[id][old.ValueHash] = valueChangedAtOr(old.ValueChangedAt, old.UpdatedAt)
}

func (m *MemStore) priorProjectEnvironmentSecretAgeLocked(id, valueHash string, now time.Time) time.Time {
	if at, ok := m.projectEnvironmentSecretAges[id][valueHash]; ok && valueHash != "" && !at.IsZero() {
		return at
	}
	return now
}
