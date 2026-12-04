package gateway

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ResponseCache (ADR-122 and ADR-214) is the bounded in-process L1
// response cache for kind=cache edge rules. It can optionally write through
// to a distributed L2. Three properties
// matter:
//
//  1. Bounded by a byte ceiling. The store tracks the sum of all
//     live entry byte sizes; once total >= MaxBytes, the LRU
//     entry is evicted (and its size subtracted) until a new
//     Put fits. A single misconfigured rule cannot pin the
//     gateway's resident memory.
//  2. Lazy expiry on Get. Entries past both stale windows are
//     dropped on read; the in-memory budget is reclaimed when
//     the LRU eviction catches up, or immediately if the next
//     Put needs the headroom. No background sweeper goroutine
//     — same posture as public_auth_cache.go (allocation-light,
//     daemon-reload-friendly, no goroutine-leak surface).
//  3. Per-app invalidation. db.NotifyEdgeRuleChanged triggers
//     InvalidateByApp (cache rules reference appID). A future
//     PR plumbing CacheKey.DeploymentID from the picker path
//     will add per-deployment invalidation at that time;
//     until then, deploy invalidation flows through the same
//     NotifyAppChanged hook as a coarser (whole-app) flush
//     (cmd/gatewayd-internal/backend.go::handleInvalidation).
//
// The local L1 does not survive a daemon restart. When a
// SharedResponseCacheStore is attached, entries and invalidations are shared
// across gateway instances, but that tier remains TTL-bound and
// non-authoritative. The platform-owned cache is a wake-elision lever, not a
// durable KV replacement.
//
// Cacheability is deny-by-default at the call site (see the
// isCacheable predicate in handler_apply_edge_rule_cache.go).
// The store itself trusts the caller; this matches the
// public_auth_cache posture (no schema-level enforcement).
type ResponseCache struct {
	maxBytes int
	now      func() time.Time
	// shared is an optional cross-gateway L2. The in-process LRU remains the
	// first lookup and the complete fallback when the shared store is absent or
	// unavailable.
	shared SharedResponseCacheStore
	// Fills hold a read lock through both tiers. Purges advance the generation,
	// invalidating publication plans whose shared writes are still in flight.
	fillMu     sync.RWMutex
	generation uint64
	// Serialize shared writes for publications so concurrent retries cannot
	// write into a revision that another attempt has already made visible.
	publicationMu sync.Mutex
	publications  map[CacheKey]responseCachePublicationKey
	stages        map[cacheStageKey]stagedCacheResponses
	stageBytes    int
	mu            sync.Mutex
	// data maps CacheKey → *list.Element holding *cacheEntry.
	// list is the LRU; Front = most recently used, Back = LRU.
	data map[string]*list.Element
	list *list.List
	// bytes tracks the estimated retained size of complete entries. Decremented
	// on evict / drop. Bounded by maxBytes; Put never grows the
	// store past the ceiling.
	bytes int
	// appBytes is bytes per app. One app may hold at most
	// appShareBytes(), so a tenant caching large responses evicts its
	// own entries first instead of every other tenant's (ADR-091
	// amendment 2026-10-30, round 5).
	appBytes map[string]int
}

// SharedResponseCacheStore is the optional distributed backing tier used by
// ResponseCache. Implementations must return owned byte/header slices and must
// bound their own network operations; a shared-store error always degrades to
// the local cache or origin path.
type SharedResponseCacheStore interface {
	Get(CacheKey) (*cacheEntry, error)
	Put(*cacheEntry) error
	InvalidateByApp(string) error
	InvalidateByAppPath(string, string) error
	InvalidateByAppTag(string, string) error
	InvalidateAll() error
	Close() error
}

