package responsecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// InspectCache reads only from the private gateway control listener.
func InspectCache(ctx context.Context, gatewayURL, slug string, input api.CacheInspectControlRequest) api.CacheInspectResult {
	result, _ := inspectCache(ctx, gatewayURL, slug, input)
	return result
}

// InspectCacheGateways returns one observation per target in roster order.
// Empty targets and timeouts are preserved as unavailable observations.
func InspectCacheGateways(ctx context.Context, targets []string, slug string, input api.CacheInspectControlRequest) []api.CacheSavedCheckGatewayResult {
	return InspectCacheGatewayBatch(ctx, targets, slug, []api.CacheInspectControlRequest{input})[0]
}

// InspectCacheGatewayBatch shares the probe limit across all routes. The
// result is indexed by input and then by gateway, both in the given order.
func InspectCacheGatewayBatch(ctx context.Context, targets []string, slug string, inputs []api.CacheInspectControlRequest) [][]api.CacheSavedCheckGatewayResult {
	const gatewayTimeout = 2 * time.Second
	results := make([][]api.CacheSavedCheckGatewayResult, len(inputs))
	for i := range inputs {
		results[i] = make([]api.CacheSavedCheckGatewayResult, len(targets))
	}
	count := len(inputs) * len(targets)
	if count == 0 {
		return results
	}
	parallel := min(count, max(8, min(len(targets), 32)))
	waves := (count + parallel - 1) / parallel
	// Keep the fan-out bounded while allowing more probe waves on larger
	// rosters. The cap leaves room for validation within the SDK timeout.
	budget := min(20*time.Second, max(8*time.Second, time.Duration(waves)*gatewayTimeout+time.Second))
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range parallel {
		workers.Go(func() {
			for index := range jobs {
				route, gateway := index/len(targets), index%len(targets)
				startedAt := time.Now()
				probeCtx, cancel := context.WithTimeout(ctx, gatewayTimeout)
				result, responded := inspectCache(probeCtx, targets[gateway], slug, inputs[route])
				checkedAt := time.Now()
				cancel()
				if result.FreshForSeconds != nil {
					// The gateway measured freshness during the probe. The
					// full probe duration bounds the time since that reading.
					elapsed := int64((checkedAt.Sub(startedAt) + time.Second - 1) / time.Second)
					remaining := max(0, *result.FreshForSeconds-elapsed)
					result.FreshForSeconds = &remaining
				}
				results[route][gateway] = api.CacheSavedCheckGatewayResult{
					CheckedAt: checkedAt.UTC(), Responded: responded, Result: result,
				}
			}
		})
	}
	// Send each route to all gateways before starting the next route.
	// A slow gateway only occupies one worker in the first pass.
dispatch:
	for index := range count {
		select {
		case <-ctx.Done():
			break dispatch
		case jobs <- index:
		}
	}
	close(jobs)
	workers.Wait()
	checkedAt := time.Now().UTC()
	for i, observations := range results {
		for j, result := range observations {
			if result.CheckedAt.IsZero() {
				results[i][j] = api.CacheSavedCheckGatewayResult{
					CheckedAt: checkedAt,
					Result:    api.CacheInspectResult{State: "unavailable", Reason: "gateway_unavailable"},
				}
			}
		}
	}
	return results
}

func inspectCache(ctx context.Context, gatewayURL, slug string, input api.CacheInspectControlRequest) (api.CacheInspectResult, bool) {
	unavailable := api.CacheInspectResult{State: "unavailable", Reason: "gateway_unavailable"}
	if gatewayURL == "" || ctx.Err() != nil {
		return unavailable, false
	}
	endpoint, err := url.JoinPath(gatewayURL, "v1", "internal", "apps", slug, api.CacheInspectControlSuffix)
	if err != nil {
		return unavailable, false
	}
	body, err := json.Marshal(input)
	if err != nil {
		return unavailable, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return unavailable, false
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout:       api.RouteHealthProbeRequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return unavailable, false
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return unavailable, false
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	var out api.CacheInspectControlResponse
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &out) != nil ||
		out.AppID != input.AppID || out.RuleID != input.RuleID || !validCacheInspection(out.Result) {
		return unavailable, false
	}
	if (out.Result.State != "fresh" && out.Result.State != "stale") ||
		!api.ValidCacheRefreshReleaseID(out.Result.ContentVersion) {
		out.Result.ContentVersion = ""
	}
	return out.Result, true
}

func validCacheInspection(result api.CacheInspectResult) bool {
	observed := result.Tier == "local" || result.Tier == "shared"
	switch result.State {
	case "fresh", "stale":
		return observed && result.Reason == "" && result.AgeSeconds != nil && *result.AgeSeconds >= 0 &&
			result.FreshForSeconds != nil && *result.FreshForSeconds >= 0
	case "missing":
		return observed && result.Reason == "" && result.AgeSeconds == nil && result.FreshForSeconds == nil
	case "unavailable":
		if result.Tier != "" || result.AgeSeconds != nil || result.FreshForSeconds != nil {
			return false
		}
		switch result.Reason {
		case "request_policy", "rule_mismatch", "routing_unavailable", "prepared_cache_unavailable",
			"shared_cache_unavailable", "cache_changed", "gateway_unavailable":
			return true
		}
	}
	return false
}
