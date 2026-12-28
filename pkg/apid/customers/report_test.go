package customers_test

import (
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCostShare(t *testing.T) {
	for _, tc := range []struct {
		name                string
		cost, customer, app int64
		want                int64
	}{
		{"half", 1000, 50, 100, 500},
		{"rounds down", 1000, 1, 3, 333},
		{"capped at whole", 1000, 150, 100, 1000},
		{"no app time", 1000, 50, 0, 0},
		{"no customer time", 1000, 0, 100, 0},
		{"no cost", 0, 50, 100, 0},
		{"no overflow", math.MaxInt64 / 2, math.MaxInt64 / 4, math.MaxInt64 / 2, math.MaxInt64 / 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := customers.CostShare(tc.cost, tc.customer, tc.app); got != tc.want {
				t.Fatalf("CostShare(%d, %d, %d) = %d, want %d", tc.cost, tc.customer, tc.app, got, tc.want)
			}
		})
	}
}

func TestBuildCostMarginAndTimeline(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	resolved := start.Add(72 * time.Hour)
	finalized := start.Add(24 * time.Hour)
	in := customers.Inputs{
		Tenant: state.PlatformTenant{ID: "t1", ExternalRef: "customer-42", Name: "Customer 42", Status: "active"},
		Start:  start, End: now, Now: now,
		Usage: []state.Customer360AppUsage{
			{AppID: "a1", Requests: 10, Errors: 1, ComputeMS: 250, ResponseBytes: 100},
			{AppID: "a2", Requests: 5, ComputeMS: 100, ResponseBytes: 50},
		},
		AppTraffic: map[string]state.Customer360AppTraffic{"a1": {Requests: 100, RequestTimeMS: 1000},
			"a2": {Requests: 10, RequestTimeMS: 100}},
		Flags:             []api.Customer360Flag{{Project: "shop", Environment: "production", Key: "new-checkout", Type: "boolean", Value: true}},
		AppCostMillicents: map[string]int64{"a1": 40_000, "a2": 3_000},
		CostCurrency:      "USD",
		AppNames:          map[string]string{"a1": "api", "a2": "worker"},
		Statements: []state.PlatformTenantStatement{
			{ID: "s1", PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0), Revision: 1, Status: "finalized", Currency: "USD", AmountMillicents: 50_000, FinalizedAt: &finalized},
			{ID: "s0", PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0), Revision: 0, Status: state.PlatformTenantStatementSuperseded, Currency: "USD", AmountMillicents: 1},
		},
		Issues: []state.Customer360Issue{
			{ID: "i1", AppID: "a1", Title: "boom", State: "resolved", FirstSeenAt: start.Add(time.Hour), ResolvedAt: &resolved, Events: 3, LastEventAt: start.Add(2 * time.Hour)},
			{ID: "i0", AppID: "a1", Title: "old", State: "open", FirstSeenAt: start.AddDate(0, -1, 0), Events: 1, LastEventAt: start.Add(time.Hour)},
		},
		Deployments: []state.Deployment{{ID: "d1", AppID: "a2", Status: "live", CreatedAt: start.Add(48 * time.Hour)}},
	}
	out := customers.Build(in)

	// a1: 40,000 × 250/1000 = 10,000; a2: whole app (100 of 100) = 3,000.
	if out.Cost.CostMillicents != 13_000 || out.Usage.Apps[0].CostMillicents != 10_000 || out.Usage.Apps[1].CostMillicents != 3_000 {
		t.Fatalf("cost = %+v apps %+v", out.Cost, out.Usage.Apps)
	}
	if out.Usage.Requests != 15 || out.Usage.Errors != 1 || out.Usage.ComputeMS != 350 || out.Usage.ResponseBytes != 150 {
		t.Fatalf("usage = %+v", out.Usage)
	}
	if out.Billing.RevenueMillicents != 50_000 || len(out.Billing.Statements) != 1 || out.Billing.Statements[0].ID != "s1" {
		t.Fatalf("billing = %+v", out.Billing)
	}
	if out.Cost.MarginMillicents == nil || *out.Cost.MarginMillicents != 37_000 {
		t.Fatalf("margin = %v", out.Cost.MarginMillicents)
	}
	if out.Cost.Method != api.Customer360CostMethod {
		t.Fatalf("method = %q", out.Cost.Method)
	}
	var kinds []string
	for _, e := range out.Timeline {
		kinds = append(kinds, e.Kind+":"+e.Ref)
	}
	want := []string{"issue.resolved:i1", "deployment:d1", "statement:s1", "issue.first_seen:i1"}
	if len(kinds) != len(want) {
		t.Fatalf("timeline = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("timeline = %v, want %v", kinds, want)
		}
	}
	if out.Timeline[1].Summary != "worker deployment live" {
		t.Fatalf("deployment summary = %q", out.Timeline[1].Summary)
	}
}

