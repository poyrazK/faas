package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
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

// A status read that fails says nothing about the call: it runs on, and may be
// charged.
func TestMarketCallWaitSurvivesAFailedStatusRead(t *testing.T) {
	restore := main.SetMarketPoll(time.Millisecond)
	t.Cleanup(restore)
	for name, tc := range map[string]struct {
		statuses []int
		ok       bool
	}{
		"passing": {[]int{http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusOK}, true},
		"lasting": {[]int{http.StatusNotFound}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var srv *httptest.Server
			reads := 0
			mux := http.NewServeMux()
			mux.HandleFunc("GET /v1/market/services/acme/doc-summary", func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(api.MarketService{Address: "acme/doc-summary", Kind: "route", URL: srv.URL + "/acme/doc-summary",
					Content: api.MarketServiceContent{Method: "POST"}})
			})
			mux.HandleFunc("POST /acme/doc-summary", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(api.MarketCallAccepted{ID: "c-1", StatusURL: srv.URL + "/calls/c-1"})
			})
			mux.HandleFunc("GET /calls/c-1", func(w http.ResponseWriter, _ *http.Request) {
				status := tc.statuses[min(reads, len(tc.statuses)-1)]
				reads++
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(api.MarketCall{ID: "c-1", State: "succeeded"})
			})
			srv = httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			clearCapabilityReleaseAll(t)
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_x")
			t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
			code, out, errOut := runCLI(t, "market", "call", "acme/doc-summary", "--data", "{}", "--wait")
			if (code == 0) != tc.ok || reads != len(tc.statuses) || strings.Contains(out+errOut, "not charged") {
				t.Fatalf("exit %d after %d reads: %s %s", code, reads, out, errOut)
			}
			if !tc.ok && !strings.Contains(errOut, srv.URL+"/calls/c-1") {
				t.Fatalf("the error does not say where to read the call: %s", errOut)
			}
		})
	}
}

func TestMarketProfit(t *testing.T) {
	loss, each := int64(-250), int64(1950)
	services := []api.MarketServiceProfit{
		{Name: "doc-summary", Calls: 3, Failed: 1, Sold: 1, SalesMillicents: 2000, FeesMillicents: 300, EarnedMillicents: 1700, Unmetered: 2,
			Price: api.MarketPrice{Model: "call", Millicents: 2000}, CostEachMillicents: &each, ProfitMillicents: &loss,
			Costs: &api.MarketServiceCosts{TotalMillicents: 1950, GregaleMillicents: 400, AIMillicents: 1550, AIBasis: api.MarketAIShared, FailedMillicents: 350}},
		{Name: "gone", Price: api.MarketPrice{Model: "unit", Unit: "page", Millicents: 100}},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/market/profit", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("month") != "2026-12" {
			t.Errorf("month %q", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(api.MarketProfit{Month: "2026-12", Services: services})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	code, out, errOut := runCLI(t, "market", "profit", "--month", "2026-12")
	for _, want := range []string{"-$0.00250", "$0.01950", "$0.02000/call", "$0.00100/page", "market-service=SERVICE", "2 successful calls reported no units", "A dash means"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("%d, no %q in:\n%s%s", code, want, out, errOut)
		}
	}
}
