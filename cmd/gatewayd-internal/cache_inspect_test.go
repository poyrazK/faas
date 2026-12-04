package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestServeCacheInspectionBatch(t *testing.T) {
	const prefix = "/v1/internal/apps/shop"
	const app = "11111111-1111-1111-1111-111111111111"
	inputs := []api.CacheInspectControlRequest{
		{AppID: app, RuleID: "22222222-2222-2222-2222-222222222222", CacheInspectRequest: api.CacheInspectRequest{Path: "/pricing"}},
		{AppID: app, RuleID: "33333333-3333-3333-3333-333333333333", CacheInspectRequest: api.CacheInspectRequest{Path: "/plans"}},
	}
	var reads atomic.Int32
	inspect := func(_ context.Context, slug string, input api.CacheInspectControlRequest) api.CacheInspectControlResponse {
		reads.Add(1)
		if slug != "shop" {
			t.Errorf("unexpected slug %s", slug)
		}
		if input == inputs[0] {
			return api.CacheInspectControlResponse{Result: api.CacheInspectResult{State: "missing", Tier: "local"}}
		}
		return api.CacheInspectControlResponse{Result: api.CacheInspectResult{State: "unavailable", Reason: "gateway_unavailable"}}
	}
	send := func(suffix string, input any) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		serveCacheInspection(rec, httptest.NewRequest(http.MethodPost, prefix+suffix, bytes.NewReader(body)), inspect)
		return rec
	}

	batch := send(api.CacheInspectBatchControlSuffix, inputs)
	var results []api.CacheInspectControlResponse
	if batch.Code != http.StatusOK || batch.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(batch.Body.Bytes(), &results) != nil || len(results) != 2 ||
		results[0].AppID != app || results[0].RuleID != inputs[0].RuleID || results[0].Result.State != "missing" ||
		results[1].AppID != app || results[1].RuleID != inputs[1].RuleID || results[1].Result.State != "unavailable" {
		t.Fatalf("unexpected batch response: %d %s", batch.Code, batch.Body)
	}

	single := send(api.CacheInspectControlSuffix, inputs[0])
	var result api.CacheInspectControlResponse
	if single.Code != http.StatusOK || json.Unmarshal(single.Body.Bytes(), &result) != nil || result != results[0] {
		t.Fatalf("unexpected single response: %d %s", single.Code, single.Body)
	}

	tooMany := make([]api.CacheInspectControlRequest, api.CacheRefreshMaxRoutes+1)
	for i := range tooMany {
		tooMany[i] = inputs[0]
	}
	if invalid := send(api.CacheInspectBatchControlSuffix, tooMany); invalid.Code != http.StatusBadRequest || reads.Load() != 3 {
		t.Fatalf("oversize batch returned %d, total inspections %d", invalid.Code, reads.Load())
	}
}

func TestServeCacheInspectionBatchReturnsCompletedRoutesAtDeadline(t *testing.T) {
	const app = "11111111-1111-1111-1111-111111111111"
	inputs := []api.CacheInspectControlRequest{
		{AppID: app, RuleID: "22222222-2222-2222-2222-222222222222", CacheInspectRequest: api.CacheInspectRequest{Path: "/plans"}},
		{AppID: app, RuleID: "33333333-3333-3333-3333-333333333333", CacheInspectRequest: api.CacheInspectRequest{Path: "/pricing"}},
	}
	body, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	releaseSlow := make(chan struct{})
	defer close(releaseSlow)
	freshUntil := time.Now().UTC().Add(45 * time.Second)
	inspect := func(_ context.Context, _ string, input api.CacheInspectControlRequest) api.CacheInspectControlResponse {
		if input.Path == "/plans" {
			<-releaseSlow
			return api.CacheInspectControlResponse{Result: api.CacheInspectResult{State: "missing", Tier: "local"}}
		}
		freshness, age := int64(45), int64(15)
		return api.CacheInspectControlResponse{
			Result: api.CacheInspectResult{State: "fresh", Tier: "local", ContentVersion: "older-release",
				FreshForSeconds: &freshness, AgeSeconds: &age},
			FreshUntil:  freshUntil,
			UsableUntil: freshUntil.Add(30 * time.Second),
		}
	}
	path := "/v1/internal/apps/shop" + api.CacheInspectBatchControlSuffix
	rec := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	response := make(chan struct{})
	go func() {
		serveCacheInspection(rec, request, inspect)
		close(response)
	}()
	select {
	case <-response:
	case <-time.After(api.CacheInspectProbeTimeout + time.Second):
		t.Fatal("batch waited for the blocked route")
	}

	var results []api.CacheInspectControlResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &results) != nil || len(results) != len(inputs) {
		t.Fatalf("unexpected partial batch response: %d %s", rec.Code, rec.Body)
	}
	if results[0].AppID != app || results[0].RuleID != inputs[0].RuleID ||
		results[0].Result.State != "unavailable" || results[0].Result.Reason != "gateway_unavailable" ||
		results[1].RuleID != inputs[1].RuleID || results[1].Result.ContentVersion != "older-release" ||
		results[1].FreshnessTiming == nil || results[1].FreshnessTiming.ServerElapsed < api.CacheInspectProbeTimeout ||
		results[1].FreshnessTiming.Remaining <= 0 || results[1].FreshnessTiming.Remaining >= 45*time.Second ||
		results[1].FreshnessTiming.UsableRemaining == nil ||
		*results[1].FreshnessTiming.UsableRemaining-results[1].FreshnessTiming.Remaining != 30*time.Second ||
		bytes.Contains(rec.Body.Bytes(), []byte(`"fresh_until"`)) ||
		bytes.Contains(rec.Body.Bytes(), []byte(`"usable_until"`)) {
		t.Fatalf("batch failed to preserve the completed route: %+v", results)
	}
}
