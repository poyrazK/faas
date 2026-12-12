package state

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrRouteAnalyticsTimeout reports a routes analytics read over retained
// request telemetry that ran past api.RouteAnalyticsQueryTimeout
// (ADR-20261026143210).
var ErrRouteAnalyticsTimeout = errors.New("route analytics read exceeded its time budget")

// routeAnalyticsRead runs fn in a read-only transaction whose
// statement_timeout is api.RouteAnalyticsQueryTimeout, so one large app's
// window cannot hold a Postgres backend for minutes. A cancelled statement
// returns ErrRouteAnalyticsTimeout.
func routeAnalyticsRead[T any](ctx context.Context, s *PgStore, fn func(sqlc.DBTX) (T, error)) (T, error) {
	return routeAnalyticsReadWithin(ctx, s, api.RouteAnalyticsQueryTimeout, fn)
}

func routeAnalyticsReadWithin[T any](ctx context.Context, s *PgStore, timeout time.Duration, fn func(sqlc.DBTX) (T, error)) (T, error) {
	return routeAnalyticsReadTransaction(ctx, s, timeout, "", fn)
}

func routeAnalyticsReadTransaction[T any](ctx context.Context, s *PgStore, timeout time.Duration, isolation pgx.TxIsoLevel, fn func(sqlc.DBTX) (T, error)) (T, error) {
	var zero T
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: isolation})
	if err != nil {
		return zero, mapErr(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := setRouteAnalyticsStatementTimeout(ctx, tx, timeout); err != nil {
		return zero, mapErr(err)
	}
	out, err := fn(tx)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "57014" {
			return zero, ErrRouteAnalyticsTimeout
		}
		return zero, err
	}
	return out, mapErr(tx.Commit(ctx))
}

func setRouteAnalyticsStatementTimeout(ctx context.Context, db sqlc.DBTX, timeout time.Duration) error {
	_, err := db.Exec(ctx, `select set_config('statement_timeout', $1, true)`, strconv.FormatInt(timeout.Milliseconds(), 10))
	return err
}

func (s *PgStore) RequestTelemetrySlowRoutes(ctx context.Context, arg sqlc.RequestTelemetrySlowRoutesParams) ([]sqlc.RequestTelemetrySlowRoutesRow, error) {
	return routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) ([]sqlc.RequestTelemetrySlowRoutesRow, error) {
		return s.appErrorsQueries().RequestTelemetrySlowRoutes(ctx, db, arg)
	})
}

func (s *PgStore) ReadRouteTraffic(ctx context.Context, arg sqlc.ReadRouteTrafficParams) (sqlc.ReadRouteTrafficRow, error) {
	return routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) (sqlc.ReadRouteTrafficRow, error) {
		return sqlc.New().ReadRouteTraffic(ctx, db, arg)
	})
}

func (s *PgStore) RouteReleaseCandidateInEnvironment(ctx context.Context, arg sqlc.RouteReleaseCandidateInEnvironmentParams) (bool, error) {
	return routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) (bool, error) {
		return sqlc.New().RouteReleaseCandidateInEnvironment(ctx, db, arg)
	})
}

func (s *PgStore) ListRouteTrafficReleases(ctx context.Context, arg sqlc.ListRouteTrafficReleasesParams) ([]sqlc.ListRouteTrafficReleasesRow, error) {
	return routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) ([]sqlc.ListRouteTrafficReleasesRow, error) {
		return sqlc.New().ListRouteTrafficReleases(ctx, db, arg)
	})
}

func (s *PgStore) ReadRouteReleaseOverlap(ctx context.Context, arg sqlc.ReadRouteReleaseOverlapParams) ([]sqlc.ReadRouteReleaseOverlapRow, error) {
	return routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) ([]sqlc.ReadRouteReleaseOverlapRow, error) {
		return sqlc.New().ReadRouteReleaseOverlap(ctx, db, arg)
	})
}

func (s *PgStore) ReadRouteReleaseWindow(ctx context.Context, arg sqlc.ReadRouteReleaseWindowParams) ([]sqlc.ReadRouteReleaseWindowRow, error) {
	return routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) ([]sqlc.ReadRouteReleaseWindowRow, error) {
		return sqlc.New().ReadRouteReleaseWindow(ctx, db, arg)
	})
}

// RequestTelemetryCompleteness checks retained gateway delivery intervals,
// historical app gaps, and apid pending/lost rollup windows in [from, until).
// Current node state cannot overwrite historical evidence. Missing proof is
// reported as telemetry_coverage_unknown; an empty list proves full delivery.
func (s *PgStore) RequestTelemetryCompleteness(ctx context.Context, appID string, from, until time.Time) ([]string, error) {
	return pgRequestAnalyticsCoverageGaps(ctx, s.pool, appID, from, until, false)
}

// RequestTelemetryCaptureCompleteness distinguishes a gateway that can still
// deliver the comparison window from an expired delivery watermark.
func (s *PgStore) RequestTelemetryCaptureCompleteness(ctx context.Context, appID string, from, until time.Time) ([]string, error) {
	id, err := uuid.Parse(appID)
	if err != nil {
		return nil, fmt.Errorf("request telemetry capture completeness: app id: %w", err)
	}
	rows, err := sqlc.New().RequestTelemetryCaptureCoverageGaps(ctx, s.pool, sqlc.RequestTelemetryCaptureCoverageGapsParams{
		AppIds:            []pgtype.UUID{NewPgtypeUUID(id)},
		WindowFrom:        NewPgtypeTime(from),
		WindowUntil:       NewPgtypeTime(until),
		RetryWatermarkLag: true,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	gaps := make([]string, 0, len(rows))
	for _, row := range rows {
		gaps = append(gaps, row.Reason)
	}
	return gaps, nil
}

// RouteReleaseTelemetryCompleteness checks delivery through completionUntil
// for gateways that could have admitted requests in [from, admissionUntil).
func (s *PgStore) RouteReleaseTelemetryCompleteness(ctx context.Context, appID string, from, admissionUntil, completionUntil time.Time) ([]string, error) {
	return pgRequestAnalyticsCohortCoverageGaps(ctx, s.pool, appID, from, admissionUntil, completionUntil, false)
}

func pgRequestAnalyticsCoverageGaps(ctx context.Context, db sqlc.DBTX, appID string, from, until time.Time, rollups bool) ([]string, error) {
	return pgRequestAnalyticsCohortCoverageGaps(ctx, db, appID, from, until, until, rollups)
}

func pgRequestAnalyticsCohortCoverageGaps(ctx context.Context, db sqlc.DBTX, appID string, from, admissionUntil, completionUntil time.Time, rollups bool) ([]string, error) {
	id, err := uuid.Parse(appID)
	if err != nil {
		return nil, fmt.Errorf("request telemetry completeness: app id: %w", err)
	}
	rows, err := sqlc.New().RequestAnalyticsCoverageGaps(ctx, db, sqlc.RequestAnalyticsCoverageGapsParams{
		Rollups: rollups, AppIds: []pgtype.UUID{NewPgtypeUUID(id)},
		WindowFrom:     pgtype.Timestamptz{Time: from, Valid: true},
		AdmissionUntil: pgtype.Timestamptz{Time: admissionUntil, Valid: true},
		WindowUntil:    pgtype.Timestamptz{Time: completionUntil, Valid: true},
	})
	if err != nil {
		return nil, mapErr(err)
	}
	gaps := make([]string, 0, len(rows))
	for _, row := range rows {
		gaps = append(gaps, row.Reason)
	}
	return gaps, nil
}
