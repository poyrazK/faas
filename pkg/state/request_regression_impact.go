package state

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ExecutionPathHistoryRead struct {
	Hours           []sqlc.RequestAnalyticsExecutionPathHoursRow
	PreviousCovered bool
	CurrentCovered  bool
}

// ReadExecutionPathHistory reads the chart and the two comparisons from the
// same snapshot so late rollups cannot split their counts and coverage.
func (s *PgStore) ReadExecutionPathHistory(ctx context.Context, arg sqlc.RequestAnalyticsExecutionPathHoursParams, previousFrom, currentFrom time.Time) (ExecutionPathHistoryRead, error) {
	return routeAnalyticsReadTransaction(ctx, s, api.RouteAnalyticsQueryTimeout, pgx.RepeatableRead, func(db sqlc.DBTX) (out ExecutionPathHistoryRead, err error) {
		out.Hours, err = sqlc.New().RequestAnalyticsExecutionPathHours(ctx, db, arg)
		if err != nil || len(out.Hours) == 0 {
			return out, err
		}
		apps := []pgtype.UUID{arg.AppID}
		previous, err := executionPathCoveredApps(ctx, db, apps, previousFrom, currentFrom)
		if err != nil {
			return out, err
		}
		current, err := executionPathCoveredApps(ctx, db, apps, currentFrom, arg.WindowUntil.Time)
		out.PreviousCovered = len(previous) > 0
		out.CurrentCovered = len(current) > 0
		return out, err
	})
}

// RequestAnalyticsRegressionImpact reads coverage and ranked hourly rollups
// in one bounded workspace batch. Each query handles all authorized app IDs.
func (s *PgStore) RequestAnalyticsRegressionImpact(ctx context.Context, arg sqlc.RequestAnalyticsRegressionImpactParams) ([]sqlc.RequestAnalyticsRegressionImpactRow, error) {
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	return routeAnalyticsReadTransaction(ctx, s, api.RouteAnalyticsQueryTimeout, pgx.RepeatableRead, func(db sqlc.DBTX) ([]sqlc.RequestAnalyticsRegressionImpactRow, error) {
		previous, err := executionPathCoveredApps(ctx, db, arg.AppIds, arg.WindowFrom.Time, arg.CurrentFrom.Time)
		if err != nil {
			return nil, err
		}
		// The latest proof only matters for apps with a provable baseline.
		arg.CoveredAppIds, err = executionPathCoveredApps(ctx, db, previous, arg.CurrentFrom.Time, arg.WindowUntil.Time)
		if err != nil {
			return nil, err
		}
		return sqlc.New().RequestAnalyticsRegressionImpact(ctx, db, arg)
	})
}

func executionPathCoveredApps(ctx context.Context, db sqlc.DBTX, apps []pgtype.UUID, from, until time.Time) ([]pgtype.UUID, error) {
	if len(apps) == 0 {
		return []pgtype.UUID{}, nil
	}
	q := sqlc.New()
	covered, err := q.RequestExecutionPathHourlyCoverage(ctx, db, sqlc.RequestExecutionPathHourlyCoverageParams{
		AppIds: apps, CoveredBefore: NewPgtypeTime(from.Add(-api.RequestAnalyticsSettleLag)),
		WindowFrom: NewPgtypeTime(from), WindowUntil: NewPgtypeTime(until),
	})
	if err != nil || len(covered) == 0 {
		return covered, err
	}
	gaps, err := q.RequestAnalyticsCoverageGaps(ctx, db, sqlc.RequestAnalyticsCoverageGapsParams{
		AppIds: covered, Rollups: true,
		WindowFrom: NewPgtypeTime(from), WindowUntil: NewPgtypeTime(until),
	})
	if err != nil {
		return nil, err
	}
	blocked := make(map[pgtype.UUID]bool, len(gaps))
	for _, gap := range gaps {
		blocked[gap.AppID] = true
	}
	return slices.DeleteFunc(covered, func(id pgtype.UUID) bool { return blocked[id] }), nil
}
