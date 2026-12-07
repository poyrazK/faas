package gateway

import (
	"net/http"
	"strconv"
	"strings"
)

// applyEdgeRuleCache (ADR-122 §Decision) is the kind=cache serve
// path. Returns true when the request was served from the cache
// (the caller MUST stop processing — no wake gate, no auth, no
// metrics increment beyond the cache outcome counter) and false
// on a miss (the caller falls through to the wake gate as
// before). The third return is the matched rule (nil when no
// rule matched), reused by the store path so we don't run the
// matcher twice on the same request.
//
// Placement invariant: this function is called AFTER
// enforceRequireAuthn + enforcePublicAuth (so a cache hit cannot
// bypass the auth gate) and BEFORE the wake gate (so a hit
// returns without calling h.gate.Wait — no VM, no
// gb_ram_hour). The call site is handler.go:4366.
//
// Cacheability predicate (deny-by-default; matches
// ResponseCache.Put + cacheWriter.Store below):
//
//   - matched rule MUST exist (no rule → no cache hit/miss
//     decision → fall through)
//   - request method MUST be in {GET, HEAD} (the rule's
//     closed cacheable-method vocab)
//   - request MUST NOT carry Authorization header (ADR-122 D3:
//     authed requests are a hard bypass)
//   - request MUST NOT carry a session cookie (same posture;
//     credentials of any kind bypass)
//   - cache key MUST find a fresh entry (within max_age_seconds);
//     stale-on-error is handled by applyEdgeRuleCacheStaleOnError
//     in commit 13 and is a wake-failure-only path
//
// On a fresh hit the function writes status + headers + body
// verbatim from the entry, calls observe() with the route's
// hit metric, and returns true. The applier is the only
// writer of the cache outcome counter for the "hit" outcome;
// commit 15 wires the other outcomes.
func (h *Handler) applyEdgeRuleCache(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder) (bool, *EdgeRuleCacheResolved) {
	if h == nil || h.responseCache == nil || h.edgeRules == nil {
		return false, nil
	}
	// No matched rule means no capture writer or stale fallback either.
	// Candidate evidence must come from the candidate's upstream response.
	if h.authorizedDeploymentSmoke(r, app) {
		return false, nil
	}
	markTrafficPhase(r.Context(), trafficCache)
	// Deployment-preview URLs promise the exact immutable artifact named by
	// the hostname. The response cache is currently populated before target
	// selection and its v1 key is app-scoped, so consulting it here could replay
	// a production sibling's body. Bypass both reads and writes until the cache
	// key is deployment-aware end to end.
	if app.PinnedDeploymentID != "" || hasDevBridgeScope(r.Context()) {
		return false, nil
	}
	// Only GET and HEAD can use shared response caching. Count bypasses
	// after matching a rule so unrelated traffic doesn't inflate the metric.
	method := r.Method
	if method != "GET" && method != "HEAD" {
		return false, nil
	}
	// The host without a port, as every other rule kind matches it: a
	// request sent with "Host: example.com:443" missed the policy pinned for
	// example.com and the exact-host cache rules (ADR-091 amendment
	// 2026-10-28).
	host := hostname(r.Host)
	if host == "" {
		host = app.Slug // fallback for unix-socket routing
	}
	path := r.URL.Path
	rule := h.edgeRules.MatchCache(r.Context(), host, path, method)
	if rule == nil {
		return false, nil
	}
	if !isRouteProbe(r.Context()) {
		rec.cacheActivityAppID, rec.cacheActivityRuleID = app.ID, rule.ID
	}
	if rec.cacheCheck != nil {
		rec.cacheCheck.matchedRuleID = rule.ID
		rec.cacheCheck.decision = trafficDecisionFrom(r.Context())
	}

	// Apply the rule's method filter as a defence-in-depth pass:
	// the matcher already filtered by methods, but a rule with
	// Methods=nil matches anything and we still want to honour
	// the closed cacheable-method vocab before consulting the
	// cache.
	if rule.Methods != nil && !rule.Methods[method] {
		recordTrafficCache(r.Context(), "bypass_uncacheable")
		h.metricsIncCacheOutcome(app.ID, "bypass_uncacheable")
		return false, nil
	}
	// Pre-flight on credentialed requests — runs AFTER the
	// matcher so bypass_authed means "a cache rule matched this
	// path AND the request carried credentials", which is the
	// informative signal the dashboard surfaces. The security
	// property (authed requests are NEVER cached) is enforced
	// by the absence of a storage path here, not by the counter.
	if hasCacheCredentials(r) {
		recordTrafficCache(r.Context(), "bypass_authed")
		h.metricsIncCacheOutcome(app.ID, "bypass_authed")
		return false, nil
	}
	if rule.DataAPIPublicRead && !dataAPIAllowsCacheLookup(r.Header) {
		recordTrafficCache(r.Context(), "bypass_uncacheable")
		h.metricsIncCacheOutcome(app.ID, "bypass_uncacheable")
		// A nil rule also skips capture and stale responses later in ServeHTTP.
		return false, nil
	}
	// Snapshot routing partitions every request by its admitted deployment
	// before cache access. Legacy adapters without a routing snapshot retain
	// the empty dimension for requests that have no version pin.
	key := responseCacheKeyForRequest(r, app.ID, versionAffinityDeploymentForRequest(h.backend, app.ID, r), rule)
	var productionHost string
	if preparedCacheProductionRequest(r.Context(), app, key.DeploymentID) {
		productionHost = host
		if method == http.MethodGet && rec != nil && rec.cacheCheck == nil && !isRouteProbe(r.Context()) {
			rec.cacheCutoverHost, rec.cacheCutoverDeployment = host, key.DeploymentID
		}
	}
	outcome, entry, reason := h.lookupCacheWithStage(r.Context(), key, productionHost)
	// Also refuse entries captured before this origin veto was introduced.
	if entry != nil && responseForbidsSharedCaching(http.Header(entry.header)) {
		return false, rule
	}
	switch outcome {
	case "fresh":
		// Hit. Replay the stored response verbatim.
		// StatusCode + headers + body were captured at Put time
		// by cacheWriter. We do NOT add Vary: Accept-Language
		// etc. on the response — the cache key already
		// partitions by those values, so a downstream
		// intermediary that respects Vary would re-key the
		// response correctly without the platform emitting
		// Vary. Operators that need Vary on cached responses
		// can add it via kind=headers.
		recordTrafficCache(r.Context(), "hit")
		h.metricsIncCacheOutcome(app.ID, "hit")
		w.Header().Del(canonicalWakeHeader)
		for k, vs := range entry.header {
			// Skip hop-by-hop headers that don't survive
			// into the stored body anyway; mirroring
			// cacheWriter's drop-list to keep behaviour
			// symmetric.
			if isHopByHopHeader(k) || isPerRequestPlatformHeader(k) || cachedHeaderSuperseded(w, k) {
				continue
			}
			for _, v := range vs {
				if isCachedRouteLifecycleHeader(k, v) {
					continue
				}
				w.Header().Add(k, v)
			}
		}
		w.Header().Set("X-Faas-Cache", "hit")
		w.Header().Set("Age", strconv.FormatInt(h.responseCache.ageSeconds(entry), 10))
		w.Header().Set("Content-Length", itoaLen(entry.body))
		h.applyCachedRouteLifecycle(w, r, app, entry)
		w.WriteHeader(entry.statusCode)
		written, err := w.Write(entry.body)
		if entry.wakeRefillUse != nil && method == http.MethodGet && productionHost != "" &&
			rec.cacheCheck == nil && !isRouteProbe(r.Context()) && err == nil && written == len(entry.body) {
			//nolint:contextcheck // the refill worker records the completed hit under its own shutdown context.
			h.observeCacheWakeRefillUse(entry)
		}
		rec.status = entry.statusCode
		rec.Bytes = int64(len(entry.body))
		h.recordEdgeEgress(r, app, len(entry.body))
		// Cache hit is a saved wake. Count the metric so the
		// dashboard reflects "wake-elision". The wakes_avoided
		// counter is gated on HealthyCount == 0 — only a hit
		// against a cold app genuinely displaced a wake; a
		// hit against an already-warm app saves latency but
		// no compute, and is NOT counted as savings.
		if h.metrics != nil {
			if h.backend != nil && h.backend.HealthyCount(app.ID) == 0 {
				h.metrics.responseCacheWakesAvoided.WithLabelValues(app.ID).Inc()
			}
		}
		// Cache hit is a saved wake. Count the metric so the
		// dashboard reflects "wake-elision". Commit 15 wires
		// the wakes_avoided counter + the healthy-check that
		// gates it; for now we just call observe with the
		// cached status.
		h.observe(r, entry.statusCode, app.ID, string(app.Plan), false, Target{})
		return true, rule
	case "stale_while_revalidate_eligible":
		// Serve stale immediately and refresh the same cache key in the
		// background. The refresh is singleflight-coalesced so concurrent
		// callers do not stampede the origin.
		recordTrafficCache(r.Context(), "stale_while_revalidate_served")
		h.metricsIncCacheOutcome(app.ID, "stale_while_revalidate_served")
		w.Header().Del(canonicalWakeHeader)
		for k, vs := range entry.header {
			if isHopByHopHeader(k) || isPerRequestPlatformHeader(k) || cachedHeaderSuperseded(w, k) {
				continue
			}
			for _, v := range vs {
				if isCachedRouteLifecycleHeader(k, v) {
					continue
				}
				w.Header().Add(k, v)
			}
		}
		w.Header().Set("X-Faas-Cache", "stale-while-revalidate")
		w.Header().Set("Age", strconv.FormatInt(h.responseCache.ageSeconds(entry), 10))
		w.Header().Set("X-From-Cache", "stale")
		w.Header().Add("Warning", `110 - "Response is Stale"`)
		w.Header().Set("Content-Length", itoaLen(entry.body))
		h.applyCachedRouteLifecycle(w, r, app, entry)
		w.WriteHeader(entry.statusCode)
		_, _ = w.Write(entry.body)
		rec.status = entry.statusCode
		rec.Bytes = int64(len(entry.body))
		h.recordEdgeEgress(r, app, len(entry.body))
		h.startCacheRefresh(r, app, rule, key)
		h.observe(r, entry.statusCode, app.ID, string(app.Plan), false, Target{})
		return true, rule
	case "stale_if_error_eligible":
		// Past fresh, inside stale_if_error window. Per
		// ADR-122 D5: stale serves ONLY on origin failure
		// (wake gate failure or upstream 5xx/timeout), never
		// on a normal miss. The applier here is the SERVE
		// path — the wake gate hasn't run yet — so a stale
		// entry is NOT served. The caller falls through to
		// the wake gate as if the entry were absent. If the
		// wake gate fails, the stale path is the
		// responsibility of commit 13's
		// applyEdgeRuleCacheStaleOnError wrapper (called
		// from the gate-failure branch).
		rec.cacheWakeReason = cacheWakeExpired
		recordTrafficCache(r.Context(), "miss")
		h.metricsIncCacheOutcome(app.ID, "miss")
		return false, rule
	case "":
		// Miss. Fall through to the wake gate.
		rec.cacheWakeReason = reason
		recordTrafficCache(r.Context(), "miss")
		h.metricsIncCacheOutcome(app.ID, "miss")
		return false, rule
	}
	recordTrafficCache(r.Context(), "miss")
	h.metricsIncCacheOutcome(app.ID, "miss")
	return false, rule
}

