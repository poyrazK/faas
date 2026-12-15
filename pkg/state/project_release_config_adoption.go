package state

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type ProjectReleaseConfigAdoptionReader interface {
	ProjectReleaseConfigAdoption(ctx context.Context, accountID, projectID, environment, releaseID string) (api.ProjectReleaseConfigAdoption, error)
}

func (m *MemStore) ProjectReleaseConfigAdoption(_ context.Context, accountID, projectID, environment, releaseID string) (api.ProjectReleaseConfigAdoption, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock().UTC()
	result := api.ProjectReleaseConfigAdoption{
		Status: api.ProjectReleaseConfigAdoptionInactive, ObservedAt: &now,
		Workloads: []api.ProjectReleaseConfigAdoptionWorkload{},
	}
	env, err := m.ownedProjectEnvironmentLocked(accountID, projectID, environment)
	if err != nil {
		return result, err
	}
	release, ok := m.projectReleaseSets[m.activeProjectReleaseSets[releaseKey(projectID, environment)]]
	if !ok || !release.Active || release.ID != releaseID || release.AccountID != accountID {
		return result, nil
	}
	result.Status = api.ProjectReleaseConfigAdoptionObserved
	configs := m.projectEnvironmentConfigs[projectEnvironmentConfigKey(projectID, env.Slug)]
	var latest ProjectEnvironmentConfig
	if len(configs) != 0 {
		latest = configs[len(configs)-1]
	}
	positions := make(map[string]int, len(release.Members))
	counts := make([]map[int64]int64, 0, len(release.Members))
	for _, member := range release.Members {
		app, deployment := m.apps[member.AppID], m.deployments[member.DeploymentID]
		if app.AccountID != accountID || app.ProjectID != projectID || app.Status == AppDeleted || app.DeletedAt != nil ||
			deployment.AppID != app.ID || deployment.DeletedAt != nil {
			continue
		}
		positions[member.DeploymentID] = len(result.Workloads)
		counts = append(counts, map[int64]int64{})
		result.Workloads = append(result.Workloads, api.ProjectReleaseConfigAdoptionWorkload{
			AppID: app.ID, AppSlug: app.Slug, DeploymentID: deployment.ID,
			Versions: []api.ProjectReleaseConfigAdoptionVersion{},
		})
	}
	for _, instance := range m.instances {
		pos, exists := positions[instance.DeploymentID]
		if !exists || instance.AppID != result.Workloads[pos].AppID || instance.State != string(StateRunning) || !configAdoptionRunningMode(instance.Mode) {
			continue
		}
		workload := &result.Workloads[pos]
		workload.Running++
		receipt := m.instanceRuntimeConfigReceipts[instance.ID]
		config := receipt.Inputs.ProjectConfig
		if config == nil || config.Version > latest.Version || instance.WakeID == "" || receipt.WakeID != instance.WakeID ||
			receipt.Inputs.Scope != normalizedDeploymentScope(m.deployments[instance.DeploymentID].Scope) || config.EnvironmentID != env.ID {
			workload.Unknown++
			continue
		}
		counts[pos][config.Version]++
	}
	for i, versions := range counts {
		for version, count := range versions {
			result.Workloads[i].Versions = append(result.Workloads[i].Versions, api.ProjectReleaseConfigAdoptionVersion{Version: version, Instances: count})
		}
		slices.SortFunc(result.Workloads[i].Versions, func(a, b api.ProjectReleaseConfigAdoptionVersion) int {
			return cmp.Compare(b.Version, a.Version)
		})
	}
	slices.SortFunc(result.Workloads, func(a, b api.ProjectReleaseConfigAdoptionWorkload) int {
		return cmp.Or(cmp.Compare(a.AppSlug, b.AppSlug), cmp.Compare(a.AppID, b.AppID))
	})
	fillProjectReleaseConfigProgress(&result, latest.Version, latest.Values, func(version int64) json.RawMessage {
		index, found := slices.BinarySearchFunc(configs, version, func(config ProjectEnvironmentConfig, version int64) int {
			return cmp.Compare(config.Version, version)
		})
		if found {
			return configs[index].Values
		}
		return nil
	})
	return result, nil
}

func configAdoptionRunningMode(mode string) bool {
	return mode == string(InstanceModeNormal) || mode == string(InstanceModeService) || mode == string(InstanceModeWorker)
}

func fillProjectReleaseConfigProgress(result *api.ProjectReleaseConfigAdoption, latestVersion int64, latestDoc json.RawMessage, priorDoc func(int64) json.RawMessage) {
	result.LatestVersion = &latestVersion
	behindVersions := map[int64]struct{}{}
	for i := range result.Workloads {
		workload := &result.Workloads[i]
		for _, group := range workload.Versions {
			if group.Version == latestVersion {
				workload.Current += group.Instances
			} else {
				workload.Behind += group.Instances
				behindVersions[group.Version] = struct{}{}
			}
		}
	}
	for version := range behindVersions {
		diff := api.ProjectReleaseConfigAdoptionDiff{
			FromVersion: version,
			Coverage:    api.ProjectReleaseImpactUnavailable,
			Changes:     []api.ProjectReleaseEnvironmentConfigChange{},
		}
		if oldDoc := priorDoc(version); version == 0 || len(oldDoc) != 0 {
			diff.Changes, diff.Coverage = api.CompareProjectReleaseConfigEnv(oldDoc, latestDoc)
		}
		result.VersionDiffs = append(result.VersionDiffs, diff)
	}
	slices.SortFunc(result.VersionDiffs, func(a, b api.ProjectReleaseConfigAdoptionDiff) int {
		return cmp.Compare(b.FromVersion, a.FromVersion)
	})
}

