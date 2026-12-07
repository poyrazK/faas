package state

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// SecretGroupReleasePresence contains key names only. Presence at an earlier
// boundary is unknown when the membership history cannot be reconstructed.
type SecretGroupReleasePresence struct {
	Keys      map[string]bool
	KnownFrom time.Time
}

type SecretGroupReleasePresenceReader interface {
	ReadSecretGroupReleasePresence(ctx context.Context, env ProjectEnvironment, appID, scope string) (SecretGroupReleasePresence, error)
}

func (s *PgStore) ReadSecretGroupReleasePresence(ctx context.Context, env ProjectEnvironment, appID, scope string) (SecretGroupReleasePresence, error) {
	row, err := sqlc.New().ReadSecretGroupReleasePresence(ctx, s.pool, sqlc.ReadSecretGroupReleasePresenceParams{
		AccountID: mustPgUUID(env.AccountID), ProjectID: mustPgUUID(env.ProjectID), EnvironmentID: mustPgUUID(env.ID),
		AppID: mustPgUUID(appID), Scope: SecretGroupAppScope(scope),
	})
	if err != nil {
		return SecretGroupReleasePresence{}, mapErr(err)
	}
	keys := make(map[string]bool, len(row.Keys))
	for _, key := range row.Keys {
		keys[key] = true
	}
	return SecretGroupReleasePresence{Keys: keys, KnownFrom: row.KnownFrom.Time.UTC()}, nil
}

func (m *MemStore) ReadSecretGroupReleasePresence(_ context.Context, env ProjectEnvironment, appID, scope string) (SecretGroupReleasePresence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.projectEnvironments[env.ID]
	app := m.apps[appID]
	if !ok || current.AccountID != env.AccountID || current.ProjectID != env.ProjectID || current.Slug != env.Slug ||
		app.AccountID != env.AccountID || app.ProjectID != env.ProjectID || app.Status == AppDeleted ||
		app.DeletedAt != nil || app.PreviewOfSlug != "" {
		return SecretGroupReleasePresence{}, ErrNotFound
	}
	environmentTarget := SecretGroupLinkTarget{Kind: SecretGroupTargetEnvironment, ProjectID: current.ProjectID, EnvironmentSlug: current.Slug}
	appTarget := SecretGroupLinkTarget{Kind: SecretGroupTargetApp, AppID: appID, Scope: SecretGroupAppScope(scope)}
	knownFrom := current.CreatedAt
	for _, at := range []time.Time{app.CreatedAt, m.secretGroupPresenceChangedAt[environmentTarget], m.secretGroupPresenceChangedAt[appTarget]} {
		if at.After(knownFrom) {
			knownFrom = at
		}
	}
	groups := make(map[string]bool)
	for _, link := range m.secretGroupLinks {
		if link.AccountID == env.AccountID && (link.Target == environmentTarget || link.Target == appTarget) &&
			m.secretGroups[link.GroupID].AccountID == env.AccountID {
			groups[link.GroupID] = true
		}
	}
	keys := make(map[string]bool)
	for _, value := range m.secretGroupValues {
		if value.AccountID == env.AccountID && groups[value.GroupID] {
			keys[value.Key] = true
		}
	}
	return SecretGroupReleasePresence{Keys: keys, KnownFrom: knownFrom.UTC()}, nil
}
