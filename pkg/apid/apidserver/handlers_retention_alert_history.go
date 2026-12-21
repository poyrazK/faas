package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getSavedRetentionAlert(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, report, alert, ok := s.readSavedRetentionAlert(w, r, acct)
	if !ok {
		return
	}
	followUps, err := s.retentionAlertFollowUps(r.Context(), report, alert)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	alert.FollowUps = followUps
	alert.CanNotifyMissedTarget = retentionFollowUpCanNotify(report)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, alert)
}

func retentionFollowUpCanNotify(report state.SavedInsight) bool {
	return report.AlertComparison == api.SavedInsightAlertRetentionPeriodDrop && len(report.ChannelIDs) > 0
}

func (s *server) retentionAlertFollowUps(ctx context.Context, report state.SavedInsight, alert api.RetentionAlertSnapshot) ([]api.RetentionAlertFollowUp, error) {
	closeouts, ok := s.store.(state.RetentionFollowUpCloseoutReader)
	if !ok || !alert.MissedAccountsCaptured {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	rows, err := closeouts.ListRetentionAlertFollowUps(ctx, report.EnvironmentID, report.ID, alert.ID)
	if err != nil {
		return nil, err
	}
	return insights.RetentionAlertFollowUps(rows, alert.ID), nil
}

func (s *server) getSavedRetentionAlertAccounts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, report, alert, ok := s.readSavedRetentionAlert(w, r, acct)
	if !ok {
		return
	}
	segment, err := strconv.Atoi(r.PathValue("segment"))
	if err != nil || segment < 0 {
		api.WriteProblem(w, api.ErrValidation("segment must be a nonnegative row index"))
		return
	}
	page, err := insights.SavedRetentionAlertAccounts(r.Context(), store, report.ID, alert, segment, r.URL.Query().Get("after"))
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Saved segment accounts unavailable", "this alert has no saved missed accounts for that segment"))
		return
	}
	if errors.Is(err, insights.ErrInvalid) {
		api.WriteProblem(w, api.ErrValidation("after must be an account UUID cursor"))
		return
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	for i := range page.Accounts {
		row := &page.Accounts[i]
		tenant, err := s.insightAccountTenant(r.Context(), report.AccountID, row.CustomerID)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		row.Name, row.ExternalRef = tenant.Name, tenant.ExternalRef
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

func (s *server) readSavedRetentionAlert(w http.ResponseWriter, r *http.Request, acct state.Account) (state.SavedRetentionAlertStore, state.SavedInsight, api.RetentionAlertSnapshot, bool) {
	scope, saved, ok := s.savedInsightScope(w, r, acct)
	if !ok {
		return nil, state.SavedInsight{}, api.RetentionAlertSnapshot{}, false
	}
	store, ok := s.store.(state.SavedRetentionAlertStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("retention alert history unavailable"))
		return nil, state.SavedInsight{}, api.RetentionAlertSnapshot{}, false
	}
	id, err := uuid.Parse(r.PathValue("alert_id"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("alert_id must be a UUID"))
		return nil, state.SavedInsight{}, api.RetentionAlertSnapshot{}, false
	}
	report, err := saved.GetSavedInsight(r.Context(), scope.env.ID, r.PathValue("key"))
	if err != nil {
		writeSavedInsightError(w, err)
		return nil, state.SavedInsight{}, api.RetentionAlertSnapshot{}, false
	}
	alert, err := store.GetSavedRetentionAlert(r.Context(), report.ID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Retention alert not found", "no retention alert has that ID for this report"))
		return nil, state.SavedInsight{}, api.RetentionAlertSnapshot{}, false
	}
	if err != nil {
		writeInsightsError(w, err)
		return nil, state.SavedInsight{}, api.RetentionAlertSnapshot{}, false
	}
	// Older snapshots can use the original definition while this report has
	// the same version it had when the alert fired.
	if alert.ReturnStep == nil && !report.UpdatedAt.After(alert.OccurredAt) {
		if query := insights.SavedRequest(report).Retention; query != nil && query.Return.Event != "" {
			alert.ReturnStep = &query.Return
		}
	}
	return store, report, alert, true
}
