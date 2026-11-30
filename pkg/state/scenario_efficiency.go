package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) ReadScenarioEfficiency(ctx context.Context, account, run, workload, deployment string, from, until time.Time) (api.ScenarioEfficiencyEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	return routeAnalyticsReadTransaction(ctx, s, api.RouteAnalyticsQueryTimeout, pgx.RepeatableRead, func(db sqlc.DBTX) (api.ScenarioEfficiencyEvidence, error) {
		out := api.ScenarioEfficiencyEvidence{Status: "pending"}
		q := sqlc.New()
		owner, release := mustPgUUID(account), mustPgUUID(deployment)
		start, end := NewPgtypeTime(from), NewPgtypeTime(until)
		app, err := q.ReadScenarioEfficiencyApp(ctx, db, sqlc.ReadScenarioEfficiencyAppParams{
			AccountID: owner, RunID: run, Workload: workload, DeploymentID: release, WindowFrom: start, WindowUntil: end,
		})
		if err != nil {
			return out, mapErr(err)
		}
		now, err := q.RouteHealthClock(ctx, db)
		if err != nil || until.After(now.Time.Add(-api.RouteHealthIngestionLag)) {
			return out, err
		}
		gaps, err := q.RequestAnalyticsCoverageGaps(ctx, db, sqlc.RequestAnalyticsCoverageGapsParams{
			AppIds: []pgtype.UUID{app}, WindowFrom: start, WindowUntil: end,
		})
		if err != nil || len(gaps) != 0 {
			return out, err
		}
		traffic, err := q.ReadReleaseEfficiencyTraffic(ctx, db, sqlc.ReadReleaseEfficiencyTrafficParams{
			AppID: app, AccountID: owner, WindowFrom: start, WindowUntil: end, IncludeNonproduction: true,
		})
		if err != nil {
			return out, err
		}
		out.Requests, out.Successes = traffic.Requests, traffic.Successes
		if traffic.Truncated || traffic.Deployments > 1 || traffic.Deployments == 1 && traffic.DeploymentID != deployment {
			out.Status = "traffic_unavailable"
			return out, nil
		}
		if traffic.Successes == 0 {
			return out, nil
		}
		metered, err := q.ReadReleaseEfficiencyCompute(ctx, db, sqlc.ReadReleaseEfficiencyComputeParams{
			AppID: app, AccountID: owner, DeploymentID: release, WindowFrom: start, WindowUntil: end,
		})
		if err != nil {
			return out, err
		}
		if metered.BackgroundWork || metered.Unattributed {
			out.Status = "mixed_workload"
			return out, nil
		}
		if metered.CoveredMinutes != int64(until.Sub(from)/time.Minute) || metered.MbSeconds <= 0 {
			return out, nil
		}
		out.Status = "available"
		out.Metrics = releaseEfficiencyMeasurements(traffic, metered.MbSeconds)
		return out, nil
	})
}