// CacheKey is the closed set of dimensions that uniquely
// identifies one cached response. The runtime computes it from
// the matched rule + request fields in responseCacheKeyForRequest.
//
// AppID + DeploymentID + RuleID partition the cache so two apps
// (or two releases of one app) can never cross-serve. Method, path
// escaping and the original query distinguish requests as the origin sees
// them. Sorting query parameters loses meaningful ordering, including the
// first value of a repeated parameter. VaryHash includes the hostname and
// configured vary_on request header values.
//
// Method is included because a kind=cache rule can target
// {GET, HEAD} — HEAD requests are common from monitoring agents
// and must not share a body with GET. NormalizedPath remains the decoded
// path for matching rules and purges. RawPath is net/url's optional escaped
// path; ForceQuery preserves a trailing '?' even when Query is empty.
type CacheKey struct {
	AppID               string
	DeploymentID        string
	RuleID              string
	Method              string
	NormalizedPath      string
	RawPath             string `json:",omitempty"`
	Query               string
	ForceQuery          bool `json:",omitempty"`
	VaryHash            [32]byte
	PublicationRevision int64 `json:",omitempty"`
}

// String returns a versioned hexadecimal encoding for local and shared cache
// lookups. Each variable-length field carries its byte length: delimiters such
// as ':' can occur in both paths and queries and cannot separate them safely.
// The version prefix isolates earlier encodings and URL identity rules
// while entries written by older gateways expire normally.
func (k CacheKey) String() string {
	// Append grows the buffer with checked allocation arithmetic, without
	// summing caller-sized fields into a potentially overflowing capacity.
	b := make([]byte, 0, len(k.VaryHash))
	b = append(b, k.VaryHash[:]...)
	if k.ForceQuery {
		b = append(b, 1)
	} else {
		b = append(b, 0)
	}
	for _, field := range []string{k.AppID, k.DeploymentID, k.RuleID, k.Method, k.NormalizedPath, k.RawPath, k.Query} {
		b = binary.AppendUvarint(b, uint64(len(field)))
		b = append(b, field...)
	}
	if k.PublicationRevision != 0 {
		b = binary.AppendUvarint(b, uint64(k.PublicationRevision))
	}
	return "v3:" + hex.EncodeToString(b)
}

// cacheEntry is the LRU list element. Body is the cached
// response body bytes (caller-supplied; the store does not
// parse it). Header is the captured response header map
// captured BEFORE the body was written, so a hit can replay
// the original response shape verbatim. StatusCode is the
// 2xx/3xx status that was served; the applier gates on this
// at cacheability time (only cacheable statuses are stored).
//
// FreshUntil is the absolute fresh-window expiry. RevalidateUntil and
// ErrorUntil bound the independent stale-while-revalidate and stale-on-error
// states; StaleUntil is their later retention boundary.
type cacheEntry struct {
	productionHost     string
	wakeRefillUse      *cacheWakeRefillUse
	encodedKey         string
	size               int
	servedDeploymentID string // actual origin deployment; empty for legacy entries
	key                CacheKey
	statusCode         int
	header             map[string][]string
	body               []byte
	tags               []string
	storedAt           time.Time // original capture time when replaying an undo
	freshUntil         time.Time
	revalidateUntil    time.Time
	errorUntil         time.Time
	// staleUntil is the later of revalidateUntil and errorUntil. It is the
	// retention/expiry boundary used by local eviction and shared-store TTLs.
	staleUntil time.Time
	// ruleAction carries the per-rule knobs that the serve path
	// needs to know without re-resolving the rule: stale-on-error
	// served the entry as Warning: 110, and the saved-cost metric
	// uses the per-rule plan RAM to compute "wakes avoided".
	ruleAction *state.EdgeRuleCacheAction
}

// Default response-cache sizing constants. These are the
// platform defaults; per-rule byte cap (1 MiB) is enforced at
// the applier, not here, so a single Put cannot exceed
// PerEntryMaxBytes regardless of how much room the store has.
const (
	// DefaultResponseCacheMaxBytes is the in-process ceiling.
	// 64 MiB matches pkg/gateway/routes.go's route-cache
	// posture: enough headroom for ~64 typical 1-MiB catalogue
	// pages before the LRU evicts the oldest.
	DefaultResponseCacheMaxBytes = 64 * 1024 * 1024
	// ResponseCachePerEntryMaxBytes is the per-entry cap. A
	// single Put that exceeds this is rejected (NOT truncated)
	// so the applier can count "store_skipped" against the
	// gateway_response_cache_total{outcome} metric. Larger
	// payloads must be served directly; the rule author should
	// either tighten the path glob or accept that the route
	// will not be cache-eligible.
	ResponseCachePerEntryMaxBytes = 1 * 1024 * 1024
	// ResponseCacheAppShareDivisor bounds one app's share of the
	// in-process cache to maxBytes / divisor (16 MiB of the default
	// 64 MiB, at least 16 maximum-size entries).
	ResponseCacheAppShareDivisor = 4
)

