package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// BuildCacheEvidence belongs to one running claim. Requeued builds keep
// their build ID, so readers also check the start time of the attempt.
type BuildCacheEvidence struct {
	BuildID   string                   `json:"build_id"`
	StartedAt time.Time                `json:"started_at"`
	Decision  api.DeploymentBuildCache `json:"decision"`
}

func validCacheDecision(c api.DeploymentBuildCache) bool {
	switch c.Reason {
	case api.CacheReasonSourceChanged, api.CacheReasonRecipeChanged:
		return c.Status == "miss" && c.PreviousDeployment != ""
	case api.CacheReasonEntryMissing, api.CacheReasonBuilderUnavailable, api.CacheReasonCacheUnavailable,
		api.CacheReasonLeaseFailed, api.CacheReasonReuseUnavailable:
		return c.Status == "miss" && c.PreviousDeployment == ""
	case api.CacheReasonEntryInvalid, api.CacheReasonSourceMapsInvalid, api.CacheReasonBuilderChanged, api.CacheReasonOriginUnverified:
		return c.Status == "invalidated" && c.PreviousDeployment == ""
	}
	return false
}

// DeploymentCacheDecision returns only facts for the associated build.
// Older workers already provide enough information for a hit or clean build.
func DeploymentCacheDecision(d Deployment, b Build) *api.DeploymentBuildCache {
	if d.ID == "" || d.BuildID == "" || b.ID != d.BuildID || b.DeploymentID != d.ID || b.Status == BuildQueued {
		return nil
	}
	switch b.CacheStatus {
	case "hit":
		return &api.DeploymentBuildCache{Status: b.CacheStatus, Reason: api.CacheReasonExactMatch}
	case api.BuildCacheBypassed:
		return &api.DeploymentBuildCache{Status: b.CacheStatus, Reason: api.CacheReasonCleanRebuild}
	case "miss", "invalidated":
		var stages StageState
		if json.Unmarshal(d.StageState, &stages) != nil {
			return nil
		}
		e := stages.BuildCache
		if e != nil && e.BuildID == b.ID && !b.StartedAt.IsZero() && e.StartedAt.Equal(b.StartedAt) &&
			e.Decision.Status == b.CacheStatus && validCacheDecision(e.Decision) {
			return &e.Decision
		}
	}
	return nil
}

func cacheEvidence(claim Build, c api.DeploymentBuildCache) (*BuildCacheEvidence, error) {
	if !validCacheDecision(c) || c.PreviousDeployment == claim.DeploymentID || claim.StartedAt.IsZero() {
		return nil, errors.New("state: invalid cache evidence")
	}
	return &BuildCacheEvidence{BuildID: claim.ID, StartedAt: claim.StartedAt, Decision: c}, nil
}

func (s *PgStore) RecordBuildCacheEvidence(ctx context.Context, claim Build, c api.DeploymentBuildCache) error {
	e, err := cacheEvidence(claim, c)
	if err != nil {
		return err
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	n, err := sqlc.New().RecordBuildCacheEvidence(ctx, s.pool, sqlc.RecordBuildCacheEvidenceParams{
		Evidence: data, DeploymentID: mustPgUUID(claim.DeploymentID), BuildID: mustPgUUID(claim.ID),
		ClaimStartedAt: pgtype.Timestamptz{Time: claim.StartedAt, Valid: true}, CacheStatus: c.Status,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (m *MemStore) RecordBuildCacheEvidence(_ context.Context, claim Build, c api.DeploymentBuildCache) error {
	e, err := cacheEvidence(claim, c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.builds[claim.ID]
	if !ok || b.Status != BuildRunning || b.DeploymentID != claim.DeploymentID || !b.StartedAt.Equal(claim.StartedAt) || b.CacheStatus != c.Status {
		return ErrNotFound
	}
	d, ok := m.deployments[claim.DeploymentID]
	if !ok || d.BuildID != b.ID || (d.Status != DeployPending && d.Status != DeployBuilding) {
		return ErrNotFound
	}
	var stages StageState
	if len(d.StageState) > 0 {
		if err := json.Unmarshal(d.StageState, &stages); err != nil {
			return err
		}
	}
	stages.BuildCache = e
	d.StageState, err = json.Marshal(stages)
	if err != nil {
		return err
	}
	m.putDeploymentLocked(d.ID, d)
	return nil
}
