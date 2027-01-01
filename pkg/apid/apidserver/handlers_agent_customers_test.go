package apidserver_test

// adr: 20261222164500 — a customer finds, starts, follows and cancels the
// agents it buys with its own token; each scope opens only its own routes,
// and another customer's run does not exist.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCustomerStartsRunsJourney(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	e.ConfigureAgentsForTest(t)
	ctx := t.Context()
	pool, account := (*e.Pool()), (*e.Acct()).ID
	store := state.NewPgStore(pool)
	if _, _, err := agents.New(pool).CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "the seller's prompt", TimeoutSec: 60}, 5); err != nil {
		t.Fatal(err)
	}
	seller := func(method, path string, body any, want int) string {
		t.Helper()
		rec := e.Do(t, method, path, body, nil)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	price := int64(50_000)
	seller(http.MethodPut, "/v1/agent-offers/triage", api.AgentOfferRequest{Title: "Triage", CustomerStart: true,
		InputSchema: json.RawMessage(`{"type":"object","required":["url"],"properties":{"url":{"type":"string"}}}`),
		Pricing:     api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}}, http.StatusOK)
	plan, err := store.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account, Name: "gold", Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	daily := 2
	seller(http.MethodPut, "/v1/account/platform-tenant-plans/"+plan.ID+"/agents/triage", api.PlanAgentRequest{MaxRunsPerDay: &daily}, http.StatusOK)

	scopes := []string{api.ScopePlatformTenantAgentsRead, api.ScopePlatformTenantAgentsRun, api.ScopePlatformTenantAgentsApprove}
	type customer struct {
		id     string
		tokens map[string]string
	}
	join := func(ref string) customer {
		t.Helper()
		tenant, _, err := store.CreatePlatformTenant(ctx, account, ref, ref, 250)
		if err != nil {
			t.Fatal(err)
		}
		from := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
		card, err := store.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: account, TenantID: tenant.ID, Currency: "USD", EffectiveFrom: from})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.RecordPlatformTenantPlanAssignment(ctx, state.PlatformTenantPlanAssignment{AccountID: account, TenantID: tenant.ID,
			PlanID: plan.ID, RateCardID: card.ID, EffectiveFrom: from}); err != nil {
			t.Fatal(err)
		}
		c := customer{id: tenant.ID, tokens: map[string]string{}}
		for _, scope := range scopes {
			var out api.CreatePlatformTenantAccessTokenResponse
			raw := seller(http.MethodPost, "/v1/account/platform-tenants/"+tenant.ID+"/access-tokens",
				api.CreatePlatformTenantAccessTokenRequest{Name: strings.ReplaceAll(scope, ":", "-"), Scopes: []string{scope}}, http.StatusCreated)
			if err := json.Unmarshal([]byte(raw), &out); err != nil {
				t.Fatal(err)
			}
			c.tokens[scope] = out.Token
		}
		return c
	}
	acme, globex := join("acme"), join("globex")
	const self = "/v1/platform-tenant-self"
	as := func(c customer, scope, method, path string, body any) *httptest.ResponseRecorder {
		return e.Do(t, method, self+path, body, map[string]string{"Authorization": "Bearer " + c.tokens[scope]})
	}
	read, runScope, approve := scopes[0], scopes[1], scopes[2]

	list := as(acme, read, http.MethodGet, "/agents", nil)
	if body := list.Body.String(); list.Code != http.StatusOK || !strings.Contains(body, `"can_start":true`) || !strings.Contains(body, `"url"`) || strings.Contains(body, "prompt") {
		t.Fatalf("agents = %d %s", list.Code, body)
	}
	inputs := api.CreateCustomerAgentRunRequest{Inputs: json.RawMessage(`{"url":"https://example.com"}`), DedupeKey: "one"}
	started := as(acme, runScope, http.MethodPost, "/agents/triage/runs", inputs)
	var run api.CustomerAgentRun
	if started.Code != http.StatusAccepted || json.Unmarshal(started.Body.Bytes(), &run) != nil || run.State != api.CustomerRunQueued || !run.StartedByCustomer {
		t.Fatalf("start = %d %s", started.Code, started.Body)
	}
	if again := as(acme, runScope, http.MethodPost, "/agents/triage/runs", inputs); again.Code != http.StatusOK || !strings.Contains(again.Body.String(), run.ID) {
		t.Fatalf("same key = %d %s", again.Code, again.Body)
	}
	if bad := as(acme, runScope, http.MethodPost, "/agents/triage/runs", api.CreateCustomerAgentRunRequest{Inputs: json.RawMessage(`{}`)}); bad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad inputs = %d %s", bad.Code, bad.Body)
	}

	// Every route: the right scope opens it, the others do not, and for the
	// other customer the run is not there.
	routes := []struct{ method, path, scope string }{
		{http.MethodGet, "/agent-runs/" + run.ID, read}, {http.MethodGet, "/agent-runs/" + run.ID + "/events", read},
		{http.MethodGet, "/agent-runs/" + run.ID + "/outputs", read}, {http.MethodGet, "/agent-runs/" + run.ID + "/outputs/files/a.txt", read},
		{http.MethodGet, "/agent-runs/" + run.ID + "/approvals", approve}, {http.MethodDelete, "/agent-runs/" + run.ID, runScope},
	}
	for _, r := range routes {
		for _, scope := range scopes {
			if scope == r.scope {
				continue
			}
			if rec := as(acme, scope, r.method, r.path, nil); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s with %s = %d", r.method, r.path, scope, rec.Code)
			}
		}
		if rec := as(globex, r.scope, r.method, r.path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("another customer's %s %s = %d %s", r.method, r.path, rec.Code, rec.Body)
		}
	}
	if rec := as(globex, read, http.MethodGet, "/agent-runs", nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), run.ID) {
		t.Errorf("the other customer's runs = %d %s", rec.Code, rec.Body)
	}
	if rec := as(acme, read, http.MethodGet, "/agent-runs/"+run.ID+"/events", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"queued"`) {
		t.Errorf("events = %d %s", rec.Code, rec.Body)
	}
	if rec := as(acme, read, http.MethodGet, "/agent-usage", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reserved_millicents":50000`) {
		t.Errorf("usage = %d %s", rec.Code, rec.Body)
	}
	if rec := as(acme, runScope, http.MethodDelete, "/agent-runs/"+run.ID, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"cancelled"`) {
		t.Errorf("cancel = %d %s", rec.Code, rec.Body)
	}

	// The plan allows two runs a day; then the seller pauses its customers.
	inputs.DedupeKey = ""
	if rec := as(acme, runScope, http.MethodPost, "/agents/triage/runs", inputs); rec.Code != http.StatusAccepted {
		t.Fatalf("second run = %d %s", rec.Code, rec.Body)
	}
	if rec := as(acme, runScope, http.MethodPost, "/agents/triage/runs", inputs); rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), `"limit":2`) {
		t.Fatalf("third run = %d %s", rec.Code, rec.Body)
	}
	if body := seller(http.MethodPut, "/v1/account/agent-customer-settings", api.AgentCustomerSettingsRequest{StartsPaused: true}, http.StatusOK); !strings.Contains(body, `"monthly_spend_millicents":5000000`) {
		t.Fatalf("settings = %s", body)
	}
	if rec := as(globex, runScope, http.MethodPost, "/agents/triage/runs", inputs); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodeAgentStartsPaused) {
		t.Fatalf("paused start = %d %s", rec.Code, rec.Body)
	}
	if body := seller(http.MethodGet, "/v1/account/platform-tenants/"+globex.id+"/agent-settings", nil, http.StatusOK); !strings.Contains(body, `"effective":{"starts_paused":true`) {
		t.Fatalf("the customer's settings = %s", body)
	}
}
