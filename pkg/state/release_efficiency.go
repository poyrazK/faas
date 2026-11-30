package state

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ReadReleaseEfficiency compares the last full window before rollout traffic
// changed and the first full window after the release was promoted.
func (s *PgStore) ReadReleaseEfficiency(ctx context.Context, accountID, appID, deploymentID uuid.UUID, retention time.Duration) (api.ReleaseEfficiencyResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	return routeAnalyticsReadTransaction(ctx, s, api.RouteAnalyticsQueryTimeout, pgx.RepeatableRead, func(db sqlc.DBTX) (api.ReleaseEfficiencyResponse, error) {
		out := api.ReleaseEfficiencyResponse{DeploymentID: deploymentID.String(), MinimumSuccesses: releaseEfficiencyMinSuccesses}
		q := sqlc.New()
		app, account, deployment := NewPgtypeUUID(appID), NewPgtypeUUID(accountID), NewPgtypeUUID(deploymentID)
		target, err := q.ReadReleaseEfficiencyTarget(ctx, db, sqlc.ReadReleaseEfficiencyTargetParams{AccountID: account, AppID: app, DeploymentID: deployment})
		if err != nil {
			return out, mapErr(err)
		}
		if !IsProductionScope(target.Scope) || target.Status != string(DeployLive) || target.TrafficPercent != 100 ||
			target.RolloutState != "complete" || !target.RolloutCompletedAt.Valid || target.Split {
			out.Status = "sole_production_required"
			return out, nil
		}
		if target.RollbackActivation.Bool || (target.CanaryTotalSteps > 0 && !target.RolloutStartedAt.Valid) {
			out.Status = "rollout_window_unavailable"
			return out, nil
		}
		if !target.HasPredecessor {
			out.Status = "no_previous_release"
			return out, nil
		}
		now, err := q.RouteHealthClock(ctx, db)
		if err != nil {
			return out, err
		}
		started := target.RolloutCompletedAt.Time
		if target.RolloutStartedAt.Valid {
			started = target.RolloutStartedAt.Time
		}
		out.Baseline, out.Current = releaseEfficiencyWindows(started, target.RolloutCompletedAt.Time, out.DeploymentID)
		switch {
		case started.After(target.RolloutCompletedAt.Time):
			out.Baseline, out.Current = nil, nil
			out.Status = "rollout_window_unavailable"
		case out.Baseline.From.Before(now.Time.Add(-retention)):
			out.Status = "outside_retention"
		case out.Current.Until.After(now.Time.Add(-api.RouteHealthIngestionLag)):
			out.Status = "settling"
		default:
			err = readReleaseEfficiencyWindows(ctx, db, app, account, &out)
		}
		return out, err
	})
}

func readReleaseEfficiencyWindows(ctx context.Context, db sqlc.DBTX, app, account pgtype.UUID, out *api.ReleaseEfficiencyResponse) error {
	q := sqlc.New()
	windows := []*api.ReleaseEfficiencyWindow{out.Baseline, out.Current}
	var traffic [2]sqlc.ReadReleaseEfficiencyTrafficRow
	for i, window := range windows {
		from, until := NewPgtypeTime(window.From), NewPgtypeTime(window.Until)
		gaps, err := q.RequestAnalyticsCoverageGaps(ctx, db, sqlc.RequestAnalyticsCoverageGapsParams{
			AppIds: []pgtype.UUID{app}, WindowFrom: from, WindowUntil: until,
		})
		if err != nil {
			return err
		}
		if len(gaps) > 0 {
			out.Status = "incomplete_telemetry"
			return nil
		}
		traffic[i], err = q.ReadReleaseEfficiencyTraffic(ctx, db, sqlc.ReadReleaseEfficiencyTrafficParams{
			AppID: app, AccountID: account, WindowFrom: from, WindowUntil: until,
		})
		if err != nil {
			return err
		}
		if traffic[i].Truncated || traffic[i].TooManyRoutes {
			out.Status = "sample_limited"
			return nil
		}
		window.Requests, window.SuccessfulRequests = traffic[i].Requests, traffic[i].Successes
	}
	base, current := traffic[0], traffic[1]
	if base.Deployments > 1 || current.Deployments > 1 ||
		(base.Deployments == 1 && base.DeploymentID == out.DeploymentID) ||
		(current.Deployments == 1 && current.DeploymentID != out.DeploymentID) {
		out.Status = "mixed_traffic"
		return nil
	}
	if base.Successes < out.MinimumSuccesses || current.Successes < out.MinimumSuccesses {
		out.Status = "insufficient_traffic"
		return nil
	}
	stable, err := q.ReleaseEfficiencyBaselineServed(ctx, db, sqlc.ReleaseEfficiencyBaselineServedParams{
		AppID: app, DeploymentID: mustPgUUID(base.DeploymentID), WindowFrom: NewPgtypeTime(out.Baseline.From),
	})
	if err != nil {
		return err
	}
	if !stable {
		out.Status = "rollout_window_unavailable"
		return nil
	}
	out.Baseline.DeploymentID = base.DeploymentID
	comparable, err := releaseEfficiencyComparableTraffic(base, current)
	if err != nil {
		return err
	}
	if !comparable {
		out.Status = "traffic_changed"
		return nil
	}
	var compute [2]int64
	for i, window := range windows {
		metered, err := q.ReadReleaseEfficiencyCompute(ctx, db, sqlc.ReadReleaseEfficiencyComputeParams{
			AppID: app, AccountID: account, DeploymentID: mustPgUUID(window.DeploymentID),
			WindowFrom: NewPgtypeTime(window.From), WindowUntil: NewPgtypeTime(window.Until),
		})
		if err != nil {
			return err
		}
		if metered.BackgroundWork {
			out.Status = "mixed_workload"
			return nil
		}
		if metered.CoveredMinutes != int64(releaseEfficiencyWindow/time.Minute) || metered.Unattributed || metered.MbSeconds <= 0 {
			out.Status = "metering_incomplete"
			return nil
		}
		compute[i] = metered.MbSeconds
	}
	for i, window := range windows {
		window.Measurements = releaseEfficiencyMeasurements(traffic[i], compute[i])
	}
	change := 100 * (out.Current.Measurements.ComputeGBSecondsPer1000Successes/out.Baseline.Measurements.ComputeGBSecondsPer1000Successes - 1)
	out.Status, out.ComputeChangePercent = "available", &change
	return nil
}
