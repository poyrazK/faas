package state

import (
	"context"
	"maps"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
)

type ProjectEnvironmentSecretReleaseHistoryReader interface {
	ListProjectEnvironmentSecretChanges(ctx context.Context, env ProjectEnvironment, after, through time.Time, before cursor.Key, limit int) (time.Time, []api.ProjectReleaseSealedVariableChange, error)
}

// ProjectEnvironmentSealedPresence contains only key names at the two
// boundaries. A boundary predating the journal has unknown presence.
type ProjectEnvironmentSealedPresence struct {
	Before, After           map[string]bool
	BeforeKnown, AfterKnown bool
}

type ProjectEnvironmentSealedPresenceReader interface {
	ProjectEnvironmentSealedPresence(context.Context, ProjectEnvironment, time.Time, time.Time) (ProjectEnvironmentSealedPresence, error)
}

func (m *MemStore) ProjectEnvironmentSealedPresence(_ context.Context, env ProjectEnvironment, from, through time.Time) (ProjectEnvironmentSealedPresence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.projectEnvironments[env.ID]
	if !ok || current.AccountID != env.AccountID || current.ProjectID != env.ProjectID || current.Slug != env.Slug {
		return ProjectEnvironmentSealedPresence{}, ErrNotFound
	}
	keys := make(map[string]bool)
	for _, secret := range m.projectEnvironmentSecretsLocked(env.ProjectID, env.Slug) {
		if secret.AccountID == env.AccountID {
			keys[secret.Key] = true
		}
	}
	at := func(boundary time.Time) map[string]bool {
		present := maps.Clone(keys)
		first := make(map[string]time.Time)
		for _, change := range m.projectEnvironmentSecretChanges[env.ID] {
			if !change.RecordedAt.After(boundary) || change.Operation == "rotated" {
				continue
			}
			prior, seen := first[change.Key]
			if !seen || change.RecordedAt.Before(prior) || change.RecordedAt.Equal(prior) && change.Operation == "removed" {
				first[change.Key] = change.RecordedAt
				if change.Operation == "removed" {
					present[change.Key] = true
				} else {
					delete(present, change.Key)
				}
			}
		}
		return present
	}
	return ProjectEnvironmentSealedPresence{
		Before: at(from), After: at(through),
		BeforeKnown: !from.Before(current.CreatedAt), AfterKnown: !through.Before(current.CreatedAt),
	}, nil
}

// Work backward from each boundary's first later addition or removal. With
// no such change, the key's current presence also held at the boundary.
// A removal tied with an addition makes the key conservatively opaque.
const projectEnvironmentSealedPresenceSQL = `
WITH scope AS (
	SELECT e.id, e.account_id, e.project_id, e.slug, greatest(e.created_at, h.recording_started_at) AS recording_started_at
	FROM project_environments e CROSS JOIN project_environment_secret_history_state h
	WHERE e.account_id = $1 AND e.project_id = $2 AND e.id = $3 AND h.singleton
), current_keys AS (
	SELECT s.key FROM project_environment_secrets s JOIN scope e
	  ON s.account_id = e.account_id AND s.project_id = e.project_id AND s.environment_slug = e.slug
)
SELECT boundary.cutoff >= e.recording_started_at, ARRAY(
	SELECT coalesce(first_change.key, current_keys.key)
	FROM (
		SELECT DISTINCT ON (key) key, operation
		FROM project_environment_secret_changes
		WHERE environment_id = e.id AND recorded_at > boundary.cutoff AND operation IN ('added', 'removed')
		ORDER BY key, recorded_at, operation DESC
	) first_change
	FULL JOIN current_keys USING (key)
	WHERE coalesce(first_change.operation = 'removed', current_keys.key IS NOT NULL)
)
FROM scope e CROSS JOIN (VALUES (1, $4::timestamptz), (2, $5::timestamptz)) boundary(position, cutoff)
ORDER BY boundary.position`

func (s *PgStore) ProjectEnvironmentSealedPresence(ctx context.Context, env ProjectEnvironment, from, through time.Time) (ProjectEnvironmentSealedPresence, error) {
	rows, err := s.pool.Query(ctx, projectEnvironmentSealedPresenceSQL, env.AccountID, env.ProjectID, env.ID, from, through)
	if err != nil {
		return ProjectEnvironmentSealedPresence{}, mapErr(err)
	}
	defer rows.Close()
	var out ProjectEnvironmentSealedPresence
	for _, boundary := range []struct {
		known *bool
		keys  *map[string]bool
	}{{&out.BeforeKnown, &out.Before}, {&out.AfterKnown, &out.After}} {
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return ProjectEnvironmentSealedPresence{}, mapErr(err)
			}
			return ProjectEnvironmentSealedPresence{}, ErrNotFound
		}
		var keys []string
		if err := rows.Scan(boundary.known, &keys); err != nil {
			return ProjectEnvironmentSealedPresence{}, mapErr(err)
		}
		*boundary.keys = make(map[string]bool, len(keys))
		for _, key := range keys {
			(*boundary.keys)[key] = true
		}
	}
	return out, mapErr(rows.Err())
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