func TestBuildUsersAndSelectedUser(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	seenA1, seenA2 := start.Add(time.Hour), start.Add(3*time.Hour)
	base := customers.Inputs{
		Tenant: state.PlatformTenant{ID: "t1"}, Start: start, End: start.Add(24 * time.Hour), Now: start.Add(24 * time.Hour),
		AppNames: map[string]string{"a1": "api", "a2": "worker"},
		Usage:    []state.Customer360AppUsage{{AppID: "a1", Requests: 10}, {AppID: "a2", Requests: 4}},
		Users:    []state.Customer360AppUsers{{AppID: "a1", Users: 3, AffectedUsers: 1}},
	}
	for _, tc := range []struct {
		name        string
		hash        string
		activity    []state.Customer360UserApp
		unavailable []string
		wantUser    bool
	}{
		{name: "no user selected"},
		{name: "selected user", hash: api.SubjectHash("user-1"), wantUser: true, activity: []state.Customer360UserApp{
			{AppID: "a1", Requests: 5, Errors: 1, LastSeen: seenA1}, {AppID: "a2", Requests: 2, LastSeen: seenA2}}},
		{name: "selected user never seen", hash: api.SubjectHash("user-2"), wantUser: true},
		{name: "users unavailable", hash: api.SubjectHash("user-1"), unavailable: []string{customers.PartUsers}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			in.UserHash, in.UserActivity, in.Unavailable = tc.hash, tc.activity, tc.unavailable
			out := customers.Build(in)
			if a := out.Usage.Apps[0]; a.Users != 3 || a.AffectedUsers != 1 {
				t.Fatalf("a1 users = %+v", a)
			}
			if a := out.Usage.Apps[1]; a.Users != 0 || a.AffectedUsers != 0 {
				t.Fatalf("a2 users = %+v", a)
			}
			if (out.User != nil) != tc.wantUser {
				t.Fatalf("user = %+v, want present %v", out.User, tc.wantUser)
			}
			if out.User == nil {
				return
			}
			if out.User.Apps == nil {
				t.Fatal("user apps must encode as []")
			}
			if len(tc.activity) == 0 {
				if out.User.Requests != 0 || out.User.LastSeenAt != nil || len(out.User.Apps) != 0 {
					t.Fatalf("unseen user = %+v", out.User)
				}
				return
			}
			if out.User.Requests != 7 || out.User.Errors != 1 || out.User.LastSeenAt == nil || !out.User.LastSeenAt.Equal(seenA2) {
				t.Fatalf("user totals = %+v", out.User)
			}
			if out.User.Apps[0].AppID != "a2" || out.User.Apps[0].AppName != "worker" || out.User.Apps[1].AppID != "a1" {
				t.Fatalf("user apps = %+v, want most recent first", out.User.Apps)
			}
		})
	}
}

func TestBuildNoMarginAcrossCurrencies(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	out := customers.Build(customers.Inputs{
		Tenant: state.PlatformTenant{ID: "t1"}, Start: start, End: start.Add(time.Hour), Now: start.Add(time.Hour),
		CostCurrency:      "USD",
		Statements:        []state.PlatformTenantStatement{{ID: "s1", PeriodStart: start, Currency: "EUR", AmountMillicents: 10}},
		Unavailable:       []string{"usage", "cost", "usage"},
		Usage:             []state.Customer360AppUsage{{AppID: "a1", ComputeMS: 10}},
		AppCostMillicents: map[string]int64{"a1": 500},
	})
	if out.Cost.MarginMillicents != nil {
		t.Fatalf("margin across currencies = %d", *out.Cost.MarginMillicents)
	}
	// No request time recorded for a1: its cost is named, not guessed.
	if out.Cost.CostMillicents != 0 || len(out.Cost.UnsharedApps) != 1 || out.Cost.UnsharedApps[0] != "a1" {
		t.Fatalf("cost = %+v", out.Cost)
	}
	if out.Billing.Currency != "EUR" || out.Billing.RevenueMillicents != 10 {
		t.Fatalf("billing = %+v", out.Billing)
	}
	if len(out.Unavailable) != 2 || out.Unavailable[0] != "cost" || out.Unavailable[1] != "usage" {
		t.Fatalf("unavailable = %v", out.Unavailable)
	}
	if out.Issues == nil || out.Usage.Apps == nil || out.Identity.Consumers == nil || out.Timeline == nil {
		t.Fatal("empty lists must encode as []")
	}
}

