package apidserver

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// requestAnalyticsTotals returns the window's totals and its top groups.
// When the app's rollups cover the window they answer the counts and
// latencies (ADR-20261103113952), and the raw rows add only their sampled
// measures, within RequestAnalyticsSampledMeasuresTimeout; sampled reports
// whether they did. Otherwise both come from the raw rows.
func (s *server) requestAnalyticsTotals(ctx context.Context, app state.App, acct state.Account, window requestAnalyticsWindow, groupBy string, params sqlc.RequestTelemetryAnalyticsSummaryParams) (summaryRow sqlc.RequestTelemetryAnalyticsSummaryRow, groupRows []sqlc.RequestTelemetryAnalyticsByDimensionRow, sampled bool, err error) {
	byDimension := sqlc.RequestTelemetryAnalyticsByDimensionParams{
		AppID: params.AppID, AccountID: params.AccountID,
		ReceivedAt: params.ReceivedAt, ReceivedAt_2: params.ReceivedAt_2,
		GroupBy: groupBy, Limit: requestAnalyticsGroupLimit,
	}
	reader, covered := analyticsrollup.Covers(ctx, s.store, app.ID, window.From)
	if !covered && window.Status.Active() {
		return sqlc.RequestTelemetryAnalyticsSummaryRow{}, nil, false, analyticsrollup.ErrStatusFilterUncovered
	}
	if !covered && window.Value.Active() {
		return sqlc.RequestTelemetryAnalyticsSummaryRow{}, nil, false, analyticsrollup.ErrValueFilterUncovered
	}
	if covered {
		q := window.Value.Apply(analyticsrollup.Query{
			AppID: app.ID, AccountID: acct.ID, From: window.From, Until: window.Until, GroupBy: groupBy, Limit: requestAnalyticsGroupLimit,
			StatusMin: window.Status.Min, StatusMax: window.Status.Max,
		})
		groups, err := analyticsrollup.Read(ctx, reader, q)
		if err != nil {
			return sqlc.RequestTelemetryAnalyticsSummaryRow{}, nil, false, err
		}
		totals := groups
		if groupBy != "route" && !window.Value.Active() {
			// Each request is in one route row, so the route rows folded
			// into a single group are the window's totals.
			q.GroupBy, q.Limit = "route", 0
			if totals, err = analyticsrollup.Read(ctx, reader, q); err != nil {
				return sqlc.RequestTelemetryAnalyticsSummaryRow{}, nil, false, err
			}
		}
		summary := analyticsrollup.Summary(totals)
		if window.Status.Active() || window.Value.Active() {
			// The sampled measures are read over every request.
			return summary, analyticsrollup.ByDimension(groups, nil), false, nil
		}
		raw, ok := s.requestAnalyticsSampledMeasures(ctx, byDimension)
		return summary, analyticsrollup.ByDimension(groups, raw), ok, nil
	}
	summary, err := s.store.RequestTelemetryAnalyticsSummary(ctx, params)
	if err != nil {
		return sqlc.RequestTelemetryAnalyticsSummaryRow{}, nil, false, err
	}
	rows, err := s.store.RequestTelemetryAnalyticsByDimension(ctx, byDimension)
	return summary, rows, true, err
}

// requestAnalyticsSampledRead runs a raw read that only adds sampled detail
// (deployment metadata, CPU, latency of sampled rows) to an answer that is
// already whole without it. A failed read leaves the detail out (ok false)
// instead of failing the analytics; bounded caps it at
// RequestAnalyticsSampledMeasuresTimeout, for when the rollups answer the
// window and the raw read is the slow part. err is set only when the
// request itself was cancelled.
func requestAnalyticsSampledRead[T any](ctx context.Context, s *server, bounded bool, what string, read func(context.Context) (T, error)) (out T, ok bool, err error) {
	readCtx := ctx
	if bounded {
		var cancel context.CancelFunc
		readCtx, cancel = context.WithTimeout(ctx, api.RequestAnalyticsSampledMeasuresTimeout)
		defer cancel()
	}
	out, err = read(readCtx)
	if err == nil {
		return out, true, nil
	}
	var zero T
	if ctx.Err() != nil {
		return zero, false, ctx.Err()
	}
	if s.log != nil {
		s.log.Warn("request analytics sampled detail left out", "what", what,
			"timed_out", errors.Is(err, context.DeadlineExceeded) || errors.Is(err, state.ErrRouteAnalyticsTimeout), "err", err)
	}
	return zero, false, nil
}

