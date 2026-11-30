package gateway

import (
	"bytes"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// cacheWriter (ADR-122 §Decision) is the response-body tee that
// captures the upstream's response for the kind=cache store
// path. Installed by ServeHTTP only when a kind=cache rule
// matched the request AND the request passed the
// cacheability predicate (method ∈ {GET, HEAD}; no
// Authorization; no session cookie; the host has at least one
// cache rule for this path/method).
//
// On WriteHeader the writer records statusCode and copies the
// outgoing header map (a defensive copy — the stdlib
// http.ResponseWriter reuses the map's backing arrays, and a
// later Set/Del on the live header must not retroactively
// mutate the cached body). On Write each chunk is appended to
// the in-memory buffer up to perEntryByteCap (1 MiB); on
// overflow the writer flips to bypass mode and stops buffering.
// Bypass mode is irreversible for this request — the buffer is
// cleared (so a downstream Put can't be tricked into storing a
// partial body), but the bytes already on the wire remain
// visible to the client.
//
// On the deferred finishCacheCapture in ServeHTTP, the writer
// commits the captured body to the cache IF and only if:
//
//   - status code is in the cacheable set
//     {200, 203, 300, 301, 308, 404, 410}
//   - response did NOT carry an origin Set-Cookie (the one exact edge-issued
//     rollout cookie is stripped from the captured copy, not the live reply)
//   - response did NOT carry Cache-Control: no-store / private
//   - bypass did NOT fire (i.e., we buffered the full body)
//   - the body is non-empty (empty bodies are still stored on
//     200; an empty 200 cache hit is a legitimate "no rows"
//     response and serves correctly)
//
// Anything else drops the buffer with a single metric increment
// (`gateway_response_cache_total{outcome="store_skipped"}` in
// commit 15) so operators see why their cache didn't populate.
//
// cacheWriter is deliberately NOT safe to wrap further with
// capWriter — that's already done upstream (handler.go
// setupStreamingWriter); we sit INSIDE the capWriter chain, so
// our Write only sees bytes that already passed the cap. That
// ordering matters: a cacheWriter that wrapped capWriter could
// see a 413 problem+json fire mid-body, but at that point the
// WriteHeader has already happened and the status code is
// 413 — the cacheability predicate below would correctly skip
// the Put.
type cacheWriter struct {
	fill               *responseCacheFill
	servedDeploymentID string
	http.ResponseWriter
	inner *statusRecorder // the next-in-chain recorder (for header copy + status)
	rule  *EdgeRuleCacheResolved
	cap   int64

	buf       bytes.Buffer
	header    http.Header
	status    int
	headerOK  bool // WriteHeader was called
	bypass    bool // exceeded cap; stop buffering
	tags      []string
	badTags   bool
	wroteBody bool
	// managedPlatformCookies are exact per-request cookies the gateway added
	// before installing the tee. Only those values may be omitted from the
	// captured copy; origin cookies still veto storage.
	managedPlatformCookies map[string]struct{}
	// platformRateLimitHeaders are the gateway's own X-RateLimit-* values for
	// this request, present before the tee was installed. They describe this
	// request's allowance, so the captured copy leaves exactly those values
	// out; an origin's own rate-limit headers are still stored.
	platformRateLimitHeaders http.Header

	// ruleAction is the state-typed view of the rule, captured
	// once at install time so Put on the cache has the
	// same shape every kind=cache entry has.
	ruleAction *state.EdgeRuleCacheAction
}

// Unwrap preserves http.ResponseController access to connection deadlines
// when request-body admission runs after a cache miss installs this writer.
func (c *cacheWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// ProblemHTMLRequest preserves browser error negotiation through the cache
// tee. Wake/admission failures can occur after this wrapper is installed.
func (c *cacheWriter) ProblemHTMLRequest() *http.Request {
	if c == nil {
		return nil
	}
	if provider, ok := c.ResponseWriter.(interface{ ProblemHTMLRequest() *http.Request }); ok {
		return provider.ProblemHTMLRequest()
	}
	return nil
}

// newCacheWriter installs a tee around w. The rec parameter is
// the statusRecorder already in the chain (the writer chain is
// w → cacheWriter → rec → ... → capWriter → real socket), and
// the cache parameter is the response cache that will receive
// the captured body at request-finish time.
//
// cap is the per-entry byte ceiling (1 MiB by default; see
// ResponseCacheDefaultMaxBytesEntry). The cap is independent of
// the plan-level response body cap (capWriter) — the cache cap
// is much smaller to bound resident memory per node.
func newCacheWriter(w http.ResponseWriter, rec *statusRecorder, rule *EdgeRuleCacheResolved, cap int64, fills ...*responseCacheFill) *cacheWriter {
	platform := http.Header{}
	for k, vs := range w.Header() {
		if isGatewayRateLimitHeader(k) {
			platform[k] = append([]string(nil), vs...)
		}
	}
	var fill *responseCacheFill
	if len(fills) > 0 {
		fill = fills[0]
	}
	return &cacheWriter{
		fill:                     fill,
		ResponseWriter:           w,
		inner:                    rec,
		rule:                     rule,
		cap:                      cap,
		ruleAction:               rule.toStateEdgeRuleCacheAction(),
		header:                   http.Header{},
		status:                   200, // default per http.ResponseWriter contract
		platformRateLimitHeaders: platform,
	}
}

// excludeManagedCookie records an exact platform-authored cookie already
// present on the live response before the origin ran. Matching the full value
// and removing only one occurrence prevents the edge cookie from making an
// otherwise cacheable origin response uncacheable.
func (c *cacheWriter) excludeManagedCookie(value string) {
	if value == "" {
		return
	}
	for _, existing := range c.Header().Values("Set-Cookie") {
		if existing == value {
			if c.managedPlatformCookies == nil {
				c.managedPlatformCookies = make(map[string]struct{})
			}
			c.managedPlatformCookies[value] = struct{}{}
			return
		}
	}
}

func (c *cacheWriter) excludeManagedVersionCookie(value string) {
	c.excludeManagedCookie(value)
}

// WriteHeader captures the status code + a defensive copy of
// the header map at the moment the upstream commits. The cache
// store uses header to replay the response verbatim on a hit;
// header must NOT alias the live response map (the upstream
// stdlib writer reuses backing arrays across requests on the
// same connection).
func (c *cacheWriter) WriteHeader(code int) {
	if c.headerOK {
		// A final status has already been chosen.
		return
	}
	if isInformationalStatus(code) {
		header := c.Header().Clone()
		for key := range header {
			if strings.EqualFold(key, "Cache-Tag") {
				delete(header, key)
			}
		}
		writeInformationalResponse(c.ResponseWriter, code, header)
		return
	}
	c.status = code
	c.headerOK = true
	// Cache-Tag is control metadata, never a response header. Remove every
	// spelling before committing the live response, including malformed values.
	var tagValues []string
	for key, values := range c.Header() {
		if strings.EqualFold(key, "Cache-Tag") {
			tagValues = append(tagValues, values...)
			delete(c.Header(), key)
		}
	}
	var err error
	c.tags, err = api.ParseCacheTags(tagValues)
	c.badTags = err != nil
	// Defensive copy. We snapshot from the embedded
	// ResponseWriter.Header() because that's where the
	// upstream stdlib reverse-proxy / hand-rolled
	// response writer stage its Set / Add calls. Reading
	// from c.inner.Header() would work in some chains
	// (the rec's Header() is its embedded ResponseWriter's
	// Header()) but breaks when the inner writer has its
	// own Header() override (e.g. capWriter). The embedded
	// ResponseWriter is the lowest-level writer in the
	// chain — its Header() is the canonical live map.
	excludedManagedCookies := make(map[string]bool, len(c.managedPlatformCookies))
	for k, vs := range c.Header() {
		if isPerRequestPlatformHeader(k) {
			continue
		}
		platform := append([]string(nil), c.platformRateLimitHeaders[k]...)
		for _, v := range vs {
			if isCachedRouteLifecycleHeader(k, v) {
				continue
			}
			if i := slices.Index(platform, v); i >= 0 {
				platform = slices.Delete(platform, i, i+1)
				continue
			}
			if strings.EqualFold(k, "Set-Cookie") {
				if _, managed := c.managedPlatformCookies[v]; managed && !excludedManagedCookies[v] {
					excludedManagedCookies[v] = true
					continue
				}
			}
			c.header.Add(k, v)
		}
	}
	c.ResponseWriter.WriteHeader(code)
}

// Write tees bytes into the buffer until the cap is exceeded;
// past the cap, the writer enters bypass mode and stops
// buffering. Bypass is irreversible — finishCacheCapture will
// see bypass=true and skip the Put.
//
// Note: WriteHeader may not have been called yet (the upstream
// forwarder lazily calls WriteHeader on the first Write if no
// explicit status was set). We auto-claim WriteHeader(200) on
// the first Write so the captured status reflects "default
// 200" — matches the live response that hits the wire.
func (c *cacheWriter) Write(b []byte) (int, error) {
	if !c.headerOK {
		// Lazy WriteHeader from the upstream stdlib — mirror it.
		c.WriteHeader(http.StatusOK)
	}
	if !c.bypass {
		if c.buf.Len()+len(b) > int(c.cap) {
			// Cap exceeded. Flip to bypass and clear the
			// buffer so a later Put can't store a partial.
			// The bytes already written to the live writer
			// remain on the wire; only the cache buffer is
			// abandoned.
			c.buf.Reset()
			c.bypass = true
		} else {
			c.buf.Write(b)
		}
	}
	c.wroteBody = true
	n, err := c.ResponseWriter.Write(b)
	if err != nil || n != len(b) {
		// A failed downstream write can stop the upstream copy early. Never
		// publish its buffered prefix, even if a later write succeeds.
		c.buf.Reset()
		c.bypass = true
	}
	return n, err
}

// Flush forwards so a streaming upstream calling Flush on the
// outer writer (cacheWriter here) still propagates to the
// underlying recorder. We don't try to flush the buffer — the
// buffer is committed at request-finish time, not in real
// time.
func (c *cacheWriter) Flush() {
	if !c.headerOK {
		c.WriteHeader(http.StatusOK)
	}
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// shouldStore reports whether the captured response is eligible
// for the cache. The predicate is the cache store's
// counterpart to the cache hit predicate in
// handler_apply_edge_rule_cache.go — symmetric so a hit can
// only ever replay what would have been stored.
//
//   - status in cacheable set: see ADR-122 §Decision cacheable
//     statuses (200/203/300/301/308/404/410). 302/303/307 are
//     deliberately NOT cached — they're the
//     method-preserving-temporarily-redirecting kind, and
//     caching a 302 would re-route a POST that the platform
//     only just re-routed.
//   - no origin Set-Cookie: a Set-Cookie on the origin response binds it to a
//     client session. The exact edge-issued rollout cookie is excluded from
//     the stored copy while remaining on this caller's live response.
//   - no Cache-Control: no-store / private: the app opted
//     out of caching; honour the opt-out. The rule supplies the TTL.
//   - the managed Data API rule also requires an explicitly public JSON 200.
//   - !bypass: we captured the full body, not a partial.
//   - wroteBody: an empty 200 is still cacheable, but we
//     require at least one Write to commit — a request that
//     emitted status + headers + zero bytes is suspicious
//     (typically a HEAD-shaped response on a non-HEAD method)
//     and shouldn't bloat the cache.
func (c *cacheWriter) shouldStore() bool {
	return c.storeDenial() == ""
}

func (c *cacheWriter) storeDenial() string {
	if c.bypass {
		return "response_too_large"
	}
	if c.badTags {
		return "invalid_cache_tags"
	}
	if !c.wroteBody {
		return "incomplete_response"
	}
	switch c.status {
	case 200, 203, 300, 301, 308, 404, 410:
	default:
		return "unexpected_status"
	}
	if len(c.header.Values("Set-Cookie")) != 0 {
		return "sets_cookie"
	}
	if responseForbidsSharedCaching(c.header) {
		return "cache_control"
	}
	if c.rule != nil && c.rule.DataAPIPublicRead && !c.isPublicDataAPIJSON() {
		return "response_ineligible"
	}
	if !c.varyCoveredByKey() {
		return "unsupported_vary"
	}
	return ""
}

func (c *cacheWriter) isPublicDataAPIJSON() bool {
	media, _, err := mime.ParseMediaType(c.header.Get("Content-Type"))
	if c.status != http.StatusOK || err != nil || media != "application/json" {
		return false
	}
	for _, field := range c.header.Values("Cache-Control") {
		for _, directive := range cacheControlDirectives(field) {
			if strings.EqualFold(strings.TrimSpace(directive), "public") {
				return true
			}
		}
	}
	return false
}

// varyCoveredByKey honours the origin's Vary header. The cache key only
// distinguishes the request headers listed in the rule's vary_on, so a
// response the app varies on anything else (Origin, Authorization,
// Accept-Language, a tenant header, ...) would be replayed to clients that
// sent different values — e.g. one origin's CORS grant or one locale's body
// served to everyone. Such responses are not stored. Vary: * is never
// cacheable. Accept-Encoding is tolerated when the stored body is not
// content-encoded: an identity body is valid for every client.
func (c *cacheWriter) varyCoveredByKey() bool {
	keyed := map[string]struct{}{}
	if c.rule != nil {
		for _, name := range c.rule.cacheVaryOn() {
			keyed[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
		}
	}
	encoded := c.header.Get("Content-Encoding")
	identity := encoded == "" || strings.EqualFold(encoded, "identity")
	for _, value := range c.header.Values("Vary") {
		for _, field := range strings.Split(value, ",") {
			name := strings.ToLower(strings.TrimSpace(field))
			switch {
			case name == "":
				continue
			case name == "*":
				return false
			case name == "accept-encoding" && identity:
				continue
			}
			if c.rule != nil && c.rule.DataAPIPublicRead {
				// These fields cannot be present on requests that reach
				// this rule's lookup or capture paths.
				switch name {
				case "authorization", "cookie", "prefer", "range", "range-unit":
					continue
				}
			}
			if _, ok := keyed[name]; !ok {
				return false
			}
		}
	}
	return true
}

// finishCacheCapture is the deferred hook from ServeHTTP that
// commits a captured body to the cache. Returns true when at least one tier
// stored the entry; false on a no-store decision (caller increments
// store_skipped).
//
// mustStore param is the matched rule + cache key + now() clock
// already resolved by ServeHTTP — passing them in keeps this
// helper free of h.* lookups, which would force a dependency on
// the full Handler just for the commit step.
func (c *cacheWriter) finishCacheCapture(cache *ResponseCache, key CacheKey, now time.Time) (stored bool) {
	if !c.shouldStore() {
		return false
	}
	// Compute the fresh + stale windows. MaxAgeSeconds is the
	// per-rule fresh window; StaleWhileRevalidateSeconds is the
	// window where stale can be returned immediately while one
	// request refreshes the key; StaleIfErrorSeconds is the
	// post-fresh window where stale-on-error can serve. A
	// rule with MaxAgeSeconds==0 disables fresh hits entirely
	// but still keeps the entry in the stale window — useful
	// for "always serve stale on failure, never on success"
	// deployments that want maximum reliability.
	maxAge := time.Duration(c.rule.MaxAgeSeconds) * time.Second
	staleWhileRevalidate := time.Duration(c.rule.StaleWhileRevalidateSeconds) * time.Second
	staleIfError := time.Duration(c.rule.StaleIfErrorSeconds) * time.Second
	freshUntil := now.Add(maxAge)
	return cache.putWithDeployment(
		key,
		c.status,
		c.header,
		c.buf.Bytes(),
		freshUntil,
		freshUntil.Add(staleWhileRevalidate),
		freshUntil.Add(staleIfError),
		c.ruleAction,
		c.tags,
		c.servedDeploymentID,
		c.fill,
	)
}