// NewResponseCache constructs a cache with the default 64 MiB
// byte ceiling and the wall-clock time source. Production wires
// this from cmd/gatewayd-internal/main.go; tests prefer
// NewResponseCacheWithClock + NewResponseCacheWithMaxBytes so
// they can advance time + shrink the ceiling.
func NewResponseCache() *ResponseCache {
	return NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, time.Now)
}

// NewResponseCacheWithClock lets tests inject a custom byte
// ceiling + clock. maxBytes=0 collapses to a no-op cache
// (every Get is a miss; Put rejects anything but a no-op); the
// hot path handles nil-receiver pass-through too. clock=nil
// falls back to time.Now. The clock-shaped now func means
// tests can advance the wall clock by reassigning the field
// directly (mutating the returned cache is safe; the mu lock
// guards every operation).
// ageSeconds is the RFC 9111 §5.1 current age of a stored entry, derived
// from its fresh window (freshUntil = stored at + the rule's max age). A
// cache that serves a stored response must send Age (RFC 9111 §4); without
// it a downstream cache applies the origin's max-age from the moment it
// receives an already-aged copy (production-us hunt #9, H9-90).
func (c *ResponseCache) ageSeconds(entry *cacheEntry) int64 {
	if c == nil || entry == nil || entry.ruleAction == nil {
		return 0
	}
	storedAt := entry.storedAt
	if storedAt.IsZero() {
		storedAt = entry.freshUntil.Add(-time.Duration(entry.ruleAction.MaxAgeSeconds) * time.Second)
	}
	age := c.now().Sub(storedAt)
	if age <= 0 {
		return 0
	}
	return int64(age / time.Second)
}

func NewResponseCacheWithClock(maxBytes int, now func() time.Time) *ResponseCache {
	if maxBytes < 0 {
		maxBytes = 0
	}
	if now == nil {
		now = time.Now
	}
	return &ResponseCache{
		maxBytes: maxBytes,
		now:      now,
		data:     make(map[string]*list.Element),
		list:     list.New(),
		appBytes: map[string]int{},
	}
}

// appShareBytes is the most one app may hold. A cache too small to split
// keeps the whole ceiling per app.
func (c *ResponseCache) appShareBytes() int {
	share := c.maxBytes / ResponseCacheAppShareDivisor
	if share < ResponseCachePerEntryMaxBytes {
		return c.maxBytes
	}
	return share
}

// removeLocked drops one element and its byte accounting. Callers hold c.mu.
func (c *ResponseCache) removeLocked(el *list.Element) {
	entry := el.Value.(*cacheEntry)
	c.list.Remove(el)
	delete(c.data, entry.encodedKey)
	c.bytes = max(c.bytes-entry.size, 0)
	if left := c.appBytes[entry.key.AppID] - entry.size; left > 0 {
		c.appBytes[entry.key.AppID] = left
	} else {
		delete(c.appBytes, entry.key.AppID)
	}
}

// evictAppLocked drops appID's least recently used entry; false when it has
// none. Callers hold c.mu.
func (c *ResponseCache) evictAppLocked(appID string) bool {
	for el := c.list.Back(); el != nil; el = el.Prev() {
		if el.Value.(*cacheEntry).key.AppID == appID {
			c.removeLocked(el)
			return true
		}
	}
	return false
}

// WithSharedStore attaches an optional distributed L2. It is intended to be
// called once during daemon startup before the cache is used.
func (c *ResponseCache) WithSharedStore(store SharedResponseCacheStore) *ResponseCache {
	if c != nil {
		c.shared = store
	}
	return c
}

