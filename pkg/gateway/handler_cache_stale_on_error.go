package gateway

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
)

// cacheRuleContextKey is the unexported context-key type the
// kind=cache applier uses to stash the matched rule on the
// request ctx, so the wake-failure branch further down in
// ServeHTTP can attempt a stale-on-error serve without
// re-running the matcher.
//
// ADR-122 §Decision: keep the cache-rule lookup count to ONE per
// request. The applier runs the matcher once at the top of
// ServeHTTP; the wake-failure wrapper consults the same matched
// rule via ctx, not via a second MatchCache call. A second
// MatchCache would be safe (the matcher is idempotent) but
// wasteful, and the bug class we're defending against here is
// "two requests for the same path produce different rule
// matches between the cache consult and the wake-failure
// consult" — using the same rule snapshot across both is
// strictly safer.
type cacheRuleContextKey struct{}

// cacheRuleSnapshot is the per-request bundle the wake-failure
// branch needs to attempt a stale-on-error serve. It captures
// the matched rule + the cache key components that were
// resolved at the top of ServeHTTP.
type cacheRuleSnapshot struct {
	Rule *EdgeRuleCacheResolved
	CacheKey
}

// withCacheRuleContext stashes the snapshot on ctx.
func withCacheRuleContext(ctx context.Context, rule *EdgeRuleCacheResolved, appID, method, path, query string, varyHash [32]byte) context.Context {
	return withCacheRuleContextForDeployment(ctx, rule, appID, "", method, path, query, varyHash)
}

func withCacheRuleContextForDeployment(ctx context.Context, rule *EdgeRuleCacheResolved, appID, deploymentID, method, path, query string, varyHash [32]byte) context.Context {
	if rule == nil {
		return ctx
	}
	return withCacheKeyContext(ctx, rule, CacheKey{
		AppID: appID, DeploymentID: deploymentID, RuleID: rule.ID, Method: method,
		NormalizedPath: path, Query: query, VaryHash: varyHash,
	})
}

func withCacheKeyContext(ctx context.Context, rule *EdgeRuleCacheResolved, key CacheKey) context.Context {
	if rule == nil {
		return ctx
	}
	return context.WithValue(ctx, cacheRuleContextKey{}, &cacheRuleSnapshot{
		Rule: rule, CacheKey: key,
	})
}

// cacheRuleFromContext returns the snapshot or nil if no rule
// was matched on this request.
func cacheRuleFromContext(ctx context.Context) *cacheRuleSnapshot {
	v, _ := ctx.Value(cacheRuleContextKey{}).(*cacheRuleSnapshot)
	return v
}

// tryServeStaleWhileWaking serves an eligible stale response to a request
// that arrives while another request is already driving the app's wake gate.
// The wake leader continues to the newly ready instance and its cache writer
// refreshes this route; followers get a bounded stale response instead of
// waiting behind the restore.
func (h *Handler) tryServeStaleWhileWaking(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder) (bool, string) {
	if h == nil || h.gate == nil || !h.gate.Inflight(app.ID) {
		return false, ""
	}
	return h.serveStaleWhileWaking(w, r, app, rec)
}

// tryServeStaleAndStartWake handles the first request to a parked app. It
// serves the stale entry immediately, then starts a detached wake and cache
// refresh so the request never waits on the restore.
func (h *Handler) tryServeStaleAndStartWake(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder, rule *EdgeRuleCacheResolved) (bool, string) {
	served, outcome := h.serveStaleWhileWaking(w, r, app, rec)
	if !served {
		return false, ""
	}
	h.startStaleWhileWakingRefresh(r, app, rule)
	return true, outcome
}

