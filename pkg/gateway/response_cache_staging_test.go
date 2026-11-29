package gateway

// adr: 20261126190000

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCacheStageServesFirstEligibleRequestBeforePublicationReplay(t *testing.T) {
	const host, path, id = "shop.example.test", "/api/pricing", "stage-a"
	app := App{ID: "shop", Plan: api.PlanPro}
	candidate := Target{AppID: app.ID, DeploymentID: "candidate", InstanceID: "running"}
	rule := EdgeRuleCacheResolved{ID: "pricing", PathGlob: path, MaxAgeSeconds: 60}
	originRequests := 0
	capture := &Handler{proxyByNode: func(got Target) http.Handler {
		if got != candidate {
			t.Fatalf("unexpected origin target: %+v", got)
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			originRequests++
			_, _ = io.WriteString(w, "prepared pricing")
		})
	}}
	seedCacheRule(t, capture, host, rule)
	_, payload, until, err := capture.PrepareCandidateCacheRoutes(t.Context(), app, candidate, deploymentcheck.CachePreflightTarget{
		Host: host, Routes: []deploymentcheck.CachePreflightRoute{{RuleID: rule.ID, Path: path}},
	})
	if err != nil || len(payload) == 0 || originRequests != 1 {
		t.Fatalf("capture failed: bytes=%d GETs=%d err=%v", len(payload), originRequests, err)
	}
	serve := func(h *Handler, stageID string, traffic int) (bool, string) {
		t.Helper()
		ctx := context.WithValue(t.Context(), publicRoutingSnapshotKey{}, PublicRoutingSnapshot{
			AppID: app.ID, Scope: "production", SelectedDeploymentID: candidate.DeploymentID,
			CacheStageID: stageID, CacheStageRevision: 42,
			Weights: []DeploymentWeightsRow{{ID: candidate.DeploymentID, TrafficPercent: traffic}},
		})
		request := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil).WithContext(
			withVersionAffinityDeployment(ctx, candidate.DeploymentID))
		w := httptest.NewRecorder()
		hit, _ := h.applyEdgeRuleCache(w, request, app, &statusRecorder{ResponseWriter: w})
		return hit, w.Body.String()
	}
	for _, name := range []string{"gateway-a", "gateway-b"} {
		t.Run(name, func(t *testing.T) {
			cache := NewResponseCache()
			if err := cache.StageCachePublication(state.CacheStage{
				ID: id, AppID: app.ID, DeploymentID: candidate.DeploymentID, ExpiresAt: until, Payload: payload,
			}); err != nil {
				t.Fatal(err)
			}
			h := &Handler{responseCache: cache}
			seedCacheRule(t, h, host, rule)
			if hit, _ := serve(h, "", 100); hit {
				t.Fatal("an unrelated production promotion exposed the private stage")
			}
			if hit, _ := serve(h, id, 20); hit {
				t.Fatal("split traffic exposed the private stage")
			}
			(&PGBackend{responseCache: cache}).InvalidateResponseCacheForDeploymentChange(app.ID)
			if hit, body := serve(h, id, 100); !hit || body != "prepared pricing" {
				t.Fatalf("first eligible request didn't hit the pre-staged group: %v %q", hit, body)
			}
			if err := cache.InvalidateByAppPath(app.ID, path); err != nil {
				t.Fatal(err)
			}
			if hit, _ := serve(h, id, 100); hit {
				t.Fatal("purged stage could still serve from an older routing view")
			}
		})
	}
	t.Run("new gateway recovers only the committed group", func(t *testing.T) {
		h := &Handler{responseCache: NewResponseCache()}
		seedCacheRule(t, h, host, rule)
		reads := 0
		h.WithCacheStageLoader(func(_ context.Context, gotApp, deployment, group string, revision int64) ([]byte, error) {
			reads++
			if gotApp != app.ID || deployment != candidate.DeploymentID || group != id || revision != 42 {
				t.Errorf("unfenced stage lookup: %s %s %s %d", gotApp, deployment, group, revision)
			}
			return payload, nil
		})
		if hit, _ := serve(h, "", 100); hit || reads != 0 {
			t.Fatal("attempted a lookup without a committed stage")
		}
		request := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil)
		key := responseCacheKeyForRequest(request, app.ID, candidate.DeploymentID, &rule)
		if !h.responseCache.PutWithDeployment(key, http.StatusOK, nil, []byte("previous pricing"), until, until, until, nil, nil, candidate.DeploymentID) {
			t.Fatal("could not seed the ordinary candidate cache")
		}
		for i := 0; i < 2; i++ {
			if hit, body := serve(h, id, 100); !hit || body != "prepared pricing" || reads != 1 {
				t.Fatalf("recovery = %v %q reads=%d", hit, body, reads)
			}
		}
	})
}
