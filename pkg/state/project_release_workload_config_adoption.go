package state

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

// ProjectReleaseWorkloadConfigTarget contains the authorized graph member and
// the bounded set of keys found in retained edits for the selected window.
type ProjectReleaseWorkloadConfigTarget struct {
	AppID, AppSlug, DeploymentID string
	Keys                         []string
	KeyCount                     int
}

type ProjectReleaseWorkloadConfigAdoptionReader interface {
	ProjectReleaseWorkloadConfigAdoption(context.Context, string, string, string, string, []ProjectReleaseWorkloadConfigTarget) (api.ProjectReleaseWorkloadConfigAdoption, error)
}

func newWorkloadConfigAdoption(at time.Time) api.ProjectReleaseWorkloadConfigAdoption {
	at = at.UTC()
	return api.ProjectReleaseWorkloadConfigAdoption{
		Status: api.ProjectReleaseConfigAdoptionInactive, ObservedAt: &at,
		Workloads: []api.ProjectReleaseWorkloadConfigAdoptionCounts{},
	}
}

func workloadConfigAdoptionCounts(t ProjectReleaseWorkloadConfigTarget) api.ProjectReleaseWorkloadConfigAdoptionCounts {
	return api.ProjectReleaseWorkloadConfigAdoptionCounts{
		AppID: t.AppID, AppSlug: t.AppSlug, Keys: t.Keys, KeyCount: t.KeyCount, CheckedKeyCount: len(t.Keys),
	}
}

// The receipt tracks the app's plain inputs, while inherited configuration
// and opaque secret fallbacks need their own evidence. A pinned deployment
// uses its pinned inputs, as a new boot would. A nil value records confirmed
// absence. Opaque inputs have no entry.
func comparableWorkloadConfigValues(snapshot RuntimeAppValuesSnapshot, intent AppEnvironmentSecretIntent, keys []string) map[string]*string {
	values := make(map[string]*string, len(keys))
	refs, err := DeploymentSecretReferences(snapshot.SecretGrants.OverrideEnvSecrets)
	if err != nil {
		return values
	}
	refs = intent.EffectiveReferences(refs)
	for _, key := range keys {
		values[key] = nil
	}
	for _, row := range snapshot.Inherited {
		delete(values, row.Key)
	}
	for _, row := range snapshot.Values {
		if slices.Contains(keys, row.Key) {
			value := row.Value
			values[row.Key] = &value
		}
	}
	for key := range refs {
		delete(values, key)
	}
	for _, secret := range snapshot.Secrets {
		delete(values, secret.Key)
	}
	for _, secret := range snapshot.InheritedSecrets {
		delete(values, secret.Key)
	}
	return values
}

func observeWorkloadConfigReceipt(counts *api.ProjectReleaseWorkloadConfigAdoptionCounts, current map[string]*string, receipt RuntimeConfigInputs, inherited map[string]string, inheritedSealed []string) {
	counts.Running++
	if receipt.Scope == "" {
		counts.Unknown++
		return
	}
	matched := 0
	for key, value := range current {
		observed, ok := receipt.Variables[key]
		_, sealed := receipt.SecretVersions[receipt.Scope+"/"+key]
		_, ref := receipt.SecretRefs[key]
		if sealed || ref {
			continue
		}
		if !ok {
			_, inheritedPlain := inherited[key]
			ok = inheritedPlain || slices.Contains(inheritedSealed, key)
			if ok && value != nil || !ok && (inherited == nil || inheritedSealed == nil) {
				continue
			}
		}
		if value == nil && ok || value != nil && (!ok || observed != *value) {
			counts.Different++
			return
		}
		matched++
	}
	if matched == counts.CheckedKeyCount {
		counts.Matching++
	} else {
		counts.Unknown++
	}
}

