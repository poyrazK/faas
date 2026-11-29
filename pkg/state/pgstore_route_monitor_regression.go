package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routemonitor"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func routeMonitorRegressionEnabled() bool {
	return os.Getenv("FAAS_ROUTE_MONITOR_REGRESSION_SHADOW") == "1"
}

func (s *PgStore) readRouteMonitorRegression(ctx context.Context, accountID string, report api.RouteMonitorReport) *api.RouteMonitorRegressionShadow {
	if !routeMonitorRegressionEnabled() || report.DeploymentID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	body, err := sqlc.New().ReadRouteMonitorRegressionShadow(ctx, s.pool, sqlc.ReadRouteMonitorRegressionShadowParams{
		AccountID: accountID, AppID: report.AppID,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.WarnContext(ctx, "read route regression shadow", "app_id", report.AppID, "err", err)
		}
		return nil
	}
	var shadow api.RouteMonitorRegressionShadow
	if err := json.Unmarshal(body, &shadow); err != nil {
		slog.WarnContext(ctx, "decode route regression shadow", "app_id", report.AppID, "err", err)
		return nil
	}
	if shadow.DeploymentID != report.DeploymentID || shadow.Revision != report.Revision {
		return nil
	}
	return &shadow
}

type routeRegressionSelector struct {
	Method         string `json:"method"`
	Path           string `json:"path"`
	BudgetMS       int64  `json:"budget_ms"`
	AmbiguousUpper int    `json:"ambiguous_upper"`
}

