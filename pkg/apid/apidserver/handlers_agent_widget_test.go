package apidserver_test

// adr: 20261231165000: a seller's site shows its agents to a customer the
// seller vouches for, and a visitor who has not signed in reaches one
// conversation and nothing else.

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

func TestAgentWidgetOnASellersSite(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	e.ConfigureAgentsForTest(t)
	(*e.S()).EnablePlatformFlagForAll(platformflags.AgentConversationTurns)
	ctx := t.Context()
	pool, account := (*e.Pool()), (*e.Acct()).ID
	store, agentStore := state.NewPgStore(pool), agents.New(pool)
	if _, _, err := agentStore.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "the seller's prompt", TimeoutSec: 60}, 5); err != nil {
		t.Fatal(err)
	}
	const site, widget = "https://shop.example", agentPageURL + "/widget"
	call := func(who map[string]string, method, path string, body any, want int, out any) string {
		t.Helper()
		rec := e.Do(t, method, path, body, who)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, want)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Body.String()
	}
	nobody := map[string]string{"Authorization": ""}
	as := func(s api.AgentPageSession) map[string]string {
		return map[string]string{"Authorization": "", "X-Gregale-Widget": s.Token}
	}
	price := int64(50_000)
	call(nil, http.MethodPut, "/v1/agent-offers/triage", api.AgentOfferRequest{Title: "Triage", CustomerStart: true, Chat: true, InputSchema: json.RawMessage(`{"type":"object"}`),
		Pricing: api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}}, http.StatusOK, nil)
	plan, err := store.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account, Name: "starter", Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	call(nil, http.MethodPut, "/v1/account/platform-tenant-plans/"+plan.ID+"/agents/triage", api.PlanAgentRequest{}, http.StatusOK, nil)

	call(nil, http.MethodGet, "/v1/account/agent-widget", nil, http.StatusNotFound, nil)
	settings := api.AgentWidgetRequest{Sites: []string{site}, VisitorMessages: 1}
	if raw := call(nil, http.MethodPut, "/v1/account/agent-widget", settings, http.StatusConflict, nil); !strings.Contains(raw, api.CodeAgentWidgetVisitors) {
		t.Fatalf("visitors without a public page: %s", raw)
	}
	call(nil, http.MethodPut, "/v1/account/agent-page", api.AgentSellerPageRequest{SellerName: "Acme", Public: &api.AgentPublicPageSettings{Slug: "acme", SignupPlanID: plan.ID}}, http.StatusOK, nil)
	var saved api.AgentWidget
	call(nil, http.MethodPut, "/v1/account/agent-widget", settings, http.StatusOK, &saved)

	frame := e.Do(t, http.MethodGet, widget+"?key="+saved.Key, nil, nobody)
	if policy := frame.Header().Get("Content-Security-Policy"); frame.Code != http.StatusOK || !strings.Contains(policy, "frame-ancestors "+site) || strings.Contains(policy, "frame-ancestors 'none'") {
		t.Fatalf("frame = %d, policy %q", frame.Code, policy)
	}
	if policy := e.Do(t, http.MethodGet, agentPageURL, nil, nobody).Header().Get("Content-Security-Policy"); !strings.Contains(policy, "frame-ancestors 'none'") {
		t.Fatalf("the full page can be framed: %q", policy)
	}
	var view api.AgentWidgetView
	if raw := call(nobody, http.MethodGet, widget+"/public?key="+saved.Key, nil, http.StatusOK, &view); !view.EmailSignIn || view.VisitorMessages != 1 ||
		len(view.VisitorAgents) != 1 || strings.Contains(raw, account) {
		t.Fatalf("widget = %s", raw)
	}

	// The seller's backend vouches for a customer.
	customer, _, err := store.CreatePlatformTenant(ctx, account, "ada", "Ada", 10)
	if err != nil {
		t.Fatal(err)
	}
	var link api.AgentPageLink
	call(nil, http.MethodPost, "/v1/account/platform-tenants/"+customer.ID+"/agents-link", api.AgentPageLinkRequest{SellerName: "Acme"}, http.StatusCreated, &link)
	_, secret, _ := strings.Cut(link.URL, "#link=")
	call(nobody, http.MethodPost, widget+"/session", api.OpenAgentWidgetRequest{Key: saved.Key, Site: "https://evil.example", Link: secret}, http.StatusForbidden, nil)
	var ada api.AgentPageSession
	call(nobody, http.MethodPost, widget+"/session", api.OpenAgentWidgetRequest{Key: saved.Key, Site: site, Link: secret}, http.StatusCreated, &ada)
	if ada.Token == "" || ada.Visitor || ada.CustomerName != "Ada" {
		t.Fatalf("customer session = %+v", ada)
	}
	call(as(ada), http.MethodGet, widget+"/self/agent-runs", nil, http.StatusOK, nil)
	call(as(ada), http.MethodGet, widget+"/self/agent-webhook", nil, http.StatusNotFound, nil)
	call(as(ada), http.MethodPost, widget+"/page-link", nil, http.StatusCreated, nil)
	// Its secret is no session of the full page.
	call(map[string]string{"Authorization": "", "Cookie": "__Host-gregale_agents=" + ada.Token}, http.MethodGet, agentPageURL+"/self/agent-runs", nil, http.StatusUnauthorized, nil)

	// Anyone else signs in with an emailed link, here handed over by the store.
	mailed := strings.Repeat("A", 43)
	if _, err := agentStore.CreateSignupLink(ctx, account, agents.SignupLink{Secret: mailed, Email: "bo@example.com", Subject: "bo@example.com", Mailbox: "bo@example.com", TTL: time.Minute}); err != nil {
		t.Fatal(err)
	}
	var bo api.AgentPageSession
	call(nobody, http.MethodPost, widget+"/session", api.OpenAgentWidgetRequest{Key: saved.Key, Site: site, Signup: mailed}, http.StatusCreated, &bo)
	if bo.Token == "" || bo.CustomerName != "bo@example.com" {
		t.Fatalf("emailed session = %+v", bo)
	}
	call(as(bo), http.MethodGet, widget+"/self/agents", nil, http.StatusOK, nil)

	// Two visitors share a tenant, and each reaches its own conversation only.
	visit := func(message string) (map[string]string, string) {
		t.Helper()
		var session api.AgentPageSession
		call(nobody, http.MethodPost, widget+"/session", api.OpenAgentWidgetRequest{Key: saved.Key, Site: site, Visitor: true}, http.StatusCreated, &session)
		if !session.Visitor {
			t.Fatalf("visitor session = %+v", session)
		}
		var c struct {
			ID string `json:"id"`
		}
		call(as(session), http.MethodPost, widget+"/self/agents/triage/conversations", map[string]any{"message": message}, http.StatusCreated, &c)
		return as(session), "/self/agent-conversations/" + c.ID
	}
	first, one := visit("mine")
	second, two := visit("theirs")
	if raw := call(first, http.MethodGet, widget+one+"/messages", nil, http.StatusOK, nil); !strings.Contains(raw, "mine") {
		t.Fatalf("messages = %s", raw)
	}
	for _, path := range []string{two, two + "/messages"} {
		call(first, http.MethodGet, widget+path, nil, http.StatusNotFound, nil)
	}
	call(first, http.MethodPost, widget+two+"/messages", map[string]any{"message": "x"}, http.StatusNotFound, nil)
	call(second, http.MethodPost, widget+one+"/stop", nil, http.StatusNotFound, nil)
	call(first, http.MethodGet, widget+"/self/agent-conversations", nil, http.StatusNotFound, nil)
	call(first, http.MethodPost, widget+"/self/agents/triage/runs", api.CreateCustomerAgentRunRequest{Inputs: json.RawMessage(`{}`)}, http.StatusNotFound, nil)
	call(first, http.MethodPost, widget+"/page-link", nil, http.StatusForbidden, nil)
	if raw := call(first, http.MethodPost, widget+one+"/messages", map[string]any{"message": "again"}, http.StatusForbidden, nil); !strings.Contains(raw, api.CodeAgentVisitorSignIn) {
		t.Fatalf("a second message: %s", raw)
	}

	// Closing the widget ends every session it opened.
	call(nil, http.MethodDelete, "/v1/account/agent-widget", nil, http.StatusNoContent, nil)
	call(as(ada), http.MethodGet, widget+"/self/agent-runs", nil, http.StatusUnauthorized, nil)
	call(first, http.MethodGet, widget+one, nil, http.StatusUnauthorized, nil)
}