// Get returns the entry for k, or nil on miss / expiry.
//
//   - Fresh hit (now < entry.freshUntil): returns ("fresh",
//     entry).
//   - Stale-while-revalidate-eligible (now < entry.revalidateUntil):
//     returns ("stale_while_revalidate_eligible", entry).
//   - Stale-on-error-eligible (now < entry.errorUntil): returns
//     ("stale_if_error_eligible", entry). The applier only
//     serves this state on a genuine origin failure; on a
//     cache miss, the entry is NOT used (the per-applier
//     rule is: stale serves only on wake failure or upstream
//     5xx/timeout, never on a normal miss).
//   - Expired (now >= max(revalidateUntil, errorUntil)): drops the entry on the
//     floor (returns nil) and the next Put needs the headroom.
//
// Expired-and-stale entries ARE dropped on Get to keep the
// store from leaking entries that no rule can ever serve
// again. The post-fresh window is small enough (≤ 5 min per
// EdgeRuleCacheAction.StaleIfErrorSeconds) that this is
// bounded.
func (c *ResponseCache) Get(k CacheKey) (string, *cacheEntry) {
	return c.get(k, "")
}

func (c *ResponseCache) get(k CacheKey, productionHost string) (state string, entry *cacheEntry) {
	state, entry, _ = c.getWithWakeReason(k, productionHost)
	return state, entry
}

func (c *ResponseCache) getWithWakeReason(k CacheKey, productionHost string) (state string, entry *cacheEntry, reason cacheWakeReason) {
	if c == nil {
		return "", nil, cacheWakeUnknown
	}
	c.fillMu.RLock()
	generation := c.generation
	k = c.cachePublicationReadKey(k, productionHost)
	state, entry, reason = c.getLocal(k, productionHost)
	c.fillMu.RUnlock()
	if state != "" || c.shared == nil {
		return state, entry, reason
	}
	sharedEntry, err := c.shared.Get(k)
	if err != nil {
		return "", nil, cacheWakeStoreUnavailable
	}
	if sharedEntry == nil {
		return "", nil, reason
	}
	if sharedEntry.productionHost != "" && sharedEntry.productionHost != productionHost {
		return "", nil, cacheWakeUnknown
	}
	state = c.classify(sharedEntry)
	if state == "" {
		return "", nil, cacheWakeExpired
	}
	c.fillMu.RLock()
	defer c.fillMu.RUnlock()
	if generation != c.generation {
		return "", nil, cacheWakeUnknown
	}
	// Best-effort L1 hydration. A deliberately disabled/small L1 must not
	// suppress a valid shared hit.
	_ = c.putLocal(sharedEntry)
	return state, sharedEntry, cacheWakeUnknown
}

func (c *ResponseCache) getLocal(k CacheKey, productionHost string) (string, *cacheEntry, cacheWakeReason) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.data[k.String()]
	if !ok {
		return "", nil, cacheWakeMissing
	}
	entry := el.Value.(*cacheEntry)
	state := c.classify(entry)
	hostMatches := entry.productionHost == "" || entry.productionHost == productionHost
	if state != "" {
		c.list.MoveToFront(el)
		if hostMatches {
			return state, entry, cacheWakeUnknown
		}
		return "", nil, cacheWakeUnknown
	}
	// Expired. Drop and reclaim headroom immediately so the
	// next Put doesn't have to wait for the LRU eviction.
	c.removeLocked(el)
	if hostMatches {
		return "", nil, cacheWakeExpired
	}
	return "", nil, cacheWakeUnknown
}

func (c *ResponseCache) classify(entry *cacheEntry) string {
	if c == nil || entry == nil {
		return ""
	}
	now := c.now()
	if now.Before(entry.freshUntil) {
		return "fresh"
	}
	if now.Before(entry.revalidateUntil) {
		return "stale_while_revalidate_eligible"
	}
	if now.Before(entry.errorUntil) {
		return "stale_if_error_eligible"
	}
	return ""
}

// Put inserts an entry under k. If the entry's body size
// exceeds ResponseCachePerEntryMaxBytes, Put is a no-op and
// returns false so the caller can record the
// gateway_response_cache_total{outcome="store_skipped"}
// counter.
//
// Otherwise Put evicts LRU entries until the new entry fits
// (or until the store is empty, in which case the entry is
// rejected if its body is still larger than maxBytes — that
// would mean maxBytes < PerEntryMaxBytes, which is a
// misconfiguration the test surface catches).
//
// freshUntil is the fresh window expiry; staleUntil is the
// stale-on-error upper bound. Pass staleUntil ≤ freshUntil to
// disable stale-on-error (the applier passes the per-rule
// StaleIfErrorSeconds, which is 0 → no stale window).
func (c *ResponseCache) Put(k CacheKey, statusCode int, header map[string][]string, body []byte, freshUntil, staleUntil time.Time, ruleAction *state.EdgeRuleCacheAction) bool {
	return c.PutWithWindows(k, statusCode, header, body, freshUntil, freshUntil, staleUntil, ruleAction)
}

