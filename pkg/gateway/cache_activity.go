package gateway

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	cacheActivityEdgeResponse  = "edge_response"
	cacheActivityOriginRequest = "origin_request"
	// Older refresh_wake samples combined automatic refreshes and publishes.
	cacheActivityRefreshWake       = "automatic_refresh_wake"
	cacheActivityPublicationWake   = "publication_wake"
	cacheActivityBypassCredentials = "bypass_credentials"
	cacheActivityBypassRequest     = "bypass_request"
	cacheActivityEligibleGET       = "eligible_get"
	cacheActivityRouteWake         = "route_wake"
	cacheActivityWakeExpired       = "route_wake_expired"
	cacheActivityWakeMissing       = "route_wake_missing"
	cacheActivityWakeStoreDown     = "route_wake_store_unavailable"
	cacheActivityWakeRefilled      = "wake_refilled"
	cacheActivityWakeRefillSkipped = "wake_refill_skipped"
	cacheActivityWakeRefillOrigin  = "wake_refill_origin"
	cacheActivityWakeRefillUsed    = "wake_refill_used"
)

var cacheActivityOutcomes = [...]string{
	cacheActivityEdgeResponse, cacheActivityOriginRequest, cacheActivityRefreshWake, cacheActivityPublicationWake,
	cacheActivityBypassCredentials, cacheActivityBypassRequest,
	cacheActivityEligibleGET, cacheActivityRouteWake, cacheActivityWakeExpired, cacheActivityWakeMissing, cacheActivityWakeStoreDown,
	cacheActivityWakeRefilled, cacheActivityWakeRefillSkipped, cacheActivityWakeRefillOrigin, cacheActivityWakeRefillUsed,
}

type cacheWakeReason uint8

const (
	cacheWakeUnknown cacheWakeReason = iota
	cacheWakeExpired
	cacheWakeMissing
	cacheWakeStoreUnavailable
)

func (r cacheWakeReason) activityOutcome() string {
	switch r {
	case cacheWakeExpired:
		return cacheActivityWakeExpired
	case cacheWakeMissing:
		return cacheActivityWakeMissing
	case cacheWakeStoreUnavailable:
		return cacheActivityWakeStoreDown
	default:
		return ""
	}
}

func (m *Metrics) recordCacheActivity(appID, ruleID, outcome string, count int64) {
	if m == nil || m.cacheActivitySeries == nil || appID == "" || ruleID == "" || count <= 0 {
		return
	}
	now := time.Now()
	admitted, _ := m.cacheActivitySeries.withRoute(appID, ruleID, now, func(keys map[routeSeriesKey]struct{}, fresh bool) {
		if fresh {
			generation := uuid.NewString()
			keys[routeSeriesKey{generation: generation}] = struct{}{}
			m.responseCacheRuleActivityCreated.WithLabelValues(appID, ruleID, generation).
				Set(float64(time.Now().UnixNano()) / float64(time.Second))
			for _, known := range cacheActivityOutcomes {
				m.responseCacheRuleActivity.WithLabelValues(appID, ruleID, known, generation)
			}
		}
		for key := range keys {
			m.responseCacheRuleActivity.WithLabelValues(appID, ruleID, outcome, key.generation).Add(float64(count))
		}
	})
	if !admitted {
		m.cacheActivityDrops.record(appID)
	}
}

type cacheActivityDrops struct {
	mu       sync.Mutex
	latest   map[string]time.Time
	limit    int
	byApp    *prometheus.GaugeVec
	overflow prometheus.Gauge
}

func newCacheActivityDrops(limit int) *cacheActivityDrops {
	return &cacheActivityDrops{
		latest: make(map[string]time.Time),
		limit:  limit,
		byApp: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_response_cache_activity_app_last_drop_timestamp_seconds",
			Help: "Unix time of the latest cache activity update rejected by this gateway's series limit, by app.",
		}, []string{"app"}),
		overflow: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_response_cache_activity_last_drop_timestamp_seconds",
			Help: "Unix time of the latest cache activity update rejected when app-specific drop tracking was full.",
		}),
	}
}

func (d *cacheActivityDrops) record(appID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, tracked := d.latest[appID]; !tracked && len(d.latest) >= d.limit {
		d.overflow.SetToCurrentTime()
		return
	}
	now := time.Now()
	d.latest[appID] = now
	d.byApp.WithLabelValues(appID).Set(float64(now.UnixNano()) / float64(time.Second))
}

func (d *cacheActivityDrops) sweep(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cutoff := now.Add(-api.RouteMetricsObservedWindow)
	for appID, last := range d.latest {
		if !last.After(cutoff) {
			d.byApp.DeleteLabelValues(appID)
			delete(d.latest, appID)
		}
	}
}

