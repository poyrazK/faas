package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/billing/stripeinvoice"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// mcp: key scopes follow the subject the edge releases MCP policies for
// (account and plan), on the consumer key route, in the sign-up settings,
// and again when a sign-up issues its key. Checked by account alone, a
// release by plan showed the MCP commands while every mcp: scope was refused.
func TestConsumerKeyMCPScopeFollowsPlanRelease(t *testing.T) {
	allow := true
	for _, tc := range []struct {
		name     string
		rules    []platformflags.Rule
		released bool
	}{
		{name: "released for the plan", rules: []platformflags.Rule{{ID: "paid", Plans: []string{string(api.PlanHobby)}, Value: &allow}}, released: true},
		{name: "released for another plan", rules: []platformflags.Rule{{ID: "scale", Plans: []string{string(api.PlanScale)}, Value: &allow}}},
		{name: "not released"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withBillingKeys(t)
			e := apidserver.Setup(t, api.PlanHobby)
			srv := httptest.NewServer(&consumerSignupStripe{})
			defer srv.Close()
			client := &stripeinvoice.Client{BaseURL: srv.URL, HTTP: srv.Client()}
			(*e.S()).StatementInvoices().Stripe = client
			(*e.S()).ConsumerSignup().Stripe = client
			apidserver.MustSeedApp(t, e, "mcp-app")
			(*e.S()).SeedPlatformFlag(platformflags.MCPGatewayAuth, platformflags.Definition{Enabled: true, Rules: tc.rules})
			want := func(ok int) int {
				if tc.released {
					return ok
				}
				return http.StatusUnprocessableEntity
			}

			created := e.Do(t, http.MethodPost, "/v1/apps/mcp-app/consumers", api.CreateAPIConsumerRequest{ExternalRef: "c-1", Name: "C1"}, nil)
			if created.Code != http.StatusCreated {
				t.Fatalf("create consumer: code=%d body=%s", created.Code, created.Body.String())
			}
			var consumer api.APIConsumerResponse
			if err := json.Unmarshal(created.Body.Bytes(), &consumer); err != nil {
				t.Fatal(err)
			}
			got := e.Do(t, http.MethodPost, "/v1/apps/mcp-app/consumers/"+consumer.ID+"/keys", api.CreateConsumerKeyRequest{
				Name: "mcp", Scopes: []string{"mcp:search"},
			}, nil)
			if got.Code != want(http.StatusCreated) {
				t.Fatalf("create mcp key: code=%d, want %d; body=%s", got.Code, want(http.StatusCreated), got.Body.String())
			}

			var plan api.APIConsumerPlanResponse
			if res := e.Do(t, http.MethodPost, "/v1/apps/mcp-app/consumer-plans", api.CreateAPIConsumerPlanRequest{Name: "free", MaxUnitsPerMonth: 100}, nil); res.Code != http.StatusCreated ||
				json.Unmarshal(res.Body.Bytes(), &plan) != nil {
				t.Fatalf("plan: %d %s", res.Code, res.Body)
			}
			if res := e.Do(t, http.MethodPost, "/v1/apps/mcp-app/rate-cards", api.CreateAPIConsumerRateCardRequest{Currency: "USD", PlanID: plan.ID}, nil); res.Code != http.StatusCreated {
				t.Fatalf("rate card: %d %s", res.Code, res.Body)
			}
			if res := e.Do(t, http.MethodPut, "/v1/account/billing-connections/stripe", api.PutBillingConnectionRequest{SecretKey: "rk_test_51abcdWXYZ"}, nil); res.Code != http.StatusOK {
				t.Fatalf("stripe connection: %d %s", res.Code, res.Body)
			}
			if res := e.Do(t, http.MethodPut, "/v1/apps/mcp-app/consumer-signup", api.PutConsumerSignupRequest{DisplayName: "MCP",
				PlanIDs: []string{plan.ID}, KeyScopes: []string{"read", "mcp:search"}}, nil); res.Code != want(http.StatusOK) {
				t.Fatalf("sign-up settings with mcp:search: code=%d, want %d; body=%s", res.Code, want(http.StatusOK), res.Body)
			}

			// Issuance checks again: settings saved under a release keep
			// mcp: scopes only while it still covers the account.
			wantScopes := []string{"read"}
			if tc.released {
				wantScopes = []string{"read", "mcp:search"}
			}
			if got := (*e.S()).ReleasedConsumerKeyScopes(*e.Acct(), []string{"read", "mcp:search"}); !slices.Equal(got, wantScopes) {
				t.Fatalf("issued scopes = %v, want %v", got, wantScopes)
			}
		})
	}
}
