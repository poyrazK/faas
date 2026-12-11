package gateway

// Edge Rules matcher surface (ADR-091 / issue #561, PR 3 + PR 4 + PR 5).
//
// PR 1 (#799) shipped the `edge_rules` table, state layer, apid CRUD,
// SDK, and OpenAPI. PR 2 (#815) shipped the `gregale edge-rules` CLI.
// PR 3 (#820) shipped the per-host LRU mirror of `RouteCache`
// (`pkg/gateway/routes.go`) holding the subset of each rule the matcher
// reads, plus two narrow interfaces the handler uses to inject
// `kind=route` substitution between the apps-suffix gate and
// `Backend.Lookup` at `pkg/gateway/handler.go:1609-1618`.
//
// PR 4 widens the matcher with three header-path kinds (rewrite /
// redirect / headers) — same forward-compatible interface shape: a
// `noOpEdgeRuleMatcher` embedded by future kinds gives the default
// no-op for free. The cache primitive widens to a per-host `hostEntry`
// that carries all four kinds' compiled slices; recompilation happens
// once on a miss for any kind (the SQL roundtrip dominates, so paying
// the compile cost four times is irrelevant).
//
// PR 5 adds three security-gate kinds (cors / jwt / ip) on top of the
// same surface — the cache widens to a 7-slot HostEntry and
// EdgeRuleMatcher adds MatchCORS / MatchJWT / MatchIP. The cache +
// invalidation plumbing stays unchanged.
//
// PR-B (issue #678, ADR follow-on) widens with an 8th kind, `validate`:
// a JSON-Schema body gate that runs BEFORE the wake gate fires. The
// 7-slot HostEntry widens to 8; the matcher widens with MatchValidate.
// The compiled-schema cache lives in pkg/edgevalidate (separate
// LRU keyed by SHA-256 of the raw schema bytes); this file only
// carries the resolver subset (SchemaDigest) and delegates Validate
// to pkg/edgevalidate.Validator via the cmd-side adapter.
//
// Why a subset type (not `state.EdgeRule`): pkg/gateway has no
// `pkg/state` import today and adding one would be a reverse dep
// (mirrors the existing `RequireAuthnAuthenticator` interface
// pattern at `pkg/gateway/handler.go:194-204`). The loader in
// `cmd/gatewayd-internal/edge_rules.go` is the single seam where
// `state.EdgeRule → EdgeRule*Resolved` happens.