// PutWithWindows inserts an entry with independent stale-while-revalidate and
// stale-if-error windows. The later boundary controls retention.
func (c *ResponseCache) PutWithWindows(k CacheKey, statusCode int, header map[string][]string, body []byte, freshUntil, revalidateUntil, errorUntil time.Time, ruleAction *state.EdgeRuleCacheAction) bool {
	return c.PutWithWindowsAndTags(k, statusCode, header, body, freshUntil, revalidateUntil, errorUntil, ruleAction, nil)
}

// PutWithWindowsAndTags stores a response with its canonical purge tags.
func (c *ResponseCache) PutWithWindowsAndTags(k CacheKey, statusCode int, header map[string][]string, body []byte, freshUntil, revalidateUntil, errorUntil time.Time, ruleAction *state.EdgeRuleCacheAction, tags []string) bool {
	return c.PutWithDeployment(k, statusCode, header, body, freshUntil, revalidateUntil, errorUntil, ruleAction, tags, "")
}

// PutWithDeployment retains the final origin identity separately from the cache-key cohort.
func (c *ResponseCache) PutWithDeployment(k CacheKey, statusCode int, header map[string][]string, body []byte, freshUntil, revalidateUntil, errorUntil time.Time, ruleAction *state.EdgeRuleCacheAction, tags []string, servedDeploymentID string) bool {
	return c.putWithDeployment(k, statusCode, header, body, freshUntil, revalidateUntil, errorUntil, ruleAction, tags, servedDeploymentID, nil)
}

func (c *ResponseCache) putWithDeployment(k CacheKey, statusCode int, header map[string][]string, body []byte, freshUntil, revalidateUntil, errorUntil time.Time, ruleAction *state.EdgeRuleCacheAction, tags []string, servedDeploymentID string, fill *responseCacheFill) bool {
	if k.DeploymentID != "" && servedDeploymentID != "" && k.DeploymentID != servedDeploymentID {
		return false
	}
	if c == nil {
		return false
	}
	c.fillMu.RLock()
	defer c.fillMu.RUnlock()
	if fill != nil && (fill.cache != c || fill.generation != c.generation) {
		return false
	}
	if fill != nil && fill.protectPublishedHost != "" && c.cachePublicationReadKey(k, fill.protectPublishedHost).PublicationRevision != 0 {
		return false
	}
	k = c.cachePublicationKey(k)
	if len(tags) > api.CacheTagMaxCount {
		return false
	}
	canonicalTags := make([]string, 0, len(tags))
	for _, tag := range tags {
		canonical, err := api.NormalizeCacheTag(tag)
		if err != nil || canonical != tag {
			return false
		}
		canonicalTags = append(canonicalTags, tag)
	}
	if len(body) > ResponseCachePerEntryMaxBytes {
		// Per-entry cap veto. The applier counts this as
		// outcome="store_skipped" so a misconfigured rule is
		// visible in dashboards.
		return false
	}
	staleUntil := errorUntil
	if revalidateUntil.After(staleUntil) {
		staleUntil = revalidateUntil
	}
	entry := &cacheEntry{
		servedDeploymentID: servedDeploymentID,
		key:                k,
		statusCode:         statusCode,
		header:             copyHeader(header),
		body:               append([]byte(nil), body...),
		tags:               canonicalTags,
		freshUntil:         freshUntil,
		revalidateUntil:    revalidateUntil,
		errorUntil:         errorUntil,
		staleUntil:         staleUntil,
		ruleAction:         ruleAction,
	}
	if fill != nil && fill.wakeRefillID != "" {
		entry.wakeRefillUse = &cacheWakeRefillUse{wakeID: fill.wakeRefillID}
	}
	localStored := c.putLocal(entry)
	sharedStored := false
	if c.shared != nil {
		sharedStored = c.shared.Put(entry) == nil
	}
	return localStored || sharedStored
}

