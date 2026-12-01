package state

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

type CanaryCachePrestageCandidate struct {
	Deployment  Deployment
	PlanVersion time.Time
}

func (s *PgStore) ListCanaryCachePrestageCandidates(ctx context.Context, after string, limit int) ([]CanaryCachePrestageCandidate, error) {
	cursor := uuid.Nil.String()
	if after != "" {
		cursor = after
	}
	rows, err := publishdb.New().ListCanaryCachePrestageCandidates(ctx, s.pool, publishdb.ListCanaryCachePrestageCandidatesParams{
		AfterDeploymentID: mustPgUUID(cursor), MaxRows: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	candidates := make([]CanaryCachePrestageCandidate, 0, len(rows))
	for _, row := range rows {
		candidates = append(candidates, CanaryCachePrestageCandidate{
			PlanVersion: row.PlanUpdatedAt.Time,
			Deployment: Deployment{
				ID: pgUUIDString(row.ID), AppID: pgUUIDString(row.AppID), CanaryPreset: row.CanaryPreset,
				CanaryStages: row.CanaryStages, CanaryStepStartedAt: &row.CanaryStepStartedAt.Time,
				CanaryStep: int(row.CanaryStep), CanaryTotalSteps: int(row.CanaryTotalSteps),
			},
		})
	}
	return candidates, nil
}

// QueueCanaryCachePrestage pins the exact stage and saved plan while leaving
// traffic unchanged. The normal preparation worker captures the batch.
func (s *PgStore) QueueCanaryCachePrestage(ctx context.Context, candidate CanaryCachePrestageCandidate) error {
	dep := candidate.Deployment
	if dep.CanaryStepStartedAt == nil || candidate.PlanVersion.IsZero() {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockPreparedCachePromotion(ctx, tx, dep.AppID); err != nil {
		return err
	}
	q := publishdb.New()
	selector := publishdb.LockCanaryCachePrestageCandidateParams{
		AppID: mustPgUUID(dep.AppID), DeploymentID: mustPgUUID(dep.ID), Step: int32(dep.CanaryStep),
		StepStartedAt: pgtypeFromTime(*dep.CanaryStepStartedAt), PlanUpdatedAt: pgtypeFromTime(candidate.PlanVersion),
	}
	policy, err := q.LockCanaryCachePrestageCandidate(ctx, tx, selector)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := q.QueueCanaryCachePreparation(ctx, tx, publishdb.QueueCanaryCachePreparationParams{
		DeploymentID: selector.DeploymentID, AppID: selector.AppID, Step: selector.Step,
		PlanUpdatedAt: selector.PlanUpdatedAt, Policy: policy, Prestaged: true,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