import (
	"container/list"
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type edgeRuleRequestHeadersContextKey struct{}

// WithEdgeRuleRequestHeaders snapshots the inbound request headers for
// edge-rule selector evaluation. Later header-rewrite actions cannot change
// which rules matched the original request.
func WithEdgeRuleRequestHeaders(ctx context.Context, headers http.Header) context.Context {
	return withEdgeRuleRequestHeaderSnapshot(ctx, headers.Clone())
}

// withEdgeRuleRequestHeaderSnapshot stores a snapshot the caller already
// cloned and will never modify. The handler shares one snapshot between this
// and its EdgeRuleMatchContext: both only read it, and a second clone of
// every request's headers was ~5 allocations per request.
func withEdgeRuleRequestHeaderSnapshot(ctx context.Context, snapshot http.Header) context.Context {
	return context.WithValue(ctx, edgeRuleRequestHeadersContextKey{}, snapshot)
}

// EdgeRuleRequestHeaders returns the immutable inbound-header snapshot put in
// the request context by the gateway handler.
func EdgeRuleRequestHeaders(ctx context.Context) http.Header {
	if ctx == nil {
		return nil
	}
	headers, _ := ctx.Value(edgeRuleRequestHeadersContextKey{}).(http.Header)
	return headers
}

// RequestHeaderConditionsMatch applies exact-value header selectors. Names
// are case-insensitive; when the request contains multiple values for a name,
// any one exact value satisfies that selector. Every configured name must
// match.
func RequestHeaderConditionsMatch(expected map[string]string, actual http.Header) bool {
	return api.EdgeRuleRequestHeadersMatch(expected, actual)
}

// pathGlobError is the parse-failure tuple the loader threads back
// to the gateway hot path so an operator can diagnose a malformed
// glob via slog. Lives in pkg/gateway (rather than cmd-side) so
// the cache entry shape carries it directly. The cmd-side loader
// (cmd/gatewayd-internal/edge_rules.go) imports this type and
// populates the hostEntry.pathGlobErrs slice.
//
// The rule itself is silently dropped from the compiled slice —
// the customer sees a 404 (no match), which is the safest outcome
// (a malformed rule firing would steer traffic unpredictably).
// PR 3 review-fix R3 introduced this so the typo is operator-visible.
type pathGlobError struct {
	RuleID string
	Glob   string
	Err    error
}

// PathGlobError is the exported alias of pathGlobError so the
// cmd-side loader (which lives in a different package) can
// populate hostEntry.PathGlobErrs. Mirrors the unexported
// type's fields verbatim; the alias keeps the package-private
// discipline intact (the slice is constructed in pkg/gateway
// via cmd-side, but the type lives in pkg/gateway to avoid
// a circular import).
type PathGlobError = pathGlobError

// EdgeRuleCacheCap is the maximum number of host entries kept in
// the in-memory LRU. Mirrors the spec §4.1 routing-cache capacity
// (10,000). Single-box scale makes wholesale Reset() cheaper than
// per-host tracking; gatewayd-internal calls Reset() on
// `db.NotifyEdgeRuleChanged`.
const EdgeRuleCacheCap = 10_000

// EdgeRuleCacheAppShareDivisor bounds one app's share of the host cache to
// cap/EdgeRuleCacheAppShareDivisor entries (1,250 of 10,000). A wildcard
// custom domain gives its app an unbounded set of hostnames, and every new
// one is a cache miss: one app's random subdomains used to evict every other
// tenant's sets from the node's LRU. Past its share, an app's own least
// recently used set goes first (ADR-091 amendment 2026-11-04, round 11).
const EdgeRuleCacheAppShareDivisor = 8

// edgeRuleCacheMinAppShare keeps a small cache's share usable: an app may
// always hold this many sets (or the whole cache, when it is smaller).
const edgeRuleCacheMinAppShare = 64

// EdgeRuleConsumerCacheCap (ADR-104, issue #881 Phase 3) is the
// maximum number of per-rule per-consumer buckets the
// routeConsumerLimiter retains. Sized 10x the per-rule cap because
// each per-rule scope can carry up to MaxKeysPerRule (plan ceiling
// Scale 10_000) consumer buckets plus one pinned __other__ collapse
// bucket per rule. The full-bucket-only invariant from
// pkg/gateway/ratelimit.go:234-267 means the map may overshoot
// under sustained pressure; BucketCount surfaces the overshoot to
// /metrics. The default 100_000 covers the worst-case legit
// traffic (10k rules × 10 keys + 10k collapse buckets) with headroom
// for the LRU scan to actually find an evictable bucket.
const EdgeRuleConsumerCacheCap = 100_000

// reasonOther (issue #975 #3 / Mega-Foundation #979-a) is the
// overflow bucket for both EdgeValidateFieldError.Reason() and the
// gateway_edge_rule_validate_failures_total metric coercer. Hoisted
// from a string literal so goconst stops flagging the package-wide
// 6-occurrence duplication (across edge_rules.go + metrics.go +
// handler.go). The metric is a closed-set: changing this constant
// changes the wire-level label value on the metric, which the §12
// dashboard pins. See ValidateMode* constants for the mode side.
const reasonOther = "other"

// EdgeRuleResolved is the gateway-side subset of `state.EdgeRule`
// the matcher reads on every request. Fields are the minimum needed
// to (a) find a rule whose host matches, (b) apply the path/methods
// filter in Go, (c) resolve the target app via the closure injected
// at `WithEdgeRules`, (d) emit the audit row. Action JSON, full
// AppID, deployment data, and timestamps are intentionally absent —
// PR 4-7's per-kind actions read them out of `state.EdgeRule` again
// at the kind-specific code path.
type EdgeRuleResolved struct {
	EdgeRuleCondition
	ID            string
	AccountID     string
	AppID         string
	Priority      int
	PathGlob      string          // compiled via path.Match; "" = any path
	Methods       map[string]bool // empty = any method
	MatchHeaders  map[string]string
	TargetAppSlug string // kind=route only; ignored by PR 4-7
}

// EdgeRuleRewriteResolved is the kind=rewrite subset. PR 4 mutates
// r.URL.Path in place when a rule matches (From prefix → To
// replacement; the spec §4.1.2 documents the "$1" capture shape
// for trailing-`*` From patterns — applied via stdlib path.Match
// + string replace at filter time).
type EdgeRuleRewriteResolved struct {
	EdgeRuleCondition
	ID           string
	AccountID    string
	AppID        string
	Priority     int
	PathGlob     string          // "" = any path
	Methods      map[string]bool // nil = any method
	MatchHeaders map[string]string
	From         string // literal prefix to strip; "" = match-any
	To           string // replacement prefix; required when rule fires
}

// EdgeRuleRedirectResolved is the kind=redirect subset. PR 4 emits
// a 3xx via http.Redirect (stdlib) when a rule matches. StatusCode
// ∈ {301,302,307,308}; the loader defaults to 302 when 0. Headers
// are stamped on the response via w.Header().Set before the redirect.
type EdgeRuleRedirectResolved struct {
	EdgeRuleCondition
	ID           string
	AccountID    string
	AppID        string
	Priority     int
	PathGlob     string
	Methods      map[string]bool
	MatchHeaders map[string]string
	StatusCode   int
	To           string
	Headers      map[string]string
	// ADR-968: set when the redirect is templated.
	ToTemplate      *api.EdgeRuleTemplate
	HeaderTemplates map[string]*api.EdgeRuleTemplate
}

// EdgeRuleHeaderOp is one mutation a kind=headers rule carries.
// Action ∈ {add, set, remove}; Value is ignored for "remove".
// Blacklist (Host, Content-Length, Transfer-Encoding, Connection,
// x-faas-*) is enforced at apid-Validate-time (PR 1).
type EdgeRuleHeaderOp struct {
	Name   string
	Value  string
	Action string
	// Template, when set, renders Value per request (ADR-968).
	Template *api.EdgeRuleTemplate
	// SecretAppID and SecretID name a sealed request header value the
	// instance's vmmd opens (ADR-20261110210000 slice 3i); Value is then
	// empty and the gateway never holds it.
	SecretAppID string
	SecretID    string
}

// EdgeRuleHeadersResolved is the kind=headers subset. PR 4 applies
// RequestHeaders to r BEFORE the proxy leg and ResponseHeaders to
// w BEFORE w.WriteHeader (mirrors the existing statusRecorder order).
// Ops apply in declared order (Cloudflare's "first wins" rule for
// `set`); the order is preserved from the customer's wire input.
type EdgeRuleHeadersResolved struct {
	EdgeRuleCondition
	ID              string
	AccountID       string
	AppID           string
	Priority        int
	PathGlob        string
	Methods         map[string]bool
	MatchHeaders    map[string]string
	RequestHeaders  []EdgeRuleHeaderOp
	ResponseHeaders []EdgeRuleHeaderOp
}

// EdgeRuleCORSResolved is the kind=cors subset (ADR-091). PR 5
// applies two branches in handler.go::applyEdgeRuleCORS:
//
//   - OPTIONS + this rule → 204 with Access-Control-Allow-* headers
//     stamped, no Backend.Lookup (preflight short-circuit).
//   - any method + this rule → stamps response-side headers via
//     statusRecorder (Access-Control-Allow-Origin echoes the
//     request Origin, ExposeHeaders, conditional AllowCredentials)
//     and falls through to Backend.Lookup.
//
// The validator (pkg/api/dto.go::EdgeRuleCORSAction.Validate,
// ADR-091 D12) rejects AllowOrigins:["*"] + AllowCredentials:true
// at create-time so the gateway stamper can trust the input
// shape.
type EdgeRuleCORSResolved struct {
	EdgeRuleCondition
	ID               string
	AccountID        string
	AppID            string
	Priority         int
	PathGlob         string
	Methods          map[string]bool
	MatchHeaders     map[string]string
	AllowOrigins     []string
	AllowMethods     []string
	AllowHeaders     []string
	ExposeHeaders    []string
	AllowCredentials bool
	MaxAgeSeconds    int
	// PresetID (issue #975 #4 PR-B / ADR-129 D3) is the
	// resolved preset's id when the rule stamped a
	// cors_preset_id; empty when the rule is inline-only.
	// Stamped at compile time so the runtime applier
	// (handler.go::applyEdgeRuleCORS) can stamp the
	// Access-Control-* headers without a second lookup.
	PresetID string
}

// EdgeRuleJWTResolved is the kind=jwt subset (ADR-091). PR 5 calls
// pkg/edgejwks.Verifier.Verify with the raw token; the verifier
// fetches the JWKS via the per-rule URL, validates iss/aud/alg/
// required_claims with a 60s clock-skew tolerance, and returns
// typed errors so the applier can pick the right audit kind.
//
// JWKSURL is already https:// AND not RFC1918/loopback/link-local
// per the apid-Validate guard (ADR-091 D10). Algorithms is the
// closed {RS,ES}{256,384,512} vocabulary (HS* dropped — D11).
type EdgeRuleJWTResolved struct {
	EdgeRuleCondition
	ID             string
	AccountID      string
	AppID          string
	Priority       int
	PathGlob       string
	Methods        map[string]bool
	MatchHeaders   map[string]string
	Issuer         string
	Audience       []string          // empty = skip aud check
	JWKSURL        string            // already https:// + not private
	Algorithms     []string          // closed vocab
	RequiredClaims map[string]string // key=value
	// PlatformTenantExternalRefClaim opts this verified issuer rule into
	// resolving one signed custom claim against an account's platform tenant.
	PlatformTenantExternalRefClaim string
	// PlatformTenantUnresolved "pass" lets a verified token whose claim is
	// absent or names no tenant through unattributed instead of rejecting it.
	PlatformTenantUnresolved string
	// ExtractClaims is a request-local copy-time hint populated by the
	// handler when the matching throttle keys by jwt_claim. It is never
	// stored in the edge-rule cache.
	ExtractClaims []string
	MCP           *api.MCPResourcePolicy
	Unavailable   bool
	// RequireExp rejects a verified token that carries no exp claim.
	RequireExp bool
}

// EdgeRuleIPResolved is the kind=ip subset (ADR-091). PR 5 calls
// applyEdgeRuleIP with the client IP extracted from the single
// trusted XFF entry (gatewayd-public's XFF injection at
// pkg/gateway/internal_proxy.go:286-288).
//
// Allow / Deny are parsed *net.IPNet slices. The compile side
// re-parses each CIDR string at compile time (mirrors PR 3 R3
// path-glob re-validation) and drops malformed ones with a
// parse error — apid-Validate already calls net.ParseCIDR once,
// but the SQL hotfix path means we can't trust the validator.
type EdgeRuleIPResolved struct {
	EdgeRuleCondition
	ID           string
	AccountID    string
	AppID        string
	Priority     int
	PathGlob     string
	Methods      map[string]bool
	MatchHeaders map[string]string
	Allow        []*net.IPNet // nil = no allowlist
	Deny         []*net.IPNet // nil = no denylist
}

// EdgeRuleValidateResolved is the kind=validate subset (PR-B).
// The applier (handler.go::applyEdgeRuleValidate) buffers the
// inbound request body up to MaxBodyBytes (or api.MaxRequestBodyBytes
// if MaxBodyBytes ≤ 0), restores r.Body so the proxy leg still
// reads it, and consults pkg/edgevalidate.Validator with the
// resolved SchemaDigest. The compiled *CompiledSchema lives in
// pkg/edgevalidate.Cache keyed by SHA-256 — pkg/gateway doesn't
// import pkg/edgevalidate, mirroring the JWT seam at line 528.
//
// ContentTypes gates the request's Content-Type against a closed
// vocabulary (apid-Validate enforces "must start with application/"
// upstream). When nil/empty, any Content-Type passes (back-compat
// with rules that pre-date the field).
//
// ApplyWhileStreaming mirrors the per-rule apply_while_streaming
// knob: when the inbound request is part of a streaming response
// (the upgrade check at handler.go), the applier short-circuits
// to pass-through unless this is true. Body validation needs the
// full body, which streaming doesn't have.
type EdgeRuleValidateResolved struct {
	EdgeRuleCondition
	ID                  string
	AccountID           string
	AppID               string
	Priority            int
	PathGlob            string
	Methods             map[string]bool
	MatchHeaders        map[string]string
	SchemaDigest        [32]byte // SHA-256 of the raw schema body
	Schema              []byte   `json:",omitempty"` // immutable source for recovery after LRU eviction
	ContentTypes        []string // nil/empty = any Content-Type
	ApplyWhileStreaming bool     // default false
	RejectUnknownFields bool     // audit-tag-only; schema-side authoritative
	MaxBodyBytes        int      // 0 = use api.MaxRequestBodyBytes
	// ValidateMode (issue #975 #3 / Mega-Foundation #979-a) is the
	// per-rule validate_mode (observe|warn|block). Default empty
	// string is treated as 'block' by the handler to match the
	// schema default (migrations/00293_validate_mode.sql). The
	// adapter fills this from the edge_rules.validate_mode column
	// at rule load; the value is read by the handler at the
	// schema-mismatch branch to decide whether to 422, pass-through,
	// or pass-through with the X-Validation-Warning header.
	ValidateMode string
	// NoBodySchema marks a parameter-only rule: the body is not read or
	// validated. The zero value keeps body validation for existing rules.
	NoBodySchema bool
	// Parameters holds the compiled path, query, and header schemas
	// (ADR-091 amendment: request parameters); nil when none are set.
	Parameters *EdgeRuleValidateParamsResolved
}

// EdgeRuleValidateParamsResolved is the compiled form of
// api.EdgeRuleValidateParameters. A location whose Set is false is not
// validated.
type EdgeRuleValidateParamsResolved struct {
	PathTemplate string
	Path         EdgeRuleParamSchemaResolved
	Query        EdgeRuleParamSchemaResolved
	Headers      EdgeRuleParamSchemaResolved
}

// EdgeRuleParamSchemaResolved is one compiled parameter schema plus the
// declared property kinds used to convert string values before validation.
type EdgeRuleParamSchemaResolved struct {
	Set    bool
	Digest [32]byte
	Schema []byte `json:",omitempty"`
	Kinds  map[string]api.EdgeRuleParamKind
}

// EdgeRuleGeoResolved is the kind=geo subset (ADR-091 D21/D22).
// Mirrors EdgeRuleIPResolved's shape exactly so the §4.1.2.8b
// matcher can share the same compile-side + path/methods filter
// helpers. The difference isAllow / Deny carry ISO 3166-1 alpha-2
// country codes as a string-keyed set, not CIDR networks.
//
// apid-Validate already drops reserved codes (AA, ZZ, etc.) before
// the row lands in PG, so the gateway can trust the wire shape
// here. The compile side uppercases and dedupes one more time
// for defense-in-depth (the §11 spirit — abuse gates must not
// hinge on a single validator's correctness).
type EdgeRuleGeoResolved struct {
	EdgeRuleCondition
	ID           string
	AccountID    string
	AppID        string
	Priority     int
	PathGlob     string
	Methods      map[string]bool
	MatchHeaders map[string]string
	Allow        map[string]struct{} // ISO 3166-1 alpha-2 country codes; nil = no allowlist
	Deny         map[string]struct{} // ISO 3166-1 alpha-2 country codes; nil = no denylist
}

// EdgeRuleCache is the in-memory per-host LRU (PR 3 shape; PR 4
// widens the entry to a HostEntry carrying four compiled slices —
// one per kind). `Reset()` on `db.NotifyEdgeRuleChanged` is the fast
// invalidation path. Every entry also has a bounded lifetime so a listener
// reconnect or lost notification cannot leave a serving gateway stale
// indefinitely.
const edgeRuleCacheTTL = 30 * time.Second

const edgeRuleNegativeTTL = edgeRuleCacheTTL

type EdgeRuleCache struct {
	generation uint64
	now        func() time.Time
	// mu (ADR-091 hardening PR-A) is a sync.RWMutex rather than the
	// previous sync.Mutex. The hot path is read-dominant (every
	// cache hit + every cache miss walks the map under at least an
	// RLock), and Reset / Put are infrequent (Reset fires only on
	// db.NotifyEdgeRuleChanged; Put fires only on a loader's
	// compile-and-fill). Widening to RWMutex lets concurrent hits
	// proceed without serialising on a write lock; misses that
	// trigger a Put wait until the loader releases the write lock,
	// which is the established semantic for the structural twin
	// pkg/gateway/public_auth_cache.go:46-162. MoveToFront under
	// write-lock is a container/list O(1) op that holds the
	// critical section for nanoseconds; the value-copy before
	// re-acquiring the write lock keeps the RLock phase short.
	mu   sync.RWMutex
	cap  int
	ll   *list.List               // front = most recently used
	byID map[string]*list.Element // host → element (element.Value is *HostEntry)
	// appCap and apps bound one app's share (EdgeRuleCacheAppShareDivisor):
	// apps[app] lists that app's elements of ll, most recently used first
	// (element.Value is the *list.Element in ll).
	appCap int
	apps   map[string]*list.List
	// invalidations logs the most recent generations' scopes, oldest first,
	// so a request's pins are refused only for a change that can reach them
	// (UnchangedSince), not for another tenant's.
	invalidations []edgeRuleInvalidation
}

// edgeRuleInvalidationLog bounds the invalidation history. A request whose
// pins span more invalidations than this fails closed, as before the log.
const edgeRuleInvalidationLog = 512

// edgeRuleInvalidation is one generation's invalidation: every set, or the
// sets its patterns cover, holding accountID's rules when accountID is set.
type edgeRuleInvalidation struct {
	generation       uint64
	all              bool
	accountID, appID string
	patterns         []string
}

// covers reports whether the invalidation drops (or would drop) the set held
// under key whose owner and inherited app are given. It is the one predicate
// InvalidateHosts, InvalidateAccountHosts and UnchangedSince share.
func (inv edgeRuleInvalidation) covers(key, owner, inheritedApp string) bool {
	if inv.all {
		return true
	}
	if inv.accountID != "" && owner != "" && owner != inv.accountID {
		return false
	}
	host, entryApp := EdgeRuleCacheKeyHost(key), edgeRuleCacheKeyApp(key)
	for _, pattern := range inv.patterns {
		covered := EdgeRuleHostPatternMatches(pattern, host)
		if inv.accountID != "" && api.IsEdgeRuleAppHosts(pattern) {
			// A set read without an app holds no app-wide rules: every loader
			// merges them only for a known app (ADR-1191).
			covered = entryApp != "" && (inv.appID == "" || entryApp == inv.appID || inheritedApp == inv.appID)
		}
		if covered {
			return true
		}
	}
	return false
}

// HostEntry is the per-host compiled-rule set the EdgeRuleCache
// LRU stores. cmd-side constructs one per cache miss via
// cmd/gatewayd-internal/edge_rules.go::loadHost, which runs every
// compile* over the same []state.EdgeRule slice and stitches the
// results into a single HostEntry. PathGlobErrs aggregates the
// path-glob parse errors from all compileXxx calls so the
// loader can re-emit them at WARN on subsequent reads without
// re-running path.Match. (PR 5 widened the slice count from 4 to
// 7; the audit tuple is reused verbatim — malformed CIDRs flow
// through the same PathGlobErrs slice per compileIPRules.)
//
// Exported so the cmd-side loader can populate the cache via
// `cache.Put(host, &gateway.HostEntry{...})` — see how the cmd-side
// loadHost builds the entry. PR 5 widens with CORS / JWT / IP slots.
type HostEntry struct {
	expiresAt time.Time
	// cacheApp and appEl place the entry in its app's share of the cache.
	// Cache metadata, like expiresAt.
	cacheApp string
	appEl    *list.Element
	// owner is the account whose rules the set holds (ADR-091 amendment
	// 2026-10-26), or "" for a set read with every account's rules.
	// InvalidateAccountHosts drops an owned set only for its own account's
	// mutations. Cache metadata, like expiresAt: not part of the sealed policy.
	owner string
	// inheritedApp is the production app whose app-wide rules a PR preview's
	// set also holds (ADR-091 amendment 2026-10-30), so a mutation of that
	// app's "@app" rules drops the preview's set too. Cache metadata.
	inheritedApp string
	// NotAfter is the earliest expires_at among the loaded rules (zero when
	// none expire). The entry is neither served as current nor used as the
	// last-known fallback past it, so a time-boxed rule stops applying on
	// schedule even while cached or while Postgres is unreachable.
	NotAfter             time.Time
	snapshot             *edgePolicySnapshot
	Host                 string
	PublicSourceRevision string `json:",omitempty"`
	Route                []EdgeRuleResolved
	Rewrite              []EdgeRuleRewriteResolved
	Redirect             []EdgeRuleRedirectResolved
	Headers              []EdgeRuleHeadersResolved
	CORS                 []EdgeRuleCORSResolved
	JWT                  []EdgeRuleJWTResolved
	IP                   []EdgeRuleIPResolved
	Validate             []EdgeRuleValidateResolved
	// Limit carries the kind=limit subset (ADR-091 D24). Same
	// shape as Validate above; the applier
	// (handler.go::applyEdgeRuleLimit) installs MaxBytesReader on
	// r.Body at the per-rule cap. Stored as a plain slice to match
	// the surrounding fields — the cache primitive is
	// kind-agnostic and the cmd-side loader threads one slice per
	// kind into the HostEntry.
	Limit []EdgeRuleLimitResolved
	// Maintenance carries the kind=maintenance subset (ADR-091
	// amendment). Same shape as Limit / Validate above; the applier
	// (handler.go::applyEdgeRuleMaintenance, §4.1.2.13) short-circuits
	// a matched (host, path, method) request with 503 + Retry-After
	// BEFORE auth, BEFORE wake. Stored as a plain slice to match the
	// surrounding fields — the cache primitive is kind-agnostic and
	// the cmd-side loader threads one slice per kind into the
	// HostEntry. The struct itself lives in edge_rules_maintenance.go
	// (file-level split mirroring edge_rules_limit.go).
	Maintenance []EdgeRuleMaintenanceResolved
	// Geo carries the kind=geo subset (ADR-091 D21). Same shape
	// as IP / Limit above; the applier
	// (handler.go::applyEdgeRuleGeo) reads the trusted XFF entry,
	// consults the pkg/geoip.Reader for the country code, and
	// evaluates against this rule's Allow/Deny sets. Stored as a
	// plain slice to match the surrounding fields — the cache
	// primitive is kind-agnostic and the cmd-side loader threads
	// one slice per kind into the HostEntry.
	Geo []EdgeRuleGeoResolved
	// Throttle carries the kind=throttle subset (ADR-091 D20.5
	// amendment, issue #881). Same shape as Limit / Maintenance
	// above; the applier (handler.go::applyEdgeRuleThrottle) reads
	// the resolved rule's RequestsPerSecond + Burst, constructs a
	// rule-scoped bucket key (AppID + "\x00" + ID), and decrements
	// it on every passing request. The bucket is held in the shared
	// limiter built with NewLimiterWithLRU (#887) so the wake path
	// never exceeds the configured cardinality. Stored as a plain
	// slice to match the surrounding fields — the cache primitive
	// is kind-agnostic and the cmd-side loader threads one slice
	// per kind into the HostEntry.
	Throttle []EdgeRuleThrottleResolved
	// Budget carries the kind=budget subset (ADR-093). The applier
	// (handler.go::applyEdgeRuleBudget) stamps the per-rule
	// BudgetMs onto r.Context() via reqbudget.WithRemaining. Stored
	// as a plain slice to match the surrounding fields; the cache
	// primitive is kind-agnostic and the cmd-side loader threads
	// one slice per kind into the HostEntry.
	Budget []EdgeRuleBudgetResolved
	// Cache carries the kind=cache subset (ADR-122). The applier
	// (handler.go::applyEdgeRuleCache) consults the matched rule's
	// MaxAgeSeconds + StaleIfErrorSeconds + VaryOn, computes the
	// complete CacheKey with responseCacheKeyForRequest, and consults the runtime
	// ResponseCache (pkg/gateway/response_cache.go). A fresh hit
	// serves the cached body BEFORE the wake gate (no VM, no
	// gb_ram_hour). Stored as a plain slice to match the
	// surrounding fields; the cache primitive is kind-agnostic and
	// the cmd-side loader threads one slice per kind into the
	// HostEntry.
	Cache   []EdgeRuleCacheResolved
	Respond []EdgeRuleRespondResolved
	// Retry and CircuitBreaker carry the ADR-201 subsets. Same
	// kind-agnostic slot shape as every kind above; the cmd-side loader
	// threads one slice per kind into the HostEntry.
	Retry          []EdgeRuleRetryResolved
	CircuitBreaker []EdgeRuleCircuitBreakerResolved
	Async          []EdgeRuleAsyncResolved
	WAF            []EdgeRuleWAFResolved
	Challenge      []EdgeRuleChallengeResolved
	// Penalties maps each enforced rule with a penalty box to it
	// (ADR-20261022105846), whatever its kind.
	Penalties        map[string]api.EdgeRulePenalty
	PathGlobErrs     []PathGlobError
	PolicyRuleOwners map[string]string
}

// NewEdgeRuleCache returns a cache holding up to `capacity` host
// entries. A capacity < 1 is clamped to 1 (matches RouteCache).
func NewEdgeRuleCache(capacity int) *EdgeRuleCache {
	if capacity < 1 {
		capacity = 1
	}
	return &EdgeRuleCache{now: time.Now, cap: capacity, ll: list.New(), byID: map[string]*list.Element{},
		appCap: max(capacity/EdgeRuleCacheAppShareDivisor, min(capacity, edgeRuleCacheMinAppShare)), apps: map[string]*list.List{}}
}

// SetClock replaces the cache's time source. Tests outside this package use
// it to age entries past their TTL; production keeps time.Now.
func (c *EdgeRuleCache) SetClock(now func() time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// GetHost returns a value-copy of every compiled rule slice for a current host.
// Loaders use it to recheck the cache after joining an in-flight database read.
func (c *EdgeRuleCache) GetHost(host string) (*HostEntry, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	return cloneHostEntry(entry), true
}

// PinnableHost returns a current host entry, sealed, for a request to pin,
// without the copy of every rule kind GetHost makes. Cached entries are never
// modified after Put and a pin keeps only the entry's sealed snapshot, so a
// sealed entry is returned as is; the caller must not modify it. An unsealed
// one (production seals before Put; fixtures may not) is sealed on a private
// copy. GetHost plus a copy for the seal cost about 4 KB per request.
func (c *EdgeRuleCache) PinnableHost(host string) (*HostEntry, bool, error) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false, nil
	}
	if entry.snapshot != nil {
		return entry, true, nil
	}
	sealed := *entry
	if err := sealed.SealPolicy(); err != nil {
		return nil, false, err
	}
	return &sealed, true, nil
}

