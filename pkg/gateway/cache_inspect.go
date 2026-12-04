package gateway

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// InspectResponseCache observes the default anonymous GET variant on one
// gateway. It never invokes the request dispatcher or calls an origin.
func (h *Handler) InspectResponseCache(ctx context.Context, slug string, input api.CacheInspectControlRequest) api.CacheInspectControlResponse {
	if h.backend == nil || h.responseCache == nil || h.edgeRules == nil {
		return cacheInspectionUnavailable("gateway_unavailable")
	}
	target, err := api.ParseCacheCheckPath(input.Path, http.MethodGet)
	host := input.Host
	appHost, sidecar := SplitHostSelectorUnder(host, h.appsSuffix, h.selectorSuffixes)
	if err != nil || host == "" || hostname(host) != host || strings.ContainsAny(host, "/*\\?#") || appHost != host || sidecar != "" {
		return cacheInspectionUnavailable("request_policy")
	}
	r := (&http.Request{
		Method: http.MethodGet, Host: host, URL: target, RequestURI: input.Path, Header: make(http.Header),
	}).WithContext(ctx)
	r.Header.Set("X-Forwarded-Proto", "https")
	normalizeRequestPath(r)
	r = r.WithContext(WithEdgeRuleMatchContext(ctx, NewEdgeRuleMatchContext(r, nil, nil, nil)))
	return h.inspectResponseCacheRequest(r, slug, input)
}

func (h *Handler) inspectResponseCacheRequest(r *http.Request, slug string, input api.CacheInspectControlRequest) api.CacheInspectControlResponse {
	host := r.Host
	sink := &cacheRefreshSink{header: make(http.Header)}
	if h.pinHostTrafficPolicy(sink, r, host) {
		return cacheInspectionUnavailable("gateway_unavailable")
	}
	app, found, err := h.lookupAppPolicy(r, host)
	if err != nil {
		return cacheInspectionUnavailable("gateway_unavailable")
	}
	if !found || app.ID != input.AppID || app.Slug != slug {
		return cacheInspectionUnavailable("routing_unavailable")
	}
	if !cacheInspectionPublicApp(app) {
		return cacheInspectionUnavailable("request_policy")
	}
	if h.pinAppTrafficPolicy(sink, r, &app) {
		return cacheInspectionUnavailable("gateway_unavailable")
	}
	if !cacheInspectionPublicApp(app) {
		return cacheInspectionUnavailable("request_policy")
	}
	ctx := WithEdgeRuleScope(r.Context(), app)
	r = r.WithContext(ctx)
	if h.cacheInspectionBlocked(r) {
		return cacheInspectionUnavailable("request_policy")
	}
	rule := h.edgeRules.MatchCache(ctx, host, r.URL.Path, http.MethodGet)
	if rule == nil || rule.ID != input.RuleID || rule.Methods != nil && !rule.Methods[http.MethodGet] {
		return cacheInspectionUnavailable("rule_mismatch")
	}
	if rule.DataAPIPublicRead && !dataAPIAllowsCacheLookup(r.Header) {
		return cacheInspectionUnavailable("request_policy")
	}
	routing, deployment, err := h.cacheInspectionRouting(r, app)
	if err != nil {
		return cacheInspectionUnavailable("gateway_unavailable")
	}
	if deployment == "" {
		return cacheInspectionUnavailable("routing_unavailable")
	}
	key := responseCacheKeyForRequest(r, app.ID, deployment, rule)
	return h.responseCache.inspect(ctx, key, host, routing)
}

func cacheInspectionPublicApp(app App) bool {
	return !app.IsPreview && app.PinnedDeploymentID == "" && !app.EnvironmentNotReady &&
		!app.SecurityQuarantined && !app.MaintenanceMode && !app.AccountAbuseHeld &&
		app.AccountStatus != "suspended" && app.AccountStatus != "deleted_pending" &&
		!app.RequireAuthn && app.PublicAuth.Mode == publicAuthModeOpen &&
		app.ConsumerAuthMode != "required" && !app.PlatformTenantRequired &&
		state.IsProductionRoutingScope(app.Scope)
}

func (h *Handler) cacheInspectionBlocked(r *http.Request) bool {
	ctx, host, path, method := r.Context(), r.Host, r.URL.Path, r.Method
	rules := h.edgeRules
	headers := rules.MatchHeaders(ctx, host, path, method)
	return forkRequested(r) || rules.MatchRoute(ctx, host, path, method) != nil ||
		rules.MatchRedirect(ctx, host, path, method) != nil || rules.MatchRewrite(ctx, host, path, method) != nil ||
		(headers != nil && len(headers.RequestHeaders) > 0) || rules.MatchMaintenance(ctx, host, path, method) != nil ||
		rules.MatchJWT(ctx, host, path, method) != nil || rules.MatchIP(ctx, host, path, method) != nil ||
		rules.MatchGeo(ctx, host, path, method) != nil || rules.MatchRespond(ctx, host, path, method) != nil ||
		h.matchAsyncRoute(r, "") != nil
}

