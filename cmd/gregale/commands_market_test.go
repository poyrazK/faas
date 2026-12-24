package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestMarketEnableAndCall(t *testing.T) {
	const token = "fp_live_x"
	var enabled []api.MarketSubscription
	var called string
	var srv *httptest.Server
	mux := http.NewServeMux()
	answer := func(pattern string, serve func(r *http.Request) any) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Errorf("%s without the key", pattern)
			}
			_ = json.NewEncoder(w).Encode(serve(r))
		})
	}
	answer("GET /v1/orgs", func(*http.Request) any {
		return api.OrgListResponse{Orgs: []api.OrgResponse{{Slug: "team"}, {Slug: "me", Personal: true}}}
	})
	answer("GET /v1/market/services/acme/doc-summary", func(*http.Request) any {
		return api.MarketService{Address: "acme/doc-summary", Kind: "route", URL: srv.URL + "/acme/doc-summary", MostPerCall: 2000,
			Price:   api.MarketPrice{Model: "call", Millicents: 2000},
			Content: api.MarketServiceContent{Method: "POST", DataStatement: "We store nothing."}}
	})
	answer("GET /v1/orgs/me/market-subscriptions", func(*http.Request) any { return api.MarketSubscriptionList{Items: enabled} })
	answer("POST /v1/orgs/me/market-subscriptions", func(r *http.Request) any {
		var req api.CreateMarketSubscriptionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		enabled = append(enabled, api.MarketSubscription{ID: "s-1", Service: req.Service, MonthlyLimitMillicents: *req.MonthlyLimitMillicents})
		return enabled[0]
	})
	answer("PATCH /v1/orgs/me/market-subscriptions/s-1", func(r *http.Request) any {
		var req api.UpdateMarketSubscriptionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		enabled[0].MonthlyLimitMillicents = *req.MonthlyLimitMillicents
		return enabled[0]
	})
	answer("POST /acme/doc-summary", func(r *http.Request) any {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Idempotency-Key") == "" {
			t.Error("a paid call without an idempotency key")
		}
		called = string(body)
		return map[string]string{"summary": "short"}
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", token)
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")

	if code, out, _ := runCLI(t, "market", "enable", "acme/doc-summary", "--limit", "5"); code == 0 || len(enabled) != 0 || !strings.Contains(out, "We store nothing.") {
		t.Fatalf("enabled without --yes: %d %s", code, out)
	}
	if code, _, errOut := runCLI(t, "market", "enable", "acme/doc-summary", "--limit", "5", "--yes"); code != 0 || len(enabled) != 1 || enabled[0].MonthlyLimitMillicents != 500_000 {
		t.Fatalf("enable: %d %s %+v", code, errOut, enabled)
	}
	if code, _, errOut := runCLI(t, "market", "enable", "acme/doc-summary", "--limit", "7.5"); code != 0 || len(enabled) != 1 || enabled[0].MonthlyLimitMillicents != 750_000 {
		t.Fatalf("change the limit: %d %s %+v", code, errOut, enabled)
	}
	if code, out, errOut := runCLI(t, "market", "call", "acme/doc-summary", "--data", `{"text":"long"}`); code != 0 || called != `{"text":"long"}` || !strings.Contains(out, "short") {
		t.Fatalf("call: %d %s %s", code, out, errOut)
	}
	if code, _, _ := runCLI(t, "market", "call", "acme/doc-summary", "--data", "long"); code == 0 {
		t.Fatal("sent a body that is not JSON")
	}
}
