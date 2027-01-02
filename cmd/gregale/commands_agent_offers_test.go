package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261222164500 — `agent offer set` keeps the terms it is not given,
// and never invents a price.
func TestApplyAgentOfferFlags(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	yes := true
	perRun := api.AgentOfferRequest{Title: "Review", ModelKey: "seller", CustomerStart: true, InputSchema: json.RawMessage(`{}`),
		Pricing: api.AgentOfferPricing{Model: "per_run", PriceMillicents: n(250_000)}}
	usage := api.AgentOfferRequest{Title: "Review", ModelKey: "seller",
		Pricing: api.AgentOfferPricing{Model: "usage", AIMarkupBasisPoints: n(2_000), ComputeMillicentsPerGBHour: n(10_000), ChargeFailedRuns: &yes}}
	checked := perRun
	checked.Pricing.ChargeFailedChecks, checked.Pricing.AIMarkupBasisPoints, checked.Pricing.ComputeMillicentsPerGBHour = &yes, n(500), n(10_000)
	for name, tc := range map[string]struct {
		from  api.AgentOfferRequest
		flags agentOfferFlags
		want  string // JSON of the pricing, or the error's text
		fails bool
	}{
		"new offer":           {flags: agentOfferFlags{title: "R", price: "2.5", set: map[string]bool{"title": true, "price": true}}, want: `{"model":"per_run","price_millicents":250000}`},
		"new without a title": {flags: agentOfferFlags{price: "1", set: map[string]bool{"price": true}}, want: "--title is required", fails: true},
		"new without a price": {flags: agentOfferFlags{title: "R", set: map[string]bool{"title": true}}, want: "set a price", fails: true},
		"keeps the price":     {from: perRun, flags: agentOfferFlags{title: "R2", set: map[string]bool{"title": true}}, want: `{"model":"per_run","price_millicents":250000}`},
		"both models":         {from: perRun, flags: agentOfferFlags{price: "1", computePrice: "1", set: map[string]bool{"price": true, "compute-price": true}}, want: "only with --failed-checks charge", fails: true},
		"charges failed checks": {from: perRun, flags: agentOfferFlags{failedChecks: "charge", computePrice: "0.1", aiMarkup: 500, set: map[string]bool{"failed-checks": true, "compute-price": true, "ai-markup-basis-points": true}},
			want: `{"model":"per_run","price_millicents":250000,"ai_markup_basis_points":500,"compute_millicents_per_gb_hour":10000,"charge_failed_checks":true}`},
		"failed checks need prices": {from: perRun, flags: agentOfferFlags{failedChecks: "charge", set: map[string]bool{"failed-checks": true}},
			want: "--failed-checks charge also needs --compute-price and --ai-markup-basis-points", fails: true},
		"a new price keeps the failed checks": {from: checked, flags: agentOfferFlags{price: "3", set: map[string]bool{"price": true}},
			want: `{"model":"per_run","price_millicents":300000,"ai_markup_basis_points":500,"compute_millicents_per_gb_hour":10000,"charge_failed_checks":true}`},
		"failed checks free again": {from: checked, flags: agentOfferFlags{failedChecks: "free", set: map[string]bool{"failed-checks": true}}, want: `{"model":"per_run","price_millicents":250000}`},
		"usage, checks charged": {from: usage, flags: agentOfferFlags{failedRuns: "free", failedChecks: "charge", set: map[string]bool{"failed-runs": true, "failed-checks": true}},
			want: `{"model":"usage","ai_markup_basis_points":2000,"compute_millicents_per_gb_hour":10000,"charge_failed_runs":false,"charge_failed_checks":true}`},
		"checked price to usage": {from: checked, flags: agentOfferFlags{failedRuns: "free", computePrice: "0.1", aiMarkup: 5, set: map[string]bool{"failed-runs": true, "compute-price": true, "ai-markup-basis-points": true}},
			want: `{"model":"usage","ai_markup_basis_points":5,"compute_millicents_per_gb_hour":10000,"charge_failed_runs":false}`},
		"failed checks misspelt": {from: perRun, flags: agentOfferFlags{failedChecks: "yes", set: map[string]bool{"failed-checks": true}}, want: "charge or free", fails: true},
		"to usage needs every term": {from: perRun, flags: agentOfferFlags{computePrice: "0.1", set: map[string]bool{"compute-price": true}},
			want: "also needs --ai-markup-basis-points and --failed-runs", fails: true},
		"to usage": {from: perRun, flags: agentOfferFlags{computePrice: "0.1", aiMarkup: 500, failedRuns: "free", set: map[string]bool{"compute-price": true, "ai-markup-basis-points": true, "failed-runs": true}},
			want: `{"model":"usage","ai_markup_basis_points":500,"compute_millicents_per_gb_hour":10000,"charge_failed_runs":false}`},
		"one usage term": {from: usage, flags: agentOfferFlags{failedRuns: "free", set: map[string]bool{"failed-runs": true}},
			want: `{"model":"usage","ai_markup_basis_points":2000,"compute_millicents_per_gb_hour":10000,"charge_failed_runs":false}`},
		"customer key drops the markup": {from: usage, flags: agentOfferFlags{modelKey: "customer", set: map[string]bool{"model-key": true}},
			want: `{"model":"usage","compute_millicents_per_gb_hour":10000,"charge_failed_runs":true}`},
		"back to the seller's key needs a markup": {from: api.AgentOfferRequest{Title: "R", ModelKey: "customer", Pricing: api.AgentOfferPricing{Model: "usage", ComputeMillicentsPerGBHour: n(1), ChargeFailedRuns: &yes}},
			flags: agentOfferFlags{modelKey: "seller", set: map[string]bool{"model-key": true}}, want: "also needs --ai-markup-basis-points", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := applyAgentOfferFlags(tc.from, &tc.flags)
			if tc.fails {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err = %v, want %q", err, tc.want)
				}
				return
			}
			pricing, _ := json.Marshal(got.Pricing)
			if err != nil || string(pricing) != tc.want || got.CustomerStart != tc.from.CustomerStart || string(got.InputSchema) != string(tc.from.InputSchema) {
				t.Fatalf("got %s %+v, %v", pricing, got, err)
			}
		})
	}
}

