package tenantplans

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223121500 — §4: a plan's AI limit outranks an integration's
// default but not the customer's own, and a plan without one leaves the
// default.
func TestSuggestAILimits(t *testing.T) {
	plan := func(name string, rank int, tokens int64) state.PlatformTenantPlan {
		p := state.PlatformTenantPlan{Name: name, SelfServeRank: &rank}
		if tokens > 0 {
			p.AICustomerDailyTokenLimit = &tokens
		}
		return p
	}
	small, same, big, open := plan("small", 1, 100), plan("same", 2, 100), plan("big", 3, 200), plan("open", 4, 0)
	free := plan("free", 1, 0)
	for _, tc := range []struct {
		name            string
		current         *state.PlatformTenantPlan
		offered         []state.PlatformTenantPlan
		limit, fallback int64
		own             bool
		want            string
	}{
		{name: "a higher limit", current: &small, offered: []state.PlatformTenantPlan{small, same, big, open}, limit: 100, want: "big"},
		{name: "the customer's own limit", current: &small, offered: []state.PlatformTenantPlan{small, big, open}, limit: 50, own: true},
		{name: "no limit at all", current: &small, offered: []state.PlatformTenantPlan{small, same, open}, limit: 100, want: "open"},
		{name: "a higher default", current: &small, offered: []state.PlatformTenantPlan{small, open}, limit: 100, fallback: 101, want: "open"},
		{name: "a default no higher", current: &small, offered: []state.PlatformTenantPlan{small, open}, limit: 100, fallback: 100},
		{name: "refused by the default", current: &free, offered: []state.PlatformTenantPlan{free, same, big}, limit: 150, fallback: 150, want: "big"},
		{name: "by the default, without a plan", offered: []state.PlatformTenantPlan{open, big}, limit: 150, fallback: 150, want: "big"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			if p := (selfServe{current: tc.current, offered: tc.offered}).suggest([]api.CustomerUpgradeReason{{Kind: api.CustomerUpgradeAITokens,
				Limit: tc.limit, OwnLimit: tc.own, DefaultLimit: tc.fallback}}, state.PlatformTenantRequestBudget{}); p != nil {
				got = p.Name
			}
			if got != tc.want {
				t.Fatalf("suggested %q, want %q", got, tc.want)
			}
		})
	}
}