// serveStaleWhileWaking replays an eligible stale cache entry. The caller
// decides whether a wake is already in flight or is about to be started.
func (h *Handler) serveStaleWhileWaking(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder) (bool, string) {
	if h == nil || h.responseCache == nil {
		return false, ""
	}
	if h.authorizedDeploymentSmoke(r, app) {
		return false, ""
	}
	snap := cacheRuleFromContext(r.Context())
	if snap == nil || snap.Rule == nil || snap.Rule.StaleIfErrorSeconds <= 0 {
		return false, ""
	}
	if hasCacheCredentials(r) {
		return false, ""
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		return false, ""
	}
	key := snap.CacheKey
	outcome, entry := h.responseCache.Get(key)
	if outcome != "stale_if_error_eligible" || entry == nil || responseForbidsSharedCaching(http.Header(entry.header)) {
		return false, ""
	}
	for k, vs := range entry.header {
		if isHopByHopHeader(k) || cachedHeaderSuperseded(w, k) {
			continue
		}
		for _, v := range vs {
			if isCachedRouteLifecycleHeader(k, v) {
				continue
			}
			w.Header().Add(k, v)
		}
	}
	w.Header().Set("X-Faas-Cache", "stale-while-waking")
	recordTrafficCache(r.Context(), "stale_while_waking")
	w.Header().Set("Age", strconv.FormatInt(h.responseCache.ageSeconds(entry), 10))
	w.Header().Add("Warning", `110 - "Response is Stale"`)
	w.Header().Set("X-From-Cache", "stale")
	w.Header().Set("Content-Length", strconvItoa(len(entry.body)))
	h.applyCachedRouteLifecycle(w, r, app, entry)
	w.WriteHeader(entry.statusCode)
	_, _ = w.Write(entry.body)
	rec.status = entry.statusCode
	rec.Bytes = int64(len(entry.body))
	h.recordEdgeEgress(r, app, len(entry.body))
	if h.metrics != nil {
		h.metrics.cacheStaleWhileWaking.WithLabelValues(app.ID).Inc()
	}
	h.observe(r, entry.statusCode, app.ID, string(app.Plan), false, Target{})
	return true, "stale_while_waking"
}

func (h *Handler) startStaleWhileWakingRefresh(r *http.Request, app App, rule *EdgeRuleCacheResolved) {
	if h == nil || h.backend == nil || h.responseCache == nil || rule == nil {
		return
	}
	snap := cacheRuleFromContext(r.Context())
	if snap == nil {
		return
	}
	key := snap.CacheKey
	h.startCacheRefresh(r, app, rule, key)
}

// startCacheRefresh coalesces refreshes by the complete cache key. It works
// for both the cold-app stale-while-waking path and general
// stale-while-revalidate hits against a warm app.
func (h *Handler) startCacheRefresh(r *http.Request, app App, rule *EdgeRuleCacheResolved, key CacheKey) {
	if h == nil || h.backend == nil || h.responseCache == nil || rule == nil || r == nil {
		return
	}
	if h.authorizedDeploymentSmoke(r, app) {
		return
	}
	refreshKey := key.String()
	if _, inFlight := h.cacheRefreshing.LoadOrStore(refreshKey, struct{}{}); inFlight {
		return
	}
	detached := withoutTrafficDecision(context.WithoutCancel(withResponseCacheFill(r.Context(), h.responseCache)))
	request := r.Clone(detached)
	request.Body = http.NoBody
	go func(ctx context.Context) {
		defer h.cacheRefreshing.Delete(refreshKey)
		_, _, _ = h.cacheRefresh.Do(refreshKey, func() (any, error) {
			ctx, cancel := context.WithTimeout(ctx, time.Duration(api.WakeQueueTTLSeconds)*time.Second)
			defer cancel()
			if !rule.RefreshOnlyWhenAwake {
				wakeID, err := h.wakeForCacheRefresh(ctx, app)
				if err != nil {
					return nil, err
				}
				if wakeID != "" {
					h.observeCacheRefresh(app.ID, "wake")
					h.metrics.observeCacheRuleRefresh(ctx, app.ID, rule.ID, cacheActivityRefreshWake)
				}
			}
			h.refreshCacheFromWarmTarget(ctx, request, app, rule, key)
			return nil, nil
		})
	}(detached)
}

