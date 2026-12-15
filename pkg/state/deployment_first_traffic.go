package state

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// DeploymentFirstTrafficStore reads the weighted routing set captured before
// a deployment first took traffic. ErrNotFound means no receipt was recorded.
type DeploymentFirstTrafficStore interface {
	DeploymentFirstTraffic(ctx context.Context, deploymentID string) (api.ReleaseDiffBaseline, error)
}

type DeploymentFeatureFlagSnapshot struct {
	Version    int64
	RecordedAt time.Time
	Config     *flags.Config
}

// DeploymentFeatureFlagSnapshotStore reads a pinned version with its evidence
// even if the environment and its version history have since been deleted.
type DeploymentFeatureFlagSnapshotStore interface {
	DeploymentFeatureFlagSnapshot(ctx context.Context, query DeploymentFeatureFlagSnapshotQuery) (DeploymentFeatureFlagSnapshot, error)
}

type DeploymentFeatureFlagSnapshotQuery struct {
	AccountID, AppID, DeploymentID string
	ActivationID                   string
	Before                         time.Time
}

type deploymentReleaseReceipt struct {
	baseline         api.ReleaseDiffBaseline
	baselineSnapshot *ProjectActivationBaselineSnapshot
	flagScope        FeatureFlagScope
	flagVersion      int64
	recordedAt       time.Time
}

func (s *PgStore) DeploymentFeatureFlagSnapshot(ctx context.Context, query DeploymentFeatureFlagSnapshotQuery) (DeploymentFeatureFlagSnapshot, error) {
	row, err := sqlc.New().ReadDeploymentFirstTrafficFlags(ctx, s.pool, sqlc.ReadDeploymentFirstTrafficFlagsParams{
		AccountID: mustPgUUID(query.AccountID), AppID: mustPgUUID(query.AppID), DeploymentID: mustPgUUID(query.DeploymentID),
		ActivationID: mustPgUUID(query.ActivationID), BeforeAt: pgtype.Timestamptz{Time: query.Before, Valid: !query.Before.IsZero()},
	})
	if err != nil {
		return DeploymentFeatureFlagSnapshot{}, mapErr(err)
	}
	out := DeploymentFeatureFlagSnapshot{Version: row.FlagVersion.Int64, RecordedAt: row.RecordedAt.Time}
	switch {
	case out.Version == 0:
		out.Config = &flags.Config{}
	case len(row.Config) > 0:
		out.Config = &flags.Config{}
		if err := json.Unmarshal(row.Config, out.Config); err != nil {
			return DeploymentFeatureFlagSnapshot{}, fmt.Errorf("state: decode deployment feature flags: %w", err)
		}
	}
	return out, nil
}

func (s *PgStore) DeploymentFirstTraffic(ctx context.Context, deploymentID string) (api.ReleaseDiffBaseline, error) {
	row, err := sqlc.New().ReadDeploymentFirstTraffic(ctx, s.pool, mustPgUUID(deploymentID))
	if err != nil {
		return api.ReleaseDiffBaseline{}, mapErr(err)
	}
	baseline := api.ReleaseDiffBaseline{
		Source: api.ReleaseDiffRecordedAtFirstTraffic, RecordedAt: row.RecordedAt.Time.UTC().Format(time.RFC3339Nano),
		EnteredAtFullTraffic: row.EnteredAtFullTraffic,
	}
	if err := json.Unmarshal(row.ServingBefore, &baseline.ServingBefore); err != nil {
		return api.ReleaseDiffBaseline{}, fmt.Errorf("state: decode first traffic baseline: %w", err)
	}
	return baseline, nil
}

func (m *MemStore) DeploymentFirstTraffic(_ context.Context, deploymentID string) (api.ReleaseDiffBaseline, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	receipt, ok := m.deploymentFirstTraffic[deploymentID]
	if !ok {
		return api.ReleaseDiffBaseline{}, ErrNotFound
	}
	baseline := receipt.baseline
	baseline.ServingBefore = slices.Clone(baseline.ServingBefore)
	return baseline, nil
}

