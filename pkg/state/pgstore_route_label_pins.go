package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type RouteLabelPin = sqlc.RouteLabelPinsRow

// RouteLabelPins returns app-level route pins and the scope's explicit budgets.
func (s *PgStore) RouteLabelPins(ctx context.Context, appID, scope string) ([]RouteLabelPin, error) {
	labels, err := sqlc.New().RouteLabelPins(ctx, s.pool, sqlc.RouteLabelPinsParams{AppID: appID, Scope: scope})
	if err != nil {
		return nil, fmt.Errorf("read route label pins: %w", err)
	}
	return labels, nil
}
