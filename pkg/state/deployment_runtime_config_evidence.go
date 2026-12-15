package state

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// DeploymentRuntimeConfigEntry keeps only an internal comparison token and
// the origin of a key. Tokens are never included in a release diff response.
type DeploymentRuntimeConfigEntry struct {
	Origin      api.ReleaseDiffConfigOrigin `json:"origin"`
	Fingerprint string                      `json:"fingerprint"`
}

// DeploymentRuntimeConfig contains the primary workload's delivered app and
// inherited configuration at its first successful startup. A zero value is
// an observed startup whose original inputs could not be recovered.
type DeploymentRuntimeConfig struct {
	RecordedAt time.Time                               `json:"-"`
	Variables  map[string]DeploymentRuntimeConfigEntry `json:"variables"`
	Secrets    map[string]DeploymentRuntimeConfigEntry `json:"secrets"`
	Postgres   ReleasePostgresBindings                 `json:"postgres"`
}

type DeploymentRuntimeConfigStore interface {
	DeploymentRuntimeConfig(ctx context.Context, deploymentID string) (DeploymentRuntimeConfig, error)
}

func (s *PgStore) DeploymentRuntimeConfig(ctx context.Context, deploymentID string) (DeploymentRuntimeConfig, error) {
	row, err := sqlc.New().ReadDeploymentRuntimeConfig(ctx, s.pool, mustPgUUID(deploymentID))
	if err != nil {
		return DeploymentRuntimeConfig{}, mapErr(err)
	}
	config := DeploymentRuntimeConfig{RecordedAt: row.RecordedAt.Time}
	if err := json.Unmarshal(row.Entries, &config); err != nil {
		return DeploymentRuntimeConfig{}, fmt.Errorf("state: decode deployment runtime configuration: %w", err)
	}
	return config, nil
}

func (m *MemStore) DeploymentRuntimeConfig(_ context.Context, deploymentID string) (DeploymentRuntimeConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	config, ok := m.deploymentRuntimeConfig[deploymentID]
	if !ok || config.Variables == nil || config.Secrets == nil {
		return DeploymentRuntimeConfig{}, ErrNotFound
	}
	config.Variables, config.Secrets = maps.Clone(config.Variables), maps.Clone(config.Secrets)
	config.Postgres = maps.Clone(config.Postgres)
	return config, nil
}

// publicationReleaseConfigJSON returns a SQL NULL to skip recording, a JSON
// null for unavailable inputs, or the bounded and redacted evidence.
func publicationReleaseConfigJSON(p RuntimeInstancePublication) []byte {
	config := p.ReleaseConfig
	if config == nil || p.targetState() != string(StateRunning) {
		return nil
	}
	if config.Variables == nil || config.Secrets == nil {
		return []byte("null")
	}
	for _, entries := range []map[string]DeploymentRuntimeConfigEntry{config.Variables, config.Secrets} {
		for key, entry := range entries {
			if api.ValidateEnvKey(key) != nil || !validSecretRevision(entry.Fingerprint) ||
				(entry.Origin != api.ReleaseDiffAppConfig && entry.Origin != api.ReleaseDiffProjectEnvironmentConfig) {
				return []byte("null")
			}
		}
	}
	captured := *config
	captured.Postgres = validReleasePostgresBindings(config.Postgres, false)
	raw, err := json.Marshal(captured)
	if err != nil || len(raw) > api.EnvironmentGitOpsMaxDefinitionBytes {
		return []byte("null")
	}
	return raw
}

func (m *MemStore) recordDeploymentRuntimeConfigLocked(p RuntimeInstancePublication, instance Instance) {
	switch InstanceMode(instance.Mode) {
	case "", InstanceModeNormal, InstanceModeService, InstanceModeWorker:
	default:
		return
	}
	if _, ok := m.deploymentRuntimeConfig[instance.DeploymentID]; ok {
		return
	}
	raw := publicationReleaseConfigJSON(p)
	if raw == nil {
		return
	}
	config := DeploymentRuntimeConfig{RecordedAt: instance.StartedAt}
	// The encoder already validated and bounded this shape.
	_ = json.Unmarshal(raw, &config)
	if m.deploymentRuntimeConfig == nil {
		m.deploymentRuntimeConfig = make(map[string]DeploymentRuntimeConfig)
	}
	m.deploymentRuntimeConfig[instance.DeploymentID] = config
}
