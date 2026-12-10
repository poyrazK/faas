package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/billing/stripeinvoice"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209184217 — turning the listing's status block on needs the
// mcp_server_status release; once on, the public listing shows the record
// from real calls without call counts, and hides it while the release is off.
func TestMCPListingStatusBlock(t *testing.T) {
	withBillingKeys(t)
	e := apidserver.Setup(t, api.PlanHobby)
	srv, store, acct := *e.S(), *e.Store(), *e.Acct()
	stripe := httptest.NewServer(&consumerSignupStripe{})
	defer stripe.Close()
	client := &stripeinvoice.Client{BaseURL: stripe.URL, HTTP: stripe.Client()}
	srv.StatementInvoices().Stripe = client
	srv.ConsumerSignup().Stripe = client
	apidserver.MustSeedApp(t, e, "search")
	do := func(method, path string, body any, headers map[string]string, want int, out any) {
		t.Helper()
		res := e.Do(t, method, path, body, headers)
		if res.Code != want {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		if out != nil {
			if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
				t.Fatalf("decode: %v", err)
			}
		}
	}
	var plan api.APIConsumerPlanResponse
	do(http.MethodPost, "/v1/apps/search/consumer-plans", api.CreateAPIConsumerPlanRequest{Name: "pro", MaxUnitsPerMonth: 1000}, nil, http.StatusCreated, &plan)
	do(http.MethodPut, "/v1/account/billing-connections/stripe", api.PutBillingConnectionRequest{SecretKey: "rk_test_51abcdWXYZ"}, nil, http.StatusOK, nil)
	do(http.MethodPut, "/v1/apps/search/consumer-signup", api.PutConsumerSignupRequest{DisplayName: "Search", PlanIDs: []string{plan.ID}}, nil, http.StatusOK, nil)
	var app api.AppResponse
	do(http.MethodGet, "/v1/apps/search", nil, nil, http.StatusOK, &app)
	u, err := url.Parse(app.URL)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.AppBySlug(t.Context(), "search")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddAPIStatusHours(t.Context(), []state.APIStatusHour{{AppID: stored.ID, AccountID: acct.ID,
		HourStart: time.Now().UTC().Truncate(time.Hour), Calls: 1000, PlatformErrors: 10, LatencyHist: make([]int64, api.RequestAnalyticsLatencyBuckets)}}); err != nil {
		t.Fatal(err)
	}
	req := api.PutMCPListingRequest{Title: "Search", Endpoint: "https://" + u.Host + "/mcp",
		Tools: []api.MCPListingTool{{Name: "search"}}, ShowStatus: true}
	public := map[string]string{"Authorization": ""}

	do(http.MethodPut, "/v1/apps/search/mcp-listing", req, nil, http.StatusForbidden, nil)
	srv.EnablePlatformFlagForAll(platformflags.MCPServerStatus)
	var owner api.MCPListingResponse
	do(http.MethodPut, "/v1/apps/search/mcp-listing", req, nil, http.StatusOK, &owner)
	if !owner.ShowStatus {
		t.Fatalf("owner listing = %+v", owner)
	}

	var listing api.PublicMCPListingResponse
	do(http.MethodGet, "/v1/consumer-signup/search/listing", nil, public, http.StatusOK, &listing)
	s := listing.Status
	if s == nil || len(s.Days) != api.MCPListingStatusStripDays || !s.Window.EnoughCalls || s.Window.AvailabilityPercent != 99 || s.Incident != nil {
		t.Fatalf("status = %+v", s)
	}
	var shape struct {
		Status json.RawMessage `json:"status"`
	}
	do(http.MethodGet, "/v1/consumer-signup/search/listing", nil, public, http.StatusOK, &shape)
	if strings.Contains(string(shape.Status), `"calls"`) || strings.Contains(string(shape.Status), `"counted"`) {
		t.Fatalf("public status leaks call counts: %s", shape.Status)
	}

	srv.SeedPlatformFlag(platformflags.MCPServerStatus, platformflags.Definition{Enabled: false})
	listing = api.PublicMCPListingResponse{}
	do(http.MethodGet, "/v1/consumer-signup/search/listing", nil, public, http.StatusOK, &listing)
	if listing.Status != nil {
		t.Fatalf("status shown while the release is off: %+v", listing.Status)
	}
	// A listing already showing status keeps it through a republish.
	do(http.MethodPut, "/v1/apps/search/mcp-listing", req, nil, http.StatusOK, nil)
}
