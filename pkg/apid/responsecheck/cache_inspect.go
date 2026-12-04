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
	response, _ := inspectCache(ctx, gatewayURL, slug, input)
	return response.Result
}

// CacheInspectionTarget identifies a serving gateway independently of its
// private control URL. A missing URL keeps an unavailable slot in the roster.
type CacheInspectionTarget struct {
	GatewayID string
	URL       string
}

// InspectCacheGateways returns one observation per target in roster order.
// Empty targets and timeouts are preserved as unavailable observations.
func InspectCacheGateways(ctx context.Context, targets []CacheInspectionTarget, slug string, input api.CacheInspectControlRequest) []api.CacheSavedCheckGatewayResult {
	return InspectCacheGatewayBatch(ctx, targets, slug, []api.CacheInspectControlRequest{input}, nil)[0]
}

// InspectCacheGatewayBatch starts with one request per gateway. Results retain the
// input-route and gateway order, including observations from legacy gateways.
// If confirmRoster is supplied, it runs after probing and before freshness is
// finalized. A rejected roster returns no observations.
func InspectCacheGatewayBatch(ctx context.Context, targets []CacheInspectionTarget, slug string, inputs []api.CacheInspectControlRequest, confirmRoster func(context.Context) bool) [][]api.CacheSavedCheckGatewayResult {
	// Allow the gateway to return partial results after its route deadline.
	const batchRequestTimeout = api.CacheInspectProbeTimeout + time.Second
	results := make([][]api.CacheSavedCheckGatewayResult, len(inputs))
	expiry := make([][]cacheInspectionExpiry, len(inputs))
	for i := range inputs {
		results[i] = make([]api.CacheSavedCheckGatewayResult, len(targets))
		expiry[i] = make([]cacheInspectionExpiry, len(targets))
	}
	count := len(inputs) * len(targets)
	if count == 0 {
		return results
	}
	parallel := max(8, min(len(targets), 32))
	// A legacy gateway can spend one batch probe finding out that it needs
	// the individual probes. Budget for both stages inside the same cap.
	routeWaves := (count + parallel - 1) / parallel
	probeTime := time.Duration(routeWaves) * api.CacheInspectProbeTimeout
	if len(inputs) > 1 {
		batchWaves := (len(targets) + parallel - 1) / parallel
		probeTime += time.Duration(batchWaves) * batchRequestTimeout
	}
	budget := min(20*time.Second, max(8*time.Second, probeTime+time.Second))
	inspectionCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	probeRoute := func(route, gateway int) {
		started := time.Now()
		probeCtx, cancel := context.WithTimeout(inspectionCtx, api.CacheInspectProbeTimeout)
		response, responded := inspectCache(probeCtx, targets[gateway].URL, slug, inputs[route])
		received := time.Now()
		cancel()
		results[route][gateway] = api.CacheSavedCheckGatewayResult{CheckedAt: started, Responded: responded, Result: response.Result}
		expiry[route][gateway] = cacheInspectionExpiryBounds(response.FreshnessTiming, started, received)
	}
	runCacheInspectionJobs(inspectionCtx, len(targets), len(inputs), parallel, func(job cacheInspectionJob) bool {
		gateway := job.gateway
		if job.route != cacheInspectionBatchRoute {
			probeRoute(job.route, gateway)
			return false
		}
		started := time.Now()
		probeCtx, cancel := context.WithTimeout(inspectionCtx, batchRequestTimeout)
		var responses []api.CacheInspectControlResponse
		status := requestCacheInspection(probeCtx, targets[gateway].URL, slug, api.CacheInspectBatchControlSuffix,
			inputs, &responses, api.CacheRefreshMaxRoutes*cacheInspectionResponseBytes+32)
		received := time.Now()
		cancel()
		if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
			return true
		}
		if status != http.StatusOK || len(responses) != len(inputs) {
			return false
		}
		for route, response := range responses {
			observed, responded := cacheInspectionResult(response, inputs[route])
			results[route][gateway] = api.CacheSavedCheckGatewayResult{CheckedAt: started, Responded: responded, Result: observed.Result}
			expiry[route][gateway] = cacheInspectionExpiryBounds(observed.FreshnessTiming, started, received)
		}
		return false
	})
	if confirmRoster != nil && !confirmRoster(ctx) {
		return nil
	}

	completed := time.Now()
	for route, observations := range results {
		for i := range observations {
			observation := &observations[i]
			if observation.CheckedAt.IsZero() {
				observation.Result = unavailableCacheInspection()
			}
			adjustCacheInspectionFreshness(&observation.Result, observation.CheckedAt, completed, expiry[route][i])
			observation.CheckedAt = completed.UTC()
			observation.GatewayID = targets[i].GatewayID
		}
	}
	return results
}

type cacheInspectionExpiry struct {
	earliestFresh  time.Time
	latestFresh    time.Time
	earliestUsable time.Time
}

