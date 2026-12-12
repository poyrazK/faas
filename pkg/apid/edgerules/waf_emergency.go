package edgerules

// ADR-20261202210153 decision 6: an app's view of the Gregale WAF emergency
// rules, and per-app exclusions. The rules themselves are operator runtime
// config (gregalectl waf-emergency); exclusions are customer intent.

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// GET /v1/apps/{slug}/edge-rules/waf-emergency
func (s *Service) GetEdgeWAFEmergency(w http.ResponseWriter, r *http.Request, acct state.Account) {
	window := cmp.Or(r.URL.Query().Get("window"), "24h")
	if _, ok := edgeRuleStatsWindows[window]; !ok {
		api.WriteProblem(w, api.ErrValidation("window must be 1h, 24h or 7d"))
		return
	}
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	view, ok := s.wafEmergencyView(w, r, app)
	if !ok {
		return
	}
	s.addWAFEmergencyMatches(r.Context(), &view, window, time.Now().UTC())
	httpkit.WriteJSON(w, http.StatusOK, view)
}

// PUT /v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion
func (s *Service) ExcludeEdgeWAFEmergencyRule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ruleID, ok := s.wafEmergencyTarget(w, r, acct)
	if !ok {
		return
	}
	if !s.knownWAFEmergencyRule(r.Context(), ruleID) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Unknown WAF emergency rule",
			ruleID+" is not a current Gregale WAF emergency rule; gregale edge rule emergency list shows them"))
		return
	}
	added, err := s.addWAFEmergencyExclusion(r.Context(), store, app.ID, ruleID, acct.ID)
	switch {
	case errors.Is(err, state.ErrWAFEmergencyExclusionLimit):
		observed := api.EdgeWAFEmergencyRulesMax
		if rows, listErr := store.ListAppWAFEmergencyExclusions(r.Context(), app.ID); listErr == nil {
			observed = len(rows)
		}
		api.WriteProblem(w, api.ErrEdgeWAFEmergencyExclusionLimit(observed))
		return
	case err != nil:
		s.writeWAFEmergencyStoreError(w, app, ruleID, "exclude", err)
		return
	}
	if added {
		s.Host.EmitAudit(r.Context(), "edge.waf_emergency.excluded", &acct.ID, map[string]any{"app_id": app.ID, "rule": ruleID})
	}
	s.writeWAFEmergencyView(w, r, app)
}

// DELETE /v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion
func (s *Service) IncludeEdgeWAFEmergencyRule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ruleID, ok := s.wafEmergencyTarget(w, r, acct)
	if !ok {
		return
	}
	removed, err := store.RemoveAppWAFEmergencyExclusion(r.Context(), app.ID, ruleID)
	if err != nil {
		s.writeWAFEmergencyStoreError(w, app, ruleID, "include", err)
		return
	}
	if removed {
		s.Host.EmitAudit(r.Context(), "edge.waf_emergency.included", &acct.ID, map[string]any{"app_id": app.ID, "rule": ruleID})
	}
	s.writeWAFEmergencyView(w, r, app)
}

// wafEmergencyTarget loads the app a write names and checks the rule id.
func (s *Service) wafEmergencyTarget(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.WAFEmergencyExclusionStore, string, bool) {
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.App{}, nil, "", false
	}
	store, ok := s.Host.Store().(state.WAFEmergencyExclusionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("WAF emergency rule exclusions are unavailable"))
		return state.App{}, nil, "", false
	}
	ruleID := r.PathValue("rule")
	if _, ok := api.EdgeWAFEmergencyNumber(ruleID); !ok {
		api.WriteProblem(w, api.ErrValidation("rule must be a Gregale WAF emergency rule id, GM-0001 to GM-9999"))
		return state.App{}, nil, "", false
	}
	return app, store, ruleID, true
}

func (s *Service) writeWAFEmergencyView(w http.ResponseWriter, r *http.Request, app state.App) {
	if view, ok := s.wafEmergencyView(w, r, app); ok {
		httpkit.WriteJSON(w, http.StatusOK, view)
	}
}