const projectReleaseConfigAdoptionSQL = `
WITH graph AS (
    SELECT rs.id AS release_id, e.id AS environment_id
    FROM project_release_sets rs
    JOIN project_environments e ON e.account_id = rs.account_id AND e.project_id = rs.project_id AND e.slug = rs.environment_slug
    WHERE rs.account_id = $1 AND rs.project_id = $2 AND rs.environment_slug = $3 AND rs.id = $4 AND rs.active
), latest AS (
    SELECT coalesce(v.version, 0) AS version, coalesce(v.config_json, '{}'::jsonb) AS config_json
    FROM graph
    LEFT JOIN LATERAL (
        SELECT version, config_json FROM project_environment_config_versions
        WHERE account_id = $1 AND project_id = $2 AND environment_slug = $3
        ORDER BY version DESC LIMIT 1
    ) v ON true
), inputs AS (
    SELECT a.id::text AS app_id, a.slug, d.id::text AS deployment_id, i.id AS instance_id,
        CASE WHEN r.project_config->>'wake_id' = i.wake_id::text
              AND r.project_config->>'environment_id' = graph.environment_id::text
             THEN (r.project_config->>'version')::bigint END AS version
    FROM graph
    JOIN project_release_members member ON member.release_id = graph.release_id
    JOIN apps a ON a.id = member.app_id AND a.account_id = $1 AND a.project_id = $2 AND a.status <> 'deleted' AND a.deleted_at IS NULL
    JOIN deployments d ON d.id = member.deployment_id AND d.app_id = a.id AND d.deleted_at IS NULL
    LEFT JOIN instances i ON i.deployment_id = d.id AND i.app_id = a.id AND i.state = 'running' AND i.mode IN ('normal', 'service', 'worker')
    LEFT JOIN instance_runtime_config_receipts r ON r.instance_id = i.id AND r.wake_id = i.wake_id
        AND r.scope = coalesce(nullif(d.scope, ''), 'default')
), counts AS (
    SELECT app_id, slug, deployment_id, version, count(instance_id) AS instances
    FROM inputs GROUP BY app_id, slug, deployment_id, version
), prior_documents AS (
    SELECT jsonb_object_agg(v.version, v.config_json) AS documents
    FROM (SELECT DISTINCT version FROM counts WHERE version > 0 AND version < (SELECT version FROM latest)) observed
    JOIN project_environment_config_versions v
        ON v.version = observed.version AND v.account_id = $1 AND v.project_id = $2 AND v.environment_slug = $3
)
SELECT statement_timestamp(), (SELECT version FROM latest), coalesce((SELECT config_json FROM latest), '{}'::jsonb),
    coalesce((SELECT documents FROM prior_documents), '{}'::jsonb),
    coalesce((SELECT jsonb_agg(to_jsonb(c) ORDER BY c.slug, c.app_id, c.version DESC NULLS LAST) FROM counts c), '[]'::jsonb)`

func (s *PgStore) ProjectReleaseConfigAdoption(ctx context.Context, accountID, projectID, environment, releaseID string) (api.ProjectReleaseConfigAdoption, error) {
	var at time.Time
	var latestVersion *int64
	var latestDoc json.RawMessage
	var priorDocs map[int64]json.RawMessage
	var groups []struct {
		AppID        string `json:"app_id"`
		Slug         string `json:"slug"`
		DeploymentID string `json:"deployment_id"`
		Version      *int64 `json:"version"`
		Instances    int64  `json:"instances"`
	}
	if err := s.pool.QueryRow(ctx, projectReleaseConfigAdoptionSQL, accountID, projectID, environment, releaseID).
		Scan(&at, &latestVersion, &latestDoc, &priorDocs, &groups); err != nil {
		return api.ProjectReleaseConfigAdoption{}, mapErr(err)
	}
	at = at.UTC()
	result := api.ProjectReleaseConfigAdoption{
		Status: api.ProjectReleaseConfigAdoptionInactive, ObservedAt: &at,
		Workloads: []api.ProjectReleaseConfigAdoptionWorkload{},
	}
	if latestVersion == nil {
		return result, nil
	}
	result.Status = api.ProjectReleaseConfigAdoptionObserved
	for _, group := range groups {
		last := len(result.Workloads) - 1
		if last < 0 || result.Workloads[last].AppID != group.AppID {
			result.Workloads = append(result.Workloads, api.ProjectReleaseConfigAdoptionWorkload{
				AppID: group.AppID, AppSlug: group.Slug, DeploymentID: group.DeploymentID,
				Versions: []api.ProjectReleaseConfigAdoptionVersion{},
			})
			last++
		}
		workload := &result.Workloads[last]
		workload.Running += group.Instances
		if group.Version == nil || *group.Version > *latestVersion {
			workload.Unknown += group.Instances
		} else {
			workload.Versions = append(workload.Versions, api.ProjectReleaseConfigAdoptionVersion{Version: *group.Version, Instances: group.Instances})
		}
	}
	fillProjectReleaseConfigProgress(&result, *latestVersion, latestDoc, func(version int64) json.RawMessage {
		return priorDocs[version]
	})
	return result, nil
}
