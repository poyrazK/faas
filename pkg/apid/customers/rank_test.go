package customers_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestHealth(t *testing.T) {
	for _, tc := range []struct {
		name     string
		customer state.Customer360AppUsage
		app      state.Customer360AppTraffic
		verdict  string
		rate     int64
	}{
		{"too few customer requests", state.Customer360AppUsage{Requests: 19, Errors: 19}, state.Customer360AppTraffic{Requests: 1000}, api.Customer360HealthUnknown, 10_000},
		{"too few app requests", state.Customer360AppUsage{Requests: 50, Errors: 50}, state.Customer360AppTraffic{Requests: 19}, api.Customer360HealthUnknown, 10_000},
		{"same as app", state.Customer360AppUsage{Requests: 100, Errors: 5}, state.Customer360AppTraffic{Requests: 1000, Errors: 50}, api.Customer360HealthOK, 500},
		{"twice the app", state.Customer360AppUsage{Requests: 100, Errors: 10}, state.Customer360AppTraffic{Requests: 1000, Errors: 50}, api.Customer360HealthWorse, 1000},
		{"twice a tiny rate", state.Customer360AppUsage{Requests: 1000, Errors: 2}, state.Customer360AppTraffic{Requests: 100_000, Errors: 100}, api.Customer360HealthOK, 20},
		{"errors when the app has none", state.Customer360AppUsage{Requests: 50, Errors: 1}, state.Customer360AppTraffic{Requests: 50}, api.Customer360HealthWorse, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := customers.Health(tc.customer, tc.app)
			if h.Verdict != tc.verdict || h.ErrorRateBasisPoints != tc.rate {
				t.Fatalf("health = %+v, want %s at %d bp", h, tc.verdict, tc.rate)
			}
		})
	}
	h := customers.Health(state.Customer360AppUsage{Requests: 4, ComputeMS: 100}, state.Customer360AppTraffic{Requests: 10, RequestTimeMS: 300})
	if h.AvgComputeMS != 25 || h.AppAvgRequestMS != 30 {
		t.Fatalf("averages = %+v", h)
	}
}

func TestRank(t *testing.T) {
	in := customers.RankInputs{
		Tenants: []state.PlatformTenant{{ID: "t1", Name: "Alpha"}, {ID: "t2", Name: "Beta"}, {ID: "t3", Name: "Gamma"}},
		Usage: []state.Customer360TenantAppUsage{
			{TenantID: "t1", Customer360AppUsage: state.Customer360AppUsage{AppID: "a1", Requests: 10, ComputeMS: 500}},
			{TenantID: "t2", Customer360AppUsage: state.Customer360AppUsage{AppID: "a1", Requests: 30, Errors: 4, ComputeMS: 100}},
			{TenantID: "gone", Customer360AppUsage: state.Customer360AppUsage{AppID: "a1", Requests: 99, ComputeMS: 99}},
		},
		AppTraffic:        map[string]state.Customer360AppTraffic{"a1": {RequestTimeMS: 1000}},
		AppCostMillicents: map[string]int64{"a1": 10_000},
		CostCurrency:      "USD",
		Revenue: []state.Customer360TenantRevenue{{TenantID: "t1", Currency: "USD", AmountMillicents: 6_000},
			{TenantID: "t2", Currency: "USD", AmountMillicents: 500}, {TenantID: "t2", Currency: "EUR", AmountMillicents: 9_999}},
		Issues: map[string]state.Customer360IssueCount{"t3": {Issues: 2, OpenIssues: 1}, "t2": {Issues: 3}},
	}
	order := func(sort string, limit int) string {
		in.Sort, in.Limit = sort, limit
		var ids []string
		for _, e := range customers.Rank(in) {
			ids = append(ids, e.Customer.ID)
		}
		return strings.Join(ids, ",")
	}
	for _, tc := range []struct{ sort, want string }{
		{api.Customer360SortImpact, "t3,t2,t1"},
		{api.Customer360SortCost, "t1,t2,t3"},
		{api.Customer360SortRevenue, "t1,t2,t3"},
		{api.Customer360SortRequests, "t2,t1,t3"},
		// t2: 500 − 1,000 = −500; t1: 6,000 − 5,000 = 1,000; t3 has no statement.
		{api.Customer360SortMargin, "t2,t1,t3"},
	} {
		if got := order(tc.sort, 0); got != tc.want {
			t.Fatalf("sort %s = %s, want %s", tc.sort, got, tc.want)
		}
	}
	if got := order(api.Customer360SortCost, 2); got != "t1,t2" {
		t.Fatalf("limit = %s", got)
	}
	in.Sort, in.Limit = api.Customer360SortCost, 0
	rows := customers.Rank(in)
	if rows[0].CostMillicents != 5_000 || rows[0].MarginMillicents == nil || *rows[0].MarginMillicents != 1_000 {
		t.Fatalf("t1 = %+v", rows[0])
	}
	if rows[1].RevenueMillicents != 500 || rows[1].RevenueCurrency != "USD" {
		t.Fatalf("t2 revenue mixes currencies: %+v", rows[1])
	}
	if rows[2].MarginMillicents != nil {
		t.Fatalf("t3 margin without revenue = %d", *rows[2].MarginMillicents)
	}
}

