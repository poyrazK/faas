package state

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
)

type ProjectEnvironmentSecretReleaseHistoryReader interface {
	ListProjectEnvironmentSecretChanges(ctx context.Context, env ProjectEnvironment, after, through time.Time, before cursor.Key, limit int) (time.Time, []api.ProjectReleaseSealedVariableChange, error)
}

func (m *MemStore) recordProjectEnvironmentSecretChangeLocked(envID, key, operation string, at time.Time) {
	if m.projectEnvironmentSecretChanges == nil {
		m.projectEnvironmentSecretChanges = map[string][]api.ProjectReleaseSealedVariableChange{}
	}
	m.projectEnvironmentSecretChanges[envID] = append(m.projectEnvironmentSecretChanges[envID], api.ProjectReleaseSealedVariableChange{
		ID: uuid.NewString(), Key: key, Operation: operation, RecordedAt: at.UTC(),
	})
}

func (m *MemStore) ListProjectEnvironmentSecretChanges(_ context.Context, env ProjectEnvironment, after, through time.Time, before cursor.Key, limit int) (time.Time, []api.ProjectReleaseSealedVariableChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.projectEnvironments[env.ID]
	if !ok || current.AccountID != env.AccountID || current.ProjectID != env.ProjectID {
		return time.Time{}, nil, ErrNotFound
	}
	var changes []api.ProjectReleaseSealedVariableChange
	for _, change := range m.projectEnvironmentSecretChanges[env.ID] {
		if !change.RecordedAt.After(after) || change.RecordedAt.After(through) {
			continue
		}
		if !before.IsZero() && !secretChangePrecedes(change.RecordedAt, change.ID, before.CreatedAt, before.ID) {
			continue
		}
		changes = append(changes, change)
	}
	sort.Slice(changes, func(i, j int) bool {
		return secretChangePrecedes(changes[j].RecordedAt, changes[j].ID, changes[i].RecordedAt, changes[i].ID)
	})
	return current.CreatedAt.UTC(), changes[:min(len(changes), limit)], nil
}

func secretChangePrecedes(at time.Time, id string, otherAt time.Time, otherID string) bool {
	return at.Before(otherAt) || at.Equal(otherAt) && id < otherID
}

const projectEnvironmentSecretReleaseHistorySQL = `
SELECT greatest(h.recording_started_at, e.created_at), c.id, c.key, c.operation, c.recorded_at
FROM project_environments e
CROSS JOIN project_environment_secret_history_state h
LEFT JOIN LATERAL (
	SELECT id, key, operation, recorded_at
	FROM project_environment_secret_changes
	WHERE environment_id = e.id AND recorded_at > $4 AND recorded_at <= $5
	  AND ($6::timestamptz IS NULL OR (recorded_at, id) < ($6, $7::uuid))
	ORDER BY recorded_at DESC, id DESC LIMIT $8
) c ON true
WHERE e.account_id = $1 AND e.project_id = $2 AND e.id = $3 AND h.singleton
ORDER BY c.recorded_at DESC, c.id DESC`

func (s *PgStore) ListProjectEnvironmentSecretChanges(ctx context.Context, env ProjectEnvironment, after, through time.Time, before cursor.Key, limit int) (time.Time, []api.ProjectReleaseSealedVariableChange, error) {
	var beforeAt *time.Time
	var beforeID *string
	if !before.IsZero() {
		beforeAt, beforeID = &before.CreatedAt, &before.ID
	}
	rows, err := s.pool.Query(ctx, projectEnvironmentSecretReleaseHistorySQL, env.AccountID, env.ProjectID, env.ID,
		after, through, beforeAt, beforeID, limit)
	if err != nil {
		return time.Time{}, nil, mapErr(err)
	}
	defer rows.Close()
	var startedAt time.Time
	var changes []api.ProjectReleaseSealedVariableChange
	for rows.Next() {
		var id, key, operation *string
		var recordedAt *time.Time
		if err := rows.Scan(&startedAt, &id, &key, &operation, &recordedAt); err != nil {
			return time.Time{}, nil, mapErr(err)
		}
		if id != nil {
			changes = append(changes, api.ProjectReleaseSealedVariableChange{
				ID: *id, Key: *key, Operation: *operation, RecordedAt: recordedAt.UTC(),
			})
		}
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, nil, mapErr(err)
	}
	if startedAt.IsZero() {
		return time.Time{}, nil, ErrNotFound
	}
	return startedAt.UTC(), changes, nil
}