// adr: 20261209093623 — slice 1c: the customer's platform_tenant.* and
// product.customer.* records and the SLO burn episodes of the apps it used
// join the timeline; entries outside the period are left off.
func TestBuildTimelineActivityAndSLOBurn(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return start.Add(time.Duration(h) * time.Hour) }
	resolved := at(5)
	out := customers.Build(customers.Inputs{
		Tenant: state.PlatformTenant{ID: "t1"}, Start: start, End: at(24), Now: at(24),
		AppNames: map[string]string{"a1": "shop"},
		Activity: []state.Customer360Activity{
			{ID: "r1", Kind: "product.customer.plan_changed", At: at(3), AppID: "a1", Plan: "pro"},
			{ID: "r2", Kind: "platform_tenant.status_changed", At: at(1), Status: "suspended"},
			{ID: "r3", Kind: "platform_tenant.created", At: start.Add(-time.Hour)},
		},
		SLOEpisodes: []state.Customer360SLOEpisode{
			{ID: "e1", AppID: "a1", RuleName: "checkout availability", OpenedAt: at(2), ResolvedAt: &resolved},
			{ID: "e2", AppID: "a1", OpenedAt: start.Add(-2 * time.Hour)},
		},
	})
	got := make([]string, 0, len(out.Timeline))
	for _, e := range out.Timeline {
		got = append(got, e.Kind+"|"+e.Ref+"|"+e.Summary)
	}
	want := []string{
		"slo.burn_ended|e1|shop SLO burn (checkout availability) ended",
		"product.customer.plan_changed|r1|shop Product Control: plan changed, plan pro",
		"slo.burn_started|e1|shop SLO burn (checkout availability) started",
		"platform_tenant.status_changed|r2|status changed, status suspended",
	}
	if len(got) != len(want) {
		t.Fatalf("timeline = %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("timeline[%d] = %q, want %q (all %q)", i, got[i], want[i], got)
		}
	}
	if out.Timeline[1].AppID != "a1" || out.Timeline[3].AppID != "" {
		t.Fatalf("app ids = %+v", out.Timeline)
	}
}

// adr: 20261212122309 — the AI part sums the customer's AI gateway usage,
// and cost and margin include its USD cost.
func TestBuildAISpendInCostAndMargin(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := start.Add(48 * time.Hour)
	in := customers.Inputs{
		Tenant: state.PlatformTenant{ID: "t1"}, Start: start, End: now, Now: now,
		Usage:             []state.Customer360AppUsage{{AppID: "a1", Requests: 10, ComputeMS: 500}},
		AppTraffic:        map[string]state.Customer360AppTraffic{"a1": {Requests: 10, RequestTimeMS: 1000}},
		AppCostMillicents: map[string]int64{"a1": 10_000},
		CostCurrency:      api.BillingCurrency,
		AppNames:          map[string]string{"a1": "api"},
		AI: []state.Customer360AIUsage{
			{IntegrationID: "i1", IntegrationName: "openai", AppID: "a1", Requests: 3, ErrorRequests: 1, InputTokens: 300, OutputTokens: 100,
				CachedInputTokens: 50, CostMillicents: 4_000},
			{IntegrationID: "i1", IntegrationName: "openai", Requests: 1, InputTokens: 10, OutputTokens: 5, CostMillicents: 500},
		},
		Statements: []state.PlatformTenantStatement{{ID: "s1", PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0), Revision: 1,
			Status: "finalized", Currency: api.BillingCurrency, AmountMillicents: 20_000}},
	}
	out := customers.Build(in)
	if out.AI.Currency != api.BillingCurrency || out.AI.Requests != 4 || out.AI.ErrorRequests != 1 || out.AI.Tokens != 415 ||
		out.AI.CachedInputTokens != 50 || out.AI.CostMillicents != 4_500 || len(out.AI.Usage) != 2 ||
		out.AI.Usage[0].AppName != "api" || out.AI.Usage[1].AppID != "" || out.AI.Usage[0].Tokens != 400 {
		t.Fatalf("ai = %+v", out.AI)
	}
	if out.Cost.ComputeCostMillicents != 5_000 || out.Cost.AICostMillicents != 4_500 || out.Cost.CostMillicents != 9_500 ||
		out.Cost.MarginMillicents == nil || *out.Cost.MarginMillicents != 10_500 {
		t.Fatalf("cost = %+v", out.Cost)
	}
	// AI cost in USD is not added to a cost in another currency.
	in.CostCurrency = "EUR"
	if out := customers.Build(in); out.Cost.CostMillicents != 5_000 || out.Cost.AICostMillicents != 4_500 {
		t.Fatalf("EUR cost = %+v", out.Cost)
	}
	// No AI usage: an empty part, never null.
	in.AI, in.CostCurrency = nil, api.BillingCurrency
	if out := customers.Build(in); out.AI.Usage == nil || out.AI.CostMillicents != 0 || out.Cost.CostMillicents != 5_000 {
		t.Fatalf("no AI = %+v %+v", out.AI, out.Cost)
	}
}