// adr: 20261212122309 — AI gateway cost adds to a USD cost and moves the
// cost and margin ranking.
func TestRankIncludesAICost(t *testing.T) {
	in := customers.RankInputs{
		Tenants: []state.PlatformTenant{{ID: "t1", Name: "Alpha"}, {ID: "t2", Name: "Beta"}},
		Usage: []state.Customer360TenantAppUsage{
			{TenantID: "t1", Customer360AppUsage: state.Customer360AppUsage{AppID: "a1", ComputeMS: 500}},
			{TenantID: "t2", Customer360AppUsage: state.Customer360AppUsage{AppID: "a1", ComputeMS: 100}},
		},
		AppTraffic:        map[string]state.Customer360AppTraffic{"a1": {RequestTimeMS: 1000}},
		AppCostMillicents: map[string]int64{"a1": 10_000},
		CostCurrency:      api.BillingCurrency,
		AI:                map[string]state.Customer360AITotals{"t2": {Tokens: 900, CostMillicents: 8_000}, "gone": {CostMillicents: 1}},
		Revenue: []state.Customer360TenantRevenue{{TenantID: "t1", Currency: "USD", AmountMillicents: 10_000},
			{TenantID: "t2", Currency: "USD", AmountMillicents: 10_000}},
		Sort: api.Customer360SortCost,
	}
	out := customers.Rank(in)
	if len(out) != 2 || out[0].Customer.ID != "t2" || out[0].CostMillicents != 9_000 || out[0].AITokens != 900 ||
		out[0].AICostMillicents != 8_000 || out[1].CostMillicents != 5_000 || out[1].AICostMillicents != 0 {
		t.Fatalf("cost ranking = %+v", out)
	}
	in.Sort = api.Customer360SortMargin
	if out := customers.Rank(in); out[0].Customer.ID != "t2" || *out[0].MarginMillicents != 1_000 || *out[1].MarginMillicents != 5_000 {
		t.Fatalf("margin ranking = %+v", out)
	}
	in.CostCurrency = "EUR"
	if out := customers.Rank(in); out[0].Customer.ID != "t1" || out[1].CostMillicents != 1_000 || out[1].AICostMillicents != 8_000 {
		t.Fatalf("EUR ranking = %+v", out)
	}
}

// adr: 20261222164500 — agent runs' model spend and memory add to a USD cost and
// move the margin ranking.
func TestRankIncludesAgentRuns(t *testing.T) {
	in := customers.RankInputs{
		Tenants:      []state.PlatformTenant{{ID: "t1", Name: "Alpha"}, {ID: "t2", Name: "Beta"}},
		CostCurrency: api.BillingCurrency,
		AI:           map[string]state.Customer360AITotals{"t2": {Tokens: 10, CostMillicents: 500}},
		Agents:       map[string]state.Customer360AgentTotals{"t2": {Runs: 4, AICostMillicents: 11_000, BillableMBMS: gbHourMBMS}, "gone": {Runs: 1}},
		Revenue: []state.Customer360TenantRevenue{{TenantID: "t1", Currency: "USD", AmountMillicents: 10_000},
			{TenantID: "t2", Currency: "USD", AmountMillicents: 10_000}},
		Sort: api.Customer360SortMargin,
	}
	out := customers.Rank(in)
	if len(out) != 2 || out[0].Customer.ID != "t2" || out[0].AgentRuns != 4 || out[0].AgentAICostMillicents != 11_000 ||
		out[0].AICostMillicents != 500 || out[0].AgentComputeCostMillicents != api.OverageMillicentsPerGBHour ||
		out[0].CostMillicents != 11_500+api.OverageMillicentsPerGBHour || *out[0].MarginMillicents != -1_500-api.OverageMillicentsPerGBHour || out[1].AgentRuns != 0 {
		t.Fatalf("margin ranking = %+v", out)
	}
	in.CostCurrency = "EUR"
	for _, e := range customers.Rank(in) {
		if e.CostMillicents != 0 {
			t.Fatalf("EUR cost = %+v", e)
		}
	}
}

// adr: 20261220191127 — sort=health ranks the lowest score first; customers
// without a score, or whose score is unknown, come last and carry none.
func TestRankByHealth(t *testing.T) {
	health := func(score int, band string) state.PlatformTenantHealth {
		return state.PlatformTenantHealth{Owner: api.CustomerHealth{Score: score, Band: band}}
	}
	got := customers.Rank(customers.RankInputs{Sort: api.Customer360SortHealth,
		Tenants: []state.PlatformTenant{{ID: "t1", Name: "Alpha"}, {ID: "t2", Name: "Beta"}, {ID: "t3", Name: "Gamma"}, {ID: "t4", Name: "Delta"}},
		Health: map[string]state.PlatformTenantHealth{"t1": health(90, api.CustomerHealthHealthy), "t3": health(30, api.CustomerHealthCritical),
			"t4": health(100, api.CustomerHealthUnknown)}})
	var order []string
	for _, c := range got {
		order = append(order, c.Customer.ID)
	}
	if strings.Join(order, ",") != "t3,t1,t2,t4" || got[0].Health == nil || got[0].Health.Band != api.CustomerHealthCritical ||
		got[2].Health != nil || got[3].Health != nil {
		t.Fatalf("order = %v, entries %+v", order, got)
	}
}
