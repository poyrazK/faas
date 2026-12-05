package state

import "context"

// ProjectReleaseEffectiveConfigPinReader exposes pin presence without reading
// the values. A pin without an as-of boundary cannot be substituted for a
// saved workload revision at either end of a historical comparison.
type ProjectReleaseEffectiveConfigPinReader interface {
	ProjectReleasePinnedDeploymentInputs(ctx context.Context, accountID, projectID string, deploymentIDs []string) (map[string]bool, error)
}

func (m *MemStore) ProjectReleasePinnedDeploymentInputs(_ context.Context, accountID, projectID string, deploymentIDs []string) (map[string]bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pins := map[string]bool{}
	for _, id := range deploymentIDs {
		deployment, ok := m.deployments[id]
		if !ok {
			continue
		}
		app := m.apps[deployment.AppID]
		if app.AccountID != accountID || app.ProjectID != projectID {
			continue
		}
		_, envPinned := m.releaseEnvironmentPins[id]
		_, secretPinned := m.releaseSecretPins[id]
		pins[id] = envPinned || secretPinned
	}
	return pins, nil
}

func (s *PgStore) ProjectReleasePinnedDeploymentInputs(ctx context.Context, accountID, projectID string, deploymentIDs []string) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `
SELECT d.id::text, (env.deployment_id IS NOT NULL OR secrets.deployment_id IS NOT NULL)
FROM unnest($3::text[]) AS requested(id)
JOIN deployments d ON d.id = requested.id::uuid
JOIN apps a ON a.id = d.app_id AND a.account_id = $1 AND a.project_id = $2
LEFT JOIN deployment_release_env_snapshots env ON env.deployment_id = d.id
LEFT JOIN deployment_release_secret_snapshots secrets ON secrets.deployment_id = d.id`, accountID, projectID, deploymentIDs)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	pins := map[string]bool{}
	for rows.Next() {
		var id string
		var pinned bool
		if err := rows.Scan(&id, &pinned); err != nil {
			return nil, mapErr(err)
		}
		pins[id] = pinned
	}
	return pins, mapErr(rows.Err())
}
