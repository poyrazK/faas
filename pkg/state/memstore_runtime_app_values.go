package state

import (
	"context"
	"sort"
	"strings"
)

var _ RuntimeAppValuesStore = (*MemStore)(nil)

func (m *MemStore) RuntimeAppValuesForDeployment(_ context.Context, accountID, appID, deploymentID string) (RuntimeAppValuesSnapshot, error) {
	if err := validateRuntimeAppEnvIDs(accountID, appID, deploymentID); err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runtimeAppValuesLocked(accountID, appID, deploymentID)
}

func (m *MemStore) runtimeAppValuesLocked(accountID, appID, deploymentID string) (RuntimeAppValuesSnapshot, error) {
	owner, err := m.runtimeAppValueOwnerLocked(accountID, appID, deploymentID)
	if err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	owner.Values = m.runtimeAppEnvRowsLocked(owner)
	var config *RuntimeProjectConfig
	if owner.Inherited, config, err = m.inheritedProjectEnvLocked(owner); err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	d := m.deployments[deploymentID]
	result := RuntimeAppValuesSnapshot{RuntimeAppEnvSnapshot: owner, ProjectConfig: config, Secrets: []AppSecret{}, SecretGrants: RuntimeAppSecretGrants{
		OverrideEnvSecrets: append([]byte(nil), d.OverrideEnvSecrets...), Sidecars: append([]byte(nil), d.Sidecars...),
		ReloadSignal: d.SecretReloadSignal, SidecarReloadSignals: map[string]string{},
	}}
	for key, signal := range m.sidecarSecretReloadSignals {
		if name, ok := strings.CutPrefix(key, deploymentID+"\x00"); ok {
			result.SecretGrants.SidecarReloadSignals[name] = signal
		}
	}
	for _, row := range m.secrets {
		if row.AccountID != accountID || row.AppID != appID || row.Scope != owner.Scope {
			continue
		}
		result.Secrets = append(result.Secrets, AppSecret{AccountID: accountID, AppID: appID, Scope: owner.Scope, Key: row.Key,
			Ciphertext: append([]byte(nil), row.Ciphertext...), SecretClass: row.SecretClass, Kid: row.Kid, ValueHash: row.ValueHash,
			SecretVersion: row.SecretVersion, DeliveryVersion: row.DeliveryVersion, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
			ManagedPostgresBindingID: row.ManagedPostgresBindingID, ManagedPostgresAccess: row.ManagedPostgresAccess, ManagedCredentialRef: row.ManagedCredentialRef,
			ManagedPostgresDatabaseID: row.ManagedPostgresDatabaseID, ManagedPostgresDatabaseName: row.ManagedPostgresDatabaseName,
			ManagedCredentialGeneration: row.ManagedCredentialGeneration, ManagedObjectStorageCredentialID: row.ManagedObjectStorageCredentialID,
		})
	}
	if rows, pinned := m.releaseSecretPins[deploymentID]; pinned {
		if err := applyReleaseSecretSnapshot(&result, rows); err != nil {
			return RuntimeAppValuesSnapshot{}, err
		}
	}
	sort.Slice(result.Secrets, func(i, j int) bool { return result.Secrets[i].Key < result.Secrets[j].Key })
	result.InheritedSecrets = withSecretGroupValues(result, m.inheritedProjectSecretsLocked(result), m.runtimeSecretGroupValuesLocked(result))
	runtimeApp, err := AppForDeploymentRuntime(m.apps[appID], d)
	if err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	settings, err := WorkloadSettingsFromApp(runtimeApp)
	if err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	specID := m.projectEnvironmentWorkloadDeploymentSpecs[deploymentID]
	if specID != "" {
		spec, ok := m.projectEnvironmentWorkloadSpecs[specID]
		hash, hashErr := WorkloadSettingsHash(spec.Settings)
		if !ok || hashErr != nil || hash != spec.Hash {
			return RuntimeAppValuesSnapshot{}, ErrConflict
		}
		settings = spec.Settings
		if d.EnvironmentWorkloadRuntime != "" {
			// Guest fields follow the frozen candidate overlay, as PgStore does.
			overlaid, err := settings.ApplyTo(App{ID: appID, AccountID: accountID})
			if err == nil {
				overlaid, err = AppForDeploymentRuntime(overlaid, d)
			}
			if err != nil {
				return RuntimeAppValuesSnapshot{}, err
			}
			settings.Manifest, settings.StartCommand = overlaid.Manifest, overlaid.StartCommand
			settings.Type, settings.Runtime, settings.WorkloadClass = overlaid.Type, overlaid.Runtime, overlaid.WorkloadClass
		}
	}
	result.SidecarLayers = []DeploymentSidecarLayer{}
	for _, layer := range m.deploymentSidecarLayers {
		if layer.DeploymentID == deploymentID {
			result.SidecarLayers = append(result.SidecarLayers, layer)
		}
	}
	sort.Slice(result.SidecarLayers, func(i, j int) bool { return result.SidecarLayers[i].SidecarName < result.SidecarLayers[j].SidecarName })
	result.Configuration, err = runtimeAppConfiguration(settings, specID, projectCloneArtifactFromDeployment(d), result.SidecarLayers)
	if err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	return result, nil
}

