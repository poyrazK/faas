package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routehealth"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routeHealthImpactSelector struct {
	Method         string `json:"method"`
	Path           string `json:"path"`
	BudgetMS       int64  `json:"budget_ms"`
	AmbiguousUpper int    `json:"ambiguous_upper"`
}

func routeHealthImpactEvidence(report api.RouteHealthReport, d Deployment) (*api.RouteHealthCanaryImpactEvidence, []routeHealthImpactSelector) {
	if d.CanaryStepStartedAt == nil || d.Status != DeployLive || d.TrafficPercent <= 0 || d.TrafficPercent >= 100 ||
		d.CanaryTotalSteps <= 0 || d.CanaryStep >= d.CanaryTotalSteps || !IsProductionScope(normalizedDeploymentScope(d.Scope)) ||
		report.Reason == "telemetry_not_entitled" {
		return nil, nil
	}
	var selectors []routeHealthImpactSelector
	for _, route := range report.Routes {
		if route.MaxP95MS > 0 {
			selectors = append(selectors, routeHealthImpactSelector{Method: route.Method, Path: route.Path,
				BudgetMS: route.MaxP95MS, AmbiguousUpper: api.RequestTelemetryLatencyBucketUpperBound(int(route.MaxP95MS))})
		}
	}
	if len(selectors) == 0 {
		return nil, nil
	}
	out := &api.RouteHealthCanaryImpactEvidence{
		Status: "capture_unavailable", CanaryDeploymentID: report.DeploymentID, StableDeploymentID: report.StableDeploymentID,
		MinimumRequests: api.RouteHealthMinRequests, Routes: []api.RouteHealthCanaryImpactRoute{},
	}
	if report.StableDeploymentID == "" {
		out.Status = "stable_unavailable"
		return out, selectors
	}
	anchor := *d.CanaryStepStartedAt
	if report.ObservationAnchor != nil && report.ObservationAnchor.After(anchor) {
		anchor = *report.ObservationAnchor
	}
	from, until := canaryImpactWindow(anchor, report.CheckedAt)
	if !from.Before(until) {
		out.Status = "settling"
		return out, selectors
	}
	out.From, out.Until = &from, &until
	if report.Reason == routehealth.TelemetryIncomplete {
		out.Status = "incomplete_telemetry"
	}
	return out, selectors
}

// Read under a savepoint with a server-side deadline. The savepoint rollback
// clears both a failed optional read and its timeout before the gate continues.
func readRouteHealthImpactEvidence(ctx context.Context, parent pgx.Tx, accountID, appID string, out *api.RouteHealthCanaryImpactEvidence, selectors []routeHealthImpactSelector) error {
	if out.Status != "capture_unavailable" || out.From == nil || out.Until == nil {
		return nil
	}
	request, err := json.Marshal(selectors)
	if err != nil {
		return fmt.Errorf("encode route health impact selectors: %w", err)
	}
	child, err := parent.Begin(ctx)
	if err != nil {
		return err
	}
	read := func() {
		if _, err := child.Exec(ctx, "SET LOCAL statement_timeout = '150ms'"); err != nil {
			return
		}
		q := sqlc.New()
		app, account := mustPgUUID(appID), mustPgUUID(accountID)
		gaps, err := q.RequestAnalyticsCoverageGaps(ctx, child, sqlc.RequestAnalyticsCoverageGapsParams{
			AppIds: []pgtype.UUID{app}, WindowFrom: NewPgtypeTime(*out.From), WindowUntil: NewPgtypeTime(*out.Until),
		})
		if err != nil {
			return
		}
		if len(gaps) > 0 {
			out.Status = "incomplete_telemetry"
			return
		}
		rows, err := q.RequestTelemetryCanaryImpact(ctx, child, sqlc.RequestTelemetryCanaryImpactParams{
			AppID: app, AccountID: account, CanaryID: mustPgUUID(out.CanaryDeploymentID), StableID: mustPgUUID(out.StableDeploymentID),
			WindowFrom: NewPgtypeTime(*out.From), WindowUntil: NewPgtypeTime(*out.Until),
			MinRequests: out.MinimumRequests, Routes: request, ConfiguredOnly: true,
		})
		if err == nil {
			fillRouteHealthImpact(out, selectors, rows)
		}
	}
	read()
	return child.Rollback(ctx)
}

func fillRouteHealthImpact(out *api.RouteHealthCanaryImpactEvidence, selectors []routeHealthImpactSelector, rows []sqlc.RequestTelemetryCanaryImpactRow) {
	observed := make(map[string]sqlc.RequestTelemetryCanaryImpactRow, len(rows))
	for _, row := range rows {
		if row.Truncated {
			out.Status = "sample_limited"
			return
		}
		observed[row.Route] = row
	}
	out.Status = "available"
	for _, selected := range selectors {
		route := api.RouteHealthCanaryImpactRoute{
			Method: selected.Method, Path: selected.Path, BudgetMS: selected.BudgetMS,
			Status: "insufficient_samples", MatchedMinuteOffsets: []int{},
		}
		if row, ok := observed[selected.Method+" "+selected.Path]; ok {
			route.Status = row.Status
			route.ObservedCanaryRequests = row.ObservedCanaryRequests
			route.MatchedCanaryRequests, route.MatchedStableRequests = row.CanaryRequests, row.StableRequests
			for _, minute := range row.MatchedMinutes {
				route.MatchedMinuteOffsets = append(route.MatchedMinuteOffsets, int(minute.Time.Sub(*out.From)/time.Minute))
			}
			if row.Status != "insufficient_samples" {
				route.Expected = &api.CanaryImpactRange{Min: row.ExpectedMin, Max: row.ExpectedMax}
				route.Impact = &api.CanaryImpactRange{Min: row.ImpactMin, Max: row.ImpactMax}
			}
		}
		out.Routes = append(out.Routes, route)
	}
}
