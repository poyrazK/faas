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
		"both models":         {from: perRun, flags: agentOfferFlags{price: "1", computePrice: "1", set: map[string]bool{"price": true, "compute-price": true}}, want: "one or the other", fails: true},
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
	schema := filepath.Join(t.TempDir(), "inputs.json")
	if err := os.WriteFile(schema, []byte(`{"type":"object"}`), 0o600); err != nil {
		t.Fatal(err)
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
		case r.Method == http.MethodDelete:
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
		{"key-delete openai --tenant " + tenant, "DELETE /v1/account/platform-tenants/" + tenant + "/agent-model-keys/openai"},
		{"list --tenant " + tenant, ""},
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