// adr: 20261222164500 — each command makes the calls it names.
func TestAgentOfferCommands(t *testing.T) {
	const tenant = "6f1d0c7e-3b2a-4f8e-9c1d-2a4b6c8d0e1f"
	dir := t.TempDir()
	schema, logo, big := filepath.Join(dir, "inputs.json"), filepath.Join(dir, "logo.png"), filepath.Join(dir, "big.png")
	for path, content := range map[string][]byte{schema: []byte(`{"type":"object"}`), logo: []byte("png"), big: make([]byte, api.AgentSellerPageLogoMaxBytes+1)} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/agent-offers/new":
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeAgentOfferNotFound, "Offer not found", "no offer"))
		case r.URL.Path == "/v1/account/platform-tenant-plans":
			writeJSONTest(w, api.PlatformTenantPlanListResponse{Plans: []api.PlatformTenantPlanResponse{{ID: "p1", Name: "team"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/account/platform-tenant-plans/p1/agents":
			writeJSONTest(w, api.PlanAgentList{Items: []api.PlanAgent{{Agent: "reviewer", IncludedRunsPerMonth: 5}}})
		case r.Method == http.MethodPut && r.URL.Path == "/v1/account/platform-tenant-plans/p1/agents/reviewer":
			two := 2
			writeJSONTest(w, api.PlanAgentList{Items: []api.PlanAgent{{Agent: "other", IncludedRunsPerMonth: 9}, {Agent: "reviewer", IncludedRunsPerMonth: 5, MaxConcurrent: &two}}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/account/agent-customer-settings":
			_, _ = w.Write([]byte(`{"starts_paused":true,"monthly_spend_millicents":7,"effective":{}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/agent-offers/sold":
			_, _ = w.Write([]byte(`{"title":"Sold","pricing":{"model":"per_run","price_millicents":100000},"trial_runs":2,"connections":[{"provider":"github","scopes":["repo"]}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/account/agent-widget":
			_, _ = w.Write([]byte(`{"key":"wgt_a","sites":["https://acme.example"],"visitor_messages":2,"visitor_messages_per_day":50}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/account/agent-page":
			_, _ = w.Write([]byte(`{"seller_name":"Acme","home_url":"https://acme.example/agents","accent_color":"#1a73e8"}`))
		case r.Method == http.MethodDelete, strings.HasSuffix(r.URL.Path, "/agent-page/logo"):
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	var sink bytes.Buffer
	oldOut := osStdout
	osStdout = &sink
	defer func() { osStdout = oldOut }()
	for _, tc := range []struct {
		args string
		last string // the last call; "" when the command must refuse without a write
	}{
		{"set new --title Review --price 2.50 --customer-start --input-schema " + schema,
			`PUT /v1/agent-offers/new {"title":"Review","pricing":{"model":"per_run","price_millicents":250000},"input_schema":{"type":"object"},"customer_start":true}`},
		{"delete reviewer", "DELETE /v1/agent-offers/reviewer"},
		{"plan-set reviewer --plan team --max-concurrent 2", `PUT /v1/account/platform-tenant-plans/p1/agents/reviewer {"included_runs_per_month":5,"max_concurrent":2}`},
		{"plan-delete reviewer --plan team", "DELETE /v1/account/platform-tenant-plans/p1/agents/reviewer"},
		{"limits-set --monthly-spend 100", `PUT /v1/account/agent-customer-settings {"starts_paused":true,"monthly_spend_millicents":10000000}`},
		{"limits-set --starts on --monthly-spend none", `PUT /v1/account/agent-customer-settings {"starts_paused":false}`},
		{"limits-set --starts paused --tenant=", ""},
		{"link-create --tenant " + tenant + " --allow run,approve", `POST /v1/account/platform-tenants/` + tenant + `/agents-link {"scopes":["platform_tenant:agents:run","platform_tenant:agents:approve"]}`},
		{"link-create --tenant " + tenant + " --allow admin", ""},
		{"link-revoke --tenant " + tenant, "DELETE /v1/account/platform-tenants/" + tenant + "/agents-link"},
		{"charges --tenant " + tenant + " --month 2026-12 --limit 5", "GET /v1/account/platform-tenants/" + tenant + "/agent-charges?limit=5&month=2026-12"},
		{"charge-waive r1 --tenant " + tenant + " --reason late", "POST /v1/account/platform-tenants/" + tenant + `/agent-charges/r1/waive {"reason":"late"}`},
		{"charge-waive r1 --tenant " + tenant, ""},
		{"disputes --state rejected --limit 5", "GET /v1/account/agent-charge-disputes?limit=5&state=rejected"},
		{"dispute-accept r1 --tenant " + tenant, "POST /v1/account/platform-tenants/" + tenant + `/agent-charges/r1/dispute {"accept":true}`},
		{"dispute-reject r1 --tenant " + tenant + " --reply fine", "POST /v1/account/platform-tenants/" + tenant + `/agent-charges/r1/dispute {"accept":false,"reply":"fine"}`},
		{"dispute-reject r1 --tenant " + tenant, ""},
		{"key-delete openai --tenant " + tenant, "DELETE /v1/account/platform-tenants/" + tenant + "/agent-model-keys/openai"},
		{"list --tenant " + tenant, ""},
		{"set sold --title Renamed", `PUT /v1/agent-offers/sold {"title":"Renamed","pricing":{"model":"per_run","price_millicents":100000},"trial_runs":2,"connections":[{"provider":"github","scopes":["repo"]}]}`},
		{"set sold --files optional --chat", `PUT /v1/agent-offers/sold {"title":"Sold","pricing":{"model":"per_run","price_millicents":100000},"trial_runs":2,"connections":[{"provider":"github","scopes":["repo"]}],"files":"optional","chat":true}`},
		{"set sold --chat --chat-pricing conversation --chat-messages-max 20", `PUT /v1/agent-offers/sold {"title":"Sold","pricing":{"model":"per_run","price_millicents":100000},"trial_runs":2,"connections":[{"provider":"github","scopes":["repo"]}],"chat":true,"chat_pricing":"conversation","chat_messages_max":20}`},
		{"set sold --trial-runs 0 --connect none", `PUT /v1/agent-offers/sold {"title":"Sold","pricing":{"model":"per_run","price_millicents":100000}}`},
		{"set sold --connect slack:chat:write,users:read --connect github:repo", `PUT /v1/agent-offers/sold {"title":"Sold","pricing":{"model":"per_run","price_millicents":100000},"trial_runs":2,"connections":[{"provider":"slack","scopes":["chat:write","users:read"]},{"provider":"github","scopes":["repo"]}]}`},
		{"set sold --connect github", ""},
		{"link-create --tenant " + tenant + " --allow connect", `POST /v1/account/platform-tenants/` + tenant + `/agents-link {"scopes":["platform_tenant:agents:connect"]}`},
		{"page", "GET /v1/account/agent-page"},
		{"page-set --domain agents.acme.example --accent-color none", `PUT /v1/account/agent-page {"seller_name":"Acme","home_url":"https://acme.example/agents","domain":"agents.acme.example"}`},
		{"page-set --logo " + logo, `PUT /v1/account/agent-page/logo {"image":"cG5n"}`},
		{"page-set --logo none", "DELETE /v1/account/agent-page/logo"},
		{"page-set --logo " + big, ""},
		{"page-set", ""},
		{"page-set --public-name acme --signup-plan team --auth-app shop-auth", `PUT /v1/account/agent-page {"seller_name":"Acme","home_url":"https://acme.example/agents","accent_color":"#1a73e8","public":{"slug":"acme","signup_plan_id":"p1","auth_app":"shop-auth"}}`},
		{"page-set --public-name acme --signup-plan team", `PUT /v1/account/agent-page {"seller_name":"Acme","home_url":"https://acme.example/agents","accent_color":"#1a73e8","public":{"slug":"acme","signup_plan_id":"p1"}}`},
		{"page-set --public-name none", `PUT /v1/account/agent-page {"seller_name":"Acme","home_url":"https://acme.example/agents","accent_color":"#1a73e8"}`},
		{"ratings triage", "GET /v1/agent-offers/triage/ratings"},
		{"earnings", "GET /v1/agent-earnings"},
		{"earnings --month 2026-12", "GET /v1/agent-earnings?month=2026-12"},
		{"earnings-get triage --month 2026-12", "GET /v1/agent-offers/triage/earnings?month=2026-12"},
		{"earnings-get", ""},
		{"page-set --public-name acme --signup-plan team --show-ratings", `PUT /v1/account/agent-page {"seller_name":"Acme","home_url":"https://acme.example/agents","accent_color":"#1a73e8","public":{"slug":"acme","signup_plan_id":"p1","show_ratings":true}}`},
		{"signups --standing trial", "GET /v1/account/agent-signups?standing=trial"},
		{"widget", "GET /v1/account/agent-widget"},
		{"widget-set", ""},
		{"widget-set --site https://a.example --site https://b.example", `PUT /v1/account/agent-widget {"sites":["https://a.example","https://b.example"],"visitor_messages":2,"visitor_messages_per_day":50}`},
		{"widget-set --visitor-messages 0", `PUT /v1/account/agent-widget {"sites":["https://acme.example"],"visitor_messages_per_day":50}`},
		{"widget-delete", "DELETE /v1/account/agent-widget"},
		{"signup-approve " + tenant, "PUT /v1/account/platform-tenants/" + tenant + `/agent-standing {"standing":"approved"}`},
		{"signup-hold " + tenant, "PUT /v1/account/platform-tenants/" + tenant + `/agent-standing {"standing":"held"}`},
		{"schedules --tenant " + tenant, "GET /v1/account/platform-tenants/" + tenant + "/agent-schedules"},
		{"schedule-delete s1 --tenant " + tenant, "DELETE /v1/account/platform-tenants/" + tenant + "/agent-schedules/s1"},
	} {
		calls = nil
		sink.Reset()
		code := cmdAgentOffers(strings.Fields(tc.args))
		if tc.last == "" {
			if code == 0 || len(calls) != 0 {
				t.Errorf("%s: exit %d, calls %q; want a refusal", tc.args, code, calls)
			}
			continue
		}
		if code != 0 || len(calls) == 0 || calls[len(calls)-1] != tc.last {
			t.Errorf("%s: exit %d, calls %q; want last %q", tc.args, code, calls, tc.last)
		}
		if out := strings.Join(strings.Fields(sink.String()), " "); strings.HasPrefix(tc.args, "plan-set") && !strings.HasSuffix(out, "MAX OPEN reviewer 5 - 2") {
			t.Errorf("%s printed %q; want the agent's saved terms", tc.args, out)
		}
	}
}

// Every command in the dispatch table is in help and in the command tree.
func TestAgentOfferCommandsAreListed(t *testing.T) {
	parent := nestedCliCommand("agents", "offers")
	for verb := range agentOfferVerbs {
		found := false
		for _, sub := range parent.Subcommands {
			found = found || sub.Name == verb
		}
		aliased := false
		for _, alias := range cliTreeAliases {
			aliased = aliased || alias.Old == "agents offers "+verb
		}
		if !found || !aliased {
			t.Errorf("agents offers %s: in help %v, in the tree %v", verb, found, aliased)
		}
	}
}

// adr: 20270102120000 — a negative margin, a deleted agent and a cut list are
// plain to see.
func TestPrintAgentEarnings(t *testing.T) {
	sums := api.AgentEarningsSums{Runs: 4, Succeeded: 3, ChargedRuns: 1, TrialRuns: 1, IncludedRuns: 1, PendingRuns: 1, RevenueMillicents: 100_000,
		AICostMillicents: 150_000, ComputeCostMillicents: 50_000, MarginMillicents: -100_000}
	for _, tc := range []struct {
		out  any
		want []string
	}{
		{api.AgentEarningsList{Currency: "USD", Month: "2026-12", Total: sums, Items: []api.AgentEarnings{
			{Agent: "triage", Customers: 2, AgentEarningsSums: sums, Rating: &api.PublicAgentRating{Customers: 2, PositivePercent: 50}}, {Agent: "old", Deleted: true}}},
			[]string{"triage 2 4 3 1 2 " + formatMillicents("USD", 100_000), formatMillicents("USD", -100_000), "50% of 2", "old (deleted)", "1 runs are not charged yet", "finished in 2026-12"}},
		{api.AgentEarningsReport{Currency: "USD", Month: "2026-12", AgentEarnings: api.AgentEarnings{Agent: "triage", Customers: 200, AgentEarningsSums: sums},
			Items: []api.AgentCustomerEarnings{{TenantID: "t1", Customer: "ada\x1b[31m", AgentEarningsSums: sums}}},
			[]string{"t1 4 3 1 2", "Showing the 1 customers with the lowest margin, of 200."}},
	} {
		var buf strings.Builder
		if err := printAgentOffers(&buf, tc.out); err != nil {
			t.Fatal(err)
		}
		got := strings.Join(strings.Fields(buf.String()), " ")
		for _, want := range tc.want {
			if !strings.Contains(got, want) || strings.Contains(got, "\x1b") {
				t.Errorf("printed %q; want %q", got, want)
			}
		}
	}
}
