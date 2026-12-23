package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) saveRetentionFollowUpCohort(w http.ResponseWriter, r *http.Request, acct state.Account) {
	alerts, report, alert, ok := s.readSavedRetentionAlert(w, r, acct)
	if !ok {
		return
	}
	segment, err := strconv.Atoi(r.PathValue("segment"))
	if err != nil || segment < 0 {
		api.WriteProblem(w, api.ErrValidation("segment must be a nonnegative row index"))
		return
	}
	var req api.SaveRetentionFollowUpRequest
	if !decodeJSONLimit(w, r, &req, 4096) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 128 || strings.ContainsRune(name, 0) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid cohort name", "use a cohort name of 1 to 128 bytes"))
		return
	}
	if target := req.TargetReturnRateBPS; target != nil && (*target < 1 || *target > 10_000) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid return rate target",
			"use a return rate target between 0.01% and 100%"))
		return
	}
	if req.NotifyIfTargetMissed && (req.TargetReturnRateBPS == nil || !retentionFollowUpCanNotify(report)) {
		writeFollowUpNotificationUnavailable(w)
		return
	}
	cohorts, ok := s.store.(state.SavedAccountCohortStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("saved account cohorts unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	if req.NotifyIfTargetMissed {
		// The report was loaded through savedInsightScope using this store.
		channels, err := s.store.(state.SavedInsightStore).SavedInsightChannels(ctx, report.AccountID, report.ChannelIDs)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		if len(channels) == 0 {
			writeFollowUpNotificationUnavailable(w)
			return
		}
	}
	source, members, err := insights.CaptureRetentionFollowUp(ctx, alerts, report, alert, segment, req.FollowUpDays,
		api.Plan(acct.Plan).AnalyticsCohortMaxMembers())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Retention follow-up unavailable",
			"this segment needs saved missed accounts and the original return event"))
		return
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	capturedAt := time.Now().UTC()
	if req.TargetReturnRateBPS != nil && !capturedAt.Before(source.RetentionFollowUp.WindowEnd()) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Follow-up window ended",
			"set the return rate target before the follow-up window ends"))
		return
	}
	source.RetentionFollowUp.TargetReturnRateBPS = req.TargetReturnRateBPS
	source.RetentionFollowUp.NotifyIfTargetMissed = req.NotifyIfTargetMissed
	raw, err := json.Marshal(source)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	cohort, err := cohorts.CreateSavedAccountCohort(ctx, report.AccountID, state.SavedAccountCohort{
		EnvironmentID: report.EnvironmentID, Name: name, Source: raw, CapturedAt: capturedAt,
	}, members, api.AnalyticsCohortsMaxPerEnvironment)
	s.writeSavedAccountCohortCreate(w, r, report.AccountID, cohort, err, "reopen the saved missed accounts and try again")
}

func writeFollowUpNotificationUnavailable(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Missed-target notification unavailable",
		"set a return rate target and configure a notification channel on the retention alert"))
}

func (s *server) getRetentionFollowUp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.store.(state.SavedRetentionFollowUpStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("retention follow-up unavailable"))
		return
	}
	id, err := uuid.Parse(r.PathValue("cohort_id"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("cohort_id must be a UUID"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	if closeouts, ok := s.store.(state.RetentionFollowUpCloseoutReader); ok {
		result, err := closeouts.GetRetentionFollowUpCloseout(ctx, scope.env.ID, id.String())
		if err == nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, result)
			return
		}
		if !errors.Is(err, state.ErrNotFound) {
			writeInsightsError(w, err)
			return
		}
	}
	cohort, err := store.GetSavedAccountCohort(ctx, scope.env.ID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		writeRetentionFollowUpNotFound(w)
		return
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	var source api.InsightSavedAccountCohortSource
	if err := json.Unmarshal(cohort.Source, &source); err != nil {
		writeInsightsError(w, err)
		return
	}
	if source.RetentionFollowUp == nil {
		writeRetentionFollowUpNotFound(w)
		return
	}
	progress, err := insights.MeasureRetentionFollowUp(ctx, store, scope.acct.ID, cohort, *source.RetentionFollowUp,
		api.Plan(acct.Plan).AnalyticsRetentionDays(), time.Now())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, progress)
}

func writeRetentionFollowUpNotFound(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Retention follow-up not found",
		"no saved cohort has that retention follow-up in this environment"))
}
