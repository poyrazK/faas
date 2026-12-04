package state

import (
	"context"
	"fmt"
	"iter"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// DeploymentServingHistoryStore answers whether a deployment ever took
// traffic. A superseded release that never served is a forward release, not
// a known-good rollback target (ADR-20261020085706 amendment 10).
type DeploymentServingHistoryStore interface {
	DeploymentServedBefore(ctx context.Context, deploymentID string) (bool, error)
}

// DeploymentServedBefore reports whether deploymentID serves now or stopped
// serving at some point (deployments.serving_ended_at). An unknown
// deployment is ErrNotFound.
func (s *PgStore) DeploymentServedBefore(ctx context.Context, deploymentID string) (bool, error) {
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return false, ErrNotFound
	}
	served, err := sqlc.New().DeploymentServedBefore(ctx, s.pool, id)
	if err != nil {
		return false, fmt.Errorf("state: deployment served before: %w", mapErr(err))
	}
	return served, nil
}

// ReleaseDiffPredecessorID seeks into an app and scope's deployment history.
// ErrNotFound means no eligible deployment predates the requested time.
func (s *PgStore) ReleaseDiffPredecessorID(ctx context.Context, appID, scope string, before time.Time) (string, error) {
	id, err := sqlc.New().ReleaseDiffPredecessorID(ctx, s.pool, sqlc.ReleaseDiffPredecessorIDParams{
		AppID: mustPgUUID(appID), Scope: normalizedDeploymentScope(scope), BeforeAt: pgtype.Timestamptz{Time: before, Valid: true},
	})
	if err != nil {
		return "", fmt.Errorf("state: find release diff predecessor: %w", mapErr(err))
	}
	return id, nil
}

// ReleaseDiffPredecessorID applies the same serving rules as PgStore.
func (m *MemStore) ReleaseDiffPredecessorID(_ context.Context, appID, scope string, before time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	app := m.apps[appID]
	scope = normalizedDeploymentScope(scope)
	served := func(d Deployment) bool {
		first := m.deploymentFirstTraffic[d.ID].recordedAt
		if (first.IsZero() || first.Before(before)) && servedRelease(d, scope) {
			return true
		}
		if scope == DefaultEnvScope {
			return false
		}
		for _, receipt := range m.projectReleaseActivations[d.ID] {
			if receipt.flagScope.ProjectID == app.ProjectID && receipt.flagScope.AccountID == app.AccountID &&
				receipt.baseline.ProjectActivation.Environment == scope && receipt.recordedAt.Before(before) {
				return true
			}
		}
		return false
	}
	previous, found := inferReleaseDiffPredecessor(maps.Values(m.deployments), appID, scope, before, served)
	if !found {
		return "", ErrNotFound
	}
	return previous.ID, nil
}

// InferReleaseDiffPredecessor selects from deployment rows when activation
// history is unavailable.
func InferReleaseDiffPredecessor(deployments []Deployment, to Deployment) (Deployment, bool) {
	scope := normalizedDeploymentScope(to.Scope)
	return inferReleaseDiffPredecessor(slices.Values(deployments), to.AppID, scope, to.CreatedAt, func(d Deployment) bool {
		return servedRelease(d, scope)
	})
}

func inferReleaseDiffPredecessor(deployments iter.Seq[Deployment], appID, scope string, before time.Time, served func(Deployment) bool) (Deployment, bool) {
	var best Deployment
	found := false
	for d := range deployments {
		if d.AppID != appID || normalizedDeploymentScope(d.Scope) != scope || !d.CreatedAt.Before(before) {
			continue
		}
		if !served(d) {
			continue
		}
		if !found || d.CreatedAt.After(best.CreatedAt) || (d.CreatedAt.Equal(best.CreatedAt) && d.ID > best.ID) {
			best, found = d, true
		}
	}
	return best, found
}

// Keep the row eligibility rules in sync with ReleaseDiffPredecessorID in
// release_review_queries.sql.
func servedRelease(d Deployment, scope string) bool {
	if AbortedCanaryCandidate(d) {
		return false
	}
	if d.ServingEndedAt != nil || deploymentServing(d) {
		return true
	}
	if d.Status == DeploySuperseded && d.TrafficPercent > 0 {
		return true
	}
	if d.TrafficPercentExplicit {
		return false
	}
	// Keep the legacy inference for rows that predate explicit traffic intent.
	if scope != DefaultEnvScope {
		return d.RolloutCompletedAt != nil || d.Status == DeployLive || d.Status == DeploySuperseded
	}
	return d.Status == DeploySuperseded && (d.RolloutCompletedAt != nil || len(d.StageState) == 0)
}

// DeploymentServedBefore mirrors PgStore.DeploymentServedBefore.
func (m *MemStore) DeploymentServedBefore(_ context.Context, deploymentID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deployments[deploymentID]
	if !ok {
		return false, ErrNotFound
	}
	return deploymentServing(d) || m.deploymentServedLocked(deploymentID), nil
}
