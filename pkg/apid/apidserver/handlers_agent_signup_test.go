package apidserver_test

// adr: 20261227203000: a stranger signs up on a seller's public page, uses
// its free run, is refused a paid one, and starts it once the seller approves.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestStrangerSignsUpForAnAgent(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	e.ConfigureAgentsForTest(t)
	ctx := t.Context()
	pool, account := (*e.Pool()), (*e.Acct()).ID
	store, agentStore := state.NewPgStore(pool), agents.New(pool)
	if _, _, err := agentStore.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "the seller's prompt", TimeoutSec: 60}, 5); err != nil {
		t.Fatal(err)
	}
	do := func(who map[string]string, method, path string, body any, want int) []byte {
		t.Helper()
		rec := e.Do(t, method, path, body, who)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, want)
		}
		return rec.Body.Bytes()
	}
	nobody := map[string]string{"Authorization": ""}
	price := int64(50_000)
	do(nil, http.MethodPut, "/v1/agent-offers/triage", api.AgentOfferRequest{Title: "Triage", CustomerStart: true, TrialRuns: 1,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"secret_field":{"type":"string"}}}`),
		Pricing:     api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}}, http.StatusOK)
	free, err := store.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account, Name: "starter", Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	fee, err := store.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account, Name: "team", Currency: "USD", BaseFeeMillicentsPerMonth: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	do(nil, http.MethodPut, "/v1/account/platform-tenant-plans/"+free.ID+"/agents/triage", api.PlanAgentRequest{}, http.StatusOK)

	do(nobody, http.MethodGet, agentPageURL+"/public?seller=acme", nil, http.StatusNotFound)
	open := func(planID string) api.AgentSellerPageRequest {
		return api.AgentSellerPageRequest{SellerName: "Acme", Public: &api.AgentPublicPageSettings{Slug: "acme", SignupPlanID: planID}}
	}
	if raw := do(nil, http.MethodPut, "/v1/account/agent-page", open(fee.ID), http.StatusConflict); !strings.Contains(string(raw), api.CodeAgentSignupPlan) {
		t.Fatalf("a plan with a monthly fee: %s", raw)
	}
	do(nil, http.MethodPut, "/v1/account/agent-page", open(free.ID), http.StatusOK)
	// The plan keeps having no fee while strangers sign up to it.
	paid := api.PlatformTenantPlanRequest{Name: "starter", Currency: "USD", BaseFeeMillicentsPerMonth: 1_000_000}
	if raw := do(nil, http.MethodPut, "/v1/account/platform-tenant-plans/"+free.ID, paid, http.StatusConflict); !strings.Contains(string(raw), api.CodeAgentSignupPlan) {
		t.Fatalf("a fee on the sign-up plan: %s", raw)
	}
	if raw := string(do(nobody, http.MethodGet, agentPageURL+"/public?seller=acme", nil, http.StatusOK)); !strings.Contains(raw, `"title":"Triage"`) ||
		strings.Contains(raw, "secret_field") || strings.Contains(raw, account) || strings.Contains(raw, free.ID) {
		t.Fatalf("public page = %s", raw)
	}

	// The mailbox gets the link; here the store hands it over.
	link := func(secret string) string {
		t.Helper()
		if _, err := agentStore.CreateSignupLink(ctx, account, agents.SignupLink{Secret: secret, Email: "ada@example.com", Subject: "ada@example.com", Mailbox: "ada@example.com", TTL: time.Minute}); err != nil {
			t.Fatal(err)
		}
		return secret
	}
	signIn := func(secret string) (map[string]string, api.AgentPageSession) {
		t.Helper()
		rec := e.Do(t, http.MethodPost, agentPageURL+"/session", api.OpenAgentPageRequest{Signup: secret}, nobody)
		var session api.AgentPageSession
		if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil || rec.Code != http.StatusCreated || len(rec.Result().Cookies()) != 1 {
			t.Fatalf("sign in = %d %s, %v", rec.Code, rec.Body, err)
		}
		c := rec.Result().Cookies()[0]
		return map[string]string{"Authorization": "", "Cookie": c.Name + "=" + c.Value, "X-Gregale-CSRF": session.CSRFToken}, session
	}
	first := link(strings.Repeat("A", 43))
	if raw := string(do(nobody, http.MethodPost, agentPageURL+"/signup/link", api.AgentSignupLinkRequest{Link: first}, http.StatusOK)); !strings.Contains(raw, `"new_customer":true`) {
		t.Fatalf("link = %s", raw)
	}
	if n, _ := agentStore.Signups(ctx, account, "", 10); len(n) != 0 {
		t.Fatalf("looking at the link made customers %+v", n)
	}
	ada, session := signIn(first)
	if session.Standing != api.AgentStandingTrial || session.CustomerName != "ada@example.com" || !strings.HasSuffix(session.Public, "?seller=acme") {
		t.Fatalf("session = %+v", session)
	}
	do(nobody, http.MethodPost, agentPageURL+"/session", api.OpenAgentPageRequest{Signup: first}, http.StatusConflict)

	// The agents are there at once, not when the plan's price card starts.
	if raw := string(do(ada, http.MethodGet, agentPageURL+"/self/agents", nil, http.StatusOK)); !strings.Contains(raw, `"agent":"triage"`) || !strings.Contains(raw, `"trial_runs_left":1`) {
		t.Fatalf("agents = %s", raw)
	}
	run := api.CreateCustomerAgentRunRequest{Inputs: json.RawMessage(`{}`)}
	var started api.CustomerAgentRun
	if err := json.Unmarshal(do(ada, http.MethodPost, agentPageURL+"/self/agents/triage/runs", run, http.StatusAccepted), &started); err != nil {
		t.Fatal(err)
	}
	if raw := do(ada, http.MethodPost, agentPageURL+"/self/agents/triage/runs", run, http.StatusPaymentRequired); !strings.Contains(string(raw), api.CodeAgentPaymentRequired) {
		t.Fatalf("a paid run on trial: %s", raw)
	}

	var signups api.AgentSignupList
	if err := json.Unmarshal(do(nil, http.MethodGet, "/v1/account/agent-signups?standing=trial", nil, http.StatusOK), &signups); err != nil ||
		len(signups.Items) != 1 || signups.Items[0].Name != "ada@example.com" {
		t.Fatalf("sign-ups = %+v, %v", signups, err)
	}
	standing := "/v1/account/platform-tenants/" + signups.Items[0].TenantID + "/agent-standing"
	do(nil, http.MethodPut, standing, api.AgentStandingRequest{Standing: "card"}, http.StatusBadRequest)
	// Without a Stripe connection there is no card to save.
	if raw := string(do(ada, http.MethodGet, agentPageURL+"/self/payment", nil, http.StatusOK)); !strings.Contains(raw, `"standing":"trial","can_save_card":false`) {
		t.Fatalf("payment = %s", raw)
	}
	do(ada, http.MethodPost, agentPageURL+"/self/payment", nil, http.StatusConflict)
	do(nil, http.MethodPut, standing, api.AgentStandingRequest{Standing: "approved"}, http.StatusNoContent)
	do(ada, http.MethodPost, agentPageURL+"/self/agents/triage/runs", run, http.StatusAccepted)

	// The customer rates its finished run, and the seller reads it (ADR-20261228160000).
	rating := agentPageURL + "/self/agent-runs/" + started.ID + "/rating"
	good := true
	do(ada, http.MethodPut, rating, api.CustomerAgentRatingRequest{Positive: &good}, http.StatusNotFound)
	(*e.S()).EnablePlatformFlagForAll(platformflags.AgentRunScores)
	do(ada, http.MethodPut, rating, api.CustomerAgentRatingRequest{Positive: &good}, http.StatusConflict)
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state = 'succeeded', started_at = now(), finished_at = now() WHERE id = $1`, started.ID); err != nil {
		t.Fatal(err)
	}
	do(ada, http.MethodPut, rating, api.CustomerAgentRatingRequest{Positive: &good, Comment: "nice"}, http.StatusOK)
	if raw := string(do(ada, http.MethodGet, agentPageURL+"/self/agent-runs/"+started.ID, nil, http.StatusOK)); !strings.Contains(raw, `"can_rate":true,"rating":{"positive":true,"comment":"nice"`) {
		t.Fatalf("rated run = %s", raw)
	}
	if raw := string(do(nil, http.MethodGet, "/v1/agent-offers/triage/ratings", nil, http.StatusOK)); !strings.Contains(raw, started.ID) || !strings.Contains(raw, `"public":false`) {
		t.Fatalf("ratings = %s", raw)
	}

	// It disputes what the run cost, and accepting that waives the charge (ADR-20261230092924).
	dispute := agentPageURL + "/self/agent-runs/" + started.ID + "/dispute"
	do(ada, http.MethodPost, dispute, api.OpenAgentChargeDisputeRequest{Reason: "wrong file"}, http.StatusNotFound)
	if _, err := pool.Exec(ctx, `INSERT INTO agent_run_charges (run_id, account_id, tenant_id, agent_id, offer_revision, pricing_model, amount_millicents, reason, finished_at)
		SELECT id, account_id, tenant_id, agent_id, offer_revision, 'per_run', 500, 'succeeded', finished_at FROM agent_runs WHERE id = $1`, started.ID); err != nil {
		t.Fatal(err)
	}
	do(ada, http.MethodPost, dispute, api.OpenAgentChargeDisputeRequest{}, http.StatusBadRequest)
	if raw := string(do(ada, http.MethodPost, dispute, api.OpenAgentChargeDisputeRequest{Reason: "wrong file"}, http.StatusOK)); !strings.Contains(raw, `"dispute":{"state":"open","reason":"wrong file"`) || strings.Contains(raw, "can_dispute") {
		t.Fatalf("disputed run = %s", raw)
	}
	do(ada, http.MethodPost, dispute, api.OpenAgentChargeDisputeRequest{Reason: "again"}, http.StatusConflict)
	if raw := string(do(nil, http.MethodGet, "/v1/account/agent-charge-disputes", nil, http.StatusOK)); !strings.Contains(raw, started.ID) || !strings.Contains(raw, "wrong file") {
		t.Fatalf("disputes = %s", raw)
	}
	decide := "/v1/account/platform-tenants/" + signups.Items[0].TenantID + "/agent-charges/" + started.ID + "/dispute"
	yes, no := true, false
	do(nil, http.MethodPost, decide, api.DecideAgentChargeDisputeRequest{Accept: &no}, http.StatusBadRequest)
	if raw := string(do(nil, http.MethodPost, decide, api.DecideAgentChargeDisputeRequest{Accept: &yes, Reply: "sorry"}, http.StatusOK)); !strings.Contains(raw, `"waiver":{"reason":"sorry"`) || !strings.Contains(raw, `"state":"accepted"`) {
		t.Fatalf("accepted = %s", raw)
	}
	if raw := string(do(ada, http.MethodGet, agentPageURL+"/self/agent-runs/"+started.ID, nil, http.StatusOK)); !strings.Contains(raw, `"waived":true`) || !strings.Contains(raw, `"reply":"sorry"`) {
		t.Fatalf("the customer reads %s", raw)
	}

	// The next link leads to the same customer, also after sign-ups stop.
	do(nil, http.MethodPut, "/v1/account/agent-page", api.AgentSellerPageRequest{SellerName: "Acme"}, http.StatusOK)
	if _, again := signIn(link(strings.Repeat("B", 42) + "A")); again.CustomerName != session.CustomerName || again.Standing != api.AgentStandingApproved {
		t.Fatalf("the second link = %+v", again)
	}
	if tenants, err := store.ListPlatformTenants(ctx, account, 10, 0); err != nil || len(tenants) != 1 {
		t.Fatalf("tenants = %+v, %v", tenants, err)
	}
	if raw := string(do(nobody, http.MethodGet, agentPageURL+"/public?seller=acme", nil, http.StatusOK)); !strings.Contains(raw, `"signups_open":false,"agents":[]`) {
		t.Fatalf("a closed page = %s", raw)
	}
}