// InvalidateByAppTag removes entries carrying tag for one app in both tiers.
func (c *ResponseCache) InvalidateByAppTag(appID, tag string) error {
	if appID == "" {
		return fmt.Errorf("cache purge app id is required")
	}
	canonical, err := api.NormalizeCacheTag(tag)
	if err != nil {
		return err
	}
	if c == nil {
		return nil
	}
	c.fillMu.Lock()
	defer c.fillMu.Unlock()
	c.generation++
	c.dropCacheStagesLocked(appID)
	c.mu.Lock()
	for _, el := range c.data {
		entry := el.Value.(*cacheEntry)
		if entry.key.AppID != appID || !hasCacheTag(entry.tags, canonical) {
			continue
		}
		c.removeLocked(el)
	}
	c.mu.Unlock()
	if c.shared != nil {
		return c.shared.InvalidateByAppTag(appID, canonical)
	}
	return nil
}

func hasCacheTag(tags []string, tag string) bool {
	for _, candidate := range tags {
		if candidate == tag {
			return true
		}
	}
	return false
}

func (c *ResponseCache) putLocal(entry *cacheEntry) bool {
	if c == nil || entry == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry.encodedKey = entry.key.String()
	entry.size = responseCacheEntryBytes(entry)
	// If we already have this key (race against a concurrent
	// Put on the same key, e.g. two cold-boot threads), drop
	// the old entry's bytes from the running total before
	// inserting.
	if el, ok := c.data[entry.encodedKey]; ok {
		c.removeLocked(el)
	}
	if entry.size > c.appShareBytes() {
		return false
	}
	// The app's own least recently used entries go first while it is over
	// its share, then the global LRU until the new entry fits.
	app := entry.key.AppID
	for c.appBytes[app]+entry.size > c.appShareBytes() {
		if !c.evictAppLocked(app) {
			break
		}
	}
	for c.bytes+entry.size > c.maxBytes && c.list.Len() > 0 {
		c.removeLocked(c.list.Back())
	}
	el := c.list.PushFront(entry)
	c.data[entry.encodedKey] = el
	c.bytes += entry.size
	c.appBytes[app] += entry.size
	return true
}

// InvalidateByApp drops every cached entry whose key has the
// given AppID. Used by the db.NotifyEdgeRuleChanged handler
// (cmd/gatewayd-internal) so a new cache rule reaches the
// gateway within ~1s instead of waiting for the TTL.
func (c *ResponseCache) InvalidateByApp(appID string) {
	_ = c.InvalidateByAppStrict(appID)
}

// InvalidateByAppStrict removes app entries from L1 and reports failure from
// the optional shared tier. Durable purge acknowledgements use this method so
// a Redis error cannot be mistaken for a completed purge.
func (c *ResponseCache) InvalidateByAppStrict(appID string) error {
	return c.invalidateByApp(appID, false)
}

func (c *ResponseCache) invalidateByApp(appID string, keepStages bool) error {
	if c == nil {
		return nil
	}
	if appID == "" {
		return fmt.Errorf("cache purge app id is required")
	}
	c.fillMu.Lock()
	defer c.fillMu.Unlock()
	c.generation++
	if !keepStages {
		c.dropCacheStagesLocked(appID)
	}
	c.invalidateLocalByApp(appID)
	if c.shared != nil {
		return c.shared.InvalidateByApp(appID)
	}
	return nil
}

func (c *ResponseCache) invalidateLocalByApp(appID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, el := range c.data {
		if el.Value.(*cacheEntry).key.AppID == appID {
			c.removeLocked(el)
		}
	}
}

