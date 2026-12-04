package responsecheck

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func inspectionTargets(urls ...string) []CacheInspectionTarget {
	targets := make([]CacheInspectionTarget, len(urls))
	for i, url := range urls {
		targets[i] = CacheInspectionTarget{URL: url}
	}
	return targets
}

func TestInspectCacheGatewayBatchConfirmsRosterBeforeFinalizingFreshness(t *testing.T) {
	input := api.CacheInspectControlRequest{AppID: "app", RuleID: "rule"}
	var age, freshFor int64 = 0, 1
	remaining := 50 * time.Millisecond
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: input.AppID, RuleID: input.RuleID,
			Result:          api.CacheInspectResult{State: "fresh", Tier: "local", AgeSeconds: &age, FreshForSeconds: &freshFor, ContentVersion: "v1"},
			FreshnessTiming: &api.CacheInspectFreshnessTiming{Remaining: remaining, UsableRemaining: &remaining},
		})
	}))
	defer gateway.Close()
	targets := inspectionTargets(gateway.URL)
	inputs := []api.CacheInspectControlRequest{input}
	if results := InspectCacheGatewayBatch(t.Context(), targets, "shop", inputs, func(context.Context) bool { return false }); results != nil {
		t.Fatalf("observations from an unconfirmed roster: %+v", results)
	}
	var confirmedAt time.Time
	results := InspectCacheGatewayBatch(t.Context(), targets, "shop", inputs, func(context.Context) bool {
		time.Sleep(remaining)
		confirmedAt = time.Now()
		return true
	})
	if len(results) != 1 || len(results[0]) != 1 {
		t.Fatalf("observations = %+v", results)
	}
	got := results[0][0]
	if confirmedAt.IsZero() || got.CheckedAt.Before(confirmedAt) || !got.Responded || got.Result.Reason != "cache_changed" {
		t.Fatalf("observation at roster confirmation = %+v, confirmed at %v", got, confirmedAt)
	}
}