// requestAnalyticsSampledMeasures reads the raw groups for the measures
// only sampled rows carry. They are optional in the response, so a slow
// read leaves them out instead of failing the analytics; ok reports
// whether they were read.
func (s *server) requestAnalyticsSampledMeasures(ctx context.Context, arg sqlc.RequestTelemetryAnalyticsByDimensionParams) ([]sqlc.RequestTelemetryAnalyticsByDimensionRow, bool) {
	rows, ok, _ := requestAnalyticsSampledRead(ctx, s, true, "sampled measures", func(ctx context.Context) ([]sqlc.RequestTelemetryAnalyticsByDimensionRow, error) {
		return s.store.RequestTelemetryAnalyticsByDimension(ctx, arg)
	})
	return rows, ok
}

func (s *server) requestAnalyticsTimeseriesRows(ctx context.Context, app state.App, acct state.Account, window requestAnalyticsWindow, route, method string, bucket time.Duration) ([]sqlc.RequestTelemetryAnalyticsTimeseriesRow, *sqlc.RequestTelemetryAnalyticsSummaryRow, error) {
	var bucketMinutes int32
	if bucket < time.Hour {
		bucketMinutes = int32(bucket / time.Minute)
	}
	reader, covered := analyticsrollup.Covers(ctx, s.store, app.ID, window.From)
	if !covered && window.Status.Active() {
		return nil, nil, analyticsrollup.ErrStatusFilterUncovered
	}
	if !covered && window.Value.Active() {
		return nil, nil, analyticsrollup.ErrValueFilterUncovered
	}
	if covered {
		groups, err := analyticsrollup.Read(ctx, reader, window.Value.Apply(analyticsrollup.Query{
			AppID: app.ID, AccountID: acct.ID, From: window.From, Until: window.Until,
			GroupBy: "route", Route: route, Method: method, Hourly: true, BucketMinutes: bucketMinutes,
			StatusMin: window.Status.Min, StatusMax: window.Status.Max,
		}))
		if err != nil {
			return nil, nil, err
		}
		var total *sqlc.RequestTelemetryAnalyticsSummaryRow
		if route != "" || window.Status.Active() || window.Value.Active() {
			summary := analyticsrollup.Summary(groups)
			total = &summary
		}
		return analyticsrollup.Timeseries(groups, window.From, window.Until, bucket), total, nil
	}
	rows, err := s.store.RequestTelemetryAnalyticsTimeseries(ctx, sqlc.RequestTelemetryAnalyticsTimeseriesParams{
		AppID:         stringToPgUUID(app.ID),
		AccountID:     stringToPgUUID(acct.ID),
		ReceivedAt:    pgtype.Timestamptz{Time: window.From, Valid: true},
		ReceivedAt2:   pgtype.Timestamptz{Time: window.Until, Valid: true},
		Route:         route,
		Method:        method,
		BucketMinutes: bucketMinutes,
	})
	if err != nil || route == "" || len(rows) == 0 {
		return rows, nil, err
	}
	last := rows[len(rows)-1]
	if last.BucketStart.Valid {
		return rows, nil, nil
	}
	return rows[:len(rows)-1], &sqlc.RequestTelemetryAnalyticsSummaryRow{
		Requests: last.Requests, ErrorRequests: last.ErrorRequests, ColdBoots: last.ColdBoots,
		P50Ms: last.P50Ms, P95Ms: last.P95Ms, P99Ms: last.P99Ms,
	}, nil
}

func (s *server) requestAnalyticsGroupedTimeseriesRows(ctx context.Context, app state.App, acct state.Account, window requestAnalyticsWindow, groupBy, route, method string) ([]sqlc.RequestTelemetryAnalyticsTimeseriesGroupedRow, error) {
	if analyticsrollup.SupportsFilter(groupBy, route, method) {
		if reader, ok := analyticsrollup.Covers(ctx, s.store, app.ID, window.From); ok {
			groups, err := analyticsrollup.Read(ctx, reader, analyticsrollup.Query{
				AppID: app.ID, AccountID: acct.ID, From: window.From, Until: window.Until,
				GroupBy: groupBy, Route: route, Method: method, Limit: requestAnalyticsGroupLimit, Hourly: true,
				StatusMin: window.Status.Min, StatusMax: window.Status.Max,
			})
			if err != nil {
				return nil, err
			}
			return analyticsrollup.TimeseriesGrouped(groups, window.From, window.Until), nil
		}
	}
	if window.Status.Active() {
		return nil, analyticsrollup.ErrStatusFilterUncovered
	}
	return s.store.RequestTelemetryAnalyticsTimeseriesGrouped(ctx, sqlc.RequestTelemetryAnalyticsTimeseriesGroupedParams{
		AppID:       stringToPgUUID(app.ID),
		AccountID:   stringToPgUUID(acct.ID),
		ReceivedAt:  pgtype.Timestamptz{Time: window.From, Valid: true},
		ReceivedAt2: pgtype.Timestamptz{Time: window.Until, Valid: true},
		GroupBy:     groupBy,
		Route:       route,
		Method:      method,
		Limit:       requestAnalyticsGroupLimit,
	})
}
