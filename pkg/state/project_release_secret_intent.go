package state

import (
	"context"
	"time"
)

const releaseSecretIntentScopeSuffix = ":secret-intent"

// ProjectReleaseSecretIntent contains key names and the earliest boundary
// at which the current references and suppressions are known to hold.
type ProjectReleaseSecretIntent struct {
	References, Suppressions map[string]bool
	KnownFrom                time.Time
}

type ProjectReleaseSecretIntentReader interface {
	ReadProjectReleaseSecretIntent(context.Context, ProjectEnvironment, string) (ProjectReleaseSecretIntent, error)
}

const projectReleaseSecretIntentSQL = `
SELECT greatest(h.secret_intent_recording_started_at, e.created_at, a.created_at, stamp.changed_at),
       ARRAY(SELECT r.key FROM app_environment_secret_refs r
             WHERE r.app_id = a.id AND r.environment_id = e.id AND r.account_id = e.account_id AND r.project_id = e.project_id),
       ARRAY(SELECT r.key FROM app_environment_secret_ref_suppressions r
             WHERE r.app_id = a.id AND r.environment_id = e.id AND r.account_id = e.account_id AND r.project_id = e.project_id)
FROM project_environments e
JOIN apps a ON a.id = $4 AND a.account_id = e.account_id AND a.project_id = e.project_id
CROSS JOIN project_environment_secret_history_state h
LEFT JOIN app_runtime_config_scope_changes stamp ON stamp.app_id = a.id AND stamp.scope = e.slug || $5
WHERE e.id = $1 AND e.account_id = $2 AND e.project_id = $3 AND e.slug = $6
  AND h.singleton AND h.secret_intent_recording_started_at IS NOT NULL
  AND a.status <> 'deleted' AND a.deleted_at IS NULL`

func (s *PgStore) ReadProjectReleaseSecretIntent(ctx context.Context, env ProjectEnvironment, appID string) (ProjectReleaseSecretIntent, error) {
	var intent ProjectReleaseSecretIntent
	var refs, suppressions []string
	if err := s.pool.QueryRow(ctx, projectReleaseSecretIntentSQL, env.ID, env.AccountID, env.ProjectID, appID, releaseSecretIntentScopeSuffix, env.Slug).
		Scan(&intent.KnownFrom, &refs, &suppressions); err != nil {
		return ProjectReleaseSecretIntent{}, mapErr(err)
	}
	intent.References = make(map[string]bool, len(refs))
	for _, key := range refs {
		intent.References[key] = true
	}
	intent.Suppressions = make(map[string]bool, len(suppressions))
	for _, key := range suppressions {
		intent.Suppressions[key] = true
	}
	return intent, nil
}

func (m *MemStore) ReadProjectReleaseSecretIntent(_ context.Context, env ProjectEnvironment, appID string) (ProjectReleaseSecretIntent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.projectEnvironments[env.ID]
	app := m.apps[appID]
	if !ok || current.AccountID != env.AccountID || current.ProjectID != env.ProjectID || current.Slug != env.Slug ||
		app.AccountID != env.AccountID || app.ProjectID != env.ProjectID || app.Status == AppDeleted || app.DeletedAt != nil {
		return ProjectReleaseSecretIntent{}, ErrNotFound
	}
	intent := ProjectReleaseSecretIntent{References: map[string]bool{}, Suppressions: map[string]bool{}, KnownFrom: current.CreatedAt}
	for _, at := range []time.Time{app.CreatedAt, m.environmentRuntimeConfigChangedAt[environmentRuntimeKey{appID, env.Slug + releaseSecretIntentScopeSuffix}]} {
		if at.After(intent.KnownFrom) {
			intent.KnownFrom = at
		}
	}
	for key := range m.environmentSecretRefsLocked(appID, env.Slug) {
		intent.References[key] = true
	}
	for _, key := range m.environmentSecretSuppressionsLocked(appID, env.Slug) {
		intent.Suppressions[key] = true
	}
	return intent, nil
}

func (m *MemStore) markEnvironmentSecretIntentChangedLocked(appID, scope string, at time.Time) {
	m.markEnvironmentRuntimeChangedAndSnapshotsLocked(appID, scope, at)
	key := environmentRuntimeKey{appID, scope + releaseSecretIntentScopeSuffix}
	if at.After(m.environmentRuntimeConfigChangedAt[key]) {
		m.environmentRuntimeConfigChangedAt[key] = at
	}
}
