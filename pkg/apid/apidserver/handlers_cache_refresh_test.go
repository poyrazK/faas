package apidserver_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCacheRefreshReceiptAndEdgeRuleVersionRoutes(t *testing.T) {
	env := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, env, "shop")
	rule, err := (*env.Store()).CreateEdgeRule(t.Context(), state.CreateEdgeRuleParams{
		AccountID: (*env.Acct()).ID, AppID: appID, Enabled: true,
		Kind: state.EdgeRuleKindCache, MatchHost: "@app", MatchPath: "/api/pricing",
		Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindCache, Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
	})
	if err != nil {
		t.Fatal(err)
	}
	base := "/v1/apps/shop/edge-rules/"
	deployRefresh := "/v1/apps/shop/deployments/3f9c1e2a-0b7d-4c55-9e1a-2d6f8b4c7e10/cache-refresh"
	refresh := base + rule.ID + "/cache-refresh"
	invalidID := "invalid"
	for _, tc := range []struct {
		method, path  string
		status        int
		body          any
		detail, allow string
	}{
		{http.MethodGet, deployRefresh, http.StatusServiceUnavailable, nil, "automatic cache refresh", ""},
		{http.MethodPost, deployRefresh, http.StatusServiceUnavailable, api.RetryDeploymentCacheRefreshRequest{ReceiptID: "ef2d5fe2-f7d1-46b7-a551-c029c1a0962c"}, "automatic cache refresh", ""},
		{http.MethodGet, refresh + "?receipt_id=invalid", http.StatusBadRequest, nil, "receipt_id must be a UUID", ""},
		{http.MethodGet, base + "versions/cache-refresh", http.StatusBadRequest, nil, "version must be a positive integer", ""},
		{http.MethodPost, refresh, http.StatusUnprocessableEntity, api.CacheRefreshRequest{ExpectedReleaseID: "pricing,42"}, "expected release ID", ""},
		{http.MethodPost, refresh, http.StatusUnprocessableEntity, api.CacheRefreshRequest{RetainPrevious: true}, "enter an expected release ID", ""},
		{http.MethodPost, refresh, http.StatusBadRequest, api.CacheRefreshRequest{UndoReceiptID: &invalidID}, "undo_receipt_id must be a UUID", ""},
		{http.MethodPost, refresh, http.StatusUnprocessableEntity, api.CacheRefreshRequest{UndoReceiptID: &invalidID, AllowWake: true}, "send only undo_receipt_id", ""},
		{http.MethodGet, base + rule.ID + "/cache-check", http.StatusMethodNotAllowed, nil, "", "POST"},
		{http.MethodPut, base + rule.ID + "/unknown", http.StatusNotFound, nil, "", ""},
	} {
		rec := env.Do(t, tc.method, tc.path, tc.body, nil)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.detail) || rec.Header().Get("Allow") != tc.allow {
			t.Errorf("%s %s: status %d, Allow %q, body %s", tc.method, tc.path, rec.Code, rec.Header().Get("Allow"), rec.Body)
		}
	}
}
