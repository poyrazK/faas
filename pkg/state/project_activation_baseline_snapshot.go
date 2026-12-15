package state

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectActivationBaselineSnapshot contains only the release facts needed
// to compare an activation after the original baseline has been pruned.
type ProjectActivationBaselineSnapshot struct {
	Version          int                      `json:"version"`
	DeploymentID     string                   `json:"deployment_id"`
	Revision         int                      `json:"revision"`
	CreatedAt        time.Time                `json:"created_at"`
	Scope            string                   `json:"scope"`
	CommitSHA        string                   `json:"commit_sha"`
	SourceSHA256     string                   `json:"source_sha256"`
	ImageDigest      string                   `json:"image_digest"`
	Kind             DeploymentKind           `json:"kind"`
	RuntimeBase      string                   `json:"runtime_base"`
	HasBuildArtifact bool                     `json:"has_build_artifact"`
	Port             int                      `json:"port"`
	MinInstances     int                      `json:"min_instances"`
	EnvOverrideKeys  []string                 `json:"env_override_keys"`
	ConfigRecordedAt time.Time                `json:"config_recorded_at"`
	Config           *DeploymentRuntimeConfig `json:"config"`
}

type ProjectActivationBaselineSnapshotStore interface {
	ProjectActivationBaselineSnapshot(ctx context.Context, accountID, appID, deploymentID, activationID string) (ProjectActivationBaselineSnapshot, error)
}

func (s *PgStore) ProjectActivationBaselineSnapshot(ctx context.Context, accountID, appID, deploymentID, activationID string) (ProjectActivationBaselineSnapshot, error) {
	raw, err := sqlc.New().ReadProjectActivationBaselineSnapshot(ctx, s.pool, sqlc.ReadProjectActivationBaselineSnapshotParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), DeploymentID: mustPgUUID(deploymentID), ActivationID: mustPgUUID(activationID),
	})
	if err != nil {
		return ProjectActivationBaselineSnapshot{}, mapErr(err)
	}
	var snapshot ProjectActivationBaselineSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return ProjectActivationBaselineSnapshot{}, fmt.Errorf("state: decode project activation baseline snapshot: %w", err)
	}
	if snapshot.Config != nil {
		snapshot.Config.RecordedAt = snapshot.ConfigRecordedAt
	}
	return snapshot, nil
}

func (m *MemStore) ProjectActivationBaselineSnapshot(_ context.Context, accountID, appID, deploymentID, activationID string) (ProjectActivationBaselineSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, deployment := m.apps[appID], m.deployments[deploymentID]
	if deployment.AppID != appID || app.AccountID != accountID || app.ProjectID == "" {
		return ProjectActivationBaselineSnapshot{}, ErrNotFound
	}
	for _, receipt := range m.projectReleaseActivations[deploymentID] {
		if receipt.baseline.ProjectActivation.ID == activationID && receipt.flagScope.AccountID == accountID &&
			receipt.flagScope.ProjectID == app.ProjectID && receipt.baselineSnapshot != nil {
			snapshot := *receipt.baselineSnapshot
			snapshot.EnvOverrideKeys = slices.Clone(snapshot.EnvOverrideKeys)
			snapshot.Config = activationConfigSnapshot(snapshot.Config)
			return snapshot, nil
		}
	}
	return ProjectActivationBaselineSnapshot{}, ErrNotFound
}

func (m *MemStore) captureProjectActivationBaselineLocked(member ProjectReleaseMember, priorID string, fallback []api.ReleaseDiffServingRelease, at time.Time) *ProjectActivationBaselineSnapshot {
	if priorID == "" && len(fallback) == 1 {
		priorID = fallback[0].DeploymentID
	}
	prior, ok := m.deployments[priorID]
	if !ok || priorID == member.DeploymentID || prior.AppID != member.AppID || prior.DeletedAt != nil {
		return nil
	}
	var overrides map[string]json.RawMessage
	_ = json.Unmarshal(prior.OverrideEnv, &overrides)
	snapshot := &ProjectActivationBaselineSnapshot{
		Version: 1, DeploymentID: prior.ID, Revision: prior.Revision, CreatedAt: prior.CreatedAt, Scope: prior.Scope,
		CommitSHA: prior.CommitSHA, SourceSHA256: prior.SourceSHA256, ImageDigest: prior.ImageDigest,
		Kind: prior.Kind, RuntimeBase: prior.RuntimeBase, Port: prior.OverridePort, MinInstances: prior.MinInstances,
		HasBuildArtifact: prior.RuntimeBase != "" || prior.RootfsPath != "" || prior.ImageDigest != "",
		EnvOverrideKeys:  slices.Sorted(maps.Keys(overrides)),
	}
	if config, ok := m.deploymentRuntimeConfig[priorID]; ok && !config.RecordedAt.After(at) {
		snapshot.Config = activationConfigSnapshot(&config)
		snapshot.ConfigRecordedAt = config.RecordedAt
	}
	return snapshot
}

func activationConfigSnapshot(config *DeploymentRuntimeConfig) *DeploymentRuntimeConfig {
	if config == nil || config.Variables == nil || config.Secrets == nil {
		return nil
	}
	return &DeploymentRuntimeConfig{
		RecordedAt: config.RecordedAt, Variables: maps.Clone(config.Variables), Secrets: maps.Clone(config.Secrets),
	}
}
