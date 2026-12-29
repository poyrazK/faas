package gateway

import (
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

// canaryAudienceDeployment returns the in-flight canary that serves r's
// verified customer first (ADR-20261224150000), or "". Routing runs after
// every identity gate, so an unverified request never matches. The customer's
// plan and cohorts come from the flag caches and are read only while an
// audience names one; a lookup that cannot say matches nothing, which keeps
// the customer on the serving release.
func (h *Handler) canaryAudienceDeployment(r *http.Request, app App, inputs PublicRoutingInputs, targets []state.CanaryAudienceTarget) string {
	if len(targets) == 0 {
		return ""
	}
	customer := authenticatedFrom(r.Context()).PlatformTenantID
	if customer == "" {
		return ""
	}
	for _, target := range targets {
		if slices.Contains(target.Audience.Customers, customer) ||
			h.canaryAudiencePlan(r, customer, target.Audience.Plans) ||
			h.canaryAudienceCohort(r, app, inputs, customer, target.Audience.Cohorts) {
			return target.DeploymentID
		}
	}
	return ""
}

func (h *Handler) canaryAudiencePlan(r *http.Request, customer string, plans []string) bool {
	source, ok := h.backend.(flagTenantPlanSource)
	if len(plans) == 0 || !ok {
		return false
	}
	plan := source.FlagTenantPlanHeader(r.Context(), customer)
	return plan != "" && plan != flags.CohortsNone && slices.Contains(plans, plan)
}

func (h *Handler) canaryAudienceCohort(r *http.Request, app App, inputs PublicRoutingInputs, customer string, cohorts []string) bool {
	source, ok := h.backend.(flagEdgeCohortSource)
	if len(cohorts) == 0 || !ok {
		return false
	}
	keys, ok := flags.ParseCohorts(source.FlagEdgeCohortsHeader(r.Context(), app.ID, app.PinnedDeploymentScope, customer))
	return ok && slices.ContainsFunc(cohorts, func(c string) bool { return slices.Contains(keys, c) })
}
