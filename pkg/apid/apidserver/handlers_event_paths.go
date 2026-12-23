package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) insightPathsRange(req api.InsightEventPathsRequest, acct state.Account, exact bool) (insights.Range, error) {
	now := time.Now()
	rng, err := insights.EventPathsRange(req, now, api.Plan(acct.Plan).AnalyticsRetentionDays(), exact)
	if err == nil && s.analyticsColdTier() {
		err = insights.RequireHot(rng, now, "event paths")
	}
	return rng, err
}

func (s *server) postInsightEventPaths(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightEventPathsRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	rng, err := s.insightPathsRange(req, acct, false)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.EventPaths(ctx, scope.store, scope.env.ID, req, rng)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightEventPathAccounts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightEventPathAccountsRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	rng, err := s.insightPathsRange(req.Query, acct, true)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.EventPathAccounts(ctx, scope.store, scope.env.ID, req, rng)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	for i := range out.Accounts {
		row := &out.Accounts[i]
		tenant, err := s.insightAccountTenant(ctx, scope.acct.ID, row.CustomerID)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		row.Name, row.ExternalRef = tenant.Name, tenant.ExternalRef
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