func cacheInspectionExpiryBounds(timing *api.CacheInspectFreshnessTiming, started, received time.Time) cacheInspectionExpiry {
	if timing == nil || timing.ServerElapsed < 0 || timing.ServerElapsed > received.Sub(started) {
		return cacheInspectionExpiry{}
	}
	// The gateway sent the measurement between the earliest time it could
	// have finished its work and when we received it. Both bounds use our clock.
	earliestSent := started.Add(timing.ServerElapsed)
	expiry := cacheInspectionExpiry{
		earliestFresh: earliestSent.Add(timing.Remaining),
		latestFresh:   received.Add(timing.Remaining),
	}
	if timing.UsableRemaining != nil {
		expiry.earliestUsable = earliestSent.Add(*timing.UsableRemaining)
	}
	return expiry
}

func adjustCacheInspectionFreshness(result *api.CacheInspectResult, started, completed time.Time, expiry cacheInspectionExpiry) {
	if result.FreshForSeconds == nil {
		return
	}
	// Once a copy could have fallen out of the cache, its earlier version
	// cannot verify the route at batch completion. Another lookup may find
	// a newer copy, so use the existing retryable cache-change outcome.
	usableUntil := expiry.earliestUsable
	if usableUntil.IsZero() && result.State == "fresh" {
		// Older timing can establish when freshness ended, but cannot
		// establish that the copy is still eligible for stale serving.
		usableUntil = expiry.latestFresh
	}
	if !usableUntil.IsZero() && !usableUntil.After(completed) {
		*result = api.CacheInspectResult{State: "unavailable", Reason: "cache_changed"}
		return
	}
	seconds := *result.FreshForSeconds
	if expiry.earliestFresh.IsZero() {
		// An older gateway supplies a rounded count. Estimate the minimum
		// remaining time and retain the state it actually observed.
		elapsed := completed.Sub(started)
		seconds -= int64((elapsed + time.Second - 1) / time.Second)
	} else {
		seconds = min(seconds, int64(expiry.earliestFresh.Sub(completed)/time.Second))
		if result.State == "fresh" && !expiry.latestFresh.After(completed) {
			result.State = "stale"
		}
	}
	seconds = max(0, seconds)
	result.FreshForSeconds = &seconds
}

const cacheInspectionBatchRoute = -1

type cacheInspectionJob struct {
	gateway int
	route   int
}

func runCacheInspectionJobs(ctx context.Context, gateways, routes, parallel int, probe func(cacheInspectionJob) bool) {
	type completion struct {
		job           cacheInspectionJob
		needsFallback bool
	}
	jobs := make(chan cacheInspectionJob)
	finished := make(chan completion, parallel)
	var workers sync.WaitGroup
	for range min(parallel, gateways*routes) {
		workers.Go(func() {
			for job := range jobs {
				finished <- completion{job: job, needsFallback: probe(job)}
			}
		})
	}
	defer func() {
		close(jobs)
		workers.Wait()
	}()

	route := 0
	if routes > 1 {
		route = cacheInspectionBatchRoute
	}
	nextGateway, active, activeFallback := 0, 0, 0
	var fallback []cacheInspectionJob
	for nextGateway < gateways || len(fallback) > 0 || active > 0 {
		var dispatch chan<- cacheInspectionJob
		var job cacheInspectionJob
		useFallback := false
		if active < parallel {
			// Reserve half the workers for batch probes while any remain
			// undispatched. Fallback starts immediately in the other slots.
			useFallback = len(fallback) > 0 && (nextGateway == gateways || activeFallback < parallel/2)
			if useFallback {
				dispatch, job = jobs, fallback[0]
			} else if nextGateway < gateways {
				dispatch, job = jobs, cacheInspectionJob{gateway: nextGateway, route: route}
			}
		}
		select {
		case <-ctx.Done():
			return
		case result := <-finished:
			active--
			if routes > 1 && result.job.route != cacheInspectionBatchRoute {
				activeFallback--
			}
			if result.needsFallback {
				for route := range routes {
					fallback = append(fallback, cacheInspectionJob{gateway: result.job.gateway, route: route})
				}
			}
		case dispatch <- job:
			active++
			if useFallback {
				activeFallback++
				fallback = fallback[1:]
			} else {
				nextGateway++
			}
		}
	}
}

const cacheInspectionResponseBytes = 4096

func inspectCache(ctx context.Context, gatewayURL, slug string, input api.CacheInspectControlRequest) (api.CacheInspectControlResponse, bool) {
	var response api.CacheInspectControlResponse
	if status := requestCacheInspection(ctx, gatewayURL, slug, api.CacheInspectControlSuffix, input, &response, cacheInspectionResponseBytes); status != http.StatusOK {
		return api.CacheInspectControlResponse{Result: unavailableCacheInspection()}, false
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
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	// Preserve compact JSON for concrete URLs that contain ampersands.
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(input); err != nil {
		return 0
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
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

func cacheInspectionResult(response api.CacheInspectControlResponse, input api.CacheInspectControlRequest) (api.CacheInspectControlResponse, bool) {
	if response.AppID != input.AppID || response.RuleID != input.RuleID || !validCacheInspection(response.Result) {
		return api.CacheInspectControlResponse{Result: unavailableCacheInspection()}, false
	}
	result := response.Result
	if (result.State != "fresh" && result.State != "stale") || !api.ValidCacheRefreshReleaseID(result.ContentVersion) {
		result.ContentVersion = ""
	}
	response.Result = result
	return response, true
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