func (h *Handler) wakeForCacheRefresh(ctx context.Context, app App) (string, error) {
	if routing, pinned := publicRoutingSnapshot(ctx); pinned {
		if pickPublicDeployment(h.backend, app.ID, routing.SelectedDeploymentID, "").OK {
			return "", nil
		}
		maximum := h.publicRoutingWakeMaximum(app, routing)
		wakeID, _, _, err := h.wakeDeployment(ctx, app, routing.SelectedDeploymentID, routing.admissionScope(), sched.TriggerGateway, maximum)
		return wakeID, err
	}
	if h.backend.HealthyCount(app.ID) > 0 {
		return "", nil
	}
	limits, _ := api.LimitsFor(app.Plan)
	_, wakeID, _, err := h.ensureCapacity(ctx, app.ID, app.AccountID, app.Scope, limits.MaxConcurrency, app.Plan, app.AutoscaleTargetRPS, sched.TriggerGateway, concurrencyConfigForApp(app))
	return wakeID, err
}

func (h *Handler) observeCacheRefresh(appID, outcome string) {
	if h.metrics != nil {
		h.metrics.responseCacheRefresh.WithLabelValues(appID, outcome).Inc()
	}
}

func (h *Handler) refreshCacheFromWarmTarget(ctx context.Context, r *http.Request, app App, rule *EdgeRuleCacheResolved, key CacheKey) {
	if h == nil || h.backend == nil || h.responseCache == nil || rule == nil {
		return
	}
	pick := h.cacheRefreshTarget(ctx, r, app, key)
	if !pick.OK {
		if rule.RefreshOnlyWhenAwake {
			h.observeCacheRefresh(app.ID, "deferred")
		}
		return
	}
	if cw := h.captureCacheRefresh(ctx, r, app, rule, pick.Target, ResponseCachePerEntryMaxBytes); cw != nil {
		cw.finishCacheCapture(h.responseCache, key, time.Now())
		if h.metrics != nil {
			h.metrics.responseCacheBytes.Set(float64(h.responseCache.Bytes()))
			h.metrics.responseCacheEntries.Set(float64(h.responseCache.Len()))
		}
	}
}

func (h *Handler) cacheRefreshTarget(ctx context.Context, r *http.Request, app App, key CacheKey) PickResult {
	var pick PickResult
	if routing, pinned := publicRoutingSnapshot(ctx); pinned {
		pick = pickPublicDeployment(h.backend, app.ID, routing.SelectedDeploymentID, "")
	} else if key.DeploymentID != "" {
		picker, ok := h.backend.(deploymentTargetPicker)
		if !ok {
			return PickResult{}
		}
		pick = picker.PickForDeployment(app.ID, key.DeploymentID)
	} else if versionKey, outcome := versionAffinityKeyFromRequest(r); outcome == versionAffinityKeyValid {
		if picker, ok := h.backend.(versionAffinityPicker); ok {
			pick = picker.PickForVersionKey(app.ID, versionKey, "")
		} else {
			pick = h.backend.Pick(app.ID)
		}
	} else {
		pick = h.backend.Pick(app.ID)
	}
	// An exact bucket may be cold even while another deployment is warm.
	if pick.ColdBucket != "" || key.DeploymentID != "" && key.DeploymentID != pick.Target.DeploymentID {
		return PickResult{}
	}
	return pick
}