func (m *MemStore) ProjectReleaseWorkloadConfigAdoption(_ context.Context, accountID, projectID, environment, releaseID string, targets []ProjectReleaseWorkloadConfigTarget) (api.ProjectReleaseWorkloadConfigAdoption, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := newWorkloadConfigAdoption(m.clock())
	env, err := m.ownedProjectEnvironmentLocked(accountID, projectID, environment)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return result, nil
		}
		return result, err
	}
	release := m.projectReleaseSets[m.activeProjectReleaseSets[releaseKey(projectID, environment)]]
	if !release.Active || release.ID != releaseID || release.AccountID != accountID {
		return result, nil
	}
	result.Status = api.ProjectReleaseConfigAdoptionObserved
	positions := make(map[string]int, len(targets))
	current := make(map[string]map[string]*string, len(targets))
	for _, target := range targets {
		if !workloadAdoptionMember(release, target) {
			continue
		}
		app, dep := m.apps[target.AppID], m.deployments[target.DeploymentID]
		if app.AccountID != accountID || app.ProjectID != projectID || app.DeletedAt != nil || app.Status == AppDeleted || dep.AppID != app.ID || dep.DeletedAt != nil {
			continue
		}
		snapshot, err := m.runtimeAppValuesLocked(accountID, target.AppID, target.DeploymentID)
		if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrConflict) {
			return result, err
		}
		if err == nil {
			intent := m.appEnvironmentSecretIntentLocked(target.AppID, snapshot.Scope)
			current[target.DeploymentID] = comparableWorkloadConfigValues(snapshot, intent, target.Keys)
		}
		positions[target.DeploymentID] = len(result.Workloads)
		result.Workloads = append(result.Workloads, workloadConfigAdoptionCounts(target))
	}
	configs := m.projectEnvironmentConfigs[projectEnvironmentConfigKey(projectID, environment)]
	inheritedByVersion := map[int64]map[string]string{0: {}}
	for _, instance := range m.instances {
		pos, exists := positions[instance.DeploymentID]
		if !exists || instance.AppID != result.Workloads[pos].AppID || instance.State != string(StateRunning) || !configAdoptionRunningMode(instance.Mode) {
			continue
		}
		var inputs RuntimeConfigInputs
		if proof := m.instanceRuntimeConfigReceipts[instance.ID]; instance.WakeID != "" && proof.WakeID == instance.WakeID &&
			proof.Inputs.Scope == normalizedDeploymentScope(m.deployments[instance.DeploymentID].Scope) {
			inputs = proof.Inputs
		}
		var inherited map[string]string
		var inheritedSealed []string
		if config := inputs.ProjectConfig; config != nil && config.EnvironmentID == env.ID {
			inheritedSealed = inputs.InheritedSecretKeys
			var cached bool
			inherited, cached = inheritedByVersion[config.Version]
			if !cached {
				index, found := slices.BinarySearchFunc(configs, config.Version, func(row ProjectEnvironmentConfig, version int64) int {
					return cmp.Compare(row.Version, version)
				})
				if found {
					inherited, _ = api.ProjectEnvironmentConfigEnv(configs[index].Values)
				}
				inheritedByVersion[config.Version] = inherited
			}
		}
		observeWorkloadConfigReceipt(&result.Workloads[pos], current[instance.DeploymentID], inputs, inherited, inheritedSealed)
	}
	return result, nil
}

func workloadAdoptionMember(release ProjectReleaseSet, target ProjectReleaseWorkloadConfigTarget) bool {
	return len(target.Keys) > 0 && slices.ContainsFunc(release.Members, func(member ProjectReleaseMember) bool {
		return member.AppID == target.AppID && member.DeploymentID == target.DeploymentID
	})
}

const workloadConfigAdoptionGraphSQL = `
WITH active AS (
    SELECT rs.id, e.id AS environment_id FROM project_release_sets rs
    JOIN project_environments e ON e.account_id = rs.account_id AND e.project_id = rs.project_id AND e.slug = rs.environment_slug
    WHERE rs.account_id = $1 AND rs.project_id = $2 AND rs.environment_slug = $3 AND rs.id = $4 AND rs.active
)
SELECT statement_timestamp(), coalesce((SELECT environment_id::text FROM active), ''), ARRAY(
    SELECT a.id::text || '/' || d.id::text
    FROM active
    JOIN project_release_members member ON member.release_id = active.id
    JOIN apps a ON a.id = member.app_id AND a.account_id = $1 AND a.project_id = $2 AND a.status <> 'deleted' AND a.deleted_at IS NULL
    JOIN deployments d ON d.id = member.deployment_id AND d.app_id = a.id AND d.deleted_at IS NULL
)`

