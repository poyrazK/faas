package apidserver

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

// registerInsightEventNames registers event names and property keys before
// any event carries them, so a page can send visitors' events without a
// first event that names a customer (ADR-20261231200000).
func (s *server) registerInsightEventNames(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	var req api.RegisterInsightEventNamesRequest
	if !decodeJSONLimit(w, r, &req, 64<<10) {
		return
	}
	events, properties, err := insights.EventNames(req)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	names, ok := s.store.(state.AnalyticsNameStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("product analytics unavailable"))
		return
	}
	err = names.RegisterAnalyticsNames(r.Context(), state.AnalyticsNameRegistration{Scope: sc.flagScope(), Events: events, Properties: properties,
		MaxNames: api.FlagEventNamesMaxPerEnvironment, MaxPropertyKeys: api.AnalyticsPropertyKeysMaxPerEnvironment})
	switch {
	case errors.Is(err, state.ErrAnalyticsEventNameLimit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_event_name_limit", "Event name limit reached",
			"the environment would hold more event names than it may; nothing was registered").
			WithLimit(api.FlagEventNamesMaxPerEnvironment, api.FlagEventNamesMaxPerEnvironment))
		return
	case errors.Is(err, state.ErrAnalyticsPropertyKeyLimit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_property_key_limit", "Property key limit reached",
			"the environment would hold more property keys than it may; nothing was registered").
			WithLimit(api.AnalyticsPropertyKeysMaxPerEnvironment, api.AnalyticsPropertyKeysMaxPerEnvironment))
		return
	case err != nil:
		api.WriteProblem(w, api.ErrInternal("product analytics unavailable"))
		return
	}
	s.audit.Emit(r.Context(), "insights.event_names_registered", &acct.ID, map[string]any{"environment_id": sc.env.ID, "events": events, "properties": properties})
	writeJSON(w, http.StatusOK, api.InsightEventNamesRegistered{Events: events, Properties: properties})
}
