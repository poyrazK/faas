package apidserver

// ADR-20261020105000 amendment 2: the dashboard's "Switch to block" for a WAF
// rule whose false-positive review is clean. The switch itself is
// edgerules.SwitchWAFToBlock.

import (
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
)

// dashboardBlockEdgeWAFRule switches a WAF rule to block.
func (s *server) dashboardBlockEdgeWAFRule(w http.ResponseWriter, r *http.Request) {
	acct, app, ok := s.dashboardEdgeRuleForm(w, r)
	if !ok {
		return
	}
	// As forwardDashboardEdgeRuleJSON: the session account acts as the
	// principal for the organization checks.
	ctx := r.Context()
	if _, _, _, ok := authmw.PrincipalFrom(r); !ok {
		ctx = authmw.WithPrincipal(ctx, acct, nil, nil)
	}
	if _, prob := s.edgeRules.SwitchWAFToBlock(ctx, acct, app.ID, r.PathValue("id")); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	http.Redirect(w, r, "/dashboard/apps/"+url.PathEscape(app.Slug)+"/edge-rules?action=waf_blocking", http.StatusSeeOther)
}
