package apidserver

// ADR-20261020105000 amendment 2: the dashboard's "Switch to block" for a WAF
// rule whose false-positive review is clean.

import (
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// dashboardBlockEdgeWAFRule switches a WAF rule to block. It re-reads the
// rule and changes only its mode, so an exclusion added since the page
// loaded is kept: block runs at paranoia level 1, and a log-mode rule, which
// is never scored, is enforced too. The update goes through the API handler,
// which keeps the release gate (edge_waf_blocking) and validation.
func (s *server) dashboardBlockEdgeWAFRule(w http.ResponseWriter, r *http.Request) {
	acct, app, ok := s.dashboardEdgeRuleForm(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	rule, err := s.store.GetEdgeRuleByID(r.Context(), id)
	if err != nil || rule.AccountID != acct.ID || rule.AppID != app.ID || rule.Kind != state.EdgeRuleKindWAF || rule.Action.WAF == nil {
		http.NotFound(w, r)
		return
	}
	action := *rule.Action.WAF
	action.Mode = api.EdgeWAFModeBlock
	action.ParanoiaLevel = min(action.ParanoiaLevel, 1)
	raw, err := json.Marshal(action)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not encode the WAF action"))
		return
	}
	body := json.RawMessage(raw)
	req := api.UpdateEdgeRuleRequest{Action: &body}
	if rule.Mode == state.EdgeRuleModeLog {
		enforce := api.EdgeRuleModeEnforce
		req.Mode = &enforce
	}
	resp := s.forwardDashboardEdgeRuleJSON(r, acct, http.MethodPatch, "/v1/edge-rules/"+url.PathEscape(id), id, req, s.edgeRules.UpdateEdgeRule)
	if !dashboardMutationSucceeded(w, resp) {
		return
	}
	http.Redirect(w, r, "/dashboard/apps/"+url.PathEscape(app.Slug)+"/edge-rules?action=waf_blocking", http.StatusSeeOther)
}
