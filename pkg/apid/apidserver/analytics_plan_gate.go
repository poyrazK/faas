package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// analyticsPlanAllows refuses work that needs events on a plan without them
// (ADR-20261210122852 §2): experiments, analytics event sources and exports,
// and saved insights. Free keeps flags, rollouts and edge routing; without a
// refusal an experiment created there runs and never gets a conversion. It
// writes the 402 plan problem and returns false when the plan has no event
// quota or no analytics retention.
func analyticsPlanAllows(w http.ResponseWriter, acct state.Account) bool {
	p := api.Plan(acct.Plan)
	if p.FlagEventsPerMonth() > 0 && p.AnalyticsRetentionDays() > 0 {
		return true
	}
	api.WriteProblem(w, api.ErrPlanFeatureGated("product_analytics", p))
	return false
}