// wafEmergencyView is the app's view of the rule set, or false after
// writing the problem.
func (s *Service) wafEmergencyView(w http.ResponseWriter, r *http.Request, app state.App) (api.EdgeWAFEmergencyAppResponse, bool) {
	var exclusions []string
	if store, ok := s.Host.Store().(state.WAFEmergencyExclusionStore); ok {
		rows, err := store.ListAppWAFEmergencyExclusions(r.Context(), app.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read WAF emergency rule exclusions"))
			return api.EdgeWAFEmergencyAppResponse{}, false
		}
		for _, row := range rows {
			exclusions = append(exclusions, row.RuleID)
		}
	}
	return api.EdgeWAFEmergencyAppView(app.ID, s.wafEmergencyRules(r.Context()), exclusions), true
}

// wafEmergencyRules is the rule set the gateways run, empty when none is
// configured.
func (s *Service) wafEmergencyRules(ctx context.Context) api.EdgeWAFEmergencyRuleSet {
	if s.EmergencyRules == nil {
		return api.EdgeWAFEmergencyRuleSet{}
	}
	return s.EmergencyRules(ctx)
}

// addWAFEmergencyExclusion adds the exclusion. Exclusions of retired rules
// stay (they mean nothing once the rule is gone), so at the limit it drops
// those of rules in neither the set the gateways run nor the stored set and
// tries once more: an app must be able to exclude a new rule that refuses
// its traffic without first cleaning up old ids.
func (s *Service) addWAFEmergencyExclusion(ctx context.Context, store state.WAFEmergencyExclusionStore, appID, ruleID, actorID string) (bool, error) {
	added, err := store.AddAppWAFEmergencyExclusion(ctx, appID, ruleID, actorID, api.EdgeWAFEmergencyRulesMax)
	if !errors.Is(err, state.ErrWAFEmergencyExclusionLimit) {
		return added, err
	}
	rows, listErr := store.ListAppWAFEmergencyExclusions(ctx, appID)
	if listErr != nil {
		return false, err
	}
	running, stored := s.wafEmergencyRules(ctx), api.EdgeWAFEmergencyRuleSet{}
	if s.StoredEmergencyRules != nil {
		stored = s.StoredEmergencyRules()
	}
	pruned := false
	for _, row := range rows {
		if wafEmergencySetHas(running, row.RuleID) || wafEmergencySetHas(stored, row.RuleID) {
			continue
		}
		if _, rmErr := store.RemoveAppWAFEmergencyExclusion(ctx, appID, row.RuleID); rmErr != nil {
			return false, err
		}
		pruned = true
	}
	if !pruned {
		return false, err
	}
	return store.AddAppWAFEmergencyExclusion(ctx, appID, ruleID, actorID, api.EdgeWAFEmergencyRulesMax)
}

// knownWAFEmergencyRule reports whether ruleID is in the set the gateways
// run or the stored set: a gateway that failed to apply a newer version
// must not stop a customer excluding a rule ahead of it.
func (s *Service) knownWAFEmergencyRule(ctx context.Context, ruleID string) bool {
	return wafEmergencySetHas(s.wafEmergencyRules(ctx), ruleID) ||
		s.StoredEmergencyRules != nil && wafEmergencySetHas(s.StoredEmergencyRules(), ruleID)
}

// wafEmergencySetHas reports whether set has the rule ruleID.
func wafEmergencySetHas(set api.EdgeWAFEmergencyRuleSet, ruleID string) bool {
	return slices.ContainsFunc(set.Rules, func(rule api.EdgeWAFEmergencyRule) bool { return rule.ID == ruleID })
}

// EmergencyRuleUUIDs are the event rule ids of set's rules, in order.
func EmergencyRuleUUIDs(set api.EdgeWAFEmergencyRuleSet) []string {
	out := make([]string, 0, len(set.Rules))
	for _, r := range set.Rules {
		out = append(out, api.EdgeWAFEmergencyRuleUUID(r.ID))
	}
	return out
}

// writeWAFEmergencyStoreError answers a failed exclusion write: 404 when the
// app went away meanwhile, otherwise a logged 503.
func (s *Service) writeWAFEmergencyStoreError(w http.ResponseWriter, app state.App, ruleID, op string, err error) {
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "App not found", "the app was deleted"))
		return
	}
	s.Host.Logger().Error("edge waf emergency: "+op+" rule", "app_id", app.ID, "rule", ruleID, "err", err)
	api.WriteProblem(w, api.ErrCapacity("could not save the WAF emergency rule exclusion"))
}
