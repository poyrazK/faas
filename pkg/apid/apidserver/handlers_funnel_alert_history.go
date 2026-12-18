package apidserver

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const funnelAlertPageSize = 25

func (s *server) savedFunnelAlertScope(w http.ResponseWriter, r *http.Request, acct state.Account) (insightsScope, state.SavedFunnelAlertStore, string) {
	scope, saved, ok := s.savedInsightScope(w, r, acct)
	if !ok {
		return scope, nil, ""
	}
	store, ok := s.store.(state.SavedFunnelAlertStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("funnel alert history unavailable"))
		return scope, nil, ""
	}
	report, err := saved.GetSavedInsight(r.Context(), scope.env.ID, r.PathValue("key"))
	if err != nil {
		writeSavedInsightError(w, err)
		return scope, nil, ""
	}
	return scope, store, report.ID
}

func (s *server) listSavedFunnelAlerts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, store, reportID := s.savedFunnelAlertScope(w, r, acct)
	if store == nil {
		return
	}
	before := r.URL.Query().Get("before")
	if before != "" {
		id, err := uuid.Parse(before)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("before must be an alert history UUID"))
			return
		}
		before = id.String()
	}
	entries, err := store.ListSavedFunnelAlerts(r.Context(), reportID, before, funnelAlertPageSize+1)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	page := api.FunnelAlertHistoryPage{Entries: entries}
	if len(entries) > funnelAlertPageSize {
		page.Entries = entries[:funnelAlertPageSize]
		page.NextCursor = page.Entries[funnelAlertPageSize-1].ID
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

func (s *server) getSavedFunnelAlert(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, store, reportID := s.savedFunnelAlertScope(w, r, acct)
	if store == nil {
		return
	}
	alert, ok := readSavedFunnelAlert(w, r, store, reportID)
	if !ok {
		return
	}
	// Release history requires completed MFA for pending sessions.
	if pending, _ := middleware.MFAPendingFrom(r); pending {
		alert.ReleaseTimeline = nil
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, alert)
}

func readSavedFunnelAlert(w http.ResponseWriter, r *http.Request, store state.SavedFunnelAlertStore, reportID string) (api.FunnelAlertSnapshot, bool) {
	id, err := uuid.Parse(r.PathValue("alert_id"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("alert_id must be a UUID"))
		return api.FunnelAlertSnapshot{}, false
	}
	alert, err := store.GetSavedFunnelAlert(r.Context(), reportID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Funnel alert not found", "no alert has that ID for this saved funnel"))
		return api.FunnelAlertSnapshot{}, false
	}
	if err != nil {
		writeInsightsError(w, err)
		return api.FunnelAlertSnapshot{}, false
	}
	return alert, true
}
