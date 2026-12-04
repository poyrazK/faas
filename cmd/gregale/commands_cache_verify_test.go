package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCmdCacheVerify(t *testing.T) {
	const pricing = "/api/pricing"
	const plans = "/api/plans"
	const receiptRuleUUID = "11111111-1111-1111-1111-111111111111"
	const settlingDetail = "The public edge may still use the previous gateway roster. Try again after it has settled."
	now := time.Now().UTC()
	age, fullFreshness, lowFreshness, expiredFreshness := int64(10), int64(30), int64(8), int64(0)
	fresh := api.CacheSavedCheckGatewayResult{
		GatewayID: "gateway-a", Responded: true, CheckedAt: now,
		Result: api.CacheInspectResult{
			State: "fresh", Tier: "local", ContentVersion: "pricing-42", AgeSeconds: &age, FreshForSeconds: &fullFreshness,
		},
	}
	stale := fresh
	stale.Result.State = "stale"
	stale.Result.FreshForSeconds = &expiredFreshness
	shortFreshness := fresh
	shortFreshness.Result.FreshForSeconds = &lowFreshness
	earlyCopy := fresh
	earlyCopy.CheckedAt = now.Add(-3 * time.Second)
	earlyFreshness := int64(2)
	earlyCopy.Result.FreshForSeconds = &earlyFreshness
	unknownFreshness := fresh
	unknownFreshness.Result.FreshForSeconds = nil
	mismatch := stale
	mismatch.Result.ContentVersion = "pricing-41"
	unversioned := fresh
	unversioned.Result.ContentVersion = ""
	missing := fresh
	missing.Result = api.CacheInspectResult{State: "missing"}
	unavailable := api.CacheSavedCheckGatewayResult{
		CheckedAt: now, Result: api.CacheInspectResult{State: "unavailable", Reason: "gateway_unavailable"},
	}
	pricingRoute := api.CacheRefreshRouteRecheckResult{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{fresh, stale}}
	plansRoute := api.CacheRefreshRouteRecheckResult{Path: plans, Gateways: []api.CacheSavedCheckGatewayResult{fresh, fresh}}
	tests := []struct {
		name           string
		ruleArg        string
		receiptRule    string
		routes         []api.CacheRefreshRouteRecheckResult
		grouped        bool
		unconfirmed    bool
		wrongHost      bool
		capacityDetail string
		exit           int
		status         string
		firstStatuses  []string
		minFreshFor    string
		minSeconds     int64
		wait           string
	}{
		{name: "single matching fresh and stale", routes: []api.CacheRefreshRouteRecheckResult{pricingRoute}, status: "verified", firstStatuses: []string{"verified", "verified"}},
		{name: "production receipt UUID", ruleArg: receiptRuleUUID, receiptRule: receiptRuleUUID, routes: []api.CacheRefreshRouteRecheckResult{pricingRoute}, status: "verified"},
		{name: "compact flag and production receipt UUID", receiptRule: receiptRuleUUID, routes: []api.CacheRefreshRouteRecheckResult{pricingRoute}, status: "verified"},
		{name: "group matching", grouped: true, routes: []api.CacheRefreshRouteRecheckResult{plansRoute, pricingRoute}, status: "verified", firstStatuses: []string{"verified", "verified"}},
		{name: "group matching from secondary rule", ruleArg: "22222222-2222-2222-2222-222222222222", receiptRule: receiptRuleUUID,
			grouped: true, routes: []api.CacheRefreshRouteRecheckResult{plansRoute, pricingRoute}, status: "verified"},
		{name: "group mismatch and timeout", grouped: true, routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{mismatch, unavailable}}, plansRoute,
		}, wait: "5s", exit: 10, status: "mismatch", firstStatuses: []string{"mismatch", "incomplete"}},
		{name: "meets freshness threshold", grouped: true, routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{fresh, fresh}}, plansRoute,
		}, minFreshFor: "30s", minSeconds: 30, status: "verified", firstStatuses: []string{"verified", "verified"}},
		{name: "early observation expires before grouped recheck ends", grouped: true, routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{earlyCopy, fresh}}, plansRoute,
		}, minFreshFor: "2s", minSeconds: 2, exit: 12, status: "freshness_failed", firstStatuses: []string{"freshness_failed", "verified"}},
		{name: "stale matching version with threshold", routes: []api.CacheRefreshRouteRecheckResult{pricingRoute},
			minFreshFor: "30s", minSeconds: 30, exit: 12, status: "freshness_failed", firstStatuses: []string{"verified", "freshness_failed"}},
		{name: "low freshness and unavailable gateway", grouped: true, routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{shortFreshness, unavailable}}, plansRoute,
		}, minFreshFor: "30s", minSeconds: 30, wait: "5s", exit: 12, status: "freshness_failed", firstStatuses: []string{"freshness_failed", "incomplete"}},
		{name: "missing freshness metadata", routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{fresh, unknownFreshness, unavailable}},
		}, minFreshFor: "30s", minSeconds: 30, wait: "5s", exit: 11, status: "incomplete", firstStatuses: []string{"verified", "incomplete", "incomplete"}},
		{name: "version mismatch and insufficient freshness", routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{shortFreshness, mismatch}},
		}, minFreshFor: "30s", minSeconds: 30, exit: 10, status: "mismatch", firstStatuses: []string{"freshness_failed", "mismatch"}},
		{name: "fractional freshness threshold rounds up", routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{fresh}},
		}, minFreshFor: "30.5s", minSeconds: 31, exit: 12, status: "freshness_failed", firstStatuses: []string{"freshness_failed"}},
		{name: "incomplete observations", routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{fresh, unversioned, missing, unavailable}},
		}, exit: 11, status: "incomplete", firstStatuses: []string{"verified", "incomplete", "incomplete", "incomplete"}},
		{name: "group partial", grouped: true, routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Detail: "Cache rule is disabled."}, plansRoute,
		}, wait: "5s", exit: 11, status: "incomplete"},
		{name: "truncated gateway roster", grouped: true, routes: []api.CacheRefreshRouteRecheckResult{
			{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{fresh}}, plansRoute,
		}, exit: 11, status: "incomplete", firstStatuses: []string{"verified"}},
		{name: "missing receipt route", grouped: true, routes: []api.CacheRefreshRouteRecheckResult{pricingRoute}, exit: 11, status: "incomplete"},
		{name: "duplicate receipt route", grouped: true, routes: []api.CacheRefreshRouteRecheckResult{pricingRoute, pricingRoute}, exit: 11, status: "incomplete"},
		{name: "other hostname", wrongHost: true, routes: []api.CacheRefreshRouteRecheckResult{pricingRoute}, exit: 11, status: "incomplete"},
		{name: "receipt still pending", unconfirmed: true, exit: 11, status: "incomplete"},
		{name: "no serving gateways", capacityDetail: "serving cache gateways", exit: 11, status: "incomplete"},
		{name: "gateway roster settling", capacityDetail: settlingDetail, exit: 11, status: "incomplete"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var reads, probes atomic.Int32
			receipt := cacheRefreshReceipt("active")
			receipt.RuleID = cachePricingRule
			if tt.receiptRule != "" {
				receipt.RuleID = tt.receiptRule
			}
			ruleArg := tt.ruleArg
			if ruleArg == "" {
				ruleArg = cachePricingRule
			}
			refreshURL := "/v1/apps/shop/edge-rules/" + ruleArg + "/cache-refresh"
			if tt.unconfirmed {
				receipt.State, receipt.ConfirmedAt = "publishing", nil
			}
			suffix := "/recheck"
			if tt.grouped {
				receipt.Paths = []string{pricing, plans}
				suffix = "/recheck-all"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("expected authenticated cache verification")
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == refreshURL && r.URL.Query().Get("receipt_id") == cacheReceiptID:
					reads.Add(1)
					_ = json.NewEncoder(w).Encode(receipt)
				case r.Method == http.MethodPost && r.URL.Path == refreshURL+"/"+cacheReceiptID+suffix:
					probes.Add(1)
					if tt.unconfirmed {
						t.Error("rechecked an unconfirmed receipt")
						http.NotFound(w, r)
						return
					}
					if r.Header.Get("Idempotency-Key") != "" {
						t.Error("metadata recheck sent an idempotency key")
					}
					if tt.grouped {
						if body, err := io.ReadAll(r.Body); err != nil || len(body) != 0 {
							t.Errorf("group recheck body = %q, err %v", body, err)
						}
						_ = json.NewEncoder(w).Encode(api.CacheRefreshGroupRecheckResult{
							ReceiptID: receipt.ID, Host: receipt.Host, ExpectedContentVersion: receipt.ExpectedReleaseID, CheckedAt: now,
							Routes: tt.routes,
						})
						return
					}
					var req api.CacheRefreshRecheckRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path != pricing {
						t.Errorf("single recheck request = %+v, err %v", req, err)
					}
					if tt.capacityDetail != "" {
						api.WriteProblem(w, api.ErrCapacity(tt.capacityDetail))
						return
					}
					host := receipt.Host
					if tt.wrongHost {
						host = "other.gregale.test"
					}
					_ = json.NewEncoder(w).Encode(api.CacheRefreshRecheckResult{
						ReceiptID: receipt.ID, Host: host, ExpectedContentVersion: receipt.ExpectedReleaseID, CheckedAt: now,
						Path: tt.routes[0].Path, Gateways: tt.routes[0].Gateways,
					})
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "test-token")

			args := []string{"edge", "cache", "verify", "shop", "--rule", ruleArg, "--receipt", cacheReceiptID}
			if tt.minFreshFor != "" {
				args = append(args, "--min-fresh-for", tt.minFreshFor)
			}
			if tt.wait != "" {
				args = append(args, "--wait", tt.wait)
			}
			code, stdout, stderr := runCacheRefreshCLI(t, append(args, "--json")...)
			var output struct {
				Status     string `json:"status"`
				RuleID     string `json:"rule_id"`
				ReceiptID  string `json:"receipt_id"`
				Host       string `json:"host"`
				Expected   string `json:"expected_content_version"`
				MinSeconds int64  `json:"min_fresh_for_seconds"`
				Attempts   int32  `json:"attempts"`
				TimedOut   bool   `json:"timed_out"`
				Detail     string `json:"detail"`
				Routes     []struct {
					Path     string `json:"path"`
					Status   string `json:"status"`
					Gateways []struct {
						GatewayID string                 `json:"gateway_id"`
						Status    string                 `json:"status"`
						Result    api.CacheInspectResult `json:"result"`
					} `json:"gateways"`
				} `json:"routes"`
			}
			if err := json.Unmarshal([]byte(stdout), &output); err != nil || code != tt.exit || output.Status != tt.status ||
				output.RuleID != ruleArg || output.ReceiptID != receipt.ID || output.Host != receipt.Host ||
				output.Expected != receipt.ExpectedReleaseID || output.MinSeconds != tt.minSeconds {
				t.Fatalf("exit %d, stdout %q, stderr %q, decode %v", code, stdout, stderr, err)
			}
			if tt.capacityDetail != "" && output.Detail != tt.capacityDetail {
				t.Fatalf("capacity detail = %q, want %q", output.Detail, tt.capacityDetail)
			}
			if tt.firstStatuses != nil {
				if len(output.Routes) == 0 || output.Routes[0].Path != tt.routes[0].Path || len(output.Routes[0].Gateways) != len(tt.firstStatuses) {
					t.Fatalf("unexpected routes in %s", stdout)
				}
				for i, want := range tt.firstStatuses {
					got := output.Routes[0].Gateways[i]
					wantGateway := tt.routes[0].Gateways[i]
					wantResult := wantGateway.Result
					if got.GatewayID != wantGateway.GatewayID {
						t.Errorf("gateway %d identifier = %q, want %q", i, got.GatewayID, wantGateway.GatewayID)
					}
					if got.Status != want || got.Result.ContentVersion != wantResult.ContentVersion {
						t.Errorf("gateway %d = %+v, want status %q and version %q", i, got, want, wantResult.ContentVersion)
					}
					if wantResult.FreshForSeconds != nil && (got.Result.FreshForSeconds == nil || *got.Result.FreshForSeconds != *wantResult.FreshForSeconds) {
						t.Errorf("gateway %d did not report its observed %ds of freshness", i, *wantResult.FreshForSeconds)
					}
				}
				if output.Routes[0].Status != tt.status {
					t.Errorf("first route status = %q, want %q", output.Routes[0].Status, tt.status)
				}
			}
			wantProbes := int32(1)
			if tt.unconfirmed {
				wantProbes = 0
			}
			if reads.Load() != 1 || probes.Load() != wantProbes || output.Attempts != wantProbes || output.TimedOut {
				t.Fatalf("receipt reads = %d, probes = %d, report = %s", reads.Load(), probes.Load(), stdout)
			}
			if tt.capacityDetail == settlingDetail {
				code, stdout, stderr := runCacheRefreshCLI(t, args...)
				if code != tt.exit || !strings.Contains(stdout, settlingDetail) {
					t.Fatalf("text exit %d, stdout %q, stderr %q", code, stdout, stderr)
				}
			}
		})
	}
}

