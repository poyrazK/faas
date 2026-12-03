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

// InspectCacheGatewayBatch sends one request per gateway. Results retain the
// input-route and gateway order, including observations from legacy gateways.
func InspectCacheGatewayBatch(ctx context.Context, targets []string, slug string, inputs []api.CacheInspectControlRequest) [][]api.CacheSavedCheckGatewayResult {
	// Allow the gateway to return partial results after its route deadline.
	const batchRequestTimeout = api.CacheInspectProbeTimeout + time.Second
	results := make([][]api.CacheSavedCheckGatewayResult, len(inputs))
	for i := range inputs {
		results[i] = make([]api.CacheSavedCheckGatewayResult, len(targets))
	}
	count := len(inputs) * len(targets)
	if count == 0 {
		return results
	}
	parallel := max(8, min(len(targets), 32))
	// Leave time for the individual probes used during a gateway rollout.
	waves := (count + parallel - 1) / parallel
	budget := min(20*time.Second, max(8*time.Second, time.Duration(waves)*api.CacheInspectProbeTimeout+time.Second))
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	probeRoute := func(route, gateway int) {
		started := time.Now()
		probeCtx, cancel := context.WithTimeout(ctx, api.CacheInspectProbeTimeout)
		result, responded := inspectCache(probeCtx, targets[gateway], slug, inputs[route])
		cancel()
		results[route][gateway] = api.CacheSavedCheckGatewayResult{CheckedAt: started, Responded: responded, Result: result}
	}
	legacy := make([]bool, len(targets))
	runCacheInspectionJobs(ctx, len(targets), parallel, func(gateway int) {
		if len(inputs) == 1 {
			probeRoute(0, gateway)
			return
		}
		started := time.Now()
		probeCtx, cancel := context.WithTimeout(ctx, batchRequestTimeout)
		var responses []api.CacheInspectControlResponse
		status := requestCacheInspection(probeCtx, targets[gateway], slug, api.CacheInspectBatchControlSuffix,
			inputs, &responses, api.CacheRefreshMaxRoutes*cacheInspectionResponseBytes+32)
		cancel()
		if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
			legacy[gateway] = true
			return
		}
		if status != http.StatusOK || len(responses) != len(inputs) {
			return
		}
		for route, response := range responses {
			result, responded := cacheInspectionResult(response, inputs[route])
			results[route][gateway] = api.CacheSavedCheckGatewayResult{CheckedAt: started, Responded: responded, Result: result}
		}
	})
	var legacyGateways []int
	for gateway, needed := range legacy {
		if needed {
			legacyGateways = append(legacyGateways, gateway)
		}
	}
	if len(legacyGateways) > 0 {
		runCacheInspectionJobs(ctx, len(inputs)*len(legacyGateways), parallel, func(index int) {
			probeRoute(index/len(legacyGateways), legacyGateways[index%len(legacyGateways)])
		})
	}

	completed := time.Now()
	for _, observations := range results {
		for i := range observations {
			observation := &observations[i]
			if observation.CheckedAt.IsZero() {
				observation.Result = unavailableCacheInspection()
			}
			if observation.Result.FreshForSeconds != nil {
				// The probe started before the gateway measured freshness.
				// Round the full interval through batch completion once.
				elapsed := int64((completed.Sub(observation.CheckedAt) + time.Second - 1) / time.Second)
				remaining := max(0, *observation.Result.FreshForSeconds-elapsed)
				observation.Result.FreshForSeconds = &remaining
			}
			observation.CheckedAt = completed.UTC()
		}
	}
	return results
}

func runCacheInspectionJobs(ctx context.Context, count, parallel int, probe func(int)) {
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(parallel, count) {
		workers.Go(func() {
			for index := range jobs {
				probe(index)
			}
		})
	}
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
}

const cacheInspectionResponseBytes = 4096

func inspectCache(ctx context.Context, gatewayURL, slug string, input api.CacheInspectControlRequest) (api.CacheInspectResult, bool) {
	var response api.CacheInspectControlResponse
	if status := requestCacheInspection(ctx, gatewayURL, slug, api.CacheInspectControlSuffix, input, &response, cacheInspectionResponseBytes); status != http.StatusOK {
		return unavailableCacheInspection(), false
	}
	return cacheInspectionResult(response, input)
}

func requestCacheInspection(ctx context.Context, gatewayURL, slug, suffix string, input, response any, limit int64) int {
	if gatewayURL == "" || ctx.Err() != nil {
		return 0
	}
	endpoint, err := url.JoinPath(gatewayURL, "v1", "internal", "apps", slug, suffix)
	if err != nil {
		return 0
	}
	body, err := json.Marshal(input)
	if err != nil {
		return 0
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout:       api.RouteHealthProbeRequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit || json.Unmarshal(data, response) != nil {
		return 0
	}
	return http.StatusOK
}

func unavailableCacheInspection() api.CacheInspectResult {
	return api.CacheInspectResult{State: "unavailable", Reason: "gateway_unavailable"}
}

func cacheInspectionResult(response api.CacheInspectControlResponse, input api.CacheInspectControlRequest) (api.CacheInspectResult, bool) {
	if response.AppID != input.AppID || response.RuleID != input.RuleID || !validCacheInspection(response.Result) {
		return unavailableCacheInspection(), false
	}
	result := response.Result
	if (result.State != "fresh" && result.State != "stale") || !api.ValidCacheRefreshReleaseID(result.ContentVersion) {
		result.ContentVersion = ""
	}
	return result, true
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