func TestInspectCacheGatewaysKeepsPartialResults(t *testing.T) {
	input := api.CacheInspectControlRequest{
		AppID: "app", RuleID: "rule",
		CacheInspectRequest: api.CacheInspectRequest{
			Host: "prices.example.test",
			Path: "/api/%70ricing?" + strings.Repeat("x&", 1950) + "currency=USD&currency=CAD",
		},
	}
	if _, err := api.ParseCacheCheckPath(input.Path, http.MethodGet); err != nil {
		t.Fatal(err)
	}
	gateway := func(result api.CacheInspectResult) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var request api.CacheInspectControlRequest
			if r.Method != http.MethodPost || r.URL.Path != "/v1/internal/apps/shop/cache-inspect" ||
				json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<10)).Decode(&request) != nil || request != input {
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

	results := InspectCacheGateways(t.Context(), []CacheInspectionTarget{{GatewayID: "first", URL: fresh.URL}, {URL: slow.URL}, {URL: blocked.URL}, {GatewayID: "unavailable"}, {URL: malformed.URL}}, "shop", input)
	if len(results) != 5 || results[0].GatewayID != "first" || results[3].GatewayID != "unavailable" {
		t.Fatalf("gateway identity lost: %+v", results)
	}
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
	for _, test := range []struct {
		name              string
		delays            []time.Duration
		freshness         int64
		lifetime          time.Duration
		staleWindow       time.Duration
		legacyTiming      bool
		measureAfterDelay bool
		gatewayClockSkew  time.Duration
		want              int64
		wantState         string
	}{
		{name: "stale copy remains usable with a fast gateway clock", delays: []time.Duration{10 * time.Millisecond, 1350 * time.Millisecond}, freshness: 1, lifetime: time.Second, staleWindow: 5 * time.Second, gatewayClockSkew: 2 * time.Second, want: 0, wantState: "stale"},
		{name: "hard expiry invalidates the observed version", delays: []time.Duration{10 * time.Millisecond, 1350 * time.Millisecond}, freshness: 1, lifetime: time.Second, wantState: "unavailable"},
		{name: "expired older timing has no usable deadline", delays: []time.Duration{10 * time.Millisecond, 1350 * time.Millisecond}, freshness: 1, lifetime: time.Second, legacyTiming: true, wantState: "unavailable"},
		{name: "slow gateway with a clock behind measures after loading the cache", delays: []time.Duration{1100 * time.Millisecond}, freshness: 1, lifetime: 1800 * time.Millisecond, measureAfterDelay: true, gatewayClockSkew: -2 * time.Second, want: 1, wantState: "fresh"},
		{name: "legacy elapsed time can lower the estimate without changing the state", delays: []time.Duration{1100 * time.Millisecond}, freshness: 1, want: 0, wantState: "fresh"},
		{name: "round once at batch end", delays: []time.Duration{10 * time.Millisecond, 120 * time.Millisecond}, freshness: 2, want: 1, wantState: "fresh"},
		{name: "rounding to zero can still be fresh", delays: []time.Duration{10 * time.Millisecond}, freshness: 1, want: 0, wantState: "fresh"},
		{name: "already less than a second at the gateway", delays: []time.Duration{10 * time.Millisecond}, freshness: 0, want: 0, wantState: "fresh"},
	} {
		t.Run(test.name, func(t *testing.T) {
			targets := make([]string, len(test.delays))
			for i, delay := range test.delays {
				gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					started := time.Now().Add(test.gatewayClockSkew)
					if test.measureAfterDelay {
						time.Sleep(delay)
					}
					var freshUntil time.Time
					if test.lifetime > 0 {
						freshUntil = time.Now().Add(test.gatewayClockSkew).Add(test.lifetime)
					}
					age := int64(60) - test.freshness
					result := api.CacheInspectResult{
						State: "fresh", Tier: "local", ContentVersion: "v1",
						AgeSeconds: &age, FreshForSeconds: &test.freshness,
					}
					if !test.measureAfterDelay {
						time.Sleep(delay)
					}
					response := api.CacheInspectControlResponse{AppID: input.AppID, RuleID: input.RuleID, Result: result}
					if !freshUntil.IsZero() {
						sent := time.Now().Add(test.gatewayClockSkew)
						response.FreshnessTiming = &api.CacheInspectFreshnessTiming{
							Remaining: freshUntil.Sub(sent), ServerElapsed: sent.Sub(started),
						}
						if !test.legacyTiming {
							usable := freshUntil.Add(test.staleWindow).Sub(sent)
							response.FreshnessTiming.UsableRemaining = &usable
						}
					}
					_ = json.NewEncoder(w).Encode(response)
				}))
				t.Cleanup(gateway.Close)
				targets[i] = gateway.URL
			}
			observations := InspectCacheGateways(t.Context(), inspectionTargets(targets...), "shop", input)
			for _, observation := range observations {
				result := observation.Result
				if !observation.Responded || result.State != test.wantState ||
					observation.CheckedAt.IsZero() || !observation.CheckedAt.Equal(observations[0].CheckedAt) {
					t.Fatalf("unexpected observation at batch completion: %+v", observation)
				}
				if test.wantState == "unavailable" {
					if result != (api.CacheInspectResult{State: "unavailable", Reason: "cache_changed"}) {
						t.Fatalf("expired observation retained cache metadata: %+v", result)
					}
				} else if result.ContentVersion != "v1" || result.FreshForSeconds == nil || *result.FreshForSeconds != test.want {
					t.Fatalf("unexpected freshness at batch completion: %+v", result)
				}
			}
		})
	}
}

func TestInspectCacheGatewayBatchChecksHealthyGatewayBeforeSlowGatewaysConsumeBudget(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var inputs []api.CacheInspectControlRequest
		_ = json.NewDecoder(r.Body).Decode(&inputs)
		<-r.Context().Done()
	}))
	defer slow.Close()
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var inputs []api.CacheInspectControlRequest
		if err := json.NewDecoder(r.Body).Decode(&inputs); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		responses := make([]api.CacheInspectControlResponse, len(inputs))
		for i, input := range inputs {
			responses[i] = api.CacheInspectControlResponse{
				AppID: input.AppID, RuleID: input.RuleID,
				Result: api.CacheInspectResult{State: "missing", Tier: "local"},
			}
		}
		_ = json.NewEncoder(w).Encode(responses)
	}))
	defer healthy.Close()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	inputs := make([]api.CacheInspectControlRequest, api.CacheRefreshMaxRoutes)
	for i := range inputs {
		inputs[i] = api.CacheInspectControlRequest{AppID: "app", RuleID: "rule"}
	}
	results := InspectCacheGatewayBatch(ctx, inspectionTargets(slow.URL, slow.URL, healthy.URL), "shop", inputs, nil)
	for i, observations := range results {
		if observations[0].Responded || observations[1].Responded || !observations[2].Responded ||
			observations[0].Result.Reason != "gateway_unavailable" || observations[0].CheckedAt.IsZero() {
			t.Fatalf("route %d did not preserve both healthy and unavailable observations: %+v", i, observations)
		}
	}
}

