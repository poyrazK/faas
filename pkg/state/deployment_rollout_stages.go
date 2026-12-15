package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type DeploymentRolloutStageStore interface {
	DeploymentRolloutStages(ctx context.Context, appID, baselineID, targetID string, selection api.DebugCompareRolloutStageRequest) ([]api.DebugCompareRolloutStage, error)
}

func (s *PgStore) DeploymentRolloutStages(ctx context.Context, appID, baselineID, targetID string, selection api.DebugCompareRolloutStageRequest) ([]api.DebugCompareRolloutStage, error) {
	var stageID pgtype.UUID
	if selection.ID != "" {
		stageID = mustPgUUID(selection.ID)
	}
	limit := int32(1)
	if selection.List {
		limit = api.ReleaseTimelineAuditRowsMax
	}
	rows, err := sqlc.New().ReadDeploymentRolloutStages(ctx, s.pool, sqlc.ReadDeploymentRolloutStagesParams{
		AppID: mustPgUUID(appID), BaselineID: mustPgUUID(baselineID), TargetID: mustPgUUID(targetID),
		StageID: stageID, Step: int32(selection.Step), StageLimit: limit,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]api.DebugCompareRolloutStage, 0, len(rows))
	for _, row := range rows {
		var end *time.Time
		if row.EndedAt.Valid {
			at := row.EndedAt.Time.UTC()
			end = &at
		}
		out = append(out, api.DebugCompareRolloutStage{
			ID: row.ID, Step: int(row.Step), TargetTrafficPercent: int(row.TargetPercent),
			StartedAt: row.StartedAt.Time.UTC(), EndedAt: end,
		})
	}
	return out, nil
}
