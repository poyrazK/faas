// adr: 20261128195037
package state

import (
	"context"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectEnvironmentSecretVersionStore trims the retained earlier values of
// one project environment shared secret (ADR-20261128195037, amendment
// 2026-12-15). The live value is untouched.
type ProjectEnvironmentSecretVersionStore interface {
	// PurgeProjectEnvironmentSecretVersions deletes every retained earlier
	// value of key and returns how many were deleted.
	PurgeProjectEnvironmentSecretVersions(ctx context.Context, accountID, projectID, environmentSlug, key string) (int64, error)
}

var _ ProjectEnvironmentSecretVersionStore = (*PgStore)(nil)
var _ ProjectEnvironmentSecretVersionStore = (*MemStore)(nil)

func (s *PgStore) PurgeProjectEnvironmentSecretVersions(ctx context.Context, accountID, projectID, environmentSlug, key string) (int64, error) {
	account, err := parsePgUUID(accountID)
	if err != nil {
		return 0, ErrNotFound
	}
	project, err := parsePgUUID(projectID)
	if err != nil {
		return 0, ErrNotFound
	}
	n, err := sqlc.New().PurgeProjectEnvironmentSecretKeyVersions(ctx, s.pool, sqlc.PurgeProjectEnvironmentSecretKeyVersionsParams{
		AccountID: account, ProjectID: project, Environment: environmentSlug, Key: key,
	})
	return n, mapErr(err)
}

// PurgeProjectEnvironmentSecretVersions forgets the earlier values MemStore
// remembers for key (it keeps one entry per distinct value, not every
// version), so a value set again afterwards counts as new, as it does once
// Postgres has no retained version of it.
func (m *MemStore) PurgeProjectEnvironmentSecretVersions(_ context.Context, accountID, projectID, environmentSlug, key string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ownedProjectEnvironmentLocked(accountID, projectID, environmentSlug); err != nil {
		return 0, err
	}
	id := projectEnvironmentSecretKey(projectID, environmentSlug, key)
	n := int64(len(m.projectEnvironmentSecretAges[id]))
	delete(m.projectEnvironmentSecretAges, id)
	return n, nil
}