func TestInspectCacheGatewayBatchStartsLegacyFallbackWhilePeerIsStalled(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var inputs []api.CacheInspectControlRequest
		_ = json.NewDecoder(r.Body).Decode(&inputs)
		<-r.Context().Done()
	}))
	defer slow.Close()

	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, api.CacheInspectBatchControlSuffix) {
			http.NotFound(w, r)
			return
		}
		var input api.CacheInspectControlRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: input.AppID, RuleID: input.RuleID,
			Result: api.CacheInspectResult{
				State: "fresh", Tier: "local", ContentVersion: "older-release",
				AgeSeconds: new(int64), FreshForSeconds: new(int64),
			},
		})
	}))
	defer legacy.Close()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	inputs := []api.CacheInspectControlRequest{
		{AppID: "app", RuleID: "pricing", CacheInspectRequest: api.CacheInspectRequest{Path: "/pricing"}},
		{AppID: "app", RuleID: "catalog", CacheInspectRequest: api.CacheInspectRequest{Path: "/catalog"}},
	}
	results := InspectCacheGatewayBatch(ctx, inspectionTargets(legacy.URL, slow.URL), "shop", inputs, nil)
	for i, observations := range results {
		if !observations[0].Responded || observations[0].Result.ContentVersion != "older-release" || observations[1].Responded {
			t.Fatalf("route %d lost a healthy legacy observation alongside a stalled probe: %+v", i, observations)
		}
	}
}

func TestInspectCacheGatewayBatchKeepsProgressWhileLegacyRoutesStall(t *testing.T) {
	var legacyCalls atomic.Int32
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, api.CacheInspectBatchControlSuffix) {
			http.NotFound(w, r)
			return
		}
		legacyCalls.Add(1)
		var input api.CacheInspectControlRequest
		_ = json.NewDecoder(r.Body).Decode(&input)
		<-r.Context().Done()
	}))
	defer legacy.Close()

	modern := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var inputs []api.CacheInspectControlRequest
		if err := json.NewDecoder(r.Body).Decode(&inputs); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		results := make([]api.CacheInspectControlResponse, len(inputs))
		for i, input := range inputs {
			results[i] = api.CacheInspectControlResponse{
				AppID: input.AppID, RuleID: input.RuleID,
				Result: api.CacheInspectResult{
					State: "fresh", Tier: "local", ContentVersion: "older-release",
					AgeSeconds: new(int64), FreshForSeconds: new(int64),
				},
			}
		}
		_ = json.NewEncoder(w).Encode(results)
	}))
	defer modern.Close()

	const legacyGateways = 32
	targets := make([]string, legacyGateways+1)
	for i := range legacyGateways {
		targets[i] = legacy.URL
	}
	targets[legacyGateways] = modern.URL
	inputs := make([]api.CacheInspectControlRequest, api.CacheRefreshMaxRoutes)
	for i := range inputs {
		inputs[i] = api.CacheInspectControlRequest{AppID: "app", RuleID: "rule"}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	results := InspectCacheGatewayBatch(ctx, inspectionTargets(targets...), "shop", inputs, nil)
	if legacyCalls.Load() == 0 {
		t.Fatal("no legacy fallback started")
	}
	for i, observations := range results {
		last := observations[legacyGateways]
		if !last.Responded || last.Result.ContentVersion != "older-release" {
			t.Fatalf("route %d skipped the modern gateway while legacy routes stalled: %+v", i, last)
		}
	}
}