func (h *Handler) cacheInspectionRouting(r *http.Request, app App) (PublicRoutingSnapshot, string, error) {
	if h.publicRoutingPolicy == nil {
		return PublicRoutingSnapshot{}, "", nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.TrafficPublicRoutingColdReadTimeout)
	defer cancel()
	inputs := publicRoutingInputs(r, app, "", "", false)
	routing, err := h.publicRoutingPolicy(ctx, app, inputs)
	if err != nil {
		return PublicRoutingSnapshot{}, "", err
	}
	if err := ctx.Err(); err != nil {
		return PublicRoutingSnapshot{}, "", err
	}
	if validatePublicRoutingSnapshot(routing, app, inputs) != nil ||
		!state.IsProductionRoutingScope(routing.Scope) || routing.ReleaseVerdict == "gone" || routing.ReleaseVerdict == "conflict" {
		return PublicRoutingSnapshot{}, "", nil
	}
	if routing.ReleaseDeploymentID != "" {
		if routing.ReleaseExclusive {
			return routing, routing.ReleaseDeploymentID, nil
		}
		return PublicRoutingSnapshot{}, "", nil
	}
	if len(routing.Weights) == 1 && routing.Weights[0].TrafficPercent == 100 {
		return routing, routing.Weights[0].ID, nil
	}
	return PublicRoutingSnapshot{}, "", nil
}

func (c *ResponseCache) inspect(ctx context.Context, key CacheKey, host string, routing PublicRoutingSnapshot) api.CacheInspectControlResponse {
	c.fillMu.RLock()
	generation := c.generation
	readKey := c.cachePublicationReadKey(key, host)
	c.fillMu.RUnlock()

	var result api.CacheInspectControlResponse
	var present bool
	if routing.CacheStageID != "" && routing.CacheStageRevision > 0 {
		entry, stageGeneration, known := c.stagedCacheEntry(key, host, routing.CacheStageID, routing.CacheStageRevision)
		if stageGeneration != generation {
			return cacheInspectionUnavailable("cache_changed")
		}
		result, present = c.inspectedEntry(entry, host, "local")
		if !present && !known {
			// Live traffic can recover the committed stage before trying the
			// ordinary cache. Its response remains unknown to inspection.
			return cacheInspectionUnavailable("prepared_cache_unavailable")
		}
	}

	tier := "local"
	if !present {
		c.mu.Lock()
		var entry *cacheEntry
		if stored := c.data[readKey.String()]; stored != nil {
			entry = stored.Value.(*cacheEntry)
		}
		c.mu.Unlock()
		result, present = c.inspectedEntry(entry, host, tier)
	}
	if !present && c.shared != nil {
		tier = "shared"
		var entry *cacheEntry
		var err error
		if store, ok := c.shared.(interface {
			GetContext(context.Context, CacheKey) (*cacheEntry, error)
		}); ok {
			entry, err = store.GetContext(ctx, readKey)
		} else {
			entry, err = c.shared.Get(readKey)
		}
		if err != nil || ctx.Err() != nil {
			return cacheInspectionUnavailable("shared_cache_unavailable")
		}
		result, present = c.inspectedEntry(entry, host, tier)
	}
	c.fillMu.RLock()
	unchanged := c.generation == generation
	c.fillMu.RUnlock()
	if !unchanged {
		return cacheInspectionUnavailable("cache_changed")
	}
	if present {
		return result
	}
	return api.CacheInspectControlResponse{Result: api.CacheInspectResult{State: "missing", Tier: tier}}
}

func (c *ResponseCache) inspectedEntry(entry *cacheEntry, host, tier string) (api.CacheInspectControlResponse, bool) {
	outcome := c.classify(entry)
	if outcome == "" || entry.productionHost != "" && entry.productionHost != host {
		return api.CacheInspectControlResponse{}, false
	}
	header := http.Header(entry.header)
	if responseForbidsSharedCaching(header) {
		return cacheInspectionUnavailable("request_policy"), true
	}
	age := c.ageSeconds(entry)
	freshFor := max(int64(0), int64(entry.freshUntil.Sub(c.now())/time.Second))
	state := "stale"
	if outcome == "fresh" {
		state = "fresh"
	}
	usableUntil := entry.freshUntil
	if entry.staleUntil.After(usableUntil) {
		usableUntil = entry.staleUntil
	}
	return api.CacheInspectControlResponse{
		Result: api.CacheInspectResult{
			State: state, Tier: tier, AgeSeconds: &age, FreshForSeconds: &freshFor,
			ContentVersion: cacheContentVersion(header.Values(api.CacheRefreshReleaseHeader)),
		},
		FreshUntil:  entry.freshUntil,
		UsableUntil: usableUntil,
	}, true
}

func cacheInspectionUnavailable(reason string) api.CacheInspectControlResponse {
	return api.CacheInspectControlResponse{Result: api.CacheInspectResult{State: "unavailable", Reason: reason}}
}