// inheritsProjectEnvironment mirrors the runtime queries'
// inherits_project_environment column: a PR preview runs unreviewed code and
// never inherits the project environment its scope maps to (the default
// scope maps to production).
func inheritsProjectEnvironment(app App) bool {
	return app.ProjectID != "" && app.PreviewOfSlug == ""
}

// inheritedProjectEnvLocked reads the latest configuration of the project
// environment the owner's scope maps to (ADR-1136).
func (m *MemStore) inheritedProjectEnvLocked(owner RuntimeAppEnvSnapshot) ([]AppEnv, *RuntimeProjectConfig, error) {
	app := m.apps[owner.AppID]
	if !inheritsProjectEnvironment(app) {
		return []AppEnv{}, nil, nil
	}
	environment := workloadEnvironmentSlug(owner.Scope)
	versions := m.projectEnvironmentConfigs[projectEnvironmentConfigKey(app.ProjectID, environment)]
	var latest ProjectEnvironmentConfig
	if len(versions) > 0 {
		latest = versions[len(versions)-1]
	}
	var config *RuntimeProjectConfig
	if env, err := m.projectEnvironmentBySlugLocked(app.ProjectID, environment); err == nil && (owner.EnvironmentID == "" || owner.EnvironmentID == env.ID) {
		config = &RuntimeProjectConfig{EnvironmentID: env.ID, Version: latest.Version}
	}
	rows, err := inheritedProjectEnv(owner.AccountID, owner.AppID, owner.Scope, owner.Values, latest.Values, latest.CreatedAt.UTC())
	return rows, config, err
}

// inheritedProjectSecretsLocked mirrors ReadRuntimeAppValuesForDeployment's
// project_secrets column (ADR-1139).
func (m *MemStore) inheritedProjectSecretsLocked(snapshot RuntimeAppValuesSnapshot) []ProjectEnvironmentSecret {
	app := m.apps[snapshot.AppID]
	if !inheritsProjectEnvironment(app) {
		return []ProjectEnvironmentSecret{}
	}
	var rows []ProjectEnvironmentSecret
	for _, secret := range m.projectEnvironmentSecretsLocked(app.ProjectID, workloadEnvironmentSlug(snapshot.Scope)) {
		if secret.AccountID == snapshot.AccountID {
			rows = append(rows, secret)
		}
	}
	return inheritedProjectSecrets(snapshot, rows)
}

// PostgreSQL cascades observation rows when their scoped secret is deleted.
// Every MemStore deletion must preserve that row-lifetime boundary as well.
func (m *MemStore) deleteRuntimeAppSecretLocked(key secretKey) {
	delete(m.secrets, key)
	for observation := range m.secretRuntimeReloadObservations {
		if observation.AppID == key.AppID && observation.Scope == key.Scope && observation.Key == key.Key {
			delete(m.secretRuntimeReloadObservations, observation)
		}
	}
}
