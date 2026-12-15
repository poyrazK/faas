package state

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type DebugRegressionIncidentReader interface {
	ReadDebugRegressionIncident(context.Context, pgtype.UUID) (sqlc.DebugRegressionIncident, error)
}

type DebugRegressionIncidentRepairWriter interface {
	RecordDebugRegressionIncidentRepair(context.Context, pgtype.UUID, pgtype.UUID, api.RegressionIncidentRepair) error
}

func (s *PgStore) ReadDebugRegressionIncident(ctx context.Context, id pgtype.UUID) (sqlc.DebugRegressionIncident, error) {
	row, err := sqlc.New().ReadDebugRegressionIncident(ctx, s.pool, id)
	return row, mapErr(err)
}

func (s *PgStore) RecordDebugRegressionIncidentRepair(ctx context.Context, incident, app pgtype.UUID, repair api.RegressionIncidentRepair) error {
	raw, err := json.Marshal(repair)
	if err != nil {
		return err
	}
	count, err := sqlc.New().RecordDebugRegressionIncidentRepair(ctx, s.pool, sqlc.RecordDebugRegressionIncidentRepairParams{
		IncidentID: incident, AppID: app, Repair: raw, PrNumber: int32(repair.PRNumber),
	})
	if err == nil && count == 0 {
		return ErrNotFound
	}
	return mapErr(err)
}