func (m *MemStore) DeploymentFeatureFlagSnapshot(_ context.Context, query DeploymentFeatureFlagSnapshotQuery) (DeploymentFeatureFlagSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	deployment, exists := m.deployments[query.DeploymentID]
	app := m.apps[query.AppID]
	if !exists || deployment.AppID != query.AppID || app.AccountID != query.AccountID {
		return DeploymentFeatureFlagSnapshot{}, ErrNotFound
	}
	matches := func(receipt deploymentReleaseReceipt) bool {
		scope := receipt.flagScope
		return scope.EnvironmentID != "" && scope.ProjectID == app.ProjectID && scope.AccountID == query.AccountID &&
			(query.Before.IsZero() || receipt.recordedAt.Before(query.Before))
	}
	var receipt deploymentReleaseReceipt
	if first := m.deploymentFirstTraffic[query.DeploymentID]; query.ActivationID == "" && matches(first) {
		receipt = first
	}
	for _, candidate := range m.projectReleaseActivations[query.DeploymentID] {
		if matches(candidate) && (query.ActivationID == "" || candidate.baseline.ProjectActivation.ID == query.ActivationID) &&
			(receipt.recordedAt.IsZero() || candidate.recordedAt.Before(receipt.recordedAt)) {
			receipt = candidate
		}
	}
	if receipt.recordedAt.IsZero() {
		return DeploymentFeatureFlagSnapshot{}, ErrNotFound
	}
	out := DeploymentFeatureFlagSnapshot{Version: receipt.flagVersion, RecordedAt: receipt.recordedAt}
	if out.Version == 0 {
		out.Config = &flags.Config{}
		return out, nil
	}
	for _, row := range m.featureFlagVersions[receipt.flagScope.EnvironmentID] {
		if row.Version == out.Version {
			config := cloneFeatureFlags(row).Config
			out.Config = &config
			break
		}
	}
	return out, nil
}

// recordFirstTrafficLocked must run before changing any sibling's traffic.
// The caller has validated the mutation and holds m.mu.
func (m *MemStore) recordFirstTrafficLocked(next Deployment) {
	if !deploymentServing(next) || m.deploymentServedLocked(next.ID) {
		return
	}
	old := m.deployments[next.ID]
	if deploymentServing(old) || old.Status == DeploySuperseded || old.Status == "parked" {
		return
	}
	if _, recorded := m.deploymentFirstTraffic[next.ID]; recorded {
		return
	}
	scope := normalizedDeploymentScope(next.Scope)
	lane := scope
	if IsProductionScope(scope) {
		lane = "production"
	}
	_, graphMember, err := m.resolveProjectReleaseLocked(next.AppID, lane, "")
	if err != nil || graphMember != "" {
		return
	}
	var serving []Deployment
	for _, sibling := range m.deployments {
		if sibling.AppID == next.AppID && sibling.ID != next.ID && deploymentServing(sibling) && sameServingLane(scope, sibling.Scope) {
			serving = append(serving, sibling)
		}
	}
	if IsProductionScope(scope) {
		serving = ProductionRoutingDeployments(serving)
	}
	sort.Slice(serving, func(i, j int) bool {
		if serving[i].TrafficPercent != serving[j].TrafficPercent {
			return serving[i].TrafficPercent > serving[j].TrafficPercent
		}
		return serving[i].ID < serving[j].ID
	})
	participants := make([]api.ReleaseDiffServingRelease, 0, len(serving))
	for _, sibling := range serving {
		participants = append(participants, api.ReleaseDiffServingRelease{
			DeploymentID: sibling.ID, Revision: sibling.Revision, Scope: normalizedDeploymentScope(sibling.Scope), TrafficPercent: sibling.TrafficPercent,
		})
	}
	if m.deploymentFirstTraffic == nil {
		m.deploymentFirstTraffic = make(map[string]deploymentReleaseReceipt)
	}
	recordedAt := time.Now().UTC()
	receipt := deploymentReleaseReceipt{
		baseline: api.ReleaseDiffBaseline{
			Source: api.ReleaseDiffRecordedAtFirstTraffic, RecordedAt: recordedAt.Format(time.RFC3339Nano), ServingBefore: participants,
			EnteredAtFullTraffic: next.TrafficPercent == 100,
		},
		recordedAt: recordedAt,
	}
	app := m.apps[next.AppID]
	if app.ProjectID != "" && app.PreviewOfSlug == "" {
		for _, env := range m.projectEnvironments {
			if env.ProjectID == app.ProjectID && env.AccountID == app.AccountID && env.Slug == lane {
				receipt.flagScope = FeatureFlagScope{AccountID: app.AccountID, ProjectID: app.ProjectID, EnvironmentID: env.ID}
				if versions := m.featureFlagVersions[env.ID]; len(versions) > 0 {
					receipt.flagVersion = versions[len(versions)-1].Version
				}
				break
			}
		}
	}
	m.deploymentFirstTraffic[next.ID] = receipt
}
