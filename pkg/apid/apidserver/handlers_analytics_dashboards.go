package apidserver

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) analyticsDashboardScope(w http.ResponseWriter, r *http.Request, acct state.Account) (insightsScope, state.SavedInsightStore, state.AnalyticsDashboardStore, bool) {
	scope, reports, ok := s.savedInsightScope(w, r, acct)
	if !ok {
		return scope, nil, nil, false
	}
	boards, ok := s.store.(state.AnalyticsDashboardStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("analytics dashboards unavailable"))
	}
	return scope, reports, boards, ok
}

func dashboardResponse(board state.AnalyticsDashboard) api.AnalyticsDashboard {
	out := api.AnalyticsDashboard{
		ID: board.ID, Name: board.Name, ReportKeys: make([]string, 0, len(board.ReportKeys)), Revision: board.Revision,
	}
	cards := make([]api.AnalyticsDashboardCard, 0, len(board.ReportKeys))
	for _, key := range board.ReportKeys {
		if fix := dashboardFixRetention(key); fix != nil {
			cards = append(cards, api.AnalyticsDashboardCard{FixRetention: fix})
		} else if followUp := dashboardRetentionFollowUp(key); followUp != nil {
			cards = append(cards, api.AnalyticsDashboardCard{RetentionFollowUp: followUp})
		} else if trend := dashboardRetentionRecoveryTrend(key); trend != nil {
			cards = append(cards, api.AnalyticsDashboardCard{RetentionRecoveryTrend: trend})
		} else {
			cards = append(cards, api.AnalyticsDashboardCard{ReportKey: key})
			out.ReportKeys = append(out.ReportKeys, key)
		}
	}
	if len(cards) != len(out.ReportKeys) {
		out.Cards = cards
	}
	return out
}

func (s *server) listAnalyticsDashboards(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, _, store, ok := s.analyticsDashboardScope(w, r, acct)
	if !ok {
		return
	}
	rows, err := store.ListAnalyticsDashboards(r.Context(), scope.env.ID)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	out := api.AnalyticsDashboardList{Dashboards: make([]api.AnalyticsDashboard, 0, len(rows))}
	for _, row := range rows {
		out.Dashboards = append(out.Dashboards, dashboardResponse(row))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) createAnalyticsDashboard(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, _, store, ok := s.analyticsDashboardScope(w, r, acct)
	if !ok || !s.analyticsPlanAllows(w, acct) {
		return
	}
	var req api.AnalyticsDashboardCreateRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	name, err := dashboardName(req.Name)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	out, err := store.CreateAnalyticsDashboard(r.Context(), scope.env.ID, name, api.AnalyticsDashboardsMaxPerEnvironment)
	switch {
	case errors.Is(err, state.ErrConflict):
		writeDashboardNameTaken(w)
	case errors.Is(err, state.ErrAnalyticsDashboardLimit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_dashboard_limit", "Dashboard limit reached",
			"this environment already has the maximum number of dashboards").WithLimit(api.AnalyticsDashboardsMaxPerEnvironment, api.AnalyticsDashboardsMaxPerEnvironment))
	case err != nil:
		writeInsightsError(w, err)
	default:
		s.audit.Emit(r.Context(), "insights.dashboard_created", &acct.ID, map[string]any{"environment_id": scope.env.ID, "dashboard_id": out.ID})
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, dashboardResponse(out))
	}
}

func dashboardName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > 128 || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("%w: use a dashboard name of 1 to 128 bytes", insights.ErrInvalid)
	}
	return name, nil
}

func writeDashboardNameTaken(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Dashboard name already used", "choose a different name in this environment"))
}

func writeDashboardNotFound(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Dashboard not found", "no dashboard has that ID in this environment"))
}

func writeDashboardChanged(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_dashboard_changed", "Dashboard changed",
		"reload the dashboard and try your change again"))
}

