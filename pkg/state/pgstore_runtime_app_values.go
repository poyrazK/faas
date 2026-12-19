package state

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ RuntimeAppValuesStore = (*PgStore)(nil)

func (s *PgStore) RuntimeAppValuesForDeployment(ctx context.Context, accountID, appID, deploymentID string) (RuntimeAppValuesSnapshot, error) {
	if err := validateRuntimeAppEnvIDs(accountID, appID, deploymentID); err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	return runtimeAppValuesDB(ctx, s.pool, accountID, appID, deploymentID)
}

// ReadRuntimeAppConfigFingerprint reads the effective deployment inputs using
// the caller's database transaction when one is supplied.
func ReadRuntimeAppConfigFingerprint(ctx context.Context, db sqlc.DBTX, accountID, appID, deploymentID string) (string, error) {
	if err := validateRuntimeAppEnvIDs(accountID, appID, deploymentID); err != nil {
		return "", err
	}
	snapshot, err := runtimeAppValuesDB(ctx, db, accountID, appID, deploymentID)
	if err != nil {
		return "", err
	}
	fence, err := NewRuntimeAppConfigFence(snapshot)
	return fence.Fingerprint, err
}

func runtimeAppValuesDB(ctx context.Context, db sqlc.DBTX, accountID, appID, deploymentID string) (RuntimeAppValuesSnapshot, error) {
	row, err := sqlc.New().ReadRuntimeAppValuesForDeployment(ctx, db, sqlc.ReadRuntimeAppValuesForDeploymentParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), DeploymentID: mustPgUUID(deploymentID),
	})
	if err != nil {
		return RuntimeAppValuesSnapshot{}, mapErr(err)
	}
	owner, err := decodeRuntimeAppEnvSnapshot(accountID, appID, deploymentID, row.Scope, row.EnvironmentID, row.Values)
	if err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	result := RuntimeAppValuesSnapshot{RuntimeAppEnvSnapshot: owner, Secrets: []AppSecret{}, SecretGrants: RuntimeAppSecretGrants{
		OverrideEnvSecrets: row.OverrideEnvSecrets, Sidecars: row.Sidecars, ReloadSignal: row.ReloadSignal,
		SidecarReloadSignals: map[string]string{},
	}}
	if err := json.Unmarshal(row.ReloadSignals, &result.SecretGrants.SidecarReloadSignals); err != nil {
		return RuntimeAppValuesSnapshot{}, ErrConflict
	}
	if result.Inherited, result.ProjectConfig, err = decodeInheritedProjectEnv(owner, row.ProjectConfig); err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	var secrets []runtimeAppSealedSecretRow
	if err := json.Unmarshal(row.Secrets, &secrets); err != nil {
		return RuntimeAppValuesSnapshot{}, ErrConflict
	}
	for _, value := range secrets {
		result.Secrets = append(result.Secrets, AppSecret{AccountID: accountID, AppID: appID, Scope: owner.Scope, Key: value.Key,
			Ciphertext: value.Ciphertext, SecretClass: value.SecretClass, Kid: value.Kid, ValueHash: value.ValueHash,
			SecretVersion: value.SecretVersion, DeliveryVersion: value.DeliveryVersion, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
			ManagedPostgresBindingID: value.ManagedPostgresBindingID, ManagedPostgresAccess: value.ManagedPostgresAccess, ManagedCredentialRef: value.ManagedCredentialRef,
			ManagedPostgresDatabaseID: value.ManagedPostgresDatabaseID, ManagedPostgresDatabaseName: value.ManagedPostgresDatabaseName,
			ManagedCredentialGeneration: value.ManagedCredentialGeneration, ManagedObjectStorageCredentialID: value.ManagedObjectStorageCredentialID,
		})
	}
	if len(row.ReleaseSecrets) > 0 {
		var secrets []releaseSecretVersion
		if json.Unmarshal(row.ReleaseSecrets, &secrets) != nil {
			return RuntimeAppValuesSnapshot{}, ErrConflict
		}
		if err := applyReleaseSecretSnapshot(&result, secrets); err != nil {
			return RuntimeAppValuesSnapshot{}, err
		}
	}
	// ADR-1139: read after the app's own secrets are final, so the keys the
	// app sets itself leave the inherited set.
	if result.InheritedSecrets, err = decodeInheritedProjectSecrets(result, pgUUIDString(row.ProjectID), row.ProjectSecrets); err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	groups, err := decodeSecretGroupValues(result, pgUUIDString(row.ProjectID), row.GroupSecrets)
	if err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	result.InheritedSecrets = withSecretGroupValues(result, result.InheritedSecrets, groups)
	var settings ProjectEnvironmentWorkloadSettings
	var artifact projectCloneArtifact
	result.SidecarLayers = []DeploymentSidecarLayer{}
	decoder := json.NewDecoder(bytes.NewReader(row.Settings))
	if row.SpecID != "" {
		decoder.DisallowUnknownFields()
	}
	if decoder.Decode(&settings) != nil || json.Unmarshal(row.Artifact, &artifact) != nil ||
		json.Unmarshal(row.Layers, &result.SidecarLayers) != nil {
		return RuntimeAppValuesSnapshot{}, ErrConflict
	}
	if row.SpecID != "" {
		hash, err := WorkloadSettingsHash(settings)
		if err != nil || hash != row.SettingsHash {
			return RuntimeAppValuesSnapshot{}, ErrConflict
		}
	}
	if len(row.EnvironmentWorkloadRuntime) > 0 {
		app, applyErr := settings.ApplyTo(App{ID: appID, AccountID: accountID})
		if applyErr != nil {
			return RuntimeAppValuesSnapshot{}, applyErr
		}
		candidate := artifact.deployment("", owner.Scope, settings)
		candidate.ID, candidate.EnvironmentWorkloadRuntime = deploymentID, string(row.EnvironmentWorkloadRuntime)
		var stored struct {
			EnvironmentWorkloadDeploymentInputs
			BuildID     string `json:"build_id"`
			SourcePath  string `json:"source_path"`
			SourceBytes int64  `json:"source_bytes"`
			SourceRoot  string `json:"source_root"`
			LogPath     string `json:"log_path"`
		}
		if json.Unmarshal(row.Artifact, &stored) != nil {
			return RuntimeAppValuesSnapshot{}, ErrConflict
		}
		stored.apply(&candidate)
		candidate.BuildID, candidate.SourcePath, candidate.SourceBytes = stored.BuildID, stored.SourcePath, stored.SourceBytes
		candidate.SourceRoot, candidate.LogPath = stored.SourceRoot, stored.LogPath
		app, applyErr = AppForDeploymentRuntime(app, candidate)
		if applyErr != nil {
			return RuntimeAppValuesSnapshot{}, applyErr
		}
		// Guest fields follow the same immutable candidate overlay as boot.
		settings.Manifest, settings.StartCommand = app.Manifest, app.StartCommand
		settings.Type, settings.Runtime, settings.WorkloadClass = app.Type, app.Runtime, app.WorkloadClass
	}
	result.Configuration, err = runtimeAppConfiguration(settings, row.SpecID, artifact, result.SidecarLayers)
	if err != nil {
		return RuntimeAppValuesSnapshot{}, err
	}
	return result, nil
}

type runtimeAppSealedSecretRow struct {
	ManagedPostgresAccess            string    `json:"managed_postgres_access"`
	Key                              string    `json:"key"`
	Ciphertext                       []byte    `json:"ciphertext"`
	SecretClass                      string    `json:"secret_class"`
	Kid                              string    `json:"kid"`
	ValueHash                        string    `json:"value_hash"`
	SecretVersion                    int64     `json:"secret_version"`
	DeliveryVersion                  int64     `json:"delivery_version"`
	CreatedAt                        time.Time `json:"created_at"`
	UpdatedAt                        time.Time `json:"updated_at"`
	ManagedPostgresBindingID         string    `json:"managed_postgres_binding_id"`
	ManagedPostgresDatabaseID        string    `json:"managed_postgres_database_id,omitempty"`
	ManagedPostgresDatabaseName      string    `json:"managed_postgres_database_name,omitempty"`
	ManagedCredentialRef             string    `json:"managed_credential_ref"`
	ManagedCredentialGeneration      int64     `json:"managed_credential_generation"`
	ManagedObjectStorageCredentialID string    `json:"managed_object_storage_credential_id"`
}
