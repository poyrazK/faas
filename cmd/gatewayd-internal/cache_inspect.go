package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

func serveCacheInspection(w http.ResponseWriter, r *http.Request, handler *gateway.Handler) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	slug := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/internal/apps/"), api.CacheInspectControlSuffix)
	var input api.CacheInspectControlRequest
	var extra any
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<10))
	decoder.DisallowUnknownFields()
	if !api.ValidAppSlug(slug) || decoder.Decode(&input) != nil || decoder.Decode(&extra) != io.EOF ||
		!api.ValidDeploymentResponseCheckID(input.AppID) || !api.ValidDeploymentResponseCheckID(input.RuleID) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	result := handler.InspectResponseCache(r.Context(), slug, input)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{AppID: input.AppID, RuleID: input.RuleID, Result: result})
}
