package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// freeAnalyticsOff reports whether an account is on Free and
// free_product_analytics is off for it: it then has no event quota and keeps
// no events, as before ADR-20261210122852 amendment 5.
func (s *server) freeAnalyticsOff(accountID, plan string) bool {
	return api.Plan(plan) == api.PlanFree &&
		!s.platformFlagFor(platformflags.FreeProductAnalytics, platformflags.Subject{AccountID: accountID, Plan: plan})
}

// flagEventQuota is the account's monthly event quota. Use it rather than
// the plan's FlagEventsPerMonth: on Free it depends on a platform flag.
func (s *server) flagEventQuota(acct state.Account) int64 {
	if s.freeAnalyticsOff(acct.ID, string(acct.Plan)) {
		return 0
	}
	return api.Plan(acct.Plan).FlagEventsPerMonth()
}

// analyticsRetentionDays is how long the account keeps analytics events. Use
// it rather than the plan's AnalyticsRetentionDays, like flagEventQuota.
func (s *server) analyticsRetentionDays(acct state.Account) int {
	if s.freeAnalyticsOff(acct.ID, string(acct.Plan)) {
		return 0
	}
	return api.Plan(acct.Plan).AnalyticsRetentionDays()
}

// analyticsPlanAllows refuses work that needs events for an account without
// them (ADR-20261210122852 §2): analytics event sources, saved insights and
// dashboards. It writes the 402 plan problem and returns false when the
// account has no event quota or no analytics retention.
func (s *server) analyticsPlanAllows(w http.ResponseWriter, acct state.Account) bool {
	if s.flagEventQuota(acct) > 0 && s.analyticsRetentionDays(acct) > 0 {
		return true
	}
	api.WriteProblem(w, api.ErrPlanFeatureGated("product_analytics", api.Plan(acct.Plan)))
	return false
}

// advancedAnalyticsAllows is analyticsPlanAllows for what Free never has
// (amendment 5): experiments, cohorts, exports and release reviews.
func (s *server) advancedAnalyticsAllows(w http.ResponseWriter, acct state.Account) bool {
	if !s.analyticsPlanAllows(w, acct) {
		return false
	}
	if !api.Plan(acct.Plan).AdvancedAnalyticsAllowed() {
		api.WriteProblem(w, api.ErrPlanFeatureGated("advanced_analytics", api.Plan(acct.Plan)))
		return false
	}
	return true
}