func (s *server) updateAnalyticsDashboard(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, reports, store, ok := s.analyticsDashboardScope(w, r, acct)
	if !ok || !s.analyticsPlanAllows(w, acct) {
		return
	}
	id, err := uuid.Parse(r.PathValue("dashboard"))
	if err != nil {
		writeInsightsError(w, fmt.Errorf("%w: dashboard must be a UUID", insights.ErrInvalid))
		return
	}
	var req api.AnalyticsDashboardUpdateRequest
	if !decodeJSONLimit(w, r, &req, 8<<10) {
		return
	}
	if req.Revision < 1 {
		writeInsightsError(w, fmt.Errorf("%w: provide the current dashboard revision", insights.ErrInvalid))
		return
	}
	board, err := store.GetAnalyticsDashboard(r.Context(), scope.env.ID, id.String())
	switch {
	case errors.Is(err, state.ErrNotFound):
		writeDashboardNotFound(w)
		return
	case err != nil:
		writeInsightsError(w, err)
		return
	case board.Revision != req.Revision:
		writeDashboardChanged(w)
		return
	}
	if req.Name != nil {
		name, err := dashboardName(*req.Name)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		board.Name = name
	}
	keys := board.ReportKeys
	if req.Name == nil || req.ReportKeys != nil || req.Cards != nil {
		keys, err = dashboardKeysForUpdate(req, board.ReportKeys)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
	}
	for _, key := range keys {
		if slices.Contains(board.ReportKeys, key) {
			// A deleted report can still be moved or removed from the board.
			continue
		}
		if fix := dashboardFixRetention(key); fix != nil {
			if err := s.validateDashboardFixRetention(r.Context(), scope.env.ID, fix); err != nil {
				writeInsightsError(w, err)
				return
			}
			continue
		}
		if followUp := dashboardRetentionFollowUp(key); followUp != nil {
			if err := s.validateDashboardRetentionFollowUp(r.Context(), reports, scope.env.ID, followUp); err != nil {
				writeInsightsError(w, err)
				return
			}
			continue
		}
		if trend := dashboardRetentionRecoveryTrend(key); trend != nil {
			if err := s.validateDashboardRetentionRecoveryTrend(r.Context(), reports, scope.env.ID, trend); err != nil {
				writeInsightsError(w, err)
				return
			}
			continue
		}
		report, err := reports.GetSavedInsight(r.Context(), scope.env.ID, key)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			writeInsightsError(w, err)
			return
		}
		if errors.Is(err, state.ErrNotFound) || !canPinAnalyticsReport(report) {
			writeInsightsError(w, fmt.Errorf("%w: %q is not a saved Trend, Funnel or Retention report in this environment", insights.ErrInvalid, key))
			return
		}
	}
	board.ReportKeys = keys
	updated, err := store.UpdateAnalyticsDashboard(r.Context(), board)
	switch {
	case errors.Is(err, state.ErrAnalyticsDashboardNameTaken):
		writeDashboardNameTaken(w)
	case errors.Is(err, state.ErrConflict):
		writeDashboardChanged(w)
	case err != nil:
		writeInsightsError(w, err)
	default:
		s.audit.Emit(r.Context(), "insights.dashboard_updated", &acct.ID, map[string]any{"environment_id": scope.env.ID, "dashboard_id": updated.ID})
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, dashboardResponse(updated))
	}
}

func canPinAnalyticsReport(report state.SavedInsight) bool {
	switch report.Kind {
	case api.SavedInsightKindFunnel, api.SavedInsightKindRetention:
		return true
	case api.SavedInsightKindEvents:
		return insights.SavedRequest(report).Events.Trend != nil
	}
	return false
}

// deleteAnalyticsDashboard removes a dashboard. Its pinned reports and
// cohorts stay.
func (s *server) deleteAnalyticsDashboard(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, _, store, ok := s.analyticsDashboardScope(w, r, acct)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("dashboard"))
	if err != nil {
		writeDashboardNotFound(w)
		return
	}
	err = store.DeleteAnalyticsDashboard(r.Context(), scope.env.ID, id.String())
	switch {
	case errors.Is(err, state.ErrNotFound):
		writeDashboardNotFound(w)
	case err != nil:
		writeInsightsError(w, err)
	default:
		s.audit.Emit(r.Context(), "insights.dashboard_deleted", &acct.ID, map[string]any{"environment_id": scope.env.ID, "dashboard_id": id.String()})
		w.WriteHeader(http.StatusNoContent)
	}
}
