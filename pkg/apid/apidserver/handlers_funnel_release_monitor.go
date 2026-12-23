package apidserver

import (
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

type funnelReleaseMonitorResponse struct {
	Monitor *state.FunnelReleaseMonitor `json:"monitor"`
}

func (s *server) funnelReleaseMonitorScope(w http.ResponseWriter, r *http.Request, acct state.Account) (insightsScope, state.SavedInsightStore, state.FunnelReleaseMonitorStore, bool) {
	scope, saved, ok := s.savedInsightScope(w, r, acct)
	if !ok {
		return scope, nil, nil, false
	}
	if scope.env.Slug != "production" {
		api.WriteProblem(w, api.ErrValidation("funnel release monitoring is available in production"))
		return scope, nil, nil, false
	}
	store, ok := s.store.(state.FunnelReleaseMonitorStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release monitoring is unavailable"))
	}
	return scope, saved, store, ok
}

func (s *server) getFunnelReleaseMonitor(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, _, store, ok := s.funnelReleaseMonitorScope(w, r, acct)
	if !ok {
		return
	}
	monitor, err := store.GetFunnelReleaseMonitor(r.Context(), scope.env.ID)
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case errors.Is(err, state.ErrNotFound):
		writeJSON(w, http.StatusOK, funnelReleaseMonitorResponse{})
	case err != nil:
		writeInsightsError(w, err)
	default:
		writeJSON(w, http.StatusOK, funnelReleaseMonitorResponse{Monitor: &monitor})
	}
}

func (s *server) putFunnelReleaseMonitor(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, saved, store, ok := s.funnelReleaseMonitorScope(w, r, acct)
	if !ok || !analyticsPlanAllows(w, scope.acct) {
		return
	}
	var settings state.FunnelReleaseMonitorSettings
	if !decodeJSONLimit(w, r, &settings, 4<<10) {
		return
	}
	channelID, err := uuid.Parse(settings.ChannelID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("channel_id must be a notification channel UUID"))
		return
	}
	settings.ChannelID = channelID.String()
	if math.IsNaN(settings.Threshold) || settings.Threshold <= 0 || settings.Threshold > 1 || settings.MinEntrants < 1 || settings.MinEntrants > 200000 {
		api.WriteProblem(w, api.ErrValidation("choose a drop threshold greater than zero and up to 100 percentage points, and 1 to 200000 entrants per period"))
		return
	}
	report, err := saved.GetSavedInsight(r.Context(), scope.env.ID, settings.ReportKey)
	if err != nil {
		writeSavedInsightError(w, err)
		return
	}
	if report.Kind != api.SavedInsightKindFunnel {
		api.WriteProblem(w, api.ErrValidation("choose a saved funnel in this environment"))
		return
	}
	if err := insights.ValidateFunnelReleaseMonitorWindow(*insights.SavedRequest(report).Funnel, api.Plan(scope.acct.Plan).AnalyticsRetentionDays()); err != nil {
		writeInsightsError(w, err)
		return
	}
	monitor, err := store.SetFunnelReleaseMonitor(r.Context(), scope.env.ID, report.ID, settings, time.Now().UTC().Truncate(time.Microsecond))
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrValidation("choose a notification channel for this account and a saved production funnel"))
		return
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	s.audit.Emit(r.Context(), "insights.funnel_release_monitor_configured", &acct.ID, map[string]any{
		"environment_id": scope.env.ID, "insight": report.Key, "channel_id": settings.ChannelID,
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, funnelReleaseMonitorResponse{Monitor: &monitor})
}

func (s *server) deleteFunnelReleaseMonitor(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, _, store, ok := s.funnelReleaseMonitorScope(w, r, acct)
	if !ok {
		return
	}
	if err := store.DeleteFunnelReleaseMonitor(r.Context(), scope.env.ID); err != nil {
		writeInsightsError(w, err)
		return
	}
	s.audit.Emit(r.Context(), "insights.funnel_release_monitor_disabled", &acct.ID, map[string]any{
		"environment_id": scope.env.ID,
	})
	w.WriteHeader(http.StatusNoContent)
}