func (m *Metrics) dropCacheActivitySeries(appID string, rules map[string]map[routeSeriesKey]struct{}) {
	for ruleID, keys := range rules {
		for key := range keys {
			m.responseCacheRuleActivityCreated.DeleteLabelValues(appID, ruleID, key.generation)
			for _, outcome := range cacheActivityOutcomes {
				m.responseCacheRuleActivity.DeleteLabelValues(appID, ruleID, outcome, key.generation)
			}
		}
	}
}

func (m *Metrics) observeCacheRuleResponse(rec *statusRecorder, decision trafficDecisionSnapshot, method string) {
	if rec.cacheCheck != nil || rec.cacheActivityRuleID == "" {
		return
	}
	appID, ruleID := rec.cacheActivityAppID, rec.cacheActivityRuleID
	m.recordCacheActivity(appID, ruleID, cacheActivityOriginRequest, decision.attempts)
	if method == http.MethodGet {
		switch decision.cache {
		case "hit", "miss", "stale_while_revalidate_served", "stale_if_error_served", "stale_while_waking":
			m.recordCacheActivity(appID, ruleID, cacheActivityEligibleGET, 1)
			if rec.cacheCutoverWoke {
				m.recordCacheActivity(appID, ruleID, cacheActivityRouteWake, 1)
				if outcome := rec.cacheWakeReason.activityOutcome(); outcome != "" {
					m.recordCacheActivity(appID, ruleID, outcome, 1)
				}
			}
		}
	}
	switch decision.cache {
	case "hit", "stale_while_revalidate_served", "stale_if_error_served", "stale_while_waking":
		m.recordCacheActivity(appID, ruleID, cacheActivityEdgeResponse, 1)
	case "bypass_authed":
		m.recordCacheActivity(appID, ruleID, cacheActivityBypassCredentials, 1)
	case "bypass_uncacheable":
		m.recordCacheActivity(appID, ruleID, cacheActivityBypassRequest, 1)
	}
}

func (m *Metrics) observeCacheRuleRefresh(ctx context.Context, appID, ruleID, outcome string) {
	rec, _ := ctx.Value(responseRecorderKey{}).(*statusRecorder)
	if !isRouteProbe(ctx) && (rec == nil || rec.cacheCheck == nil) {
		m.recordCacheActivity(appID, ruleID, outcome, 1)
	}
}

var cacheCutoverOutcomes = [...]string{"eligible", "hit", "wake", cacheActivityWakeRefillOrigin}

func (m *Metrics) observeCacheCutoverResponse(rec *statusRecorder, decision trafficDecisionSnapshot) {
	if m == nil || m.cacheCutoverSeries == nil || rec.cacheActivityAppID == "" ||
		rec.cacheActivityRuleID == "" || rec.cacheCutoverDeployment == "" {
		return
	}
	switch decision.cache {
	case "hit", "miss", "stale_while_revalidate_served", "stale_if_error_served", "stale_while_waking":
	default:
		return
	}
	app, host, deployment, rule := rec.cacheActivityAppID, rec.cacheCutoverHost, rec.cacheCutoverDeployment, rec.cacheActivityRuleID
	if !m.admitCacheCutoverSeries(app, host, deployment, rule) {
		return
	}
	m.responseCacheCutover.WithLabelValues(app, deployment, host, rule, "eligible").Inc()
	if decision.cache == "hit" {
		m.responseCacheCutover.WithLabelValues(app, deployment, host, rule, "hit").Inc()
		m.responseCacheLastFreshHit.WithLabelValues(app, deployment, host, rule).SetToCurrentTime()
	}
	if rec.cacheCutoverWoke {
		m.responseCacheCutover.WithLabelValues(app, deployment, host, rule, "wake").Inc()
	}
}

func (m *Metrics) admitCacheCutoverSeries(app, host, deployment, rule string) bool {
	if m == nil || m.cacheCutoverSeries == nil {
		return false
	}
	// Bound the complete label tuple, including deployment and host. A
	// customer with many releases or aliases gets the same per-node limit.
	route := deployment + "|" + host + "|" + rule
	ok, fresh := m.cacheCutoverSeries.admit(app, routeSeriesKey{}, route, time.Now())
	if !ok {
		return false
	}
	if fresh {
		for _, outcome := range cacheCutoverOutcomes {
			m.responseCacheCutover.WithLabelValues(app, deployment, host, rule, outcome)
		}
	}
	return true
}

func (m *Metrics) dropCacheCutoverSeries(app string, routes map[string]map[routeSeriesKey]struct{}) {
	for route := range routes {
		parts := strings.SplitN(route, "|", 3)
		m.responseCacheLastFreshHit.DeleteLabelValues(app, parts[0], parts[1], parts[2])
		for _, outcome := range cacheCutoverOutcomes {
			m.responseCacheCutover.DeleteLabelValues(app, parts[0], parts[1], parts[2], outcome)
		}
	}
}
