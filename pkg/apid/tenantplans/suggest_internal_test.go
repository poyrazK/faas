package tenantplans

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223120000 — §4: an AI limit moves with the plan only when the plan
// set it, and a plan without one leaves the integration's default.
func TestSuggestAILimits(t *testing.T) {
	plan := func(name string, rank int, tokens int64) state.PlatformTenantPlan {
		p := state.PlatformTenantPlan{Name: name, SelfServeRank: &rank}
		if tokens > 0 {
			p.AICustomerDailyTokenLimit = &tokens
		}
		return p
	}
	small, same, big, open := plan("small", 1, 100), plan("same", 2, 100), plan("big", 3, 200), plan("open", 4, 0)
	for _, tc := range []struct {
		name     string
		current  state.PlatformTenantPlan
		offered  []state.PlatformTenantPlan
		own      bool
		fallback int64
		want     string
	}{
		{name: "a higher limit", current: small, offered: []state.PlatformTenantPlan{small, same, big, open}, want: "big"},
		{name: "the customer's own limit", current: small, offered: []state.PlatformTenantPlan{small, big, open}, own: true},
		{name: "no limit at all", current: small, offered: []state.PlatformTenantPlan{small, same, open}, want: "open"},
		{name: "a higher default", current: small, offered: []state.PlatformTenantPlan{small, open}, fallback: 101, want: "open"},
		{name: "a default no higher", current: small, offered: []state.PlatformTenantPlan{small, open}, fallback: 100},
		{name: "a plan that no longer limits", current: open, offered: []state.PlatformTenantPlan{small, plan("top", 5, 500)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			if p := (selfServe{current: &tc.current, offered: tc.offered}).suggest([]api.CustomerUpgradeReason{
				{Kind: api.CustomerUpgradeAITokens, PlanLimit: !tc.own, DefaultLimit: tc.fallback}}, state.PlatformTenantRequestBudget{}); p != nil {
				got = p.Name
			}
			if got != tc.want {
				t.Fatalf("suggested %q, want %q", got, tc.want)
			}
		})
	}
}