// HostRules returns a copy of one kind's compiled rules for a current host,
// without copying the rest of the host's set as GetHost does. A request asks
// for each kind separately, so copying the whole set per kind cost about
// 1.4 MB per request at 500 rules (ADR-091 amendment 2026-10-27, GA
// hardening). Cached entries are never modified after Put, so reading one
// after getEntry releases the lock is safe, as it is for GetHost.
func HostRules[T any](c *EdgeRuleCache, host string, selectRules func(*HostEntry) []T) ([]T, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	return slices.Clone(selectRules(entry)), true
}

// GetLastKnownHost returns the host's most recent compiled rule set even when
// its lifetime has lapsed. Loaders fall back to it when the database read
// fails, so a deny rule (ip, geo, maintenance) keeps applying through a
// Postgres outage instead of silently failing open once the entry expires.
// Reset (any rule mutation) drops it, so a stale set can only outlive its
// TTL while no newer policy has been written.
func (c *EdgeRuleCache) GetLastKnownHost(host string) (*HostEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	el, ok := c.byID[host]
	if !ok {
		return nil, false
	}
	entry := el.Value.(*HostEntry)
	if !entry.NotAfter.IsZero() && !c.now().Before(entry.NotAfter) {
		// A rule in this set has expired: replaying it would keep a lapsed
		// maintenance window or temporary block alive through the outage.
		return nil, false
	}
	return cloneHostEntry(entry), true
}

