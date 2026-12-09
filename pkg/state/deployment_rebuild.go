package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type DeploymentRebuildPlan struct {
	api.DeploymentRebuild
	Source          api.SourceReviewResponse
	Branch          string
	CommitCheck     string `json:",omitempty"`
	DeploymentCheck string
	StartedAt       time.Time `json:"-"`
	ClaimUntil      time.Time `json:"-"`
}

type DeploymentRebuildStore interface {
	SaveDeploymentRebuild(context.Context, DeploymentRebuildPlan) (DeploymentRebuildPlan, error)
	GetDeploymentRebuild(context.Context, string, string) (DeploymentRebuildPlan, error)
	ClaimDeploymentRebuild(context.Context, string, string, string) (bool, error)
	ReleaseDeploymentRebuildClaim(context.Context, string, string) error
}

func (s *PgStore) SaveDeploymentRebuild(ctx context.Context, plan DeploymentRebuildPlan) (DeploymentRebuildPlan, error) {
	plan.ID = uuid.NewString()
	review, err := json.Marshal(plan)
	if err != nil {
		return plan, err
	}
	expires, err := sqlc.New().SaveDeploymentRebuild(ctx, s.pool, sqlc.SaveDeploymentRebuildParams{
		ID: mustPgUUID(plan.ID), DeploymentID: mustPgUUID(plan.OriginalDeploymentID), Review: review,
	})
	plan.ExpiresAt = expires.Time
	return plan, mapErr(err)
}

func (s *PgStore) GetDeploymentRebuild(ctx context.Context, deploymentID, id string) (DeploymentRebuildPlan, error) {
	var plan DeploymentRebuildPlan
	row, err := sqlc.New().GetDeploymentRebuild(ctx, s.pool, sqlc.GetDeploymentRebuildParams{
		ID: mustPgUUID(id), DeploymentID: mustPgUUID(deploymentID),
	})
	if err != nil {
		return plan, mapErr(err)
	}
	if err := json.Unmarshal(row.Review, &plan); err != nil {
		return plan, err
	}
	plan.ExpiresAt, plan.StartedAt, plan.ClaimUntil = row.ExpiresAt.Time, row.StartedAt.Time, row.ClaimUntil.Time
	return plan, nil
}

func (s *PgStore) ClaimDeploymentRebuild(ctx context.Context, deploymentID, id, claimID string) (bool, error) {
	rows, err := sqlc.New().ClaimDeploymentRebuild(ctx, s.pool, sqlc.ClaimDeploymentRebuildParams{
		ID: mustPgUUID(id), DeploymentID: mustPgUUID(deploymentID), ClaimID: mustPgUUID(claimID),
	})
	return rows == 1, mapErr(err)
}

func (s *PgStore) ReleaseDeploymentRebuildClaim(ctx context.Context, id, claimID string) error {
	return mapErr(sqlc.New().ReleaseDeploymentRebuildClaim(ctx, s.pool, sqlc.ReleaseDeploymentRebuildClaimParams{
		ID: mustPgUUID(id), ClaimID: mustPgUUID(claimID),
	}))
}

func (d Deployment) RebuildSource() *api.DeploymentRebuildSource {
	var stages struct {
		Rebuild *api.DeploymentRebuildSource `json:"rebuild,omitempty"`
	}
	if json.Unmarshal(d.StageState, &stages) != nil {
		return nil
	}
	return stages.Rebuild
}

func (d Deployment) BypassesBuildCache() bool {
	rebuild := d.RebuildSource()
	return rebuild != nil && rebuild.CacheMode == api.DeploymentRebuildCacheBypass
}

// validateReviewedRebuild checks the policy under the app lock shared with
// policy updates. The regular release review checks the app and its releases.
func validateReviewedRebuild(d Deployment, policy api.DeploymentCheckPolicy) error {
	rebuild := d.RebuildSource()
	if rebuild == nil {
		return nil
	}
	if !api.ValidDeploymentResponseCheckID(rebuild.OriginalDeploymentID) || !api.ValidDeploymentRebuildCache(rebuild.CacheMode) ||
		d.ExpectedReview == nil || d.Kind != DeploymentKindGitHub || d.Scope != api.DefaultEnvScope || d.GitHubSourceRef != "" ||
		d.TrafficPercent != 0 || !d.TrafficPercentExplicit || d.StagedResponsePath() == "" {
		return ErrInvalidArgument
	}
	if !d.StagedDeploymentCheckPolicyMatches(d.StagedGitHubRequirement(), policy) {
		return ErrReleaseReviewChanged
	}
	return nil
}