func TestCmdCacheVerifyWait(t *testing.T) {
	const pricing = "/api/pricing"
	const plans = "/api/plans"
	now := time.Now().UTC()
	fresh := api.CacheSavedCheckGatewayResult{
		CheckedAt: now, Responded: true,
		Result: api.CacheInspectResult{State: "fresh", Tier: "local", ContentVersion: "pricing-42"},
	}
	unavailable := api.CacheSavedCheckGatewayResult{
		CheckedAt: now, Result: api.CacheInspectResult{State: "unavailable", Reason: "gateway_unavailable"},
	}
	pricingOK := api.CacheRefreshRouteRecheckResult{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{fresh}}
	pricingUnavailable := api.CacheRefreshRouteRecheckResult{Path: pricing, Gateways: []api.CacheSavedCheckGatewayResult{unavailable}}
	plansOK := api.CacheRefreshRouteRecheckResult{Path: plans, Gateways: []api.CacheSavedCheckGatewayResult{fresh}}
	plansUnavailable := api.CacheRefreshRouteRecheckResult{Path: plans, Gateways: []api.CacheSavedCheckGatewayResult{unavailable}}

	tests := []struct {
		name       string
		wait       string
		samples    [][]api.CacheRefreshRouteRecheckResult
		capacity   bool
		httpStatus int
		retryAfter time.Duration
		timedOut   bool
		wantExit   int
		wantStatus string
	}{
		{
			name: "requires one complete sample",
			wait: "12s",
			samples: [][]api.CacheRefreshRouteRecheckResult{
				{pricingOK, plansUnavailable},
				{pricingUnavailable, plansOK},
				{pricingOK, plansOK},
			},
			wantStatus: "verified",
		},
		{
			name: "retries gateway discovery",
			wait: "8s",
			samples: [][]api.CacheRefreshRouteRecheckResult{
				{
					{Path: pricing, Detail: api.CacheRefreshGatewayDiscoveryDetail},
					{Path: plans, Detail: api.CacheRefreshGatewayDiscoveryDetail},
				},
				{pricingOK, plansOK},
			},
			wantStatus: "verified",
		},
		{
			name: "retries temporary route validation",
			wait: "8s",
			samples: [][]api.CacheRefreshRouteRecheckResult{
				{pricingOK, {Path: plans, Detail: "hostname verification", Retryable: true}},
				{pricingOK, plansOK},
			},
			wantStatus: "verified",
		},
		{
			name: "retries a capacity error",
			wait: "8s",
			samples: [][]api.CacheRefreshRouteRecheckResult{
				nil,
				{pricingOK, plansOK},
			},
			capacity: true, wantStatus: "verified",
		},
		{
			name: "retries a transient HTTP error",
			wait: "8s",
			samples: [][]api.CacheRefreshRouteRecheckResult{
				nil,
				{pricingOK, plansOK},
			},
			httpStatus: http.StatusBadGateway, wantStatus: "verified",
		},
		{
			name: "honors the upstream retry delay",
			wait: "8s",
			samples: [][]api.CacheRefreshRouteRecheckResult{
				nil,
				{pricingOK, plansOK},
			},
			httpStatus: http.StatusServiceUnavailable, retryAfter: 3 * time.Second, wantStatus: "verified",
		},
		{
			name: "deadline keeps the last gateway observations",
			wait: "3s",
			samples: [][]api.CacheRefreshRouteRecheckResult{
				{pricingOK, plansUnavailable},
				nil,
			},
			timedOut: true, wantExit: 11, wantStatus: "incomplete",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var reads, probes atomic.Int32
			var retryAllowedAt atomic.Int64
			receipt := cacheRefreshReceipt("active")
			receipt.Paths = []string{pricing, plans}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == cacheRefreshURL && r.URL.Query().Get("receipt_id") == cacheReceiptID:
					reads.Add(1)
					_ = json.NewEncoder(w).Encode(receipt)
				case r.Method == http.MethodPost && r.URL.Path == cacheRefreshURL+"/"+cacheReceiptID+"/recheck-all":
					if body, err := io.ReadAll(r.Body); err != nil || len(body) != 0 {
						t.Errorf("group recheck body = %q, err %v", body, err)
					}
					attempt := int(probes.Add(1))
					if time.Now().UnixNano() < retryAllowedAt.Load() {
						t.Error("recheck retried before Retry-After elapsed")
					}
					if attempt > len(tt.samples) {
						t.Errorf("unexpected attempt %d", attempt)
						http.NotFound(w, r)
						return
					}
					routes := tt.samples[attempt-1]
					if routes == nil {
						switch {
						case tt.capacity:
							api.WriteProblem(w, api.ErrCapacity("serving cache gateways"))
						case tt.httpStatus != 0:
							if tt.retryAfter > 0 {
								retryAllowedAt.Store(time.Now().Add(tt.retryAfter).UnixNano())
								w.Header().Set("Retry-After", strconv.FormatInt(int64(tt.retryAfter/time.Second), 10))
							}
							http.Error(w, "upstream restarting", tt.httpStatus)
						default:
							select {
							case <-r.Context().Done():
							case <-time.After(5 * time.Second):
								t.Error("the in-flight recheck was not canceled by the wait deadline")
							}
						}
						return
					}
					_ = json.NewEncoder(w).Encode(api.CacheRefreshGroupRecheckResult{
						ReceiptID: receipt.ID, Host: receipt.Host, ExpectedContentVersion: receipt.ExpectedReleaseID,
						CheckedAt: now.Add(time.Duration(attempt) * time.Second), Routes: routes,
					})
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "test-token")

			code, stdout, stderr := runCacheRefreshCLI(t, "edge", "cache", "verify", "shop",
				"--rule", cachePricingRule, "--receipt", cacheReceiptID, "--wait", tt.wait, "--json")
			var output struct {
				Status    string                               `json:"status"`
				Attempts  int                                  `json:"attempts"`
				TimedOut  bool                                 `json:"timed_out"`
				CheckedAt time.Time                            `json:"checked_at"`
				Routes    []api.CacheRefreshRouteRecheckResult `json:"routes"`
			}
			wantAttempt := len(tt.samples)
			lastSample := wantAttempt
			if tt.timedOut {
				lastSample--
			}
			if err := json.Unmarshal([]byte(stdout), &output); err != nil || code != tt.wantExit ||
				output.Status != tt.wantStatus || output.Attempts != wantAttempt || output.TimedOut != tt.timedOut ||
				!output.CheckedAt.Equal(now.Add(time.Duration(lastSample)*time.Second)) ||
				len(output.Routes) != 2 || len(output.Routes[1].Gateways) != 1 ||
				output.Routes[1].Gateways[0].Responded == tt.timedOut ||
				reads.Load() != 1 || int(probes.Load()) != wantAttempt {
				t.Fatalf("exit %d, stdout %q, stderr %q, decode %v", code, stdout, stderr, err)
			}
		})
	}
}

func TestCmdCacheVerifyRejectsNegativeWait(t *testing.T) {
	code, stdout, stderr := runCacheRefreshCLI(t, "edge", "cache", "verify", "shop",
		"--rule", cachePricingRule, "--receipt", cacheReceiptID, "--wait", "-1s")
	if code == 0 || stdout != "" || !strings.Contains(stderr, "--wait must be a nonnegative duration") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestCmdCacheVerifyRequiresPositiveFreshness(t *testing.T) {
	for _, value := range []string{"0s", "-1s"} {
		t.Run(value, func(t *testing.T) {
			code, stdout, stderr := runCacheRefreshCLI(t, "edge", "cache", "verify", "shop",
				"--rule", cachePricingRule, "--receipt", cacheReceiptID, "--min-fresh-for", value)
			if code == 0 || stdout != "" || !strings.Contains(stderr, "--min-fresh-for must be a positive duration") {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
		})
	}
}

func TestCmdCacheVerifyRequiresRuleAndReceipt(t *testing.T) {
	code, stdout, stderr := runCacheRefreshCLI(t, "edge", "cache", "verify", "shop", "--rule", cachePricingRule)
	if code == 0 || stdout != "" || !strings.Contains(stderr, "--receipt must be a receipt UUID") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}
