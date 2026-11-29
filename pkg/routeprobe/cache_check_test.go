package routeprobe

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheCheckUsesOneScopedAnonymousRequest(t *testing.T) {
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Host != "pricing.example.com" || r.Method != http.MethodGet ||
			r.RequestURI != "/api/prices%2factive?a=2&a=1" {
			t.Errorf("unexpected request %s %s%s", r.Method, r.Host, r.RequestURI)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" ||
			r.Header.Get(TokenHeader) != "" || r.Header.Get(DeploymentHeader) != "" {
			t.Error("cache check carried credentials or deployment pinning")
		}
		nonce, rule := TakeCacheCheck(r.Header)
		if nonce == "" || rule != "cache-rule" {
			t.Error("missing cache challenge")
		}
		w.Header().Set(CacheCheckProofHeader, nonce+" hit - 7")
		http.Redirect(w, r, "https://invalid.example.net/next", http.StatusFound)
	}))
	defer gateway.Close()
	target, err := url.ParseRequestURI("/api/prices%2factive?a=2&a=1")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{BaseURL: gateway.URL, AppsDomain: "apps.example.com", HTTP: &http.Client{Timeout: time.Second}}
	out, err := client.CheckCache(context.Background(), "pricing.example.com", "cache-rule", http.MethodGet, target)
	if err != nil || out.Outcome != "hit" || out.Status != http.StatusFound ||
		out.AgeSeconds == nil || *out.AgeSeconds != 7 || calls.Load() != 1 {
		t.Fatalf("cache result %+v, calls %d, error %v", out, calls.Load(), err)
	}
}

func TestCacheCheckRequiresMatchingProof(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
	resp.Header.Set("X-Faas-Cache", "hit")
	resp.Header.Set("Age", "99")
	resp.Header.Set(CacheCheckProofHeader, "wrong hit - 99")
	out := readCacheCheckProof(resp, "expected")
	if out.Outcome != "unconfirmed" || out.AgeSeconds != nil {
		t.Fatalf("trusted forged proof: %+v", out)
	}
}