func TestInspectCacheGatewayBatchKeepsRouteAndGatewayOrder(t *testing.T) {
	var batchCalls, legacyCalls atomic.Int32
	makeGateway := func(version string, legacy bool) *httptest.Server {
		result := func(input api.CacheInspectControlRequest) api.CacheInspectControlResponse {
			return api.CacheInspectControlResponse{
				AppID: input.AppID, RuleID: input.RuleID,
				Result: api.CacheInspectResult{
					State: "fresh", Tier: "shared", ContentVersion: input.RuleID + "-" + version,
					AgeSeconds: new(int64), FreshForSeconds: new(int64),
				},
			}
		}
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			decoder := json.NewDecoder(r.Body)
			if strings.HasSuffix(r.URL.Path, api.CacheInspectBatchControlSuffix) {
				if legacy {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				batchCalls.Add(1)
				var inputs []api.CacheInspectControlRequest
				if err := decoder.Decode(&inputs); err != nil {
					t.Errorf("decode batch: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				responses := make([]api.CacheInspectControlResponse, len(inputs))
				for i, input := range inputs {
					responses[i] = result(input)
				}
				_ = json.NewEncoder(w).Encode(responses)
				return
			}
			if !legacy || !strings.HasSuffix(r.URL.Path, api.CacheInspectControlSuffix) {
				t.Errorf("unexpected single inspection: %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			legacyCalls.Add(1)
			var input api.CacheInspectControlRequest
			if err := decoder.Decode(&input); err != nil {
				t.Errorf("decode legacy inspection: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(result(input))
		}))
	}
	first := makeGateway("first", false)
	defer first.Close()
	third := makeGateway("third", true)
	defer third.Close()

	inputs := []api.CacheInspectControlRequest{
		{AppID: "shop", RuleID: "pricing", CacheInspectRequest: api.CacheInspectRequest{Path: "/api/pricing"}},
		{AppID: "shop", RuleID: "catalog", CacheInspectRequest: api.CacheInspectRequest{Path: "/api/catalog"}},
	}
	results := InspectCacheGatewayBatch(t.Context(), inspectionTargets(first.URL, "", third.URL), "shop", inputs, nil)
	if len(results) != len(inputs) || batchCalls.Load() != 1 || legacyCalls.Load() != int32(len(inputs)) {
		t.Fatalf("got %d routes, %d batch requests, and %d legacy requests", len(results), batchCalls.Load(), legacyCalls.Load())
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
	const gatewayCount = 128
	var requests atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var inputs []api.CacheInspectControlRequest
		if r.URL.Path != "/v1/internal/apps/shop"+api.CacheInspectBatchControlSuffix ||
			json.NewDecoder(r.Body).Decode(&inputs) != nil || len(inputs) != api.CacheRefreshMaxRoutes {
			t.Errorf("expected a batch of all routes: %s %+v", r.URL.Path, inputs)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		time.Sleep(1100 * time.Millisecond)
		results := make([]api.CacheInspectControlResponse, len(inputs))
		for i, input := range inputs {
			results[i] = api.CacheInspectControlResponse{
				AppID: input.AppID, RuleID: input.RuleID,
				Result: api.CacheInspectResult{State: "missing", Tier: "local"},
			}
		}
		_ = json.NewEncoder(w).Encode(results)
	}))
	defer gateway.Close()

	targets := make([]string, gatewayCount)
	for i := range targets {
		targets[i] = gateway.URL
	}
	inputs := make([]api.CacheInspectControlRequest, api.CacheRefreshMaxRoutes)
	for i := range inputs {
		inputs[i] = api.CacheInspectControlRequest{AppID: "app", RuleID: "rule"}
	}
	for i, route := range InspectCacheGatewayBatch(t.Context(), inspectionTargets(targets...), "shop", inputs, nil) {
		for j, gateway := range route {
			if !gateway.Responded {
				t.Fatalf("route %d gateway %d did not respond: %+v", i, j, gateway)
			}
		}
	}
	if requests.Load() != gatewayCount {
		t.Fatalf("expected one request per gateway, got %d", requests.Load())
	}
}

func TestInspectCacheGatewayBatchBudgetsForLegacyNegotiation(t *testing.T) {
	const gatewayCount = 64
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, api.CacheInspectBatchControlSuffix) {
			time.Sleep(1500 * time.Millisecond)
			http.NotFound(w, r)
			return
		}
		var input api.CacheInspectControlRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		time.Sleep(1700 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: input.AppID, RuleID: input.RuleID,
			Result: api.CacheInspectResult{State: "missing", Tier: "local"},
		})
	}))
	defer legacy.Close()
	targets := make([]string, gatewayCount)
	for i := range targets {
		targets[i] = legacy.URL
	}
	inputs := []api.CacheInspectControlRequest{
		{AppID: "app", RuleID: "pricing", CacheInspectRequest: api.CacheInspectRequest{Path: "/pricing"}},
		{AppID: "app", RuleID: "catalog", CacheInspectRequest: api.CacheInspectRequest{Path: "/catalog"}},
	}
	for route, observations := range InspectCacheGatewayBatch(t.Context(), inspectionTargets(targets...), "shop", inputs, nil) {
		for gateway, observation := range observations {
			if !observation.Responded {
				t.Fatalf("route %d gateway %d ran out of fallback time: %+v", route, gateway, observation)
			}
		}
	}
}