func cloneHostEntry(entry *HostEntry) *HostEntry {
	out := *entry
	out.Route = slices.Clone(entry.Route)
	out.Rewrite = slices.Clone(entry.Rewrite)
	out.Redirect = slices.Clone(entry.Redirect)
	out.Headers = slices.Clone(entry.Headers)
	out.CORS = slices.Clone(entry.CORS)
	out.JWT = slices.Clone(entry.JWT)
	out.IP = slices.Clone(entry.IP)
	out.Validate = slices.Clone(entry.Validate)
	out.Limit = slices.Clone(entry.Limit)
	out.Maintenance = slices.Clone(entry.Maintenance)
	out.Geo = slices.Clone(entry.Geo)
	out.Throttle = slices.Clone(entry.Throttle)
	out.Budget = slices.Clone(entry.Budget)
	out.Cache = slices.Clone(entry.Cache)
	out.Respond = slices.Clone(entry.Respond)
	out.Retry = slices.Clone(entry.Retry)
	out.CircuitBreaker = slices.Clone(entry.CircuitBreaker)
	out.Async = slices.Clone(entry.Async)
	out.WAF = slices.Clone(entry.WAF)
	for i := range out.Respond {
		out.Respond[i].Body = slices.Clone(entry.Respond[i].Body)
	}
	out.PathGlobErrs = slices.Clone(entry.PathGlobErrs)
	return &out
}

// Get returns the cached `kind=route` slice for host and whether
// the entry was present, promoting the entry on hit. Returns
// (nil, false) when the host has no current entry. A cached host
// with no route rules returns (nil, true), like every other kind.
//
// Returns a value-copy of the underlying slice so callers can
// mutate without poisoning the cache (mirrors the RouteCache
// value-copy pattern at `pkg/gateway/routes.go`).
func (c *EdgeRuleCache) Get(host string) ([]EdgeRuleResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Route == nil {
		return nil, true
	}
	src := entry.Route
	out := make([]EdgeRuleResolved, len(src))
	copy(out, src)
	return out, true
}

// GetRewrite / GetRedirect / GetHeaders are the PR 4 per-kind
// accessors mirroring Get. Each returns a value-copy of the
// underlying slice and a hit bool; nil slice with ok=true means
// "entry exists but no rule of this kind for this host".
func (c *EdgeRuleCache) GetRewrite(host string) ([]EdgeRuleRewriteResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Rewrite == nil {
		return nil, true
	}
	src := entry.Rewrite
	out := make([]EdgeRuleRewriteResolved, len(src))
	copy(out, src)
	return out, true
}

func (c *EdgeRuleCache) GetRedirect(host string) ([]EdgeRuleRedirectResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Redirect == nil {
		return nil, true
	}
	src := entry.Redirect
	out := make([]EdgeRuleRedirectResolved, len(src))
	copy(out, src)
	return out, true
}

func (c *EdgeRuleCache) GetHeaders(host string) ([]EdgeRuleHeadersResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Headers == nil {
		return nil, true
	}
	src := entry.Headers
	out := make([]EdgeRuleHeadersResolved, len(src))
	copy(out, src)
	return out, true
}

// GetCORS / GetJWT / GetIP are the PR 5 per-kind accessors mirroring
// GetRewrite / GetRedirect / GetHeaders. Same shape: a value-copy of
// the underlying slice and a hit bool; nil slice with ok=true means
// "entry exists but no rule of this kind for this host".
func (c *EdgeRuleCache) GetCORS(host string) ([]EdgeRuleCORSResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.CORS == nil {
		return nil, true
	}
	src := entry.CORS
	out := make([]EdgeRuleCORSResolved, len(src))
	copy(out, src)
	return out, true
}

func (c *EdgeRuleCache) GetJWT(host string) ([]EdgeRuleJWTResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.JWT == nil {
		return nil, true
	}
	src := entry.JWT
	out := make([]EdgeRuleJWTResolved, len(src))
	copy(out, src)
	return out, true
}

func (c *EdgeRuleCache) GetIP(host string) ([]EdgeRuleIPResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.IP == nil {
		return nil, true
	}
	src := entry.IP
	out := make([]EdgeRuleIPResolved, len(src))
	copy(out, src)
	return out, true
}

// GetValidate is the PR-B accessor for the kind=validate slice.
// Same shape as GetIP: returns a value-copy of the underlying slice
// and a hit bool; nil slice with ok=true means "entry exists but
// no validate rule for this host".
func (c *EdgeRuleCache) GetValidate(host string) ([]EdgeRuleValidateResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Validate == nil {
		return nil, true
	}
	src := entry.Validate
	out := make([]EdgeRuleValidateResolved, len(src))
	copy(out, src)
	return out, true
}

// GetLimit is the D24 accessor for the kind=limit slice. Same shape
// as GetValidate: returns a value-copy of the underlying slice and
// a hit bool; nil slice with ok=true means "entry exists but no
// limit rule for this host".
func (c *EdgeRuleCache) GetLimit(host string) ([]EdgeRuleLimitResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Limit == nil {
		return nil, true
	}
	src := entry.Limit
	out := make([]EdgeRuleLimitResolved, len(src))
	copy(out, src)
	return out, true
}

// GetMaintenance is the kind=maintenance accessor. Same shape as
// GetLimit: returns a value-copy of the underlying slice and a hit
// bool; nil slice with ok=true means "entry exists but no
// maintenance rule for this host". Coarse-gate apps.maintenance_mode
// fires before this method is called (handler.go::applyAppsMaintenanceMode),
// so a hit on the coarse gate short-circuits without consulting
// this slice.
func (c *EdgeRuleCache) GetMaintenance(host string) ([]EdgeRuleMaintenanceResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Maintenance == nil {
		return nil, true
	}
	src := entry.Maintenance
	out := make([]EdgeRuleMaintenanceResolved, len(src))
	copy(out, src)
	return out, true
}

