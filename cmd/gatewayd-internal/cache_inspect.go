package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func serveCacheInspection(w http.ResponseWriter, r *http.Request, inspect func(context.Context, string, api.CacheInspectControlRequest) api.CacheInspectControlResponse) {
	started := time.Now()
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	const maxRouteBodyBytes = 12 << 10
	suffix, bodyLimit := api.CacheInspectControlSuffix, maxRouteBodyBytes
	var single api.CacheInspectControlRequest
	var inputs []api.CacheInspectControlRequest
	var payload any = &single
	batch := strings.HasSuffix(r.URL.Path, api.CacheInspectBatchControlSuffix)
	if batch {
		suffix, bodyLimit = api.CacheInspectBatchControlSuffix, maxRouteBodyBytes*api.CacheRefreshMaxRoutes
		payload = &inputs
	}
	slug := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/internal/apps/"), suffix)
	var extra any
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, int64(bodyLimit)))
	decoder.DisallowUnknownFields()
	if !api.ValidAppSlug(slug) || decoder.Decode(payload) != nil || decoder.Decode(&extra) != io.EOF {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !batch {
		inputs = []api.CacheInspectControlRequest{single}
	}
	if len(inputs) == 0 || len(inputs) > api.CacheRefreshMaxRoutes {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for _, input := range inputs {
		if !api.ValidDeploymentResponseCheckID(input.AppID) || !api.ValidDeploymentResponseCheckID(input.RuleID) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	ctx := r.Context()
	observe := func(ctx context.Context, input api.CacheInspectControlRequest) api.CacheInspectControlResponse {
		response := inspect(ctx, slug, input)
		response.AppID, response.RuleID = input.AppID, input.RuleID
		return response
	}
	if !batch {
		response := observe(ctx, single)
		w.Header().Set("Content-Type", "application/json")
		setCacheInspectionTiming(&response, started, time.Now())
		_ = json.NewEncoder(w).Encode(response)
		return
	}

	results := inspectCacheBatch(ctx, inputs, observe)
	sent := time.Now()
	for i := range results {
		setCacheInspectionTiming(&results[i], started, sent)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(results)
}

func setCacheInspectionTiming(response *api.CacheInspectControlResponse, started, sent time.Time) {
	if response.FreshUntil.IsZero() {
		return
	}
	timing := &api.CacheInspectFreshnessTiming{
		Remaining: response.FreshUntil.Sub(sent), ServerElapsed: sent.Sub(started),
	}
	if !response.UsableUntil.IsZero() {
		remaining := response.UsableUntil.Sub(sent)
		timing.UsableRemaining = &remaining
	}
	response.FreshnessTiming = timing
}

func inspectCacheBatch(ctx context.Context, inputs []api.CacheInspectControlRequest, observe func(context.Context, api.CacheInspectControlRequest) api.CacheInspectControlResponse) []api.CacheInspectControlResponse {
	ctx, cancel := context.WithTimeout(ctx, api.CacheInspectProbeTimeout)
	defer cancel()

	type observation struct {
		index  int
		result api.CacheInspectControlResponse
	}
	// Every route can publish its result even after collection ends.
	completed := make(chan observation, len(inputs))
	results := make([]api.CacheInspectControlResponse, len(inputs))
	for i, input := range inputs {
		results[i] = api.CacheInspectControlResponse{
			AppID: input.AppID, RuleID: input.RuleID,
			Result: api.CacheInspectResult{State: "unavailable", Reason: "gateway_unavailable"},
		}
		go func() {
			completed <- observation{index: i, result: observe(ctx, input)}
		}()
	}
collect:
	for range inputs {
		select {
		case result := <-completed:
			results[result.index] = result.result
		case <-ctx.Done():
			break collect
		}
	}
	// Keep any results that were already queued when the deadline won the select.
	for range len(completed) {
		result := <-completed
		results[result.index] = result.result
	}
	return results
}
