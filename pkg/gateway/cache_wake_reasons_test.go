package gateway

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestResponseCacheWakeReasonUsesFinalLookup(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		expiredLocal           bool
		sharedHit, sharedError bool
		want                   cacheWakeReason
	}{
		{name: "no copy", want: cacheWakeMissing},
		{name: "expired local copy", expiredLocal: true, want: cacheWakeExpired},
		{name: "expired local copy and unavailable shared store", expiredLocal: true, sharedError: true, want: cacheWakeStoreUnavailable},
		{name: "expired local copy but shared hit", expiredLocal: true, sharedHit: true, want: cacheWakeUnknown},
		{name: "unavailable shared store", sharedError: true, want: cacheWakeStoreUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
			now, advance := responseCacheTestClock(t, start)
			cache := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, now)
			key := responseCacheSampleKey(1)
			if tc.expiredLocal && !cache.Put(key, http.StatusOK, nil, []byte("local"), start.Add(time.Minute), start.Add(time.Minute), nil) {
				t.Fatal("could not store local response")
			}
			advance(2 * time.Minute)
			shared := &memorySharedResponseCache{entries: make(map[string]*cacheEntry)}
			if tc.sharedError {
				shared.readErr = errors.New("shared cache read failed")
			}
			if tc.sharedHit {
				writer := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, now).WithSharedStore(shared)
				if !writer.Put(key, http.StatusOK, nil, []byte("shared"), now().Add(time.Minute), now().Add(time.Minute), nil) {
					t.Fatal("could not store shared response")
				}
			}
			cache.WithSharedStore(shared)
			state, entry, reason := cache.getWithWakeReason(key, "")
			if reason != tc.want {
				t.Errorf("wake reason = %v, want %v", reason, tc.want)
			}
			if tc.sharedHit {
				if state != "fresh" || entry == nil || string(entry.body) != "shared" {
					t.Fatalf("shared hit = (%q, %v)", state, entry)
				}
			} else if state != "" || entry != nil || cache.Len() != 0 {
				t.Fatalf("unexpected cache state (%q, %v), local entries = %d", state, entry, cache.Len())
			}
		})
	}
}

func TestCacheWakeReasonsCountOnlyEligibleGETWakeAdmissions(t *testing.T) {
	m := NewMetrics()
	rec := &statusRecorder{cacheActivityAppID: "app", cacheActivityRuleID: "rule", cacheWakeReason: cacheWakeExpired}
	miss := trafficDecisionSnapshot{cache: "miss"}
	m.observeCacheRuleResponse(rec, miss, http.MethodGet)
	rec.cacheCutoverWoke = true
	m.observeCacheRuleResponse(rec, miss, http.MethodHead)
	m.observeCacheRuleResponse(rec, trafficDecisionSnapshot{cache: "bypass_authed"}, http.MethodGet)
	rec.cacheCheck = &cacheCheck{}
	m.observeCacheRuleResponse(rec, miss, http.MethodGet)
	rec.cacheCheck = nil
	for _, reason := range []cacheWakeReason{cacheWakeExpired, cacheWakeMissing, cacheWakeStoreUnavailable, cacheWakeUnknown} {
		rec.cacheWakeReason = reason
		m.observeCacheRuleResponse(rec, miss, http.MethodGet)
	}
	for label, want := range map[string]float64{
		cacheActivityRouteWake: 4, cacheActivityWakeExpired: 1,
		cacheActivityWakeMissing: 1, cacheActivityWakeStoreDown: 1,
	} {
		if got := testutil.ToFloat64(m.responseCacheRuleActivity.WithLabelValues("app", "rule", label)); got != want {
			t.Errorf("%s = %g, want %g", label, got, want)
		}
	}
}
