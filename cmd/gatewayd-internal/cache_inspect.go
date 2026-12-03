package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
)

func serveCacheInspection(w http.ResponseWriter, r *http.Request, inspect func(context.Context, string, api.CacheInspectControlRequest) api.CacheInspectResult) {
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
	if !batch {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: single.AppID, RuleID: single.RuleID, Result: inspect(ctx, slug, single),
		})
		return
	}

	results := make([]api.CacheInspectControlResponse, len(inputs))
	var workers sync.WaitGroup
	for i, input := range inputs {
		workers.Go(func() {
			results[i] = api.CacheInspectControlResponse{
				AppID: input.AppID, RuleID: input.RuleID, Result: inspect(ctx, slug, input),
			}
		})
	}
	workers.Wait()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(results)
}
