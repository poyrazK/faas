package responsecheck

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestInspectCacheGatewaysKeepsPartialResults(t *testing.T) {
	input := api.CacheInspectControlRequest{
		AppID: "app", RuleID: "rule",
		CacheInspectRequest: api.CacheInspectRequest{Host: "prices.example.test", Path: "/api/%70ricing?currency=USD&currency=CAD"},
	}
	gateway := func(result api.CacheInspectResult) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var request api.CacheInspectControlRequest
			if r.Method != http.MethodPost || r.URL.Path != "/v1/internal/apps/shop/cache-inspect" ||
				json.NewDecoder(r.Body).Decode(&request) != nil || request != input {
				t.Errorf("unexpected inspection: %s %s %+v", r.Method, r.URL, request)
			}
			_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
				AppID: input.AppID, RuleID: input.RuleID, Result: result,
			})
		}))
	}
	var age int64 = 25
	var freshness int64 = 30
	fresh := gateway(api.CacheInspectResult{State: "fresh", Tier: "shared", AgeSeconds: &age, FreshForSeconds: &freshness, ContentVersion: "pricing-42"})
	defer fresh.Close()
	malformed := gateway(api.CacheInspectResult{
		State: "fresh", Tier: "local", AgeSeconds: &age, FreshForSeconds: &freshness, ContentVersion: "v1,v2",
	})
	defer malformed.Close()
	blocked := gateway(api.CacheInspectResult{State: "unavailable", Reason: "request_policy"})
	defer blocked.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request api.CacheInspectControlRequest
		_ = json.NewDecoder(r.Body).Decode(&request)
		<-r.Context().Done()
	}))
	defer slow.Close()

	results := InspectCacheGateways(t.Context(), []string{fresh.URL, slow.URL, blocked.URL, "", malformed.URL}, "shop", input)
	if len(results) != 5 || !results[0].Responded || results[0].Result.State != "fresh" || results[0].Result.ContentVersion != "pricing-42" ||
		results[1].Responded || results[1].Result.Reason != "gateway_unavailable" ||
		!results[2].Responded || results[2].Result.Reason != "request_policy" ||
		results[3].Responded || results[3].Result.State != "unavailable" ||
		!results[4].Responded || results[4].Result.State != "fresh" || results[4].Result.ContentVersion != "" {
		t.Fatalf("unexpected observations: %+v", results)
	}
	for _, observation := range results {
		if observation.CheckedAt.IsZero() {
			t.Fatalf("missing observation timestamp: %+v", observation)
		}
	}
}

func TestInspectCacheGatewaysAccountsForProbeTimeInFreshness(t *testing.T) {
	input := api.CacheInspectControlRequest{AppID: "app", RuleID: "rule"}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		age, remaining := int64(59), int64(1)
		result := api.CacheInspectResult{
			State: "fresh", Tier: "local", ContentVersion: "v1",
			AgeSeconds: &age, FreshForSeconds: &remaining,
		}
		// The response arrives after the observed freshness has elapsed.
		time.Sleep(1100 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: input.AppID, RuleID: input.RuleID, Result: result,
		})
	}))
	defer gateway.Close()

	observation := InspectCacheGateways(t.Context(), []string{gateway.URL}, "shop", input)[0]
	result := observation.Result
	if !observation.Responded || result.ContentVersion != "v1" ||
		result.FreshForSeconds == nil || *result.FreshForSeconds != 0 {
		t.Fatalf("unexpected observation after freshness elapsed: %+v", observation)
	}
}

func TestInspectCacheGatewayBatchChecksHealthyGatewayBeforeSlowGatewaysConsumeBudget(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var input api.CacheInspectControlRequest
		_ = json.NewDecoder(r.Body).Decode(&input)
		<-r.Context().Done()
	}))
	defer slow.Close()
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input api.CacheInspectControlRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: input.AppID, RuleID: input.RuleID,
			Result: api.CacheInspectResult{State: "missing", Tier: "local"},
		})
	}))
	defer healthy.Close()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	inputs := make([]api.CacheInspectControlRequest, api.CacheRefreshMaxRoutes)
	for i := range inputs {
		inputs[i] = api.CacheInspectControlRequest{AppID: "app", RuleID: "rule"}
	}
	results := InspectCacheGatewayBatch(ctx, []string{slow.URL, slow.URL, healthy.URL}, "shop", inputs)
	if !results[0][2].Responded {
		t.Fatalf("slow gateways prevented the healthy gateway from responding: %+v", results[0])
	}
	last := results[len(inputs)-1][2]
	if last.Responded || last.CheckedAt.IsZero() || last.Result.Reason != "gateway_unavailable" {
		t.Fatalf("missing status for the probe skipped at the deadline: %+v", last)
	}
}

func TestInspectCacheGatewayBatchKeepsRouteAndGatewayOrder(t *testing.T) {
	makeGateway := func(version string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var input api.CacheInspectControlRequest
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Errorf("decode inspection: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
				AppID: input.AppID, RuleID: input.RuleID,
				Result: api.CacheInspectResult{
					State: "fresh", Tier: "shared", ContentVersion: input.RuleID + "-" + version,
					AgeSeconds: new(int64), FreshForSeconds: new(int64),
				},
			})
		}))
	}
	first := makeGateway("first")
	defer first.Close()
	third := makeGateway("third")
	defer third.Close()

	inputs := []api.CacheInspectControlRequest{
		{AppID: "shop", RuleID: "pricing", CacheInspectRequest: api.CacheInspectRequest{Path: "/api/pricing"}},
		{AppID: "shop", RuleID: "catalog", CacheInspectRequest: api.CacheInspectRequest{Path: "/api/catalog"}},
	}
	results := InspectCacheGatewayBatch(t.Context(), []string{first.URL, "", third.URL}, "shop", inputs)
	if len(results) != len(inputs) {
		t.Fatalf("batch returned %d route observations", len(results))
	}
	for i, observations := range results {
		rule := inputs[i].RuleID
		if len(observations) != 3 || !observations[0].Responded || observations[0].Result.ContentVersion != rule+"-first" ||
			observations[1].Responded || observations[1].Result.State != "unavailable" ||
			!observations[2].Responded || observations[2].Result.ContentVersion != rule+"-third" {
			t.Fatalf("unexpected observations for %s: %+v", rule, observations)
		}
	}
}

func TestInspectCacheGatewayBatchAccommodatesLargerServingRoster(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input api.CacheInspectControlRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		time.Sleep(400 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: input.AppID, RuleID: input.RuleID,
			Result: api.CacheInspectResult{State: "missing", Tier: "local"},
		})
	}))
	defer gateway.Close()

	targets := make([]string, 40)
	for i := range targets {
		targets[i] = gateway.URL
	}
	inputs := make([]api.CacheInspectControlRequest, api.CacheRefreshMaxRoutes)
	for i := range inputs {
		inputs[i] = api.CacheInspectControlRequest{AppID: "app", RuleID: "rule"}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	for i, route := range InspectCacheGatewayBatch(ctx, targets, "shop", inputs) {
		for j, gateway := range route {
			if !gateway.Responded {
				t.Fatalf("route %d gateway %d did not respond: %+v", i, j, gateway)
			}
		}
	}
}
