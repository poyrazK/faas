package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getInsightAccountActivity(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	from, err := queryTime(r, "from")
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	until, err := queryTime(r, "until")
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	rng, err := insights.AccountActivityRange(from, until, time.Now(), api.Plan(acct.Plan).AnalyticsRetentionDays(), s.analyticsColdTier())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	params := r.URL.Query()
	result, err := insights.AccountActivity(ctx, scope.store, scope.acct.ID, scope.env.ID, r.PathValue("customer"), params.Get("event"), params.Get("cursor"), rng)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}
