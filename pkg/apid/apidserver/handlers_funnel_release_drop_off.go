package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) releaseFunnelDropOffScope(w http.ResponseWriter, r *http.Request, acct state.Account) (insightsScope, api.AnalyticsReleaseReview, insights.FunnelDropOffStore, bool) {
	scope, _, store, ok := s.analyticsReleaseReviewScope(w, r, acct)
	if !ok || !analyticsPlanAllows(w, scope.acct) {
		return scope, api.AnalyticsReleaseReview{}, nil, false
	}
	review, ok := readAnalyticsReleaseReview(w, r, scope.env.ID, store)
	if !ok {
		return scope, review, nil, false
	}
	analytics, ok := scope.store.(insights.FunnelDropOffStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("funnel drop-off paths unavailable"))
	}
	return scope, review, analytics, ok
}

func (s *server) postReleaseFunnelDropOff(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, analytics, ok := s.releaseFunnelDropOffScope(w, r, acct)
	if !ok {
		return
	}
	var req insights.ReleaseFunnelDropOffRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	result, err := insights.CompareReleaseFunnelDropOff(ctx, analytics, scope.env.ID, review, req,
		api.Plan(scope.acct.Plan).AnalyticsRetentionDays(), time.Now())
	if err != nil {
		writeReleaseFunnelDropOffError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func (s *server) postReleaseFunnelDropOffAccounts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, analytics, ok := s.releaseFunnelDropOffScope(w, r, acct)
	if !ok {
		return
	}
	var req insights.ReleaseFunnelDropOffAccountsRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	result, err := insights.ReleaseFunnelDropOffAccounts(ctx, analytics, scope.env.ID, review, req,
		api.Plan(scope.acct.Plan).AnalyticsRetentionDays(), time.Now())
	if err == nil {
		err = s.nameFunnelAccounts(ctx, scope.acct.ID, result.Accounts)
	}
	if err != nil {
		writeReleaseFunnelDropOffError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func writeReleaseFunnelDropOffError(w http.ResponseWriter, err error) {
	if errors.Is(err, insights.ErrTrendCohortChanged) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_cohort_changed", "Saved cohort membership changed",
			"Capture a new release comparison to investigate paths with the latest cohort membership."))
		return
	}
	writeInsightsError(w, err)
}
