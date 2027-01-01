package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func savedAccountCohortResponse(c state.SavedAccountCohort) (api.InsightSavedAccountCohort, error) {
	out := api.InsightSavedAccountCohort{ID: c.ID, Name: c.Name, Accounts: c.Accounts, CapturedAt: c.CapturedAt,
		RetentionFollowUpResult: c.RetentionFollowUpResult, RetentionAlertAvailable: c.RetentionAlertAvailable}
	err := json.Unmarshal(c.Source, &out.Source)
	return out, err
}

func (s *server) listSavedAccountCohorts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.store.(state.SavedAccountCohortStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("saved account cohorts unavailable"))
		return
	}
	list := store.ListSavedAccountCohorts
	if closeouts, ok := s.store.(state.SavedAccountCohortCloseoutLister); ok {
		list = closeouts.ListSavedAccountCohortsWithCloseouts
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	rows, err := list(ctx, sc.env.ID)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	out := api.InsightSavedAccountCohortList{Cohorts: make([]api.InsightSavedAccountCohort, 0, len(rows))}
	for _, row := range rows {
		cohort, err := savedAccountCohortResponse(row)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		out.Cohorts = append(out.Cohorts, cohort)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) createSavedAccountCohort(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok || !s.advancedAnalyticsAllows(w, acct) {
		return
	}
	store, writable := s.store.(state.SavedAccountCohortStore)
	analytics, readable := sc.store.(insights.FunnelDropOffStore)
	if !writable || !readable {
		api.WriteProblem(w, api.ErrInternal("saved account cohorts unavailable"))
		return
	}
	var req api.InsightSavedAccountCohortRequest
	if !decodeJSONLimit(w, r, &req, 33<<10) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Source.FunnelName = strings.TrimSpace(req.Source.FunnelName)
	if req.Name == "" || len(req.Name) > 128 || len(req.Source.FunnelName) > 128 ||
		strings.ContainsRune(req.Name, 0) || strings.ContainsRune(req.Source.FunnelName, 0) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid cohort name",
			"use a cohort name of 1 to 128 bytes and an optional funnel name of up to 128 bytes"))
		return
	}
	funnel := &req.Source.Funnel
	if funnel.From == nil || funnel.Until == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Funnel range required",
			"set the from and until timestamps from the drop-off report"))
		return
	}
	rng, err := s.insightFunnelRange(*funnel, acct, time.Now())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	if !funnel.From.Equal(rng.From) || !funnel.Until.Equal(rng.Until) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Funnel range changed",
			"rerun the funnel with a shorter lookback before saving a cohort"))
		return
	}
	funnel.From, funnel.Until = &rng.From, &rng.Until
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	members, err := insights.FunnelDropOffCohortMembers(ctx, analytics, sc.env.ID, req.Source, rng, api.Plan(acct.Plan).AnalyticsCohortMaxMembers())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	source, err := json.Marshal(req.Source)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	c, err := store.CreateSavedAccountCohort(ctx, acct.ID, state.SavedAccountCohort{
		EnvironmentID: sc.env.ID, Name: req.Name, Source: source, CapturedAt: time.Now().UTC(),
	}, members, api.AnalyticsCohortsMaxPerEnvironment)
	s.writeSavedAccountCohortCreate(w, r, acct.ID, c, err, "reload the drop-off report and try saving again")
}

func (s *server) writeSavedAccountCohortCreate(w http.ResponseWriter, r *http.Request, accountID string, c state.SavedAccountCohort, err error, changedDetail string) {
	switch {
	case errors.Is(err, state.ErrSavedAccountCohortMembershipChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Account membership changed",
			changedDetail))
	case errors.Is(err, state.ErrAnalyticsCohortLimit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_cohort_limit", "Saved cohort limit reached",
			"this environment already holds the maximum number of saved account cohorts").
			WithLimit(api.AnalyticsCohortsMaxPerEnvironment, api.AnalyticsCohortsMaxPerEnvironment))
	case err != nil:
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cohort name already used",
				"choose a different name for this cohort"))
		} else {
			writeInsightsError(w, err)
		}
	default:
		cohort, err := savedAccountCohortResponse(c)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		s.audit.Emit(r.Context(), "insights.saved_account_cohort_created", &accountID,
			map[string]any{"environment_id": c.EnvironmentID, "cohort_id": c.ID, "accounts": c.Accounts})
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, cohort)
	}
}

// deleteSavedAccountCohort removes a saved cohort with its members, pending
// closeouts and queued notifications. Dashboard cards that pinned it show it
// as unavailable.
func (s *server) deleteSavedAccountCohort(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.store.(state.SavedAccountCohortStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("saved account cohorts unavailable"))
		return
	}
	notFound := func() {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Saved cohort not found", "no saved cohort has that ID in this environment"))
	}
	id, err := uuid.Parse(r.PathValue("cohort_id"))
	if err != nil {
		notFound()
		return
	}
	err = store.DeleteSavedAccountCohort(r.Context(), sc.env.ID, id.String())
	switch {
	case errors.Is(err, state.ErrNotFound):
		notFound()
	case err != nil:
		writeInsightsError(w, err)
	default:
		s.audit.Emit(r.Context(), "insights.saved_account_cohort_deleted", &acct.ID, map[string]any{"environment_id": sc.env.ID, "cohort_id": id.String()})
		w.WriteHeader(http.StatusNoContent)
	}
}
