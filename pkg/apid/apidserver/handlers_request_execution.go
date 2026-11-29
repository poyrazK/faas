package apidserver

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const requestExecutionWindowLimit = 6 * time.Hour

type requestExecutionReader interface {
	RequestTelemetryExecutionPaths(context.Context, sqlc.RequestTelemetryExecutionPathsParams) ([]sqlc.RequestTelemetryExecutionPathsRow, error)
}

func (s *server) getAppRequestExecutionPaths(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	window, budget, err := parseRequestExecutionWindow(r, time.Now().UTC(), limits.DebugTelemetryRetentionDays, "24h")
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	query := r.URL.Query()
	route, method, err := parseRequestAnalyticsRouteFilter(query.Get("route"), query.Get("method"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	deployment := query.Get("deployment_id")
	if deployment != "" {
		id, err := uuid.Parse(deployment)
		if err != nil || id == uuid.Nil {
			api.WriteProblem(w, api.ErrValidation("deployment_id must be a nonzero UUID"))
			return
		}
		deployment = id.String()
	}
	minutes, err := requestExecutionMinutes(query["matched_minute"], route != "" && method != "" && deployment != "", window)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	reader, ok := s.store.(requestExecutionReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("retained execution paths are unavailable"))
		return
	}
	ctx := r.Context()
	rows, err := reader.RequestTelemetryExecutionPaths(ctx, sqlc.RequestTelemetryExecutionPathsParams{
		AppID:          stringToPgUUID(app.ID),
		AccountID:      stringToPgUUID(acct.ID),
		DeploymentID:   stringToPgUUID(deployment),
		ReceivedFrom:   state.NewPgtypeTime(window.From),
		ReceivedUntil:  state.NewPgtypeTime(window.Until),
		Route:          route,
		Method:         method,
		BudgetMs:       int32(budget),
		MatchedMinutes: minutes,
	})
	if err != nil {
		s.log.Warn("execution paths read failed", "app_id", app.ID, "err", err)
		api.WriteProblem(w, routeAnalyticsProblem(err, "execution paths"))
		return
	}
	out := api.RequestExecutionPathsResponse{
		From:          window.From.Format(time.RFC3339Nano),
		Until:         window.Until.Format(time.RFC3339Nano),
		DeploymentID:  deployment,
		WindowClamped: window.WindowClamped,
		BudgetMS:      budget,
		Cohorts:       make([]api.RequestExecutionCohort, 0, len(rows)),
	}
	for _, minute := range minutes {
		out.MatchedMinutes = append(out.MatchedMinutes, minute.Time)
	}
	for _, row := range rows {
		out.Truncated = out.Truncated || row.Truncated
		cohort := api.RequestExecutionCohort{
			Path:          row.Path,
			Requests:      row.Requests,
			OverBudget:    row.OverBudget,
			P95MS:         int(row.P95Ms),
			ObservedWakes: row.ObservedWakes,
			ExampleWakeID: row.ExampleWakeID,
		}
		if row.WakeMeasuredRequests > 0 {
			wait := int(row.P95WakeWaitMs)
			cohort.P95WakeWaitMS = &wait
			cohort.WakeWait = &api.RequestExecutionTiming{
				P95MS: wait, MeasuredRequests: row.WakeMeasuredRequests, ExampleRequestID: row.ExampleWakeRequestID,
			}
		}
		if row.GuestMeasuredRequests > 0 {
			cohort.GuestExecution = &api.RequestExecutionTiming{
				P95MS: int(row.P95GuestMs), MeasuredRequests: row.GuestMeasuredRequests, ExampleRequestID: row.ExampleGuestRequestID,
			}
		}
		out.Cohorts = append(out.Cohorts, cohort)
	}
	if completeness, ok := s.store.(requestAnalyticsCompletenessReader); ok {
		out.TelemetryComplete, out.TelemetryGaps = coverageUnknownVerdict(
			requestAnalyticsCompletenessFrom(ctx, completeness, s.log, app.ID, window),
		)
	}
	writeJSON(w, http.StatusOK, out)
}

func parseRequestExecutionWindow(r *http.Request, now time.Time, retentionDays int, defaultSince string) (requestAnalyticsWindow, int, error) {
	retention := time.Duration(retentionDays) * 24 * time.Hour
	window, err := parseRequestAnalyticsWindowWithDefault(r, now, retention, defaultSince)
	if err != nil {
		return requestAnalyticsWindow{}, 0, err
	}
	if window.Since > requestExecutionWindowLimit {
		window.From = window.Until.Add(-requestExecutionWindowLimit)
		window.Since = requestExecutionWindowLimit
		window.WindowClamped = true
	}
	budget, err := parseExecutionBudget(r)
	return window, budget, err
}

func parseExecutionBudget(r *http.Request) (int, error) {
	budget := 500
	if raw := r.URL.Query().Get("budget_ms"); raw != "" {
		var err error
		budget, err = strconv.Atoi(raw)
		if err != nil || budget < 1 || int64(budget) > api.RouteHealthMaxP95BudgetMS {
			return 0, fmt.Errorf("budget_ms must be between 1 and %d", api.RouteHealthMaxP95BudgetMS)
		}
	}
	return budget, nil
}

func requestExecutionMinutes(values []string, exactScope bool, window requestAnalyticsWindow) ([]pgtype.Timestamptz, error) {
	if len(values) == 0 {
		return nil, nil
	}
	if !exactScope || window.WindowClamped || len(values) > api.CanaryImpactMinutes {
		return nil, fmt.Errorf("matched_minute requires an exact retained route, method and deployment window with at most %d minutes", api.CanaryImpactMinutes)
	}
	out := make([]pgtype.Timestamptz, 0, len(values))
	for _, value := range values {
		minute, err := time.Parse(time.RFC3339, value)
		if err != nil || !minute.Equal(minute.Truncate(time.Minute)) || minute.Before(window.From) || minute.Add(time.Minute).After(window.Until) {
			return nil, fmt.Errorf("each matched_minute must be a whole UTC minute inside the execution window")
		}
		out = append(out, state.NewPgtypeTime(minute.UTC()))
	}
	return out, nil
}