// tryServeStaleOnWakeError (ADR-122 §Decision, kind=cache
// stale-on-error path) is called from ServeHTTP's wake-failure
// branch (handler.go:4531) BEFORE writeWakeError. Returns true
// if a stale entry was served (caller MUST skip writeWakeError
// + the capacity metrics increment); false on no-op.
//
// Predicates:
//
//   - h.responseCache is wired (else no cache to consult)
//   - The matched rule (if any) has StaleIfErrorSeconds > 0
//     — a rule with StaleIfErrorSeconds==0 disables stale-on-
//     error entirely (consistent with the runtime posture at
//     edge_rules_cache.go:30-33)
//   - The cache has a stale entry for this request (past
//     fresh, inside stale)
//   - The request itself passes the same auth-bypass +
//     method-vocab predicate the applier uses — an authed
//     request must NEVER be served stale even on origin
//     failure (the original served it uncached, and the
//     user-visible semantics must not silently change).
//
// On serve, the function stamps the response with:
//
//   - status code + body verbatim from the stored entry
//   - header "Warning: 110 - \"Response is Stale\"" per
//     RFC 7234 §5.5.2 — clients with stale-aware caching
//     (CDNs, SDKs) can opt to revalidate on the next hop
//   - header "X-From-Cache: stale" — platform-internal
//     debugging surface, ACTUALLY emitted at line 137 below
//     (the docstring is the contract; a regression that
//     drops the header would silently break operator
//     dashboards that grep for it)
//
// Returns the outcome string for metrics: "stale_if_error_served"
// or "" on no-op. The metric increment happens in commit 15;
// this helper only writes the response bytes.
func (h *Handler) tryServeStaleOnWakeError(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder) (bool, string) {
	if h == nil || h.responseCache == nil {
		return false, ""
	}
	if h.authorizedDeploymentSmoke(r, app) {
		return false, ""
	}
	snap := cacheRuleFromContext(r.Context())
	if snap == nil || snap.Rule == nil {
		return false, ""
	}
	if snap.Rule.StaleIfErrorSeconds <= 0 {
		return false, ""
	}
	// Re-check the auth-bypass predicate at the wake-failure
	// branch. The applier already enforced this at the top of
	// ServeHTTP; the check is duplicated here so the security
	// posture is the single chokepoint, not a stateful
	// contract between two call sites.
	if hasCacheCredentials(r) {
		return false, ""
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		return false, ""
	}
	key := snap.CacheKey
	outcome, entry := h.responseCache.Get(key)
	if outcome != "stale_if_error_eligible" || entry == nil || responseForbidsSharedCaching(http.Header(entry.header)) {
		return false, ""
	}
	// Stale-eligible → serve. The replay is structurally
	// identical to the fresh-hit path in
	// handler_apply_edge_rule_cache.go; the only differences
	// are the Warning header and the metrics outcome string.
	for k, vs := range entry.header {
		if isHopByHopHeader(k) || cachedHeaderSuperseded(w, k) {
			continue
		}
		for _, v := range vs {
			if isCachedRouteLifecycleHeader(k, v) {
				continue
			}
			w.Header().Add(k, v)
		}
	}
	recordTrafficCache(r.Context(), "stale_if_error_served")
	w.Header().Set("Age", strconv.FormatInt(h.responseCache.ageSeconds(entry), 10))
	w.Header().Add("Warning", `110 - "Response is Stale"`)
	// X-From-Cache: stale is the platform-internal debug surface
	// the docstring above promises. Operator dashboards grep
	// for it; a regression that drops this header would
	// silently break stale-serve alerting. Not part of the
	// public API contract.
	w.Header().Set("X-From-Cache", "stale")
	w.Header().Set("Content-Length", strconvItoa(len(entry.body)))
	h.applyCachedRouteLifecycle(w, r, app, entry)
	w.WriteHeader(entry.statusCode)
	_, _ = w.Write(entry.body)
	rec.status = entry.statusCode
	rec.Bytes = int64(len(entry.body))
	h.recordEdgeEgress(r, app, len(entry.body))
	// ADR-122 §Decision: stale_if_error_served is its own
	// outcome label so the hit-rate numerator cannot be
	// inflated by stale serves. The dashboard surfaces
	// stale_if_error_served separately so operators see
	// when their cache is being relied on as a fallback
	// rather than as a primary serve path.
	h.metricsIncCacheOutcome(app.ID, "stale_if_error_served")
	h.observe(r, entry.statusCode, app.ID, string(app.Plan), false, Target{})
	return true, "stale_if_error_served"
}