// GetGeo mirrors GetIP for the kind=geo subset (ADR-091 D21).
// The Geo slice is a value-copy of the underlying cache entry,
// AND each per-entry map (Methods/Allow/Deny) is deep-copied —
// the unique inner-map-mutation test (edge_rules_geo_test.go
// TestCache_GetGeo_DeepCopiesInnerMaps) pins the contract that
// a caller mutating the returned Allow/Deny/Methods for any
// reason (e.g. a "consume" pattern that removes a matched
// country to short-circuit subsequent walks) MUST NOT poison
// the cache. The other Get* family members only copy the
// outer slice — their maps are not mutated by callers — so
// this is the only accessor that pays the inner-map copy cost.
func (c *EdgeRuleCache) GetGeo(host string) ([]EdgeRuleGeoResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Geo == nil {
		return nil, true
	}
	src := entry.Geo
	out := make([]EdgeRuleGeoResolved, len(src))
	for i, r := range src {
		out[i] = r
		if r.Methods != nil {
			m := make(map[string]bool, len(r.Methods))
			for k, v := range r.Methods {
				m[k] = v
			}
			out[i].Methods = m
		}
		if r.Allow != nil {
			a := make(map[string]struct{}, len(r.Allow))
			for k := range r.Allow {
				a[k] = struct{}{}
			}
			out[i].Allow = a
		}
		if r.Deny != nil {
			d := make(map[string]struct{}, len(r.Deny))
			for k := range r.Deny {
				d[k] = struct{}{}
			}
			out[i].Deny = d
		}
	}
	return out, true
}

// GetThrottle is the kind=throttle accessor (ADR-091 D20.5
// amendment, issue #881). Same shape as GetLimit: returns a
// value-copy of the underlying slice and a hit bool; nil slice
// with ok=true means "entry exists but no throttle rule for this
// host". The applier (handler.go::applyEdgeRuleThrottle) consults
// the priority-ordered slice via PickFirstThrottleMatch.
func (c *EdgeRuleCache) GetThrottle(host string) ([]EdgeRuleThrottleResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Throttle == nil {
		return nil, true
	}
	src := entry.Throttle
	out := make([]EdgeRuleThrottleResolved, len(src))
	copy(out, src)
	return out, true
}

// GetBudget is the kind=budget accessor (ADR-093). Same shape as
// GetLimit: returns a value-copy of the underlying slice and a hit
// bool; nil slice with ok=true means "entry exists but no budget
// rule for this host" — applyEdgeRuleBudget falls back to the
// plan-level default budget on nil.
func (c *EdgeRuleCache) GetBudget(host string) ([]EdgeRuleBudgetResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Budget == nil {
		return nil, true
	}
	src := entry.Budget
	out := make([]EdgeRuleBudgetResolved, len(src))
	copy(out, src)
	return out, true
}

// GetRetry returns the per-host kind=retry slice (ADR-201 §1). Mirrors
// GetBudget: a cached host with no retry rules returns (nil, true) so the
// caller can tell "no rules" from "not loaded".
func (c *EdgeRuleCache) GetRetry(host string) ([]EdgeRuleRetryResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Retry == nil {
		return nil, true
	}
	out := make([]EdgeRuleRetryResolved, len(entry.Retry))
	copy(out, entry.Retry)
	return out, true
}

// GetCircuitBreaker returns the per-host kind=circuit_breaker slice
// (ADR-201 §2).
func (c *EdgeRuleCache) GetCircuitBreaker(host string) ([]EdgeRuleCircuitBreakerResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.CircuitBreaker == nil {
		return nil, true
	}
	out := make([]EdgeRuleCircuitBreakerResolved, len(entry.CircuitBreaker))
	copy(out, entry.CircuitBreaker)
	return out, true
}

// GetCache returns the per-host cache-rule slice (ADR-122).
// nil, false = no entry for host (cmd-side loader needs to
// populate it via PutEntry); nil, true = entry exists but has
// no cache rules (applyEdgeRuleCache falls back to "no cache
// rule" → cache miss); non-nil, true = priority-ordered
// slice for applyEdgeRuleCache to consult.
//
// Same defensive-copy discipline as GetBudget above: the
// returned slice is a fresh backing array so a racing Put
// (db.NotifyEdgeRuleChanged) does not mutate the slice the
// applier is iterating.
func (c *EdgeRuleCache) GetCache(host string) ([]EdgeRuleCacheResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Cache == nil {
		return nil, true
	}
	src := entry.Cache
	out := make([]EdgeRuleCacheResolved, len(src))
	copy(out, src)
	return out, true
}

// GetRespond returns a defensive copy of the compiled preview-response rules
// for a host.
func (c *EdgeRuleCache) GetRespond(host string) ([]EdgeRuleRespondResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Respond == nil {
		return nil, true
	}
	out := make([]EdgeRuleRespondResolved, len(entry.Respond))
	for i := range entry.Respond {
		out[i] = entry.Respond[i]
		out[i].Body = slices.Clone(entry.Respond[i].Body)
	}
	return out, true
}

// GetAsync returns a defensive copy of the compiled kind=async rules.
func (c *EdgeRuleCache) GetAsync(host string) ([]EdgeRuleAsyncResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Async == nil {
		return nil, true
	}
	return slices.Clone(entry.Async), true
}

// GetWAF returns a defensive copy of the compiled kind=waf rules.
func (c *EdgeRuleCache) GetWAF(host string) ([]EdgeRuleWAFResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.WAF == nil {
		return nil, true
	}
	return slices.Clone(entry.WAF), true
}

// GetChallenge returns a defensive copy of the compiled kind=challenge rules.
// GetPenalty returns ruleID's penalty box for host. hit reports a cached
// entry; found reports that the rule has an enforced penalty there.
func (c *EdgeRuleCache) GetPenalty(host, ruleID string) (p api.EdgeRulePenalty, found, hit bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return api.EdgeRulePenalty{}, false, false
	}
	p, found = entry.Penalties[ruleID]
	return p, found, true
}

func (c *EdgeRuleCache) GetChallenge(host string) ([]EdgeRuleChallengeResolved, bool) {
	entry, ok := c.getEntry(host)
	if !ok {
		return nil, false
	}
	if entry.Challenge == nil {
		return nil, true
	}
	return slices.Clone(entry.Challenge), true
}

// getEntry promotes the entry on hit and returns it. Internal —
// the Get* family wraps this so each returns a typed slice.
//
// Lock discipline (ADR-091 hardening PR-A): RLock for the entry
// fetch + value-copy, Lock only for the MoveToFront (a
// container/list O(1) mutation that must be exclusive). The pattern
// mirrors pkg/gateway/public_auth_cache.go:130-147 (fast-path
// RLock + slow-path Lock-on-evict with double-checked re-acquire).
// A racing Put between the RUnlock and the Lock may have replaced
// the entry (or evicted it); the post-re-acquire `el, ok := …`
// re-check handles that case — if the host is gone, the caller
// sees a clean miss and the loader re-hits PG on the next Get.
func (c *EdgeRuleCache) getEntry(host string) (*HostEntry, bool) {
	c.mu.RLock()
	_, ok := c.byID[host]
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Re-check under the write lock: a concurrent Reset / Put may
	// have evicted or replaced the entry between RUnlock and Lock.
	// container/list addresses are stable across Reset (we re-init
	// ll but the old elements are unreachable), so it's enough to
	// look the element up by the host key again and discard the
	// pre-Lock value. The discard is intentional — staticcheck
	// (SA4006) flags the pre-Lock `el` as unused otherwise.
	el, ok := c.byID[host]
	if !ok {
		return nil, false
	}
	entry := el.Value.(*HostEntry)
	if !entry.expiresAt.IsZero() && !c.now().Before(entry.expiresAt) {
		// Expired entries stay resident (LRU-bounded) as the
		// last-known-good set GetLastKnownHost serves on a failed reload.
		return nil, false
	}
	c.ll.MoveToFront(el)
	c.touchAppLocked(entry)
	return entry, true
}

// touchAppLocked marks entry most recently used within its app's share.
func (c *EdgeRuleCache) touchAppLocked(entry *HostEntry) {
	if entry.appEl == nil {
		return
	}
	if apps := c.apps[entry.cacheApp]; apps != nil {
		apps.MoveToFront(entry.appEl)
	}
}

// Put caches a successfully loaded rule set. Nil means no usable result;
// an empty set is a negative entry with a bounded lifetime (ADR-160).
func (c *EdgeRuleCache) Put(host string, entry *HostEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(host, entry)
}

// Generation fences a database read against invalidation while it is in flight.
func (c *EdgeRuleCache) Generation() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.generation
}

// PutIfGeneration does not repopulate the cache with a read started before Reset.
func (c *EdgeRuleCache) PutIfGeneration(host string, entry *HostEntry, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation == generation {
		c.putLocked(host, entry)
	}
}

func (c *EdgeRuleCache) putLocked(host string, entry *HostEntry) {
	if entry == nil {
		return
	}
	// Cache metadata belongs to this insertion, not to the loader's result.
	cached := *entry
	cached.Host = host
	cached.expiresAt = c.now().Add(edgeRuleCacheTTL)
	if !cached.NotAfter.IsZero() && cached.NotAfter.Before(cached.expiresAt) {
		cached.expiresAt = cached.NotAfter
	}
	if el, ok := c.byID[host]; ok {
		prev := el.Value.(*HostEntry)
		cached.cacheApp, cached.appEl = prev.cacheApp, prev.appEl
		el.Value = &cached
		c.ll.MoveToFront(el)
		c.touchAppLocked(&cached)
		return
	}
	el := c.ll.PushFront(&cached)
	c.byID[host] = el
	cached.cacheApp = edgeRuleCacheKeyApp(host)
	apps := c.apps[cached.cacheApp]
	if apps == nil {
		apps = list.New()
		c.apps[cached.cacheApp] = apps
	}
	cached.appEl = apps.PushFront(el)
	if apps.Len() > c.appCap {
		c.removeElement(apps.Back().Value.(*list.Element))
	}
	if c.ll.Len() > c.cap {
		c.evictLRU()
	}
}

