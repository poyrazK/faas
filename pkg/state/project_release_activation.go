package state

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// DeploymentProjectActivationStore reads immutable graph switch receipts.
// Without an explicit selection, an earlier weighted receipt has precedence.
type DeploymentProjectActivationStore interface {
	DeploymentProjectActivation(ctx context.Context, accountID, appID, deploymentID, activationID string) (api.ReleaseDiffBaseline, error)
}

func (s *PgStore) DeploymentProjectActivation(ctx context.Context, accountID, appID, deploymentID, activationID string) (api.ReleaseDiffBaseline, error) {
	activation, err := optionalOperationUUID(activationID)
	if err != nil {
		return api.ReleaseDiffBaseline{}, ErrNotFound
	}
	row, err := sqlc.New().ReadDeploymentProjectActivation(ctx, s.pool, sqlc.ReadDeploymentProjectActivationParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), DeploymentID: mustPgUUID(deploymentID), ActivationID: activation,
	})
	if err != nil {
		return api.ReleaseDiffBaseline{}, mapErr(err)
	}
	baseline := api.ReleaseDiffBaseline{
		Source: api.ReleaseDiffRecordedAtProjectActivation, RecordedAt: row.RecordedAt.Time.UTC().Format(time.RFC3339Nano),
		ProjectActivation: &api.ReleaseDiffProjectActivation{
			ID: uuidString(row.ActivationID), ReleaseID: uuidString(row.ReleaseID), Environment: row.Environment,
			PreviousReleaseID: uuidString(row.PreviousReleaseID), PreviousDeploymentID: uuidString(row.PreviousDeploymentID),
			PreviousActivationID: uuidString(row.PreviousActivationID),
		},
	}
	if err := json.Unmarshal(row.ServingBefore, &baseline.ServingBefore); err != nil {
		return api.ReleaseDiffBaseline{}, fmt.Errorf("state: decode project activation fallback: %w", err)
	}
	return baseline, nil
}

func (m *MemStore) DeploymentProjectActivation(_ context.Context, accountID, appID, deploymentID, activationID string) (api.ReleaseDiffBaseline, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	deployment, exists := m.deployments[deploymentID]
	app := m.apps[appID]
	if !exists || deployment.AppID != appID || app.AccountID != accountID || app.ProjectID == "" {
		return api.ReleaseDiffBaseline{}, ErrNotFound
	}
	weighted := m.deploymentFirstTraffic[deploymentID]
	for _, receipt := range m.projectReleaseActivations[deploymentID] {
		if receipt.flagScope.ProjectID != app.ProjectID || receipt.flagScope.AccountID != accountID {
			continue
		}
		activation := *receipt.baseline.ProjectActivation
		if activationID != "" {
			if canonicalUUID(activationID) != activation.ID && canonicalUUID(activationID) != activation.ReleaseID {
				continue
			}
		} else if !weighted.recordedAt.IsZero() && !receipt.recordedAt.Before(weighted.recordedAt) {
			continue
		}
		baseline := receipt.baseline
		baseline.ProjectActivation = &activation
		baseline.ServingBefore = slices.Clone(baseline.ServingBefore)
		return baseline, nil
	}
	return api.ReleaseDiffBaseline{}, ErrNotFound
}

func (m *MemStore) recordProjectReleaseActivationLocked(release ProjectReleaseSet, previousID string, at time.Time, stagedFlags *FeatureFlagVersion) {
	scope := FeatureFlagScope{AccountID: release.AccountID, ProjectID: release.ProjectID}
	var version int64
	for _, env := range m.projectEnvironments {
		if env.ProjectID == scope.ProjectID && env.AccountID == scope.AccountID && env.Slug == release.EnvironmentSlug {
			scope.EnvironmentID = env.ID
			versions := m.featureFlagVersions[env.ID]
			if stagedFlags != nil && stagedFlags.EnvironmentID == env.ID {
				version = stagedFlags.Version
			} else if len(versions) > 0 {
				version = versions[len(versions)-1].Version
			}
			break
		}
	}
	activationID := uuid.NewString()
	previous := m.projectReleaseSets[previousID]
	if previousID != "" && previousID != release.ID {
		m.recordProjectReleaseEndLocked(previousID, at)
	}
	m.recordProjectReleaseActivationEventLocked(scope.EnvironmentID, activationID, previous, release, at)
	if m.projectReleaseActivations == nil {
		m.projectReleaseActivations = make(map[string][]deploymentReleaseReceipt)
	}
	for _, member := range release.Members {
		previousDeployment := releaseMemberForApp(previous, member.AppID)
		if previousDeployment == member.DeploymentID {
			continue
		}
		var fallback []api.ReleaseDiffServingRelease
		if previousID == "" {
			fallback = m.projectActivationFallbackLocked(member.AppID, release.EnvironmentSlug)
			if len(fallback) == 1 && fallback[0].DeploymentID == member.DeploymentID {
				continue
			}
		}
		activation := &api.ReleaseDiffProjectActivation{
			ID: activationID, ReleaseID: release.ID, Environment: release.EnvironmentSlug,
			PreviousReleaseID: previousID, PreviousDeploymentID: previousDeployment,
		}
		previousReceipts := m.projectReleaseActivations[previousDeployment]
		for i := len(previousReceipts) - 1; i >= 0; i-- {
			receipt := previousReceipts[i]
			prior := receipt.baseline.ProjectActivation
			if receipt.flagScope.ProjectID == scope.ProjectID && prior.Environment == release.EnvironmentSlug {
				activation.PreviousActivationID = prior.ID
				break
			}
		}
		m.projectReleaseActivations[member.DeploymentID] = append(m.projectReleaseActivations[member.DeploymentID], deploymentReleaseReceipt{
			baseline: api.ReleaseDiffBaseline{
				Source: api.ReleaseDiffRecordedAtProjectActivation, RecordedAt: at.Format(time.RFC3339Nano),
				ProjectActivation: activation, ServingBefore: fallback,
			},
			baselineSnapshot: m.captureProjectActivationBaselineLocked(member, previousDeployment, fallback, at),
			flagScope:        scope, flagVersion: version, recordedAt: at,
		})
	}
}

func (m *MemStore) projectActivationFallbackLocked(appID, environment string) []api.ReleaseDiffServingRelease {
	var serving []Deployment
	for _, deployment := range m.deployments {
		if deployment.AppID == appID && deploymentServing(deployment) && sameServingLane(environment, deployment.Scope) {
			serving = append(serving, deployment)
		}
	}
	if IsProductionScope(environment) {
		serving = ProductionRoutingDeployments(serving)
	}
	sort.Slice(serving, func(i, j int) bool {
		if serving[i].TrafficPercent != serving[j].TrafficPercent {
			return serving[i].TrafficPercent > serving[j].TrafficPercent
		}
		return serving[i].ID < serving[j].ID
	})
	out := make([]api.ReleaseDiffServingRelease, 0, len(serving))
	for _, deployment := range serving {
		out = append(out, api.ReleaseDiffServingRelease{
			DeploymentID: deployment.ID, Revision: deployment.Revision, Scope: normalizedDeploymentScope(deployment.Scope),
			TrafficPercent: deployment.TrafficPercent,
		})
	}
	return out
}
