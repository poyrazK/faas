package state

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type ProjectEnvironmentSecretReleaseSummaryReader interface {
	ProjectEnvironmentSecretReleaseSummary(ctx context.Context, env ProjectEnvironment, after, through time.Time) (api.ProjectReleaseSealedVariableSummary, error)
}

type sealedVariableActivity struct {
	api.ProjectReleaseSealedVariableActivity
	latestID                      string
	latestAddition, latestRemoval time.Time
}

func (a *sealedVariableActivity) record(change api.ProjectReleaseSealedVariableChange) {
	switch change.Operation {
	case "added":
		a.Additions++
		if change.RecordedAt.After(a.latestAddition) {
			a.latestAddition = change.RecordedAt
		}
	case "rotated":
		a.Rotations++
	case "removed":
		a.Removals++
		if change.RecordedAt.After(a.latestRemoval) {
			a.latestRemoval = change.RecordedAt
		}
	}
	if secretChangePrecedes(a.LatestRecordedAt, a.latestID, change.RecordedAt, change.ID) {
		a.LatestRecordedAt, a.LatestOperation, a.latestID = change.RecordedAt, change.Operation, change.ID
	}
}

func (a sealedVariableActivity) item(coverage api.ProjectReleaseImpactEvidence) api.ProjectReleaseSealedVariableActivity {
	if coverage != api.ProjectReleaseImpactComplete {
		return a.ProjectReleaseSealedVariableActivity
	}
	switch a.Additions - a.Removals {
	case 1:
		a.Lifecycle = "added"
	case -1:
		a.Lifecycle = "removed"
	case 0:
		// Presence at the end follows the last addition or removal. When
		// both share a timestamp the journal UUID cannot prove their order.
		if a.latestAddition.Before(a.latestRemoval) {
			a.Lifecycle = "added_then_removed"
		} else if a.latestRemoval.Before(a.latestAddition) {
			a.Lifecycle = "removed_then_added"
		}
	}
	return a.ProjectReleaseSealedVariableActivity
}

func newSealedVariableSummary(after, started time.Time) api.ProjectReleaseSealedVariableSummary {
	started = started.UTC()
	summary := api.ProjectReleaseSealedVariableSummary{
		Coverage: api.ProjectReleaseImpactComplete, RecordingStartedAt: &started,
		Items: []api.ProjectReleaseSealedVariableActivity{},
	}
	if after.Before(started) {
		summary.Coverage = api.ProjectReleaseImpactPartial
	}
	return summary
}

func (m *MemStore) ProjectEnvironmentSecretReleaseSummary(_ context.Context, env ProjectEnvironment, after, through time.Time) (api.ProjectReleaseSealedVariableSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.projectEnvironments[env.ID]
	if !ok || current.AccountID != env.AccountID || current.ProjectID != env.ProjectID {
		return api.ProjectReleaseSealedVariableSummary{}, ErrNotFound
	}
	summary := newSealedVariableSummary(after, current.CreatedAt)
	byKey := make(map[string]*sealedVariableActivity)
	for _, change := range m.projectEnvironmentSecretChanges[env.ID] {
		if !change.RecordedAt.After(after) || change.RecordedAt.After(through) {
			continue
		}
		activity := byKey[change.Key]
		if activity == nil {
			activity = &sealedVariableActivity{}
			activity.Key = change.Key
			byKey[change.Key] = activity
		}
		activity.record(change)
	}
	for _, activity := range byKey {
		summary.Items = append(summary.Items, activity.item(summary.Coverage))
	}
	slices.SortFunc(summary.Items, func(a, b api.ProjectReleaseSealedVariableActivity) int {
		return cmp.Or(b.LatestRecordedAt.Compare(a.LatestRecordedAt), cmp.Compare(a.Key, b.Key))
	})
	summary.KeyCount = int64(len(summary.Items))
	summary.Items = summary.Items[:min(len(summary.Items), api.ProjectReleaseSealedVariableSummaryMaxKeys)]
	return summary, nil
}

const projectEnvironmentSecretReleaseSummarySQL = `
SELECT greatest(h.recording_started_at, e.created_at), a.key,
       coalesce(a.additions, 0), coalesce(a.rotations, 0), coalesce(a.removals, 0),
       a.latest_at, a.latest_addition, a.latest_removal, latest.operation, coalesce(a.key_count, 0)
FROM project_environments e
CROSS JOIN project_environment_secret_history_state h
LEFT JOIN LATERAL (
	SELECT key, count(*) FILTER (WHERE operation = 'added') AS additions,
	       count(*) FILTER (WHERE operation = 'rotated') AS rotations,
	       count(*) FILTER (WHERE operation = 'removed') AS removals,
	       max(recorded_at) AS latest_at,
	       max(recorded_at) FILTER (WHERE operation = 'added') AS latest_addition,
	       max(recorded_at) FILTER (WHERE operation = 'removed') AS latest_removal,
	       count(*) OVER () AS key_count
	FROM project_environment_secret_changes
	WHERE environment_id = e.id AND recorded_at > $4 AND recorded_at <= $5
	GROUP BY key
	ORDER BY latest_at DESC, key COLLATE "C"
	LIMIT $6
) a ON true
LEFT JOIN LATERAL (
	SELECT operation FROM project_environment_secret_changes
	WHERE environment_id = e.id AND recorded_at = a.latest_at AND key = a.key
	ORDER BY id DESC LIMIT 1
) latest ON true
WHERE e.account_id = $1 AND e.project_id = $2 AND e.id = $3 AND h.singleton
ORDER BY a.latest_at DESC, a.key COLLATE "C"`

func (s *PgStore) ProjectEnvironmentSecretReleaseSummary(ctx context.Context, env ProjectEnvironment, after, through time.Time) (api.ProjectReleaseSealedVariableSummary, error) {
	rows, err := s.pool.Query(ctx, projectEnvironmentSecretReleaseSummarySQL,
		env.AccountID, env.ProjectID, env.ID, after, through, api.ProjectReleaseSealedVariableSummaryMaxKeys)
	if err != nil {
		return api.ProjectReleaseSealedVariableSummary{}, mapErr(err)
	}
	defer rows.Close()
	var summary api.ProjectReleaseSealedVariableSummary
	for rows.Next() {
		var activity sealedVariableActivity
		var startedAt time.Time
		var key, operation *string
		var latestAt, latestAddition, latestRemoval *time.Time
		var keyCount int64
		if err := rows.Scan(&startedAt, &key, &activity.Additions, &activity.Rotations, &activity.Removals,
			&latestAt, &latestAddition, &latestRemoval, &operation, &keyCount); err != nil {
			return api.ProjectReleaseSealedVariableSummary{}, err
		}
		if summary.RecordingStartedAt == nil {
			summary = newSealedVariableSummary(after, startedAt)
			summary.KeyCount = keyCount
		}
		if key == nil {
			continue
		}
		activity.Key, activity.LatestOperation, activity.LatestRecordedAt = *key, *operation, latestAt.UTC()
		if latestAddition != nil {
			activity.latestAddition = *latestAddition
		}
		if latestRemoval != nil {
			activity.latestRemoval = *latestRemoval
		}
		summary.Items = append(summary.Items, activity.item(summary.Coverage))
	}
	if err := rows.Err(); err != nil {
		return api.ProjectReleaseSealedVariableSummary{}, err
	}
	if summary.RecordingStartedAt == nil {
		return api.ProjectReleaseSealedVariableSummary{}, ErrNotFound
	}
	return summary, nil
}