// gbHourMBMS is one GB-hour of measured memory in MB-milliseconds.
const gbHourMBMS = 1024 * 3_600_000

// adr: 20261222164500 — a customer's agent runs add their model spend and
// their memory, at the overage rate, to a USD cost, failed runs included, and a customer without runs has no part.
func TestBuildAgentRuns(t *testing.T) {
	in := customers.Inputs{Tenant: state.PlatformTenant{ID: "t1"}, CostCurrency: api.BillingCurrency,
		Statements: []state.PlatformTenantStatement{{ID: "s1", Status: "finalized", Currency: "USD", AmountMillicents: 50_000}}}
	if out := customers.Build(in); out.Agents != nil || out.Cost.AgentAICostMillicents != 0 {
		t.Fatalf("no runs: agents %+v cost %+v", out.Agents, out.Cost)
	}
	in.Agents = []state.Customer360AgentRuns{
		{AgentID: "g1", AgentName: "triage", Runs: 5, Succeeded: 3, Cancelled: 1, ModelCalls: 9, AICostMillicents: 7_000,
			UnsuccessfulAICostMillicents: 2_000, BillableMBMS: 2 * gbHourMBMS, ChargedMillicents: 30_000},
		{AgentID: "g2", AgentName: "report", Runs: 1, Succeeded: 1, AICostMillicents: 1_000, BillableMBMS: gbHourMBMS / 2},
	}
	const rate = int64(api.OverageMillicentsPerGBHour)
	const compute = 2*rate + rate/2
	out := customers.Build(in)
	if a := out.Agents; a == nil || a.Runs != 6 || a.Succeeded != 4 || a.Failed != 1 || a.Cancelled != 1 || a.AICostMillicents != 8_000 || a.RevenueMillicents != 30_000 ||
		len(a.Usage) != 2 || a.Usage[0].Failed != 1 || a.Usage[0].UnsuccessfulAICostMillicents != 2_000 || a.Usage[0].ComputeMBMS != 2*gbHourMBMS ||
		a.Usage[0].ComputeCostMillicents != 2*rate || a.Usage[1].ComputeCostMillicents != rate/2 || a.ComputeCostMillicents != compute {
		t.Fatalf("agents = %+v", out.Agents)
	}
	if out.Cost.CostMillicents != 8_000+compute || out.Cost.AgentAICostMillicents != 8_000 || out.Cost.AgentComputeCostMillicents != compute || out.Cost.MarginMillicents == nil ||
		*out.Cost.MarginMillicents != out.Billing.RevenueMillicents-8_000-compute {
		t.Fatalf("cost = %+v, revenue %d", out.Cost, out.Billing.RevenueMillicents)
	}
	in.CostCurrency = "EUR"
	if out := customers.Build(in); out.Cost.CostMillicents != 0 || out.Cost.AgentAICostMillicents != 8_000 || out.Cost.AgentComputeCostMillicents != compute {
		t.Fatalf("EUR cost = %+v", out.Cost)
	}
}