// InvalidateByAppPath drops cached entries for appID whose normalized path
// matches pathGlob. An empty glob or "*" is an app-wide purge. The glob uses
// the same path.Match semantics as edge-rule path matching.
func (c *ResponseCache) InvalidateByAppPath(appID, pathGlob string) error {
	if c == nil {
		return nil
	}
	if appID == "" {
		return fmt.Errorf("cache purge app id is required")
	}
	if pathGlob == "" || pathGlob == "*" {
		return c.InvalidateByAppStrict(appID)
	}
	if _, err := pathGlobMatch(pathGlob, "/"); err != nil {
		return fmt.Errorf("invalid cache path glob %q: %w", pathGlob, err)
	}
	c.fillMu.Lock()
	defer c.fillMu.Unlock()
	c.generation++
	c.dropCacheStagesLocked(appID)
	if err := c.invalidateLocalByAppPath(appID, pathGlob); err != nil {
		return err
	}
	if c.shared != nil {
		return c.shared.InvalidateByAppPath(appID, pathGlob)
	}
	return nil
}

func (c *ResponseCache) invalidateLocalByAppPath(appID, pathGlob string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, el := range c.data {
		entry := el.Value.(*cacheEntry)
		if entry.key.AppID != appID {
			continue
		}
		matches, err := pathGlobMatch(pathGlob, entry.key.NormalizedPath)
		if err != nil {
			return fmt.Errorf("invalid cache path glob %q: %w", pathGlob, err)
		}
		if matches {
			c.removeLocked(el)
		}
	}
	return nil
}

// InvalidateAll drops every cached entry. Used by the
// db.NotifyEdgeRuleChanged path when the rule payload
// references an appID we cannot extract cleanly (defensive —
// in practice the applier always parses a fresh payload), and
// by tests that want a clean slate without waiting for the
// TTL.
func (c *ResponseCache) InvalidateAll() {
	_ = c.InvalidateAllStrict()
}

// InvalidateAllStrict clears L1 and reports failure from the optional shared
// tier. Runtime purge convergence uses the error to hold its replay cursor.
func (c *ResponseCache) InvalidateAllStrict() error {
	if c == nil {
		return nil
	}
	c.fillMu.Lock()
	defer c.fillMu.Unlock()
	c.generation++
	clear(c.stages)
	c.stageBytes = 0
	c.mu.Lock()
	c.data = make(map[string]*list.Element)
	c.list = list.New()
	c.bytes = 0
	c.appBytes = map[string]int{}
	c.mu.Unlock()
	if c.shared != nil {
		return c.shared.InvalidateAll()
	}
	return nil
}

// Close releases the optional shared backend. The local cache owns no
// goroutines or file descriptors.
func (c *ResponseCache) Close() error {
	if c == nil || c.shared == nil {
		return nil
	}
	return c.shared.Close()
}

// Len returns the current entry count. Used by tests + the
// gateway_response_cache_entries gauge (commit 15).
func (c *ResponseCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.list.Len()
}

// Bytes returns the current store byte size. Used by tests +
// the gateway_response_cache_bytes gauge (commit 15).
func (c *ResponseCache) Bytes() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

// HashCacheKey is the helper for computing the vary-on
// dimension of CacheKey.VaryHash. It returns sha-256 over the
// joined sorted header values. Callers pass the already-fetched
// values for the headers named in the matched rule's
// VaryOn slice; the applier is responsible for sorting and
// lower-casing per the cache key spec
// (handler_apply_edge_rule_cache.go::computeCacheKey).
func HashCacheKey(values []string) [32]byte {
	return sha256.Sum256([]byte(joinSortedValues(values)))
}

// joinSortedValues produces the canonical "vary on" hash input.
// The applier is responsible for sorting before calling; this
// function only joins so the hash is stable across order
// permutations of the same input slice.
func joinSortedValues(values []string) string {
	// Pre-sort is the caller's job (handler_apply_edge_rule_cache.go
	// sorts in computeCacheKey). This is a defensive copy +
	// join; in the common case the input is already sorted and
	// the copy is a no-op.
	out := make([]byte, 0, len(values)*16)
	for i, v := range values {
		if i > 0 {
			out = append(out, 0x1f) // unit separator
		}
		out = append(out, v...)
	}
	return string(out)
}

// copyHeader defensively clones the header map so a subsequent
// mutation on the live response writer's header map does not
// alias the cache entry's stored value. nil → nil (a 200 with
// no headers round-trips with no allocation).
func copyHeader(in map[string][]string) map[string][]string {
	if in == nil {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, vs := range in {
		cp := make([]string, len(vs))
		copy(cp, vs)
		out[k] = cp
	}
	return out
}
