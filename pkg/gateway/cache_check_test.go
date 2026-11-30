package gateway

// adr: 20261126190000

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/routeprobe"
)

func TestCacheCheckReportsLiveOutcome(t *testing.T) {
	h, backend, _ := newTestHandler(t)
	h.WithResponseCache(NewResponseCache())
	seedCacheRule(t, h, backend.host, EdgeRuleCacheResolved{
		ID: "cache-pricing", PathGlob: "/api/pricing", MaxAgeSeconds: 60,
	})
	const nonce = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	h.WithCacheCheckVerifier(func(_ context.Context, token, _ string, host, method, uri string) (bool, error) {
		return token == nonce && host == backend.host && method == http.MethodGet && uri == "/api/pricing", nil
	})
	request := func(ruleID string, withCookie bool) []string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://"+backend.host+"/api/pricing", nil)
		req.Header.Set(routeprobe.CacheCheckHeader, nonce+" "+ruleID)
		if withCookie {
			req.Header.Set("Cookie", "session=fixture")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
			req.Header.Get(routeprobe.CacheCheckHeader) != "" {
			t.Fatalf("cache check status or header incorrect: status=%d headers=%v", rec.Code, rec.Header())
		}
		fields := strings.Fields(rec.Header().Get(routeprobe.CacheCheckProofHeader))
		if len(fields) != 4 || fields[0] != nonce {
			t.Fatalf("invalid cache check proof: %v", fields)
		}
		return fields
	}
	if fields := request("cache-pricing", false); fields[1] != "miss" {
		t.Fatalf("first request proof = %v", fields)
	}
	if fields := request("cache-pricing", false); fields[1] != "hit" || fields[3] == "-" {
		t.Fatalf("repeat request proof = %v", fields)
	}
	if fields := request("another-rule", false); fields[1] != "unconfirmed" || fields[2] != "different_rule" {
		t.Fatalf("wrong-rule proof = %v", fields)
	}
	if fields := request("cache-pricing", true); fields[1] != "bypassed" || fields[2] != "credentials" {
		t.Fatalf("credentialed request proof = %v", fields)
	}
}