// Evaluate shadow evidence only after the production monitor has committed.
// Failure or lock contention in this transaction cannot delay that monitor's
// next scheduled check or change its notification and rollback decisions.
func (s *PgStore) updateRouteMonitorRegression(ctx context.Context, accountID string, report api.RouteMonitorReport) error {
	if !routeMonitorRegressionEnabled() || report.ObservationAnchor == nil || report.DeploymentID == "" {
		return nil
	}
	until := routemonitor.RegressionWindowEnd(report.CheckedAt)
	currentFrom := until.Add(-routemonitor.RegressionWindow)
	baselineFrom := currentFrom.Add(-routemonitor.RegressionWindow)
	if baselineFrom.Before(*report.ObservationAnchor) {
		baselineFrom = currentFrom
	}
	routes := make([]routeRegressionSelector, 0, len(report.Routes))
	for _, finding := range report.Routes {
		route := finding.Route
		if route.MaxP95MS > 0 {
			routes = append(routes, routeRegressionSelector{
				Method: route.Method, Path: route.Path, BudgetMS: route.MaxP95MS,
				AmbiguousUpper: api.RequestTelemetryLatencyBucketUpperBound(int(route.MaxP95MS)),
			})
		}
	}
	if len(routes) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return fmt.Errorf("begin route regression shadow: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	body, err := q.LockRouteMonitorRegressionShadow(ctx, tx, sqlc.LockRouteMonitorRegressionShadowParams{
		AccountID: accountID, AppID: report.AppID, Revision: report.Revision, DeploymentID: report.DeploymentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lock route regression shadow: %w", err)
	}
	var prior routemonitor.RegressionState
	if err := json.Unmarshal(body, &prior); err != nil {
		return fmt.Errorf("decode route regression shadow: %w", err)
	}
	if err := archiveRouteRegressionRollback(ctx, tx, accountID, report, until); err != nil {
		return fmt.Errorf("archive route regression rollback: %w", err)
	}
	if currentFrom.Before(*report.ObservationAnchor) ||
		prior.Revision == report.Revision && prior.DeploymentID == report.DeploymentID && !until.After(prior.WindowUntil) {
		return tx.Commit(ctx)
	}

	status, observations, err := routeMonitorRegressionObservations(ctx, tx, accountID, report, routes, baselineFrom, currentFrom, until)
	if err != nil {
		return fmt.Errorf("read route regression observations: %w", err)
	}
	shadow := routemonitor.UpdateRegressionState(prior, report, until, status, observations)
	if err := archiveRouteRegressions(ctx, tx, accountID, report.AppID, report.CustomerGroupBy, prior.RouteMonitorRegressionShadow, shadow.RouteMonitorRegressionShadow); err != nil {
		return fmt.Errorf("archive route regressions: %w", err)
	}
	body, err = json.Marshal(shadow)
	if err != nil {
		return fmt.Errorf("encode route regression shadow: %w", err)
	}
	if err := q.WriteRouteMonitorRegressionShadow(ctx, tx, sqlc.WriteRouteMonitorRegressionShadowParams{
		AccountID: accountID, AppID: report.AppID, Shadow: body,
	}); err != nil {
		return fmt.Errorf("write route regression shadow (%d bytes): %w", len(body), err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit route regression shadow: %w", err)
	}
	slog.InfoContext(ctx, "route regression shadow evaluation", "app_id", report.AppID,
		"deployment_id", report.DeploymentID, "revision", report.Revision, "window_until", until,
		"status", shadow.Status, "configured_routes", len(routes), "scored_routes", shadow.ScoredRoutes)
	for _, incident := range shadow.Incidents {
		if incident.Current.Until.Equal(until) && (incident.Status == "recovered" || incident.OpenedAt.Equal(report.CheckedAt)) {
			index := slices.IndexFunc(report.Routes, func(f api.RouteMonitorFinding) bool {
				return f.Route.Method == incident.Method && f.Route.Path == incident.Path
			})
			slog.InfoContext(ctx, "route regression shadow transition", "app_id", report.AppID,
				"deployment_id", report.DeploymentID, "revision", report.Revision, "window_until", until,
				"checked_at", report.CheckedAt, "route_index", index, "incident_id", incident.ID,
				"status", incident.Status, "excess_min", incident.ExcessMin)
		}
	}
	return nil
}

func routeMonitorRegressionObservations(ctx context.Context, db sqlc.DBTX, accountID string, report api.RouteMonitorReport, routes []routeRegressionSelector, baselineFrom, currentFrom, until time.Time) (string, []routemonitor.RegressionObservation, error) {
	q := sqlc.New()
	appID, err := uuid.Parse(report.AppID)
	if err != nil {
		return "", nil, err
	}
	coverage := sqlc.RequestAnalyticsCoverageGapsParams{
		AppIds: []pgtype.UUID{NewPgtypeUUID(appID)}, WindowFrom: NewPgtypeTime(baselineFrom), WindowUntil: NewPgtypeTime(until),
	}
	gaps, err := q.RequestAnalyticsCoverageGaps(ctx, db, coverage)
	if err != nil {
		return "", nil, err
	}
	if len(gaps) > 0 && baselineFrom.Before(currentFrom) {
		// An adjacent-window gap cannot invalidate a proven current window
		// compared against a previously saved opening baseline.
		baselineFrom = currentFrom
		coverage.WindowFrom = NewPgtypeTime(currentFrom)
		gaps, err = q.RequestAnalyticsCoverageGaps(ctx, db, coverage)
		if err != nil {
			return "", nil, err
		}
	}
	if len(gaps) > 0 {
		return "incomplete_telemetry", nil, nil
	}
	body, err := json.Marshal(routes)
	if err != nil {
		return "", nil, err
	}
	rows, err := q.RouteMonitorRegressionObservations(ctx, db, sqlc.RouteMonitorRegressionObservationsParams{
		Routes: body, AccountID: accountID, AppID: report.AppID, DeploymentID: report.DeploymentID,
		BaselineFrom: NewPgtypeTime(baselineFrom), CurrentFrom: NewPgtypeTime(currentFrom), WindowUntil: NewPgtypeTime(until),
	})
	if err != nil {
		return "", nil, err
	}
	budgets := make(map[[2]string]int64, len(routes))
	for _, route := range routes {
		budgets[[2]string{route.Method, route.Path}] = route.BudgetMS
	}
	observations := make([]routemonitor.RegressionObservation, 0, len(rows))
	for _, row := range rows {
		if row.Truncated {
			return "sample_limited", nil, nil
		}
		observations = append(observations, routemonitor.RegressionObservation{
			Route: api.RouteMonitorRoute{Method: row.RMethod, Path: row.RPath, MaxP95MS: budgets[[2]string{row.RMethod, row.RPath}]},
			Baseline: api.RouteMonitorRegressionWindow{From: baselineFrom, Until: currentFrom,
				Requests: row.BaselineRequests, BreachMin: row.BaselineMin, BreachMax: row.BaselineMax},
			Current: api.RouteMonitorRegressionWindow{From: currentFrom, Until: until,
				Requests: row.CurrentRequests, BreachMin: row.CurrentMin, BreachMax: row.CurrentMax},
		})
	}
	return "available", observations, nil
}

func (s *PgStore) ListWorkspaceRouteRegressions(ctx context.Context, arg sqlc.ListWorkspaceRouteRegressionsParams) ([]sqlc.ListWorkspaceRouteRegressionsRow, error) {
	if !routeMonitorRegressionEnabled() {
		return []sqlc.ListWorkspaceRouteRegressionsRow{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	return routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) ([]sqlc.ListWorkspaceRouteRegressionsRow, error) {
		return sqlc.New().ListWorkspaceRouteRegressions(ctx, db, arg)
	})
}

func (s *PgStore) ListWorkspaceRouteRegressionHistory(ctx context.Context, arg sqlc.ListWorkspaceRouteRegressionHistoryParams) ([]sqlc.ListWorkspaceRouteRegressionHistoryRow, error) {
	if !routeMonitorRegressionEnabled() {
		return []sqlc.ListWorkspaceRouteRegressionHistoryRow{}, nil
	}
	return routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) ([]sqlc.ListWorkspaceRouteRegressionHistoryRow, error) {
		return sqlc.New().ListWorkspaceRouteRegressionHistory(ctx, db, arg)
	})
}
