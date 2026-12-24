package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type executionPathHistoryReader interface {
	ReadExecutionPathHistory(context.Context, sqlc.RequestAnalyticsExecutionPathHoursParams, time.Time, time.Time) (state.ExecutionPathHistoryRead, error)
}

func (s *server) getAppExecutionPathHistory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	query := r.URL.Query()
	route, method, err := parseRequestAnalyticsRouteFilter(query.Get("route"), query.Get("method"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if route == "" {
		api.WriteProblem(w, api.ErrValidation("route and method are required"))
		return
	}
	budget, err := parseExecutionBudget(r)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	reader, ok := optional.As[executionPathHistoryReader](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("execution path history is unavailable"))
		return
	}
	now := time.Now().UTC()
	from, until := analyticsrollup.ExecutionPathHistoryBounds(now, time.Duration(limits.DebugTelemetryRetentionDays)*24*time.Hour)
	if end := query.Get("until"); end != "" {
		requested, err := time.Parse(time.RFC3339, end)
		before, _ := analyticsrollup.ExecutionPathComparisonStarts(requested)
		if err != nil || !requested.Equal(requested.Truncate(time.Hour)) || requested.After(until) || before.Before(from) {
			api.WriteProblem(w, api.ErrValidation("until must end on a settled hour with 48 hours of retained history"))
			return
		}
		until = requested.UTC()
	}
	previousFrom, currentFrom := analyticsrollup.ExecutionPathComparisonStarts(until)
	read, err := reader.ReadExecutionPathHistory(r.Context(), sqlc.RequestAnalyticsExecutionPathHoursParams{
		AppID: stringToPgUUID(app.ID), AccountID: stringToPgUUID(app.AccountID),
		Route: route, Method: method, WindowFrom: state.NewPgtypeTime(from), WindowUntil: state.NewPgtypeTime(until),
	}, previousFrom, currentFrom)
	if err != nil {
		s.log.Warn("execution path history read failed", "app_id", app.ID, "err", err)
		api.WriteProblem(w, routeAnalyticsProblem(err, "execution path history"))
		return
	}
	out := analyticsrollup.ExecutionPathHistory(read.Hours, from, until, budget)
	if out.Previous.PathCoverageComplete && out.Previous.Total.Requests > 0 {
		out.Previous.TelemetryComplete = &read.PreviousCovered
	}
	if out.Current.PathCoverageComplete && out.Current.Total.Requests > 0 {
		out.Current.TelemetryComplete = &read.CurrentCovered
	}
	writeJSON(w, http.StatusOK, out)
}
