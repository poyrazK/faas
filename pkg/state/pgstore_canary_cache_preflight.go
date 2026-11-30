package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

// ClaimCanaryCachePreflight claims the first stage of one canary automatically,
// or claims an explicitly requested active stage for a saved plan version.
func (s *PgStore) ClaimCanaryCachePreflight(ctx context.Context, deploymentID, planVersion string) (CanaryCacheWork, error) {
	params := publishdb.ClaimCanaryCachePreflightParams{AttemptID: mustPgUUID(uuid.NewString())}
	if deploymentID != "" {
		id, idErr := parsePgUUID(deploymentID)
		version, versionErr := time.Parse(time.RFC3339Nano, planVersion)
		if idErr != nil || versionErr != nil {
			return CanaryCacheWork{}, ErrInvalidArgument
		}
		params.DeploymentID, params.PlanUpdatedAt = id, pgtype.Timestamptz{Time: version, Valid: true}
	}
	row, err := publishdb.New().ClaimCanaryCachePreflight(ctx, s.pool, params)
	if err != nil {
		return CanaryCacheWork{}, mapErr(err)
	}
	return CanaryCacheWork{
		AppID: pgUUIDString(row.AppID), DeploymentID: pgUUIDString(row.DeploymentID), AttemptID: pgUUIDString(row.AttemptID),
		Step: int(row.CanaryStep), PlanVersion: row.PlanUpdatedAt.Time.UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *PgStore) FinishCanaryCachePreflight(ctx context.Context, work CanaryCacheWork, result *api.DeploymentCachePreflight, retry bool) error {
	params := publishdb.FinishCanaryCachePreflightParams{
		DeploymentID: mustPgUUID(work.DeploymentID), AttemptID: mustPgUUID(work.AttemptID), Step: int32(work.Step), Retry: retry,
	}
	if result != nil {
		data, err := json.Marshal(result)
		if err != nil {
			return err
		}
		params.Result = data
	}
	count, err := publishdb.New().FinishCanaryCachePreflight(ctx, s.pool, params)
	if err == nil && count == 0 {
		return ErrConflict
	}
	return err
}

func (s *PgStore) ReadCanaryCachePreflight(ctx context.Context, deploymentID string) (*api.DeploymentCachePreflight, error) {
	data, err := publishdb.New().ReadCanaryCachePreflight(ctx, s.pool, mustPgUUID(deploymentID))
	if err != nil {
		return nil, mapErr(err)
	}
	var result api.DeploymentCachePreflight
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *PgStore) CanaryCacheFinalStepStats(ctx context.Context) (total, held int64, err error) {
	row, err := publishdb.New().CanaryCacheFinalStepStats(ctx, s.pool)
	return row.Total, row.Held, err
}
