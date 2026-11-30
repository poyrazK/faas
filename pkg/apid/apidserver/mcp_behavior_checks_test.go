package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/billing/stripeinvoice"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

// adr: 20261129075023 — a listing stores behavior checks for read-only
// tools, keeps them on a republish that sends none, drops them on request,
// and the owner records behavior overrides.
func TestMCPListingBehaviorChecks(t *testing.T) {
	withBillingKeys(t)
	e := apidserver.Setup(t, api.PlanHobby)
	stripe := httptest.NewServer(&consumerSignupStripe{})
	defer stripe.Close()
	client := &stripeinvoice.Client{BaseURL: stripe.URL, HTTP: stripe.Client()}
	(*e.S()).StatementInvoices().Stripe = client
	(*e.S()).ConsumerSignup().Stripe = client
	apidserver.MustSeedApp(t, e, "search")
	decode := func(t *testing.T, res *httptest.ResponseRecorder, want int, out any) {
		t.Helper()
		if res.Code != want {
			t.Fatalf("status %d, want %d: %s", res.Code, want, res.Body)
		}
		if out != nil {
			if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
				t.Fatalf("decode: %v: %s", err, res.Body)
			}
		}
	}
	var plan api.APIConsumerPlanResponse
	decode(t, e.Do(t, http.MethodPost, "/v1/apps/search/consumer-plans", api.CreateAPIConsumerPlanRequest{Name: "pro", MaxUnitsPerMonth: 1000}, nil),
		http.StatusCreated, &plan)
	decode(t, e.Do(t, http.MethodPost, "/v1/apps/search/rate-cards", api.CreateAPIConsumerRateCardRequest{Currency: "USD",
		PriceMillicentsPerUnit: 50, PlanID: plan.ID}, nil), http.StatusCreated, nil)
	decode(t, e.Do(t, http.MethodPut, "/v1/account/billing-connections/stripe", api.PutBillingConnectionRequest{SecretKey: "rk_test_51abcdWXYZ"}, nil),
		http.StatusOK, nil)
	decode(t, e.Do(t, http.MethodPut, "/v1/apps/search/consumer-signup", api.PutConsumerSignupRequest{DisplayName: "Search",
		PlanIDs: []string{plan.ID}}, nil), http.StatusOK, nil)
	var app api.AppResponse
	decode(t, e.Do(t, http.MethodGet, "/v1/apps/search", nil, nil), http.StatusOK, &app)
	u, err := url.Parse(app.URL)
	if err != nil || u.Host == "" {
		t.Fatalf("app url %q: %v", app.URL, err)
	}
	contract, err := mcphosting.NewCatalogContract(mcphosting.ProtocolVersion, mcphosting.Catalog{Tools: []mcphosting.Tool{
		{Name: "search", Description: "Search the web.", InputSchema: map[string]any{"type": "object"}, Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
		{Name: "refund", Description: "Refund an order.", InputSchema: map[string]any{"type": "object"}}}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := mcphosting.MarshalContract(contract)
	if err != nil {
		t.Fatal(err)
	}
	req := api.PutMCPListingRequest{Title: "Search", Endpoint: "https://" + u.Host + "/mcp",
		Tools: []api.MCPListingTool{{Name: "search"}, {Name: "refund"}}, Contract: raw,
		BehaviorChecks: json.RawMessage(`{"version":1,"cases":[{"name":"refunds","kind":"tool","target":"refund","expected_result":{}}]}`)}
	var refused api.Problem
	decode(t, e.Do(t, http.MethodPut, "/v1/apps/search/mcp-listing", req, nil), http.StatusUnprocessableEntity, &refused)

	req.BehaviorChecks = json.RawMessage(`{"version":1,"cases":[{"name":"finds","kind":"tool","target":"search","arguments":{"q":"x"},"expected_result":{"structuredContent":{"count":3}}}]}`)
	var listing api.MCPListingResponse
	decode(t, e.Do(t, http.MethodPut, "/v1/apps/search/mcp-listing", req, nil), http.StatusOK, &listing)
	if len(listing.BehaviorChecksSHA256) != 64 || len(listing.BehaviorChecks) == 0 {
		t.Fatalf("listing checks = %s %q", listing.BehaviorChecks, listing.BehaviorChecksSHA256)
	}
	var got api.MCPContractResponse
	decode(t, e.Do(t, http.MethodGet, "/v1/apps/search/mcp-contract", nil, nil), http.StatusOK, &got)
	if got.BehaviorChecks != 1 || got.BehaviorChecksSHA256 != listing.BehaviorChecksSHA256 {
		t.Fatalf("contract view = %d %q", got.BehaviorChecks, got.BehaviorChecksSHA256)
	}

	req.BehaviorChecks = nil
	var kept api.MCPListingResponse
	decode(t, e.Do(t, http.MethodPut, "/v1/apps/search/mcp-listing", req, nil), http.StatusOK, &kept)
	if kept.BehaviorChecksSHA256 != listing.BehaviorChecksSHA256 {
		t.Fatalf("republish dropped the checks: %q", kept.BehaviorChecksSHA256)
	}

	var override api.MCPContractOverride
	decode(t, e.Do(t, http.MethodPost, "/v1/apps/search/mcp-contract/overrides", api.CreateMCPContractOverrideRequest{Reason: "ranking changed",
		Kind: api.MCPContractOverrideKindBehavior}, nil), http.StatusCreated, &override)
	if override.Kind != api.MCPContractOverrideKindBehavior {
		t.Fatalf("override = %+v", override)
	}

	req.DropBehaviorChecks = true
	var dropped api.MCPListingResponse
	decode(t, e.Do(t, http.MethodPut, "/v1/apps/search/mcp-listing", req, nil), http.StatusOK, &dropped)
	if dropped.BehaviorChecksSHA256 != "" || len(dropped.BehaviorChecks) != 0 {
		t.Fatalf("drop kept the checks: %q", dropped.BehaviorChecksSHA256)
	}
}