// Reset drops every cached entry. gatewayd-internal calls this on
// `db.NotifyEdgeRuleChanged` (mirrors `PGBackend.FlushRoutes`).
func (c *EdgeRuleCache) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.logInvalidationLocked(edgeRuleInvalidation{all: true})
	c.ll.Init()
	c.byID = map[string]*list.Element{}
	c.apps = map[string]*list.List{}
}

// invalidateLocked advances the generation, logs inv and drops the sets it
// covers.
func (c *EdgeRuleCache) invalidateLocked(inv edgeRuleInvalidation) {
	c.logInvalidationLocked(inv)
	for key, el := range c.byID {
		entry := el.Value.(*HostEntry)
		if inv.covers(key, entry.owner, entry.inheritedApp) {
			c.removeElement(el)
		}
	}
}

func (c *EdgeRuleCache) logInvalidationLocked(inv edgeRuleInvalidation) {
	c.generation++
	inv.generation = c.generation
	if len(c.invalidations) == edgeRuleInvalidationLog {
		c.invalidations = append(c.invalidations[:0], c.invalidations[1:]...)
	}
	c.invalidations = append(c.invalidations, inv)
}

// UnchangedSince reports the current generation and whether no invalidation
// after since can have changed a set the request has pinned, or entry, about
// to be pinned under key (entry may be nil). A Reset, or a history older than
// the log, counts as a change. Another host's or another account's rule
// change leaves the request's sets as they were, so it does not refuse the
// request's next pin (ADR-570's snapshot, scoped like the invalidation).
func (c *EdgeRuleCache) UnchangedSince(ctx context.Context, since uint64, key string, entry *HostEntry) (uint64, bool) {
	type scope struct{ key, owner, inheritedApp string }
	pinned, _ := ctx.Value(pinnedEdgePoliciesKey{}).(map[string]*edgePolicySnapshot)
	scopes := make([]scope, 0, len(pinned)+1)
	for pinnedKey, snapshot := range pinned {
		scopes = append(scopes, scope{pinnedKey, snapshot.owner, snapshot.inheritedApp})
	}
	if entry != nil {
		scopes = append(scopes, scope{key, entry.owner, entry.inheritedApp})
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if since == c.generation {
		return c.generation, true
	}
	if since > c.generation || len(c.invalidations) == 0 || c.invalidations[0].generation > since+1 {
		return c.generation, false
	}
	for _, inv := range c.invalidations {
		if inv.generation <= since {
			continue
		}
		for _, s := range scopes {
			if inv.covers(s.key, s.owner, s.inheritedApp) {
				return c.generation, false
			}
		}
	}
	return c.generation, true
}

// InvalidateHosts drops the cached entries (current and last-known) for every
// host matched by one of the mutated rules' match_host patterns. A rule only
// ever applies to hosts its pattern matches, so entries for other hosts cannot
// have changed; dropping just these keeps one tenant's rule edit from
// flushing every other tenant's compiled rules fleet-wide. An empty pattern
// list means the scope is unknown and falls back to Reset. The generation
// still advances so no read started before this call can repopulate a
// dropped host with pre-mutation rules.
func (c *EdgeRuleCache) InvalidateHosts(patterns []string) {
	if len(patterns) == 0 {
		c.Reset()
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateLocked(edgeRuleInvalidation{patterns: slices.Clone(patterns)})
}

// EdgeRuleHostPatternMatches reports whether a rule's match_host pattern
// ("*", "*.example.com", or an exact host) covers host, case-insensitively.
// It mirrors the store's LIKE translation and the gateway's glob recheck.
func EdgeRuleHostPatternMatches(pattern, host string) bool {
	return api.EdgeRuleHostMatches(pattern, host)
}

// HasHost reports whether a current (unexpired) set is cached for key,
// without copying it.
func (c *EdgeRuleCache) HasHost(key string) bool {
	_, ok := c.getEntry(key)
	return ok
}

// SetOwner records the account whose rules the set holds; the loader calls it
// when it read only that account's rules.
func (e *HostEntry) SetOwner(accountID string) { e.owner = accountID }

// SetInheritedApp records the production app whose app-wide rules a preview's
// set holds; the loader calls it for a preview.
func (e *HostEntry) SetInheritedApp(appID string) { e.inheritedApp = appID }

// InvalidateAccountHosts drops the cached entries (current and last-known)
// that one account's rule mutation can have changed: entries holding that
// account's rules, or every account's, whose host one of patterns covers.
// The app-wide pattern ("@app") covers only appID's entries. Another
// account's owned entries cannot hold the mutated rule and are kept, so one
// tenant's edit of a "*" or "@app" rule no longer flushes the fleet's
// compiled rules. An empty account falls back to InvalidateHosts.
func (c *EdgeRuleCache) InvalidateAccountHosts(accountID, appID string, patterns []string) {
	if accountID == "" {
		c.InvalidateHosts(patterns)
		return
	}
	if len(patterns) == 0 {
		c.Reset()
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateLocked(edgeRuleInvalidation{accountID: accountID, appID: appID, patterns: slices.Clone(patterns)})
}

// Len returns the number of cached host entries.
func (c *EdgeRuleCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

func (c *EdgeRuleCache) evictLRU() {
	if el := c.ll.Back(); el != nil {
		c.removeElement(el)
	}
}

func (c *EdgeRuleCache) removeElement(el *list.Element) {
	c.ll.Remove(el)
	entry := el.Value.(*HostEntry)
	delete(c.byID, entry.Host)
	if apps := c.apps[entry.cacheApp]; apps != nil && entry.appEl != nil {
		apps.Remove(entry.appEl)
		if apps.Len() == 0 {
			delete(c.apps, entry.cacheApp)
		}
	}
}

// EdgeRuleMatcher is the narrow contract the gateway handler uses
// to consult per-request edge rules. Implementations MUST be safe
// for concurrent use. PR 5 widens with MatchCORS / MatchJWT / MatchIP
// on top of the same shape. Future kind matchers embed a
// `noOpEdgeRuleMatcher` to inherit the no-op default.
//
// MatchRoute returns the highest-priority `kind=route` rule whose
// host, path, and method match the inbound request, or nil if no
// rule applies. The caller (handler.go) substitutes the resolved
// target App for the inbound-host's App before downstream gates run.
//
// MatchRewrite / MatchRedirect / MatchHeaders are the PR 4 per-kind
// matchers. Same priority-ASC + path/methods filter shape as
// MatchRoute; each returns the highest-priority rule of its kind
// that matches the inbound (host, path, method), or nil on miss.
//
// MatchCORS / MatchJWT / MatchIP are the PR 5 security-gate
// matchers. Same priority-ASC + path/methods filter shape; the
// appliers (handler.go) decide whether to short-circuit, stamp
// headers, or write 401/403 on a hit.
//
// MatchValidate is the PR-B matcher for the kind=validate subset.
// The applier buffers r.Body and consults pkg/edgevalidate.Validator
// via the cmd-side adapter; the matcher itself only resolves the
// highest-priority matching rule (no body read here — that lives
// in handler.go to keep pkg/gateway free of io.Reader juggling).
//
// Reset drops every cached entry. Called by the gatewayd notify
// loop on `db.NotifyEdgeRuleChanged`.
type EdgeRuleMatcher interface {
	// Converging reports whether a two-phase fleet policy mutation by
	// ownerAccountID (the account owning the app the host resolves to; ""
	// when none claims it) is pending on the hostname: prepared, not yet
	// applied here. Another account's mutation never covers an owned host,
	// and an app-wide (@app) mutation covers only ownerAppID's hosts. The
	// host keeps serving its current rules meanwhile
	// (ADR-20261101141123); only a route rule whose target stopped
	// resolving fails closed instead of falling back to the source app.
	Converging(host, ownerAccountID, ownerAppID string) bool
	MatchRoute(ctx context.Context, host, path, method string) *EdgeRuleResolved
	MatchRewrite(ctx context.Context, host, path, method string) *EdgeRuleRewriteResolved
	MatchRedirect(ctx context.Context, host, path, method string) *EdgeRuleRedirectResolved
	MatchHeaders(ctx context.Context, host, path, method string) *EdgeRuleHeadersResolved
	MatchCORS(ctx context.Context, host, path, method string) *EdgeRuleCORSResolved
	MatchJWT(ctx context.Context, host, path, method string) *EdgeRuleJWTResolved
	MatchIP(ctx context.Context, host, path, method string) *EdgeRuleIPResolved
	MatchValidate(ctx context.Context, host, path, method string) *EdgeRuleValidateResolved
	MatchLimit(ctx context.Context, host, path, method string) *EdgeRuleLimitResolved
	MatchMaintenance(ctx context.Context, host, path, method string) *EdgeRuleMaintenanceResolved
	MatchGeo(ctx context.Context, host, path, method string) *EdgeRuleGeoResolved
	MatchThrottle(ctx context.Context, host, path, method string) *EdgeRuleThrottleResolved
	// MatchBudget is the ADR-093 matcher for the kind=budget
	// subset. The applier stamps the per-rule BudgetMs onto the
	// inbound ctx via reqbudget.WithRemaining; the matcher itself
	// only resolves the highest-priority matching rule (no budget
	// math here — that lives in handler.go's applyEdgeRuleBudget
	// + reqbudget.WithRemaining so the per-hop remaining-time
	// propagation logic stays in one place).
	MatchBudget(ctx context.Context, host, path, method string) *EdgeRuleBudgetResolved
	// MatchCache is the ADR-122 matcher for the kind=cache
	// subset. The applier (handler.go::applyEdgeRuleCache) reads
	// the matched rule's MaxAgeSeconds / StaleIfErrorSeconds /
	// VaryOn and consults the in-process ResponseCache; the
	// matcher itself only resolves the highest-priority matching
	// rule (the cache key + storage live in handler.go so the
	// wake-gate interaction stays in one place).
	MatchCache(ctx context.Context, host, path, method string) *EdgeRuleCacheResolved
	MatchRespond(ctx context.Context, host, path, method string) *EdgeRuleRespondResolved
	// MatchRetry and MatchCircuitBreaker are the ADR-201 matchers. Like
	// every matcher here they only resolve the highest-priority matching
	// rule; the replay loop lives in pkg/gateway/retry.go and the breaker
	// state machine in pkg/circuit, so the matching and the mechanism stay
	// separable.
	MatchRetry(ctx context.Context, host, path, method string) *EdgeRuleRetryResolved
	MatchCircuitBreaker(ctx context.Context, host, path, method string) *EdgeRuleCircuitBreakerResolved
	Reset()
}

// EdgeRuleAuditor is the narrow emit-only slice the matcher uses
// to record rule firings. Declared locally so pkg/gateway doesn't
// import cmd/* (avoid a reverse dep) and so tests can inject a
// counting fake. Best-effort semantics — the matcher never blocks
// a request on a failed emit (mirrors RequireAuthnAuditor at
// `pkg/gateway/handler.go:194-204`).
type EdgeRuleAuditor interface {
	Emit(ctx context.Context, kind string, subject *string, data map[string]any)
}

// JWTVerifier (ADR-091 / issue #561 PR 5) is the narrow surface
// pkg/gateway uses for kind=jwt verification. The cmd-side wires the
// pkg/edgejwks.Verifier via a thin adapter that conforms to this
// interface; pkg/gateway itself never imports pkg/edgejwks, so
// the dep direction stays one-way (gateway is a leaf, like
// pkg/auth.Middleware being consumed by the daemons but not
// importing cmd-side state types).
//
// rawToken is the stripped bearer suffix (no "Bearer " prefix) —
// handler.go does strings.TrimPrefix before calling. The verifier
// looks up the rule's JWKSURL in its per-URL cache, fetches the
// keyset if needed, picks the right key by kid, verifies the
// signature + exp + iss + aud + required_claims, and returns the
// parsed claims. Errors are package sentinels (edgejwks.ErrJWT*)
// so handler.go can map them to distinct audit + metric outcomes.
type JWTVerifier interface {
	Verify(ctx context.Context, rawToken string, rule *EdgeRuleJWTResolved) (claims *JWTClaims, err error)
}

// ErrJWTKeysUnavailable is returned (wrapped) by a JWTVerifier when the
// rule's signing keys could not be fetched and no usable cached copy exists.
// The token was never judged, so the gateway answers 503, not 401.
var ErrJWTKeysUnavailable = errors.New("gateway: jwt signing keys unavailable")

// JWTClaims is the parsed subset pkg/gateway cares about. Mirrors
// pkg/edgejwks.Claims (same field set; pkg/gateway doesn't import
// pkg/edgejwks so the struct is duplicated here — drift would
// surface as a mismatch when the cmd-side adapter copies the
// fields over, which is intentional).
//
// Custom is the bounded string→string subset of safe top-level scalar
// claims in the verified token (pkg/edgejwks.Claims.Custom). It is
// populated independently of the JWT rule's required_claims. Phase 3
// (ADR-104, issue #881 Phase 3) threads this through to applyEdgeRuleThrottle so a
// rule with key_by="jwt_claim" can look up the named claim value
// for bucket-key construction. Pre-Phase-3 code never read Custom
// — adding the field is a non-breaking widening; zero-value (nil)
// is the prior behaviour.
type JWTClaims struct {
	Subject string
	Issuer  string
	Aud     []string
	Exp     time.Time
	Custom  map[string]string
}

// EdgeValidateIn is the per-call input the Validator consults. The
// applier (handler.go) buffers r.Body into Body (preserving the
// body for the proxy leg via r.Body = io.NopCloser(bytes.NewReader))
// before calling. ContentType is r.Header.Get("Content-Type") at
// the time of the call.
//
// The shape mirrors pkg/edgevalidate.In exactly. pkg/gateway keeps
// its own copy because pkg/gateway has no dep on pkg/edgevalidate
// (mirrors the JWTClaims discipline above); drift would surface
// at the cmd-side adapter when it copies fields.
type EdgeValidateIn struct {
	Body        []byte
	ContentType string
	Schema      []byte // parameter source when Digest overrides the body schema
	// Digest, when set, selects a compiled parameter schema instead of
	// the rule's body SchemaDigest.
	Digest *[32]byte
}

// EdgeValidateFieldError is one per-field entry of a validation
// failure. Mirrors pkg/edgevalidate.FieldError exactly. The handler
// lifts it into api.FieldError on the 422 problem+json; pkg/api
// owns the wire-shape definition so customers see one shape across
// rules.
type EdgeValidateFieldError struct {
	Field    string
	Expected string
	Got      string
}

// Reason (issue #975 #3 / Mega-Foundation #979-a) maps the
// schema-side keyword the validator reported to the bounded
// taxonomy the gateway metric uses. The mapping is the same as
// pkg/edgevalidate.FieldError.Reason — duplicated here so the
// gateway-side wrapper doesn't need to import its validator
// backend. Keeping the two in lockstep is the test's
// responsibility (see pkg/gateway/edge_rules_test.go).
func (fe *EdgeValidateFieldError) Reason() string {
	if fe == nil {
		return reasonOther
	}
	switch fe.Expected {
	case "required":
		return "required_missing"
	case "type":
		return "type_mismatch"
	case "additionalProperties":
		return "additional_properties_not_allowed"
	case "enum":
		return "enum_violation"
	case "format":
		return "format_violation"
	}
	return reasonOther
}

// EdgeValidateResult is the per-call outcome of Validator.Validate.
// OK is true on match; FirstError is non-nil only on mismatch.
// SchemaDigest is always populated so the handler can tag
// audit/metric events without re-hashing.
type EdgeValidateResult struct {
	OK           bool
	SchemaDigest [32]byte
	FirstError   *EdgeValidateFieldError
}

// Validator (PR-B) is the narrow surface pkg/gateway uses for
// kind=validate validation. The cmd-side wires the
// pkg/edgevalidate.Manager via a thin adapter that conforms to this
// interface; pkg/gateway itself never imports pkg/edgevalidate, so
// the dep direction stays one-way (gateway is a leaf, like with
// pkg/edgejwks).
//
// The validator is consulted AFTER the body has been buffered
// (handler.go is responsible for the read). Errors are package
// sentinels (ErrSchemaInvalid / ErrSchemaExternalRef /
// ErrSchemaEmpty / ErrSchemaTooLarge); the handler maps them to
// distinct audit + metric outcomes.
//
// nil-safe: the Handler field is nil in dev mode and applyEdgeRuleValidate
// short-circuits when nil.
type Validator interface {
	Validate(ctx context.Context, req *EdgeValidateIn, rule *EdgeRuleValidateResolved) (*EdgeValidateResult, error)
}

// Edge-validate sentinels, declared in pkg/gateway so the handler
// can errors.Is them without importing pkg/edgevalidate. The
// cmd-side adapter (cmd/gatewayd-internal/edge_validate.go)
// wraps pkg/edgevalidate.Err* sentinels into these when
// forwarding errors up through Validator.Validate.
//
// Why duplicate rather than re-export: pkg/edgevalidate is the
// canonical source of truth for the underlying library; pkg/gateway
// owns the applier-side error vocabulary. Drift would surface as
// a missing sentinel when the adapter forgets to wrap, which is
// intentional (the applier would see the literal error message
// in the 500 audit row).
var (
	ErrValidateSchemaInvalid     = errors.New("edgevalidate: schema is invalid")
	ErrValidateSchemaEmpty       = errors.New("edgevalidate: schema is empty")
	ErrValidateSchemaTooLarge    = errors.New("edgevalidate: schema exceeds MaxSchemaBytes")
	ErrValidateSchemaExternalRef = errors.New("edgevalidate: schema contains an external $ref or $id")
)

// noOpEdgeRuleMatcher is the default Embedding target the matcher
// implementations use to inherit default no-op behavior for the
// kinds they don't ship. Today's production impl
// `cmd/gatewayd-internal.edgeRules` doesn't embed it (PR 5 ships
// all Match* methods); the type exists for the
// forward-compatible interface shape so a future kind's impl can
// embed it and only override the kinds it ships.
type noOpEdgeRuleMatcher struct{}

func (noOpEdgeRuleMatcher) Converging(string, string, string) bool { return false }

func (noOpEdgeRuleMatcher) MatchRetry(context.Context, string, string, string) *EdgeRuleRetryResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchCircuitBreaker(context.Context, string, string, string) *EdgeRuleCircuitBreakerResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchRoute(context.Context, string, string, string) *EdgeRuleResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchRewrite(context.Context, string, string, string) *EdgeRuleRewriteResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchRedirect(context.Context, string, string, string) *EdgeRuleRedirectResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchHeaders(context.Context, string, string, string) *EdgeRuleHeadersResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchCORS(context.Context, string, string, string) *EdgeRuleCORSResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchJWT(context.Context, string, string, string) *EdgeRuleJWTResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchIP(context.Context, string, string, string) *EdgeRuleIPResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchValidate(context.Context, string, string, string) *EdgeRuleValidateResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchLimit(context.Context, string, string, string) *EdgeRuleLimitResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchMaintenance(context.Context, string, string, string) *EdgeRuleMaintenanceResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchGeo(context.Context, string, string, string) *EdgeRuleGeoResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchThrottle(context.Context, string, string, string) *EdgeRuleThrottleResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchBudget(context.Context, string, string, string) *EdgeRuleBudgetResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchCache(context.Context, string, string, string) *EdgeRuleCacheResolved {
	return nil
}
func (noOpEdgeRuleMatcher) MatchRespond(context.Context, string, string, string) *EdgeRuleRespondResolved {
	return nil
}
func (noOpEdgeRuleMatcher) Reset() {}

// ResolveTargetApp is the `AppBySlug` closure the matcher needs to
// swap the gateway.App when a `kind=route` rule fires. Production
// wraps `state.Store.AppBySlug` (`pkg/state/store.go:890`) at
// `cmd/gatewayd-internal/run.go`. The closure returns `(App{}, false)`
// when the slug is not found or the target is cross-account — the
// matcher emits `edge_rule.route_blocked` audit + `outcome=blocked`
// metric in that case (defense-in-depth on top of the apid create-
// time same-account guarantee at
// `cmd/apid/handlers_edge_rules.go:184-201`).
type ResolveTargetApp func(ctx context.Context, slug string) (App, bool)

// ResolveTargetAppPolicy retains authoritative read failures for production.
type ResolveTargetAppPolicy func(ctx context.Context, slug string) (App, bool, error)

// PickFirstRouteMatch is the pure-Go filter used by
// cmd/gatewayd-internal/edge_rules.go::gatewaydEdgeRules.MatchRoute
// after the cache returns the priority-ordered slice. Exported so
// the production loader (cmd-side) can call it without poking at
// the unexported helper, and pinned in pkg/gateway unit tests so
// the production filter can't silently drift. Walks the slice
// priority-ASC (lower number = earlier = first-match-wins) and
// returns the first rule whose path glob + methods filter match.
//
// methods filter:
//
//   - empty map = any method matches
//   - non-empty map = request method MUST be present (case-folded
//     to upper by the loader; HTTP method names are
//     case-sensitive per RFC 7231 §4.1 but the gateway stores
//     them upper-cased via state.EdgeRuleResponse.MatchMethods)
//   - the request's own method is matched as-given (the handler
//     passes r.Method which Go returns upper-case)
//
// path glob: passed through stdlib path.Match; "" = match all;
// "*" = match all; "/api/*" = prefix-wildcard on the second
// segment.
func PickFirstRouteMatch(rules []EdgeRuleResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleResolved {
	return pickFirstMatch(rules, path, method, requestHeaders...)
}

// PickFirstRewriteMatch / PickFirstRedirectMatch / PickFirstHeadersMatch
// are the PR 4 per-kind mirrors of PickFirstRouteMatch. Same shape:
// priority-ASC walk, methods filter (O(1) via map lookup), path glob
// via path.Match. Each is called from its own gatewaydEdgeRules
// Match* method after the cache returns the priority-ordered slice.
// Generics are deliberately avoided here — three small private copies
// keep the filter logic in pkg/gateway unit tests without exposing a
// generic helper the wider codebase doesn't need.
//
// Exported so the cmd-side loader (cmd/gatewayd-internal/edge_rules.go)
// can call them without poking at unexported helpers.
func PickFirstRewriteMatch(rules []EdgeRuleRewriteResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleRewriteResolved {
	for i := range rules {
		r := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(r.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if r.Methods != nil && !r.Methods[method] {
			continue
		}
		if r.PathGlob != "" {
			ok, _ := pathGlobMatch(r.PathGlob, path)
			if !ok {
				continue
			}
		}
		return r
	}
	return nil
}

func PickFirstRedirectMatch(rules []EdgeRuleRedirectResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleRedirectResolved {
	for i := range rules {
		r := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(r.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if r.Methods != nil && !r.Methods[method] {
			continue
		}
		if r.PathGlob != "" {
			ok, _ := pathGlobMatch(r.PathGlob, path)
			if !ok {
				continue
			}
		}
		return r
	}
	return nil
}

func PickFirstHeadersMatch(rules []EdgeRuleHeadersResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleHeadersResolved {
	for i := range rules {
		r := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(r.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if r.Methods != nil && !r.Methods[method] {
			continue
		}
		if r.PathGlob != "" {
			ok, _ := pathGlobMatch(r.PathGlob, path)
			if !ok {
				continue
			}
		}
		return r
	}
	return nil
}

// PickFirstCORSMatch / PickFirstJWTMatch / PickFirstIPMatch are the
// PR 5 per-kind mirrors of PickFirstRouteMatch. Same shape:
// priority-ASC walk, methods filter (O(1) via map lookup), path glob
// via path.Match. Each is called from its own gatewaydEdgeRules
// Match* method after the cache returns the priority-ordered slice.
// Three small copies keep the per-kind return types precise without
// paying for a runtime-type assertion on every request.
func PickFirstCORSMatch(rules []EdgeRuleCORSResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleCORSResolved {
	for i := range rules {
		r := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(r.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if r.Methods != nil && !r.Methods[method] {
			continue
		}
		if r.PathGlob != "" {
			ok, _ := pathGlobMatch(r.PathGlob, path)
			if !ok {
				continue
			}
		}
		return r
	}
	return nil
}

func PickFirstJWTMatch(rules []EdgeRuleJWTResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleJWTResolved {
	for i := range rules {
		r := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(r.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if !protectiveMethodMatch(r.Methods, method) {
			continue
		}
		if r.PathGlob != "" {
			ok, _ := protectivePathMatch(r.PathGlob, path)
			if !ok {
				continue
			}
		}
		return r
	}
	return nil
}

func PickFirstIPMatch(rules []EdgeRuleIPResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleIPResolved {
	for i := range rules {
		r := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(r.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if !protectiveMethodMatch(r.Methods, method) {
			continue
		}
		if r.PathGlob != "" {
			ok, _ := protectivePathMatch(r.PathGlob, path)
			if !ok {
				continue
			}
		}
		return r
	}
	return nil
}

// PickFirstValidateMatch is the PR-B mirror of PickFirstIPMatch.
// Same priority-ASC + methods + path-glob filter shape; returns
// the highest-priority matching validate rule, or nil on miss.
// The body read + schema lookup happens in handler.go.
func PickFirstValidateMatch(rules []EdgeRuleValidateResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleValidateResolved {
	for i := range rules {
		r := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(r.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if !protectiveMethodMatch(r.Methods, method) {
			continue
		}
		if r.PathGlob != "" {
			ok, _ := protectivePathMatch(r.PathGlob, path)
			if !ok {
				continue
			}
		}
		return r
	}
	return nil
}

// PickFirstGeoMatch is the §4.1.2.8b matcher for kind=geo
// (ADR-091 D21). Mirrors PickFirstIPMatch's priority-ASC +
// path/methods filter; the actual country-code lookup against
// the inbound client IP happens in applyEdgeRuleGeo (handler.go)
// AFTER path/methods match — the lookup is the gate's expensive
// step, so we short-circuit on a non-matching path-glob before
// paying it.
func PickFirstGeoMatch(rules []EdgeRuleGeoResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleGeoResolved {
	for i := range rules {
		r := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(r.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if !protectiveMethodMatch(r.Methods, method) {
			continue
		}
		if r.PathGlob != "" {
			ok, _ := protectivePathMatch(r.PathGlob, path)
			if !ok {
				continue
			}
		}
		return r
	}
	return nil
}

// pickFirstMatch is the route-specific helper. Generic over the
// resolved type via the small interface below so we avoid three
// near-identical loops in the common-case MatchRoute path.
//
// All four pick* helpers (pickFirstMatch for route +
// pickFirstRewriteMatch / pickFirstRedirectMatch / pickFirstHeadersMatch)
// share the same filter semantics — methods map, path glob, first hit.
// Splitting them keeps the per-kind return types precise without
// paying for a runtime-type assertion on every request.
func pickFirstMatch(rules []EdgeRuleResolved, path, method string, requestHeaders ...http.Header) *EdgeRuleResolved {
	for i := range rules {
		r := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(r.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if r.Methods != nil && !r.Methods[method] {
			continue
		}
		if r.PathGlob != "" {
			ok, _ := pathGlobMatch(r.PathGlob, path)
			if !ok {
				continue
			}
		}
		return r
	}
	return nil
}

// protectivePathMatch is pathGlobMatch for gates that deny or constrain
// (kind=jwt, ip, geo, limit, throttle, validate, maintenance): the rule
// applies when the raw path, its dot-segment/duplicate-slash normalized
// form, or either compared case-insensitively matches. Frameworks that
// normalize before routing would otherwise serve /public/../admin/x or
// //admin/x as /admin/x, and case-insensitive routers (Express, ASP.NET,
// many Windows-hosted stacks) serve /ADMIN/x as /admin/x, while the gate
// compared the raw string and let the request through unchecked. Every
// extra form only ever adds protection; non-protective kinds (headers,
// cors, cache, redirect, ...) keep exact matching so they never widen.
// The implementation lives in pkg/api so the trace simulator shares it.
func protectivePathMatch(glob, p string) (bool, error) {
	return api.MatchProtectiveEdgeRulePath(glob, p)
}

// protectiveMethodMatch is the method selector for the same gates: a rule
// that lists GET also covers HEAD, because servers answer HEAD with the GET
// handler (Go's net/http, Express, Rails and most others), so a HEAD request
// reached the app past a GET-only jwt or ip rule (ADR-091 amendment
// 2026-10-28). nil methods match every method. The trace simulator mirrors it
// (edgeruletrace.ruleMethodMatches).
func protectiveMethodMatch(methods map[string]bool, method string) bool {
	return methods == nil || methods[method] || method == http.MethodHead && methods[http.MethodGet]
}

// pathGlobMatch is a tiny adapter over stdlib path.Match that
// honours the two sentinel patterns the gateway rules allow:
// "" (any path) and "*" (any path). Stdlib path.Match treats
// both as errors for the empty / star input, so we short-circuit.
func pathGlobMatch(glob, p string) (bool, error) {
	return api.MatchEdgeRulePath(glob, p)
}