const workloadConfigAdoptionCountsSQL = `
WITH desired AS (SELECT key, value FROM jsonb_each_text($4::jsonb))
SELECT count(*), count(*) FILTER (WHERE compared.different),
    count(*) FILTER (WHERE $5 AND compared.matching)
FROM instances i
LEFT JOIN instance_runtime_config_receipts r ON r.instance_id = i.id AND r.wake_id = i.wake_id AND r.scope = $3
LEFT JOIN project_environments e ON e.id = $6::uuid
    AND r.project_config->>'environment_id' = e.id::text AND r.project_config->>'wake_id' = i.wake_id::text
LEFT JOIN LATERAL (
    SELECT project_environment_config_env(v.config_json) AS variables
    FROM project_environment_config_versions v
    WHERE v.account_id = e.account_id AND v.project_id = e.project_id AND v.environment_slug = e.slug
        AND v.version = (r.project_config->>'version')::bigint AND jsonb_typeof(v.config_json) = 'object'
    LIMIT 1
) inherited ON true
CROSS JOIN LATERAL (
    SELECT bool_or(NOT observed.matches) AS different,
        bool_and(coalesce(observed.matches, false)) AS matching
    FROM desired
    CROSS JOIN LATERAL (
        SELECT CASE
            WHEN r.instance_id IS NULL OR r.secret_versions ? (r.scope || '/' || desired.key)
                 OR coalesce(r.secret_refs, '{}'::jsonb) ? desired.key THEN NULL
            WHEN jsonb_typeof(r.variables -> desired.key) = 'string'
                 THEN (r.variables ->> desired.key) IS NOT DISTINCT FROM desired.value
            WHEN NOT (r.variables ? desired.key) THEN
                CASE
                    WHEN e.id IS NULL THEN NULL
                    WHEN (r.project_config->'inherited_secret_keys') ? desired.key OR inherited.variables ? desired.key
                         THEN CASE WHEN desired.value IS NULL THEN false END
                    WHEN jsonb_typeof(r.project_config->'inherited_secret_keys') IS DISTINCT FROM 'array' THEN NULL
                    WHEN r.project_config->'version' = '0'::jsonb OR inherited.variables IS NOT NULL
                         THEN desired.value IS NULL
                END
        END AS matches
    ) observed
) compared
WHERE i.app_id = $1 AND i.deployment_id = $2 AND i.state = 'running'
    AND i.mode IN ('normal', 'service', 'worker')`

func (s *PgStore) ProjectReleaseWorkloadConfigAdoption(ctx context.Context, accountID, projectID, environment, releaseID string, targets []ProjectReleaseWorkloadConfigTarget) (api.ProjectReleaseWorkloadConfigAdoption, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return api.ProjectReleaseWorkloadConfigAdoption{}, mapErr(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // the read-only transaction may already be closed
	var at time.Time
	var environmentID string
	var members []string
	if err := tx.QueryRow(ctx, workloadConfigAdoptionGraphSQL,
		mustPgUUID(accountID), mustPgUUID(projectID), environment, mustPgUUID(releaseID)).Scan(&at, &environmentID, &members); err != nil {
		return api.ProjectReleaseWorkloadConfigAdoption{}, mapErr(err)
	}
	result := newWorkloadConfigAdoption(at)
	if environmentID == "" {
		return result, nil
	}
	result.Status = api.ProjectReleaseConfigAdoptionObserved
	for _, target := range targets {
		if len(target.Keys) == 0 || !slices.Contains(members, target.AppID+"/"+target.DeploymentID) {
			continue
		}
		snapshot, err := runtimeAppValuesDB(ctx, tx, accountID, target.AppID, target.DeploymentID)
		if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrConflict) {
			return result, err
		}
		current := map[string]*string{}
		if err == nil {
			intent, err := appEnvironmentSecretIntentDB(ctx, tx, accountID, target.AppID, snapshot.Scope)
			if err != nil {
				return result, err
			}
			current = comparableWorkloadConfigValues(snapshot, intent, target.Keys)
		}
		expected, _ := json.Marshal(current)
		counts := workloadConfigAdoptionCounts(target)
		if err := tx.QueryRow(ctx, workloadConfigAdoptionCountsSQL, mustPgUUID(target.AppID), mustPgUUID(target.DeploymentID),
			snapshot.Scope, expected, len(current) == len(target.Keys), mustPgUUID(environmentID)).Scan(&counts.Running, &counts.Different, &counts.Matching); err != nil {
			return result, mapErr(err)
		}
		counts.Unknown = counts.Running - counts.Different - counts.Matching
		result.Workloads = append(result.Workloads, counts)
	}
	return result, mapErr(tx.Commit(ctx))
}
