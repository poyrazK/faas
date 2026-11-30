package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	cachePricingRule = "11111111111111111111111111111111"
	cachePlansRule   = "22222222222222222222222222222222"
	cacheReceiptID   = "8acb4147-2e44-4dee-a5f6-f8d482b199df"
	cacheRefreshURL  = "/v1/apps/shop/edge-rules/" + cachePricingRule + "/cache-refresh"
)

func runCacheRefreshCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	code := main.Run(args)
	return code, stdout.String(), stderr()
}

func cacheRefreshReceipt(state string) api.CacheRefreshReceipt {
	receipt := api.CacheRefreshReceipt{
		ID: cacheReceiptID, Host: "shop.gregale.test", Path: "/api/pricing", State: state, ExpectedReleaseID: "pricing-42",
	}
	if state == "active" {
		now := time.Now().UTC()
		receipt.ConfirmedAt = &now
	}
	return receipt
}

func TestCmdCacheRefreshVerifiesGroupAndUsesStableKey(t *testing.T) {
	const path = "/api/pricing"
	action := json.RawMessage(`{"kind":"cache","cache":{"max_age_seconds":60,"methods":["GET"]}}`)
	pricing := api.EdgeRuleResponse{ID: cachePricingRule, MatchPath: path, MatchHost: "@app", Kind: "cache", Enabled: true, Action: action}
	plans := api.EdgeRuleResponse{ID: cachePlansRule, MatchPath: "/api/plans", MatchHost: "*.gregale.test", Kind: "cache", Enabled: true, Action: action}
	customRule := pricing
	customRule.ID, customRule.MatchHost = strings.Repeat("3", 32), "custom.example.test"
	var mu sync.Mutex
	var key string
	var posts, reads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/shop":
			_ = json.NewEncoder(w).Encode(api.AppResponse{Slug: "shop", URL: "https://shop.gregale.test", CanonicalURL: "https://custom.example.test"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/shop/edge-rules":
			_ = json.NewEncoder(w).Encode([]api.EdgeRuleResponse{pricing, plans, customRule})
		case r.Method == http.MethodPost && r.URL.Path == cacheRefreshURL:
			var req api.CacheRefreshRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Host != "shop.gregale.test" || req.AllowWake ||
				req.ExpectedReleaseID != "pricing-42" || !req.RetainPrevious || !slices.Equal(req.AdditionalRuleIDs, []string{cachePlansRule}) {
				t.Errorf("publish request = %+v, %v", req, err)
			}
			gotKey := r.Header.Get("Idempotency-Key")
			if gotKey == "" || key != "" && gotKey != key {
				t.Errorf("got idempotency key %q, previous %q", gotKey, key)
			}
			key, posts = gotKey, posts+1
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(cacheRefreshReceipt("queued"))
		case r.Method == http.MethodGet && r.URL.Path == cacheRefreshURL && r.URL.Query().Get("receipt_id") == cacheReceiptID:
			reads++
			phase := "active"
			if reads == 1 {
				phase = "publishing"
			}
			_ = json.NewEncoder(w).Encode(cacheRefreshReceipt(phase))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	for range 2 {
		code, stdout, stderr := runCacheRefreshCLI(t, "--json", "edge", "cache", "refresh", "shop",
			"--path", path, "--path", plans.MatchPath, "--expect-release", "pricing-42", "--retain-previous", "--wait", "10s")
		var output struct {
			api.CacheRefreshReceipt
			RuleID string `json:"rule_id"`
		}
		if err := json.Unmarshal([]byte(stdout), &output); code != 0 || err != nil || output.ConfirmedAt == nil ||
			output.State != "active" || output.ID != cacheReceiptID || output.RuleID != cachePricingRule {
			t.Fatalf("exit %d, stdout %q, stderr %q, decode %v", code, stdout, stderr, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if posts != 2 || reads != 3 {
		t.Fatalf("posts = %d, reads = %d", posts, reads)
	}
}

func TestCmdCacheRefreshFailsOnReleaseMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != cacheRefreshURL {
			t.Errorf("unexpected path %s", r.URL)
		}
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(cacheRefreshReceipt("queued"))
			return
		}
		receipt := cacheRefreshReceipt("failed")
		receipt.FailedPath, receipt.Reason, receipt.ObservedReleaseID = "/api/plans", "release_version_mismatch", "pricing-41"
		_ = json.NewEncoder(w).Encode(receipt)
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	code, _, stderr := runCacheRefreshCLI(t, "edge", "cache", "refresh", "shop", "--rule", cachePricingRule, "--expect-release", "pricing-42")
	if code == 0 || !strings.Contains(stderr, `route "/api/plans" returned release "pricing-41", expected "pricing-42"`) {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestCmdCacheRefreshTimeoutResumesWithoutPosting(t *testing.T) {
	const idempotencyKey = "release-pipeline-42"
	var posts atomic.Int32
	var ready atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != cacheRefreshURL {
			t.Errorf("unexpected path %s", r.URL)
		}
		if r.Method == http.MethodPost {
			posts.Add(1)
			if got := r.Header.Get("Idempotency-Key"); got != idempotencyKey {
				t.Errorf("Idempotency-Key = %q", got)
			}
			_ = json.NewEncoder(w).Encode(cacheRefreshReceipt("queued"))
			return
		}
		if got := r.URL.Query().Get("receipt_id"); got != cacheReceiptID {
			t.Errorf("read receipt %q", got)
		}
		if ready.Load() {
			_ = json.NewEncoder(w).Encode(cacheRefreshReceipt("active"))
		} else {
			_ = json.NewEncoder(w).Encode(cacheRefreshReceipt("waiting_for_app"))
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	base := []string{"edge", "cache", "refresh", "shop", "--rule", cachePricingRule}
	code, stdout, stderr := runCacheRefreshCLI(t, append(slices.Clone(base), "--idempotency-key", idempotencyKey, "--wait", "100ms")...)
	if code != 124 || !strings.Contains(stdout, cacheReceiptID) || !strings.Contains(stderr, "--receipt "+cacheReceiptID) {
		t.Fatalf("timeout = %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	ready.Store(true)
	code, stdout, stderr = runCacheRefreshCLI(t, append(base, "--receipt", cacheReceiptID)...)
	if code != 0 || posts.Load() != 1 || !strings.Contains(stdout, `Release "pricing-42" confirmed`) {
		t.Fatalf("resume = %d, posts %d, stdout %q, stderr %q", code, posts.Load(), stdout, stderr)
	}
}

func TestCmdCacheRefreshRejectsAmbiguousPathBeforeSubmitting(t *testing.T) {
	first := api.EdgeRuleResponse{
		ID: cachePricingRule, Kind: "cache", Enabled: true, MatchPath: "/api/pricing", MatchHost: "@app",
		Action: json.RawMessage(`{"max_age_seconds":60}`),
	}
	second := first
	second.ID, second.MatchHost = cachePlansRule, "shop.gregale.test"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/shop/edge-rules" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]api.EdgeRuleResponse{first, second})
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	base := []string{"edge", "cache", "refresh", "shop", "--host", "shop.gregale.test", "--path", "/api/pricing"}
	code, _, stderr := runCacheRefreshCLI(t, base...)
	if code == 0 || !strings.Contains(stderr, cachePricingRule) || !strings.Contains(stderr, cachePlansRule) {
		t.Fatalf("ambiguous path exit %d, stderr %q", code, stderr)
	}
	code, _, stderr = runCacheRefreshCLI(t, append(base, "--path", "")...)
	if code == 0 || calls.Load() != 1 || !strings.Contains(stderr, "normalized exact GET path") {
		t.Fatalf("empty path exit %d, calls %d, stderr %q", code, calls.Load(), stderr)
	}
}