// metricsIncCacheOutcome (ADR-122 §Decision) is the small
// helper the applier + writer use to bump a closed-set
// outcome label. nil-safe: a handler with no metrics (the
// pre-metrics test corpus) is a no-op.
func (h *Handler) metricsIncCacheOutcome(appID, outcome string) {
	if h == nil || h.metrics == nil {
		return
	}
	h.metrics.ObserveResponseCacheOutcome(appID, outcome)
}

// hasCacheCredentials applies the shared cache's presence-based credential
// bypass. Header.Get cannot detect an empty first Authorization field followed
// by a credential in another field, and even an empty field must bypass. A
// preview request whose gate credential was withheld from the app still
// carried one (ADR-20261102100001).
func hasCacheCredentials(r *http.Request) bool {
	if r == nil {
		return false
	}
	// APIs commonly take keys in X-API-Key (or behind a proxy that
	// authenticates with Proxy-Authorization). The key was not part of the
	// cache key, so a keyed caller's response was served to anonymous ones
	// unless the app marked it private (ADR-20261103090000).
	for _, name := range []string{"Authorization", "Proxy-Authorization", "X-Api-Key"} {
		if len(r.Header.Values(name)) != 0 {
			return true
		}
	}
	// A sealed edge-rule header is a credential the instance's vmmd adds
	// (ADR-20261110210000 slice 3i): the request carries it upstream.
	return hasSessionCookie(r) || authenticatedFrom(r.Context()).CredentialWithheld ||
		len(edgeSecretHeadersFrom(r.Context())) != 0
}

