package state

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ReadCanaryImpact resolves the serving pair, checks raw telemetry
// completeness, and reads the same active-step snapshot.
func (s *PgStore) ReadCanaryImpact(ctx context.Context, accountID, appID, candidateID uuid.UUID, budget int) (api.CanaryImpactResponse, error) {
	out := api.CanaryImpactResponse{
		CanaryDeploymentID: candidateID.String(), BudgetMS: budget,
		MinimumRequests: api.RouteHealthMinRequests, Routes: []api.CanaryImpactRoute{},
	}
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	return routeAnalyticsReadTransaction(ctx, s, api.RouteAnalyticsQueryTimeout, pgx.RepeatableRead, func(db sqlc.DBTX) (api.CanaryImpactResponse, error) {
		candidate, err := pgRouteHealthDeployment(ctx, db, appID.String(), candidateID.String())
		if err != nil {
			return out, err
		}
		if candidate.Scope != "" && candidate.Scope != api.DefaultEnvScope {
			out.Status = "production_only"
			return out, nil
		}
		if candidate.Status != DeployLive || candidate.TrafficPercent <= 0 || candidate.TrafficPercent >= 100 ||
			candidate.CanaryTotalSteps <= 0 || candidate.CanaryStep >= candidate.CanaryTotalSteps || candidate.CanaryStepStartedAt == nil {
			out.Status = "inactive"
			return out, nil
		}
		q := sqlc.New()
		stableIDs, err := q.RouteHealthStableIDs(ctx, db, sqlc.RouteHealthStableIDsParams{
			AppID: appID.String(), DeploymentID: candidateID.String(),
		})
		if err != nil {
			return out, err
		}
		if len(stableIDs) != 1 {
			out.Status = "stable_unavailable"
			return out, nil
		}
		stableID, err := uuid.Parse(stableIDs[0])
		if err != nil || stableID == uuid.Nil || stableID == candidateID {
			return out, errors.New("invalid stable canary deployment pair")
		}
		out.StableDeploymentID = stableID.String()
		now, err := q.RouteHealthClock(ctx, db)
		if err != nil {
			return out, err
		}
		from, until := canaryImpactWindow(*candidate.CanaryStepStartedAt, now.Time)
		if !from.Before(until) {
			out.Status = "settling"
			return out, nil
		}
		out.From, out.Until = &from, &until
		gaps, err := q.RequestAnalyticsCoverageGaps(ctx, db, sqlc.RequestAnalyticsCoverageGapsParams{
			AppIds:     []pgtype.UUID{NewPgtypeUUID(appID)},
			WindowFrom: NewPgtypeTime(from), WindowUntil: NewPgtypeTime(until),
			// This view uses retained raw delivery, not general rollup delivery.
			Rollups: false,
		})
		if err != nil {
			return out, err
		}
		if len(gaps) > 0 {
			out.Status = "incomplete_telemetry"
			return out, nil
		}
		rows, err := q.RequestTelemetryCanaryImpact(ctx, db, sqlc.RequestTelemetryCanaryImpactParams{
			AppID: NewPgtypeUUID(appID), AccountID: NewPgtypeUUID(accountID),
			CanaryID: NewPgtypeUUID(candidateID), StableID: NewPgtypeUUID(stableID),
			WindowFrom: NewPgtypeTime(from), WindowUntil: NewPgtypeTime(until),
			BudgetMs: int32(budget), AmbiguousUpper: int32(api.RequestTelemetryLatencyBucketUpperBound(budget)),
			MinRequests: api.RouteHealthMinRequests,
		})
		if err != nil {
			return out, err
		}
		out.Status = "available"
		for _, row := range rows {
			if row.Truncated {
				out.Status = "sample_limited"
				break
			}
			out.MoreRoutes = row.MoreRoutes
			if row.Route == "" {
				continue
			}
			route := api.CanaryImpactRoute{
				Route: row.Route, Method: row.Method, Status: row.Status,
				ObservedCanaryRequests: row.ObservedCanaryRequests,
				Canary:                 api.ExecutionPathHistoryStats{Requests: row.CanaryRequests, OverBudgetMin: row.CanaryMin, OverBudgetMax: row.CanaryMax},
				Stable:                 api.ExecutionPathHistoryStats{Requests: row.StableRequests, OverBudgetMin: row.StableMin, OverBudgetMax: row.StableMax},
				MatchedMinutes:         make([]time.Time, 0, len(row.MatchedMinutes)),
			}
			for _, minute := range row.MatchedMinutes {
				route.MatchedMinutes = append(route.MatchedMinutes, minute.Time.UTC())
			}
			if row.Status != "insufficient_samples" {
				route.Expected = &api.CanaryImpactRange{Min: row.ExpectedMin, Max: row.ExpectedMax}
				route.Impact = &api.CanaryImpactRange{Min: row.ImpactMin, Max: row.ImpactMax}
			}
			out.Routes = append(out.Routes, route)
		}
		return out, nil
	})
}

func canaryImpactWindow(stepStarted, now time.Time) (time.Time, time.Time) {
	until := now.UTC().Add(-api.RouteHealthIngestionLag).Truncate(time.Minute)
	first := stepStarted.UTC().Truncate(time.Minute)
	if first.Before(stepStarted) {
		first = first.Add(time.Minute)
	}
	from := until.Add(-api.CanaryImpactMinutes * time.Minute)
	if first.After(from) {
		from = first
	}
	return from, until
}