// hasSessionCookie treats any remaining Cookie field as session state. The
// gateway removes its managed routing cookies before this check. Do not parse
// application cookies here: Go silently skips invalid values and returns no
// cookies when its count limit is exceeded, but the origin still receives the
// fields and may recognize them using a different parser.
func hasSessionCookie(r *http.Request) bool {
	return r != nil && len(r.Header.Values("Cookie")) != 0
}

// isHopByHopHeader reports whether k is a hop-by-hop header
// (RFC 7230 §6.1) that the cacheWriter drops on capture and
// the applyEdgeRuleCache replay must also skip. Without this
// symmetry, a stored Connection: close would tell the client
// to close after the cached response — incorrect on a fresh
// upstream connection the platform just opened.
func isHopByHopHeader(k string) bool {
	switch strings.ToLower(k) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailer", "transfer-encoding", "upgrade":
		return true
	}
	return false
}

// cachedHeaderSuperseded reports whether a stored header must not be replayed
// because this gateway already set the same rate-limit header for the current
// request. The stored copy was captured from an earlier request, so adding it
// sent every X-RateLimit-* header twice, once with a stale value.
func cachedHeaderSuperseded(w http.ResponseWriter, k string) bool {
	return isGatewayRateLimitHeader(k) && len(w.Header().Values(k)) > 0
}

// isGatewayRateLimitHeader reports the header families the gateway writes
// for the current request's allowance (X-RateLimit-*, X-AccountRateLimit-*,
// X-RouteRateLimit-*).
func isGatewayRateLimitHeader(k string) bool {
	lower := strings.ToLower(k)
	return strings.HasPrefix(lower, "x-ratelimit-") || strings.HasPrefix(lower, "x-accountratelimit-") ||
		strings.HasPrefix(lower, "x-routeratelimit-")
}

// itoaLen is a small helper for setting Content-Length without
// importing strconv just for one call site. Negative bodies
// are clamped to 0 — the cache never stores nil bodies, but
// the replay path is defensive against a buggy store.
func itoaLen(b []byte) string {
	n := len(b)
	if n < 0 {
		n = 0
	}
	// strconv.Itoa for clarity; the import already lands
	// elsewhere in the package so the dep cost is zero.
	return strconvItoa(n)
}
