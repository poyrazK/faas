package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"golang.org/x/sync/singleflight"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/circuit"
	"github.com/onebox-faas/faas/pkg/gateway/drain"
	"github.com/onebox-faas/faas/pkg/gateway/egresssink"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/realtime"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/trafficdeadline"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
	"github.com/onebox-faas/faas/pkg/usageoutbox"
	"github.com/onebox-faas/faas/pkg/wire"
)

// ResolveSlugFn (ADR-093) is the (slug → appID) resolver the
// control-listener /v1/internal/apps/{slug}/routes handler uses
// to translate the path segment into the appID the in-process
// route-set map keys on. Production wires a closure that consults
// the same apps table apid used to register the app — the
// control listener is loopback-only so it does NOT open its own
// Postgres connection (ADR-070 single-purpose control mux). The
// first request after a freshly-started gatewayd sees an empty
// Routes array until the in-process cache hydrates; the dashboard
// treats that as "no traffic yet" (matches the existing
// /v1/internal/quota empty-state contract).
//
// ok=false is a clean "slug not registered"; the handler renders
// an empty Routes array rather than 404 so the dashboard doesn't
// distinguish "unknown slug" from "no traffic yet" (avoiding an
// enumeration oracle on the loopback surface).
type ResolveSlugFn func(slug string) (appID string, ok bool)

// AppType distinguishes a request-mode App from a Function at the gateway
// boundary. The values mirror state.AppType without importing pkg/state into
// this package.
type AppType string

const (
	AppTypeApp      AppType = "app"
	AppTypeFunction AppType = "function"
)

// wakeResponseValue maps the routing outcome to the public wake-tier header.
// A request that reused an existing target is hot even when WakeMethod is the
// zero value; a newly admitted request is restored or cold according to the
// scheduler result. Unknown admitted methods fail closed to the conservative
// cold label rather than claiming a warm response.
func wakeResponseValue(cold bool, method WakeMethod) string {
	if !cold {
		return wire.HotWakeValue
	}
	if method == WakeMethodSnapshotRestore {
		return wire.RestoredWakeValue
	}
	return wire.ColdWakeValue
}

// App is the routing target for a hostname.
type App struct {
	ID              string
	ResourceOwnerID string // aggregate policy subject; empty falls back to AccountID in older adapters
	AccountID       string // joined in pgRouter.toApp; empty only in fakeBackend unit tests (ADR-040)
	// EdgeRuleScope is the organization owning a company app, "" for a
	// personal app (state.AppEdgeRuleScope). A route rule may only send
	// traffic to an app of its own scope (ADR-091 amendment 2026-10-31).
	EdgeRuleScope string
	// Private verifier inputs; only the effective fingerprint leaves the gateway.
	PublicPolicySource     *PublicAppPolicySource   `json:",omitempty"`
	PublicRouteSource      *PublicRouteSourcePolicy `json:",omitempty"`
	ImportedRoutePolicy    *ImportedRoutePolicy     `json:",omitempty"`
	PublicCompiledPolicies map[string]*HostEntry    `json:"-"`
	// Host-specific tenant surface binding. Never store these in the shared
	// app cache: one app can serve several independent customer hostnames.
	RoutedSurfaceID  string
	PlatformTenantID string
	// WAFEmergencyExclusions are the WAF emergency rules (GM-NNNN ids) the
	// app's owner excluded; the in-path check skips them (ADR-20261202210153).
	WAFEmergencyExclusions []string `json:",omitempty"`
	// SecurityQuarantined is set when the live deployment has a durable
	// security_scan_regressed parking reason. The edge rejects requests before
	// auth, wake, or proxy work so a stale target cannot serve after quarantine.
	SecurityQuarantined bool
	// A known stage under preparation has no stable serving graph. Reject
	// before authentication, edge answers, admission or any production fallback.
	EnvironmentNotReady bool
	// Visibility controls public edge routing. Internal apps are deliberately
	// omitted by the public hostname resolver; service-proxy resolution uses
	// the app store directly and remains available to authenticated callers.
	Visibility api.AppVisibility
	// AccountStatus is the joined account lifecycle. Empty preserves legacy
	// test fixtures as active; production always populates it. Suspended and
	// deleted_pending accounts fail at the gateway before auth, wake, or proxy.
	AccountStatus string
	// AccountAbuseHeld is the ADR-361 account abuse hold. A held account fails
	// at the gateway like a suspended one, so traffic never queues doomed
	// wakes.
	AccountAbuseHeld bool
	// Type is populated from apps.type. Empty is treated as the legacy
	// Function/default budget posture by limits.RequestBudgetForType.
	Type AppType
	Plan api.Plan
	// RequestInvocationsEnabled is true for request-serving apps/functions and
	// false for worker/job workloads, which have no HTTP invocation listener.
	RequestInvocationsEnabled bool
	// OnlyAllowDeclaredRoutes enables the pre-wake route contract. When set,
	// the gateway asks DeclaredRouteMatcher before authentication, rate
	// limiting, or capacity admission. Undeclared paths are answered directly
	// by the gateway and never wake an application.
	OnlyAllowDeclaredRoutes bool
	// TracingEnabled is the app's in-guest tracing setting (ADR-958). Its
	// request telemetry keeps per-request identity (a bounded sample per
	// collapse bucket) so guest spans have a row to land on.
	TracingEnabled bool
	// PreAuthRateLimit limits requests from one trusted source before
	// consumer-key lookup. Empty/off preserves existing behavior.
	PreAuthRateLimit *api.PreAuthRateLimitConfig
	// DeclaredRoutes is an optional explicit route list. When non-empty it is
	// preferred over the imported OpenAPI document by the matcher.
	DeclaredRoutes []DeclaredRoute
	// MaxConcurrency is the app instance ceiling; zero uses the plan ceiling.
	MaxConcurrency int
	// PerInstanceConcurrency is the app's declared requests per instance
	// (scaling_policy.per_instance_concurrency, ADR-20261022203523). Zero uses
	// the plan's concurrency_per_vm; effectiveVMConcurrencyLimit resolves it.
	PerInstanceConcurrency int
	// FunctionRunnerSlots is how many requests a function instance's
	// generated runner executes at once (interpreter workers × the app's
	// function_concurrency); zero for apps without one. It sizes burst
	// scale-out only, never admission (burstScaleOutConcurrency).
	FunctionRunnerSlots int
	// ConcurrencyOverflow controls saturation behavior at the wake and
	// per-instance gates. Empty and "queue" retain the bounded-wait default;
	// "drop" returns 429 immediately when no slot is available.
	ConcurrencyOverflow string
	// MaxQueueWaitMS overrides the plan-derived wait budget for admission.
	MaxQueueWaitMS int
	// MaxQueueDepth overrides the plan-derived warm saturation waiter cap.
	// Zero uses the plan default.
	MaxQueueDepth int
	// WakeMaxQueueDepth overrides the per-app cold-wake waiter cap. Zero uses
	// the plan default.
	WakeMaxQueueDepth int
	// WakeMaxQueueWaitSeconds overrides the per-app cold-wake wait budget. Zero
	// uses the plan default.
	WakeMaxQueueWaitSeconds int
	// AutoscaleTargetRPS is the configured per-instance request-rate target.
	// The gateway uses it as an immediate burst signal while schedd remains the
	// authority for admissions and sustained autoscaling decisions.
	AutoscaleTargetRPS int
	// IdleTimeoutS mirrors apps.idle_timeout_s. Zero uses the plan default.
	// It bounds how long a cached target may go untouched before the gateway
	// checks authoritative instance state at the next request.
	IdleTimeoutS int
	// RequestTimeoutS is the per-app customer request wall-clock budget.
	// Zero uses the type-aware plan default; positive values are validated by
	// apid and still capped by the plan request-budget ceiling at the edge.
	RequestTimeoutS int
	// RequestRateLimitRPS and RequestRateLimitBurst optionally tighten the
	// app-wide edge bucket. Zero uses the current plan default.
	RequestRateLimitRPS   int
	RequestRateLimitBurst int
	// Slug is the customer-facing app slug (lowercased at apid
	// write time). Surfaced on the 503 Problem.detail for
	// apps.maintenance_mode so monitoring / curl users can
	// identify which app is in maintenance. Default-empty in
	// fakeBackend unit tests; production path always populates.
	Slug string
	// CanonicalHost is router-authored, so app-wide MCP policies also cover
	// deployment previews, environment aliases and custom domains.
	CanonicalHost string
	// IsPreview identifies preview applications. Fixed response rules are
	// deliberately limited to these apps and the gateway rechecks this flag
	// even when a rule was written through a non-HTTP path.
	IsPreview bool
	// ProductionAppID is a PR preview's production app, whose app-wide edge
	// rules the preview applies too (ADR-091 amendment 2026-10-30). Empty
	// for production apps.
	ProductionAppID   string
	IsAPISandbox      bool
	APISandboxPartner bool
	APISandboxRun     bool
	// MaintenanceMode (ADR-091 amendment / §4.1.2.0) is the
	// coarse-grained per-app maintenance flag mirrored from
	// apps.maintenance_mode. When true, every inbound request is
	// short-circuited with 503 + Retry-After BEFORE auth, BEFORE
	// wake, BEFORE any kind=maintenance rule (coarse gate beats
	// fine-grained per D4 ordering). Plumbed through pgRouter.toApp
	// from the apps row so ServeHTTP can short-circuit WITHOUT
	// re-reading the database. Default-false in fakeBackend unit
	// tests; production path always populates from
	// apps.maintenance_mode.
	MaintenanceMode bool
	// StreamingEnabled is the per-app streaming flag (issue #471 /
	// ADR-047). Plumbed through pgRouter.toApp from the apps row so
	// ServeHTTP can decide between the buffered and streamed
	// response path WITHOUT re-reading the database. PR-A uses the
	// flag only for the once-per-process buffered-fallback
	// deprecation log; PR-B activates the actual Flusher path.
	// Default-false in fakeBackend unit tests (the in-memory
	// backend doesn't populate the column).
	StreamingEnabled bool
	// WebSocketEnabled is the per-app raw-bytes Upgrade bridge flag
	// (issue #676 / ADR-080). Plumbed through pgRouter.toApp from
	// apps.websocket_enabled so ServeHTTP can route inbound
	// Connection: Upgrade + Upgrade: <token> requests to the
	// rawStreamReverseProxy without re-reading the database. apid
	// applies Plan.WebSocketEnabled() at CreateApp time and gates
	// PATCH writes through Plan.WebSocketResponseAllowed() (Free
	// returns false → 403 plan_websocket_not_allowed). Default-false
	// in fakeBackend unit tests; tests that want to exercise the
	// raw path set this to true alongside an app.Plan != PlanFree.
	WebSocketEnabled bool
	// RouteMetricsEnabled (ADR-093) opts the app into the per-route
	// observability surface. When true, Handler.observe emits three
	// additional Prometheus series keyed by an enumerated `route`
	// label (method + raw path, bounded per-app at 50 distinct
	// entries with __route_other__ as the non-evicting overflow
	// bucket) and the bounded in-memory reader at
	// GET /v1/internal/apps/{slug}/routes returns the per-route
	// detail. apid applies Plan.RouteMetricsEnabled() at CreateApp
	// time and gates PATCH writes through Plan.RouteMetricsResponseAllowed().
	// Default-false in fakeBackend unit tests; tests that want to
	// exercise the per-route path set this to true alongside an
	// app.Plan != PlanFree.
	RouteMetricsEnabled bool
	// AppProtocol (ADR-124) is the per-app wire-protocol selector
	// that the customer picks at the public edge. Closed-set
	// {api.AppProtocolHTTP1 ("http1"), api.AppProtocolHTTP2 ("http2"),
	// api.AppProtocolGRPC ("grpc")}. The default ("") is treated as
	// "http1" by decideProtocol (preserves pre-ADR-124 behaviour for
	// every fakeBackend unit test that doesn't populate the column).
	// `grpc` is plan-gated at write time by apid (Plan.AppProtocolAllowed);
	// the gateway enforces no plan gate here, so the read-side
	// hydration must populate this from apps.app_protocol verbatim.
	// Plumbed through pgRouter.toApp / the AppResolver closure from
	// the apps row so ServeHTTP can stamp x-faas-protocol on the
	// request at the site x-faas-stream is stamped today without
	// re-reading the database. Empty on legacy unit-test fixtures.
	AppProtocol string
	// NodeID is the durable shard key the owning schedd
	// resolves at startup (Phase 2 / Gate A). Populated by
	// pgRouter.toApp / the AppResolver closure from apps.node_id;
	// empty on the pre-migration single-box install where
	// apps.node_id was added by migration 00090. Tests that
	// don't exercise the per-schedd routing path leave it zero.
	NodeID string
	// HasLiveDeployment: the app has a live public-routing deployment.
	// With no NodeID it separates an app that has nothing to serve (409
	// no_live_deployment, ErrAppNotPlaced) from a deployed app schedd could
	// not place (fleet at capacity, no schedd claiming), which stays a
	// platform 503 the availability SLO counts.
	HasLiveDeployment bool
	// Sidecars (issue #463 / ADR-069 / ADR-071 / PR-C §5) is
	// the per-deployment sidecar roster mirrored on the app
	// for the public listener's routing-key split
	// (<host>--<sidecar>.<suffix>). Empty for a deployment
	// with no sidecars (the typical pre-PR-B install).
	// Sourced from the apps row's deployments join at
	// ResolveHost time; stale at most for the route-cache
	// TTL (60s, downstream). The per-port forwarder
	// (Target.Port) uses these to resolve the sidecar port
	// that the public listener forwards to. Mirroring on
	// the App struct keeps the hot path allocation-free
	// after first sight.
	Sidecars []AppSidecar
	// PrimaryIngressPort, when non-zero, sends the application's ordinary
	// hostname (including custom domains) to a long-running companion instead
	// of the main workload port. Hydration only sets it when all traffic-bearing
	// live deployments agree, preventing proxy bypass during mixed rollouts.
	PrimaryIngressPort int
	// Ports is the app-owned listener roster. The public edge only selects
	// TCP entries through the reserved `--port-<name>` hostname form;
	// UDP entries remain guest-only.
	Ports []AppPort
	// RequireAuthn (issue #560) is the per-deployment
	// token-gate opt-in. When true, ServeHTTP demands a
	// valid `Authorization: Bearer <token>` header on every
	// request to this app; cross-account tokens (the bearer
	// resolves to a different account than App.AccountID)
	// receive 403 insufficient_scope. Plumbed through
	// pgRouter.toApp from the apps row, mirroring
	// StreamingEnabled above, so ServeHTTP can make the
	// decision without re-reading the database. Default
	// false in fakeBackend unit tests (the in-memory
	// backend doesn't populate the column).
	RequireAuthn bool
	// ConsumerAuthMode (ADR-120) controls end-customer API-key
	// authentication on this app's public path. Empty is treated as
	// optional for legacy/fake app rows; required rejects anonymous traffic.
	ConsumerAuthMode string
	// PlatformTenantRequired gates app traffic on verified tenant attribution.
	PlatformTenantRequired bool
	// RouteOfAppID marks a route split's route app: it serves only requests
	// its source app's route rule sends it (ADR-20261121170000 amendment 6).
	RouteOfAppID string
	// PublicAuth (issue #477 / ADR-079) is the per-app
	// public-URL auth mode (open|bearer|basic|ip_allowlist|internal_only). When
	// mode='open' (the pre-#477 default), ServeHTTP
	// pass-throughs anonymous traffic. When mode='bearer',
	// ServeHTTP demands an Authorization: Bearer header
	// (re-using the require_authn key chain, same
	// apps:read scope on the app's owning account).
	// When mode='basic', ServeHTTP demands an
	// Authorization: Basic header and constant-time-
	// compares the unsealed creds (BasicSealed from the
	// apps row, sealed under the APP_BASIC_AUTH
	// secretbox namespace). Plumbed through pgRouter.toApp
	// from the apps row; an empty mode is invalid and fails closed
	// before auth, wake, or proxy work.
	PublicAuth PublicAuthConfig
	// Scope (issue #272 / ADR-095 PR-B) is the per-lookup scope
	// label that the gateway forwards to schedd on the wake /
	// admit path. Empty = production (the legacy single-deployment
	// behaviour every pre-PR-B caller exercises). Non-empty =
	// preview scope, e.g. "pr-42" — the preview app row already
	// carries its own apps.id, so the scheduler resolves the
	// wake against the scope's live deployment (ADR-091 surfaced
	// LiveDeploymentForScope for this).
	//
	// The field is populated by pgRouter.toApp from the resolved
	// apps row's preview_pr_state + preview_pr_number
	// (preview apps row) or stays empty (prod row). It is NOT
	// plumbed via the apps table — it's a per-lookup token, not a
	// row property — so cache invalidation is identical to the
	// existing route cache (apps_update / domain_changed wipes
	// the route cache, and the next Lookup re-derives).
	Scope string
	// PinnedDeploymentID is set for deployment-preview and named-environment
	// hostnames. It makes the public request path select the exact deployment
	// resolved for that hostname, independent of customer traffic weights.
	// PinnedDeploymentScope is the deployment's environment scope and must be
	// forwarded on a cold admission so the exact artifact receives the same
	// scoped configuration it was built to serve.
	PinnedDeploymentID    string
	PinnedDeploymentScope string
	// PublicEnvironmentID identifies a stable environment URL or a verified
	// scoped domain. Exact revision/alias URLs keep their own policy semantics.
	PublicEnvironmentID string
	// CustomDomainRoute records that the resolved host is a verified custom
	// domain, so its cache entry can revalidate current domain ownership.
	CustomDomainRoute bool
	// DynamicRoute marks a route whose environment release pointer may change
	// independently of domain ownership. PGBackend bypasses host and stale
	// caches for these targets.
	DynamicRoute bool
	// CORS improvements D1: per-app default CORS
	// opt-in. Plumbed from apps.cors_default_enabled
	// through pgRouter.toApp so applyEdgeRuleCORS
	// can stamp a soft CORS header set on the
	// response when no kind=cors rule matches the
	// Pointer (not plain bool) for the same
	// reason state.App uses a pointer: legacy
	// rows (never PATCHed) hydrate as *false;
	// an explicit opt-out hydrates as *false;
	// an opt-in hydrates as *true. The
	// nil-vs-*false distinction only matters on
	// the WRITE path; the hot path collapses
	// both to false by checking for non-nil
	// before deref (see applyEdgeRuleCORS).
	// fakeBackend unit tests use *bool(true)
	// to exercise the default-fallback stamp.
	// See spec §4.1.2.6a CORS defaults.
	CORSDefaultEnabled *bool
	// CORS improvements D1: per-app default CORS
	// allowlist. Plumbed from apps.cors_default_origins
	// (text[]) through pgRouter.toApp so the gateway
	// reuses the same matchOrigin matcher against
	// this list as against edge_rules_cors.allow_origins.
	// nil and len==0 are both treated as "deny all"
	// by the gateway; the apid handler validates that
	// CORSDefaultEnabled=true ⇒ a non-nil value is
	// provided.
	CORSDefaultOrigins []string
	// Favicon is an optional per-app icon served for /favicon.ico. The
	// edge enforces the 32 KiB limit before writing it.
	Favicon []byte
	// RobotsTxt is the optional per-app /robots.txt body. Empty uses the
	// platform default (allow all).
	RobotsTxt string
	// HeadWakes opts this app into the legacy behaviour of waking for
	// HEAD / instead of answering from the edge while parked.
	HeadWakes bool
	// CrawlerPolicy controls known monitor/crawler requests. Empty is the
	// backwards-compatible wake policy.
	CrawlerPolicy string
	// HealthPath is the monitor-facing health endpoint. Empty defaults to
	// /healthz. HealthPathWakes is plan-gated by apid and lets the endpoint
	// fall through to the normal wake path for real probes.
	HealthPath      string
	HealthPathWakes bool
	// SessionAffinity enables best-effort cookie-based routing to the same
	// running instance. The picker fails open when the instance is gone or
	// cannot accept work, so scale-out and health recovery remain intact.
	SessionAffinity bool
	// VersionAffinityCookie is an optional stable browser cookie used when
	// the explicit Gregale-Version-Key header is absent.
	VersionAffinityCookie string
	// VersionAffinityManagedCookie lets the edge issue an opaque, host-only
	// rollout cookie. It is mutually exclusive with VersionAffinityCookie.
	VersionAffinityManagedCookie bool
	RevisionPinTTLSeconds        int
	// OldTabProtection serves browser tabs opened before a deploy from the
	// release they loaded (ADR-20261225160000).
	OldTabProtection bool
	ProjectID        string
}

type concurrencyAdmissionConfig struct {
	overflow             string
	maxQueueWaitMS       int
	maxQueueDepth        int
	wakeMaxQueueDepth    int
	wakeMaxQueueWaitSecs int
}

func concurrencyConfigForApp(app App) concurrencyAdmissionConfig {
	return concurrencyAdmissionConfig{
		overflow:             app.ConcurrencyOverflow,
		maxQueueWaitMS:       app.MaxQueueWaitMS,
		maxQueueDepth:        app.MaxQueueDepth,
		wakeMaxQueueDepth:    app.WakeMaxQueueDepth,
		wakeMaxQueueWaitSecs: app.WakeMaxQueueWaitSeconds,
	}
}

// DeclaredRoute is the gateway-local projection of an explicitly declared
// route. Path templates use the same `{parameter}` segment syntax as OpenAPI.
type DeclaredRoute struct {
	Path    string
	Methods []string
}

// DeclaredRouteMatcher resolves an app's declared route contract. Implementations
// must be safe for concurrent use and should cache compiled documents so the
// request path remains allocation-light. An error is treated as a fail-closed
// policy-unavailable response by Handler.ServeHTTP.
type DeclaredRouteMatcher interface {
	MatchDeclaredRoute(ctx context.Context, app App, path, method string) (bool, error)
}

// ObservedRouteResolver optionally returns a route template for metrics and
// discovery. Resolution is advisory and never changes request handling.
type ObservedRouteResolver interface {
	ResolveObservedRoute(ctx context.Context, app App, path, method string) (string, bool, error)
}

// RouteLabelPin is the policy selecting a label in the bounded telemetry set.
type RouteLabelPin int

const (
	RouteLabelUnpinned RouteLabelPin = iota
	RouteLabelAppPin
	RouteLabelBudgetPin
)

// RouteLabelPins preserves labels selected by app policy or environment budgets
// (ADR-20261028110044 amendment 4). It never changes request handling.
type RouteLabelPins interface {
	RouteLabelPin(ctx context.Context, app App, label string) RouteLabelPin
}

// PublicAuthConfig (issue #477 / ADR-079 + ADR-118) is the
// per-app public-URL auth mode bundle plumbed onto App. Mode is
// the canonical text from apps.public_auth_mode CHECK enum
// ('open'|'bearer'|'basic'|'ip_allowlist'|'internal_only'); an
// empty Mode is invalid and is rejected before any request can
// reach the wake or proxy path.
// BasicSealed is the secretbox-sealed bytea from
// apps.public_auth_basic, only set when Mode='basic' (nil for
// open/bearer/ip_allowlist/internal_only). The unsealed shape is
// {username_env, password_env} env-var reference names; the
// plaintext credentials live in app_secrets (ADR-045) and are
// loopback-mounted at boot.
//
// IPAllowlist (ADR-118) is the per-app ingress CIDR allowlist
// hydrated from apps.public_auth_ip_allowlist cidr[]. Only
// consulted when Mode=publicAuthModeIPAllowlist; for other
// modes the slice is left nil and ignored. The handler caches
// this slice once per app per process — the NotifyAppChanged
// arm in cmd/gatewayd-internal/backend.go already invalidates
// the per-app cache on every PATCH, so live-drift fan-out is
// handled without an extra RPC.
//
// The mode check is done with a direct string compare on the
// constants below — no separate enum type, mirroring the
// eviction_priority / streaming / require_authn column
// shape.
type PublicAuthConfig struct {
	Mode        string
	BasicSealed []byte
	IPAllowlist []netip.Prefix
}

// Canonical public-auth mode strings (issue #477). Values
// must stay in sync with the apps_public_auth_mode_chk
// CHECK constraint in migrations/00153_apps_public_auth.sql
// (widened in 00326 for ip_allowlist + 00333 for
// internal_only). Companion drift-guard tests pin the three
// surfaces equal: pkg/api/public_auth_constants_test.go (api
// vs state) and pkg/gateway/handler_public_auth_constants_test.go
// (handler package-local lowercase).
const (
	publicAuthModeOpen         = "open"
	publicAuthModeBearer       = "bearer"
	publicAuthModeBasic        = "basic"
	publicAuthModeIPAllowlist  = "ip_allowlist"
	publicAuthModeInternalOnly = "internal_only"
)

// docsTypeBase is the canonical docs path prefix for problem
// `type:` URLs emitted from the gateway (RFC 7807 §3.1). Sourced
// from wire.DocsBaseURL so a rotation only edits pkg/wire/docs.go,
// not this file. Distinct from pkg/api's `docsBase` because the
// gateway emits problem types (full URN-shaped slugs) rather
// than topic-path docs URLs.
var docsTypeBase = wire.DocsBaseURL + "/errors"

// Authn-failure reason taxonomy (issue #560 + issue #477).
// The strings land on the `reason` field of the audit row
// emitted by enforceRequireAuthn and enforcePublicAuth,
// and feed the dashboard handler-edge severity cap. Two
// callers (the require_authn gate and the public_auth gate)
// share the same set so a pivot by reason in the audit
// log works across both gates. Extracted as constants so
// goconst's "3+ occurrences" lint rule is satisfied AND
// so a drift between the two call sites surfaces at
// compile time.
const (
	authnReasonInvalidBearer = "invalid_bearer"
	authnReasonExpired       = "expired"
	authnReasonRevoked       = "revoked"
)

// Rate-limit closed vocabulary (goconst: literal duplicates that
// crossed the package-wide goconst threshold once Phase 4 added
// the per-rule consult + the X-RouteRateLimit-Policy header).
// These mirror the constants in pkg/gateway/ratelimit.go
// (centralKey triple) and the KindEdgeRule constants in
// pkg/api/dto.go — keep them in sync when adding new values.
const (
	rateLimitScopeApp     = "app"
	rateLimitScopeAccount = "account"
	rateLimitScopeRule    = "rule"
	rateLimitScopeRoute   = "route"
	rateLimitScopePreAuth = "preauth"
)

// centralRateLimitDegradedCooldown bounds outage logging and audit writes to
// one event per scope per minute. The Prometheus counter still records every
// fallback; the cooldown only prevents a failed central store from amplifying
// itself through one log and one best-effort audit insert per request.
const centralRateLimitDegradedCooldown = time.Minute

// AppSidecar (issue #463 / ADR-069 / ADR-071 / PR-C §5) is
// the narrow subset of pkg/api.SidecarSpec the public
// listener's routing-key split uses. The full spec lives
// in pkg/api (the wire-shape that imaged writes at build
// time); the gateway only needs Name + Port to drive the
// `<host>--<name>` → `port` resolution. Keeping the type
// gateway-local avoids a pkg/api ↔ pkg/gateway cycle.
type AppSidecar struct {
	Name string
	Port int
}

// AppPort is the gateway-local projection of one app listener declaration.
// Protocol is kept as a string to avoid making the gateway depend on the
// state-layer manifest type.
type AppPort struct {
	Name     string
	Port     int
	Protocol string
}

// RequireAuthnAuthenticator (issue #560) is the narrow slice of
// pkg/auth.Middleware.Authenticator the per-deployment authz
// branch consumes — AuthenticateKey alone, returning
// (account, key, error). Declaring it locally keeps the existing
// require_authn path free of a direct pkg/auth or pkg/state dependency
// (cmd/gatewayd-internal wires the *authmw.Middleware). The separate
// ADR-120 consumer-key carrier lives in pkg/auth/middleware/context.go
// because downstream metering needs one canonical request getter.
type RequireAuthnAuthenticator interface {
	AuthenticateKey(ctx context.Context, hash []byte) (RequireAuthnAccount, RequireAuthnKey, error)
}

// RequireAuthnAccount is the read-only slice of state.Account the
// authz branch needs — just the ID, so it can compare against
// App.AccountID and emit 403 on mismatch. Field name mirrors
// state.Account.ID so a future drift surfaces as a compile error
// at the wiring site.
type RequireAuthnAccount struct {
	ID string
}

// RequireAuthnKey is the read-only slice of state.APIKey the
// authz branch carries for forensic visibility on denied
// requests (the audit payload's `key_id` field). Field name
// mirrors state.APIKey.ID so the wiring site catches drift.
type RequireAuthnKey struct {
	ID string
	// Scopes are the key's authorization scopes. ADR-079: unlocking an app
	// with a bearer key requires apps:read (or admin) on its account.
	Scopes []string
	// OrgID is the organization an org key was minted against ("" for a
	// personal key), so a key_changed notification that names the
	// organization drops only its keys from the gateway cache (H93).
	OrgID string
	// AppID is set for a credential bound to one app; it unlocks only that
	// app.
	AppID string
	// ProjectLimited and ProjectIDs: a key limited to projects unlocks only
	// their apps (ADR-20261104085712).
	ProjectLimited bool
	ProjectIDs     []string
}

// keyOutsideApp reports whether key is bound to another app or limited to
// projects app is not in, so it may not unlock app.
func keyOutsideApp(key RequireAuthnKey, app App) bool {
	if key.AppID != "" && key.AppID != app.ID {
		return true
	}
	return key.ProjectLimited && (app.ProjectID == "" || !slices.Contains(key.ProjectIDs, app.ProjectID))
}

// RequireAuthnAuditor is the narrow slice of cmd/gatewayd-internal/audit.go's
// gatewaydAuditor the per-deployment authz branch uses to emit
// instances.authn_missing / instances.authn_invalid /
// instances.authn_scope. Declared locally so pkg/gateway doesn't
// import cmd/* (avoid a reverse dep) and so tests can inject a
// counting fake. Best-effort semantics — the authz branch never
// blocks a deny response on a failed emit (matches the apid
// auditor's contract at cmd/apid/audit.go:79).
type RequireAuthnAuditor interface {
	Emit(ctx context.Context, kind string, subject *string, data map[string]any)
}

// PublicAuthUnsealer (issue #477 / ADR-079) turns a
// secretbox-sealed APP_BASIC_AUTH blob into the {username,
// password} pair the request Authorization header carries.
// Declared locally (mirroring RequireAuthnAuthenticator's
// shape) so pkg/gateway stays free of any import dependency on
// pkg/secretbox or pkg/auth; the production wiring in
// cmd/gatewayd-internal closes over secretbox.OpenMulti on the
// loaded host identities. Returns an error when the blob is
// tampered or the namespace tag doesn't match — the caller
// treats both as a credential mismatch (401) so a brute-forcer
// can't tell the difference.
//
// **ctx contract (load-bearing):** the ctx parameter is the
// per-request inbound ctx (the basic-auth branch passes
// r.Context()). The implementation MUST be ctx-clean:
// no I/O, no blocking syscalls, no host.age reload on
// disk. The hot path is a single in-memory secretbox
// OpenMulti call on the loaded identities slice (the
// identities are loaded once at boot and held via the
// closure; the rotation-overlap window is bounded by the
// 30-day rotated-pair eviction). A future contributor
// adding an I/O step (e.g. fetching host.age from disk
// on a slow drive) MUST NOT block on a client-cancelled
// ctx — they should use a fresh, long-lived ctx for any
// internal I/O. The ctx parameter is reserved for
// future-proofing the contract shape, not for
// transactionalism.
type PublicAuthUnsealer interface {
	UnsealBasicAuth(ctx context.Context, sealed []byte) (username, password string, err error)
}

// Target is one routable instance in the gateway's per-app cache (issue
// #168). Multiple Targets per app = real fan-out across max_concurrency.
// The NodeID is the compute_node.id the instance lives on (ADR-028); the
// forwarder dereferences it via the per-node vmmd client cache. The
// InstanceID is the instances.id row schedd owns — used to attribute
// last_request_at touches (spec §4.1) and to stamp x-faas-instance on
// the request before proxying.
type Target struct {
	// WakeID can be consumed by first-byte telemetry. Preserve the selected
	// routing lifetime separately so warm transport failures evict that VM.
	routingWakeID string
	// frozenRefusal marks a target whose forward vmmd refused because the
	// guest is frozen (ADR-1151). Set only on the failed copy handed to the
	// stale-target callback; never cached.
	frozenRefusal bool
	// AppID is authoritative admission/cache identity. Lifecycle telemetry
	// must not depend on an optional request header, especially for cron and
	// other synthetic invocations.
	AppID      string
	NodeID     string
	InstanceID string
	WakeID     string
	// AddedAt is refreshed after each successful proxied request. Once it is
	// older than the app's idle timeout, the handler validates the target
	// against authoritative instance state before forwarding. This closes the
	// small LISTEN/NOTIFY race at the RUNNING -> PARKED boundary.
	AddedAt time.Time
	// Port (issue #460 / ADR-053, PR-C) is the per-deployment
	// override port copied from AdmitInstanceResponse.port. 0 =
	// legacy 8080 (vmmd wire-boundary default). The forwarder
	// reads this to populate ForwardHTTPRequestInit.Port; vmmd's
	// buildStreamingBridgeScript resolves 0 to netns.AppPort (8080)
	// for legacy cached targets that pre-date the field.
	Port int
	// DeploymentID (issue #556 / PR-B) is the live deployment id the
	// target was admitted for. The per-deployment weighted picker
	// (PGBackend.Pick) routes subsequent requests to the right
	// deployment bucket based on each bucket's traffic_percent.
	// Empty on legacy / pre-PR-B targets — the picker collapses to
	// today's single-targetSet behaviour when DeploymentID is empty
	// (one app, one targetSet, round-robin within it).
	DeploymentID string
	// The remaining fields are optional provenance carried by newer scheduler
	// implementations. Empty values preserve compatibility with older
	// schedulers while allowing the gateway to stamp a complete identity when
	// the metadata is available.
	Region              string
	CommitSHA           string
	DeploymentTag       string
	DeploymentCreatedAt string
	ImageDigest         string
	// RequiresReadiness marks a target with one or more traffic-readiness gates.
	// Required sources are ANDed, so a primary-app probe cannot mask an
	// unhealthy ingress sidecar. Unready targets remain cached and consume
	// capacity.
	RequiresReadiness             bool
	ReadinessGates                *ReadinessGates
	Ready                         bool
	ReadinessUpdatedAt            time.Time
	ReadinessEventID              int64
	ReadinessUnavailable          bool
	ReadinessVerifiedUntil        time.Time
	readinessGeneration           uint64
	readinessVerificationRequired bool
	readinessConfiguration        *targetReadinessConfiguration
	PlacementUnavailable          bool
	PlacementVerifiedUntil        time.Time
}

// ReadinessState is the latest reversible signal for one independently
// configured traffic-readiness source on a target.
type ReadinessState struct {
	Ready     bool
	UpdatedAt time.Time
	EventID   int64
}

// ReadinessGates carries source-specific readiness state while keeping Target
// comparable for existing internal request/test seams.
type ReadinessGates struct {
	RequiredSources []string
	States          map[string]ReadinessState
}

func (t Target) routeReady() bool {
	if t.readinessVerificationRequired && !t.hasReadinessConfiguration() {
		return false
	}
	if t.PlacementUnavailable || (!t.PlacementVerifiedUntil.IsZero() && !time.Now().Before(t.PlacementVerifiedUntil)) {
		return false
	}
	if t.ReadinessUnavailable || (!t.ReadinessVerifiedUntil.IsZero() && !time.Now().Before(t.ReadinessVerifiedUntil)) {
		return false
	}
	if !t.RequiresReadiness {
		return true
	}
	if t.ReadinessGates == nil || len(t.ReadinessGates.RequiredSources) == 0 {
		return t.Ready
	}
	for _, source := range t.ReadinessGates.RequiredSources {
		state, ok := t.ReadinessGates.States[source]
		if !ok || !state.Ready {
			return false
		}
	}
	return true
}

// PlatformIdentity returns the canonical request identity for this target.
// Keeping construction here means normal, synthetic, streaming, and upgrade
// paths all use the same field mapping once a scheduler supplies provenance.
func (t Target) PlatformIdentity(tenantID, requestID string) api.PlatformIdentity {
	return api.PlatformIdentity{
		RequestID:           requestID,
		AppID:               t.AppID,
		DeploymentID:        t.DeploymentID,
		TenantID:            tenantID,
		InstanceID:          t.InstanceID,
		NodeID:              t.NodeID,
		Region:              t.Region,
		CommitSHA:           t.CommitSHA,
		DeploymentTag:       t.DeploymentTag,
		DeploymentCreatedAt: t.DeploymentCreatedAt,
		ImageDigest:         t.ImageDigest,
	}
}

// Backend is the seam between the edge and the rest of the platform (in
// production: the routing cache over Postgres, and schedd over gRPC). Splitting
// it out keeps the hot request path testable end-to-end without a real cluster.
//
// Issue #168 widened this interface to support per-app fan-out:
//   - Pick returns one routable instance for the app (round-robin across
//     max_concurrency), used on every request (cold or warm).
//   - HealthyCount returns the number of currently routable instances. A
//     readiness-withdrawn target is omitted here, but still consumes instance
//     capacity and must remain in the admission ledger.
//   - Admit asks schedd to admit ONE additional instance for the app, gated
//     by maxConcurrency so concurrent callers cannot collectively over-admit
//     past the cap, including targets withdrawn by readiness (issue #168).
//     Returns the new Target's WakeID on the admitted path, atCapacity=true
//     when the scheduler's live-instance count is already at maxConcurrency
//     (the gateway treats this as a benign
//     no-op when it has ≥1 cached target), or an *api.Problem on real
//     failure (RAM headroom, chooser, store).
type Backend interface {
	// Lookup resolves a hostname to its app (cache-first, spec §4.1).
	// The scope is plumbed on the returned App (issue #272 /
	// ADR-095 PR-B) — empty for prod, non-empty for preview
	// hosts (e.g. "pr-42"). This avoids widening the Lookup
	// signature itself; the App handle is the only thing the
	// handler caches, so the scope must ride on it.
	Lookup(ctx context.Context, host string) (App, bool)
	// Pick returns a PickResult (issue #556 / PR-C): the routable
	// Target plus the signals the handler needs to drive
	// wake-fan-out (Picked deploymentID, ColdBucket signal).
	// OK=false when the cache is empty (caller should ensure
	// capacity first).
	Pick(appID string) PickResult
	// HealthyCount returns routable Targets only; a readiness-withdrawn target
	// remains cached and consumes capacity, but must not be selected.
	HealthyCount(appID string) int
	// Admit asks schedd to admit ONE additional instance for appID, only when
	// the authoritative live-instance count (including readiness-withdrawn
	// targets) is below maxConcurrency. Implementations MUST serialize the
	// capacity check and cache update so concurrent calls cannot over-admit.
	// On the admitted path wakeID is non-empty, the new Target is cached,
	// and method reflects what schedd actually did (restore or cold boot).
	// On the at-capacity path wakeID is empty, method is
	// WakeMethodUnspecified, and err is nil. On real failure err is a
	// non-nil *api.Problem and method is WakeMethodUnspecified.
	// deploymentID (issue #556 / PR-C): the live deployment
	// the new instance should be admitted for. Empty falls
	// through to schedd's default (newest live deployment) —
	// the legacy behaviour every pre-PR-B caller exercises.
	// Non-empty is the wake-fan-out path: the picker landed
	// on a cold bucket and the handler asks schedd to wake
	// that specific deployment so the retry Pick has a
	// routable Target.
	//
	// scope (issue #272 / ADR-095 PR-B): the per-lookup scope
	// label forwarding the preview-vs-prod routing decision
	// to schedd. Empty = prod (legacy). Non-empty = preview
	// (e.g. "pr-42"). schedd threads scope through Engine.Wake
	// / Engine.AdmitInstance / LiveDeploymentForScope so the
	// preview app's deployment row is the one resolved, not
	// the parent prod app's. The picker is keyed by appID
	// (the preview app already has its own apps.id), so
	// scope is orthogonal to the per-app picker buckets.
	//
	// On the admitted path wakeID is non-empty, the new
	// Target is cached, and method reflects what schedd
	// actually did (restore or cold boot). On the at-capacity
	// path wakeID is empty, method is WakeMethodUnspecified,
	// and err is nil. On real failure err is a non-nil
	// *api.Problem and method is WakeMethodUnspecified.
	// trigger (ADR-127): wake-boot trigger enum value forwarded to
	// schedd so the emitted wake.boot_started / wake.boot_completed
	// events stamp "gateway". Other triggers (cron, floor, etc.)
	// have their own Backend wrappers or wire RPCs; this surface
	// is the gateway-driven admit path so the trigger is always
	// "gateway". Kept as a parameter (rather than hard-coded) so
	// future caller surfaces (synth handler, replay worker) can
	// pass a distinct closed-enum value without breaking the wire.
	Admit(ctx context.Context, appID, deploymentID, scope, trigger string, maxConcurrency int) (wakeID string, method WakeMethod, atCapacity bool, err error)
	// LookupMirrorRules (issue #72 / ADR-125 PR-A3) returns the
	// enabled mirror rules cached for appID, or (nil, false) on a
	// cache miss. The handler treats a miss as "no mirror" — the
	// mirror never blocks the customer response; the next
	// pg_notify for kind="mirror" will populate the cache. Returns
	// the gateway-local projection (MirrorRuleRow), not the state
	// type, so the gateway package keeps its zero-pkg/state import
	// discipline (mirrors deploymentWeightsStore's posture).
	LookupMirrorRules(ctx context.Context, appID string) ([]MirrorRuleRow, bool)
	// ScheduleMirror (issue #72 / ADR-124 / ADR-125 PR-A3) is the
	// mirror-VM admission sibling to Admit. Stamps mode='mirror'
	// on the new instances row (PR-A1's 00385) and is gated by
	// the per-rule concurrent-mirror-VM cap (default 5,
	// sched.MirrorMaxConcurrentPerRule). Returns the mirror
	// wakeID on success, or an error wrapping
	// sched.ErrMirrorSlotAtCapacity on cap-at-max (the dispatch
	// goroutine maps that to ledger result=cap_at_max +
	// gateway_mirror_dispatched_total{result="cap_at_max"}).
	// Real failures (RAM headroom, chooser, store) come back as
	// *api.Problem-shaped errors — the dispatch goroutine logs +
	// drops those without writing a misleading ledger row.
	ScheduleMirror(ctx context.Context, appID, mirrorDeploymentID, mirrorRuleID string) (instanceID, wakeID string, err error)
}

// backendLaneCapacityCount counts the instances holding the requesting
// lane's slots: deploymentID's environment, or production when it is empty or
// one of the production weights. Backends without lane data fall back to the
// app-wide count.
func backendLaneCapacityCount(backend Backend, appID, deploymentID string) int {
	if counter, ok := backend.(interface{ LaneCapacityCount(string, string) int }); ok {
		return counter.LaneCapacityCount(appID, deploymentID)
	}
	return backendCapacityCount(backend, appID)
}

func backendCapacityCount(backend Backend, appID string) int {
	if counter, ok := backend.(interface{ CapacityCount(string) int }); ok {
		return counter.CapacityCount(appID)
	}
	return backend.HealthyCount(appID)
}

// liveTargetReconciler is an optional capability implemented by the
// PostgreSQL-backed production backend. It lets the handler repair an empty
// process-local target cache before deciding that an app is cold. Keeping it
// optional preserves the small Backend test seam and legacy backends.
type liveTargetReconciler interface {
	ReconcileLiveTargets(ctx context.Context, appID string) error
}

// warmPathPicker is implemented by the production PGBackend. It lets the
// handler probe the already-hydrated picker before entering ensureCapacity,
// while legacy/test backends retain the original ensure-then-pick ordering.
// Keeping this additive avoids widening Backend and preserves custom adapters
// that intentionally model a pick failure after admission.
type warmPathPicker interface {
	PickWarm(appID string) PickResult
}

// affinityPicker is the optional production seam for session affinity. The
// cookie is only a preference: implementations must fall back to ordinary
// routing when the preferred instance is not currently routable.
type affinityPicker interface {
	PickForInstance(appID, instanceID string) PickResult
}

// deploymentTargetPicker is the authenticated deployment-smoke seam. Unlike
// Pick, it never applies rollout weights and never falls back to a sibling
// deployment: verification must either reach the requested candidate or fail.
type deploymentTargetPicker interface {
	PickForDeployment(appID, deploymentID string) PickResult
}

// revisionPinResolver verifies an exact public client pin against the app,
// environment, deployment state and durable expiry before the cache or wake.
type revisionPinResolver interface {
	ResolveRevisionPin(context.Context, string, string, string) (bool, error)
}

type projectReleaseResolver interface {
	ResolveProjectRelease(context.Context, string, string, string) (string, string, error)
}

// deploymentSmokeTargetResolver looks up a RUNNING snapshotting candidate
// without adding it to the ordinary customer-traffic picker. The live-target
// cache intentionally excludes unpromoted deployments, so another gateway
// replica cannot discover a peer's verification instance through that cache.
type deploymentSmokeTargetResolver interface {
	ResolveDeploymentSmokeTarget(ctx context.Context, appID, deploymentID string) (Target, bool, error)
}

// liveTargetValidator checks an idle-aged cached target against durable
// instance state. It is called only on the first request after an idle window,
// keeping normal warm traffic entirely in memory.
type liveTargetValidator interface {
	ValidateLiveTarget(ctx context.Context, appID, instanceID string) (bool, error)
}

// targetActivityRecorder advances a cached target's local activity stamp after
// a successful response so busy targets do not pay idle validation reads.
type targetActivityRecorder interface {
	TouchTarget(appID, instanceID string, at time.Time)
}

// staleTargetRecovery is an optional production capability. When the
// forwarder proves that the selected target is stale, the backend removes it
// from the picker and asynchronously admits a replacement if that eviction
// left the app with no routable capacity. Keeping this optional preserves the
// small Backend test seam and avoids widening the hot-path interface.
type staleTargetRecovery interface {
	RecoverStaleTarget(ctx context.Context, appID, scope string, maxConcurrency int)
}

// warmEnsurer is the optional production cold-start capability. Its scheduler
// implementation is cross-producer single-flight; preview/deployment-scoped
// paths fall back to Backend.Admit because the legacy EnsureWake RPC has no
// scope selector yet.
type warmEnsurer interface {
	EnsureWarm(ctx context.Context, appID, scope, trigger string) (wakeID string, method WakeMethod, atCapacity bool, err error)
}

// Handler is gatewayd-internal's HTTP entrypoint: route → rate-limit → (wake-block if
// parked) → proxy (spec §4.1, §2). It is the only public listener on the box.
type Handler struct {
	// appPlan names a service call target's plan (WithAppPlanResolver).
	appPlan                     AppPlanResolver
	publicRoutingPolicy         PublicRoutingPinner
	publicRoutingStride         publicRoutingStride
	publicRoutingFreezes        publicRoutingFreezes
	oldTabs                     *oldTabs
	publicRoutingRefusals       publicRoutingRefusalLog
	devBridgeAuthorize          func(*http.Request) *api.Problem
	previewBrowserAuthorize     PreviewBrowserGrantAuthorizer
	previewBrowserRecordFailure PreviewBrowserFailureRecorder
	previewComments             state.PreviewCommentGate
	devBridgeForward            func(http.ResponseWriter, *http.Request, App) bool
	backend                     Backend
	declaredRoutes              DeclaredRouteMatcher
	routeLabelPins              RouteLabelPins
	limiter                     *Limiter
	preAuthLimiter              *preAuthSourceLimiter
	preAuthCentral              CentralBackend
	bodySpoolBudget             *requestBodyBudget
	bodyMemoryBudget            *requestBodyBudget
	keyLookups                  *keyLookupLimiter
	// publicAuthGuesses limits wrong basic-auth passwords per app and
	// client prefix (public_auth_guess_limit.go, H76).
	publicAuthGuesses *publicAuthGuessLimiter
	// coldWakeClients limits the parked apps one client network may wake
	// a minute (cold_wake_client_budget.go, H75).
	coldWakeClients          *coldWakeClientBudget
	financialBudgetAdmission func(context.Context, App) error
	// routeLimiter is the per-rule token-bucket throttle (ADR-091
	// D20.5 amendment, issue #881). Same underlying *Limiter type as
	// limiter + accountLimiter but constructed with NewLimiterWithLRU
	// (PR #887) so the per-rule bucket map — keyed by
	// `appID + "\x00" + ruleID` — cannot grow unboundedly. Distinct
	// from limiter (per-app) and accountLimiter (per-account) so the
	// customer-configured rule scope shares no bucket slots with
	// platform-shared throttles.
	routeLimiter *Limiter
	// routeConsumerLimiter (ADR-104, issue #881 Phase 3) is the
	// per-rule per-consumer bucket map, separate from routeLimiter
	// so the per-rule scope (`appID+"\x00"+ruleID`, 10k entries) and
	// the per-consumer scope (one bucket per authenticated identity
	// plus a pinned __other__ collapse bucket per rule) do not
	// fight for slots. Constructed with NewLimiterWithLRU so
	// the per-rule consumer map is bounded by
	// EdgeRuleConsumerCacheCap. nil when WithRouteConsumerLimiter
	// wasn't wired — applyEdgeRuleThrottle treats nil as
	// "per-consumer throttling disabled", matching the back-compat
	// posture for tests that don't exercise Phase 3.
	routeConsumerLimiter *Limiter
	// accountLimiter is the per-account token-bucket throttle (ADR-040 /
	// issue #292). Runs BEFORE limiter (per-app) in ServeHTTP so a botnet
	// rotating across many apps is rejected before any per-app bucket
	// drains and before the wake gate (a schedd gRPC RPC) is touched.
	accountLimiter *Limiter
	// Configured platform-customer admission is authoritative across apps.
	// WithTenantRequestBudgetStore arms the gate; nil then fails closed.
	tenantRequestBudgetStore TenantRequestBudgetStore
	// tenantFeatures enforces feature routes (ADR-20261221215854); nil
	// disables them.
	tenantFeatures *TenantFeatures
	// tenantRefusals counts refused platform tenants (ADR-20261223121500);
	// nil counts nothing.
	tenantRefusals *TenantRefusals
	// consumerPlanStore and its policy cache enforce consumer plans (ADR-953).
	consumerPlanStore    ConsumerPlanStore
	consumerPlanPolicies *consumerPlanPolicyCache
	// oauthConsumers enrolls MCP OAuth callers as API consumers through
	// apid (ADR-20261124094745); nil leaves them unattributed.
	oauthConsumers     OAuthConsumerEnroller
	oauthConsumerCache *oauthConsumerCache
	// oauthLinks links signed-in MCP callers to consumer keys they hold
	// (ADR-20261124094745); nil answers the link path 404.
	oauthLinks OAuthConsumerLinker
	// upgradeLinks adds upgrade_url to plan-limit refusals
	// (ADR-20261124094745); nil leaves it out.
	upgradeLinks     ConsumerUpgradeLinker
	upgradeLinkCache *upgradeLinkCache
	// tenantUpgradeLinks adds upgrade_url to tenant budget refusals
	// (ADR-20261219084814 §5).
	tenantUpgradeLinks     TenantUpgradeLinker
	tenantUpgradeLinkCache *upgradeLinkCache
	// consumerCredentials stamps consumer credential references and
	// refuses calls missing a required one (ADR-20261206150000); nil
	// leaves requests as they are.
	consumerCredentials     ConsumerCredentialSource
	credentialLinks         ConsumerCredentialLinker
	consumerCredentialCache *consumerCredentialCache
	// mcpSessions remembers MCP sessions whose client declared URL
	// elicitation (ADR-20261125230541).
	mcpSessions mcpSessionCapabilities
	// mcpAccountTools answers the MCP account tools of OAuth consumers
	// (ADR-20261125194510); nil leaves tool lists and calls to the app.
	mcpAccountTools            MCPAccountToolAnswerer
	mcpAccountToolLimiter      *mcpAccountToolLimiter
	tenantRequestBudgetEnabled bool
	// apiMonetization is the API monetization release gate
	// (ADR-20261018090210); nil keeps monetization off.
	apiMonetization func() bool
	// apiMonetizationFlags is the api_monetization platform flag: it
	// releases monetization to the accounts it admits (ADR-20261020170649).
	apiMonetizationFlags *platformflags.Set
	// edgeFlagsRelease is the edge_flags platform flag (ADR-20261124212701):
	// nil routes no request at the edge.
	edgeFlagsRelease *platformflags.Set
	// capabilityAllowed decides a product capability flag for an app's
	// account (ADR-20261023115741); nil releases every capability.
	capabilityAllowed func(capability, accountID string) bool
	// market serves the marketplace host (ADR-20261224104108).
	market *marketHost
	// edgeFeatureFlags releases challenge rules, WAF warn and block, and the
	// penalty box per account (ADR-20261023113721); nil enforces them all.
	edgeFeatureFlags *platformflags.Set
	// instanceRoutes counts route activity per instance-minute for
	// route resource peaks (ADR-20261121170000); nil when not wired.
	instanceRoutes *instanceRouteMinutes
	// trafficFenceFlags is the revocation fence kill switch; nil enforces it.
	trafficFenceFlags *platformflags.Set
	gate              *WakeGate
	// admissionQueue protects the control plane from a simultaneous cold
	// burst across many apps. It is intentionally separate from gate:
	// gate coalesces waiters for one app, while admissionQueue orders the
	// resulting app leaders across plan priorities.
	admissionQueue *wakeAdmissionQueue
	// burstPressure is the immediate request-pressure signal used to
	// trigger bounded scale-out during a public burst. It is local to
	// this gateway process and deliberately separate from scraped
	// metrics, which arrive too late to protect a cold burst.
	burstPressure *burstPressure
	// wakeAhead is the opt-in ADR-977 wake-ahead runner; nil disables it.
	wakeAhead *wakeAheadRunner
	// routePriorities orders the warm-capacity queue by route (ADR-978);
	// nil keeps it FIFO.
	routePriorities *routePriorityCache
	// vmConcurrency enforces the plan's concurrency_per_vm bound after the
	// picker selects a concrete instance. Instance slots and FIFO ordering are
	// gateway-local; production installs a shared admission backend so the
	// queue-depth budget remains fleet-wide. The guest listener stays runtime-
	// agnostic while the edge accounts for streams and upgrades.
	vmConcurrency *vmConcurrencyManager
	// edgeLocalFirst, when set, makes requests a compute edge forwarded use
	// this node's instances first (ADR-20261102081618 §5); nil keeps the
	// global rotation.
	edgeLocalFirst *edgeLocalFirst
	// vmConcurrencyAudit emits vm.inflight_threshold_reached when a request
	// observes a full instance slot set. It shares the gateway audit sink so
	// operators can correlate saturation with wake and reaper events.
	vmConcurrencyAudit RequireAuthnAuditor
	// metrics may be nil; nil-guarded everywhere it is read.
	metrics *Metrics
	// centralRateLimitDegradedLast rate-limits the warning/audit side of a
	// central-counter failure. The per-request metric is deliberately outside
	// this gate. Key space is the closed {app,account,rule,other} scope set.
	centralRateLimitDegradedMu   sync.Mutex
	centralRateLimitDegradedLast map[string]time.Time
	// headHeaders retains a bounded, safe subset of the last successful
	// origin response headers for parked-app HEAD / answers. It is process
	// local; after restart the edge returns 204 until a live response lands.
	headHeaders *edgeHeadHeaderCache
	// appFreezes memoizes each request's app policy snapshot (ADR-570) by its
	// encoding. nil freezes every request from scratch.
	appFreezes *appFreezes
	// headWakes is the process-wide opt-in for legacy HEAD wake behaviour;
	// an App.HeadWakes value can enable it for one app.
	headWakes bool
	// healthState stores the last known wake outcome per app. It is
	// process-local, so it is only the fallback when healthOutcomes (the
	// app's last instance, ADR-641) is unwired or unavailable.
	healthState    sync.Map
	healthOutcomes *healthOutcomeCache
	// mirrorRoundTripper (issue #72 / ADR-124 PR-A3) is the
	// per-request HTTP forwarder the dispatch goroutine uses
	// to reach the mirror VM. Defaults to
	// NewDefaultMirrorRoundTripper(nil) inside dispatchMirror so
	// a nil field is safe; tests inject a stub via
	// WithMirrorRoundTripper.
	mirrorRoundTripper MirrorRoundTripper
	// mirrorResultStore is the durable comparison ledger. It is optional so
	// gateway unit tests and development backends can omit Postgres; production
	// wires the shared PgStore.
	mirrorResultStore mirrorResultStore
	// mirrorSlotLeaseStore coordinates this rule's shadow-VM cap across all
	// gateway replicas. The process-local counter remains the test/development
	// fallback when no shared store is wired.
	mirrorSlotLeaseStore mirrorSlotLeaseStore
	// mirrorSlots preserves the process-local per-rule cap for handlers without
	// a shared mirrorSlotLeaseStore (tests and single-process development). The
	// production path uses expiring Postgres leases across gateway replicas.
	mirrorSlots sync.Map
	// MirrorMaxConcurrentPerRule (issue #72 / ADR-133 / ADR-125
	// PR-A3) is the per-rule concurrent-mirror-VM cap. Loaded
	// from api.MirrorMaxConcurrentPerRule in NewHandlerWith so
	// the gate defaults match the schedd-engine removal of
	// mirrorSlots. Operators can lift the cap via a constant
	// edit + redeploy; ADR-127-style alert covers anomalous
	// sustained cap-at-max saturation.
	MirrorMaxConcurrentPerRule int64
	// log may be nil (defaults to slog.Default()).
	log *slog.Logger
	// requestLogBudget bounds the Info-level gateway_request lines
	// (api.GatewayRequestLogLinesPerSecond); nil writes every line.
	requestLogBudget *requestLogBudget
	// appsSuffix is the configured public suffix (e.g. ".gregale.dev").
	// Non-empty enables a pre-Lookup host suffix check that 404s anything
	// outside it (spec §4.1 noise filter). Custom domains (Pro+) bypass this
	// constraint implicitly by being keys in the routing cache — see
	// WithAppsSuffix docs.
	appsSuffix string
	// selectorSuffixes are the platform hostname suffixes under which the
	// "--" companion and public-port selector applies (WithSelectorSuffixes).
	// Empty keeps the legacy split on every host.
	selectorSuffixes []string
	// egressSink records per-instance HTTP response body bytes for
	// ADR-046 (per-instance egress metering, telemetry only).
	// Set via WithEgressSink from cmd/gatewayd-internal/main.go; nil in
	// unit tests that don't exercise the egress counter.
	// Recording happens in observe() after the proxy returns —
	// see the proxyByNode call site in ServeHTTP.
	egressSink *egresssink.EgressSink
	// proxyFor builds the reverse proxy for an upstream address; overridable in
	// tests. The cap parameter is the plan-derived response body cap
	// (Plan.MaxResponseBodyBytes()); the factory installs an
	// io.LimitReader(resp.Body, cap+1) ModifyResponse hook so the
	// guest EOFs at cap+1 instead of streaming past the cap.
	// Issue #995 Phase 2 / ADR-121.
	proxyFor func(addr string, cap int64) http.Handler
	// proxyByNode builds the reverse proxy for a compute_node.id (issue
	// #98 / ADR-028). When non-nil, the handler dispatches every
	// request through it instead of proxyFor — the string returned by
	// Backend.Pick is interpreted as a node id and dereferenced via
	// the per-node vmmd client cache. nil = legacy addr-based path
	// (default for tests and the e2e harness; production wires
	// ForwardingReverseProxy in cmd/gatewayd-internal/main.go).
	//
	// PR-C (issue #460 / ADR-053): the callback receives the full
	// Target (not just the node id) so the forwarder can stamp
	// ForwardHTTPRequestInit.port with the per-deployment override
	// port the gateway cached at admit time. Legacy callers that
	// still expect the node-id-only shape must update to
	// func(Target) http.Handler — the wire defaulting at vmmd
	// keeps pre-PR-C targets (Port=0) reaching 8080.
	proxyByNode func(t Target) http.Handler
	// crashThrottle limits ADR-733 crash capture requests per app.
	crashThrottle crashCaptureThrottle
	// rawByNode (issue #676 / ADR-080) is the Upgrade-traffic
	// counterpart of proxyByNode. When non-nil, the handler
	// dispatches inbound Connection: Upgrade + Upgrade: <token>
	// requests through it instead of proxyByNode — the raw
	// forwarder opens ForwardRawStream and pumps bytes verbatim
	// into the guest's netns TCP socket. nil = the raw path is
	// disabled (default for tests and the e2e harness without a
	// vmmd overlay; production wires ForwardingRawReverseProxy in
	// cmd/gatewayd-internal/main.go alongside proxyByNode).
	//
	// Detection happens BEFORE proxyByNode is invoked: see the
	// isUpgradeRequest branch at the proxyByNode call site in
	// ServeHTTP. The App.WebSocketEnabled flag is the per-app
	// gate (Free defaults off; Hobby/Pro/Scale default on via
	// Plan.WebSocketEnabled / WebSocketResponseAllowed).
	rawByNode func(t Target) http.Handler
	// managedRealtime owns the opt-in managed WebSocket namespace. It is
	// deliberately checked before host/app lookup and VM wake: the realtime
	// daemon, rather than an application VM, owns these long-lived sockets.
	managedRealtime http.Handler
	// topNSample is the per-request bump for the gateway-side
	// top-N sampler (cmd/gatewayd-internal/topn.go, issue #300). Set via
	// SetTopNSample from cmd/gatewayd-internal/main.go. nil in unit
	// tests; observe() nil-checks before invoking. The function
	// takes the resolved app_id and increments the sampler's
	// rolling-window count — the gauge write itself happens in
	// the sampler's once-per-5s tick.
	topNSample func(appID string)
	// lastSeen records per-instance last_request_at (spec §4.1). nil-safe.
	lastSeen LastSeenSink
	// requestTelemetry (ADR-127) is the in-process recorder that
	// captures one row per gateway-served request at Handler.observe
	// (line 5456). Set via WithRequestTelemetryRecorder from
	// cmd/gatewayd-internal/main.go; nil in unit tests + older
	// call paths. observe nil-checks before enqueueing. The recorder
	// never opens a Postgres connection itself — the publisher
	// (request_telemetry_publisher.go) ships drained rows to apid.
	requestTelemetry *requestTelemetryRecorder
	// slowRequests reports requests in flight too long for an automatic
	// stack capture (ADR-1155); nil disables tracking.
	slowRequests        *SlowRequestWatcher
	requestIDJournal    RequestIDJournalWriter
	usageOutbox         *usageoutbox.Outbox
	requestAuditEnabled bool
	apiDiscoveryEnabled bool

	// streamingEnabled gates the per-app streaming response path
	// (issue #471 / ADR-047). When false (the default), every app is
	// on the legacy buffered path regardless of the per-app
	// apps.streaming_enabled column; an app that emits
	// text/event-stream is buffered end-to-end with a once-per-process
	// deprecation log so a noisy Free-tier app doesn't spam logs.
	// PR-B activates the Flusher path when this is true; PR-A only
	// tests the buffered-fallback AC (#streaming_not_available on
	// Free + a logged deprecation). Set via WithStreamingEnabled from
	// cmd/gatewayd-internal/main.go so production defaults to off and operators
	// opt in per-cluster after PR-B ships.
	streamingEnabled bool
	// retryEnabled is the FAAS_GATEWAY_RETRY operator gate (ADR-201 §1).
	// Off by default; with it off, proxyAttempt calls the forwarder directly
	// and the tree is byte-identical to the pre-ADR-201 path.
	retryEnabled bool
	// breaker is the instance-health breaker shared with the service proxy
	// (ADR-201 §2). Nil when FAAS_GATEWAY_CIRCUIT_BREAKER is off.
	breaker *circuit.Group
	// circuitLastSweep paces idle breaker-key pruning on the public path.
	circuitLastSweep atomic.Int64
	// retryDefault is the policy applied when the gate is on and no
	// kind=retry rule matched. Zero MaxAttempts means no replay, so an
	// operator can enable the gate and roll the behaviour out per-app via
	// edge rules rather than fleet-wide in one step.
	retryDefault RetryPolicy
	// retryMatch resolves the matched kind=retry rule for a request. Nil
	// falls back to retryDefault.
	retryMatch func(app App, r *http.Request) (RetryPolicy, bool)
	// retryObs counts attempts and exhaustions. Nil disables the metric.
	retryObs retryObserver
	// retryBudget caps aggregate replay amplification per app. It is shared
	// with internal service forwarding in production.
	retryBudget        *RetryBudget
	trafficDeadlines   *trafficdeadline.Signer
	trafficRevocations *trafficrevocation.Registry
	// streamingWarned is the once-per-process log dedup for the
	// buffered-fallback deprecation. Keyed on (appID, content-type) so
	// the first instance of an SSE-emitting app under the flag-off
	// path emits one warn line; subsequent requests are silent.
	streamingWarned sync.Map // map[string]struct{} (key = appID)
	// bodyCapWarned is the once-per-process log dedup for the
	// envelope-cap warn-on-approach signal (issue #995 Phase 4 /
	// ADR-121). Keyed on (appID, bucket) so the first instance of
	// an app hitting the 80% / 95% / 100% threshold for the body
	// cap emits one slog.Warn; subsequent requests only bump the
	// Prometheus counter. The dedup is in addition to the
	// per-request atomic.Bool guards in capWriter (which prevent
	// double-increment per request); this sync.Map prevents log
	// floods across many requests.
	bodyCapWarned sync.Map // map[string]struct{} (key = appID + "\x00" + bucket)
	// piApps deduplicates Metrics.PreInstantiateApp calls per appID
	// (issue #273 / ADR-042). A value-typed sync.Map wrapper; the
	// zero value is valid so NewHandlerWith doesn't have to
	// initialise it explicitly. Value semantics avoid the
	// data-race that lazy init would create under -race.
	piApps preInstantiateApps
	// routeSets (ADR-093) is the per-app routeLabelSet map keyed
	// by appID. Lazily created on the first request for an opt-in
	// app (App.RouteMetricsEnabled=true AND the operator kill-
	// switch is enabled) so the cold path is allocation-free for
	// apps that don't opt in. The map is never deleted; a full
	// routeLabelSet only gives up a label idle for
	// api.RouteLabelReuseAfterIdle (ADR-20261026143210 amendment
	// 1). sync.Map because the
	// hot path is the "already created" lookup. nil until
	// SetRouteMetricsEnabled is called from the App→routeSet
	// resolution path.
	routeSets sync.Map // appID(string) → *routeLabelSet
	// billingRouteSets bounds each app's billing route labels independently
	// of route metrics, so opting out of metrics never changes billing.
	billingRouteSets sync.Map // appID(string) → *routeLabelSet
	// routeMetricsEnabled (ADR-093) is the operator kill-switch
	// mirroring the per-app opt-in. When false, every per-app
	// routeSetFor lookup returns nil regardless of
	// app.RouteMetricsEnabled — the customer's flag is inert.
	// Wired from cmd/gatewayd-internal/config.go's `[route_metrics]
	// enabled` field via WithRouteMetricsEnabled. Default false
	// so existing deployments are unaffected.
	routeMetricsEnabled bool
	// requireAuthnAuthn is the bearer-key verifier the
	// per-deployment authz branch uses (issue #560). nil =
	// authz branch disabled (default; matches the pre-issue
	// behaviour where every app is public-by-default). Production
	// wires it from pkg/auth.Middleware.Authn so the
	// authenticate-key path is shared with cmd/apid + the
	// AppLogsHandler (ADR-046). nil-safe at the call site —
	// ServeHTTP skips the authz branch when nil, so unit tests
	// that don't exercise require_authn don't have to wire it.
	requireAuthnAuthn RequireAuthnAuthenticator
	// requireAuthnAudit emits the instances.authn_missing /
	// instances.authn_invalid / instances.authn_scope audit
	// rows when a gated-app request is denied. nil =
	// audit-disabled (tests). Production wires thegatewayd-internal
	// audit emitter so the rows land in the same events table
	// every other gatewayd-scope row uses (cmd/gatewayd-internal/audit.go).
	requireAuthnAudit RequireAuthnAuditor
	// consumerAuthStore resolves app-scoped end-customer keys. nil keeps the
	// legacy anonymous path for apps in optional mode; required mode fails
	// closed when production wiring is missing.
	consumerAuthStore ConsumerAuthStore
	credentialMatcher CredentialMatcher
	// consumerKeyTouches coalesces best-effort last_used_at writes so a hot
	// customer key does not turn every request into a database update.
	consumerKeyTouches    *consumerKeyToucher
	sandboxSuccessTouches *consumerKeyToucher
	// publicAuthCache is the unsealed basic-auth credential
	// cache (issue #477 / ADR-079). Nil = no caching; the
	// basic-auth path falls back to per-request unsealing
	// (slower but safe; used by unit tests that don't want to
	// thread a cache through the constructor). Production
	// wires it from cmd/gatewayd-internal/main.go so the
	// 60s TTL + per-key invalidation through
	// db.NotifyKeyChanged both apply. The cache itself lives
	// in pkg/gateway/public_auth_cache.go.
	publicAuthCache *PublicAuthCache
	// responseCache (ADR-122 §Decision) is the in-process cache
	// the kind=cache applier consults. nil = cache disabled
	// (every request is a cache miss; the runtime never serves
	// from store). Production wires this from
	// cmd/gatewayd-internal/run.go via WithResponseCache; unit
	// tests omit it. The cache's invalidation surface lives on
	// the cache itself (InvalidateByApp
	// / InvalidateAll) and is wired by the db.Notify handler in
	// commit 14.
	responseCache    *ResponseCache
	cacheStageLoader cacheStageLoader
	cacheStageLoad   singleflight.Group
	// contentObserver compares anonymous GET responses on routes without a
	// cache rule (ADR-1188) and the bodies a cache rule stores (ADR-1199);
	// only the outcome reaches request telemetry.
	contentObserver *contentObserver
	// cacheRefresh coalesces detached stale-while-waking refreshes by
	// response-cache key. The customer request returns the stale body while
	// one background wake + origin fetch repopulates the entry.
	cacheRefresh singleflight.Group
	// cacheRefreshing holds the keys with a refresh in flight, so a stale
	// hit for one neither clones its request nor parks a goroutine in
	// cacheRefresh.Do (bug hunt 2026-10-28 O15).
	cacheRefreshing    sync.Map
	cacheWakeRefills   *cacheWakeRefills
	cacheCheckVerifier *cacheCheckVerifier
	// publicAuthUnsealer turns an APP_BASIC_AUTH secretbox
	// sealed blob into the username/password pair the
	// request header carries. nil = unseal disabled (unit
	// tests + dev boxes that don't have the host.age loaded);
	// mode='basic' returns 500 if hit. Production wires the
	// same secretbox.MultiOpen path the apid uses
	// (cmd/gatewayd-internal/main.go → secretbox.MultiOpen
	// → publicAuthUnsealer closure).
	publicAuthUnsealer PublicAuthUnsealer
	// basicAuthVerifiers checks basic auth against verify-only verifiers
	// (ADR-20261110210000 slice 3h); nil keeps the sealed path alone.
	basicAuthVerifiers *BasicAuthVerifiers

	// edgeRules (ADR-089 / issue #561 PR 3) is the
	// per-host LRU-backed matcher consulted between the
	// apps-suffix gate and Backend.Lookup in ServeHTTP.
	// nil = matcher disabled (default; pre-PR-3 behaviour).
	// Production wires it from cmd/gatewayd-internal/edge_rules.go
	// via WithEdgeRules so unit tests + the e2e harness can
	// opt out without touching the gate. The matcher
	// substitutes the gateway.App end-to-end on a `kind=route`
	// hit — downstream RequireAuthn / PublicAuth / wake gate /
	// proxy all see the *target* app's context, not the
	// inbound host's (auth remains per-app).
	edgeRules EdgeRuleMatcher
	// asyncRoutes persists requests matched by kind=async. Nil is a fail-closed
	// runtime wiring error only when such a rule actually matches.
	asyncRoutes AsyncRouteEnqueuer
	// wafInspector evaluates kind=waf samples off the request path
	// (ADR-831 step 1). Nil disables WAF inspection.
	wafInspector WAFInspector
	// wafInline checks headers and URI in-path for warn and block
	// kind=waf rules (ADR-831 amendment 4). Nil makes them observe.
	wafInline WAFInlineChecker
	// wafEmergency checks every app's requests in-path against the WAF
	// emergency rules (ADR-20261202210153). Nil disables them.
	wafEmergency WAFEmergencyChecker
	// challengeKey signs kind=challenge tokens and passes (ADR-831
	// amendment 7). Nil leaves challenge rules unenforced.
	challengeKey []byte
	// challengeNow is the challenge clock; nil means time.Now.
	challengeNow func() time.Time
	// challengeLoad tracks challenge pages per rule for raising the
	// difficulty under attack (ADR-831 amendment 8).
	challengeLoad challengeLoads
	operations    OperationRouteEnqueuer
	// geoReader is the country lookup used by applyEdgeRuleGeo and
	// country-keyed throttles (ADR-091 D21). A nil reader is allowed
	// at boot, but a matched policy that needs geography fails closed.
	// A matched policy fails closed when the reader is unavailable;
	// the daemon itself can still boot without a DB-IP file.
	geoReader CountryReader
	// asnReader resolves the asn match field (ADR-966); nil = absent.
	asnReader ASNReader
	// botVerifier resolves the verified_bot match field (ADR-973); nil = absent.
	botVerifier *BotVerifier
	// penaltyBox holds clients rule penalties boxed (ADR-20261022105846);
	// nil leaves penalties unenforced.
	penaltyBox *PenaltyBox
	// edgeRuleHits counts per-rule matches (ADR-960); nil disables counting.
	edgeRuleHits EdgeRuleHitRecorder
	// resolveTargetApp is the closure the matcher uses to
	// swap the gateway.App when a `kind=route` rule fires.
	// It returns (App{}, false) when the slug is not found
	// or the target is cross-account — the matcher emits
	// `edge_rule.route_blocked` audit + `outcome=blocked`
	// metric in that case. nil = same as edgeRules==nil
	// (matcher disabled; pre-PR-3 behaviour preserved).
	resolveTargetApp    ResolveTargetApp
	resolveTargetPolicy ResolveTargetAppPolicy
	// edgeRuleAudit emits the `edge_rule.route_matched` /
	// `edge_rule.route_blocked` audit rows when a kind=route
	// rule fires (PR 3 only; PR 4-7 extend the kind set).
	// nil = audit-disabled (unit tests). Production wires
	// the gatewaydAuditor thin wrapper from
	// cmd/gatewayd-internal/edge_rules.go so the rows land
	// in the same events table every other gatewayd-scope
	// row uses.
	edgeRuleAudit EdgeRuleAuditor

	// jwtVerifier (ADR-091 / issue #561 PR 5) is the
	// per-rule JWT verify handle consulted by applyEdgeRuleJWT.
	// It is wired by cmd/gatewayd-internal/main.go from the
	// pkg/edgejwks.Verifier constructed against the per-URL JWKS
	// cache; nil = JWT kind disabled (unit tests + pre-PR-5 builds).
	jwtVerifier                       JWTVerifier
	platformTenantExternalRefResolver PlatformTenantExternalRefResolver

	// internalSvcVerifier (ADR-119 / issue #477 #4) is the
	// per-service public-key allowlist consulted by
	// applyIngressInternalSvc and the parallel
	// SynthServer.applyIngressInternalSvc (synth.go). It is
	// wired by cmd/gatewayd-internal/internal_svc_verifier.go
	// from the env-loaded FAAS_INTERNAL_SVC_PUBKEYS map (a JSON
	// document mapping svcName→PEM-encoded Ed25519 public key).
	// nil = internal_only mode disabled — the gate short-circuits
	// to a 500 "operator_error" if an app is somehow in
	// internal_only mode without the verifier wired (defence in
	// depth: a misconfiguration that lets every internal-only
	// request through is worse than a 500).
	internalSvcVerifier InternalSvcVerifier

	// validator (PR-B) is the per-rule JSON-Schema validate
	// handle consulted by applyEdgeRuleValidate. Wired via
	// WithValidator from cmd/gatewayd-internal/edge_validate.go
	// (which adapts the pkg/edgevalidate.Manager to the
	// gateway.Validator interface). nil = validate kind
	// disabled (unit tests + pre-PR-B builds). The applier
	// short-circuits to fall-through when nil — same posture
	// as jwtVerifier above.
	validator Validator

	// drain (issue #587 / PR-A) is the per-request WaitGroup-backed
	// tracker the gateway's shutdown drain waits on. nil = drain
	// disabled (default for unit tests + the e2e harness that
	// doesn't exercise graceful shutdown). Wired from
	// cmd/gatewayd-internal/main.go via WithInFlightTracker so
	// production has ONE tracker per daemon, shared with the
	// control mux + InternalReverseProxy + TraceHandler via the
	// same setter on each. ServeHTTP does
	// `defer h.drain.Begin("http")()` so every return path
	// (including the early-out problem writes) is bounded by
	// the drain budget. The Begin closure is no-op-safe when
	// h.drain == nil — see the wrapper in serveHTTPWithDrain
	// for the nil guard.
	drain *drain.Tracker
	// wakePageAudit records browser wake-page visits in the shared events
	// stream. It uses the existing narrow best-effort auditor seam so this
	// package stays independent of cmd/gatewayd-internal and pkg/state.
	wakePageAudit RequireAuthnAuditor
	// wakeAdmissionAudit records priority overrides in the shared events
	// stream. It is best-effort and nil in tests.
	wakeAdmissionAudit RequireAuthnAuditor
	// wakePageMu / wakePageCycles correlate pages served before a detached
	// wake returns with the scheduler-issued wake ID. That ID is not known
	// until EnsureWarm/Admit completes, so pending visits are flushed by the
	// wake leader when the real ID becomes available.
	wakePageMu     sync.Mutex
	wakePageCycles map[string]*wakePageCycle
	// sessionAffinityKey seals the opaque per-app instance cookie. It is
	// process-local by design: a restart invalidates old hints and lets the
	// next request receive a fresh cookie without exposing instance IDs.
	sessionAffinityKey      [32]byte
	sessionAffinityKeyValid bool
}

// emptyAccountWarned is the process-wide trip flag for
// warnEmptyAccountOnce (ADR-040). Empty AccountID only appears in
// fakeBackend unit tests; production joins always populate it. Logging
// every test invocation would flood logs in `-count=10` runs.
var emptyAccountWarned atomic.Bool

// warnEmptyAccountOnce logs a debug-level warning the first time ServeHTTP
// sees an App with an empty AccountID (ADR-040). After that, subsequent
// occurrences are silent. The atomic flag is process-scoped, not per-Handler,
// because the warning is genuinely a code-path bug and one log line is
// enough to surface it.
func (h *Handler) warnEmptyAccountOnce() {
	if emptyAccountWarned.CompareAndSwap(false, true) {
		if h.log != nil {
			h.log.Debug("gateway: app.AccountID empty at rate-limit check; passing through unmetered (ADR-040)",
				"note", "production joins always populate AccountID; empty only in fakeBackend tests")
		}
	}
}

// NewHandler wires the edge with the spec's defaults (wake queue 512/30 s, spec
// §4.1) and the new Metrics + slog bundle. The host→app routing cache lives
// inside the Backend (it fronts Postgres).
func NewHandler(backend Backend) *Handler {
	return NewHandlerWith(backend, NewMetrics(), slog.Default())
}

// NewHandlerWith lets tests inject a custom Metrics bundle (to assert on the
// registry) and a custom slog logger.
func NewHandlerWith(backend Backend, m *Metrics, log *slog.Logger) *Handler {
	h := &Handler{
		backend:        backend,
		limiter:        NewLimiter(),
		preAuthLimiter: newPreAuthSourceLimiter(),
		// The request bodies this gateway holds at once: spooled uploads
		// on disk, validate-rule bodies in the heap.
		bodySpoolBudget:   newRequestBodySpoolBudget(api.RequestBodySpoolNodeBytes, api.RequestBodySpoolPerClient),
		keyLookups:        newKeyLookupLimiter(),
		publicAuthGuesses: newPublicAuthGuessLimiter(),
		coldWakeClients:   newColdWakeClientBudget(),
		bodyMemoryBudget:  newRequestBodyMemoryBudget(),
		// routeLimiter is built with NewLimiterWithLRU (#887) so
		// the per-rule bucket map — keyed by appID+"\x00"+ruleID —
		// cannot grow unboundedly; full-bucket-only eviction
		// invariant means an attacker cannot weaponise eviction to
		// bypass a partially-drained rule.
		routeLimiter: NewLimiterWithLRU(EdgeRuleCacheCap),
		// routeConsumerLimiter (ADR-104, issue #881 Phase 3) is
		// the per-rule per-consumer bucket map, separate scope so
		// per-rule buckets and per-consumer buckets never fight
		// for slots. Sized 10x the per-rule cap because the
		// per-consumer scope multiplies by the per-rule
		// MaxKeysPerRule ceiling (default 1000) — see plan
		// §"Eviction interaction". The full-bucket-only invariant
		// is inherited from routeLimiter's discipline; the
		// __other__ collapse bucket is additionally pinned (see
		// ratelimit.go::bucket.pinned).
		routeConsumerLimiter: NewLimiterWithLRU(EdgeRuleConsumerCacheCap),
		accountLimiter:       NewLimiter(),
		contentObserver:      newContentObserver(api.RouteContentObserverMaxURLs),
		gate:                 NewWakeGate(api.WakeQueueCap, time.Duration(api.WakeQueueTTLSeconds)*time.Second),
		admissionQueue: newWakeAdmissionQueue(
			api.GatewayWakeAdmissionParallelism,
			api.GatewayWakeAdmissionQueueCap,
			func(plan string, depth int) {
				if m != nil {
					m.SetWakeAdmissionQueueDepth(plan, depth)
				}
			},
		),
		burstPressure:      &burstPressure{},
		retryBudget:        NewRetryBudget(0, nil),
		metrics:            m,
		headHeaders:        newEdgeHeadHeaderCache(),
		appFreezes:         newAppFreezes(),
		log:                log,
		requestLogBudget:   newRequestLogBudget(),
		wakePageCycles:     make(map[string]*wakePageCycle),
		consumerKeyTouches: newConsumerKeyToucher(),
		// mirrorSlots is sync.Map (zero value ready); the cap is
		// loaded from api.MirrorMaxConcurrentPerRule (default 5)
		// so the per-rule VM cost circuit matches the MirrorMaxLifetimeSeconds
		// envelope. PR-A3 code-review fix #3 moved ownership from
		// schedd's Engine to here so the cap reflects "VMs in
		// flight" (admit → round-trip complete), not "admit attempts".
		MirrorMaxConcurrentPerRule: api.MirrorMaxConcurrentPerRule,
	}
	// Randomness failure is not expected on a running host. If it does happen,
	// fail closed for cookie hints rather than issuing tokens under a known key.
	_, err := rand.Read(h.sessionAffinityKey[:])
	h.sessionAffinityKeyValid = err == nil
	if h.admissionQueue != nil {
		h.admissionQueue.setPreemptSink(func(_ context.Context, event admissionPreemption) {
			if m != nil {
				m.ObserveWakeAdmissionPreempt(event.fromPlan, event.toPlan)
			}
		})
	}
	h.vmConcurrency = newVMConcurrencyManager(func(plan string, delta int64) {
		if m != nil {
			m.ObserveVMInflightDelta(plan, delta)
		}
	})
	h.vmConcurrency.setQueueDepthSink(func(appID, plan string, depth int) {
		if m != nil {
			m.SetConcurrencyQueueDepth(appID, plan, depth)
		}
	})
	// piApps is a value-typed sync.Map wrapper; its zero value is valid
	// and no init is required (avoiding a lazy-init write that would
	// race with parallel ServeHTTP readers — the load test under -race
	// caught that pattern; see the field doc).
	h.proxyFor = defaultProxy
	// Route priorities also order the cold-wake queue (ADR-20261018181846).
	h.gate.classifier = h
	// A wake generation outlives schedd's leader and its reply's trip back,
	// so schedd's own outcome, not the gate's deadline, ends it.
	h.gate.leaderFloor = sched.DefaultWakeLeaderBudget + time.Second
	return h
}

// WithSelectorSuffixes limits the "--" selector split to hosts under the
// given platform suffixes (for example ".gregale.dev"). Custom domains then
// route whole even when they contain "--", as every internationalized domain
// does. Call before serving.
func (h *Handler) WithSelectorSuffixes(suffixes ...string) *Handler {
	h.selectorSuffixes = h.selectorSuffixes[:0]
	for _, suffix := range suffixes {
		suffix = strings.ToLower(strings.TrimSpace(suffix))
		if suffix == "" || slices.Contains(h.selectorSuffixes, suffix) {
			continue
		}
		if suffix[0] != '.' {
			suffix = "." + suffix
		}
		h.selectorSuffixes = append(h.selectorSuffixes, suffix)
	}
	return h
}

// WithAppsSuffix sets the configured wildcard suffix filter (call before serving).
// When set, every request whose Host doesn't end in this suffix is rejected
// with 404 BEFORE consulting the cache. Custom domains on a different suffix
// are intended to be reached via the Lookup table directly (M5); this PR only
// adds the wildcard-apps-domain guard.
func (h *Handler) WithAppsSuffix(suffix string) *Handler {
	// Leading dot normalization so callers can pass either form.
	if suffix != "" && suffix[0] != '.' {
		suffix = "." + suffix
	}
	h.appsSuffix = strings.ToLower(suffix)
	return h
}

// WithLastSeenSink installs the LastSeenSink that records per-instance
// last_request_at (spec §4.1). Production wires a PG-flushing impl from
// schedd; tests use the in-memory implementation (idle.go).
func (h *Handler) WithLastSeenSink(sink LastSeenSink) *Handler {
	h.lastSeen = sink
	return h
}

// WithLimiter installs the per-app rate limiter. Production wires the
// token-bucket Limiter; load tests install an unlimitedLimiter so they
// aren't constrained by the plan rps/burst from newTestHandler's
// PlanPro default (which would 429 ~half of a 1k rps test). Treat this
// as a test-only seam; do NOT expose it as a config knob.
func (h *Handler) WithLimiter(l *Limiter) *Handler {
	h.limiter = l
	return h
}

// WithCentralBackend (ADR-104 amendment 5, issue #881 Phase 4 C3)
// installs the production CentralBackend on every per-process
// Limiter the Handler owns (per-app, per-account, per-rule,
// per-consumer), and makes it available to opted-in pre-auth routes.
// nil is accepted — the call sites fall back to
// the noopCentralBackend default. Production wiring lives in
// cmd/gatewayd-internal/run.go's centralBackendFromConfig helper
// and is conditioned on cfg.RateLimit.Mode == "central".
//
// Single-threaded wire-time invariant: this MUST be called
// before ServeHTTP starts accepting requests. Mutating the
// backend mid-flight would race with the central consume
// (Limiter.central is read without holding the limiter mutex).
func (h *Handler) WithCentralBackend(central CentralBackend) *Handler {
	if central == nil {
		return h
	}
	h.preAuthCentral = central
	for _, limiter := range h.limiters() {
		limiter.central = central
		limiter.centralErrorObserver = h.observeCentralRateLimitDegraded
		limiter.centralFallbackObserver = h.observeCentralRateLimitFallback
	}
	if h.metrics != nil && h.metrics.rateLimitShared != nil && !h.limiter.isNoopBackend() {
		h.metrics.rateLimitShared.Set(1)
	}
	return h
}

// WithRateLimitOutageGrace replaces api.TrafficRateLimitOutageGrace on every
// Limiter the Handler owns; a negative grace refuses at the first central
// failure. Test fleets use it to cross the grace. Call before serving.
func (h *Handler) WithRateLimitOutageGrace(grace time.Duration) *Handler {
	for _, limiter := range h.limiters() {
		limiter.centralOutageGrace = grace
	}
	return h
}

// WithRateLimitLeasing makes every Limiter the Handler owns spend central
// tokens from local leases (ADR-1520) instead of consulting Postgres per
// request. It matters only after WithCentralBackend installed a backend that
// grants tokens in batches. Call before serving requests.
func (h *Handler) WithRateLimitLeasing(cfg LeaseConfig) *Handler {
	var observer LeaseObserver
	if h.metrics != nil {
		observer = h.metrics
	}
	for _, limiter := range h.limiters() {
		limiter.EnableLeasing(cfg, observer)
	}
	return h
}

// WithPreAuthCentralBackend enables the separately opt-in, shared source
// budget on exact pre-auth routes. It is wired at boot even when the general
// app/account limiter remains in local mode. A nil backend leaves those routes
// on observable local fallback. Call before serving requests.
func (h *Handler) WithPreAuthCentralBackend(central CentralBackend) *Handler {
	h.preAuthCentral = central
	return h
}

// observeCentralRateLimitDegraded makes refused shared admission visible.
// Metrics count every store error. Logs and audit rows are rate-limited
// per closed scope so a Postgres outage does not create an additional write
// storm. The audit attempt gets its own short context because the failed
// central consume may have exhausted or cancelled the request's child context.
func (h *Handler) observeCentralRateLimitDegraded(ctx context.Context, scope string, err error) {
	if h == nil || err == nil {
		return
	}
	switch scope {
	case rateLimitScopeApp, rateLimitScopeAccount, rateLimitScopeRule, rateLimitScopePreAuth:
	default:
		scope = "other"
	}
	if h.metrics != nil {
		h.metrics.ObserveRateLimitDegraded(scope)
	}

	now := time.Now()
	h.centralRateLimitDegradedMu.Lock()
	if h.centralRateLimitDegradedLast == nil {
		h.centralRateLimitDegradedLast = make(map[string]time.Time, 4)
	}
	last := h.centralRateLimitDegradedLast[scope]
	if !last.IsZero() && now.Sub(last) < centralRateLimitDegradedCooldown {
		h.centralRateLimitDegradedMu.Unlock()
		return
	}
	h.centralRateLimitDegradedLast[scope] = now
	h.centralRateLimitDegradedMu.Unlock()

	if h.log != nil {
		h.log.Warn("gateway shared rate admission unavailable",
			"scope", scope, "error", err)
	}
	var audit RequireAuthnAuditor
	if h.requireAuthnAudit != nil {
		audit = h.requireAuthnAudit
	} else if h.edgeRuleAudit != nil {
		audit = h.edgeRuleAudit
	}
	if audit != nil {
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Millisecond)
		defer cancel()
		audit.Emit(auditCtx, "ratelimit_degraded", nil, map[string]any{
			"scope": scope,
			"error": err.Error(),
		})
	}
}

// observeCentralRateLimitFallback makes a shared counter outage inside the
// outage grace visible: limits still hold, but per gateway. The warning log
// shares the degraded path's per-scope cooldown under its own key.
func (h *Handler) observeCentralRateLimitFallback(_ context.Context, scope string, err error) {
	if h == nil || err == nil {
		return
	}
	switch scope {
	case rateLimitScopeApp, rateLimitScopeAccount, rateLimitScopeRule:
	default:
		scope = "other"
	}
	if h.metrics != nil {
		h.metrics.ObserveRateLimitLocalFallback(scope)
	}
	now := time.Now()
	key := "fallback:" + scope
	h.centralRateLimitDegradedMu.Lock()
	if h.centralRateLimitDegradedLast == nil {
		h.centralRateLimitDegradedLast = make(map[string]time.Time, 8)
	}
	last := h.centralRateLimitDegradedLast[key]
	if !last.IsZero() && now.Sub(last) < centralRateLimitDegradedCooldown {
		h.centralRateLimitDegradedMu.Unlock()
		return
	}
	h.centralRateLimitDegradedLast[key] = now
	h.centralRateLimitDegradedMu.Unlock()
	if h.log != nil {
		h.log.Warn("gateway shared rate counter unavailable; enforcing limits per gateway within the outage grace",
			"scope", scope, "grace", api.TrafficRateLimitOutageGrace, "error", err)
	}
}

// InvalidateRateLimit drops the in-process fallback/header mirror for
// (scope, subjectID, plan) on every Limiter the Handler owns. It remains as a
// compatibility hook for explicit operator invalidation; central admission no
// longer wires the former per-consume PG NOTIFY listener. nil subjectID
// is rejected (defence-in-depth — a malformed payload from an
// adversarial daemon cannot wipe every bucket for the scope).
//
// Backward-compat note: the Limiter's existing Forget /
// ForgetAccount API is keyed by appID / accountID, not by the
// (scope, subject_id, plan) triple. We translate the triple
// back into the matching key shape before calling Forget.
// This is intentionally minimal — a future PR that gives the
// Limiter a more granular Forget(scope, subjectID, plan)
// signature can replace this shim without changing the wire.
func (h *Handler) InvalidateRateLimit(scope, subjectID, plan string) {
	if h == nil || subjectID == "" {
		return
	}
	switch scope {
	case rateLimitScopeApp:
		for _, l := range h.limiters() {
			l.Forget(subjectID)
		}
	case rateLimitScopeAccount:
		for _, l := range h.limiters() {
			l.ForgetAccount(subjectID)
		}
	case rateLimitScopeRule:
		// Rule scope: per-rule bucket key is
		// appID+"\x00"+ruleID. We don't have appID in the
		// payload (subject_id IS the rule UUID), so we walk
		// every bucket looking for a key that ends with the
		// subject_id suffix. This is O(n) over the LRU map
		// per notification — bounded by EdgeRuleCacheCap (10k)
		// so acceptable as a degraded-mode invalidation.
		// A future PR can add a per-rule Forget(scope, ruleID)
		// to skip the scan.
		h.invalidateRuleBySuffix(subjectID)
	default:
		// Unknown scope: drop the notification silently. The
		// SQL CHECK would have rejected it before the trigger
		// fired, so this branch only catches a future scope
		// addition without a handler update.
	}
}

// limiters returns the slice of *Limiter the Handler owns;
// helper for InvalidateRateLimit so every scope walks the same
// set without copy-pasting the four fields.
func (h *Handler) limiters() []*Limiter {
	out := make([]*Limiter, 0, 4)
	if h.limiter != nil {
		out = append(out, h.limiter)
	}
	if h.accountLimiter != nil {
		out = append(out, h.accountLimiter)
	}
	if h.routeLimiter != nil {
		out = append(out, h.routeLimiter)
	}
	if h.routeConsumerLimiter != nil {
		out = append(out, h.routeConsumerLimiter)
	}
	return out
}

// invalidateRuleBySuffix scans the per-rule + per-consumer LRU
// maps for any bucket whose key ends with "\x00"+ruleID and
// drops it. O(n) per notification but bounded by
// EdgeRuleCacheCap (10k) + EdgeRuleConsumerCacheCap (100k).
func (h *Handler) invalidateRuleBySuffix(ruleID string) {
	suffix := "\x00" + ruleID
	for _, l := range h.limiters() {
		for _, k := range l.bucketKeys() {
			if strings.HasSuffix(k, suffix) {
				l.Forget(k)
			}
		}
	}
}

// WithRouteConsumerLimiter (ADR-104, issue #881 Phase 3) installs
// the per-rule per-consumer token-bucket throttle. Production
// wires NewLimiterWithLRU(EdgeRuleConsumerCacheCap) in NewHandlerWith
// alongside WithLimiter; load tests install a noop limiter so
// per-consumer accounting doesn't constrain the test's own rate
// generator. nil disables per-consumer throttling — the throttle
// applier falls back to the per-rule AllowWithParams path (PR #887
// back-compat shape), so a test that doesn't wire this surface
// exercises the Phase 1+2 behaviour bit-for-bit.
func (h *Handler) WithRouteConsumerLimiter(l *Limiter) *Handler {
	h.routeConsumerLimiter = l
	return h
}

// WithAccountLimiter installs the per-account rate limiter (ADR-040).
// Production wires the token-bucket Limiter constructed in NewHandlerWith;
// load tests install an unlimitedAccountLimiter so they aren't constrained
// by the plan RPM from newTestHandler's PlanPro default. Same test-only
// contract as WithLimiter — do NOT expose as a config knob.
func (h *Handler) WithAccountLimiter(l *Limiter) *Handler {
	h.accountLimiter = l
	return h
}

// WithWakePageAudit installs the best-effort sink for wake.page_served rows.
// Production wires gatewayd's shared events writer; nil keeps the page usable
// in tests and on installations that do not enable the audit stream.
func (h *Handler) WithWakePageAudit(audit RequireAuthnAuditor) *Handler {
	h.wakePageAudit = audit
	return h
}

// WithWakeAdmissionAudit installs the best-effort sink for wake.preempted
// rows emitted when a higher-tier cold wake bypasses a lower-tier queued wake.
func (h *Handler) WithWakeAdmissionAudit(audit RequireAuthnAuditor) *Handler {
	h.wakeAdmissionAudit = audit
	if h.admissionQueue != nil {
		h.admissionQueue.setPreemptSink(func(ctx context.Context, event admissionPreemption) {
			if audit != nil {
				audit.Emit(ctx, "wake.preempted", nil, map[string]any{
					"from_app_id": event.fromApp,
					"from_plan":   event.fromPlan,
					"to_app_id":   event.toApp,
					"to_plan":     event.toPlan,
				})
			}
		})
	}
	return h
}

// WithVMConcurrencyAudit installs the best-effort sink for per-instance
// concurrency saturation events. Production points this at the shared
// gateway audit writer; nil keeps the limiter useful in tests and on boxes
// without event persistence.
func (h *Handler) WithVMConcurrencyAudit(audit RequireAuthnAuditor) *Handler {
	h.vmConcurrencyAudit = throttleRepeatedAudit(audit)
	return h
}

// WithConcurrencyQueueAdmission installs the shared permit backend that makes
// max_queue_depth a fleet-wide per-app cap across gateway replicas. A nil
// backend retains process-local admission for tests and single-process embeds.
func (h *Handler) WithConcurrencyQueueAdmission(admission ConcurrencyQueueAdmission) *Handler {
	if h != nil && h.vmConcurrency != nil {
		h.vmConcurrency.setQueueAdmission(admission)
	}
	return h
}

// WithForwarding installs the per-node HTTP→gRPC forwarder built by
// pkg/gateway/forwardproxy.go (issue #98 / ADR-028). When set, every
// request dispatches through fn(nodeID) where nodeID is the value
// Backend.Pick returned. nil-safe: pass nil to revert to the legacy
// addr-based proxy path (used by tests and the e2e harness).
func (h *Handler) WithForwarding(fn func(t Target) http.Handler) *Handler {
	h.proxyByNode = fn
	return h
}

// WithRawForwarding installs the per-node raw-bytes Upgrade
// forwarder (issue #676 / ADR-080) built by
// pkg/gateway/forwardproxy.go's ForwardingRawReverseProxy. When
// set, every inbound Connection: Upgrade + Upgrade: <token>
// request whose App.WebSocketEnabled is true dispatches through
// fn(nodeID). Reuses the same NodeClientLookup that
// WithForwarding installs (the raw RPC runs on the same per-node
// gRPC channel as the plain-HTTP RPC). nil = the raw path is
// disabled (default for tests without the vmmd overlay; production
// wires this in cmd/gatewayd-internal/main.go alongside WithForwarding).
func (h *Handler) WithRawForwarding(fn func(t Target) http.Handler) *Handler {
	h.rawByNode = fn
	return h
}

// WithStreamingEnabled flips the per-app streaming response path on
// or off (issue #471 / ADR-047). Production default is false; the
// e2e harness + metal tests opt in per-process so PR-B's Flusher
// path can be exercised end-to-end without a fleet-wide rollout.
// The flag is a single global gate — the per-app apps.streaming_enabled
// column is read in ServeHTTP and combined with this flag to decide
// whether to actually stream. Mutates the receiver in place; the
// returned *Handler is the same pointer (fluent-chaining convention
// matching WithEgressSink / WithLimiter / etc).
func (h *Handler) WithStreamingEnabled(enabled bool) *Handler {
	h.streamingEnabled = enabled
	return h
}

// WithManagedRealtime installs the managed realtime handler. Requests under
// realtime.ManagedPathPrefix are dispatched to it before ordinary app
// routing, authentication, admission, or VM wake. Passing nil disables the
// reserved namespace.
func (h *Handler) WithManagedRealtime(handler http.Handler) *Handler {
	h.managedRealtime = handler
	return h
}

// WithRouteMetricsEnabled (ADR-093) arms the operator kill-switch
// for the per-route observability surface. When false, every
// per-app routeSetFor lookup returns nil regardless of
// app.RouteMetricsEnabled — the customer's flag is inert. The
// setter is fluent for chaining (same shape as the rest of the
// Handler.With* family). Wired from
// cmd/gatewayd-internal/config.go's `[route_metrics] enabled`
// field via the runtime config init.
func (h *Handler) WithRouteMetricsEnabled(enabled bool) *Handler {
	h.routeMetricsEnabled = enabled
	return h
}

// WithRequireAuthn (issue #560) arms the per-deployment token
// gate. authn must satisfy RequireAuthnAuthenticator —
// production passes the *pkg/auth.Middleware from cmd/gatewayd-internal/
// (which exposes its Authn field). audit may be nil (audit-
// disabled mode); the authz branch still fires but the
// instances.authn_* rows are dropped. A nil authenticator is tolerated only
// for apps that do not request the gate; protected apps receive 503 so a
// wiring regression cannot make them public.
//
// The setter returns *Handler for fluent chaining (same shape as
// every other Handler.With*).
func (h *Handler) WithRequireAuthn(authn RequireAuthnAuthenticator, audit RequireAuthnAuditor) *Handler {
	h.requireAuthnAuthn = authn
	h.requireAuthnAudit = audit
	return h
}

// CredentialMatcher answers whether a stored credential hash is the one a
// presented token may hold. Stored hashes are keyed by a secret only apid
// holds (ADR 20261029202403), so the gateway asks apid
// (apidgrpc.CredentialMatcher, which caches matches).
type CredentialMatcher interface {
	Match(ctx context.Context, column string, stored, sum []byte) (bool, error)
}

// WithCredentialMatcher routes consumer-key checks through apid. Without
// one the gateway compares plain hashes itself (unit tests).
func (h *Handler) WithCredentialMatcher(m CredentialMatcher) *Handler {
	h.credentialMatcher = m
	return h
}

// WithConsumerAuth arms the app consumer-key gate. store may be nil in unit
// tests or in a legacy deployment; optional apps remain backwards-compatible,
// while required apps fail closed with a service-unavailable response rather
// than silently accepting anonymous traffic.
func (h *Handler) WithConsumerAuth(store ConsumerAuthStore) *Handler {
	h.consumerAuthStore = store
	if store != nil && h.consumerKeyTouches == nil {
		h.consumerKeyTouches = newConsumerKeyToucher()
	}
	if _, ok := store.(sandboxPartnerStore); ok {
		h.sandboxSuccessTouches = newConsumerKeyToucher()
	}
	return h
}

// WithEdgeRules (ADR-089 / issue #561 PR 3) arms the
// per-host edge-rule matcher. matcher may be nil (matcher
// disabled; pre-PR-3 behaviour preserved for unit tests +
// the e2e harness). resolve may be nil when matcher is
// nil; when matcher is non-nil resolve MUST be non-nil —
// production wires the AppBySlug closure from
// cmd/gatewayd-internal/run.go so the same-account check
// at matchAndSubstituteRoute sees a real AccountID on
// every target App. audit may be nil (audit-disabled
// mode); the matcher still substitutes the App but the
// `edge_rule.route_matched` / `edge_rule.route_blocked`
// rows are dropped (mirrors WithRequireAuthn's
// `audit may be nil` shape).
//
// Returns *Handler for fluent chaining (same shape as
// every other Handler.With*).
func (h *Handler) WithEdgeRules(matcher EdgeRuleMatcher, resolve ResolveTargetApp, audit EdgeRuleAuditor) *Handler {
	h.edgeRules = matcher
	h.resolveTargetApp = resolve
	h.edgeRuleAudit = throttleRepeatedAudit(audit)
	return h
}

// WithAsyncRouteEnqueuer arms durable enqueue for kind=async rules.
func (h *Handler) WithAsyncRouteEnqueuer(enqueuer AsyncRouteEnqueuer) *Handler {
	h.asyncRoutes = enqueuer
	return h
}

// WithDeclaredRouteMatcher arms the opt-in pre-wake route contract. The
// matcher is deliberately a narrow seam so the gateway package does not need
// to import state or OpenAPI parsing code. A nil matcher is treated as a
// configuration error for apps that have OnlyAllowDeclaredRoutes enabled.
func (h *Handler) WithDeclaredRouteMatcher(matcher DeclaredRouteMatcher) *Handler {
	h.declaredRoutes = matcher
	return h
}

// WithRouteLabelPins wires the selected-route lookup (ADR-20261028110044
// amendment 4). Nil keeps every label evictable, as before.
func (h *Handler) WithRouteLabelPins(pins RouteLabelPins) *Handler {
	h.routeLabelPins = pins
	return h
}

// enforceDeclaredRoute applies the app's declared-route contract. It runs
// after gateway-owned CORS preflight handling (which may answer OPTIONS
// without an application) but before authentication, rate limiting, and the
// wake/admission path. The original public path is supplied by ServeHTTP so a
// rewrite cannot accidentally broaden or narrow the OpenAPI contract.
func (h *Handler) enforceDeclaredRoute(w http.ResponseWriter, r *http.Request, app App, requestPath, requestMethod string) bool {
	if app.PinnedDeploymentScope != "" && h.declaredRoutes != nil {
		if resolver, ok := h.declaredRoutes.(interface {
			ResolveScopedRoutePolicy(context.Context, App) (App, error)
		}); ok {
			resolved, err := resolver.ResolveScopedRoutePolicy(r.Context(), app)
			if err != nil {
				w.Header().Set("X-Faas-Error-Reason", api.CodeDeclaredRoutePolicyUnavailable)
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeDeclaredRoutePolicyUnavailable,
					"Declared route policy unavailable", "the environment route policy could not be loaded"))
				return true
			}
			app = resolved
		}
	}
	if !app.OnlyAllowDeclaredRoutes {
		return false
	}
	// The gateway answers the app's health path itself without a VM, so it
	// is not app surface the gate protects; refusing it broke uptime
	// monitors on apps that turned the gate on (Hunt 32 H32-48, ADR-091
	// amendment 2026-11-10). A health path that wakes the app stays gated.
	if h.answersHealthAtEdge(r, app, requestPath) {
		return false
	}
	if h.declaredRoutes == nil {
		w.Header().Set("X-Faas-Error-Reason", api.CodeDeclaredRoutePolicyUnavailable)
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeDeclaredRoutePolicyUnavailable,
			"Declared route policy unavailable", "the gateway has no declared-route matcher configured"))
		return true
	}
	allowed, err := h.declaredRoutes.MatchDeclaredRoute(r.Context(), app, requestPath, requestMethod)
	// Frameworks run a POST carrying X-HTTP-Method-Override: DELETE (or
	// ?_method=DELETE) as DELETE, so the method the app will run must be
	// declared too, as the protective gates already require (ADR-091
	// amendment 2026-11-04, round 11).
	if override := EdgeRuleMethodOverride(r.Context()); err == nil && allowed && override != "" && override != requestMethod {
		allowed, err = h.declaredRoutes.MatchDeclaredRoute(r.Context(), app, requestPath, override)
		if err == nil && !allowed {
			requestMethod = requestMethod + " (as " + override + ")"
		}
	}
	if err != nil {
		if h.log != nil {
			h.log.Warn("gateway: declared route policy unavailable", "app_id", app.ID, "path", logsanitize.Field(requestPath), "method", logsanitize.Field(requestMethod), "err", logsanitize.FieldAny(err))
		}
		w.Header().Set("X-Faas-Error-Reason", api.CodeDeclaredRoutePolicyUnavailable)
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeDeclaredRoutePolicyUnavailable,
			"Declared route policy unavailable", "the configured OpenAPI document or route list could not be loaded"))
		return true
	}
	if allowed {
		return false
	}
	w.Header().Set("X-Faas-Error-Reason", api.CodeUndeclaredRoute)
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeUndeclaredRoute,
		"Route not declared", fmt.Sprintf("%s %s is not declared for this app", requestMethod, requestPath)))
	return true
}

// CountryReader is the narrow GeoIP seam used by geo access rules and
// country-keyed throttles. *geoip.Reader is the production implementation;
// the interface keeps request-policy tests independent from a binary MMDB.
type CountryReader interface {
	Lookup(net.IP) (country string, ok bool, err error)
}

// WithGeoReader (ADR-091 D21 / §4.1.2.8b) arms the geographic lookup
// consulted by geo access rules and country-keyed throttles. A nil reader is
// allowed at boot, but any matched policy that needs it fails closed with 503.
func (h *Handler) WithGeoReader(r CountryReader) *Handler {
	h.geoReader = r
	return h
}

// WithEdgeRuleHitRecorder arms per-rule hit counting (ADR-960). nil disables it.
func (h *Handler) WithEdgeRuleHitRecorder(r EdgeRuleHitRecorder) *Handler {
	h.edgeRuleHits = r
	return h
}

// WithJWTVerifier (ADR-091 / issue #561 PR 5) arms the per-rule
// JWT verify handle consulted by applyEdgeRuleJWT. v may be nil
// (JWT kind disabled; pre-PR-5 + unit-test posture). The verifier
// is a pkg/edgejwks.Verifier wrapped behind the narrow JWTVerifier
// interface so pkg/gateway doesn't import pkg/edgejwks (the
// cmd-side adapter builds the wrapper in
// cmd/gatewayd-internal/edge_rules_jwks.go).
func (h *Handler) WithJWTVerifier(v JWTVerifier) *Handler {
	h.jwtVerifier = v
	return h
}

// WithPlatformTenantExternalRefResolver arms verified JWT-to-tenant lookup.
// A nil resolver leaves opted-in rules unavailable and therefore fail-closed.
func (h *Handler) WithPlatformTenantExternalRefResolver(r PlatformTenantExternalRefResolver) *Handler {
	h.platformTenantExternalRefResolver = r
	return h
}

// WithValidator (PR-B) arms the per-rule JSON-Schema validate
// handle consulted by applyEdgeRuleValidate. v may be nil
// (validate kind disabled; unit tests + pre-PR-B posture).
// Production wires the cmd-side adapter
// (cmd/gatewayd-internal/edge_validate.go) which adapts
// pkg/edgevalidate.Manager to the narrow Validator interface
// so pkg/gateway never imports pkg/edgevalidate.
func (h *Handler) WithValidator(v Validator) *Handler {
	h.validator = v
	return h
}

// WithPublicAuth (issue #477 / ADR-079) arms the per-app
// public-URL auth gate. cache may be nil (no caching; the
// basic-auth path unseals per-request, slower but correct).
// unsealer may be nil (the basic-auth path returns 500 on
// miss; open/bearer modes are unaffected). Both fields are
// nil-safe at the call site — enforcePublicAuth short-
// circuits when either is nil AND mode='basic', and the
// open/bearer branches don't touch either. The setter
// returns *Handler for fluent chaining (same shape as every
// other Handler.With*).
func (h *Handler) WithPublicAuth(cache *PublicAuthCache, unsealer PublicAuthUnsealer) *Handler {
	h.publicAuthCache = cache
	h.publicAuthUnsealer = unsealer
	return h
}

// WithResponseCache (ADR-122 §Decision) wires the in-process
// ResponseCache consulted by applyEdgeRuleCache. The setter
// returns *Handler for fluent chaining (same shape as every
// other Handler.With*).
func (h *Handler) WithResponseCache(cache *ResponseCache) *Handler {
	h.responseCache = cache
	return h
}

// WithMirrorRoundTripper (issue #72 / ADR-124 PR-A3) wires the
// HTTP forwarder the dispatch goroutine uses to reach the mirror
// VM. nil is safe (dispatchMirror defaults to
// NewDefaultMirrorRoundTripper(nil) on a nil field); tests inject
// a stub to assert on the request shape without standing up a
// real upstream. Fluent setter, mirrors WithResponseCache.
func (h *Handler) WithMirrorRoundTripper(rt MirrorRoundTripper) *Handler {
	h.mirrorRoundTripper = rt
	return h
}

// WithMirrorResultStore wires the durable per-invocation comparison ledger.
// Writes are best-effort and happen only from detached mirror goroutines, so a
// slow or unavailable store never delays the customer response.
func (h *Handler) WithMirrorResultStore(store mirrorResultStore) *Handler {
	h.mirrorResultStore = store
	return h
}

// WithMirrorSlotLeaseStore wires fleet-wide mirror concurrency admission.
// Production uses the shared PostgreSQL store; a nil value preserves the
// in-process cap for tests and single-process development.
func (h *Handler) WithMirrorSlotLeaseStore(store mirrorSlotLeaseStore) *Handler {
	h.mirrorSlotLeaseStore = store
	return h
}

// enforceRequireAuthn is the per-deployment token-gate
// (issue #560). Returns true when the request is authorised to
// proceed (either the routed app has RequireAuthn=false OR the
// caller presented a valid bearer token belonging to the app's
// owning account); returns false after writing the deny
// response and the metrics observation. The boolean keeps the
// call-site in ServeHTTP at one line (already-extracted from
// the hot path to stay under the 50-line handler cap, per
// golangci-lint v2.4.0 handler checks).
//
// Deny paths:
//
//	401 unauthorized     no Authorization header, or the
//	                     bearer token doesn't match
//	                     api.ValidAPIKeyFormat (mirrors the
//	                     shape pkg/auth.Middleware uses).
//	401 unauthorized     bearer key is unknown / revoked /
//	                     expired (the audit row distinguishes
//	                     the cause — see instances.authn_*
//	                     below).
//	403 insufficient_scope  bearer resolves to a valid key,
//	                     but the key's account_id != the
//	                     app's account_id. Distinct from
//	                     401 so the SDK can pivot on the
//	                     response code instead of having to
//	                     inspect the body.
//
// Audit emission:
//
//	instances.authn_missing  401 path, no/garbled header
//	instances.authn_invalid  401 path, key unknown /
//	                         revoked / expired
//	instances.authn_scope    403 path, account mismatch
//
// All three audit rows carry app_id + slug + key_id (when
// known) so an operator dashboard can pivot by app and by
// caller. The subject pointer is the account ID (the key's
// owner) for scope, nil for missing/invalid (no principal to
// stamp). Best-effort — a failed emit never blocks the deny
// response (matches the gatewaydAuditor.Emit contract).
func (h *Handler) enforceRequireAuthn(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) bool {
	// The deployment verifier presents a short-lived, random challenge that is
	// bound to this app and candidate deployment. It must reach the guest health
	// endpoint even when the customer enables the ordinary API-key gate.
	if h.authorizedDeploymentSmoke(r, app) || routeProbePassesPlatformAuth(r) {
		return true
	}
	if !app.RequireAuthn {
		return true
	}
	if h.requireAuthnAuthn == nil {
		rec.status = http.StatusServiceUnavailable
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Authentication unavailable", "this app requires authentication, but the gateway verifier is unavailable"))
		h.emitAuthnAudit(r, app, nil, "instances.authn_unavailable", map[string]any{
			"app_id": app.ID,
			"slug":   r.Host,
			"reason": "authenticator_not_configured",
		})
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// (1) Bearer extraction — fail-fast at 401 if no token.
	tok := bearerTokenFromHeader(r.Header.Get("Authorization"))
	if tok == "" || !api.ValidAPIKeyFormat(tok) {
		h.emitAuthnAudit(r, app, nil, "instances.authn_missing", map[string]any{
			"app_id": app.ID,
			"slug":   r.Host,
			"reason": "missing_or_malformed_bearer",
		})
		rec.status = http.StatusUnauthorized
		// RFC 9110 §15.5.2: a 401 carries the challenge (production-us
		// hunt #9, H9-82).
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", missingBearerDetail(tok)).
			WithHeader("WWW-Authenticate", `Bearer realm="apps"`))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// (2) Verify the key via the shared pkg/auth.Authenticator.
	// The hash call uses the same api.HashAPIKey helper the
	// apid middleware uses (defense in depth — keys never
	// reach the store unhashed).
	acct, key, err := h.authenticateBearer(r, tok)
	if errors.Is(err, errKeyLookupThrottled) {
		rec.status = http.StatusTooManyRequests
		writeKeyLookupThrottled(w)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if err != nil {
		// Distinguish expired/revoked (the store's typed
		// sentinels) from "unknown key" so the audit row
		// carries forensic detail. The customer-facing
		// response stays 401 in both cases — leaking the
		// distinction would tell an attacker whether a
		// given key prefix exists.
		reason := authnReasonInvalidBearer
		if errors.Is(err, ErrAPIKeyExpired) {
			reason = authnReasonExpired
		} else if errors.Is(err, ErrAPIKeyRevoked) {
			reason = authnReasonRevoked
		}
		h.emitAuthnAudit(r, app, nil, "instances.authn_invalid", map[string]any{
			"app_id": app.ID,
			"slug":   r.Host,
			"reason": reason,
		})
		rec.status = http.StatusUnauthorized
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", "the presented API key is not valid for this app").
			WithHeader("WWW-Authenticate", `Bearer realm="apps", error="invalid_token"`))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// (3) Cross-account check — a valid key on the wrong
	// account is 403, not 401. The audit subject is the key's
	// owning account so the operator can see "who tried".
	if acct.ID != app.AccountID {
		h.emitAuthnAudit(r, app, &acct.ID, "instances.authn_scope", map[string]any{
			"app_id":            app.ID,
			"slug":              r.Host,
			"caller_account_id": acct.ID,
			"app_account_id":    app.AccountID,
			"key_id":            key.ID,
		})
		rec.status = http.StatusForbidden
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Insufficient scope", "this API key does not belong to the account that owns the app"))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if h.rejectKeyWithoutAppScope(w, r, rec, app, acct.ID, key, "instances.authn_scope") {
		return false
	}
	// Phase 3 (ADR-104, issue #881): stamp the resolved API key
	// id on the request context so applyEdgeRuleThrottle can key
	// a per-consumer bucket when the matched rule opts into
	// key_by="api_key". Pre-Phase-3 code dropped key.ID at the
	// audit boundary; Phase 3 keeps it via withAuthenticated. The
	// context.Value setter is a single map insertion — no
	// measurable cost on the authn hot path.
	authenticated := authenticatedFrom(r.Context())
	authenticated.APIKeyID = key.ID
	*r = *r.WithContext(withAuthenticated(r.Context(), authenticated))
	return true
}

// rejectKeyWithoutAppScope enforces ADR-079 §2: a bearer key unlocks an app
// only when it holds apps:read (or admin) on the owning account.
// production-us hunt #8 found the scope unchecked - a key minted with only
// usage:read for billing tooling opened every private app of the account.
// It writes the 403 and returns true when the key is refused.
func (h *Handler) rejectKeyWithoutAppScope(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App, accountID string, key RequireAuthnKey, auditKind string) bool {
	if keyOutsideApp(key, app) {
		// An app-bound credential or a project-limited key reaches only
		// its app or its projects' apps, as on the API.
		h.emitAuthnAudit(r, app, &accountID, auditKind, map[string]any{
			"app_id":          app.ID,
			"slug":            r.Host,
			"key_id":          key.ID,
			"key_app_id":      key.AppID,
			"project_limited": key.ProjectLimited,
		})
		rec.status = http.StatusForbidden
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Insufficient scope", "this API key is limited to other apps or projects"))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return true
	}
	if keyHasAnyScope(key.Scopes, api.ScopesReadSurface) {
		return false
	}
	h.emitAuthnAudit(r, app, &accountID, auditKind, map[string]any{
		"app_id":         app.ID,
		"slug":           r.Host,
		"key_id":         key.ID,
		"key_scopes":     key.Scopes,
		"required_scope": api.ScopeAppsRead,
	})
	rec.status = http.StatusForbidden
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
		"Insufficient scope", "this API key lacks the apps:read scope needed to call the app"))
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
	return true
}

// keyHasAnyScope mirrors the apid scope policy: a key passes when it holds
// any of the allowed scopes (callers list admin explicitly).
func keyHasAnyScope(have, allowed []string) bool {
	for _, want := range allowed {
		for _, scope := range have {
			if scope == want {
				return true
			}
		}
	}
	return false
}

// emitAuthnAudit is a tiny wrapper around the optional auditor
// so the three deny branches in enforceRequireAuthn read
// symmetrically. Nil-safe: tests + dev boxes wire a nil
// auditor and the row is silently dropped.
func (h *Handler) emitAuthnAudit(r *http.Request, app App, subject *string, kind string, data map[string]any) {
	if h.requireAuthnAudit == nil {
		return
	}
	h.requireAuthnAudit.Emit(r.Context(), kind, subject, data)
}

// errRouteTargetChangePending refuses a route whose target did not resolve
// while an edge-rule change to the source host is pending.
var errRouteTargetChangePending = errors.New("route target unresolved while an edge-rule change is pending")

// matchAndSubstituteRoute (ADR-089 / issue #561 PR 3) consults
// the per-host edge-rule matcher BEFORE Backend.Lookup. On a
// `kind=route` hit, *app is overwritten with the target App
// (already populated with the same-account check) and returns
// true. The caller (`ServeHTTP`) skips Backend.Lookup and
// jumps straight to `haveApp` so downstream RequireAuthn /
// PublicAuth / wake gate / proxy all see the *target* app's
// context (auth remains per-app).
//
// Returns false when:
//
//   - the matcher is nil (pre-PR-3 behaviour preserved; unit
//     tests + the e2e harness wire nil and expect the legacy
//     host→app lookup)
//   - the matcher returned nil (no rule whose host, path,
//     method matched), the host resolves to no app, or the only
//     matching rules belong to another account (routeRuleForHost)
//   - the same-account check failed (rule.AccountID !=
//     targetApp.AccountID): emits `edge_rule.route_blocked`
//     audit + `outcome=blocked` metric, then SILENTLY falls
//     through. The customer-facing response is the same 404
//     as a clean miss so a malicious actor can't probe for
//     cross-account targets via timing or response shape.
//   - the target app was deleted (AppBySlug 404): the cache
//     is advisory; a stale read only widens the hit window.
//     We do NOT emit audit/metric for a transient miss —
//     the next request will hit the loader and the rule
//     is naturally dropped once its app row is gone. While an
//     edge-rule change to the source host is pending, the miss
//     refuses instead (errRouteTargetChangePending).
//
// Nil-safe: h.edgeRules == nil OR h.resolveTargetApp == nil
// returns false and ServeHTTP proceeds with the legacy
// Backend.Lookup. Extracted from ServeHTTP to keep the
// handler cap under 50 lines.
func (h *Handler) matchAndSubstituteRoute(r *http.Request, appHost string, app *App) bool {
	if h.edgeRules == nil || h.resolveTargetApp == nil && h.resolveTargetPolicy == nil {
		return false
	}
	// A named-environment host must resolve its encoded app/environment pair
	// before any application-wide route rule can substitute another target.
	if _, _, ok := EnvironmentIDsFromHost(hostidentity.DeploySuffix(), hostname(r.Host)); ok {
		return false
	}
	rule, hostApp := h.routeRuleForHost(r, appHost)
	if rule == nil {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch(rateLimitScopeRoute, "miss")
		}
		return false
	}
	target, ok := h.resolveEdgeTargetPolicy(r, rule.TargetAppSlug)
	if !ok {
		// Authoritative loaders retain a failure in the request context so the
		// fallback lookup refuses. Legacy fixture loaders preserve a clean miss.
		// While a change to this host's rules is pending, the cached rule may
		// name a target the change renamed or removed (an app rename commits
		// before the retargeted rules apply): refuse rather than serve the
		// routed path from the source app (ADR-20261101141123).
		if h.edgeRules.Converging(hostname(r.Host), hostApp.AccountID, hostApp.ID) {
			*r = *r.WithContext(context.WithValue(r.Context(), hostPolicyLookupFailureKey{}, errRouteTargetChangePending))
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch(rateLimitScopeRoute, "miss")
		}
		return false
	}
	if target.AccountID != rule.AccountID {
		// Defense-in-depth on top of the apid create-time
		// same-account guarantee at
		// cmd/apid/handlers_edge_rules.go:184-201. Emits
		// the blocked audit + metric; the customer sees
		// the same 404 as a clean miss.
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.route_blocked", &target.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"to_slug":         rule.TargetAppSlug,
				"rule_account_id": rule.AccountID,
				"target_app_id":   target.ID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch(rateLimitScopeRoute, "blocked")
			// PR-B: cross-account is a defense-in-depth no-op, not an
			// apply failure. Surface as success so the §12 apply-rate
			// panel counts it as a successful (no-op) apply.
			h.metrics.ObserveEdgeRuleApply(rateLimitScopeRoute, "success")
		}
		return false
	}
	if target.EdgeRuleScope != hostApp.EdgeRuleScope {
		// A company app keeps its creator's account, so the account check
		// alone let a personal app's route rule serve a company app (or the
		// reverse) on the personal host (ADR-091 amendment 2026-10-31).
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.route_blocked", &target.AccountID, map[string]any{
				"rule_id":       rule.ID,
				"from_host":     r.Host,
				"to_slug":       rule.TargetAppSlug,
				"target_app_id": target.ID,
				"reason":        "scope",
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch(rateLimitScopeRoute, "blocked")
			h.metrics.ObserveEdgeRuleApply(rateLimitScopeRoute, "success")
		}
		return false
	}
	if !h.attachPublicRouteSourcePolicy(r, &target) {
		return false
	}
	// Happy path: audit + metric, then substitute.
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.route_matched", nil, map[string]any{
			"rule_id":   rule.ID,
			"from_host": r.Host,
			"to_slug":   rule.TargetAppSlug,
			"app_id":    target.ID,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch(rateLimitScopeRoute, "match")
		// PR-B: route substitution is the apply-path outcome. Every
		// successful match is a successful apply (substitute ran).
		h.metrics.ObserveEdgeRuleApply(rateLimitScopeRoute, "success")
	}
	// The target was resolved by slug, not looked up by host, so this
	// gateway may never have hydrated its routing state. Without production
	// deployment weights the picker found no target for any routed request,
	// so each one woke a fresh target instance and still answered 503 "wake
	// failed" until a direct request to the target warmed it (production-us
	// hunt #7, H5-63).
	if preparer, ok := h.backend.(RouteTargetPreparer); ok {
		preparer.PrepareRouteTarget(r.Context(), target)
	}
	*r = *r.WithContext(withEdgeRouteSource(r.Context(), hostApp))
	*app = target
	return true
}

// RouteTargetPreparer is implemented by a backend that must hydrate an
// app's routing state before its targets can be picked. Backend.Lookup does
// that for a host it resolves; a kind=route substitution resolves its target
// by slug and calls this instead.
type RouteTargetPreparer interface {
	PrepareRouteTarget(ctx context.Context, app App) bool
}

// routeRuleForHost picks the kind=route rule for the inbound host from the
// rules of the account whose app the host resolves to. The target check in
// matchAndSubstituteRoute only proves a rule points at its own account's
// app; match_host is free-form, so a rule can also name a host another
// account's app answers on (or "*"). Such a rule must neither route that
// tenant's traffic nor, by winning the first-match pick, hide the owner's
// own route rule.
//
// A host that resolves to no app has no owner to authorize a substitution.
// Platform hosts (api. and operations. on the apps domain), reserved and
// unclaimed slugs, internal apps and the domains of deleted apps all
// resolve that way, and routing them by whichever account's rule named them
// let any tenant serve its app, with the visitor's cookies for that host,
// on api.<apps domain>. They answer the ordinary 404 instead.
//
// The host's public policy source must also allow a substitution; a policy
// lookup failure is retained in the request context so the fallback lookup
// refuses the request too.
func (h *Handler) routeRuleForHost(r *http.Request, appHost string) (*EdgeRuleResolved, App) {
	hostApp, found, err := h.lookupAppPolicy(r, appHost)
	if err != nil {
		*r = *r.WithContext(context.WithValue(r.Context(), hostPolicyLookupFailureKey{}, err))
		return nil, App{}
	}
	if !found {
		return nil, App{}
	}
	if hostApp.PublicPolicySource != nil && !hostApp.PublicPolicySource.CanSubstitute {
		return nil, App{}
	}
	rememberPublicRouteSourcePolicy(r, hostApp, found)
	ctx := WithEdgeRuleScope(r.Context(), hostApp)
	// The cached host pin predates the owner, so it holds only the host's own
	// rules; the source app's app-wide rules (ADR-1191), its "@app" routes
	// among them, join through its (host, app) pin (#6148).
	ctx, err = h.pinAppEdgeHosts(ctx, hostApp.ID)
	if err != nil {
		*r = *r.WithContext(context.WithValue(r.Context(), hostPolicyLookupFailureKey{}, err))
		return nil, App{}
	}
	rule := h.edgeRules.MatchRoute(ctx, hostname(r.Host), r.URL.Path, r.Method)
	if rule == nil || rule.AccountID != hostApp.AccountID {
		return nil, App{}
	}
	return rule, hostApp
}

// matchAndApplyRewrite (ADR-089 / issue #561 PR 4) consults the
// per-host edge-rule matcher for a `kind=rewrite` rule. On a hit,
// the rule's `From` prefix is replaced with `To` on r.URL.Path in
// place (the upstream app sees the rewritten path). The matcher's
// same-account check (rule.AccountID != app.AccountID) emits the
// `edge_rule.rewrite_blocked` audit + `outcome=blocked` metric
// and silently falls through (same posture as
// matchAndSubstituteRoute's cross-account branch).
//
// Returns true when a rule fired AND the path was actually mutated
// — the caller proceeds normally (no short-circuit). nil-safe:
// h.edgeRules == nil returns false.
//
// Extracted from ServeHTTP to keep the handler cap under 50 lines.
func (h *Handler) matchAndApplyRewrite(r *http.Request, app App) bool {
	if h.edgeRules == nil {
		return false
	}
	rule := h.edgeRules.MatchRewrite(r.Context(), hostname(r.Host), r.URL.Path, r.Method)
	if rule == nil {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("rewrite", "miss")
		}
		return false
	}
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.rewrite_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"from_path":       r.URL.Path,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("rewrite", "blocked")
			// PR-B: cross-account is a defense-in-depth no-op.
			h.metrics.ObserveEdgeRuleApply("rewrite", "success")
		}
		return false
	}
	// Apply the shared pure rewrite function so the trace preview and live
	// gateway cannot diverge on prefix and slash semantics.
	from := rule.From
	if from == "*" {
		from = ""
	}
	rewrittenPath, applied := api.ApplyEdgeRuleRewritePath(r.URL.Path, rule.From, rule.To)
	if !applied {
		// The path-glob filter matched but the From prefix
		// doesn't actually prefix the path (e.g. glob="/api/*"
		// matched "/api/v1" but From="/v1/"). Treat as miss —
		// the customer wrote inconsistent config; we don't fire.
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("rewrite", "miss")
		}
		return false
	}
	r.URL.Path = rewrittenPath
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.rewrite_matched", nil, map[string]any{
			"rule_id":   rule.ID,
			"from_host": r.Host,
			"from":      from,
			"to":        rule.To,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("rewrite", "match")
		// PR-B: the rewrite was applied (path mutated in place).
		h.metrics.ObserveEdgeRuleApply("rewrite", "success")
	}
	return true
}

// matchAndApplyRedirect (ADR-089 / issue #561 PR 4) consults the
// per-host edge-rule matcher for a `kind=redirect` rule. On a hit,
// emits a 3xx via http.Redirect (stdlib) — additional headers from
// the rule's EdgeRuleRedirectAction.Headers map are stamped on the
// response via w.Header().Set BEFORE the redirect. Returns true
// when a rule fired; the caller MUST `return` immediately (the
// request short-circuits — no Lookup, no proxy).
//
// Same-account posture mirrors matchAndSubstituteRoute: cross-account
// falls through silently with `edge_rule.redirect_blocked` audit +
// `outcome=blocked` metric. nil-safe.
//
// Extracted from ServeHTTP to keep the handler cap under 50 lines.
func (h *Handler) matchAndApplyRedirect(w http.ResponseWriter, r *http.Request, app App) bool {
	if h.edgeRules == nil {
		return false
	}
	rule := h.edgeRules.MatchRedirect(r.Context(), hostname(r.Host), r.URL.Path, r.Method)
	if rule == nil {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("redirect", "miss")
		}
		return false
	}
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.redirect_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"to":              rule.To,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("redirect", "blocked")
			// PR-B: cross-account is a defense-in-depth no-op.
			h.metrics.ObserveEdgeRuleApply("redirect", "success")
		}
		return false
	}
	// Stamp additional response headers (the rule's Headers map); a
	// templated redirect renders its target and headers first (ADR-968).
	target, redirectHeaders := expandRedirect(rule, r)
	for k, v := range redirectHeaders {
		w.Header().Set(k, scopeTenantCookie(k, v))
	}
	status := rule.StatusCode
	if status != http.StatusMovedPermanently &&
		status != http.StatusFound &&
		status != http.StatusTemporaryRedirect &&
		status != http.StatusPermanentRedirect {
		status = http.StatusFound // 302 default per pkg/api/dto.go Validate
	}
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.redirect_matched", nil, map[string]any{
			"rule_id":     rule.ID,
			"from_host":   r.Host,
			"to":          rule.To,
			"status_code": status,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("redirect", "match")
		// PR-B: redirect is an apply-path outcome (3xx written,
		// request short-circuits). http.Redirect always writes a
		// 3xx, so this counts as success even though the response
		// isn't 2xx.
		h.metrics.ObserveEdgeRuleApply("redirect", "success")
	}
	//nolint:gosec // rule.To is validated by apid Validate (pkg/api/dto.go:3337-3357) at create time: must be a non-empty URL/path. The customer's free-form redirect target IS the product surface — same posture as Cloudflare's "URL redirect" rules.
	http.Redirect(w, r, target, status)
	return true
}

// applyEdgeRuleHeaders (ADR-089 / issue #561 PR 4) consults the
// per-host edge-rule matcher for a `kind=headers` rule. On a hit,
// applies RequestHeaders to r (mutates r.Header in place BEFORE
// the proxy leg) and ResponseHeaders to w (wraps w with a
// headerRecorder that applies ops on WriteHeader BEFORE the
// downstream status code is committed).
//
// Same-account posture mirrors matchAndSubstituteRoute: cross-account
// falls through silently with `edge_rule.headers_blocked` audit +
// `outcome=blocked` metric. nil-safe.
//
// Returns true when a rule fired (caller proceeds normally).
// Extracted from ServeHTTP to keep the handler cap under 50 lines.
func (h *Handler) applyEdgeRuleHeaders(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder) bool {
	if h.edgeRules == nil {
		return false
	}
	rule := h.edgeRules.MatchHeaders(r.Context(), hostname(r.Host), r.URL.Path, r.Method)
	if rule == nil {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("headers", "miss")
		}
		return false
	}
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.headers_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("headers", "blocked")
			// PR-B: cross-account is a defense-in-depth no-op.
			h.metrics.ObserveEdgeRuleApply("headers", "success")
		}
		return false
	}
	// Templated values render from the request as it arrived here, before
	// any request-side op runs (ADR-968).
	requestOps := expandHeaderOps(rule.RequestHeaders, r)
	responseOps := expandHeaderOps(rule.ResponseHeaders, r)
	// Request-side ops: apply directly to r.Header. A sealed value is added
	// by the instance's vmmd (ADR-20261110210000 slice 3i).
	for _, op := range requestOps {
		if op.SecretID != "" {
			recordEdgeSecretHeader(r, op)
			continue
		}
		applyHeaderOp(r.Header, op)
	}
	// Response-side ops: wrap w with a headerRecorder that
	// applies ops at WriteHeader commit time. Reuses the same
	// statusRecorder pattern that PR-B streaming introduced.
	if len(responseOps) > 0 && rec != nil {
		rec.installHeaderOps(responseOps)
	}
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.headers_matched", nil, map[string]any{
			"rule_id":   rule.ID,
			"from_host": r.Host,
			"req_ops":   len(rule.RequestHeaders),
			"resp_ops":  len(rule.ResponseHeaders),
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("headers", "match")
		// PR-B: headers were applied (request + response ops installed).
		h.metrics.ObserveEdgeRuleApply("headers", "success")
	}
	return true
}

// applyEdgeRuleCORS (ADR-091 / issue #561 PR 5) consults the
// per-host edge-rule matcher for a `kind=cors` rule.
//
// Two branches:
//   - method == OPTIONS + a CORS rule hits → 204 with
//     Access-Control-Allow-* headers stamped, no Backend.Lookup.
//     Returns true to signal "request short-circuited — caller must
//     `return`".
//   - any method + a CORS rule hits → stamps response-side headers
//     (Access-Control-Allow-Origin echoing the request Origin or
//     "*"; conditional AllowCredentials; AllowMethods echo) via the
//     statusRecorder.installHeaderOps hook, then falls through.
//     Returns false so the caller proceeds to enforceRequireAuthn /
//     public-auth / wake gate / proxy.
//
// Returns false on: edgeRules nil, no matching rule, origin not in
// AllowOrigins (browser will block client-side). Same-account
// posture mirrors matchAndSubstituteRoute: cross-account falls
// through silently with `edge_rule.cors_blocked` audit +
// `outcome=blocked` metric.
//
// Extracted from ServeHTTP to keep the handler cap under 50 lines.
func (h *Handler) applyEdgeRuleCORS(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder) bool {
	if h.edgeRules == nil {
		return false
	}
	// A browser preflight is sent as OPTIONS but asks permission for the
	// method in Access-Control-Request-Method. Match method-scoped CORS rules
	// against that intended request; otherwise a GET-only rule can never
	// answer its own GET preflight.
	matchMethod := r.Method
	requestedMethod := ""
	if r.Method == http.MethodOptions && r.Header.Get("Origin") != "" {
		requestedMethod = strings.TrimSpace(r.Header.Get("Access-Control-Request-Method"))
		if requestedMethod != "" {
			matchMethod = requestedMethod
		}
	}
	rule := h.edgeRules.MatchCORS(r.Context(), hostname(r.Host), r.URL.Path, matchMethod)
	if rule == nil {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("cors", "miss")
		}
		// CORS improvements D1/D4: per-app default CORS
		// fallback. Runs after the kind=cors miss and
		// before the JWT/IP gates. The OPTIONS
		// short-circuit is intentionally SKIPPED here —
		// the customer's backend is the authority on
		// the preflight answer; the gateway only
		// stamps response headers. A preflight still
		// reaches the customer code; the response gets
		// Allow-Origin + Allow-Methods + Allow-Headers
		// stamped on the way out.
		// nil → never set (schema default); *false →
		// explicit opt-out (col == false); *true →
		// opt-in. The nil-safe check collapses the
		// "schema default" + "explicit opt-out"
		// cases to a single "don't stamp" path so
		// the hot path is a single non-nil test.
		if app.CORSDefaultEnabled != nil && *app.CORSDefaultEnabled && len(app.CORSDefaultOrigins) > 0 {
			rec.installHeaderOps(corsVaryOps)
			origin := r.Header.Get("Origin")
			allowedOrigin := matchOrigin(app.CORSDefaultOrigins, origin)
			if origin != "" && allowedOrigin != "" && rec != nil {
				rec.installHeaderOps(corsDefaultOps(allowedOrigin))
			}
		}
		return false
	}
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.cors_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("cors", "blocked")
			// PR-B: cross-account is a defense-in-depth no-op.
			h.metrics.ObserveEdgeRuleApply("cors", "success")
		}
		return false
	}
	// From here the response depends on the request's Origin whatever it
	// is, including when the request has none.
	rec.installHeaderOps(corsVaryOps)
	if requestedMethod != "" {
		allowed := false
		for _, method := range rule.AllowMethods {
			if method == requestedMethod {
				allowed = true
				break
			}
		}
		if !allowed {
			if h.metrics != nil {
				h.metrics.ObserveEdgeRuleMatch("cors", "miss")
			}
			return false
		}
	}
	origin := r.Header.Get("Origin")
	allowedOrigin := matchOrigin(rule.AllowOrigins, origin)
	if origin != "" && allowedOrigin == "" {
		// Origin not in the allowlist — browser will block
		// client-side. We still proxy the request (no
		// Access-Control-Allow-Origin means the browser drops it),
		// so this is a miss for the cors metric.
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("cors", "miss")
		}
		return false
	}
	respOps := corsResponseOps(rule, allowedOrigin)
	if len(respOps) > 0 && rec != nil {
		rec.installHeaderOps(respOps)
	}
	if r.Method == http.MethodOptions {
		// Preflight short-circuit: 204 + headers, no proxy. The answer
		// depends on Origin too, and it is written to w directly, so the
		// recorder's Vary op never ran on it (prod hunt r80).
		for _, op := range slices.Concat(respOps, corsVaryOps) {
			applyHeaderOp(w.Header(), op)
		}
		w.WriteHeader(http.StatusNoContent)
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.cors_matched", nil, map[string]any{
				"rule_id":   rule.ID,
				"from_host": r.Host,
				"preflight": true,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveCORSPreflightEdge(app.ID)
			h.metrics.ObserveEdgeRuleMatch("cors", "match")
			// PR-B: preflight 204 short-circuit is a successful apply
			// (the gate fired and wrote its response). CORS preflight
			// intentionally short-circuits the JWT/IP gates that
			// follow — see handler.go:2315-2320 doc-comment + ADR-091
			// Amendment 1 + FaasEdgeRuleJWTFailures.md.
			h.metrics.ObserveEdgeRuleApply("cors", "success")
		}
		return true
	}
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.cors_matched", nil, map[string]any{
			"rule_id":   rule.ID,
			"from_host": r.Host,
			"preflight": false,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("cors", "match")
		// PR-B: non-preflight CORS stamps response-side Allow-Origin
		// via statusRecorder; the request falls through to the JWT /
		// IP gates. Counts as a successful apply.
		h.metrics.ObserveEdgeRuleApply("cors", "success")
	}
	return false
}

// matchOrigin returns the value to stamp in
// Access-Control-Allow-Origin — either "*" (echo back the wildcard),
// a literal origin from the request (if it matches an entry in
// allowList), or the echoed origin when it matches a
// subdomain/port-wildcard entry. Empty string means "no match; do
// not stamp the header".
//
// CORS improvements D2/D6:
//   - Subdomain wildcards: "https://*.example.com" matches
//     "https://app.example.com" but not
//     "https://app.sub.example.com" (only one label of wildcard,
//     no chained "**").
//   - Port wildcards: "https://localhost:*" matches
//     "https://localhost:3000" and "https://localhost:8080".
//   - Case-insensitive on scheme + host (RFC 6454 §3 says origins
//     are case-insensitive on scheme + host, case-sensitive on
//     path). Path matching is unchanged: a request Origin of
//     "https://APP.example.com/Path" still does NOT match an
//     allowList entry of "https://app.example.com" if the path
//     component is also part of the comparison (today it isn't —
//     Origin header has no path).
//
// The function is called once per request on the gateway hot path,
// so it is O(n) over allowList. The corsOriginPattern regex in
// pkg/api/dto.go validates the allowList entries at create-time;
// this function is the runtime mirror.
func matchOrigin(allowList []string, origin string) string {
	return api.MatchEdgeRuleCORSOrigin(allowList, origin)
}

// splitScheme is retained for focused gateway tests. The production matcher
// is shared from pkg/api so the simulator and gateway use identical semantics.
func splitScheme(origin string) (scheme, rest string, ok bool) {
	idx := strings.Index(origin, "://")
	if idx < 0 {
		return "", "", false
	}
	return origin[:idx], origin[idx+3:], true
}

// corsVaryOps marks a response whose CORS headers depend on the request's
// Origin. The gateway stamps Access-Control-Allow-Origin only for an allowed
// origin and omits it when the request has none, so without Vary: Origin a
// browser or shared cache that stored one answer (for example a direct page
// load of a Cache-Control: public resource) replays it to a cross-origin
// fetch from an allowed origin, which the browser then blocks (production-us
// hunt #9, H9-130). The platform response cache is unaffected: it captures
// the response before these ops run and re-applies CORS on every hit.
var corsVaryOps = []EdgeRuleHeaderOp{{Action: "vary", Name: "Vary", Value: "Origin"}}

// corsDefaultOps is the per-app default CORS header op set (CORS
// improvements D1). Mirrors the shape of corsResponseOps above
// but is opinionated: the gateway stamps a fixed
// Allow-Methods (GET, POST, OPTIONS — the methods a CORS client
// is most likely to need) and Allow-Headers: * (the per-app
// default is permissive because the customer has opted in
// to "just allow my origin" — the per-method / per-header
// surface is what kind=cors edge rules are for). No
// Allow-Credentials (the default is for uncredentialed
// cross-origin GETs; a customer wanting credentials adds a
// kind=cors rule, which takes precedence over the default).
// The function takes the resolved allowedOrigin (already
// lower-cased + matched by matchOrigin) so the response
// always echoes the matched entry verbatim.
//
// ADR-102: Streaming-Status + Streaming-Status-Accept-Hint, along with
// revision/release pins, are custom (non-simple) response headers, so a CORS
// client cannot read them unless the server whitelists them via
// Access-Control-Expose-Headers. The default uncredentialed path
// appends both header names so browser clients see the
// discoverability signal without the customer authoring a
// kind=cors rule. A kind=cors rule that sets its own
// Expose-Headers (corsResponseOps) takes precedence per the
// existing precedence rule and overrides this default.
func corsDefaultOps(allowedOrigin string) []EdgeRuleHeaderOp {
	return []EdgeRuleHeaderOp{
		{Action: "set", Name: "Access-Control-Allow-Origin", Value: allowedOrigin},
		{Action: "set", Name: "Access-Control-Allow-Methods", Value: "GET, POST, OPTIONS"},
		{Action: "set", Name: "Access-Control-Allow-Headers", Value: "*"},
		{Action: "set", Name: "Access-Control-Expose-Headers", Value: "Streaming-Status, Streaming-Status-Accept-Hint, " + api.RevisionHeader + ", " + api.ReleaseHeader},
	}
}

// corsResponseOps turns a CORS rule + resolved allowedOrigin into the
// header ops to stamp on the response. Allow-Credentials and
// Allow-Methods are conditional; Expose-Headers is a literal copy.
func corsResponseOps(rule *EdgeRuleCORSResolved, allowedOrigin string) []EdgeRuleHeaderOp {
	if allowedOrigin == "" {
		return nil
	}
	var ops []EdgeRuleHeaderOp
	ops = append(ops, EdgeRuleHeaderOp{Action: "set", Name: "Access-Control-Allow-Origin", Value: allowedOrigin})
	if rule.AllowCredentials {
		ops = append(ops, EdgeRuleHeaderOp{Action: "set", Name: "Access-Control-Allow-Credentials", Value: "true"})
	}
	if len(rule.AllowMethods) > 0 {
		ops = append(ops, EdgeRuleHeaderOp{Action: "set", Name: "Access-Control-Allow-Methods", Value: strings.Join(rule.AllowMethods, ", ")})
	}
	if len(rule.AllowHeaders) > 0 {
		ops = append(ops, EdgeRuleHeaderOp{Action: "set", Name: "Access-Control-Allow-Headers", Value: strings.Join(rule.AllowHeaders, ", ")})
	}
	if len(rule.ExposeHeaders) > 0 {
		ops = append(ops, EdgeRuleHeaderOp{Action: "set", Name: "Access-Control-Expose-Headers", Value: strings.Join(rule.ExposeHeaders, ", ")})
	}
	if rule.MaxAgeSeconds > 0 {
		ops = append(ops, EdgeRuleHeaderOp{Action: "set", Name: "Access-Control-Max-Age", Value: fmt.Sprintf("%d", rule.MaxAgeSeconds)})
	}
	return ops
}

// applyEdgeRuleJWT (ADR-091 / issue #561 PR 5) consults the
// per-host edge-rule matcher for a `kind=jwt` rule. On a hit:
//   - No Authorization header → 401 (edge_rule.jwt_missing audit
//   - outcome=missing metric).
//   - Present header but token fails verify → 401
//     (edge_rule.jwt_failed audit + outcome=failed metric; the
//     JWTVerifier distinguishes bad-sig / wrong-iss / wrong-aud /
//     missing-claim / expired).
//   - Token verifies → fall through (the rule's effects are
//     "this request reached a JWT-protected app" — the app may
//     also have require_authn=true which is enforced downstream).
//
// Returns true if the helper wrote a 401 (caller must `return`).
// A missing matcher means the feature is disabled. Once a JWT rule matches,
// a missing verifier is a 503 rather than an authentication bypass.
func (h *Handler) applyEdgeRuleJWT(w http.ResponseWriter, r *http.Request, app App) bool {
	if h.applyEdgeRuleJWTGates(w, r, app) {
		return true
	}
	// ADR-20261125194510: an MCP account tool call admitted by every
	// matching rule is answered here, never by the app.
	return h.answerMCPAccountTool(w, r, app)
}

func (h *Handler) applyEdgeRuleJWTGates(w http.ResponseWriter, r *http.Request, app App) bool {
	if h.edgeRules == nil {
		return false
	}
	if h.applyMCPAliasPolicy(w, r, app) {
		return true
	}
	rules := matchEdgeGates(r, func(ctx context.Context, path string) *EdgeRuleJWTResolved {
		return h.edgeRules.MatchJWT(ctx, hostname(r.Host), path, r.Method)
	})
	if len(rules) == 0 {
		// Clean miss: no rule for this host. The match counter
		// surfaces this on the §12 dashboard chip; an audit row
		// here would be 100% noise (every request that doesn't
		// hit a JWT rule for this host). Match the pre-PR-A
		// behaviour: metric increment only, no audit emit. (The
		// original code at lines 1287-1292 of PR-A's parent
		// commit did the same.)
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("jwt", "miss")
		}
		return false
	}
	for _, rule := range rules {
		if h.applyEdgeRuleJWTRule(w, r, app, rule) {
			return true
		}
	}
	return false
}

// applyEdgeRuleJWTRule enforces one matched jwt rule; it reports true when
// it answered the request. A request matching two jwt rules (client and
// rewritten path) presents one bearer token that must satisfy both.
func (h *Handler) applyEdgeRuleJWTRule(w http.ResponseWriter, r *http.Request, app App, rule *EdgeRuleJWTResolved) bool {
	if rule.Unavailable {
		h.rejectUnavailableEdgeRule(w, r, "jwt", rule.ID, "jwt_policy_unavailable")
		return true
	}
	if rule.AccountID != app.AccountID {
		h.jwtEmit(r.Context(), "jwt", "blocked", rule.ID, r.Host, &rule.AccountID, map[string]any{
			"rule_account_id": rule.AccountID,
			"app_account_id":  app.AccountID,
		})
		return false
	}
	keepFromSharedCaches(w)
	if rule.MCP != nil {
		if call := marketCallFrom(r.Context()); marketAdmits(r, app) && call.mcp != nil {
			// The market host verified the buyer and the tool.
			r.Header.Set(api.MCPGatewayAuthorizedHeader, rule.ID)
			return false
		}
		return h.applyMCPResourcePolicy(w, r, app, rule)
	}
	if h.jwtVerifier == nil {
		h.rejectUnavailableEdgeRule(w, r, "jwt", rule.ID, "jwt_verifier_not_configured")
		return true
	}
	raw := bearerTokenFromHeader(r.Header.Get("Authorization"))
	if raw == "" {
		w.Header().Set("Www-Authenticate", `Bearer realm="apps"`)
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized,
			api.CodeUnauthorized, "Missing bearer token",
			"Authorization: Bearer <token> required for this edge rule"))
		h.jwtEmit(r.Context(), "jwt", "missing", rule.ID, r.Host, nil, nil)
		return true
	}
	// A matching jwt_claim throttle chooses a verified custom claim even when
	// the JWT access rule does not require that claim's value. Copy the cached
	// JWT rule before adding the extraction hint; matcher-owned values are
	// immutable and shared across requests.
	extractClaims := h.throttleJWTClaimNames(r, app)
	if rule.PlatformTenantExternalRefClaim != "" {
		extractClaims = append(extractClaims, rule.PlatformTenantExternalRefClaim)
	}
	verifyRule := rule
	if len(extractClaims) > 0 {
		cloned := *rule
		cloned.ExtractClaims = extractClaims
		verifyRule = &cloned
	}
	claims, err := h.verifyJWTWithDeadline(r.Context(), raw, verifyRule)
	if errors.Is(err, ErrJWTKeysUnavailable) {
		// The IdP's keys could not be fetched: the token was never judged,
		// so this is a dependency outage (503), not a client error (401).
		h.rejectUnavailableEdgeRule(w, r, "jwt", rule.ID, "jwks_unavailable")
		return true
	}
	if err != nil {
		w.Header().Set("Www-Authenticate", `Bearer realm="apps"`)
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized,
			api.CodeUnauthorized, "JWT verification failed", "the bearer token did not satisfy this edge rule"))
		h.jwtEmit(r.Context(), "jwt", "failed", rule.ID, r.Host, nil, map[string]any{"err": err.Error()})
		return true
	}
	h.jwtEmit(r.Context(), "jwt", "match", rule.ID, r.Host, nil, map[string]any{"sub": claims.Subject})
	// Phase 3 (ADR-104, issue #881): stamp the resolved JWT
	// subject + custom claims on the request context so
	// applyEdgeRuleThrottle can key a per-consumer bucket when the
	// matched rule opts into key_by="jwt_subject" or
	// key_by="jwt_claim". Claims.Custom is the string→string
	// subset selected by rule requirements or request-local policy —
	// no extra parse cost on the hot path.
	authenticated := authenticatedFrom(r.Context())
	authenticated.JWTSubject = claims.Subject
	authenticated.JWTClaims = mergeJWTClaims(authenticated.JWTClaims, claims.Custom)
	if h.applyPlatformTenantJWTClaim(w, r, app, rule, claims, &authenticated) {
		return true
	}
	ctx := withAuthenticated(r.Context(), authenticated)
	*r = *r.WithContext(WithEdgeJWTIdentity(ctx, EdgeJWTIdentity{Issuer: rule.Issuer, Subject: claims.Subject}))
	return false
}

// jwtEmit (ADR-091 hardening PR-A) consolidates the audit + metric
// emission for an applyEdgeRuleJWT outcome into one helper so the
// gate handler stays under the 50-line lint budget. fromHost is
// the customer-visible Host header (the audit's load-bearing field
// for operator triage). accountID may be nil (the unmatched /
// missing-token / failed paths don't tie the row to a customer
// account — only the blocked path does, to flag cross-account
// rule attempts). extras is merged into the audit row data map;
// nil is fine (audit.Emit tolerates nil maps). Both h.edgeRuleAudit
// and h.metrics are nil-receiver-safe; the helper guards with simple
// nil checks so the call sites stay one-liners.
func (h *Handler) jwtEmit(ctx context.Context, kind, outcome, ruleID, fromHost string, accountID *string, extras map[string]any) {
	if h.edgeRuleAudit != nil {
		data := map[string]any{
			"rule_id":   ruleID,
			"from_host": fromHost,
		}
		for k, v := range extras {
			data[k] = v
		}
		h.edgeRuleAudit.Emit(ctx, "edge_rule."+kind+"_"+outcome, accountID, data)
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch(kind, outcome)
		// ADR-091 hardening PR-B: also fire the apply-path counter
		// here so the §12 "edge rule apply rate" panel surfaces the
		// JWT gate's outcome. Mapping per the plan: match → success,
		// failed/missing → error (401 written), blocked → success
		// (cross-account fall-through, not an apply failure).
		switch outcome {
		case "match":
			h.metrics.ObserveEdgeRuleApply(kind, "success")
		case "failed", "missing":
			h.metrics.ObserveEdgeRuleApply(kind, "error")
		case "blocked":
			h.metrics.ObserveEdgeRuleApply(kind, "success")
		}
	}
}

// EdgePolicyAvailability is implemented by edge-rule matchers whose reads can
// fail (ADR-091 amendment 2026-10-26). EdgePolicyAvailable reports false only
// when the host's rules can be neither read nor served from a last-known set.
type EdgePolicyAvailability interface {
	EdgePolicyAvailable(ctx context.Context, host string) bool
}

// applyEdgePolicyAvailability refuses the request with 503 when the matcher
// cannot say which rules apply to the host. Returns true if it wrote the
// response.
func (h *Handler) applyEdgePolicyAvailability(w http.ResponseWriter, r *http.Request) bool {
	avail, ok := h.edgeRules.(EdgePolicyAvailability)
	if !ok || avail.EdgePolicyAvailable(r.Context(), hostname(r.Host)) {
		return false
	}
	h.rejectUnavailableEdgeRule(w, r, "policy", "unavailable", "edge_policy_unavailable")
	return true
}

func (h *Handler) rejectUnavailableEdgeRule(w http.ResponseWriter, r *http.Request, kind, ruleID, reason string) {
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
		"Edge security unavailable", "a configured edge security dependency is temporarily unavailable"))
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule."+kind+"_unavailable", nil, map[string]any{
			"rule_id":   ruleID,
			"from_host": r.Host,
			"reason":    reason,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch(kind, "failed")
		h.metrics.ObserveEdgeRuleApply(kind, "error")
	}
}

// verifyJWTWithDeadline wraps h.jwtVerifier.Verify with the
// platform's edge-rule JWT verify deadline (api.EdgeRuleJWTVerifyTimeoutDefault,
// 5 s by default). The wall-clock cap defends against a slow IdP /
// unreachable JWKS endpoint holding the request goroutine inside
// applyEdgeRuleJWT indefinitely; r.Context() carries the upstream
// deadline (server ReadTimeout / client cancellation) so the
// tighter of the two wins.
//
// ADR-093 / PR-C: when the inbound request carries an end-to-end
// budget (installed at the gatewayd-public edge), the JWT verify
// hop becomes a child of that budget via reqbudget.WithCeiling.
// childDeadline = min(parentRemaining, EdgeRuleJWTVerifyTimeoutDefault)
// — the 5 s ceiling is unchanged; the budget can only tighten the
// cap. When no Budget is attached to ctx (admin / apid path that
// doesn't run through the edge middleware), the legacy
// context.WithTimeout ceiling is preserved so the JWT verify hop's
// hard 5 s safety cap cannot regress on the non-edge path.
//
// Returns the verifier's typed error verbatim — applyEdgeRuleJWT
// maps it into a 401 + edge_rule.jwt_failed audit + match counter
// increment. A deadline-exceeded error from context.WithTimeout
// surfaces as a 401 with the verifier's error string (the audit's
// `err` field gains a "context deadline exceeded" suffix; consumers
// that grep for the JWKS-typed errors in pkg/edgejwks/verifier.go
// continue to match them unchanged).
func (h *Handler) verifyJWTWithDeadline(ctx context.Context, raw string, rule *EdgeRuleJWTResolved) (*JWTClaims, error) {
	if h.jwtVerifier == nil {
		return nil, errors.New("jwt verifier not configured")
	}
	// PR-C: budget-aware ceiling when a budget is attached; legacy
	// 5 s WithTimeout when not (see doc comment).
	if b, ok := reqbudget.FromContext(ctx); ok {
		jwtCtx, cancel, _ := b.WithCeiling(ctx, api.EdgeRuleJWTVerifyTimeoutDefault)
		defer cancel()
		return h.jwtVerifier.Verify(jwtCtx, raw, rule)
	}
	ctx, cancel := context.WithTimeout(ctx, api.EdgeRuleJWTVerifyTimeoutDefault)
	defer cancel()
	return h.jwtVerifier.Verify(ctx, raw, rule)
}

// applyEdgeRuleIP (ADR-091 / issue #561 PR 5) consults the
// per-host edge-rule matcher for a `kind=ip` rule. The client IP
// comes from the single trusted X-Forwarded-For hop that
// gatewayd-public writes before handing off to gatewayd-internal
// (see clientIPFromTrustedXFF — defense-in-depth guard rejects any
// request with 0 or >1 XFF entries as `caller_ip_forged`).
//
// On a hit:
//   - Deny matches → 403 (edge_rule.ip_blocked).
//   - Allow is empty (no allowlist) → fall through (only Deny
//     applies; if Deny also didn't match, the request passes).
//   - Allow is non-empty AND matches → fall through.
//   - Allow is non-empty AND no match → 403 (implicit deny).
//
// nil-safe: h.edgeRules nil short-circuits to fall-through. Same-
// account posture mirrors matchAndSubstituteRoute.
// edgeRuleIPDeniedProblem answers a deny. A recipe rule (allow only listed
// IPs, block countries or bots) matches its condition and denies every
// address, so "client IP matches a deny CIDR" told a refused client, and the
// app owner reading the 403, the wrong reason: the allowlisted path refused
// an IP for being absent from the list (Hunt 14 H14-68). The code stays
// ip_denied for clients that match it.
func edgeRuleIPDeniedProblem(rule *EdgeRuleIPResolved) *api.Problem {
	if rule.Match != nil {
		return api.NewProblem(http.StatusForbidden, api.CodeIPDenied, "Refused by edge rule",
			fmt.Sprintf("the request matches edge rule %s, which refuses it", rule.ID))
	}
	return api.NewProblem(http.StatusForbidden, api.CodeIPDenied, "IP denied",
		"client IP matches a deny CIDR on this edge rule")
}

func (h *Handler) applyEdgeRuleIP(w http.ResponseWriter, r *http.Request, app App) bool {
	if h.edgeRules == nil {
		return false
	}
	rules := matchEdgeGates(r, func(ctx context.Context, path string) *EdgeRuleIPResolved {
		return h.edgeRules.MatchIP(ctx, hostname(r.Host), path, r.Method)
	})
	if len(rules) == 0 {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("ip", "miss")
		}
		return false
	}
	for _, rule := range rules {
		if h.applyEdgeRuleIPRule(w, r, app, rule) {
			return true
		}
	}
	return false
}

// applyEdgeRuleIPRule enforces one matched ip rule; it reports true when it
// answered the request.
func (h *Handler) applyEdgeRuleIPRule(w http.ResponseWriter, r *http.Request, app App, rule *EdgeRuleIPResolved) bool {
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.ip_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("ip", "blocked")
			// PR-B: cross-account is a defense-in-depth no-op.
			h.metrics.ObserveEdgeRuleApply("ip", "success")
		}
		return false
	}
	keepFromSharedCaches(w)
	clientIP, ok := clientIPFromTrustedXFF(r)
	if !ok {
		// Defense-in-depth: gatewayd-public is required to set
		// exactly one XFF entry. If we see 0 or >1, something
		// upstream tried to forge a client IP — fail closed (403)
		// rather than evaluating the rule against an untrusted
		// source.
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden,
			api.CodeForbidden, "Caller IP not in trusted set",
			"X-Forwarded-For did not contain exactly one entry; refusing to evaluate IP allow/deny rules"))
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.caller_ip_forged", nil, map[string]any{
				"rule_id":   rule.ID,
				"from_host": r.Host,
				"xff_count": len(r.Header.Values("X-Forwarded-For")),
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("ip", "blocked")
			// PR-B: caller_ip_forged writes a 403; surface as apply
			// error so the §12 panel flags the forged-XFF attack.
			h.metrics.ObserveEdgeRuleApply("ip", "error")
		}
		return true
	}
	for _, denyNet := range rule.Deny {
		if denyNet.Contains(clientIP) {
			// ip_denied, not the API-key code insufficient_scope (Hunt 12
			// H12-39).
			api.WriteProblem(w, edgeRuleIPDeniedProblem(rule))
			h.penalizeEdgeRuleRejection(r, app, rule.ID)
			if h.edgeRuleAudit != nil {
				h.edgeRuleAudit.Emit(r.Context(), "edge_rule.ip_blocked", nil, map[string]any{
					"rule_id":   rule.ID,
					"from_host": r.Host,
					"cidr":      denyNet.String(),
					// ADR-091 D20 widening / PR-B: the offending client
					// IP so operators can grep the audit-events table
					// by IP without re-parsing XFF. clientIP is in
					// scope here — clientIPFromTrustedXFF has already
					// gated it through the defense-in-depth guard
					// (line 1491). PII: see the runbook's "audit-event
					// access control" section — masking is a separate
					// ADR and is out of scope for this PR.
					"client_ip": clientIP.String(),
				})
			}
			if h.metrics != nil {
				h.metrics.ObserveEdgeRuleMatch("ip", "blocked")
				// PR-B: deny CIDR match wrote a 403.
				h.metrics.ObserveEdgeRuleApply("ip", "error")
			}
			return true
		}
	}
	if len(rule.Allow) > 0 {
		allowed := false
		for _, allowNet := range rule.Allow {
			if allowNet.Contains(clientIP) {
				allowed = true
				break
			}
		}
		if !allowed {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden,
				api.CodeIPDenied, "IP not allowed",
				"client IP does not match any allow CIDR on this edge rule"))
			h.penalizeEdgeRuleRejection(r, app, rule.ID)
			if h.edgeRuleAudit != nil {
				h.edgeRuleAudit.Emit(r.Context(), "edge_rule.ip_blocked", nil, map[string]any{
					"rule_id":   rule.ID,
					"from_host": r.Host,
					"implicit":  true,
					// ADR-091 D20 widening / PR-B: see the deny-CIDR
					// site above for the rationale — operators can now
					// see WHICH IP was implicitly denied, which is the
					// most common kind of false positive.
					"client_ip": clientIP.String(),
				})
			}
			if h.metrics != nil {
				h.metrics.ObserveEdgeRuleMatch("ip", "blocked")
				// PR-B: implicit deny wrote a 403.
				h.metrics.ObserveEdgeRuleApply("ip", "error")
			}
			return true
		}
	}
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.ip_matched", nil, map[string]any{
			"rule_id":   rule.ID,
			"from_host": r.Host,
			// ADR-091 D20 widening / PR-B: the matched IP for the
			// audit "this rule let through a request from IP X"
			// row. Same PII rationale as the deny sites above.
			"client_ip": clientIP.String(),
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("ip", "match")
		// PR-B: IP allow match — request falls through (no 403).
		h.metrics.ObserveEdgeRuleApply("ip", "success")
	}
	return false
}

// applyIngressIPAllowlist (ADR-118) is the per-app ingress IP
// allowlist gate. Runs in the per-app request chain BEFORE
// applyEdgeRuleIP (so an IP-blocked request short-circuits all
// edge-rule work and never wakes a Firecracker — same invariant
// as the geo gate at L4269 / ADR-091 D21).
//
// Trust chain is identical to applyEdgeRuleIP:
// clientIPFromTrustedXFF (defense-in-depth guard rejects any
// request with 0 or >1 XFF entries as `caller_ip_forged`).
//
// Empty allowlist + ip_allowlist mode is a HARD misconfig
// posture: a 500 (operator_error, "app is misconfigured") rather
// than a 403 (no rule matched). This is deliberate — a silent
// pass-through would mean every request wakes a Firecracker on
// an app that's supposed to be filtered, and an app that has
// been "armed" but not yet populated is the operator-side
// onboarding hole this loud posture is designed to surface. The
// apid handler never arms ip_allowlist mode without a list (the
// closed-enum validator at dto.go L792 rejects len==0 + ip_allowlist
// at the wire), so reaching the empty-list + ip_allowlist code
// path implies a SQL row hand-edit or a future regression that
// surfaced as a missing precondition — both operator errors.
//
// Audit vocabulary:
//   - edge_rule.ingress_ip_blocked — CIDR mismatch (implicit deny)
//   - edge_rule.ingress_ip_forged  — XFF chain wrong
//
// The kind="ingress_ip" metric label is pre-instantiated at
// pkg/gateway/metrics.go so an idle box renders zero-valued
// rows for the §12 dashboard chip.
func (h *Handler) applyIngressIPAllowlist(w http.ResponseWriter, r *http.Request, app App) bool {
	if app.PublicAuth.Mode != publicAuthModeIPAllowlist {
		return false
	}
	keepFromSharedCaches(w)
	if len(app.PublicAuth.IPAllowlist) == 0 {
		// Operator misconfig: ip_allowlist mode without CIDRs.
		// 500 makes the noise operator-loud — the cold-boot
		// rate for this app stays low (no Firecracker wakes),
		// but every request 500s and shows up on the error
		// dashboard.
		h.log.Error("app in ip_allowlist mode with empty CIDR list — refusing",
			slog.String("app_id", app.ID),
			slog.String("slug", app.Slug))
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError,
			api.CodeInternal,
			"app is misconfigured",
			"ip_allowlist mode requires at least one CIDR; update the app's public_auth ip_allowlist list"))
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("ingress_ip", "blocked")
			// CRIT-3 (review): misconfig wrote a 500 —
			// surface as apply error so the §12
			// "edge rule apply rate" chip doesn't stay
			// at 0 under misconfig attacks. Mirror
			// applyEdgeRuleIP's PR-B call pattern at
			// L2055.
			h.metrics.ObserveEdgeRuleApply("ingress_ip", "error")
		}
		return true
	}
	clientIP, ok := clientIPFromTrustedXFF(r)
	if !ok {
		// Defense-in-depth: same posture as applyEdgeRuleIP.
		// gatewayd-public is required to set exactly one XFF
		// entry before the unix-socket handoff.
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden,
			api.CodeForbidden, "Caller IP not in trusted set",
			"X-Forwarded-For did not contain exactly one entry; refusing to evaluate ingress IP allowlist"))
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.ingress_ip_forged", nil, map[string]any{
				"app_id":    app.ID,
				"from_host": r.Host,
				"xff_count": len(r.Header.Values("X-Forwarded-For")),
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("ingress_ip", "blocked")
			// CRIT-3 (review): forged XFF wrote a 403.
			h.metrics.ObserveEdgeRuleApply("ingress_ip", "error")
		}
		return true
	}
	// netip.Prefix.Contains accepts a netip.Addr, not a net.IP —
	// convert the trusted client IP via the same parsing path
	// used elsewhere in the package. The conversion is best-
	// effort; an unparseable client IP is treated as a forge
	// (defense-in-depth) rather than a pass-through.
	//
	// net.ParseIP returns an IPv4 in 16-byte v4-mapped form
	// (::ffff:a.b.c.d) by default. netip.AddrFromSlice treats
	// 16-byte slices as IPv6 — without Unmap() a v4 client IP
	// would never match a v4 prefix in the allowlist. This is
	// the same convention the egress allowlist handler uses
	// (cmd/apid/handlers_ext.go:100-195) for the wire→store
	// parse, mirrored at the request layer.
	clientAddr, ok := netip.AddrFromSlice(clientIP)
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden,
			api.CodeForbidden, "Caller IP not in trusted set",
			"X-Forwarded-For contained an unparseable client IP"))
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.ingress_ip_forged", nil, map[string]any{
				"app_id":    app.ID,
				"from_host": r.Host,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("ingress_ip", "blocked")
			// CRIT-3 (review): unparseable client IP
			// wrote a 403 (forge path).
			h.metrics.ObserveEdgeRuleApply("ingress_ip", "error")
		}
		return true
	}
	clientAddr = clientAddr.Unmap()
	for _, prefix := range app.PublicAuth.IPAllowlist {
		if prefix.Contains(clientAddr) {
			// Pass-through. The matched metric emits the
			// match outcome so the §12 dashboard renders
			// non-zero "ingress_ip applied" rather than
			// only "blocked" — operators want to see the
			// allow side too.
			if h.metrics != nil {
				h.metrics.ObserveEdgeRuleMatch("ingress_ip", "match")
				// CRIT-3 (review): match is the
				// apply-success outcome for §12.
				h.metrics.ObserveEdgeRuleApply("ingress_ip", "success")
			}
			return false
		}
	}
	// Implicit deny — every CIDR failed to match.
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden,
		api.CodeForbidden, "client IP not in allowlist",
		"client IP does not match any allow CIDR on this app's ingress IP allowlist"))
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.ingress_ip_blocked", nil, map[string]any{
			"app_id":    app.ID,
			"from_host": r.Host,
			"client_ip": clientAddr.String(),
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("ingress_ip", "blocked")
		// CRIT-3 (review): implicit deny wrote a 403.
		h.metrics.ObserveEdgeRuleApply("ingress_ip", "error")
	}
	return true
}

// applyAppsMaintenanceMode (ADR-091 amendment / §4.1.2.0) is the
// coarse-grained per-app maintenance gate. When the matched app's
// apps.maintenance_mode column is true, every inbound request is
// short-circuited with 503 + Retry-After (default 60 s, env-overridable
// via FAAS_EDGE_RULE_MAINTENANCE_RETRY_AFTER_SECONDS, hard cap 24 h
// per pkg/api/limits.go) BEFORE auth, BEFORE wake, BEFORE any
// kind=maintenance rule (coarse gate beats fine-grained per D4
// ordering). Audit row carries the app slug for operator triage;
// ObserveAppMaintenance(plan) is the per-plan counter so the §12
// dashboard can break down "in maintenance" by plan tier.
//
// Returns true (caller MUST return) on apps.maintenance_mode=true.
// Returns false on apps.maintenance_mode=false (pass-through) or
// when the gate is nil (dev mode / pre-wiring path).
//
// Why coarse beats fine-grained: the customer's mental model is "I
// flipped maintenance_mode=true on the whole app". A 503 from the
// fine-grained rule with a different Problem.code would leak the
// existence of a per-route rule and confuse the operator. The two
// primitives compose because the coarse gate covers everything the
// fine-grained rules could ever cover; the fine-grained rules only
// matter when the app is NOT in coarse maintenance.
func (h *Handler) applyAppsMaintenanceMode(w http.ResponseWriter, r *http.Request, app App) bool {
	if !app.MaintenanceMode {
		return false
	}
	api.WriteProblem(w, api.ErrAppMaintenanceMode(api.EdgeRuleMaintenanceRetryAfterSeconds, app.Slug))
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "app.maintenance_mode_match", nil, map[string]any{
			"app_id":      app.ID,
			"app_slug":    app.Slug,
			"from_host":   r.Host,
			"method":      r.Method,
			"path":        r.URL.Path,
			"retry_after": api.EdgeRuleMaintenanceRetryAfterSeconds,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveAppMaintenance(string(app.Plan))
	}
	return true
}

// applyEdgeRuleMaintenance (ADR-091 amendment / §4.1.2.13) consults
// the per-host edge-rule matcher for a `kind=maintenance` rule. On a
// hit, the inbound request is short-circuited with 503 + Retry-After
// at the per-rule cap (default EdgeRuleMaintenanceRetryAfterSeconds,
// 60 s; hard cap MaxEdgeRuleMaintenanceRetryAfterSeconds, 24 h)
// BEFORE auth, BEFORE wake, BEFORE the proxy leg. The fine-grained
// sibling of applyAppsMaintenanceMode — distinct Problem.code so a
// customer can tell which gate fired.
//
// Returns true (caller MUST return) on:
//
//   - 503 maintenance (edge_rule_maintenance + Retry-After +
//     optional Problem.detail when the rule carried a Message).
//
// Returns false on a rule miss (audit "miss"), same-account
// mismatch (defense-in-depth — audit "blocked"), or when h.edgeRules
// is nil (dev mode). Cross-account rules silently fall through
// (mirrors applyEdgeRuleIP's defense-in-depth posture at line 1547).
//
// Streaming posture: short-circuits unconditionally — no
// ApplyWhileStreaming knob (mirroring the maintenance 503 always
// fires, even on a streaming response, because the customer-facing
// intent is "this endpoint is in maintenance, do not pay the wake
// cost"). The "Maintenance" detail in Problem.detail is the
// customer's `Message` field (≤ 512 B; surfaced via api.WriteProblem
// as Problem.detail so monitoring / curl users see why the endpoint
// is dark without scraping the rule row).
func (h *Handler) applyEdgeRuleMaintenance(w http.ResponseWriter, r *http.Request, app App) bool {
	if h.edgeRules == nil {
		return false
	}
	rule := h.edgeRules.MatchMaintenance(r.Context(), hostname(r.Host), r.URL.Path, r.Method)
	if rule == nil {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("maintenance", "miss")
		}
		return false
	}
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.maintenance_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("maintenance", "blocked")
			// Cross-account blocked is a defense-in-depth no-op —
			// emit apply success so the §12 dashboard chip doesn't
			// falsely flag the cross-account rule as a wire error.
			// Mirrors applyEdgeRuleLimit (handler.go:1958) and
			// applyEdgeRuleIP (handler.go:1559).
			h.metrics.ObserveEdgeRuleApply("maintenance", "success")
		}
		return false
	}
	api.WriteProblem(w, api.ErrEdgeRuleMaintenance(rule.RetryAfterSeconds, rule.Message))
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.maintenance_matched", nil, map[string]any{
			"rule_id":     rule.ID,
			"from_host":   r.Host,
			"method":      r.Method,
			"path":        r.URL.Path,
			"retry_after": rule.RetryAfterSeconds,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("maintenance", "match")
		// 503 is a non-2xx wire write — emit apply success because
		// the applier did its job (audit + metric + Problem wire);
		// the §12 "wire errors" chip only surfaces internal
		// unexpected failures, not customer-facing 503s. Mirrors
		// the kind=limit 413 outcome at handler.go:2000 which uses
		// "error" for the 413 path; the difference is that 413 is
		// "client error / contract violation" while 503 is "service
		// answer / contract met". Apply success is correct for
		// maintenance.
		h.metrics.ObserveEdgeRuleApply("maintenance", "success")
	}
	return true
}

// validateBodyCap is the in-memory body cap for a kind=validate rule: the
// rule's own cap, else the platform cap, and never above the plan's.
func validateBodyCap(ruleCap int, planCap int64) int {
	limit := int64(api.MaxRequestBodyBytes)
	if ruleCap > 0 && int64(ruleCap) < limit {
		limit = int64(ruleCap)
	}
	return int(min(limit, planCap))
}

// applyEdgeRuleValidate (PR-B) consults the per-host edge-rule
// matcher for a `kind=validate` rule. On a hit, the inbound
// request body is buffered (up to the per-rule cap or
// api.MaxRequestBodyBytes, whichever is smaller), the compiled
// JSON-Schema is consulted via h.validator, and r.Body is restored
// to a fresh reader over the buffered bytes so the proxy leg
// downstream still sees the body.
//
// Returns true (caller MUST return) on:
//
//   - 422 schema mismatch (request_validation_failed + FieldError).
//   - 415 unsupported Content-Type (when rule.ContentTypes is set
//     and the request's Content-Type doesn't match).
//   - 413 body cap exceeded (request_too_large — applies the
//     per-rule cap; if 0, falls back to api.MaxRequestBodyBytes).
//   - 502/500 alarm-worthy compile/runtime errors.
//
// Returns false on a clean match (audit + metric "match"), a
// rule miss ("miss"), a same-account mismatch ("blocked"), a
// streaming skip (rule.ApplyWhileStreaming=false + upgrade request),
// or when h.edgeRules is nil (dev mode). A matched rule with no validator is
// rejected with 503.
//
// Body restore: the buffered body is re-installed as r.Body so
// the downstream proxy leg reads the same bytes. This is the
// first production hot-path body-restore in pkg/gateway (no
// existing handler does this); the test-file idiom at
// pkg/gateway/dns01_provider_hetzner_test.go:48-49 informed the choice of
// io.NopCloser(bytes.NewReader(buf)).
func (h *Handler) applyEdgeRuleValidate(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder) bool {
	if h.edgeRules == nil {
		return false
	}
	rule := h.edgeRules.MatchValidate(r.Context(), hostname(r.Host), r.URL.Path, r.Method)
	if rule == nil {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("validate", "miss")
		}
		return false
	}
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.validate_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("validate", "blocked")
			// PR-C: cross-account blocked is a defense-in-depth
			// no-op — emit apply success so the §12 dashboard
			// chip doesn't falsely flag the cross-account rule
			// as a wire error. Mirrors applyEdgeRuleIP
			// (handler.go:1487).
			h.metrics.ObserveEdgeRuleApply("validate", "success")
		}
		return false
	}
	if h.validator == nil {
		rec.status = http.StatusServiceUnavailable
		h.rejectUnavailableEdgeRule(w, r, "validate", rule.ID, "schema_validator_not_configured")
		return true
	}
	// Path, query, and header parameters are checked before the body is
	// read, so a rejected request never pays for buffering. They apply to
	// upgrade requests too: they need no body.
	if rule.Parameters != nil && h.validateEdgeRuleParameters(w, r, rec, rule) {
		return true
	}
	// Upgrade short-circuit: a WebSocket handshake has no body, and
	// rule.ApplyWhileStreaming opts in to checking it anyway. Any client
	// can add Connection: Upgrade, and servers that do not speak the named
	// protocol run the request as usual, so an upgrade request that carries
	// a body has it validated like any other (ADR-20261103090000).
	if !rule.ApplyWhileStreaming && isUpgradeRequest(r) && !requestHasBody(r) {
		return false
	}
	if rule.NoBodySchema {
		h.recordEdgeRuleValidateMatch(r, rule)
		return false
	}
	// Content-Type gate: when the rule restricts Content-Types,
	// anything outside the list returns 415. Empty
	// ContentTypes = pass-through (back-compat with rules that
	// pre-date the field).
	ct := r.Header.Get("Content-Type")
	if len(rule.ContentTypes) > 0 && !contentTypeAllowed(ct, rule.ContentTypes) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnsupportedMediaType,
			api.CodeUnsupportedMediaType, "Unsupported media type",
			fmt.Sprintf("rule %s requires one of %v; got %q", rule.ID, rule.ContentTypes, ct)))
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.validate_unsupported_media_type", nil, map[string]any{
				"rule_id":   rule.ID,
				"from_host": r.Host,
				"got":       ct,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("validate", "blocked")
			// PR-C: 415 Unsupported Media Type is a non-2xx wire
			// write — emit apply error so the §12 chip surfaces
			// the rejected pre-flight on the customer side.
			h.metrics.ObserveEdgeRuleApply("validate", "error")
		}
		return true
	}
	// Buffer the body (already bounded by the global
	// MaxBytesReader installed in ServeHTTP above this slot).
	// The per-rule cap is layered on top via an inner
	// MaxBytesReader so a rule with MaxBodyBytes=2KiB
	// short-circuits before the global cap fires. The body is held
	// in memory, so an unset or oversized cap stops at the 25 MiB
	// platform cap (spec §4.1.2) even on plans that accept larger
	// bodies through the spooled proxy path.
	cap := validateBodyCap(rule.MaxBodyBytes, app.Plan.MaxRequestBodyBytes())
	lease, ok := h.holdValidateBody(r, app, int64(cap))
	if !ok {
		api.WriteProblem(w, api.ErrRequestBodyBudget())
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(cap))
	body, err := io.ReadAll(&budgetedBodyReader{r: r.Body, lease: lease})
	_ = r.Body.Close()
	lease.shrink(lease.bytes - int64(len(body)))
	if errors.Is(err, errRequestBodyBudget) {
		api.WriteProblem(w, api.ErrRequestBodyBudget())
		return true
	}
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			observed := int64(cap) + 1
			if r.ContentLength > observed {
				observed = r.ContentLength
			}
			prob := api.ErrRequestBodyTooLarge(int64(cap), observed)
			prob.Detail = fmt.Sprintf("rule %s caps body at %d bytes", rule.ID, cap)
			api.WriteProblem(w, prob)
		} else {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest,
				api.CodeBadRequest, "Could not read request body", err.Error()))
		}
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.validate_failed", nil, map[string]any{
				"rule_id":   rule.ID,
				"from_host": r.Host,
				"reason":    "body_read",
				"err":       err.Error(),
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("validate", "failed")
			// PR-C: body-read failure (413 / 400) is a non-2xx
			// wire write — emit apply error so the §12 chip
			// surfaces the rejected request.
			h.metrics.ObserveEdgeRuleApply("validate", "error")
		}
		return true
	}
	// Restore r.Body so the proxy leg reads the same bytes.
	r.Body = io.NopCloser(bytes.NewReader(body))
	res, err := h.validator.Validate(r.Context(), &EdgeValidateIn{
		Body:        body,
		ContentType: ct,
	}, rule)
	if err != nil {
		h.writeEdgeRuleValidateError(w, r, rule, err)
		return true
	}
	if !res.OK {
		// Body has already been buffered and r.Body restored above, so the
		// proxy leg reads the same bytes in observe and warn modes.
		return h.handleEdgeRuleValidateMismatch(w, r, rec, rule, res,
			fmt.Sprintf("body does not match schema for rule %s", rule.ID))
	}
	h.recordEdgeRuleValidateMatch(r, rule)
	return false
}

// holdValidateBody reserves heap budget for a validate rule's buffered body
// under the client's and the app owner's shares (ADR-091 amendment
// 2026-11-04, round 12): the declared length when the client sent one under
// the cap, else one step, grown by budgetedBodyReader as bytes arrive. It
// used to reserve the whole cap for a body of unknown length under no share,
// so a few slow chunked uploads to any app spent the node's budget and every
// other tenant's validate rules answered 503. The hold lasts until the
// request finishes, since the buffered bytes are forwarded.
func (h *Handler) holdValidateBody(r *http.Request, app App, cap int64) (*requestBodyLease, bool) {
	lease, ok := h.bodyMemoryBudget.lease(requestBodyClient(r), requestBodyOwner(app))
	if !ok {
		return nil, false
	}
	want := min(cap, api.RequestBodyMemoryReserveStep)
	if r.ContentLength >= 0 && r.ContentLength <= cap {
		want = r.ContentLength
	}
	if !lease.grow(want) {
		lease.release()
		return nil, false
	}
	context.AfterFunc(r.Context(), lease.release)
	return lease, true
}

// recordEdgeRuleValidateMatch records a request that passed every check of
// its validate rule.
func (h *Handler) recordEdgeRuleValidateMatch(r *http.Request, rule *EdgeRuleValidateResolved) {
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.validate_matched", nil, map[string]any{
			"rule_id":   rule.ID,
			"from_host": r.Host,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("validate", "match")
		// PR-C: validate happy path — request falls through
		// to the proxy leg. Emit apply success so the §12
		// chip tracks customer traffic that was body-validated.
		// Mirrors applyEdgeRuleIP (handler.go:1572).
		h.metrics.ObserveEdgeRuleApply("validate", "success")
	}
}

// streamingFor is the canonical 4-conjunct gate that decides
// whether a request is on the streaming opt-in path. Used at
// the §4.1.2.13 slot (applyEdgeRuleLimit call site) to pick
// between a rule's buffered and streaming caps. The proxy leg
// at handler.go:3193 has its own inline copy of the same formula
// because the streaming response-writer wrap is a separate
// concern from edge-rule application; a future refactor can lift
// both to this helper. Keep them in lockstep if the conjuncts
// ever grow — TestApplyEdgeRuleLimit_StreamingFor_FourConjuncts
// pins the §4.1.2.13 slot's view of the formula.
//
// The four conjuncts, in order:
//
//   - h.streamingEnabled: the process-wide opt-in flag, set via
//     WithStreamingEnabled on the Handler (cmd/gatewayd-internal).
//   - app.StreamingEnabled: the per-app opt-in flag, persisted in
//     apps.streaming_enabled and surfaced through the per-host
//     app cache. Without this, no per-app stream-bridge path is
//     wired in the picker, so a "streaming" cap would never
//     actually be reached.
//   - !isAcceptJSON(Accept): the streaming bridge is reserved
//     for long-lived event/stream responses. A request asking
//     for a JSON response is buffered even if the app is opted
//     in — the cap is the buffered cap in that case.
//   - !isUpgradeRequest(r): WebSocket / HTTP/2 upgrade requests
//     are long-lived but their body is read by the proxy leg's
//     hijacker, not buffered. Treat them as buffered for the
//     cap-selection purpose (the cap is the buffered cap).
//
// ADR-102: this gate is preserved for the applyEdgeRuleLimit call
// site which only needs a bool. The richer streamingDecision struct
// (with status + cap + capKind) lives in decideStreaming below;
// both helpers share the same four-conjunct predicate so they
// always agree on the boolean outcome.
func streamingFor(h *Handler, r *http.Request, app App) bool {
	_, isStreaming := decideStreaming(h, r, app)
	return isStreaming
}

// streamingDecision is the per-request resolution of the four-conjunct
// streaming gate (ADR-102 D1/D2). Status is the canonical enum value
// stamped into the Streaming-Status response header; Cap is the
// effective response body byte cap (plan-level for non-streaming
// variants, possibly overridden by a matched edge-rule for the
// streaming variant); CapKind labels the cap source for telemetry.
//
// All non-streaming variants carry the plan-level buffered cap
// (app.Plan.MaxResponseBodyBytes()); only StreamingStatusStreaming
// can carry an endpoint-rule cap (max_body_bytes_streaming from a
// matched edge rule — see effectiveResponseCap).
type streamingDecision struct {
	Status  api.StreamingStatus
	Cap     int64
	CapKind string // "plan" | "endpoint-rule" | "none"
}

// decideStreaming is the ADR-102 canonical gate (D1/D2). Returns
// the per-request classification that backs the Streaming-Status
// response header. The boolean second return value is the same
// four-conjunct predicate as the legacy streamingFor helper above,
// retained so applyEdgeRuleLimit's bool-typed signature doesn't
// need to change in this PR. The two helpers MUST agree — see
// streamingFor's body.
//
// Conjuncts, evaluated in precedence order (first failure wins):
//
//  1. h.streamingEnabled (operator opt-in via FAAS_GATEWAY_STREAMING)
//     → operator-disabled (plan cap)
//  2. app.StreamingEnabled (per-app flag from apps.streaming_enabled)
//     → flag-disabled (plan cap)
//  3. app.Plan.StreamingResponseAllowed() (D5 defense-in-depth
//     mirror of the apid CreateApp 403 — Free + flag rows must
//     never reach the streaming path even if a pre-D5 row
//     survives the data-tier migration gap)
//     → plan-disallows (plan cap)
//  4. isUpgradeRequest(r) (Connection: Upgrade set)
//     → upgrade-bypass (plan cap; the raw-bytes bridge handles it)
//  5. isAcceptJSON(r.Header.Get("Accept")) (pre-D3 advisory only;
//     D3 hard-flip means this does NOT downgrade to buffered
//     anymore, but the status still reflects what would have
//     downgraded pre-D3 so pinned-SDK customers can self-diagnose)
//     → accept-json-downgrade (plan cap)
//  5. otherwise → streaming (cap = plan or endpoint-rule cap)
//
// The plan cap is app.Plan.MaxResponseBodyBytes(); the endpoint-rule
// cap is set by looking up the matched edge rule at this call site
// (h.edgeRules.MatchLimit). The lookup is duplicated relative to
// applyEdgeRuleLimit's own call below at line ~2440 — accepted as
// cheap in-memory lookup; alternative (stashing the rule on the
// Handler between the two call sites) was rejected as cross-cutting
// state mutation that's harder to reason about than the double
// lookup. Same-account check is enforced inside MatchLimit so the
// endpoint-rule cap can never be hijacked cross-account.
func decideStreaming(h *Handler, r *http.Request, app App) (streamingDecision, bool) {
	planCap := app.Plan.MaxResponseBodyBytes()

	if !h.streamingEnabled {
		return streamingDecision{Status: api.StreamingStatusOperatorDisabled, Cap: planCap, CapKind: "plan"}, false
	}
	if !app.StreamingEnabled {
		return streamingDecision{Status: api.StreamingStatusFlagDisabled, Cap: planCap, CapKind: "plan"}, false
	}
	// Defense-in-depth mirror of the apid D5 CreateApp 403. By the
	// time the request reaches the gateway, the apid gate should
	// have prevented any Free + flag row from being persisted. If
	// a pre-D5 row survives (data-tier migration gap), this gate
	// turns the next request into a buffered response with the
	// plan-disallows enum so the Streaming-Status response header
	// surfaces the violation. The deferred CHECK constraint
	// (ADR-102 follow-up) ships once telemetry confirms zero
	// Free+flag rows in production.
	if !app.Plan.StreamingResponseAllowed() {
		return streamingDecision{Status: api.StreamingStatusPlanDisallows, Cap: planCap, CapKind: "plan"}, false
	}
	if isUpgradeRequest(r) {
		return streamingDecision{Status: api.StreamingStatusUpgradeBypass, Cap: planCap, CapKind: "plan"}, false
	}

	// Per-endpoint RESPONSE cap (ADR-102 D4). Mirrors the
	// request-side lookup that applyEdgeRuleLimit does at line
	// 2440; the duplicate call is the explicit decision per the
	// helper's doc above. Cap is the larger of the two
	// (request-side MaxBodyBytes clamped to 100 MiB;
	// response-side MaxBodyBytesStreaming up to the plan cap).
	cap, capKind := planCap, "plan"
	if h.edgeRules != nil {
		rule := h.edgeRules.MatchLimit(r.Context(), hostname(r.Host), r.URL.Path, r.Method)
		if rule != nil && rule.AccountID == app.AccountID && rule.MaxBodyBytesStreaming > 0 {
			cap = int64(rule.MaxBodyBytesStreaming)
			capKind = "endpoint-rule"
		}
	}

	if isAcceptJSON(r.Header.Get("Accept")) {
		// D3 advisory: status is informational, the request DOES
		// stream. The accept-json-downgrade enum variant exists
		// for one release cycle so pinned-SDK customers whose
		// Accept defaults to JSON can self-diagnose via the
		// Streaming-Status header + Streaming-Status-Accept-Hint
		// advisory header.
		return streamingDecision{Status: api.StreamingStatusAcceptJSONDowngrade, Cap: cap, CapKind: capKind}, true
	}
	return streamingDecision{Status: api.StreamingStatusStreaming, Cap: cap, CapKind: capKind}, true
}

// decideProtocol (ADR-124) is the per-app wire-protocol selector.
// Returns the validated protocol enum to stamp on
// x-faas-protocol for the per-app forward proxy
// (pkg/gateway/forwardproxy.go) to read. The closed set
// {http1, http2, grpc} is enforced upstream by apid (the
// buildApp + updateApp gates), so this helper's only job is to
// (a) default to "http1" when the app carries an empty value
// (hand-built App{}s from internal callers and the pre-ADR-124
// in-memory fixtures in handler_test.go) and (b) reflect the
// app's configured value into the request header for the
// downstream proxy leg.
//
// The plan gate (Free + grpc → 403 plan_app_protocol_grpc_not_allowed)
// is enforced at apid and not re-checked here — by the time a
// request reaches the gateway, the row is already gated. The
// closed-set CHECK apps_app_protocol_chk (migration 00382) is
// the schema-level guard; a stale row that somehow carries a
// value outside the closed set is treated as "http1" so the
// forwarder never sees an unrecognised framing selector.
//
// Unlike decideStreaming, this helper does NOT consult the
// request shape or any Handler config — the customer's
// protocol choice is per-app, not per-request, so the
// (h *Handler, r *http.Request) signature of decideStreaming
// would only mislead a future reader. A request that arrives
// over H1 framing to an app with app_protocol=grpc is still
// routed through the gRPC code path; the customer's client
// (or the inner H2C bridge) is responsible for the framing
// conversion.
func decideProtocol(app App) string {
	switch app.AppProtocol {
	case api.AppProtocolHTTP1, "":
		return api.AppProtocolHTTP1
	case api.AppProtocolHTTP2:
		return api.AppProtocolHTTP2
	case api.AppProtocolGRPC:
		return api.AppProtocolGRPC
	default:
		// Closed-set CHECK guarantees this never lands in
		// practice; treat as http1 so the forwarder falls back
		// to the legacy H1 path on every unknown value.
		return api.AppProtocolHTTP1
	}
}

// applyEdgeRuleLimit (ADR-091 D24 / new ADR-0NN-edge-rule-limit)
// consults the per-host edge-rule matcher for a `kind=limit` rule.
// On a hit, r.Body is wrapped in http.MaxBytesReader at the
// per-rule cap so downstream reads (the proxy leg, the validate
// applier at §4.1.2.8b) cannot exceed it — the per-rule cap is
// always at most api.MaxRequestBodyBytes (cmd-side compileLimitRules
// clamps higher values), so this is a strict tightening of the
// global reader layered inside ServeHTTP.
//
// The load-bearing property is the **Content-Length fast path**:
// when the inbound request advertises a body larger than the cap
// via Content-Length, the applier writes 413 + RFC 7807
// request_too_large immediately, without reading a single body
// byte. A bare http.MaxBytesReader only trips when something
// reads the body, and at this hot-path slot nothing reads the
// body until the proxy leg — so without the fast path, a 30 MB
// POST against a 5 MB rule would buffer 30 MB into memory before
// tripping the cap. The fast path makes "never buffer an oversize
// request" a guarantee, not a hope.
//
// Returns true (caller MUST return) on:
//
//   - 413 request_too_large from the Content-Length fast path.
//   - 413 request_too_large from the MaxBytesReader trip on a
//     chunked (no Content-Length) oversize body — this case is
//     only reachable on a streaming opt-in path that didn't
//     trigger the fast path; the reader still catches it.
//
// Returns false on:
//
//   - nil rule (audit "miss", no cap installed).
//   - same-account mismatch (defense-in-depth — audit "blocked"
//   - apply "success" so the §12 chip doesn't falsely flag the
//     cross-account rule as a wire error; mirrors
//     applyEdgeRuleValidate at handler.go:1688–1706).
//   - clean match (audit "matched" + observe "match" + apply
//     "success", MaxBytesReader installed at the per-rule cap).
//
// Streaming posture (ADR-091 D24 §6): the rule carries an
// optional `max_body_bytes_streaming` field (≤ 100 MiB per
// pkg/api/limits.go:1652 RawStreamMaxRequestBytes, enforced by
// the apid-Validate path and by cmd-side compileLimitRules). At
// runtime, the call site computes `streamingFor(h, r, app)`
// (above) once and passes the result in as the `streaming`
// parameter; the cap-selection algorithm is:
//
//	cap = rule.MaxBodyBytes             // default "buffered"
//	capKind = "buffered"
//	if streaming && rule.MaxBodyBytesStreaming > 0 {
//	    cap = rule.MaxBodyBytesStreaming // opt-in streaming cap
//	    capKind = "streaming"
//	}
//
// Both paths run the same Content-Length fast path and the same
// MaxBytesReader install — only the cap value and the
// (audit/413-visible) cap_kind label differ. The DTO's
// `s ≥ b` invariant (pkg/api/dto.go::EdgeRuleLimitAction.Validate)
// is trusted at runtime: apid-Validate enforces it on the
// customer write path; a direct-DB row that violates it
// (seedEdgeRuleDirect) passes cmd-side compile (which clamps
// `s` to [0, 100 MiB] but not `s ≥ b`) and falls back to the
// buffered cap at runtime via the `MaxBodyBytesStreaming == 0`
// branch — safe degradation. See ADR-091 D24 §6 amendment and
// spec §4.1.2.13 for the rationale.
func (h *Handler) applyEdgeRuleLimit(w http.ResponseWriter, r *http.Request, streaming bool, app App) bool {
	if h.edgeRules == nil {
		return false
	}
	rule := h.edgeRules.MatchLimit(r.Context(), hostname(r.Host), r.URL.Path, r.Method)
	if rule == nil {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("limit", "miss")
		}
		return false
	}
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.limit_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("limit", "blocked")
			// Cross-account blocked is a defense-in-depth no-op —
			// emit apply success so the §12 dashboard chip doesn't
			// falsely flag the cross-account rule as a wire error.
			// Mirrors applyEdgeRuleValidate (handler.go:1704) and
			// applyEdgeRuleIP (handler.go:1487).
			h.metrics.ObserveEdgeRuleApply("limit", "success")
		}
		return false
	}
	// Cap selection (ADR-091 D24 §6):
	//
	//   - streaming && rule.MaxBodyBytesStreaming > 0 → streaming cap
	//   - else → buffered cap (the existing path)
	//
	// Per-cap-kind defence-in-depth clamp: cmd-side compileLimitRules
	// already clamps at the per-kind ceiling, but a rule inserted
	// by a direct DB write that bypassed apid-Validate
	// (cmd/e2e/edge_rules_common_test.go:128 seedEdgeRuleDirect)
	// could carry an out-of-range value. The buffered clamp
	// mirrors the validate applier's clamp at handler.go:1746-1748.
	// The streaming clamp is per-kind (not the buffered ceiling)
	// because the streaming field's ceiling
	// (api.RawStreamMaxRequestBytes = 100 MiB) is strictly larger
	// than the buffered one (api.MaxRequestBodyBytes = 25 MiB) —
	// a single clamp to the buffered ceiling would silently
	// regress streaming allowances. capKind is threaded into
	// both the 413 detail suffix and the audit payload so a
	// customer debugging a 413 can bisect which cap fired.
	cap := rule.MaxBodyBytes
	capKind := "buffered"
	if streaming && rule.MaxBodyBytesStreaming > 0 {
		cap = rule.MaxBodyBytesStreaming
		capKind = "streaming"
	}
	planCap := app.Plan.MaxRequestBodyBytes()
	if capKind == "buffered" {
		if cap <= 0 || int64(cap) > planCap {
			cap = int(planCap)
		}
	} else {
		streamCap := planCap
		if streamCap > api.RawStreamMaxRequestBytes {
			streamCap = api.RawStreamMaxRequestBytes
		}
		if cap <= 0 || int64(cap) > streamCap {
			cap = int(streamCap)
		}
	}
	// Content-Length fast path: deny before reading a single
	// body byte. r.ContentLength == 0 is treated as "unknown
	// (chunked or no body)" — fall through to the MaxBytesReader,
	// which will trip on the proxy leg's first read. r.ContentLength
	// == -1 is the http.NoBody sentinel — same fall-through.
	// A lying-low client (advertises small CL, sends large body)
	// cannot bypass: the MaxBytesReader below still trips on
	// the proxy leg's first read. The fast path can only ever
	// produce a false-positive 413, never a bypass — see
	// ADR-091 D24 §4 for the rationale. The detail suffix
	// "(buffered cap)" / "(streaming cap)" names the cap that
	// fired so a customer can see whether they tripped the
	// streaming opt-in or the buffered default.
	if r.ContentLength > 0 && r.ContentLength > int64(cap) {
		observed := int64(cap) + 1
		if r.ContentLength > observed {
			observed = r.ContentLength
		}
		prob := api.ErrRequestBodyTooLarge(int64(cap), observed)
		prob.Detail = fmt.Sprintf("rule %s caps body at %d bytes (%s cap)", rule.ID, cap, capKind)
		api.WriteProblem(w, prob)
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.limit_rejected", nil, map[string]any{
				"rule_id":        rule.ID,
				"from_host":      r.Host,
				"content_length": r.ContentLength,
				"cap_bytes":      cap,
				"cap_kind":       capKind,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("limit", "blocked")
			// 413 is a non-2xx wire write — emit apply error so
			// the §12 chip surfaces the rejected pre-flight to
			// the customer. Mirrors applyEdgeRuleValidate's 422
			// path (handler.go:1736).
			h.metrics.ObserveEdgeRuleApply("limit", "error")
		}
		return true
	}
	// In-limit body — install MaxBytesReader at the per-rule cap.
	// This wraps r.Body so any subsequent read (the validate
	// applier at handler.go:1750, the proxy leg further down)
	// trips on the same cap if the body actually exceeds it.
	// The global reader at handler.go:2789 layers outside this
	// as the backstop for requests that don't match any limit
	// rule; nesting two MaxBytesReaders is safe — both clamp
	// to the smaller of their caps + the body, and the inner
	// reader (this one) only ever tightens.
	r.Body = http.MaxBytesReader(w, r.Body, int64(cap))
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.limit_matched", nil, map[string]any{
			"rule_id":   rule.ID,
			"from_host": r.Host,
			"cap_bytes": cap,
			"cap_kind":  capKind,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("limit", "match")
		// Limit happy path — request falls through to the proxy
		// leg (and to the validate applier if a validate rule
		// also matches). Emit apply success so the §12 chip
		// tracks customer traffic that was body-cap-matched.
		// Mirrors applyEdgeRuleIP / applyEdgeRuleValidate.
		h.metrics.ObserveEdgeRuleApply("limit", "success")
	}
	return false
}

// applyPlanRequestBodyLimit installs the plan-wide inbound body cap after
// route-specific gates have had a chance to apply a lower limit. The
// Content-Length fast path rejects oversized requests before a reader can
// consume or buffer any body bytes; chunked bodies remain bounded by the
// MaxBytesReader wrapper.
func applyPlanRequestBodyLimit(w http.ResponseWriter, r *http.Request, app App) bool {
	cap := app.Plan.MaxRequestBodyBytes()
	if r.ContentLength > 0 && r.ContentLength > cap {
		api.WriteProblem(w, api.ErrRequestBodyTooLarge(cap, r.ContentLength))
		return true
	}
	if r.Body == nil || r.Body == http.NoBody {
		// Nothing to cap. Wrapping http.NoBody hid it from every later
		// "no body" fast path, so each GET paid for body admission and a
		// request-body pump to vmmd.
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, cap)
	return false
}

// isUpgradeRequest is defined in pkg/gateway/upgrade.go. The
// validate applier reuses it.

// contentTypeAllowed reports whether ct matches any entry in
// allowed. Both sides are compared as-is (case-sensitive on
// the media-type, case-insensitive on the parameters). The
// apid-Validate path enforces "must start with application/" so
// the rule's entries are always a closed set of media types.
func contentTypeAllowed(ct string, allowed []string) bool {
	if ct == "" {
		return false
	}
	for _, a := range allowed {
		if a == ct {
			return true
		}
		// Match by media type only (ignore charset etc).
		if i := strings.IndexByte(ct, ';'); i >= 0 {
			if strings.TrimSpace(ct[:i]) == a {
				return true
			}
		}
	}
	return false
}

// applyEdgeRuleGeo (ADR-091 D21 / §4.1.2.8b) consults the per-host
// edge-rule matcher for a `kind=geo` rule. Same shape as
// applyEdgeRuleIP: Deny walks first, then Allow is evaluated; an
// empty Allow is "no allowlist, only Deny applies"; a non-empty
// Allow with no match is an implicit deny. The country lookup is
// against the trusted XFF client IP via the configured
// pkg/geoip.Reader.
//
// Failure mode: a missing/corrupt DB or a decode error returns 503. A
// configured access rule must never disappear because an optional runtime
// dependency is unavailable. An address the database places in no country
// (a reserved range, or one allocated after the database was built) is
// answered, not unavailable: it is in no deny list, so a deny-only rule
// lets it through, and in no allow list, so an allow list refuses it with
// 403 (ADR-091 amendment 2026-11-02, later).
//
// A nil matcher disables the feature; a matched rule with no reader fails
// closed. Same-account posture mirrors applyEdgeRuleIP.
func (h *Handler) applyEdgeRuleGeo(w http.ResponseWriter, r *http.Request, app App) bool {
	if h.edgeRules == nil {
		return false
	}
	rules := matchEdgeGates(r, func(ctx context.Context, path string) *EdgeRuleGeoResolved {
		return h.edgeRules.MatchGeo(ctx, hostname(r.Host), path, r.Method)
	})
	if len(rules) == 0 {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("geo", "miss")
		}
		return false
	}
	for _, rule := range rules {
		if h.applyEdgeRuleGeoRule(w, r, app, rule) {
			return true
		}
	}
	return false
}

// applyEdgeRuleGeoRule enforces one matched geo rule; it reports true when it
// answered the request.
func (h *Handler) applyEdgeRuleGeoRule(w http.ResponseWriter, r *http.Request, app App, rule *EdgeRuleGeoResolved) bool {
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.geo_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("geo", "blocked")
		}
		return false
	}
	keepFromSharedCaches(w)
	if h.geoReader == nil {
		h.rejectUnavailableEdgeRule(w, r, "geo", rule.ID, "geo_reader_not_configured")
		return true
	}
	clientIP, ok := clientIPFromTrustedXFF(r)
	if !ok {
		// Defense-in-depth: gatewayd-public is required to set
		// exactly one XFF entry. Same fail-closed posture as
		// applyEdgeRuleIP — the rule cannot be evaluated against
		// an untrusted source.
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden,
			api.CodeForbidden, "Caller IP not in trusted set",
			"X-Forwarded-For did not contain exactly one entry; refusing to evaluate geo allow/deny rules"))
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.caller_ip_forged", nil, map[string]any{
				"rule_id":   rule.ID,
				"from_host": r.Host,
				"xff_count": len(r.Header.Values("X-Forwarded-For")),
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("geo", "blocked")
		}
		return true
	}
	country, found, lerr := h.geoReader.Lookup(clientIP)
	if lerr != nil {
		if h.log != nil {
			h.log.Warn("edge rule geo lookup failed", "ip", clientIP, "err", lerr)
		}
	} else if !found {
		if h.log != nil {
			h.log.Debug("edge rule geo lookup no country", "ip", clientIP)
		}
	}
	if lerr != nil {
		h.rejectUnavailableEdgeRule(w, r, "geo", rule.ID, geoFailReason(lerr, found))
		return true
	}
	if !found {
		country = ""
	}
	// Deny walks first.
	if _, denied := rule.Deny[country]; denied {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden,
			api.CodeGeoDenied, "Country denied",
			"client country matches a deny entry on this edge rule"))
		h.penalizeEdgeRuleRejection(r, app, rule.ID)
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.geo_blocked", nil, map[string]any{
				"rule_id":   rule.ID,
				"from_host": r.Host,
				"country":   country,
				"decision":  "deny",
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("geo", "blocked")
		}
		return true
	}
	// If Allow is non-empty, only listed pass.
	if len(rule.Allow) > 0 {
		if _, allowed := rule.Allow[country]; !allowed {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden,
				api.CodeGeoDenied, "Country not allowed",
				"client country does not match any allow entry on this edge rule"))
			h.penalizeEdgeRuleRejection(r, app, rule.ID)
			if h.edgeRuleAudit != nil {
				h.edgeRuleAudit.Emit(r.Context(), "edge_rule.geo_blocked", nil, map[string]any{
					"rule_id":   rule.ID,
					"from_host": r.Host,
					"country":   country,
					"implicit":  true,
				})
			}
			if h.metrics != nil {
				h.metrics.ObserveEdgeRuleMatch("geo", "blocked")
			}
			return true
		}
	}
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.geo_matched", nil, map[string]any{
			"rule_id":   rule.ID,
			"from_host": r.Host,
			"country":   country,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("geo", "match")
	}
	return false
}

// applyEdgeRuleThrottle (ADR-091 D20.5 amendment / issue #881 /
// §4.1.2.x) consults the per-host edge-rule matcher for a
// `kind=throttle` rule. On match, decrements the rule's bucket via
// the LRU-backed routeLimiter (constructed with NewLimiterWithLRU
// in NewHandlerWith, PR #887) keyed by `appID + "\x00" + ruleID`.
// The bucket's rps/burst come from the rule itself (cmd-side
// compileThrottleRules clamps non-positive values to {1, 1} as
// defence-in-depth). On deny, returns true after writing the
// problem+json 429 + x-faas-rate-limit-scope: route +
// X-RouteRateLimit-{Limit,Remaining,Reset}. On allow, returns
// false so the caller continues down the chain.
//
// Hot-path placement: runs AFTER applyEdgeRuleLimit
// (pkg/gateway/handler.go:2336 — kind=limit body-size cap) and
// BEFORE applyEdgeRuleValidate
// (pkg/gateway/handler.go:2037 — kind=validate schema gate).
// Rationale:
//
//   - requests denied by JWT/IP/Geo/Limit MUST NOT consume a route
//     token (already enforced by running AFTER them);
//   - the O(1) bucket lookup MUST run BEFORE validate allocates
//     and parses r.Body, so a throttled request never costs a
//     schema-validate pass;
//   - the bucket decrement is bounded by the rule's burst so a
//     sudden spike cannot starve legitimate traffic.
//
// Cross-account defence-in-depth: same posture as every other
// applier (ApplyLimit / ApplyGeo / ApplyMaintenance) — a rule
// that fires for a different account than the inbound App is
// silently passed over (audit `edge_rule.throttle_blocked` +
// metric `outcome=blocked`), so a direct-DB write that ignores
// same-account governance doesn't get to gate traffic.
//
// Phase 3 (ADR-104, issue #881 Phase 3): when the matched rule
// opts into a dimensional KeyBy value (`api_key`, `consumer_id`,
// `jwt_subject`, `jwt_claim`, or `country`), this applier resolves the
// trusted request concept and routes the bucket lookup through the
// routeConsumerLimiter. A dimensional rule does not also spend from a shared
// parent route bucket: doing so would let one identity drain that bucket and
// starve every other identity, defeating the isolation promised by key_by.
// The __other__ collapse
// bucket — see ratelimit.go::AllowWithConsumerKey — is pinned
// non-evictable so an attacker cannot weaponise key-space growth
// to bypass the throttle. Empty KeyBy (and the "none" sentinel)
// preserve PR #887's `appID+"\x00"+ruleID` bucket key bit-for-bit.
//
// Returns true iff the caller MUST return (short-circuit on 429).
func (h *Handler) applyEdgeRuleThrottle(w http.ResponseWriter, r *http.Request, app App) bool {
	if h.edgeRules == nil || h.routeLimiter == nil {
		return false
	}
	rules := matchEdgeGates(r, func(ctx context.Context, path string) *EdgeRuleThrottleResolved {
		return h.edgeRules.MatchThrottle(ctx, hostname(r.Host), path, r.Method)
	})
	if len(rules) == 0 {
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("throttle", "miss")
		}
		return false
	}
	for _, rule := range rules {
		if h.applyEdgeRuleThrottleRule(w, r, app, rule) {
			return true
		}
	}
	return false
}

// applyEdgeRuleThrottleRule enforces one matched throttle rule; it reports true when it
// answered the request.
func (h *Handler) applyEdgeRuleThrottleRule(w http.ResponseWriter, r *http.Request, app App, rule *EdgeRuleThrottleResolved) bool {
	if rule.AccountID != app.AccountID {
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.throttle_blocked", &rule.AccountID, map[string]any{
				"rule_id":         rule.ID,
				"from_host":       r.Host,
				"rule_account_id": rule.AccountID,
				"app_account_id":  app.AccountID,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("throttle", "blocked")
			// Cross-account blocked is a defense-in-depth no-op —
			// emit apply success so the §12 dashboard chip doesn't
			// falsely flag the cross-account rule as a wire error.
			// Mirrors applyEdgeRuleLimit (handler.go:2357) and
			// applyEdgeRuleGeo (handler.go:2531).
			h.metrics.ObserveEdgeRuleApply("throttle", "success")
		}
		return false
	}
	// Resolve the optional request dimension before consuming its authoritative
	// bucket. A strict missing-key policy and an unavailable GeoIP dependency
	// must not charge a request that never reaches the application.
	var consumerID string
	dimensional := api.ThrottleKeyByIsPerConsumer(rule.KeyBy)
	if dimensional {
		if h.routeConsumerLimiter == nil {
			h.rejectUnavailableEdgeRule(w, r, "throttle", rule.ID, "dimension_limiter_not_configured")
			return true
		}
		var ok bool
		var unavailableReason string
		consumerID, ok, unavailableReason = h.resolveThrottleDimension(r, rule)
		if unavailableReason != "" {
			if unavailableReason == "caller_ip_untrusted" {
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
					"Caller IP not in trusted set", fmt.Sprintf("X-Forwarded-For did not contain exactly one trusted address; refusing to evaluate a %s-keyed throttle", rule.KeyBy)))
				if h.edgeRuleAudit != nil {
					h.edgeRuleAudit.Emit(r.Context(), "edge_rule.caller_ip_forged", nil, map[string]any{
						"rule_id": rule.ID, "from_host": r.Host,
						"xff_count": len(r.Header.Values("X-Forwarded-For")),
						"policy":    "throttle_" + rule.KeyBy,
					})
				}
				if h.metrics != nil {
					h.metrics.ObserveEdgeRuleMatch("throttle", "blocked")
					h.metrics.ObserveEdgeRuleApply("throttle", "error")
				}
				return true
			}
			h.rejectUnavailableEdgeRule(w, r, "throttle", rule.ID, unavailableReason)
			return true
		}
		if !ok {
			if h.metrics != nil {
				h.metrics.ObserveRouteConsumerThrottleDecision(rule.KeyBy, "anonymous")
			}
			if rule.MissingKeyPolicy == api.ThrottleMissingKeyReject {
				api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
					"Throttle identity required", "the request did not provide the authenticated identity or claim required by this throttle rule"))
				if h.edgeRuleAudit != nil {
					h.edgeRuleAudit.Emit(r.Context(), "edge_rule.throttle_identity_missing", nil, map[string]any{
						"rule_id": rule.ID,
						"app_id":  app.ID,
						"key_by":  rule.KeyBy,
					})
				}
				if h.metrics != nil {
					h.metrics.ObserveEdgeRuleMatch("throttle", "blocked")
					h.metrics.ObserveEdgeRuleApply("throttle", "success")
				}
				return true
			}
			consumerID = "__anonymous__"
		}
	}

	// Bucket key is `appID + "\x00" + ruleID` for PR #887 rules
	// (KeyBy == "" or "none"). Dimensional rules append the resolved
	// identity inside routeConsumerLimiter, which also applies the bounded
	// __other__ collapse. The two modes are alternatives: consuming both a
	// parent route bucket and a dimensional child bucket would reintroduce a
	// shared bottleneck and allow one identity to starve all others.
	bucketKey := app.ID + "\x00" + rule.ID
	// Central throttle consult (ADR-104 amendment 5, issue #881 Phase 4 C3).
	// When the daemon is running under
	// [ratelimit] mode = "central" (the cross-replica drift fix
	// documented in amendment 5), every request atomically consumes from
	// pg_ratelimit_counters. Non-dimensional rules use the rule UUID itself;
	// dimensional rules derive a deterministic bounded shard from the rule,
	// dimension kind, and value inside AllowWithCentralConsumerKey.
	centralKey := "rule:" + rule.ID + ":" + string(app.Plan)
	// When MaxKeysPerRule == 0 (resolver-default; cmd-side
	// compileThrottleRules substitutes the plan default) use the
	// platform default as defence-in-depth against a direct-DB write.
	cap := rule.MaxKeysPerRule
	if cap <= 0 {
		cap = api.ThrottleMaxKeysPerRuleDefault
	}
	charge := func(ctx context.Context) bool {
		if dimensional {
			return h.routeConsumerLimiter.AllowWithCentralConsumerKey(
				ctx, bucketKey, rule.KeyBy, consumerID,
				rule.RequestsPerSecond, float64(rule.Burst), cap, centralKey,
			)
		}
		return h.routeLimiter.AllowWithCentralParams(ctx, bucketKey, rule.RequestsPerSecond, float64(rule.Burst), centralKey)
	}
	var allowed bool
	if len(rule.CountStatuses) > 0 && hasResponseStatusHooks(r.Context()) {
		// ADR-965: admit while the bucket has a token; charge it only when
		// the response status is one the rule counts.
		allowed = h.throttleHasToken(rule, dimensional, bucketKey, consumerID, cap)
		if allowed {
			h.chargeThrottleOnResponse(r.Context(), rule, dimensional, charge)
		}
	} else {
		allowed = charge(r.Context())
	}
	deniedLimiter := h.routeLimiter
	deniedBucketKey := bucketKey
	policy := rateLimitScopeRoute
	if dimensional {
		deniedLimiter = h.routeConsumerLimiter
		deniedBucketKey = h.routeConsumerLimiter.consumerBucketKey(bucketKey, consumerID)
		policy = "per-consumer"
		if h.metrics != nil {
			outcome := "throttle"
			if allowed {
				outcome = "admit"
			}
			h.metrics.ObserveRouteConsumerThrottleDecision(rule.KeyBy, outcome)
		}
	}
	if !allowed {
		recordTrafficLimiter(r.Context(), "rule")
		if dimensional {
			recordTrafficLimiter(r.Context(), "consumer")
		}
		if writeRateAdmissionUnavailable(w, r) {
			return true
		}
		recordTrafficRefusal(r.Context(), "rate_limited")
		// `route` is a new scope value alongside `account` + `app`
		// (established by per-account / per-app 429 paths
		// respectively) — see writeRouteRateLimitHeaders comment.
		w.Header().Set("X-Faas-Rate-Limit-Scope", "route")
		// The policy names the authoritative bucket family: `route` for a
		// shared rule bucket and `per-consumer` for every dimensional rule,
		// whether the identity owns a dedicated bucket or shares __other__.
		bucket := h.writeRouteRateLimitHeadersFromLimiter(w, deniedLimiter, deniedBucketKey,
			rule.RequestsPerSecond, rule.Burst, policy)
		if !bucket.ok {
			// The central counter decided; the local bucket has no view.
			bucket = rateLimitBucket{limit: rule.Burst, ok: rule.Burst > 0}
		}
		w.Header().Set("Retry-After", strconv.Itoa(routeThrottleRetryAfter(rule.RequestsPerSecond)))
		writeRateLimited(w, bucket, fmt.Sprintf(
			"this route allows %s requests per second with bursts of %d; slow down and retry",
			strconv.FormatFloat(rule.RequestsPerSecond, 'f', -1, 64), rule.Burst))
		h.penalizeEdgeRuleRejection(r, app, rule.ID)
		if h.edgeRuleAudit != nil {
			h.edgeRuleAudit.Emit(r.Context(), "edge_rule.throttle_rejected", nil, map[string]any{
				"rule_id": rule.ID,
				"app_id":  app.ID,
				"rps":     rule.RequestsPerSecond,
				"burst":   rule.Burst,
			})
		}
		if h.metrics != nil {
			h.metrics.ObserveEdgeRuleMatch("throttle", "blocked")
			// 429 is a non-2xx wire write — emit apply success
			// because the applier did its job. Mirrors
			// applyEdgeRuleMaintenance (handler.go:2019) and the
			// applyEdgeRuleGeo 403 paths (handler.go:2531). The
			// match result is captured separately above for the
			// §12 dashboard's "match outcome" panel.
			h.metrics.ObserveEdgeRuleApply("throttle", "success")
		}
		return true
	}
	if h.edgeRuleAudit != nil {
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.throttle_matched", nil, map[string]any{
			"rule_id": rule.ID,
			"app_id":  app.ID,
			"rps":     rule.RequestsPerSecond,
			"burst":   rule.Burst,
		})
	}
	if h.metrics != nil {
		h.metrics.ObserveEdgeRuleMatch("throttle", "match")
		h.metrics.ObserveEdgeRuleApply("throttle", "success")
	}
	return false
}

// resolveThrottleDimension resolves only trusted, platform-established
// request concepts. Authentication dimensions come from the verified request
// context; ip and country come from the single sanitized X-Forwarded-For hop
// (country additionally through the configured GeoIP database). A missing
// database, forged XFF, lookup error, or uncovered address is unavailable and
// fails closed.
func (h *Handler) resolveThrottleDimension(r *http.Request, rule *EdgeRuleThrottleResolved) (string, bool, string) {
	if rule.KeyBy == api.ThrottleKeyByComposite {
		return h.resolveCompositeThrottleKey(r, rule)
	}
	return h.resolveThrottleField(r, rule.KeyBy, rule.JWTClaimName)
}

// resolveThrottleField resolves one dimension (a single key_by value or one
// composite key field) with the same trust and fail-closed rules.
func (h *Handler) resolveThrottleField(r *http.Request, keyBy, claimName string) (string, bool, string) {
	rule := &EdgeRuleThrottleResolved{KeyBy: keyBy, JWTClaimName: claimName}
	if rule.KeyBy == api.ThrottleKeyByIP {
		clientIP, ok := clientIPFromTrustedXFF(r)
		if !ok {
			return "", false, "caller_ip_untrusted"
		}
		return throttleIPKey(clientIP), true, ""
	}
	if rule.KeyBy != api.ThrottleKeyByCountry {
		value, ok := resolveConsumerKey(rule.KeyBy, rule.JWTClaimName, authenticatedFrom(r.Context()))
		return value, ok, ""
	}
	if h.geoReader == nil {
		return "", false, "geo_reader_not_configured"
	}
	clientIP, ok := clientIPFromTrustedXFF(r)
	if !ok {
		return "", false, "caller_ip_untrusted"
	}
	country, found, err := h.geoReader.Lookup(clientIP)
	if err != nil {
		return "", false, "geo_lookup_error"
	}
	if !found || country == "" {
		return "", false, "geo_country_not_found"
	}
	return strings.ToUpper(country), true, ""
}

// geoFailReason returns a short audit-friendly string explaining
// why the geo lookup was deemed "failed" (err vs not-found). The
// audit pipeline copies this into the `"reason"` field of the
// edge_rule.geo_failed event so an operator can distinguish a
// corrupt DB from a missing record without re-reading the log.
func geoFailReason(lerr error, found bool) string {
	if lerr != nil {
		return "lookup_error"
	}
	if !found {
		return "no_country"
	}
	return "unknown"
}

// clientIPFromTrustedXFF extracts the single trusted X-Forwarded-For
// entry that gatewayd-public writes before handing the request off
// to gatewayd-internal. The cross-daemon handoff is via unix
// socket, so r.RemoteAddr is the unix-socket peer (always the
// gatewayd-public PID), NOT the customer IP. gatewayd-public
// already overwrote any inbound XFF with the actual customer IP
// (pkg/gateway/internal_proxy.go:286-289); we read that one entry
// and treat anything else (0 entries, 2+ entries) as a forged XFF
// and fail closed.
//
// Returns (zero, false) on parse failure — the caller's deny
// posture is enforced at the caller.
// throttleIPKey is the key_by=ip bucket identity: the IPv4 address itself,
// or the /64 an IPv6 client sits in. An IPv6 host usually controls a whole
// /64, so keying on the full address would let it mint a fresh bucket per
// request by rotating its interface identifier.
func throttleIPKey(ip net.IP) string {
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return (&net.IPNet{IP: ip.Mask(net.CIDRMask(64, 128)), Mask: net.CIDRMask(64, 128)}).String()
}

// TrustedClientIP is the customer address gatewayd-public established: the
// single X-Forwarded-For entry it pins before the hop to gatewayd-internal.
// Every gatewayd-internal caller is a gatewayd-public (over the unix socket,
// or a peer node's edge over TCP), so r.RemoteAddr is never the customer.
// Missing or ambiguous chains report false.
func TrustedClientIP(r *http.Request) (net.IP, bool) {
	return clientIPFromTrustedXFF(r)
}

func clientIPFromTrustedXFF(r *http.Request) (net.IP, bool) {
	if pinned, found := r.Context().Value(trustedClientIPKey{}).(trustedClientIP); found {
		return pinned.ip, pinned.ok
	}
	return clientIPFromForwardedFor(r)
}

// trustedClientIPKey carries the client address ServeHTTP read from the
// single trusted X-Forwarded-For hop when the request arrived (ADR-091
// amendment 2026-10-28). kind=headers rules run on r.Header before the IP,
// geo, throttle, WAF, challenge and pre-auth gates; a rule that removed,
// added or templated X-Forwarded-For used to change the address those gates
// judged, and the one stamped for the app.
type trustedClientIPKey struct{}

type trustedClientIP struct {
	ip net.IP
	ok bool
}

func withTrustedClientIP(ctx context.Context, ip net.IP, ok bool) context.Context {
	return context.WithValue(ctx, trustedClientIPKey{}, trustedClientIP{ip: ip, ok: ok})
}

// clientIPFromForwardedFor parses the single trusted X-Forwarded-For entry
// gatewayd-public writes; missing or ambiguous chains report false.
func clientIPFromForwardedFor(r *http.Request) (net.IP, bool) {
	values := r.Header.Values("X-Forwarded-For")
	if len(values) != 1 {
		return nil, false
	}
	ipStr := strings.TrimSpace(values[0])
	if ipStr == "" {
		return nil, false
	}
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return nil, false
	}
	return ip, true
}

// clientIPAliasHeaders are the client-address headers web frameworks read
// instead of, or before, X-Forwarded-For (Go chi's RealIP checks
// True-Client-IP first, then X-Real-IP). The gateway forwarded client-supplied
// values unchanged, so a workload behind it could be handed a forged client
// address (hunt #9 H9-67, production-us rc.252).
var clientIPAliasHeaders = []string{"True-Client-Ip", "X-Real-Ip", "X-Client-Ip", "X-Cluster-Client-Ip", "Fastly-Client-Ip"} // canonical spelling: http.Header would allocate a canonical copy per call

// stampTrustedClientIP replaces the customer-controlled value of
// x-faas-client-ip with the one address established by the public listener's
// single trusted X-Forwarded-For hop. Invalid or ambiguous forwarding chains
// fail closed by removing the header entirely; the existing IP allowlist and
// geo paths retain their own deny/unknown handling.
//
// The client-address aliases get the same treatment: True-Client-IP and
// X-Real-IP carry the trusted address, the others and the client's RFC 7239
// Forwarded header are dropped (Forwarded is not rebuilt, so its proto and
// host cannot drift from X-Forwarded-*).
func stampTrustedClientIP(r *http.Request) {
	if r == nil {
		return
	}
	r.Header.Del(canonicalClientIPHeader)
	r.Header.Del("Forwarded")
	for _, name := range clientIPAliasHeaders {
		r.Header.Del(name)
	}
	if ip, ok := clientIPFromTrustedXFF(r); ok {
		addr := ip.String()
		r.Header.Set(canonicalClientIPHeader, addr)
		r.Header.Set("True-Client-Ip", addr)
		r.Header.Set("X-Real-Ip", addr)
	}
}

// applyHeaderOp applies one EdgeRuleHeaderOp mutation to a header
// map. Action ∈ {add, set, remove}; Value is empty for "remove".
// Blacklist (Host, Content-Length, Transfer-Encoding, Connection,
// x-faas-*) is enforced at apid-Validate-time (PR 1) so this
// helper trusts the input. A Set-Cookie value goes through
// scopeTenantCookie like the app's own: a rule could otherwise set a
// cookie for the domain every tenant shares (ADR-091 amendment
// 2026-10-31, round 6).
func applyHeaderOp(hdr http.Header, op EdgeRuleHeaderOp) {
	switch op.Action {
	case "remove":
		hdr.Del(op.Name)
	case "set":
		if op.Value == "" {
			hdr.Del(op.Name)
			return
		}
		hdr.Set(op.Name, scopeTenantCookie(op.Name, op.Value))
	case "vary":
		// Platform-only (customer header ops validate to add/set/remove):
		// add one field name to the list unless it is already covered.
		addVaryField(hdr, op.Value)
	default: // "add" and any unknown verb
		if op.Value != "" {
			hdr.Add(op.Name, scopeTenantCookie(op.Name, op.Value))
		}
	}
}

// addVaryField appends field to the response's Vary list unless the list
// already names it or is "*".
func addVaryField(hdr http.Header, field string) {
	for _, value := range hdr.Values("Vary") {
		for _, existing := range strings.Split(value, ",") {
			existing = strings.TrimSpace(existing)
			if existing == "*" || strings.EqualFold(existing, field) {
				return
			}
		}
	}
	hdr.Add("Vary", field)
}

// bearerTokenFromHeader is the per-deployment authz branch's
// local copy of pkg/auth.Middleware.bearerToken. Duplicated
// here (rather than re-exported from pkg/auth) so pkg/gateway
// keeps its zero-dep-on-pkg/auth posture (the same decoupling
// the streaming fallback helper has). Matches the same
// case-insensitive RFC 6750 §2.1 shape.
//
// Empty string in → empty string out. A bare "Bearer " with
// no token is also empty out (the caller treats it as missing).
func bearerTokenFromHeader(h string) string {
	const scheme = "bearer "
	if len(h) < len(scheme) {
		return ""
	}
	if !strings.EqualFold(h[:len(scheme)], scheme) {
		return ""
	}
	return strings.TrimSpace(h[len(scheme):])
}

// enforcePublicAuth (issue #477 / ADR-079) is the per-app
// public-URL auth gate. Returns true when the request is
// authorised to proceed (either the routed app has
// mode='open'/'ip_allowlist'/'internal_only' OR the caller presented valid credentials
// for the active mode); returns false after writing the
// deny response and the metrics observation. The boolean
// keeps the call-site in ServeHTTP at one line (mirrors
// enforceRequireAuthn's shape).
//
// Modes:
//
//	open    pass-through, no audit (preserves pre-#477
//	        behaviour so every existing app stays
//	        public-by-default; the apid PATCH layer is
//	        the plan gate — Free-plan apps never reach
//	        here with mode='bearer' or 'basic').
//	bearer  re-uses the require_authn chain
//	        (h.requireAuthnAuthn.AuthenticateKey); the
//	        bearer resolves to a different account than
//	        App.AccountID receive 403 insufficient_scope.
//	basic   verifies Basic <base64(user:pass)> against
//	        the unsealed credential cached in
//	        PublicAuthCache (60s TTL + per-key invalidation
//	        on db.NotifyKeyChanged); on miss the cache
//	        calls PublicAuthUnsealer.UnsealBasicAuth on the
//	        secretbox-sealed BasicSealed blob.
//
// Deny paths:
//
//	401 unauthorized     no Authorization header for the
//	                     active mode, or the credential is
//	                     malformed / unknown / revoked.
//	                     Carries the WWW-Authenticate
//	                     response header per RFC 6750 §3
//	                     (bearer) / RFC 7617 §4 (basic) so
//	                     the client knows which credential
//	                     to present next.
//	403 forbidden        mode='bearer', key resolves to a
//	                     valid principal but on the wrong
//	                     account (mirrors
//	                     enforceRequireAuthn's 403 path;
//	                     never fires for mode='basic' since
//	                     basic creds are app-scoped, not
//	                     account-scoped).
//
// Audit emission:
//
//	instances.public_auth_missing   401 path, no/garbled
//	                                header on a gated app.
//	instances.public_auth_invalid   401 path, credential
//	                                rejected (mode='bearer'
//	                                unknown/expired/revoked;
//	                                mode='basic' wrong
//	                                password).
//	instances.public_auth_scope     403 path, mode='bearer'
//	                                cross-account key.
//
// The credential audit rows carry app_id + slug + (mode =
// 'bearer'|'basic') + (mode='bearer' → key_id when known).
// The subject pointer is the account ID for scope, nil for
// missing/invalid (no principal to stamp). Best-effort — a
// failed emit never blocks the deny response (matches
// emitAuthnAudit's contract).
func (h *Handler) enforcePublicAuth(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) bool {
	// Validate the mode before the deployment-smoke bypass. A malformed
	// configuration must never turn into an implicit open path, even for
	// requests carrying the deployment challenge.
	if !h.enforcePublicAuthConfig(w, r, rec, app) {
		return false
	}
	// Platform deployment smoke is independently authenticated by the cached,
	// app-and-deployment-bound challenge. Requiring customer bearer/basic auth
	// here would make every protected app impossible to deploy. A validated
	// route probe passes for the same reason: the canary of a protected app
	// would otherwise roll out without evidence (ADR-847 amendment 2).
	if h.authorizedDeploymentSmoke(r, app) || routeProbePassesPlatformAuth(r) {
		return true
	}
	// Open → pass-through. The mode validator above keeps this switch
	// limited to the closed set; ip_allowlist and internal_only have
	// already been applied by their earlier ingress gates.
	mode := app.PublicAuth.Mode
	if mode == publicAuthModeOpen {
		return true
	}
	switch mode {
	case publicAuthModeBearer:
		return h.enforcePublicAuthBearer(w, r, rec, app)
	case publicAuthModeBasic:
		return h.enforcePublicAuthBasic(w, r, rec, app)
	case publicAuthModeIPAllowlist, publicAuthModeInternalOnly:
		// These modes are enforced by the ingress gates earlier in
		// ServeHTTP; there is no bearer/basic credential to check here.
		return true
	default:
		// enforcePublicAuthConfig above makes this unreachable. Keep the
		// default fail-closed for callers that evolve the switch without
		// extending the validator in the same change.
		return false
	}
}

const (
	publicAuthConfigReasonEmpty   = "empty_mode"
	publicAuthConfigReasonUnknown = "unknown_mode"
)

// enforcePublicAuthConfig rejects a missing or unknown public-auth mode
// before require_authn, wake admission, or proxying. The response and audit
// payload intentionally omit the invalid value; it is untrusted database
// state and has no place on the customer wire.
func (h *Handler) enforcePublicAuthConfig(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) bool {
	mode := app.PublicAuth.Mode
	reason := ""
	switch mode {
	case publicAuthModeOpen, publicAuthModeBearer, publicAuthModeBasic, publicAuthModeIPAllowlist, publicAuthModeInternalOnly:
		return true
	case "":
		reason = publicAuthConfigReasonEmpty
	default:
		reason = publicAuthConfigReasonUnknown
	}

	h.warnInvalidPublicAuthConfig(reason, app)
	if h.metrics != nil {
		h.metrics.ObservePublicAuthConfigError(reason)
	}
	h.emitAuthnAudit(r, app, nil, "instances.public_auth_config_invalid", map[string]any{
		"app_id": app.ID,
		"slug":   r.Host,
		"reason": reason,
	})
	rec.status = http.StatusServiceUnavailable
	api.WriteProblem(w, api.ErrPublicAuthConfigInvalid())
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
	return false
}

// enforcePublicAuthBearer is the bearer-mode branch of
// enforcePublicAuth. Mirrors the (1)/(2)/(3) deny structure
// of enforceRequireAuthn so an operator reading the two side
// by side sees parallel paths. nil-safe: a nil
// h.requireAuthnAuthn (the pre-#560 default; tests + dev
// boxes that don't wire the chain) → 500 rather than
// pass-through, because a customer who flipped mode='bearer'
// expects the gate to fire and a silent pass-through would
// be a security regression.
func (h *Handler) enforcePublicAuthBearer(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) bool {
	if h.requireAuthnAuthn == nil {
		rec.status = http.StatusInternalServerError
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError, api.CodeInternal,
			"Auth chain not wired",
			"this app requires bearer auth but the auth chain is not configured"))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// (1) Bearer extraction — fail-fast at 401 if no token.
	tok := bearerTokenFromHeader(r.Header.Get("Authorization"))
	if tok == "" || !api.ValidAPIKeyFormat(tok) {
		h.emitAuthnAudit(r, app, nil, "instances.public_auth_missing", map[string]any{
			"app_id": app.ID,
			"slug":   r.Host,
			"mode":   publicAuthModeBearer,
			"reason": "missing_or_malformed_bearer",
		})
		rec.status = http.StatusUnauthorized
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", missingBearerDetail(tok)).
			WithHeader("WWW-Authenticate", `Bearer realm="apps"`))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// (2) Verify the key via the shared require_authn chain
	// (same api.HashAPIKey helper; defense in depth — keys
	// never reach the store unhashed).
	acct, key, err := h.authenticateBearer(r, tok)
	if errors.Is(err, errKeyLookupThrottled) {
		rec.status = http.StatusTooManyRequests
		writeKeyLookupThrottled(w)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if err != nil {
		reason := authnReasonInvalidBearer
		if errors.Is(err, ErrAPIKeyExpired) {
			reason = authnReasonExpired
		} else if errors.Is(err, ErrAPIKeyRevoked) {
			reason = authnReasonRevoked
		}
		h.emitAuthnAudit(r, app, nil, "instances.public_auth_invalid", map[string]any{
			"app_id": app.ID,
			"slug":   r.Host,
			"mode":   publicAuthModeBearer,
			"reason": reason,
		})
		rec.status = http.StatusUnauthorized
		// RFC 6750 §3.1, and the same challenge the require_authn gate
		// sends for an invalid key (issue #2707).
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", "the presented API key is not valid for this app").
			WithHeader("WWW-Authenticate", `Bearer realm="apps", error="invalid_token"`))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// (3) Cross-account check — a valid key on the wrong
	// account is 403, not 401. Distinct from
	// enforceRequireAuthn so the SDK can pivot on the
	// response code instead of inspecting the body, but the
	// audit kind differs (public_auth_scope vs authn_scope)
	// so the per-gate dashboards stay separate.
	if acct.ID != app.AccountID {
		h.emitAuthnAudit(r, app, &acct.ID, "instances.public_auth_scope", map[string]any{
			"app_id":            app.ID,
			"slug":              r.Host,
			"mode":              publicAuthModeBearer,
			"caller_account_id": acct.ID,
			"app_account_id":    app.AccountID,
			"key_id":            key.ID,
		})
		rec.status = http.StatusForbidden
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Insufficient scope", "this API key does not belong to the account that owns the app"))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if h.rejectKeyWithoutAppScope(w, r, rec, app, acct.ID, key, "instances.public_auth_scope") {
		return false
	}
	return true
}

// enforcePublicAuthBasic is the basic-mode branch of
// enforcePublicAuth. Reads the Basic <base64(user:pass)>
// header, looks up the unsealed credential in
// PublicAuthCache (which calls PublicAuthUnsealer on miss
// and caches the result for 60s + per-key invalidation),
// and constant-time-compares the presented password
// against the unsealed one. Same constant-time posture as
// every other credential compare in the platform
// (api.HashAPIKey / cmd/apid webhook signing).
func (h *Handler) enforcePublicAuthBasic(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) bool {
	if (h.publicAuthCache == nil || h.publicAuthUnsealer == nil) && h.basicAuthVerifiers == nil {
		rec.status = http.StatusInternalServerError
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError, api.CodeInternal,
			"Auth chain not wired",
			"this app requires basic auth but the credential cache is not configured"))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// A browser resends cached Basic credentials with any request to the
	// app's origin, including one another site starts: a WebSocket it can
	// read (CORS does not cover WebSockets) or a form post that changes
	// state (ADR-20261104221012).
	if h.crossOriginBasicAuthRequest(r, app) {
		h.emitAuthnAudit(r, app, nil, "instances.public_auth_cross_origin", map[string]any{
			"app_id": app.ID,
			"slug":   r.Host,
			"mode":   publicAuthModeBasic,
		})
		rec.status = http.StatusForbidden
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Cross-origin request refused", "this app uses basic auth; a browser request that changes state or opens a WebSocket must come from the app's own origin or one its CORS rule allows with credentials"))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// (1) Basic extraction — fail-fast at 401 if no header.
	user, pass, ok := basicCredsFromHeader(r.Header.Get("Authorization"))
	if !ok {
		h.emitAuthnAudit(r, app, nil, "instances.public_auth_missing", map[string]any{
			"app_id": app.ID,
			"slug":   r.Host,
			"mode":   publicAuthModeBasic,
			"reason": "missing_or_malformed_basic",
		})
		rec.status = http.StatusUnauthorized
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", "this app requires basic auth; present it as `Authorization: Basic <base64(user:pass)>`").
			WithHeader("WWW-Authenticate", `Basic realm="apps"`))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// A client prefix out of failed-guess budget for this app gets 429
	// without its guess being checked (H76), so the answer says nothing
	// about how close the guess was.
	guessKey := publicAuthGuessKey(app.ID, publicAuthClientPrefix(r))
	if wait := h.publicAuthGuesses.retryAfter(guessKey); wait > 0 {
		rec.status = http.StatusTooManyRequests
		api.WriteProblem(w, api.ErrAuthRateLimited(int((wait+time.Second-1)/time.Second)))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// (2) Look up the unsealed credential via the cache (60s
	// TTL + per-key invalidation). A cache miss invokes
	// PublicAuthUnsealer.UnsealBasicAuth on the
	// secretbox-sealed BasicSealed blob stored on the apps
	// row.
	//
	// ADR-20261110210000 slice 3h: with verifiers, the credential is
	// checked against its argon2id verifier and never opened; the sealed
	// path stays as the fallback for a blob that has none yet.
	matched, ok := h.basicAuthMatches(r, app, user, pass)
	if !ok {
		// Unseal failure is treated as a credential mismatch
		// (401) so a brute-forcer can't tell the difference
		// between "no creds configured" and "wrong creds".
		h.emitAuthnAudit(r, app, nil, "instances.public_auth_invalid", map[string]any{
			"app_id": app.ID,
			"slug":   r.Host,
			"mode":   publicAuthModeBasic,
			"reason": "credential_unavailable",
		})
		rec.status = http.StatusUnauthorized
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", "the presented credentials are not valid for this app").
			WithHeader("WWW-Authenticate", `Basic realm="apps"`))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// (3) The credential did not match.
	if !matched {
		// One audit row per app and client prefix a minute: a guessing
		// flood wrote one per guess and filled the bounded audit queue.
		if h.publicAuthGuesses.fail(guessKey) {
			h.emitAuthnAudit(r, app, nil, "instances.public_auth_invalid", map[string]any{
				"app_id": app.ID,
				"slug":   r.Host,
				"mode":   publicAuthModeBasic,
				"reason": "wrong_credentials",
			})
		}
		rec.status = http.StatusUnauthorized
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", "the presented credentials are not valid for this app").
			WithHeader("WWW-Authenticate", `Basic realm="apps"`))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	return true
}

// crossOriginBasicAuthRequest reports a browser request, from an origin other
// than the app's own, that would ride the browser's cached Basic credentials:
// a WebSocket handshake or a method other than GET, HEAD and OPTIONS. A
// request without Origin is not a browser's cross-origin request and passes;
// so does an origin a CORS rule of the app's owner allows with credentials,
// which is how an app opts a separate front end in. "null" and malformed
// origins are refused.
func (h *Handler) crossOriginBasicAuthRequest(r *http.Request, app App) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		if !isWebSocketHandshake(r) {
			return false
		}
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return false
	}
	if len(origins) != 1 {
		return true
	}
	parsed, err := url.Parse(strings.TrimSpace(origins[0]))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return true
	}
	if hostname(parsed.Host) == hostname(r.Host) {
		return false
	}
	if h.edgeRules == nil {
		return true
	}
	rule := h.edgeRules.MatchCORS(r.Context(), hostname(r.Host), r.URL.Path, r.Method)
	if rule == nil || rule.AccountID != app.AccountID || !rule.AllowCredentials {
		return true
	}
	allowed := matchOrigin(rule.AllowOrigins, origins[0])
	return allowed == "" || allowed == "*"
}

// basicCredsFromHeader parses an `Authorization: Basic
// <base64(user:pass)>` header per RFC 7617 §2. Returns
// ok=false on any malformed input (no scheme, non-base64,
// missing colon, empty username OR password). The username
// is everything before the FIRST colon; passwords may
// contain colons (RFC 7617 §2 explicitly permits them), so
// strings.SplitN(2) is the right primitive. Empty string
// out → empty string out (mirrors bearerTokenFromHeader).
func basicCredsFromHeader(h string) (username, password string, ok bool) {
	const scheme = "basic "
	if len(h) < len(scheme) {
		return "", "", false
	}
	if !strings.EqualFold(h[:len(scheme)], scheme) {
		return "", "", false
	}
	raw := h[len(scheme):]
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", "", false
	}
	user, pass, found := strings.Cut(string(decoded), ":")
	if !found {
		return "", "", false
	}
	if user == "" || pass == "" {
		return "", "", false
	}
	return user, pass, true
}

// invalidPublicAuthConfigWarned is the process-wide trip flag for operator
// diagnostics. The key is a closed reason, never the untrusted mode value.
var invalidPublicAuthConfigWarned sync.Map // map[string]struct{}

// warnInvalidPublicAuthConfig logs one bounded diagnostic per invalid reason.
// Every request still increments the metric and emits an audit row; only the
// potentially noisy structured log is deduplicated.
func (h *Handler) warnInvalidPublicAuthConfig(reason string, app App) {
	if _, seen := invalidPublicAuthConfigWarned.LoadOrStore(reason, struct{}{}); seen {
		return
	}
	if h.log != nil {
		h.log.Warn("gateway: invalid PublicAuth.Mode; refusing request",
			"app_id", app.ID, "reason", reason)
	}
}

// ErrAPIKeyExpired / ErrAPIKeyRevoked are local sentinels for
// the AuthenticateKey error contract (issue #560). The real
// errors live in pkg/state (state.ErrAPIKeyExpired /
// state.ErrAPIKeyRevoked). pkg/gateway can't import pkg/state
// without dragging in the whole sqlc-generated surface, so we
// mirror the bare error type here and the production adapter in
// cmd/gatewayd-internal adapts the real sentinels into these via
// a thin wrapper (see cmd/gatewayd-internal/require_authn_adapter.go).
//
// ServeHTTP compares with errors.Is, which is type-aware, so the
// string values below are cosmetic — operator-facing audit rows
// never log these strings, and the gate doesn't string-compare.
// The values are kept verbatim from state.Err*.Error() so an
// operator pasting an error message from a log into
// errors.Is(errAPIKey) matches by mistake rather than by design.
var (
	ErrAPIKeyExpired = errAuthnSentinel("api_key_expired")
	ErrAPIKeyRevoked = errAuthnSentinel("api_key_revoked")
)

// errAuthnSentinel is a named-error type so errors.Is works
// against the constant strings above without forcing pkg/gateway
// to know about state.Err*. The string values are the same codes
// pkg/state emits; the production adapter in cmd/gatewayd-internal/
// translates via errors.Is on the incoming error.
type errAuthnSentinel string

func (e errAuthnSentinel) Error() string { return string(e) }

// streamingFallbackLog emits a once-per-process deprecation line for
// the buffered-fallback path (issue #471 PR-A AC #4). A misconfigured
// Free-tier app could land an SSE-emitting response on the buffered
// path; the log tells operators the flag-off branch fired so they
// can either flip the per-app flag to false (the correct fix) or
// upgrade the customer. Keyed on (appID, contentType) so two
// distinct apps emitting SSE each get their own line; the log
// dedup uses sync.Map so the hot path is allocation-free after the
// first observation per key.
func (h *Handler) streamingFallbackLog(appID, contentType string) {
	if h.log == nil {
		return
	}
	key := appID + "\x00" + contentType
	if _, seen := h.streamingWarned.Load(key); seen {
		return
	}
	h.streamingWarned.Store(key, struct{}{})
	h.log.Warn("gateway: streaming fallback (per-app streaming_enabled=true on a plan that did not unlock streaming; response buffered end-to-end)",
		"app", appID, "content_type", contentType)
}

// logBodyCapWarnOnce emits a structured slog.Warn the first time
// (per process) an app trips a body-warn bucket (near_threshold or
// exceeded). The Prometheus counter is incremented unconditionally by
// capWriter.onWarn; this helper is the once-per-process log dedup so
// a runaway app doesn't flood the log stream. Issue #995 Phase 4 /
// ADR-121.
//
// bucket is the closed-set label matching the metric enum
// {near_threshold, exceeded}. bytes and cap are the body size at the
// threshold crossing and the per-plan cap respectively — surfaced as
// numeric fields so the operator can sort/cut by appID in the log
// pipeline.
func (h *Handler) logBodyCapWarnOnce(appID, bucket string, bytes, cap int64) {
	if h == nil || appID == "" || bucket == "" {
		return
	}
	key := appID + "\x00" + bucket
	if _, loaded := h.bodyCapWarned.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	if h.log == nil {
		return
	}
	h.log.Warn("gateway: response body approaching or exceeding per-plan cap",
		"app", appID,
		"bucket", bucket,
		"bytes", bytes,
		"cap", cap,
	)
}

// isAcceptJSON reports whether the request's Accept header opts the
// request into the buffered path regardless of the per-app
// streaming_enabled flag (spec §4.1, ADR-047). The check is case-
// insensitive on the prefix and tolerates parameters like
// "application/json; charset=utf-8". Anything else (no header,
// wildcard "*/*", "text/event-stream", etc.) leaves the per-app
// flag as the source of truth. Returns false for empty string — a
// client that sets Accept: "" is treated the same as not setting
// the header at all.
func isAcceptJSON(accept string) bool {
	if accept == "" {
		return false
	}
	// Header may carry multiple comma-separated values; the
	// per-request opt-out fires when ANY of them is
	// application/json. The plan-of-record is "if you set
	// application/json at all, you're opting in to buffered".
	for _, raw := range strings.Split(accept, ",") {
		mt := strings.TrimSpace(strings.ToLower(raw))
		// Strip parameters (e.g. "; charset=utf-8").
		if i := strings.IndexByte(mt, ';'); i >= 0 {
			mt = mt[:i]
		}
		mt = strings.TrimSpace(mt)
		if mt == "application/json" {
			return true
		}
	}
	return false
}

// setupStreamingWriter arms the per-request Flusher path. The
// returned writer chains: MaxBytesWriter → statusRecorder →
// original. Cap-exceeded writes emit a 413 problem+json via the
// supplied onCap callback and disable further writes. The recorder
// receives a per-flush onFlush closure that:
//   - computes delta = cumulativeBytes - lastReported
//   - attributes the delta to the egress sink
//     (target.InstanceID, current minute)
//   - increments the per-(app, plan) response bytes counter
//   - tracks lastReported in a closure-local int64 (no field on
//     the recorder — the recorder stays a value type that can
//     still be embedded inside statusRecorder or copied
//     accidentally without losing accounting state)
//
// The flush window (256 KiB / 200 ms) comes from
// api.StreamingFlushBytesDefault / api.StreamingFlushIntervalDefault
// — keeping them in pkg/api/limits.go means the operator can
// later add a per-cluster override without touching this file.
// writeTimeout is the per-flush deadline installed on the first
// flush via http.ResponseController.SetWriteDeadline; the
// subsequent flushes re-install the deadline relative to "now" so
// the total wall time the connection can stay open is
// flushInterval × N (with N bounded by the upstream duration).
//
// Returns the OUTER writer (the cap-wrapped recorder). The
// Handler then calls proxy.ServeHTTP(w, r) with this writer;
// every Write hits the cap check, the recorder's maybeFlush,
// and the recorder's flush (which calls onFlush).
// setupStreamingWriter installs the per-flush metering + cap-wrap
// pipeline on w. The cap parameter is the ADR-102-resolved response
// body byte cap (plan cap by default; endpoint-rule
// MaxBodyBytesStreaming if a kind=limit edge rule matched the
// request — see decideStreaming at handler.go:~2295). Pre-ADR-102
// the cap was always plan-derived (app.Plan.MaxResponseBodyBytes
// hardcoded below), so this signature change is the D4 wire-up
// point.
func (h *Handler) setupStreamingWriter(w http.ResponseWriter, rec *statusRecorder, app App, target Target, cap int64, writeTimeout time.Duration) http.ResponseWriter {
	var lastReported int64
	onFlush := func(cumulative int64) {
		delta := cumulative - lastReported
		lastReported = cumulative
		if delta <= 0 || rec.isPlatformResponse() {
			return
		}
		if h.egressSink != nil && target.InstanceID != "" {
			h.egressSink.RecordResponseBytes(target.InstanceID, delta)
		}
		if h.metrics != nil && app.ID != "" {
			h.metrics.ObserveResponseBytes(app.ID, string(app.Plan), delta)
		}
		if h.metrics != nil {
			h.metrics.ObserveStreamFlush(app.ID, string(app.Plan))
		}
	}

	// Flush the original client writer. Here w is commonly rec itself (or an
	// outer cache writer that wraps rec); installing w as rec's downstream
	// flusher creates a recursive Flush cycle and eventually OOM-kills the
	// gateway on the first response body.
	flusher, _ := rec.ResponseWriter.(http.Flusher)
	if flusher == nil {
		// The wrapped writer isn't an http.Flusher. The buffered
		// path stays; we still install the onFlush hook so the
		// recorder tracks Bytes for the once-per-response
		// recordEgress call. (This branch is reachable in unit
		// tests where httptest.NewRecorder doesn't implement
		// Flusher; production uses http.ResponseWriter from
		// net/http.Server which always does.)
		rec.installFlushHook(nil, onFlush, 0, 0, 0)
		return w
	}
	rec.installFlushHook(flusher, onFlush, api.StreamingFlushBytesDefault, api.StreamingFlushIntervalDefault, writeTimeout)

	// Wrap with MaxBytesWriter so a streaming app that exceeds
	// its plan's response body cap (Free 25 MB, Hobby 100 MB,
	// etc.) gets a 413 problem+json instead of a stdlib-default
	// 502. The onCap callback fires once per request — the
	// MaxBytesWriter goroutine detects the cap, signals the
	// response goroutine via the closed channel, the response
	// goroutine writes the 413 problem+json and disables
	// further writes via the capWriter.disabled flag.
	cw := &capWriter{
		ResponseWriter: w,
		cap:            cap,
		headResponse:   rec.request != nil && rec.request.Method == http.MethodHead,
		onCap: func() {
			api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeStreamingNotAvailable,
				"streaming response exceeded plan cap",
				fmt.Sprintf("app %s on plan %s is capped at %d bytes per response", app.ID, app.Plan, cap)))
		},
		disabled: &atomic.Bool{},
	}
	// Issue #995 Phase 4 / ADR-121: emit the response-body warn
	// counter on threshold crossings (same shape as the buffered
	// path; the streaming surface uses the same metric family).
	if h.metrics != nil {
		cw.onWarn = func(bucket string) {
			h.metrics.ObserveResponseBodyWarn(app.ID, bucket == "near_threshold", bucket == "exceeded")
			h.logBodyCapWarnOnce(app.ID, bucket, cw.written, cap)
		}
	}
	return cw
}

// setupBufferedCapWriter wraps w with a capWriter that enforces the
// per-plan MaxResponseBodyBytes cap on the BUFFERED reverse-proxy
// path (issue #995 Phase 2 / ADR-121). Distinct from
// setupStreamingWriter: this helper doesn't install the
// per-flush metering hooks (the buffered path doesn't flush
// incrementally) and emits the response_too_large problem code
// instead of streaming_not_available so the buffered-cap surface
// has its own stable error contract.
//
// The companion upstream guard (io.LimitReader wrap on the
// upstream's response body) is installed by defaultProxy's
// ModifyResponse hook. The cap is threaded through h.proxyFor
// (signature changed in #996 review-fix cycle to take cap int64)
// so the upstream LimitReader fires at cap+1 bytes. Issue #995
// Phase 2 / ADR-121.
func (h *Handler) setupBufferedCapWriter(w http.ResponseWriter, method string, app App, cap int64) http.ResponseWriter {
	if cap <= 0 {
		return w
	}
	cw := &capWriter{
		ResponseWriter: w,
		cap:            cap,
		headResponse:   method == http.MethodHead,
		onCap: func() {
			api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeResponseTooLarge,
				"response exceeded plan cap",
				fmt.Sprintf("app %s on plan %s is capped at %d bytes per response", app.ID, app.Plan, cap)))
		},
		disabled: &atomic.Bool{},
	}
	// Issue #995 Phase 4 / ADR-121: emit the response-body warn
	// counter on threshold crossings. The bucket label matches
	// the metrics contract (near_threshold|exceeded).
	if h.metrics != nil {
		cw.onWarn = func(bucket string) {
			h.metrics.ObserveResponseBodyWarn(app.ID, bucket == "near_threshold", bucket == "exceeded")
			h.logBodyCapWarnOnce(app.ID, bucket, cw.written, cap)
		}
	}
	return cw
}

// capWriter is a thin http.ResponseWriter wrapper that enforces
// a per-response body byte cap. On cap-exceeded Write returns an
// error and fires onCap (which writes a problem+json to the
// ORIGINAL writer before this wrapper was installed, so the
// problem lands on the wire even though the wrapped Write is
// blocked). After onCap fires, the disabled flag prevents
// subsequent Writes from consuming bytes.
//
// This is a separate type from http.MaxBytesWriter because the
// stdlib one writes a 502 directly to the underlying writer with
// no opportunity to inject our 413 problem+json shape.
type capWriter struct {
	http.ResponseWriter
	cap      int64
	written  int64
	onCap    func()
	disabled *atomic.Bool
	// committed is set once the status line has been passed on. After
	// that a problem document can no longer replace the response: written
	// into the body it was appended to the customer's payload, which then
	// ended cleanly under the committed 200 (Hunt 11 H11-36). onCap only
	// runs while the response is uncommitted; afterwards Write returns
	// errResponseCapExceeded and the caller aborts the stream.
	committed bool
	// HEAD's Content-Length describes the representation a GET would return,
	// not bytes in this response, so it cannot trigger the body-size guard.
	headResponse bool
	// onWarn fires at 80% / 95% of cap and on exceeded (issue
	// #995 Phase 4 / ADR-121). bucket is the closed-set label
	// the caller passes to the metrics counter: ∈
	// {"near_threshold", "exceeded"}. CAS-guarded to fire
	// exactly once per threshold per request.
	near80   atomic.Bool
	near95   atomic.Bool
	exceeded atomic.Bool
	onWarn   func(bucket string)
}

// Unwrap preserves server duplex and deadline controls through the body cap.
func (c *capWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// ProblemHTMLRequest preserves browser error negotiation through the body
// cap wrapper. Most cap failures write through the original writer, but this
// forwarding keeps the wrapper safe for any future platform error path.
func (c *capWriter) ProblemHTMLRequest() *http.Request {
	if c == nil {
		return nil
	}
	if provider, ok := c.ResponseWriter.(interface{ ProblemHTMLRequest() *http.Request }); ok {
		return provider.ProblemHTMLRequest()
	}
	return nil
}

func (c *capWriter) Write(b []byte) (int, error) {
	if c.disabled.Load() {
		return 0, errResponseCapExceeded
	}
	if c.written+int64(len(b)) > c.cap {
		// Fire once; idempotent under concurrent writes thanks
		// to disabled CAS. A committed response cannot become a
		// problem document any more (see committed).
		if c.disabled.CompareAndSwap(false, true) {
			if !c.committed && c.onCap != nil {
				c.onCap()
			} else if c.committed {
				markResponseTruncated(c.ResponseWriter)
			}
		}
		if c.exceeded.CompareAndSwap(false, true) && c.onWarn != nil {
			c.onWarn("exceeded")
		}
		return 0, errResponseCapExceeded
	}
	// Pre-Write warn-on-approach hook (issue #995 Phase 4 /
	// ADR-121): fire once at 95% of cap, once at 80% (95%
	// takes priority if the same Write crosses both — the
	// higher threshold is the more urgent signal). The
	// thresholds are computed against c.written (bytes already
	// written) + len(b) (about-to-be-written) so the boundary
	// check matches the over-cap check above. The two
	// thresholds are independent CAS guards — both fire when
	// the same Write crosses both boundaries, and neither
	// short-circuits the other.
	if c.onWarn != nil && c.cap > 0 {
		wouldWrite := c.written + int64(len(b))
		if wouldWrite >= c.cap*95/100 {
			if c.near95.CompareAndSwap(false, true) {
				c.onWarn("near_threshold")
			}
		}
		if wouldWrite >= c.cap*80/100 {
			if c.near80.CompareAndSwap(false, true) {
				c.onWarn("near_threshold")
			}
		}
	}
	c.committed = true
	n, err := c.ResponseWriter.Write(b)
	if n > 0 {
		c.written += int64(n)
	}
	return n, err
}

// errResponseCapExceeded is what capWriter.Write returns once the body cap
// fired. It wraps http.ErrHandlerTimeout, which earlier callers matched.
var errResponseCapExceeded = fmt.Errorf("gateway: response exceeded its body cap: %w", http.ErrHandlerTimeout)

// WriteHeader rejects an announced oversized body before its status and
// headers reach the client. Bodyless responses are exempt: in particular,
// Content-Length on HEAD and 304 describes representation metadata.
func (c *capWriter) WriteHeader(statusCode int) {
	if c.disabled.Load() {
		// The cap already fired; refuse to acknowledge further
		// status codes so the problem+json onCap result is the
		// only thing on the wire.
		return
	}
	// Production-us hunt #4 (H4-67): a response that announces a body
	// larger than the cap used to go out as a 2xx with the full
	// Content-Length and then stop mid-body, which a client sees only as a
	// truncated transfer. Refuse it before the headers are written.
	if c.cap > 0 && !c.headResponse && statusCode >= http.StatusOK &&
		statusCode != http.StatusNoContent && statusCode != http.StatusNotModified {
		if n, err := strconv.ParseInt(c.Header().Get("Content-Length"), 10, 64); err == nil && n > c.cap {
			if c.disabled.CompareAndSwap(false, true) {
				for _, k := range []string{"Content-Length", "Content-Encoding", "Content-Range", "Etag", "Last-Modified", "Accept-Ranges"} {
					c.Header().Del(k)
				}
				if c.onCap != nil {
					c.onCap()
				}
				if c.exceeded.CompareAndSwap(false, true) && c.onWarn != nil {
					c.onWarn("exceeded")
				}
			}
			return
		}
	}
	if statusCode >= http.StatusOK {
		c.committed = true
	}
	c.ResponseWriter.WriteHeader(statusCode)
}

// Flush is forwarded so a streaming upstream calling Flush
// directly on the cap-wrapped writer still triggers the
// recorder's flush logic. The cap check happens in Write, not
// Flush, so a Flush that hasn't been preceded by a new Write is
// a no-op for the cap.
func (c *capWriter) Flush() {
	if c.disabled.Load() {
		return
	}
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// WithEgressSink installs the per-instance HTTP response byte ring
// buffer (pkg/gateway/egresssink). ADR-046 (per-instance egress
// metering, telemetry only) wires this once at gatewayd-internal boot from
// cmd/gatewayd-internal/main.go. nil-safe: passing nil clears the sink;
// ServeHTTP short-circuits the record path the moment it sees
// h.egressSink == nil, so unit tests don't have to install one.
//
// Mutates the receiver in place; the returned *Handler is the same
// pointer, provided for fluent chaining. Discarding the return
// value (statement-form `h.WithEgressSink(...)`) is correct.
func (h *Handler) WithEgressSink(sink *egresssink.EgressSink) *Handler {
	h.egressSink = sink
	return h
}

// WithInFlightTracker installs the per-request WaitGroup-backed
// drain tracker (pkg/gateway/drain) the gateway's graceful
// shutdown uses to bound the listener exit by known in-flight
// request goroutines, not a hard wall-clock deadline (issue
// #587 / PR-A). nil-safe: passing nil disables drain tracking,
// matching the pre-PR-A behaviour; the production path installs
// a single tracker shared with the control mux + InternalReverseProxy
// + TraceHandler so the drain WaitGroup covers every ServeHTTP
// surface in the daemon.
//
// Must be called BEFORE the listener starts accepting traffic.
// The daemons call it once in main() after the tracker is
// constructed and before servers.Serve is invoked.
//
// Mutates the receiver in place; the returned *Handler is the same
// pointer, provided for fluent chaining. Discarding the return
// value (statement-form `h.WithInFlightTracker(...)`) is correct.
func (h *Handler) WithInFlightTracker(tracker *drain.Tracker) *Handler {
	h.drain = tracker
	return h
}

// serveHTTPWithDrain is the per-request drain Begin/Done pair.
// nil-safe: returns a no-op closure when h.drain is nil so the
// call site stays a single line. The deferred closure fires on
// every return path of ServeHTTP, including the early-out problem
// writes, so a request that 4xx/5xx immediately still drains
// cleanly. Label is fixed at "http" for the per-request path; the
// raw-stream Upgrade hijacker (pkg/gateway/forwardproxy.go:830)
// uses Begin("upgrade") directly so the conn-scoped pump
// goroutine can hold its own Done closure past ServeHTTP return.
func (h *Handler) serveHTTPWithDrain() func() {
	if h.drain == nil {
		return func() {}
	}
	return h.drain.Begin("http")
}

// SetWakeGateHook installs a callback that wakes the queue-depth gauge each
// time WakeGate mutates an entry, and hands the wake-queue histogram to the
// gate so Wait can observe per-caller wait duration. Called by main once the
// metrics bundle exists.
func (h *Handler) SetWakeGateHook() {
	h.gate.onChange = func(appID, accountID string, depth int) {
		if h.metrics != nil {
			h.metrics.SetQueueDepth(appID, accountID, depth)
		}
	}
	h.gate.onPlanChange = func(appID, plan string, depth int) {
		if h.metrics != nil {
			h.metrics.SetWakeQueueDepth(appID, plan, depth)
		}
	}
	h.gate.SetMetrics(h.metrics)
}

// SetTopNSample installs the per-request bump callback for the
// gateway-side top-N sampler (issue #300). Called by main once
// the sampler is constructed. The Handler stores the callback
// and invokes it from observe() on every non-sentinel app id;
// nil = no-op (unit-test seam).
//
// The callback signature is func(appID string) so pkg/gateway
// stays free of any dependency on pkg/wire or the local
// cmd/gatewayd-internal/topAccountSet — same decoupling pattern as
// SetWakeGateHook above.
func (h *Handler) SetTopNSample(sample func(appID string)) {
	h.topNSample = sample
}

// WithRequestTelemetryRecorder (ADR-127) wires the in-process
// request-telemetry recorder (pkg/gateway/request_telemetry.go)
// into the Handler. Call once at daemon boot from
// cmd/gatewayd-internal/main.go alongside SetTopNSample. nil
// disables the data plane (every observe call no-ops the enqueue
// step — the same posture as the unit-test seam).
func (h *Handler) WithRequestTelemetryRecorder(r *requestTelemetryRecorder) {
	h.requestTelemetry = r
}

// WithRequestIDJournalWriter installs the synchronous durable index writer.
// For debugger-enabled plans, ServeHTTP calls it after app resolution and
// fails closed before guest work if the write cannot be confirmed.
func (h *Handler) WithRequestIDJournalWriter(writer RequestIDJournalWriter) {
	h.requestIDJournal = writer
}

// WithUsageOutbox enables the durable financial fact independently of debug
// telemetry. It must be opened before the gateway accepts requests.
func (h *Handler) WithUsageOutbox(q *usageoutbox.Outbox) { h.usageOutbox = q }

// WithAPIMonetization installs the API monetization release gate
// (ADR-20261018090210), read per request. Off, the gateway enforces no
// consumer plan, spend cap or overdue hold, does not hold responses for
// their usage (ADR-1505) and passes Gregale-Usage through untouched.
func (h *Handler) WithAPIMonetization(enabled func() bool) *Handler {
	h.apiMonetization = enabled
	return h
}

func (h *Handler) apiMonetizationEnabled() bool {
	return h.apiMonetization != nil && h.apiMonetization()
}

// WithAPIMonetizationFlags installs the api_monetization platform flag
// (ADR-20261020170649), which releases monetization to the accounts it admits
// while the runtime switch is off.
func (h *Handler) WithAPIMonetizationFlags(flags *platformflags.Set) *Handler {
	h.apiMonetizationFlags = flags
	return h
}

// APIMonetizationEnabledFor reports whether monetization applies to an
// account's traffic: released to every account, or to this one by the flag.
// The flag is decided by account only, so plan rules never match.
func (h *Handler) APIMonetizationEnabledFor(accountID string) bool {
	return h.apiMonetizationEnabled() ||
		h.apiMonetizationFlags.Enabled(platformflags.APIMonetization, platformflags.Subject{AccountID: accountID})
}

// WithRequestAudit enables exact completed-request evidence in the fsynced
// usage envelope. Enable only after apid supports the audit receipt field.
func (h *Handler) WithRequestAudit(enabled bool) { h.requestAuditEnabled = enabled }

// WithAPIDiscovery records bounded route candidates without enabling exact
// request audit. The operator flag is off by default pending path review.
func (h *Handler) WithAPIDiscovery(enabled bool) { h.apiDiscoveryEnabled = enabled }

// Metrics exposes the Prometheus bundle (used by the control listener to mount
// /metrics). May be nil if NewHandler was used and nothing initialized one.
func (h *Handler) Metrics() *Metrics { return h.metrics }

// Limiter exposes the per-app rate limiter so callers (SIGHUP handler,
// admin endpoints) can forget buckets. Mostly an M5 hook: when apid starts
// pushing plan changes via Postgres + LISTEN, the gateway's reload path
// calls ForgetAll() on this limiter.
func (h *Handler) Limiter() *Limiter { return h.limiter }

// AccountLimiter exposes the per-account rate limiter (ADR-040 / issue #292).
// Same SIGHUP contract as Limiter — the gateway's reload path calls
// ForgetAll() on both limiters. Test seam: WithAccountLimiter installs a
// noop for load tests that need to bypass the account bucket.
func (h *Handler) AccountLimiter() *Limiter { return h.accountLimiter }

// writeWebSocketNotAllowed short-circuits the upgrade path with a
// deterministic 501 + x-faas-error-reason: websocket_not_on_plan
// when the inbound request is an upgrade but the platform can't
// service it (issue #707). Two trigger paths:
//   - app.WebSocketEnabled is false (Hobby+ customer who PATCHed
//     the flag off).
//   - h.rawByNode is nil (raw forwarder not wired — test fixtures
//     OR the FAAS_GATEWAY_RAW_STREAM_ENABLED=false follow-up).
//
// The previous fall-through to proxyByNode stripped Connection +
// Upgrade as hop-by-hop (RFC 7230 §6.1) and returned 502 from the
// upstream — a confusing failure shape that retried the WS
// handshake in an infinite loop.
//
// The response is a stable RFC 7807 problem document with
// code=plan_websocket_not_allowed; the x-faas-error-reason header
// carries the same code for the WS-client-retry path (clients
// read headers, not the problem body). The 501 status is the
// canonical "feature not enabled on this deployment" code (the
// WS protocol allows clients to back off; 502 doesn't).
func (h *Handler) writeWebSocketNotAllowed(w http.ResponseWriter, appID string, forwarderMissing bool) {
	w.Header().Set("X-Faas-Error-Reason", "websocket_not_on_plan")
	w.Header().Set("Content-Type", "application/problem+json")
	detail := "This app has WebSocket / Upgrade traffic disabled."
	if forwarderMissing {
		detail = "This deployment has the WebSocket / Upgrade-traffic raw-bytes bridge disabled."
	}
	body := fmt.Sprintf(`{"type":"`+docsTypeBase+`/plan_websocket_not_allowed","title":"WebSocket not enabled on this app or plan","status":501,"detail":%q,"code":"plan_websocket_not_allowed","app_id":%q}`, detail, appID)
	w.WriteHeader(http.StatusNotImplemented)
	_, _ = fmt.Fprint(w, body)
}

// pickForRequest applies the optional session-affinity hint before the normal
// warm-path picker. A stale cookie falls through to the ordinary picker in the
// same request, preserving availability during scale-in and restarts.
func (h *Handler) pickForRequest(app App, preferredInstanceID, versionKey string) PickResult {
	if versionKey != "" {
		if picker, ok := h.backend.(versionAffinityPicker); ok {
			return picker.PickForVersionKey(app.ID, versionKey, preferredInstanceID)
		}
	}
	if preferredInstanceID != "" {
		if picker, ok := h.backend.(affinityPicker); ok {
			pick := picker.PickForInstance(app.ID, preferredInstanceID)
			if pick.OK {
				return pick
			}
		}
	}
	if warmPicker, ok := h.backend.(warmPathPicker); ok {
		return warmPicker.PickWarm(app.ID)
	}
	return PickResult{}
}

func (h *Handler) pickAfterCapacity(app App, preferredInstanceID, versionKey string) PickResult {
	if versionKey != "" {
		if picker, ok := h.backend.(versionAffinityPicker); ok {
			return picker.PickForVersionKey(app.ID, versionKey, preferredInstanceID)
		}
	}
	if preferredInstanceID != "" {
		if picker, ok := h.backend.(affinityPicker); ok {
			if pick := picker.PickForInstance(app.ID, preferredInstanceID); pick.OK {
				return pick
			}
		}
	}
	return h.backend.Pick(app.ID)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.serveMarket(w, r) { //nolint:contextcheck // a charge is stored even after the buyer disconnects.
		return
	}
	if h.oldTabs != nil {
		file := browserFileRequest(r)
		if (file || nextTabRequest(r)) && h.oldTabs.follows(r.Host) {
			if file {
				h.serveOldTabFile(w, r)
			} else {
				h.serveTabRequest(w, r, &oldTabRequest{})
			}
			return
		}
	}
	h.serveRequest(w, r)
}

func (h *Handler) serveRequest(w http.ResponseWriter, r *http.Request) {
	// Outermost: a gRPC caller gets the platform's errors as gRPC statuses;
	// the recorders below still see the HTTP status (grpc_platform_error.go).
	check := h.takeCacheCheck(r)
	w, finishGRPC := wrapGRPCPlatformErrors(w, r)
	defer finishGRPC()
	// One request copy per group of context values below: each WithContext
	// copies the whole *http.Request, and nothing reads r between them.
	r = r.WithContext(withCapacityRefusalMark(withResponseCacheFill(r.Context(), h.responseCache)))
	// These forwarding controls are authored below from the pinned app and
	// streaming decision. A public header cannot turn ordinary HTTP into a
	// detachable response and escape its deadline.
	r.Header.Del("X-Faas-Stream")
	r.Header.Del("X-Faas-Protocol")
	r.Header.Del(trafficdeadline.Header)
	// Only an MCP resource policy that admitted the request sets this.
	r.Header.Del(api.MCPGatewayAuthorizedHeader)
	// Consumer identity and credential headers are the gateway's and vmmd's
	// alone (ADR-20261206150000 §3).
	stripReservedConsumerHeaders(r.Header)
	r.Header.Del(api.MarketSubscriptionHeader)
	r.Header.Del(api.MarketCallHeader)
	// The public edge's nonce for a not-dispatched marker lives in the
	// request context from here on (ADR-20261022184531 step 5).
	r = takeDispatchNonce(r)
	// The compute edge's request for the instance's node, likewise
	// (ADR-20261031105055).
	r = takeEdgePlacement(r)
	// Edge rules, routing and the app all see one path: dot segments
	// resolved and duplicate slashes collapsed (ADR-20261108100000).
	normalizeRequestPath(r)
	servingTokens := r.Header.Values(routeprobe.ServingTokenHeader)
	r.Header.Del(routeprobe.ServingTokenHeader)
	r.Header.Del(routeprobe.ServingRequestHeader)
	browserToken, browserCookie := takePreviewBrowserCookie(r)
	browserRedeem := r.URL.Path == previewaccess.AccessPath
	commentToken, commentCookie := takePlatformCookie(r, previewaccess.CommentCookieName)
	commentPage := isPreviewCommentsPath(r.URL.Path)
	browserTraffic := browserCookie || browserRedeem || commentPage
	if browserTraffic {
		setPreviewBrowserHeaders(w.Header())
	}
	if h.devBridgeAuthorize != nil {
		if problem := h.devBridgeAuthorize(r); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	} else if r.Header.Get("X-Gregale-Dev-Bridge-Session") != "" || r.Header.Get("X-Gregale-Dev-Bridge-Token") != "" || r.Header.Get("X-Gregale-Dev-Session-Context") != "" {
		api.WriteProblem(w, api.NewProblem(503, "dev_bridge_unavailable", "Bridge unavailable", "development routing is not enabled"))
		return
	}
	// Managed realtime is a separate connection owner. Route it before the
	// normal request bookkeeping and drain tracker so a quiet socket does not
	// hold an application request slot or wake/parking lease for its lifetime.
	if h.managedRealtime != nil && strings.HasPrefix(r.URL.Path, realtime.ManagedPathPrefix) {
		if browserCookie {
			api.WriteProblem(w, previewBrowserDenied())
			return
		}
		w.Header().Set(trafficSecurityHeader, trafficSecurityRealtime)
		if h.stampRealtimeHostAccount(w, r) {
			h.managedRealtime.ServeHTTP(w, r)
		}
		return
	}

	// The edge-rule budget is stamped after app resolution, so its timer
	// cancellation must be deferred against the final request context rather
	// than inside stampRequestBudget itself. This keeps cold-start and proxy
	// work alive for the allotted budget while still releasing the timer on
	// every return path.
	defer func() { cancelStampedRequestBudget(r.Context()) }() //nolint:contextcheck // evaluate the rebound request context at handler return.

	// Drain tracker (issue #587 / PR-A): the returned closure fires
	// on every return path below, including the early-out problem
	// writes. nil-safe via serveHTTPWithDrain — unit tests that
	// don't wire WithInFlightTracker pay zero overhead. Place BEFORE
	// statusRecorder creation so even panic-recovered paths keep
	// the drain balanced.
	defer h.serveHTTPWithDrain()()
	// Stream forwarders end SSE and upgraded sessions when shutdown begins.
	r = r.WithContext(drain.WithShutdownNotice(r.Context(), h.drain))

	// Status-class capture (used for metrics + slog). Doesn't buffer the body
	// or alter the headers — strictly observability.
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK, request: r, cacheCheck: check, previewBrowserTraffic: browserTraffic, previewCommentFrame: previewCommentFrame(r, commentCookie)}
	rec.trafficResponseContext = func() context.Context { return r.Context() }
	rec.trafficResponseLongLived = func(code int) bool {
		return (code == http.StatusSwitchingProtocols && isUpgradeRequest(r)) ||
			(code >= http.StatusOK && code < http.StatusBadRequest && isLongLivedForward(r))
	}
	defer rec.stopTrafficResponse()
	w = rec
	// ADR-1505: the commit is armed once a monetized request is about to be
	// forwarded; at exit it completes or aborts the response.
	rec.usage = &usageCommitHolder{rec: rec}
	r = r.WithContext(withUsageCommitHolder(withResponseRecorder(r.Context(), rec), rec.usage))
	defer abortUnrecordedResponse(rec.usage, rec)
	// Semantic request span. The public listener already creates an inbound
	// otelhttp span, but gatewayd-internal also serves the handler directly in
	// split-node and test paths. This child gives the routing, wake, and
	// forwarding work one stable span regardless of how the request arrived.
	// gatewayd-internal uses a plain/private HTTP listener rather than an
	// otelhttp server wrapper. Extract the edge's W3C context at this boundary
	// so request telemetry, the guest hop, and service-proxy dependencies share
	// the public trace ID.
	parentCtx := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	parentCtx = withTrafficDecision(parentCtx, false)
	requestCtx, requestSpan := pkgtrace.StartSpan(parentCtx, "gateway.request",
		attribute.String("http.method", r.Method))
	requestAttrs := collectSpanAttributes(requestSpan)
	// One immutable snapshot of the inbound headers serves both the selector
	// context and the condition match context below; neither modifies it, and
	// nothing between here and NewEdgeRuleMatchContext writes r.Header.
	inboundHeaders := r.Header.Clone()
	requestCtx = withEdgeRuleRequestHeaderSnapshot(requestCtx, inboundHeaders)
	requestCtx = WithEdgeRuleMethodOverride(requestCtx, r)
	// ADR-962: the snapshot rule conditions read. The client IP is only the
	// single trusted forwarded hop; country is looked up lazily.
	trustedIP, trustedIPOK := clientIPFromTrustedXFF(r)
	// ADR-091 amendment 2026-10-28: pin that address before any edge rule
	// runs, so every IP-based gate and the headers stamped for the app read
	// it rather than whatever a kind=headers rule left in X-Forwarded-For.
	requestCtx = withTrustedClientIP(requestCtx, trustedIP, trustedIPOK)
	matchCtx := newEdgeRuleMatchContextWithHeaders(r, inboundHeaders, trustedIP, h.edgeRuleCountryLookup(), h.edgeRuleHits)
	matchCtx.SetASNLookup(h.edgeRuleASNLookup())
	matchCtx.SetBotVerifier(requestCtx, h.botVerifier)
	requestCtx = WithEdgeRuleMatchContext(requestCtx, matchCtx)
	// ADR-965: response-counted throttles charge once the status is known.
	requestCtx, statusHooks := withResponseStatusHooks(requestCtx)
	r = r.WithContext(requestCtx)
	defer func() { //nolint:contextcheck // inspect the final rebound request context, including later admission and lifetime fences.
		decision := trafficDecisionEvidence(r.Context(), rec.status, true)
		requestAttrs.addDecision(decision)
		h.metrics.observeTrafficDecision(decision)
		h.metrics.observeCacheRuleResponse(rec, decision, r.Method)
		if start := rec.cacheWakeRefill; start != nil {
			if r.Method == http.MethodGet && rec.cacheCutoverWoke && decision.cache == "miss" {
				start.target.RequestRuleID = rec.cacheActivityRuleID
				start.target.RequestHost = hostname(r.Host)
			}
			h.startCacheWakeRefill(start)
		}
		h.metrics.observeCacheCutoverResponse(rec, decision)
		statusHooks.run(rec.status)
		requestAttrs.add(attribute.Int("http.status_code", rec.status))
		requestAttrs.flush()
		requestSpan.End()
	}()

	// Stamp the request-received timestamp onto the context so every exit
	// path can measure the SAME elapsed interval (was previously always
	// falling back to time.Now() because WithStartTime was dead code —
	// issue #273 / ADR-042 fixed this so gateway_request_duration_seconds
	// has a real elapsed to record and the slog latency_ms field stops
	// being effectively zero).
	start := time.Now()
	accepted, haveAccepted := StartTimeFromContext(r.Context())
	if haveAccepted && accepted.Before(start) {
		start = accepted
	}
	// TrustedTrafficIngress normally stored this exact start already; adding
	// it again only grew the context chain (and copied the request).
	if !haveAccepted || !start.Equal(accepted) {
		r = r.WithContext(WithStartTime(r.Context(), start)) //nolint:contextcheck // request ctx is the canonical inbound ctx at the HTTP handler boundary.
	}
	// Keep a request-local sink for platform-owned runner execution markers.
	// The forwarder consumes and redacts the headers; observe persists the
	// bounded values with the request telemetry row.
	r = withGuestExecutionEvidence(r, h.apiMonetizationEnabled())
	if call := marketCallFrom(r.Context()); call != nil {
		ownUsageHeader(r)
		call.rec, call.evidence = rec, guestExecutionEvidenceOf(r)
	}

	// Request ID is generated once per request and set on the response BEFORE
	// any error path so even 4xx responses are correlatable. Inbound
	// x-faas-request-id overrides (lets curl/clients supply their own trace).
	rid := r.Header.Get(api.RequestIDHeader)
	mintedRequestID := rid == "" || len(servingTokens) != 0
	if mintedRequestID {
		rid = newRequestID()
	}
	w.Header().Set(api.RequestIDHeader, rid)
	// The response, scheduler RPC metadata, and first-byte event all consume
	// this canonical header/context pair. Generated IDs used to exist only in
	// the response and gateway-private context, leaving cold-wake timelines
	// without the customer-visible correlation handle.
	r.Header.Set(api.RequestIDHeader, rid)
	matchCtx.requestID = rid
	if !isSyntheticInvocation(r.Context()) {
		for name := range r.Header {
			if isPlatformDeliveryHeader(name) {
				delete(r.Header, name)
			}
		}
		// The trigger delivery path is the platform's: a request it did not
		// deliver could post records that look like a broker batch (prod hunt
		// r80). Refused before app lookup, so it never wakes or bills an app.
		if api.IsTriggerDeliveryPath(r.URL.Path) {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
				"Reserved path", "paths under "+api.TriggerDeliveryPathPrefix+" are reserved for Gregale trigger deliveries"))
			return
		}
	}
	// Direct HTTP calls do not have a scheduler invocation row. Give function
	// adapters the same public-safe correlation id returned to the caller,
	// while preserving the durable id already attached to synthetic work.
	if !isSyntheticInvocation(r.Context()) {
		r.Header.Set(api.InvocationIDHeader, rid)
	}
	ridCtx := WithRequestID(r.Context(), rid) //nolint:contextcheck // request ctx is the canonical inbound ctx at the HTTP handler boundary.
	correlation, _ := wire.FromContext(ridCtx)
	correlation.RequestID = rid
	r = r.WithContext(wire.WithContext(ridCtx, correlation))

	host := hostname(r.Host)

	// Issue #463 / ADR-069 / ADR-071 / PR-C §5: split the
	// routing-key hostname into (appHost, sidecarName) via
	// the `--` separator. The appsSuffix strips first so
	// the `--` search bounds itself to the bare
	// app+selector; appHost is the segment back-left of
	// `--` (re-suffixed), sidecarName is the segment
	// back-right. A sidecarName="" branch is the legacy
	// single-app routing — main workload's port. The split
	// runs BEFORE the appsSuffix check so the suffix gate
	// sees the appHost (the inner host), not the full
	// selector hostname.
	appHost, sidecarName := SplitHostSelectorUnder(host, h.appsSuffix, h.selectorSuffixes)
	// Host allowlist suffix check (spec §4.1 wildcard contract). Closes the
	// door on stale DNS records that land on the edge post-TLS by rejecting
	// anything not matching the configured suffix before the cache is touched.
	// Set via NewHandlerWithSuffix or WithAppsSuffix; empty suffix disables
	// the check (the Backend.Lookup table is still authoritative).
	if h.appsSuffix != "" && !strings.HasSuffix(appHost, h.appsSuffix) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound,
			api.CodeNotFound, "No such app",
			fmt.Sprintf("host %q does not match the configured apps suffix", appHost)))
		h.observe(r, rec.status, "", "", false, Target{})
		return
	}

	// ADR-590: resolve source-host readiness before route substitution. Once
	// ready, the ADR-089 route matcher may select another app whose auth,
	// admission and proxy settings apply to the rest of the request.
	var (
		app       App
		lookedApp App
		ok        bool
		lookupErr error
	)
	if h.pinHostTrafficPolicy(w, r, host, appHost) {
		h.observe(r, rec.status, "", "", false, Target{})
		return
	}
	//nolint:contextcheck // request ctx is the canonical inbound ctx at the HTTP handler boundary.
	lookedApp, ok, lookupErr = h.lookupAppPolicy(r, appHost)
	if lookupErr != nil {
		if !handleForwardRequestCancellation(w, r, true) {
			h.writeTrafficPolicyUnavailable(w, r)
		}
		h.observe(r, rec.status, "", "", false, Target{})
		return
	}

	// A pending edge-rule change does not hold this host (ADR-20261101141123):
	// the request runs under the rules this gateway has until its apply, which
	// apid waits for before the change returns.

	// A source host under preparation cannot escape its readiness gate through
	// a route rewrite to another workload or through an edge answer.
	if ok && lookedApp.EnvironmentNotReady {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Environment is not ready", "the stage clone has not published all of its workloads and resources"))
		h.observe(r, rec.status, lookedApp.ID, string(lookedApp.Plan), false, Target{})
		return
	}
	if h.matchAndSubstituteRoute(r, appHost, &app) {
		goto haveApp
	}
	// Substitution can discover an unavailable source claim or target policy
	// after the readiness lookup. That failure also fences the cached source
	// app; it must not become a fallback admission.
	if _, failed := r.Context().Value(hostPolicyLookupFailureKey{}).(error); failed {
		if !handleForwardRequestCancellation(w, r, true) {
			h.writeTrafficPolicyUnavailable(w, r)
		}
		h.observe(r, rec.status, "", "", false, Target{})
		return
	}
	if !ok {
		markTrafficPhase(r.Context(), trafficOwnership)
		// Cloudflare would otherwise keep serving this 404 for a while
		// after the app is created.
		w.Header().Set("Cache-Control", "no-store")
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"No such app", fmt.Sprintf("no app is routed to %q", appHost)))
		h.observe(r, rec.status, "", "", false, Target{})
		return
	}
	app = lookedApp
haveApp:
	// Previews serve unreleased code on guessable hosts; every answer for
	// one, proxied or from the edge, tells search engines not to index it.
	if app.IsPreview {
		w.Header().Set("X-Robots-Tag", previewRobotsTag)
		if mintedRequestID {
			r = r.WithContext(context.WithValue(r.Context(), previewTelemetryRequestIDKey{}, rid)) //nolint:contextcheck // Preserve the gateway-minted ID on the resolved preview request.
		}
	}
	if app.EnvironmentNotReady {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Environment is not ready", "the stage clone has not published all of its workloads and resources"))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	servingProbeApp := ""
	if len(servingTokens) != 0 {
		rec.servingProbe = true
		if !h.authorizeServingProbe(r, app, servingTokens) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Serving proof unavailable", "a valid production probe is required"))
			return
		}
		servingProbeApp = app.ID
		r = r.WithContext(context.WithValue(r.Context(), servingProbeAppKey{}, app.ID))
		markSharedCachePrivate(w.Header())
	}
	browserDigest := ""
	browserGranted := false
	// ADR-732: a request addressed to a production fork never takes the
	// serving path (no wake, no picker, no cache or edge rules).
	if forkRequested(r) {
		if browserTraffic {
			api.WriteProblem(w, previewBrowserDenied())
			return
		}
		if h.refuseDirectRouteApp(w, r, app) {
			h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
			return
		}
		h.serveFork(w, r, app)
		return
	}
	if h.refuseDirectRouteAppEarly(w, r, app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if h.pinAppTrafficPolicy(w, r, &app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if revision := TrafficPolicyRevision(r.Context()); revision != "" {
		rec.trafficPolicyRevision = revision
		requestAttrs.add(attribute.String("gregale.traffic.policy_revision", revision))
	}
	// Edge-rule matching from here on ignores rules another account
	// wrote (OwnedEdgeRules): match_host is free-form, so a foreign rule
	// could otherwise shadow this app's own gates.
	//nolint:contextcheck // same request context, extended with the owner.
	r = r.WithContext(withRateAdmissionEvidence(WithEdgeRuleScope(r.Context(), app)))
	if h.applyTotalDeadline(w, r, app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if trafficFenceOff(h.trafficFenceFlags, app.AccountID) {
		markTrafficFenceOff(r, h.metrics, "public_http")
	}
	if enrollPublicTrafficScopes(w, r, h.trafficRevocations, app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if h.trafficRevocations == nil && app.AccountAbuseHeld {
		api.WriteProblem(w, api.ErrAccountAbuseHold())
		h.observe(r, rec.status, app.ID, "", false, Target{})
		return
	}
	if h.trafficRevocations == nil && (app.AccountStatus == "suspended" || app.AccountStatus == "deleted_pending") {
		api.WriteProblem(w, api.ErrAccountSuspended())
		h.observe(r, rec.status, app.ID, "", false, Target{})
		return
	}
	if h.financialBudgetAdmission != nil {
		if err := h.financialBudgetAdmission(r.Context(), app); err != nil {
			var problem *api.Problem
			if !errors.As(err, &problem) {
				problem = api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Budget admission unavailable", "Retry shortly.")
			}
			api.WriteProblem(w, problem)
			h.observe(r, rec.status, app.ID, "", false, Target{})
			return
		}
	}
	if api.MustLimitsFor(app.Plan).DebugTelemetryEnabled {
		// ADR-634: the request-ID journal is a debugging index; a write it
		// could not make (or queue) never stops the request.
		if err := h.recordRequestIDJournal(r.Context(), app, rid, start); err != nil && h.log != nil {
			h.log.Debug("gateway: request ID journal not recorded", "app_id", app.ID, "err", err)
		}
	}
	if app.SecurityQuarantined {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable,
			api.CodeSecurityPostureBlocked, "App is security quarantined",
			"the live deployment has blocking or unavailable image-scan evidence; remediate the image before serving traffic"))
		h.observe(r, rec.status, app.ID, "", false, Target{})
		return
	}
	// Preserve the customer-facing route identity before any edge rewrite.
	// Declared-route matching is against the public OpenAPI contract, not the
	// internal path a rewrite rule may later produce.
	declaredPath, declaredMethod := r.URL.Path, r.Method
	r = withLifecycleRequestRoute(r, declaredPath, declaredMethod)
	requestAttrs.add(
		attribute.String("app_id", app.ID),
		attribute.String("app_plan", string(app.Plan)),
	)
	triggerClass := ClassifyWakeTrigger(r)
	smokeDeploymentID, deploymentSmoke := h.authorizedDeploymentSmokeTarget(r, app)
	rec.deploymentSmoke = deploymentSmoke
	// ADR-20261122220000: a request carrying a smoke token this gateway does
	// not know (the challenge has not reached it yet, or expired) is refused
	// like an unknown route probe. Serving it from the live deployment would
	// send a verification contract's request, possibly a state-changing one,
	// to the predecessor instead of the candidate. The verifier reads the
	// unproven 503 as gateway-unavailable and retries.
	if !deploymentSmoke && r.Header.Get(apihostingreceipt.PlatformSmokeTokenHeader) != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Deployment smoke not authorized", "the smoke challenge is unknown or expired on this gateway"))
		return
	}
	if deploymentSmoke {
		r = r.WithContext(withDeploymentSmokeCheck(r.Context()))
		expectRuleAnswer(w.Header(), smokeDeploymentID, strings.TrimSpace(r.Header.Get(apihostingreceipt.PlatformSmokeTokenHeader)))
	}
	if !deploymentSmoke && h.metrics != nil {
		r = r.WithContext(withRequestEnvironment(r.Context(), app))
	}
	workloadAdmissionScope := app.Scope
	if app.PinnedDeploymentScope != "" {
		workloadAdmissionScope = app.PinnedDeploymentScope
	}
	// Authenticated candidate verification has its own exact-attempt guard.
	// Ordinary requests are fenced before any edge/cache response can serve.
	if !deploymentSmoke && !h.workloadAdmissionOpen(w, r, app.ID, workloadAdmissionScope) {
		return
	}

	// ADR-847: a route probe pins one live deployment and passes only the
	// platform's own auth gates (amendment 2); it is never combined with the
	// smoke bypass.
	probeDeploymentID, probeToken, routeProbe, probeHeaders := h.authorizedRouteProbe(r, app)
	if deploymentSmoke {
		probeDeploymentID, probeToken, routeProbe = "", "", false
	} else if probeHeaders && !routeProbe {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Route probe not authorized", "the probe challenge is unknown or expired on this gateway"))
		return
	}
	if routeProbe {
		r = r.WithContext(withRouteProbe(r.Context(), probeDeploymentID, probeToken, h.routeProbeUnbilled(app, probeDeploymentID, probeToken)))
		if mintedRequestID && h.captureComparisonProbe(r, app, probeDeploymentID, probeToken) {
			r = r.WithContext(context.WithValue(r.Context(), comparisonProbeResponseKey{}, &comparisonProbeObservation{path: r.URL.EscapedPath()}))
		}
	}
	if !deploymentSmoke && !routeProbe && h.refuseDirectRouteApp(w, r, app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// Preserve the bounded classification across the gateway → schedd gRPC
	// boundary. The scheduler includes it in wake.boot_started metadata.
	fields, _ := wire.FromContext(r.Context())
	fields.TriggerClass = string(triggerClass)
	r = r.WithContext(wire.WithContext(r.Context(), fields))
	// Wake-tier transparency is useful on every response, including auth,
	// rate-limit, redirect, and cached responses that return before the wake
	// gate. The later wake path replaces this hot default after admission.
	w.Header().Set(canonicalWakeHeader, wire.HotWakeValue)
	// ADR-127: stamp account_id + app_id onto the request context
	// so the recorder can build a row at Handler.observe without
	// observe's signature changing. nil-safe on accountID (the
	// gateway can't resolve an account for an app that was
	// substituted by an edge rule without an owner — those rows
	// are pre-picker and observe drops them).
	if h.requestTelemetry != nil || h.usageOutbox != nil {
		var accountUUID, appUUID uuid.UUID
		if app.AccountID != "" {
			if u, err := uuid.Parse(app.AccountID); err == nil {
				accountUUID = u
			} else if h.log != nil {
				// Malformed account UUID is a backend bug — the
				// recorder drops the row silently when the parse
				// fails, so the only observable symptom is an
				// empty telemetry table for the affected app.
				// Warn so operators see the data plane is
				// running but missing rows for this app.
				h.log.Warn("request_telemetry: app.AccountID is not a valid UUID; row will be dropped",
					"app_id", app.ID, "host", r.Host, "account_id_raw", app.AccountID)
			}
		}
		if app.ID != "" {
			if u, err := uuid.Parse(app.ID); err == nil {
				appUUID = u
			} else if h.log != nil {
				h.log.Warn("request_telemetry: app.ID is not a valid UUID; row will be dropped",
					"host", r.Host, "app_id_raw", app.ID)
			}
		}
		r = withAppAndAccount(r, accountUUID, appUUID)
		if app.TracingEnabled {
			r = withExactRequestTelemetry(r)
		}
		if h.APIMonetizationEnabledFor(app.AccountID) {
			ownUsageHeader(r)
		}
	}
	if h.requestAuditEnabled {
		// Snapshot the public gateway's single verified XFF value before
		// customer header rules or proxy handling can mutate r.Header.
		if ip, ok := clientIPFromTrustedXFF(r); ok {
			r = withAuditSourceIP(r, ip.String())
		}
	}
	if h.applyPreAuthRateLimit(w, r, rec, app, deploymentSmoke) {
		return
	}
	if browserRedeem {
		if sidecarName != "" || !ok || lookedApp.ID != app.ID || lookedApp.PinnedDeploymentID != app.PinnedDeploymentID {
			api.WriteProblem(w, previewBrowserDenied())
		} else {
			h.redeemPreviewBrowserAccess(w, r, app)
		}
		return
	}
	if commentPage {
		if sidecarName != "" || !ok || lookedApp.ID != app.ID || lookedApp.PinnedDeploymentID != app.PinnedDeploymentID {
			api.WriteProblem(w, api.ErrPreviewCommentLinkInvalid())
		} else {
			h.servePreviewComments(w, r, app, commentToken)
		}
		return
	}
	if browserCookie {
		if !ok || lookedApp.ID != app.ID || lookedApp.PinnedDeploymentID != app.PinnedDeploymentID || sidecarName != "" ||
			(r.Method != http.MethodGet && r.Method != http.MethodHead) || isUpgradeRequest(r) {
			api.WriteProblem(w, previewBrowserDenied())
			return
		}
		browserDigest = previewaccess.TokenDigest(browserToken)
		if _, browserGranted = h.checkPreviewBrowserGrant(w, r, app, browserDigest); !browserGranted {
			return
		}
	}
	if app.PreAuthRateLimit != nil && app.PreAuthRateLimit.Mode == api.PreAuthRateLimitObserve {
		defer func() { h.recordPreAuthShadowResult(r, rec.status) }()
	}
	// ADR-120: resolve end-customer identity before edge rewrite, body
	// buffering, customer rule throttling, or wake work. The optional source
	// limit above is deliberately earlier so a burst can avoid credential
	// lookup work. This keeps invalid credentials from
	// consuming downstream resources and makes the same stable consumer ID
	// available to later rate-limit and metering stages.
	markTrafficPhase(r.Context(), trafficAuthentication)
	if !marketAdmits(r, app) && !h.enforceConsumerAuth(w, r, rec, app) {
		return
	}
	// A verified tenant-surface route is an authoritative customer identity
	// for requests without a consumer key. The financial ledger keeps these
	// separate from linked-consumer usage so neither path is counted twice.
	if app.RoutedSurfaceID != "" && app.PlatformTenantID != "" && authenticatedFrom(r.Context()).ConsumerID == "" {
		authenticated := authenticatedFrom(r.Context())
		authenticated.PlatformTenantID = app.PlatformTenantID
		authenticated.PlatformTenantSurfaceID = app.RoutedSurfaceID
		*r = *r.WithContext(withAuthenticated(r.Context(), authenticated))
	}
	// M1 wake hygiene: answer static browser/crawler paths directly at the
	// edge. This runs after the app-level consumer gate and before edge-rule,
	// operator-auth, limiter, or wake work, so these paths cannot create an
	// instance or accrue resident usage while an app is parked.
	if h.serveEdgeAnswer(w, r, app) {
		return
	}
	// Derive the per-request route label and stash it
	// on the request context so Handler.observe can read it on
	// the single exit funnel. Declared templates take precedence; common
	// identifier shapes are inferred from the original public path before
	// edge rewriting. The routeLabelSet bounds each app to 50 distinct
	// Prometheus route labels plus the __route_other__ overflow
	// bucket. The label is empty when the app is not opted in
	// (route metrics are disabled) — Handler.observe short-circuits
	// the per-route emission on "". Request telemetry uses the same bounded
	// route set whether or not the app opted into those series: route health,
	// production monitoring and route removal read it (ADR-20261028110044
	// amendment 4).
	routeLabel := ""
	set := h.routeSetFor(app.ID, app.RouteMetricsEnabled && h.routeMetricsEnabled)
	telemetryRouteSet := h.routeSetFor(app.ID, h.requestTelemetry != nil)
	// Consumer- and tenant-surface-attributed traffic always carries a
	// bounded billing route so rate cards can weight routes (ADR-952,
	// ADR-1310); consumer and surface attribution ran above. A JWT rule can
	// attribute a tenant only after edge rewrites, so with tenant JWT
	// resolution armed the original path's label waits as a candidate.
	auth := authenticatedFrom(r.Context())
	billingAttributed := auth.ConsumerID != "" || auth.PlatformTenantSurfaceID != ""
	jwtTenantPossible := !billingAttributed && h.platformTenantExternalRefResolver != nil
	routeCarrier := ObservedRouteCarrierFrom(r.Context())
	if set != nil || telemetryRouteSet != nil || h.requestAuditEnabled || h.apiDiscoveryEnabled || billingAttributed || jwtTenantPossible || routeCarrier != nil {
		path := inferredObservedPath(r.URL.Path)
		declared := false
		if resolver, ok := h.declaredRoutes.(ObservedRouteResolver); ok {
			if template, matched, err := resolver.ResolveObservedRoute(r.Context(), app, r.URL.Path, r.Method); err == nil && matched {
				path, declared = template, true
			}
		}
		preLabel := observedRouteLabel(r.Method, path)
		routeCarrier.set(preLabel)
		if h.requestAuditEnabled || h.apiDiscoveryEnabled {
			r = withAuditRoute(r, preLabel)
		}
		if billingAttributed {
			r = withBillingRoute(r, h.billingRouteSetFor(app.ID).admit(preLabel))
			r = withPlanRoute(r, preLabel)
		} else {
			if jwtTenantPossible {
				r = withBillingRouteCandidate(r, preLabel)
			}
			// An MCP OAuth caller becomes a consumer only in the JWT rule,
			// after edge rewrites; keep the original path's label for it.
			r = withUnattributedRoute(r, preLabel)
		}
		// A route earns one of the app's bounded labels only once the app
		// answers it (ADR-20261026143210): until then the label is pending
		// and Handler.observe resolves it from the response.
		labelRoute := preLabel
		if !routeLabelMethodAllowed(r.Method) {
			labelRoute = otherRouteLabel
		}
		pin := h.routeLabelPin(r.Context(), app, labelRoute)
		pendingSet := set
		if pendingSet == nil {
			pendingSet = telemetryRouteSet
		}
		if h.requestTelemetry != nil {
			telemetryRoute := otherRouteLabel
			if telemetryRouteSet != nil {
				telemetryRoute = telemetryRouteSet.labelWithPin(labelRoute, declared, pin)
			}
			r = withRequestTelemetryRoute(r, telemetryRoute)
		}
		if set != nil {
			// The histogram classes are pre-instantiated when
			// Handler.observe first emits the route under the
			// gateway's series budget (ADR-20261024154324).
			routeLabel = set.labelWithPin(labelRoute, declared, pin)
			r = withRouteLabel(r, routeLabel)
		}
		if pendingSet != nil {
			if _, admitted := pendingSet.lookup(labelRoute); !admitted {
				r = withPendingRouteLabel(r, labelRoute, pendingSet, set != nil)
			}
		}
	}

	// Issue #561 / ADR-089 PR 4 — apply the per-host
	// kind=redirect / kind=rewrite / kind=headers edge rules
	// against the (possibly substituted) App context. Runs AFTER
	// route substitution + Lookup so the same-account check sees
	// the right AccountID. nil-safe: all three helpers short-
	// circuit when h.edgeRules is nil (PR 3 behaviour preserved
	// for unit tests + the e2e harness).
	//
	// Order (spec §4.1.2): redirect first (short-circuits BEFORE
	// rewrite/headers so a redirect doesn't leak a rewritten path
	// or stamped header), then rewrite (mutates r.URL.Path so
	// the proxy leg sees the new path), then headers (mutates
	// r.Header + installs a response-side hook on `rec`). A
	// redirect with `Content-Type` set by a same-host headers
	// rule would leak the header; the order prevents this.
	//
	// ADR-091 amendment — the two maintenance gates fire BEFORE
	// the rewrite/redirect/headers triple and BEFORE the auth chain
	// (the same coarse-then-fine-grained posture documented at
	// §4.1.2.0 + §4.1.2.13). Coarse gate (apps.maintenance_mode)
	// beats fine-grained (kind=maintenance) per the D4 ordering
	// table — a customer who flipped the whole app should never see
	// a per-route 503 from a different Problem.code, because that
	// would leak the existence of the fine-grained rule.
	//
	// ADR-20261022083601: AI crawler traffic is counted before any gate,
	// so the edge-protection summary shows it whether or not a rule then
	// blocks it.
	if crawler, ok := api.ClaimedAICrawler(r.Header.Get("User-Agent")); ok {
		h.metrics.ObserveAICrawlerRequest(app.ID, crawler.Name)
	}
	// ADR-20261022083601 amendment 1: the AI crawler condition fields read
	// as absent for an account the edge_ai_crawlers flag leaves out. Set
	// here, once the app is known and before the first edge gate.
	if m := edgeRuleMatchContextFrom(r.Context()); m != nil {
		m.aiCrawlersUnreleased = !h.edgeFeatureReleased(platformflags.EdgeAICrawlers, app)
	}
	// ADR-091 amendment (2026-10-26): a host whose rules can be neither read
	// nor served from the last-known set is refused here, once, before any
	// rule kind runs. The kinds below would each treat the failed read as no
	// rule (only kind=jwt failed closed), so the refusal no longer depends on
	// the JWT gate running after the IP, geo and maintenance gates.
	if h.applyEdgePolicyAvailability(w, r) {
		h.metrics.ObserveEdgeRejection(app.ID, "policy_unavailable", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// ADR-20261022105846: a client a rule's penalty box holds is refused
	// before any other gate.
	if h.applyEdgePenaltyBox(w, r, app, deploymentSmoke) {
		h.metrics.ObserveEdgeRejection(app.ID, "penalty", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if h.applyAppsMaintenanceMode(w, r, app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if h.applyEdgeRuleMaintenance(w, r, app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// ADR-831 amendment 17: a challenge solution is the gateway's own request.
	// It skips the redirect, rewrite and declared-route gates, which would
	// move or refuse it and leave a visitor unable to pass; it still meets
	// the IP and geo gates before it is checked.
	challengeSolve := h.challengeSolveRequest(r, app)
	if !challengeSolve && h.matchAndApplyRedirect(w, r, app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if !challengeSolve {
		h.matchAndApplyRewrite(r, app)
	}
	h.applyEdgeRuleHeaders(w, r, app, rec)
	// Resolve affinity after request-header rules so the picker, cache and
	// forwarded header all use the same key. A configured browser cookie is
	// only used when no explicit (or rule-authored) version header is present.
	versionKey, versionKeyOutcome := versionAffinityKeyFromPublicRequest(r, app.VersionAffinityCookie)
	managedVersionToken := ""
	if app.VersionAffinityManagedCookie && app.VersionAffinityCookie == "" {
		versionKey, versionKeyOutcome, managedVersionToken = versionAffinityKeyFromManagedRequest(r)
		r = withManagedVersionCookieProtection(r)
	}
	if h.metrics != nil {
		h.metrics.ObserveVersionAffinityKey(versionAffinitySurfacePublic, versionKeyOutcome)
	}
	versionDeploymentID := ""
	if !deploymentSmoke && h.publicRoutingPolicy == nil {
		versionDeploymentID = versionAffinityDeploymentForRequest(h.backend, app.ID, r)
		if versionDeploymentID != "" {
			r = r.WithContext(withVersionAffinityDeployment(r.Context(), versionDeploymentID))
		}
	} else if deploymentSmoke {
		// Authenticated smoke traffic is explicitly pinned by deployment id;
		// a customer rollout key must not participate in its picker retries.
		versionKey = ""
	}
	// Issue #561 / ADR-091 PR 5 — apply kind=cors preflight AFTER
	// rewrite (so a rewritten path is matched against CORS rules)
	// and AFTER headers (so request-side header ops don't shadow
	// the preflight's Allow-* headers). CORS preflight short-
	// circuits with 204 + Access-Control-Allow-* headers; the
	// caller MUST `return` to skip the auth gates.
	if h.applyEdgeRuleCORS(w, r, app, rec) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// Only-allow-declared-routes gate. This is intentionally before JWT/IP/
	// auth/rate-limit and, critically, before the wake gate below. A request to
	// an undeclared path is answered by the gateway and cannot create app work.
	markTrafficPhase(r.Context(), trafficValidation)
	if !challengeSolve && h.enforceDeclaredRoute(w, r, app, declaredPath, declaredMethod) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	markTrafficPhase(r.Context(), trafficAuthentication)
	// Issue #561 / ADR-091 PR 5 — the network-level gates (ingress
	// allowlist, internal_only, kind=ip, kind=geo) run first, then kind=jwt,
	// all AFTER rewrite/headers (so a rewritten path is the one being
	// filtered / auth'd) and BEFORE require_authn / public_auth. ADR-091 D4
	// makes kind=ip the cheap deny before auth: a request from a denied
	// address or country must not cost a token parse, a JWKS fetch, or a
	// JWT audit row first. Each helper writes the deny response + audit +
	// metric on its own; caller MUST `return`.
	//
	// ADR-118: per-app ingress IP allowlist runs BEFORE applyEdgeRuleIP
	// (kind=ip) so an IP-blocked request short-circuits all edge-rule
	// work and never wakes a Firecracker microVM — same invariant as
	// the geo gate at L4269. The two gates share the
	// clientIPFromTrustedXFF trust chain so a forged XFF fails closed
	// in both layers without double-charging the audit stream.
	//
	// Authorized deployment smoke skips this gate and internal_only below,
	// as it skips bearer/basic in enforcePublicAuth: the platform verifier
	// probes from its own address, so an allowlisted app could never deploy
	// (production-us hunt #5, H5-48).
	if !deploymentSmoke && h.applyIngressIPAllowlist(w, r, app) {
		h.metrics.ObserveEdgeRejection(app.ID, "ip_allowlist", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// ADR-119: per-app ingress 'internal_only' mode runs AFTER
	// applyIngressIPAllowlist (so an IP-blocked request short-
	// circuits first) and BEFORE applyEdgeRuleIP (so a JWT-failed
	// request never wakes a Firecracker). The public proxy keeps
	// customer Authorization headers intact for the normal
	// bearer/basic/consumer-auth gates; internal_only is selected
	// only on the daemon-authenticated path through
	// /run/faas/gatewayd-internal.sock. The synth-side gate
	// (SynthServer.handleSynthesize, pkg/gateway/synth.go) is the
	// parallel cron-fired path — both gates share the same verifier
	// (cmd/gatewayd-internal/internal_svc_verifier.go).
	if !deploymentSmoke && h.applyIngressInternalSvc(w, r, app) {
		h.metrics.ObserveEdgeRejection(app.ID, "internal_only", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// Customer kind=ip and kind=geo rules skip authorized smoke for the same
	// reason: a deny covering the verifier's address left the deployment
	// unable to go live (a route split denies every address on the route
	// app's own hosts before deploying it, ADR-20261121170000 amendment 4).
	if !deploymentSmoke && h.applyEdgeRuleIP(w, r, app) {
		h.metrics.ObserveEdgeRejection(app.ID, "ip", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// ADR-091 D21 / §4.1.2.8b — kind=geo runs AFTER kind=ip (so a
	// customer who uses IP as a poor-man's geo block today is
	// nudged to migrate to geo without their IP rules changing
	// behaviour) and BEFORE require_authn (so a denied-by-country
	// request never wakes a Firecracker microVM — the cold-wake
	// gate is gated on the country, not on auth). The gate is
	// fail-open on lookup failure (see applyEdgeRuleGeo for the
	// metric + audit + slog path).
	if !deploymentSmoke && h.applyEdgeRuleGeo(w, r, app) {
		h.metrics.ObserveEdgeRejection(app.ID, "geo", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// ADR-831 amendment 7: the challenge page posts its solution here. It
	// runs after the IP and geo gates, so a blocked client cannot earn a
	// pass, and before the body-reading gates, so a validate or limit rule
	// cannot reject the form.
	if challengeSolve {
		h.serveChallengeSolve(w, r, app)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if h.applyEdgeRuleJWT(w, r, app) {
		h.metrics.ObserveEdgeRejection(app.ID, "jwt", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	r = h.admitJWTTenantBillingRoute(r, app.ID)
	// Public-auth configuration is validated before either auth gate. This
	// keeps an empty or unknown mode from being masked by a 401 and ensures
	// no malformed configuration can reach wake admission or proxying.
	if !h.enforcePublicAuthConfig(w, r, rec, app) {
		return
	}

	// ADR-091 D24 / kind=limit body cap gate. Runs AFTER JWT / IP
	// (so rejected-on-ip / failed-jwt traffic never costs a body
	// read) and BEFORE the global MaxBytesReader installed at
	// handler.go:2944 (so the per-rule cap is the OUTER reader on
	// the in-limit path; the global reader then layers INSIDE as
	// the backstop for requests that don't match any limit rule).
	// The Content-Length fast path inside applyEdgeRuleLimit
	// delivers the "never buffer an oversize body" property —
	// the global reader alone would buffer 30 MB into memory
	// before tripping on a 5 MB rule. Placing the global reader
	// AFTER applyEdgeRuleLimit keeps the fast path observable
	// (the rule's 413 fires before the global reader wraps
	// r.Body). Same posture as validate: short-circuit on deny,
	// caller MUST `return`.
	markTrafficPhase(r.Context(), trafficBody)
	if h.applyEdgeRuleLimit(w, r, streamingFor(h, r, app), app) {
		h.metrics.ObserveEdgeRejection(app.ID, "limit", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// The plan-wide cap follows the route-specific cap so edge rules can
	// tighten it, but it runs before throttling and validation. Oversized
	// requests therefore cannot consume route tokens or schema-buffering
	// work, and the Content-Length fast path remains allocation-free.
	if applyPlanRequestBodyLimit(w, r, app) {
		h.metrics.ObserveEdgeRejection(app.ID, "body_limit", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}

	// ADR-091 D20.5 amendment / kind=throttle (issue #881). Runs
	// AFTER applyEdgeRuleLimit (which short-circuits with `return
	// true` on a 413 at handler.go:2442, so a body-cap rejection
	// does NOT consume a route token — this matches
	// applyEdgeRuleThrottle's own doc at line 2661: requests denied
	// by JWT/IP/Geo/Limit MUST NOT consume a route token) and BEFORE
	// applyEdgeRuleValidate (so a schema-gate 422 never costs a
	// bucket decrement). The O(1) bucket lookup is the cheapest
	// hot-path step short of the path-glob match itself. See
	// applyEdgeRuleThrottle's doc for the rationale + the
	// cross-account audit/metric posture.
	markTrafficPhase(r.Context(), trafficRates)
	if h.applyEdgeRuleThrottle(w, r, app) {
		h.metrics.ObserveEdgeRejection(app.ID, "throttle", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}

	// ADR-831 / kind=waf. Placed after the cheap rejections (limit, body
	// cap, throttle) so rejected traffic is never inspected, and before
	// validate so a schema 422 is still sampled. Warn and block rules check
	// headers and URI in-path (~1 ms; block answers 403 here). Under
	// edge_waf_strict_inspection and edge_waf_inline_body they first read
	// the body's first 2 KiB, under upload admission's deadlines and only for
	// a body admitRequestBody reads to the end anyway (ADR-831 amendment
	// 22), and put it back. Every rule records the body prefix as later
	// stages read it and submits the sample when ServeHTTP returns.
	// ADR-20261202210153: WAF emergency rules run for every app before its
	// own waf rules, sharing their in-path body read.
	var wafBody wafInlineBody
	if h.applyWAFEmergency(w, r, app, &wafBody) {
		h.metrics.ObserveEdgeRejection(app.ID, "waf", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if blocked, submitWAF := h.applyEdgeRuleWAFBody(w, r, app, rec, &wafBody); blocked {
		h.metrics.ObserveEdgeRejection(app.ID, "waf", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	} else if submitWAF != nil {
		defer submitWAF()
	}
	if wafBody.refuseUpgradeReadError(w, r) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}

	// PR-B / kind=validate body gate. Runs AFTER rewrite /
	// headers / CORS / JWT / IP (so a rewritten path is matched
	// against validate rules, and rejected-on-ip traffic never
	// costs a body read) and BEFORE require_authn / public_auth
	// (so a 4xx on bad body never reaches the auth chain). The
	// applier buffers r.Body, restores it for the proxy leg, and
	// returns 422 + RFC 7807 problem+json on schema mismatch.
	//
	markTrafficPhase(r.Context(), trafficValidation)
	if h.applyEdgeRuleValidate(w, r, app, rec) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}

	// Issue #560 / per-deployment require_authn. Runs AFTER
	// Host→app resolution (so we know which app's
	// require_authn to consult) and BEFORE the per-account
	// rate limit / wake gate (so unauthenticated traffic
	// can't trigger a cold-boot on a token-gated app — the
	// wake gate's schedd RPC and the meter's first-byte
	// observability never see traffic from a missing or
	// invalid bearer). nil-safe: a nil requireAuthnAuthn
	// (tests + dev boxes that don't wire the chain) is a
	// pass-through, so the pre-issue behaviour is preserved.
	markTrafficPhase(r.Context(), trafficAuthentication)
	if !browserGranted && !marketAdmits(r, app) && !h.enforceRequireAuthn(w, r, rec, app) {
		return
	}

	// Issue #477 / ADR-079 / per-app public_auth gate.
	// Runs AFTER enforceRequireAuthn (so the require_authn
	// gate fires first when both are active on the same app,
	// keeping the 401 ordering deterministic for
	// "this app wants both gates" customers) and BEFORE
	// sidecar port resolve / account limiter / wake gate
	// (so unauthenticated traffic can't trigger a cold-boot
	// on a token-gated app — the wake gate's schedd RPC
	// and the meter's first-byte observability never see
	// traffic from a missing or invalid public_auth
	// credential). nil-safe: open / unset modes pass
	// through (the pre-#477 default is preserved).
	if !browserGranted && !marketAdmits(r, app) && !h.enforcePublicAuth(w, r, rec, app) { //nolint:contextcheck // request ctx is the canonical inbound ctx; the helper uses r.Context() internally so passing ctx separately would shadow it.
		return
	}
	// A preview runs unreviewed code: the credential a platform gate just
	// verified does not reach it (ADR-20261102100001), and no app receives
	// a verified Gregale API key (ADR-20261120060000).
	withholdPreviewGateCredential(r, app)
	// The three verified identity sources have all run by this point. Keep
	// operator-authorized deployment smoke available for rollout readiness.
	if app.PlatformTenantRequired && !deploymentSmoke && authenticatedFrom(r.Context()).PlatformTenantID == "" {
		api.WriteProblem(w, api.ErrPlatformTenantRequired())
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// An answer to a verified caller may depend on who asked; Cloudflare must
	// not hand it to the next client (ADR-091 amendment 2026-11-02).
	if authenticatedFrom(r.Context()).carriesVerifiedCredential() {
		keepFromSharedCaches(w)
	}
	// ADR-831 amendment 7 / kind=challenge. After every auth gate, so a
	// verified credential bypasses it, and before respond, cache and wake, so
	// an unsolved client never reaches the app.
	if h.applyEdgeRuleChallenge(w, r, app, deploymentSmoke) {
		h.metrics.ObserveEdgeRejection(app.ID, "challenge", rec.status)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// Preview-only fixed response rules return after both app auth gates and
	// before cache lookup or backend wake/admission.
	if h.applyEdgeRuleRespond(w, r, app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// The health path and a parked app's HEAD / are answered here, past the
	// access gates (ADR-091 amendment 2026-11-04, round 12).
	if !browserGranted && h.serveGatedEdgeAnswer(w, r, app, declaredPath) {
		return
	}
	// ADR-20261124212701: edge flag routing, after every identity and access
	// gate (a verified customer buckets as the SDK would) and before the
	// response cache, whose key then carries the rewritten path.
	r, edgeVisitorSetCookie := h.applyEdgeFlags(w, r, app)
	managedVersionSetCookie := ""
	managedReleaseContextSetCookie := ""
	if app.VersionAffinityManagedCookie && app.VersionAffinityCookie == "" {
		stripManagedVersionAffinityCookie(r)
		if managedVersionToken != "" {
			cookie := &http.Cookie{
				Name: api.ManagedVersionAffinityCookieName, Value: managedVersionToken,
				Path: "/", MaxAge: 7 * 24 * 60 * 60, Secure: true,
				HttpOnly: true, SameSite: http.SameSiteLaxMode,
			}
			http.SetCookie(w, cookie)
			managedVersionSetCookie = cookie.String()
		}
	}

	// ADR-122 §Decision: kind=cache serve path. Consulted AFTER
	// enforcePublicAuth (so a cache hit cannot bypass the auth
	// gate) and BEFORE the wake gate (so a hit returns without
	// calling gate.Wait — no VM, no gb_ram_hour). The applier
	// returns true when the request was fully served from the
	// cache (no wake) and false on miss (the caller falls through
	// to the existing wake path).
	//
	// Placement also AFTER CORS (line 4241, which short-circuits
	// preflight OPTIONS) so preflight responses are never
	// cached — an OPTIONS cached against the wrong Origin is a
	// real CORS bypass.
	if isNonUserTriggerClass(triggerClass) && normalizeCrawlerPolicy(app.CrawlerPolicy) == "block" {
		writeCrawlerPolicyResponse(w, "block")
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	endRuleAnswer(w.Header())
	// A keyed cache entry may only contain a response from the deployment
	// selected by that key. The picker can temporarily serve a warm sibling
	// while the selected cold bucket is waking; never cache that fallback in
	// the selected deployment's partition.
	servedDeploymentID := ""
	clientRevisionID := ""
	projectReleaseID := ""
	projectReleaseDeploymentID := ""
	projectReleaseScope := app.Scope
	if projectReleaseScope == "" && app.ProjectID != "" && !app.IsPreview {
		projectReleaseScope = "production"
	}
	var asyncRule *EdgeRuleAsyncResolved
	if !app.APISandboxRun && !deploymentSmoke && !browserGranted {
		asyncRule = h.matchAsyncRoute(r, sidecarName)
	}
	if !app.APISandboxRun && !deploymentSmoke && asyncRule == nil && sidecarName == "" && marketCallFrom(r.Context()) == nil {
		h.selectOldTabRelease(r, app, projectReleaseScope)
	}
	unpinned := r.Context()
	refused := h.pinPublicRoutingPolicy(w, r, app, publicRoutingInputs(r, app, versionKey, smokeDeploymentID, asyncRule != nil))
	if !refused && h.dropExpiredOldTabRelease(r, app, projectReleaseScope) {
		*r = *r.WithContext(unpinned)
		refused = h.pinPublicRoutingPolicy(w, r, app, publicRoutingInputs(r, app, versionKey, smokeDeploymentID, false))
	}
	if refused {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if routing, ok := publicRoutingSnapshot(r.Context()); ok {
		versionDeploymentID = routing.SelectedDeploymentID
		if versionDeploymentID != "" {
			r = r.WithContext(withVersionAffinityDeployment(r.Context(), versionDeploymentID))
		}
		rec.trafficPolicyRevision = TrafficPolicyRevision(r.Context())
		requestAttrs.add(attribute.String("gregale.traffic.policy_revision", rec.trafficPolicyRevision),
			attribute.String("gregale.traffic.selected_deployment_id", routing.SelectedDeploymentID),
			attribute.String("gregale.traffic.deployment_selection", routing.SelectionReason))
	}
	if !deploymentSmoke {
		_, revisionPresent := r.Header[http.CanonicalHeaderKey(api.RevisionHeader)]
		_, releasePresent := r.Header[http.CanonicalHeaderKey(api.ReleaseHeader)]
		if isWebSocketHandshake(r) {
			protocolRelease, present, invalid := consumeManagedReleaseSubprotocol(r)
			if invalid {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid release pin", "Sec-WebSocket-Protocol must contain one valid Gregale release token"))
				return
			}
			if present {
				if revisionPresent || releasePresent {
					api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
						"Conflicting version pins", "use one version-pin header or the Gregale release subprotocol"))
					return
				}
				r.Header.Set(api.ReleaseHeader, protocolRelease)
				releasePresent = true
			}
		}
		// The browser WebSocket API cannot set custom request headers. A
		// same-host SPA reconnect can use the platform bootstrap cookie as its
		// release pin; the browser SDK uses a reserved subprotocol when the
		// socket host differs. Keep cookie fallback specific to project WebSocket
		// handshakes; ordinary requests and other Upgrade protocols retain their
		// existing routing semantics. Explicit pins always take precedence.
		if app.ProjectID != "" && !app.IsPreview && app.PinnedDeploymentID == "" &&
			isWebSocketHandshake(r) && !revisionPresent && !releasePresent {
			cookieRelease, present, duplicate := managedReleaseContextCookieValue(r)
			if duplicate {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid release pin", "the release context cookie must contain one release ID"))
				return
			}
			if present {
				r.Header.Set(api.ReleaseHeader, cookieRelease)
				releasePresent = true
			}
		}
		if revisionPresent && releasePresent {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Conflicting version pins", "send either X-Gregale-Revision or X-Gregale-Release"))
			return
		}
		if releasePresent || (app.ProjectID != "" && !app.IsPreview && !revisionPresent && asyncRule == nil) {
			values := r.Header.Values(api.ReleaseHeader)
			if releasePresent && (len(values) != 1 || len(values[0]) != 36) {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid release pin", "X-Gregale-Release must contain one release ID"))
				return
			}
			requested := ""
			if releasePresent {
				parsed, parseErr := uuid.Parse(values[0])
				if parseErr != nil {
					api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
						"Invalid release pin", "X-Gregale-Release must contain one release ID"))
					return
				}
				requested = parsed.String()
			}
			if (app.PinnedDeploymentID != "" || app.IsPreview) && releasePresent {
				api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
					"Release pin unavailable", "deployment preview hosts do not accept release pins"))
				return
			}
			if app.PinnedDeploymentID == "" && !app.IsPreview {
				_, ok := h.backend.(projectReleaseResolver)
				if !ok && h.publicRoutingPolicy == nil {
					api.WriteProblem(w, api.ErrCapacity("project release resolution is unavailable"))
					return
				}
				var releaseErr error
				canary, supportsCanary := h.backend.(interface {
					ResolveProjectCanary(context.Context, string, string, string) (string, string, error)
				})
				// A pinned public snapshot selects the canary in its own committed view.
				if requested == "" && supportsCanary && h.publicRoutingPolicy == nil {
					projectReleaseID, projectReleaseDeploymentID, releaseErr = canary.ResolveProjectCanary(r.Context(), app.ID, projectReleaseScope, uuid.NewString())
				} else {
					projectReleaseID, projectReleaseDeploymentID, releaseErr = h.resolvePublicProjectRelease(r.Context(), app.ID, projectReleaseScope, requested)
				}
				if releaseErr != nil {
					status := http.StatusServiceUnavailable
					if errors.Is(releaseErr, ErrReleaseGone) {
						status = http.StatusGone
					}
					api.WriteProblem(w, api.NewProblem(status, api.CodeCapacity,
						"Project release unavailable", "the requested release is expired, incomplete, or temporarily unavailable"))
					return
				}
				if projectReleaseID != "" {
					r.Header.Set(api.ReleaseHeader, projectReleaseID)
					w.Header().Set(api.ReleaseHeader, projectReleaseID)
					versionDeploymentID = projectReleaseDeploymentID
					r = r.WithContext(withVersionAffinityDeployment(r.Context(), projectReleaseDeploymentID))
				}
			}
		}
		if isBrowserDocumentNavigation(r) {
			if projectReleaseID != "" && app.RevisionPinTTLSeconds > 0 {
				managedReleaseContextSetCookie = setManagedReleaseContextCookie(w, projectReleaseID)
			} else {
				managedReleaseContextSetCookie = clearManagedReleaseContextCookie(w)
			}
		}
		r = withManagedReleaseContextCookieProtection(r)
		stripManagedReleaseContextCookie(r)
		if values, present := r.Header[http.CanonicalHeaderKey(api.RevisionHeader)]; present {
			if len(values) != 1 || len(values[0]) != 36 {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid revision pin", "X-Gregale-Revision must contain one deployment ID"))
				return
			}
			parsed, parseErr := uuid.Parse(values[0])
			if parseErr != nil || app.RevisionPinTTLSeconds <= 0 || app.PinnedDeploymentID != "" {
				api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
					"Revision pin unavailable", "this app or hostname does not permit revision pins"))
				return
			}
			_, ok := h.backend.(revisionPinResolver)
			if !ok && h.publicRoutingPolicy == nil {
				api.WriteProblem(w, api.ErrCapacity("revision pin validation is unavailable"))
				return
			}
			clientRevisionID = parsed.String()
			valid, resolveErr := h.resolvePublicRevisionPin(r.Context(), app.ID, projectReleaseScope, clientRevisionID)
			if resolveErr != nil {
				api.WriteProblem(w, api.ErrCapacity("revision pin validation failed"))
				return
			}
			if !valid {
				api.WriteProblem(w, api.NewProblem(http.StatusGone, api.CodeValidation,
					"Revision pin expired", "the requested revision is no longer available"))
				return
			}
			versionDeploymentID = clientRevisionID
			r = r.WithContext(withVersionAffinityDeployment(r.Context(), clientRevisionID))
		}
	}
	if !h.enforceTrafficRates(w, r, rec, app, deploymentSmoke) {
		return
	}
	if publication, _ := r.Context().Value(cachePublicationRequestKey{}).(*cachePublicationRequest); publication != nil {
		if asyncRule == nil && !deploymentSmoke {
			h.prepareCachePublication(r, app, publication)
		}
		return
	}
	if served, rule := h.applyEdgeRuleCacheUnlessAsync(w, r, app, rec, asyncRule, deploymentSmoke || rec.servingProbe); served {
		return
	} else if isNonUserTriggerClass(triggerClass) && normalizeCrawlerPolicy(app.CrawlerPolicy) == "cached" {
		// A fresh kind=cache hit returned above. A miss (including a stale
		// entry) must not fall through to stale-while-waking or the wake gate.
		writeCrawlerPolicyResponse(w, "cached")
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	} else if !deploymentSmoke && rule != nil && h.responseCache != nil && !hasCacheCredentials(r) && (r.Method == "GET" || r.Method == "HEAD") {
		// Stash the matched rule before installing the cache writer so a
		// follower can replay an eligible stale entry without creating a
		// store-skipped capture. The wake leader continues to the origin;
		// its normal cache writer refreshes this entry after the instance is
		// ready.
		key := responseCacheKeyForRequest(r, app.ID, versionDeploymentID, rule)
		r = r.WithContext(withCacheKeyContext(r.Context(), rule, key))
		wakeInFlight := h.gate != nil && h.gate.Inflight(app.ID)
		if wakeInFlight {
			if served, _ := h.tryServeStaleWhileWaking(w, r, app, rec); served {
				h.startStaleWhileWakingRefresh(r, app, rule)
				return
			}
		} else if h.backend != nil && h.backend.HealthyCount(app.ID) == 0 {
			if served, _ := h.tryServeStaleAndStartWake(w, r, app, rec, rule); served {
				return
			}
		}
		// Miss path — install the cacheWriter tee so the
		// upstream response populates the cache. The rule
		// non-nil + auth-bypass-clear + method-in-vocab
		// predicate is repeated here (rather than threaded
		// back through applyEdgeRuleCache) so the security
		// check is the single chokepoint: an authed request
		// cannot reach the tee even if applyEdgeRuleCache
		// itself short-circuited to a miss.
		cw := newCacheWriter(w, rec, rule, ResponseCachePerEntryMaxBytes, responseCacheFillFrom(r.Context(), h.responseCache))
		cw.excludeManagedVersionCookie(managedVersionSetCookie)
		cw.excludeManagedCookie(managedReleaseContextSetCookie)
		cw.excludeManagedCookie(edgeVisitorSetCookie)
		w = cw
		if h.contentObserver != nil && contentObservable(r) {
			// Compare the body this miss stores with the previous one for the
			// URL, so the rule's max-age can be checked (ADR-1199).
			r = r.WithContext(withContentTee(r.Context(), newRefillObserver(cw, h.contentObserver, app.ID, r, rule)))
		}
		defer func() {
			// Proxy aborts unwind through this defer after a partial body has
			// been written. Preserve the abort without caching those bytes.
			if failure := recover(); failure != nil {
				panic(failure)
			}
			if r.Context().Err() == nil && cw.shouldStore() && (versionDeploymentID == "" || servedDeploymentID == versionDeploymentID) {
				cw.servedDeploymentID = servedDeploymentID
				cw.finishCacheCapture(h.responseCache, key, time.Now())
			} else {
				// The response was uncacheable or came from a warm
				// fallback revision — bump store_skipped so the dashboard
				// chip surfaces "why isn't my cache
				// populating?". The actual reason is opaque
				// (predicate veto) — a follow-on ADR can
				// widen the counter with a `reason` label
				// if operators need finer breakdown.
				h.metricsIncCacheOutcome(app.ID, "store_skipped")
			}
			// Refresh the occupancy gauges regardless of the
			// store outcome — the gauge is a snapshot, not a
			// delta.
			if h.metrics != nil {
				h.metrics.responseCacheBytes.Set(float64(h.responseCache.Bytes()))
				h.metrics.responseCacheEntries.Set(float64(h.responseCache.Len()))
			}
		}()
		// Stash the matched rule on the request ctx so the
		// wake-failure branch further down can consult the
		// cache for a stale-if-error entry. Without this
		// stash, the gate-failure path would have to
		// re-run the matcher (the rule was already
		// resolved above, no point doing it twice).
	} else if !deploymentSmoke && rule == nil && sidecarName == "" && h.contentObserver != nil && contentObservable(r) {
		// No cache rule: observe whether this anonymous GET response repeats
		// (ADR-1188). The tee only hashes; observe() records the outcome once
		// the origin response is complete.
		tee := newContentTee(w, h.contentObserver, app.ID, r)
		w = tee
		r = r.WithContext(withContentTee(r.Context(), tee))
	}

	// Resolve a selector when sidecarName != "". Existing sidecar selectors
	// keep the ADR-069 hostname contract; the reserved `port-` namespace
	// selects an app-owned TCP listener (ADR-176). Unknown selectors are a 404.
	if sidecarName != "" {
		port := 0
		selectorOK := false
		selectorProblem := "No such sidecar"
		selectorDetail := fmt.Sprintf("app %q has no sidecar named %q", app.ID, sidecarName)
		if strings.HasPrefix(sidecarName, PublicPortSelectorPrefix) {
			port, selectorOK = PublicPortSelectorForApp(app, sidecarName)
			selectorProblem = "No such public port"
			selectorDetail = fmt.Sprintf("app %q has no public TCP listener named %q", app.ID, strings.TrimPrefix(sidecarName, PublicPortSelectorPrefix))
		} else {
			port, selectorOK = SidecarSelectorForApp(app, sidecarName)
		}
		if !selectorOK {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound,
				api.CodeNotFound, selectorProblem, selectorDetail))
			h.observe(r, rec.status, app.ID, "", false, Target{})
			return
		}
		// Pin the target-port override on the request's
		// logical port. The forwarder reads Target.Port to
		// populate ForwardHTTPRequestInit.Port (PR-B); the
		// picker uses per-port forwarders when present.
		// We can't override Target.Port on the per-target
		// cursor (Target.Port is per-instance and the
		// sidecar-port override applies to ALL instances
		// of the same deployment), so the forwarder
		// reads the sidecar-port override from the
		// request context via a sentinel added below.
		_ = port
		r = withSidecarPort(r, port)
	} else if app.PrimaryIngressPort != 0 {
		r = withSidecarPort(r, app.PrimaryIngressPort)
	}

	// Issue #273 / ADR-042 — pre-instantiate the closed (class) set
	// for this app so its histogram rows surface from the first
	// request rather than after the first observation. App IDs are
	// runtime values, but the inner class set is bounded; the sync.Map
	// dedupes so the hot path stays allocation-free after first sight.
	h.preInstantiateApp(app.ID)

	// Scoped local execution retains ordinary authentication, body limits and
	// rate/budget admission, then streams without VM upload spooling or wake.
	if !app.APISandboxRun && h.devBridgeForward != nil && h.devBridgeForward(w, r, app) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}

	// Receive and bound the complete request body before wake admission. The
	// upload has a plan-sized deadline and spills large bodies to disk. An
	// explicit total deadline bounds it too; the execution budget starts later.
	if admitRequestBody(w, r, app, h.bodySpoolBudget) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	// The handler owns the admitted replacement body. The proxy normally
	// closes it after forwarding, but wake, burst, or capacity failures can
	// return before a proxy exists. Keep a reference to this exact body because
	// mirror preparation may later replace r.Body; closing it releases and
	// unlinks any large-upload spool file on every handler exit path.
	if r.Body != nil && r.Body != http.NoBody && !isUpgradeRequest(r) {
		admittedBody := r.Body
		defer func() { _ = admittedBody.Close() }()
	}
	if h.applyOperationRoute(w, r, app, sidecarName) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}
	if h.applyEdgeRuleAsync(w, r, app, asyncRule) {
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return
	}

	burstDone := h.burstPressure.begin(app.ID)
	defer burstDone()
	h.metrics.AdjustAppInflight(app.ID, 1)
	defer h.metrics.AdjustAppInflight(app.ID, -1)
	limits, _ := api.LimitsFor(app.Plan)
	var (
		cold              bool
		wakeID            string
		wakeMethod        WakeMethod
		platformWakeStart time.Time
		platformWakeTrace *wakePhaseTrace
		// wakeExclusions collects the instances whose wake schedd reported
		// as not the platform's latency (the app ran out of memory while
		// booting, or the wake cold-booted inside the snapshot grace); set
		// only on wake paths.
		wakeExclusions *sched.WakeExclusionRecorder
		err            error
	)

	var wakeExecution requestExecution
	r = r.WithContext(context.WithValue(r.Context(), requestExecutionKey{}, &wakeExecution))

	// PickWarm is the combined warm-path decision for the production backend. A
	// routable target proves that no wake is needed, so avoid the previous
	// HealthyCount → ensureCapacity → Pick sequence and its extra target-cache
	// synchronization on every warm request. Legacy/custom backends retain the
	// original ordering so their test seams and post-admission race behavior do
	// not change. A failed warm probe still enters the existing single-flight
	// wake path; the gate re-checks HealthyCount under its lock.
	preferredInstanceID := ""
	if h.sessionAffinity(app) {
		preferredInstanceID = h.affinityTargetFromRequest(r, app.ID)
	}
	exactDeploymentID := smokeDeploymentID
	exactDeploymentScope := app.Scope
	exactDeploymentTrigger := sched.TriggerDeploymentSmoke
	exactUnavailableTitle := "Deployment verification unavailable"
	exactUnavailableDetail := "the candidate deployment has no routable target"
	if !deploymentSmoke && app.PinnedDeploymentID != "" {
		exactDeploymentID = app.PinnedDeploymentID
		exactDeploymentScope = app.PinnedDeploymentScope
		exactDeploymentTrigger = sched.TriggerGateway
		exactUnavailableTitle = "Deployment preview unavailable"
		exactUnavailableDetail = "the requested deployment is not ready to serve preview traffic"
	}
	if !deploymentSmoke && clientRevisionID != "" {
		exactDeploymentID = clientRevisionID
		exactDeploymentScope = projectReleaseScope
		exactDeploymentTrigger = sched.TriggerGateway
		exactUnavailableTitle = "Revision pin unavailable"
		exactUnavailableDetail = "the requested revision has no routable target"
	}
	if !deploymentSmoke && projectReleaseDeploymentID != "" {
		exactDeploymentID = projectReleaseDeploymentID
		exactDeploymentScope = projectReleaseScope
		exactDeploymentTrigger = sched.TriggerGateway
		exactUnavailableTitle = "Project release unavailable"
		exactUnavailableDetail = "the selected release member has no routable target"
	}
	if routing, ok := publicRoutingSnapshot(r.Context()); ok && exactDeploymentID == "" {
		exactDeploymentID, exactDeploymentScope, exactDeploymentTrigger = routing.SelectedDeploymentID, routing.admissionScope(), sched.TriggerGateway
		exactUnavailableTitle, exactUnavailableDetail = "Traffic policy deployment unavailable", "the admitted deployment has no routable target"
	}
	if routeProbe {
		exactDeploymentID = probeDeploymentID
		exactDeploymentScope = h.routeProbeScope(app, probeDeploymentID, probeToken)
		exactDeploymentTrigger = sched.TriggerGateway
		exactUnavailableTitle = "Route probe unavailable"
		exactUnavailableDetail = "the probed deployment has no routable target"
	}
	if !deploymentSmoke && exactDeploymentScope != workloadAdmissionScope && !h.workloadAdmissionOpen(w, r, app.ID, exactDeploymentScope) {
		return
	}
	// A deployment preview or alias URL, or a revision pin, names the
	// deployment itself; an environment URL, a project release and production
	// routing do not (ADR-20261028110044 amendment 5).
	if !deploymentSmoke && !routeProbe && projectReleaseDeploymentID == "" &&
		(clientRevisionID != "" || app.PinnedDeploymentID != "" && app.PublicEnvironmentID == "") {
		recordTrafficDeploymentPinned(r.Context())
	}
	if !deploymentSmoke && !routeProbe {
		recordTrafficSelectedDeployment(r.Context(), exactDeploymentID)
	}
	exactDeployment := exactDeploymentID != ""
	var pick PickResult
	if exactDeployment {
		_, ok := h.backend.(deploymentTargetPicker)
		if !ok {
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
				exactUnavailableTitle, "the gateway cannot select a deployment directly"))
			h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
			return
		}
		pick = pickPublicDeployment(h.backend, app.ID, exactDeploymentID, preferredInstanceID)
		if !pick.OK && deploymentSmoke {
			if resolver, ok := h.backend.(deploymentSmokeTargetResolver); ok {
				target, found, resolveErr := resolver.ResolveDeploymentSmokeTarget(r.Context(), app.ID, smokeDeploymentID)
				if resolveErr != nil {
					api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
						"Deployment verification unavailable", "candidate target lookup failed"))
					h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
					return
				}
				if found {
					pick = PickResult{Target: target, OK: true, Picked: smokeDeploymentID}
				}
			}
		}
		if !pick.OK {
			// ADR-977: every public request takes this branch once its routing
			// is pinned (ADR-570), so a cold app starts restoring the services
			// it calls here too. Deployment smokes and route probes verify a
			// deployment and do not wake its dependencies.
			if !deploymentSmoke && !routeProbe {
				h.noteColdWake(r.Context(), app.ID)
			}
			// A snapshot candidate or zero-percent live deployment can be cold
			// before its exact URL is visited. Admit one deployment-scoped
			// instance; schedd remains authoritative for the bounded rollout
			// overlap and node RAM/vCPU limits.
			platformWakeStart = time.Now()
			platformWakeTrace = newWakePhaseTrace(platformWakeStart)
			r = r.WithContext(withWakePhaseTrace(r.Context(), platformWakeTrace))
			maxInstances := effectiveAppConcurrencyLimit(app, limits.MaxConcurrency)
			var admittedWakeID string
			var method WakeMethod
			var atCapacity bool
			var admitErr error
			if routing, pinned := publicRoutingSnapshot(r.Context()); pinned {
				platformWakeStart = time.Now()
				platformWakeTrace = newWakePhaseTrace(platformWakeStart)
				wakeCtx := withWakePhaseTrace(r.Context(), platformWakeTrace)
				wakeCtx = withWakeExclusionRecorder(wakeCtx, &wakeExclusions)
				if acceptsWakePage(r) {
					var cancel context.CancelFunc
					wakeCtx, cancel = context.WithTimeout(wakeCtx, time.Duration(api.WakePageAfterMs)*time.Millisecond)
					defer cancel()
				}
				maximum := h.publicRoutingWakeMaximum(app, routing)
				wakeCtx, wakeSpan := pkgtrace.StartSpan(wakeCtx, "gateway.wake",
					attribute.String("app_id", app.ID), attribute.String("app_plan", string(app.Plan)),
					attribute.String("deployment_id", exactDeploymentID), attribute.Int("desired_instances", maximum))
				admittedWakeID, method, atCapacity, admitErr = h.wakeDeployment(wakeCtx, app, exactDeploymentID, exactDeploymentScope, exactDeploymentTrigger, maximum)
				wakeSpan.SetAttributes(attribute.Bool("cold", admittedWakeID != ""), attribute.String("wake_id", admittedWakeID), attribute.String("wake_method", method.String()))
				if admitErr != nil {
					wakeSpan.RecordError(admitErr)
				}
				wakeSpan.End()
				r = r.WithContext(withWakePhaseTrace(r.Context(), platformWakeTrace))
				if admittedWakeID != "" {
					rec.cacheCutoverWoke = true
				}
				if admitErr != nil {
					h.writePublicRoutingWakeError(w, r, app, rec, errors.Is(wakeCtx.Err(), context.DeadlineExceeded), admitErr)
					return
				}
			} else {
				admittedWakeID, method, atCapacity, admitErr = h.backend.Admit(withWakeExclusionRecorder(r.Context(), &wakeExclusions), app.ID, exactDeploymentID, exactDeploymentScope, exactDeploymentTrigger, maxInstances+api.RolloutConcurrencyGrant)
				if admitErr == nil && !atCapacity {
					wakeExecution.addWake(admittedWakeID, method, time.Since(platformWakeStart))
				}
			}
			settled := false
			if admitErr == nil && atCapacity {
				if notServing := h.pinnedDeploymentNotServing(r.Context(), app, exactDeploymentID); notServing != nil {
					admitErr = notServing
				} else {
					pick, admitErr = h.settleAtCapacity(r.Context(), app, exactDeploymentID, limits, maxInstances, func() PickResult {
						return pickPublicDeployment(h.backend, app.ID, exactDeploymentID, preferredInstanceID)
					})
					settled = admitErr == nil
				}
			}
			if admitErr != nil {
				h.logFleetCapacityRefusal(app.ID, admitErr)
				writeBurstCapacityError(w, r, admitErr)
				h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
				return
			}
			if !settled {
				cold, wakeID, wakeMethod = true, admittedWakeID, method
				pick = pickPublicDeployment(h.backend, app.ID, exactDeploymentID, preferredInstanceID)
			}
			if !pick.OK {
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
					exactUnavailableTitle, "the requested deployment became unavailable after admission"))
				h.observe(r, rec.status, app.ID, string(app.Plan), cold, Target{})
				return
			}
		}
	} else {
		pick = h.pickForRequest(app, preferredInstanceID, versionKey)
	}
	if pick.OK && h.warmTargetNeedsValidation(app, pick.Target, time.Now()) {
		var validateErr error
		pick, validateErr = h.validateIdleTargetPick(r, app, pick, exactDeploymentID, preferredInstanceID, versionKey)
		if validateErr != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
				"Target validation unavailable", "the gateway could not verify the current target placement"))
			h.observe(r, rec.status, app.ID, string(app.Plan), cold, Target{})
			return
		}
	}
	if exactDeployment && !pick.OK {
		if notServing := h.pinnedDeploymentNotServing(r.Context(), app, exactDeploymentID); notServing != nil {
			api.WriteProblem(w, notServing)
			h.observe(r, rec.status, app.ID, string(app.Plan), cold, Target{})
			return
		}
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			exactUnavailableTitle, exactUnavailableDetail))
		h.observe(r, rec.status, app.ID, string(app.Plan), cold, Target{})
		return
	}
	if !pick.OK {
		// One client network may wake only so many different parked apps
		// a minute (H75): a sweep over many public apps filled the wake
		// admission queue for every other customer.
		if ok, wait := h.coldWakeClients.allow(coldWakeClientKey(r), app.ID); !ok {
			rec.status = http.StatusTooManyRequests
			api.WriteProblem(w, api.ErrColdWakeRateLimited(api.GatewayColdWakeAppsPerClient, int((wait+time.Second-1)/time.Second)))
			h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
			return
		}
		// ADR-977: a cold app starts restoring the services it is measured to
		// call before its own restore completes. Opt-in; never blocks.
		h.noteColdWake(r.Context(), app.ID)
		// This is the canonical platform-only boundary. Authentication,
		// routing, rate limiting, and the public edge have already completed;
		// scheduler admission, VM restore, and the internal first-byte hop are
		// included.
		platformWakeStart = time.Now()
		platformWakeTrace = newWakePhaseTrace(platformWakeStart)
		// Per-app fan-out admission (issue #168). The WakeGate's
		// shouldWake predicate runs HealthyCount against the plan's
		// effective max_concurrency, so a burst of N requests admits up to
		// N instances before short-circuiting.
		maxInstances := effectiveAppConcurrencyLimit(app, limits.MaxConcurrency)
		// Browser requests get a short edge wait so a long cold boot can
		// render a useful page while the WakeGate's detached leader keeps
		// booting. API clients retain the plan-derived wait budget.
		wakeCtx := r.Context()
		wakeCtx = withWakePhaseTrace(wakeCtx, platformWakeTrace)
		wakeCtx = withWakeExclusionRecorder(wakeCtx, &wakeExclusions)
		// A thaw prefers the frozen instance this session is pinned to
		// (ADR-1151): its in-memory state is why the app keeps affinity.
		wakeCtx = sched.WithPreferredInstance(wakeCtx, preferredInstanceID)
		var cancelWakePage context.CancelFunc
		showWakePage := acceptsWakePage(r) && h.capabilityOn(CapabilityWakePage, app)
		if showWakePage {
			wakeCtx, cancelWakePage = context.WithTimeout(wakeCtx, time.Duration(api.WakePageAfterMs)*time.Millisecond)
			defer cancelWakePage()
		}
		// The semantic span encloses admission and boot coordination only. The
		// later gateway.forward span is separate, so a slow guest response does
		// not make wake latency look worse than it is.
		wakeCtx, wakeSpan := pkgtrace.StartSpan(wakeCtx, "gateway.wake",
			attribute.String("app_id", app.ID),
			attribute.String("app_plan", string(app.Plan)),
			attribute.Int("desired_instances", maxInstances),
		)
		// The wake queue orders and admits waiters by route priority.
		wakeCtx = withRoutePriorityRequest(wakeCtx, r)
		//nolint:contextcheck // request ctx at handler boundary.
		cold, wakeID, wakeMethod, err = h.ensureCapacity(wakeCtx, app.ID, app.AccountID, app.Scope, maxInstances, app.Plan, app.AutoscaleTargetRPS, sched.TriggerGateway, concurrencyConfigForApp(app))
		wakeSpan.SetAttributes(
			attribute.Bool("cold", cold),
			attribute.String("wake_id", wakeID),
			attribute.String("wake_method", wakeMethod.String()),
		)
		if err != nil {
			wakeSpan.RecordError(err)
		}
		wakeSpan.End()
		// Scheduler work used the traced wake context above. Keep the same
		// request-local trace on the downstream request so the first-byte event
		// can attach its gateway phases to the wake ID.
		if platformWakeTrace != nil {
			r = r.WithContext(withWakePhaseTrace(r.Context(), platformWakeTrace))
		}
		if err != nil {
			if h.clientLeftDuringWake(r, app) {
				return
			}
			if showWakePage && r.Context().Err() == nil && wakeCtx.Err() == context.DeadlineExceeded && errors.Is(err, context.DeadlineExceeded) && h.gate.WakeInProgress(app.ID) {
				// The caller's short wait expired, but the detached wake is
				// still alive. Record the visit and let the page's fetch/meta
				// retry land on the app without a manual reload.
				h.noteWakePageServed(r.Context(), app.ID, app.AccountID, requestIDFrom(r), time.Now())
				w.Header().Set(canonicalWakeHeader, wire.ColdWakeValue)
				writeWakePage(w, r.Header.Get("X-Faas-Wake-Id"))
				h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
				return
			}
			if trafficRevocationCause(r.Context()) != nil {
				writeTrafficRevocationError(w, r, trafficRevocationCause(r.Context()))
				h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
				return
			}
			if requestBudgetExpired(r.Context()) {
				writeRequestBudgetExceededForRequest(w, r)
				h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
				return
			}
			if !showWakePage && errors.Is(err, ErrWakeQueueWaitTimeout) && h.gate.WakeInProgress(app.ID) {
				// The platform wake wait has its own bounded allowance. Keep the
				// detached boot alive and return an explicit async result without
				// consuming or starting the guest execution budget.
				writeWakeInProgress(w, requestIDFrom(r))
				h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
				return
			}
			// The per-app gate rejects excess cold-wake followers before the
			// gateway-wide admission queue is reached. Count that outcome on
			// the same bounded admission surface so operators can distinguish
			// an app-local queue from a saturated gateway queue.
			if h.metrics != nil && errors.Is(err, ErrQueueFull) {
				h.metrics.ObserveWakeAdmission(string(app.Plan), err, false, 0)
			}
			if h.metrics != nil {
				if isWakeConcurrencyDrop(err) {
					h.metrics.ObserveConcurrencyThrottled(app.ID, api.ConcurrencyOverflowDrop)
				} else if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrWakeQueueWaitTimeout) {
					h.metrics.ObserveConcurrencyThrottled(app.ID, api.ConcurrencyOverflowQueue)
				}
			}
			// ADR-122 §Decision: kind=cache stale-on-error path.
			// On wake failure (queue full, bootstrap abort, etc.)
			// consult the cache for a stale entry BEFORE falling
			// through to writeWakeError. A stale serve on origin
			// failure is strictly better than a hard 503 — the
			// body is recent enough that the customer experience
			// stays smooth, and the alternative (503) loses both
			// the request AND the wake budget for nothing.
			h.markHealthFailure(app.ID, err)
			h.logFleetCapacityRefusal(app.ID, err)
			h.logWakeFailure(app.ID, err)
			if served, _ := h.tryServeStaleOnWakeError(w, r, app, rec); served {
				return
			}
			if reason, ok := wakeNotDispatchedReason(err); ok {
				markNotDispatched(w, r, reason)
			}
			writeRequestWakeError(w, r, err)
			h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
			return
		}
	}
	// Reconcile pressure accumulated by the app-level burst. Public snapshots
	// use deployment-scoped admissions; explicit pin URLs skip expansion.
	perVMConcurrency := effectiveVMConcurrencyLimit(app, limits)
	burstPerVM := burstScaleOutConcurrency(app, perVMConcurrency)
	waitedForBurst := false
	routing, hasPublicRouting := publicRoutingSnapshot(r.Context())
	if !exactDeployment || hasPublicRouting {
		//nolint:contextcheck // request ctx at handler boundary.
		burstWaitCtx, cancelBurstWait := context.WithTimeout(withWakeExclusionRecorder(r.Context(), &wakeExclusions), burstCapacityWait(app))
		defer cancelBurstWait()
		var burstErr error
		if hasPublicRouting {
			waitedForBurst, burstErr = h.maybePublicRoutingBurst(burstWaitCtx, app, limits.MaxConcurrency, burstPerVM, routing)
		} else {
			waitedForBurst, burstErr = h.maybeBurstCapacity(burstWaitCtx, app, limits.MaxConcurrency, burstPerVM)
		}
		if burstErr != nil {
			if errors.Is(burstErr, context.DeadlineExceeded) && r.Context().Err() == nil {
				burstErr = fmt.Errorf("%w: %w", ErrWakeQueueWaitTimeout, burstErr)
			}
			// A burst that cannot become routable within its admission policy is
			// a controlled timeout, not an upstream 502. Client disconnects
			// remain silent; genuine admission failures use the normal
			// capacity problem response.
			writeBurstCapacityError(w, r, burstErr)
			h.observe(r, rec.status, app.ID, string(app.Plan), cold, Target{})
			return
		}
	}

	// Choose from the capacity that is now ready. A pre-wake selection
	// would send every queued request to the first guest even after waiting
	// for siblings. Keep the single PickWarm call on ordinary warm traffic
	// so round-robin cursors advance only once per request.
	if !exactDeployment && (!pick.OK || waitedForBurst) {
		pick = h.pickAfterCapacity(app, preferredInstanceID, versionKey)
	}

	// Wake-fan-out (issue #556 / PR-C): when Pick landed on a
	// cold bucket in a multi-deployment app, signal the handler
	// via ColdBucket. Admit an instance on that specific
	// deployment so the retry Pick has a routable Target.
	// Bounded to ONE admit per request — sustained cold-bucket
	// hits are recovered via the next deployment_changed notify
	// that re-seeds the cache.
	if pick.ColdBucket != "" {
		if platformWakeStart.IsZero() {
			platformWakeStart = time.Now()
		}
		fanoutCtx, fanoutSpan := pkgtrace.StartSpan(withWakeExclusionRecorder(r.Context(), &wakeExclusions), "gateway.wake_fanout",
			attribute.String("app_id", app.ID),
			attribute.String("deployment_id", pick.ColdBucket),
		)
		//nolint:contextcheck // request ctx at handler boundary; this is the wake-fan-out retry branch.
		admitStart := time.Now()
		bucketWakeID, bucketMethod, atCapacity, bucketErr := h.backend.Admit(fanoutCtx, app.ID, pick.ColdBucket, app.Scope, sched.TriggerGateway, limits.MaxConcurrency)
		fanoutSpan.SetAttributes(
			attribute.String("wake_id", bucketWakeID),
			attribute.String("wake_method", bucketMethod.String()),
		)
		if bucketErr != nil {
			fanoutSpan.RecordError(bucketErr)
		}
		fanoutSpan.End()
		if bucketErr != nil {
			// Log-and-continue: the existing "warmest bucket"
			// fallback inside Pick already handled the
			// fallback path. Failure here means the cold
			// bucket won't wake this request — the next
			// notify will refresh weights.
			h.log.Warn("apid: wake-fan-out admit failed", "err", logsanitize.FieldAny(bucketErr), "deployment_id", logsanitize.Field(pick.ColdBucket))
		} else if bucketWakeID != "" {
			cold, wakeID, wakeMethod = true, bucketWakeID, bucketMethod
		}
		if bucketErr == nil && !atCapacity {
			wakeExecution.addWake(bucketWakeID, bucketMethod, time.Since(admitStart))
		} else {
			wakeExecution.ambiguous = true
		}
		pick = h.pickAfterCapacity(app, preferredInstanceID, versionKey)
	}
	if !pick.OK {
		// No routable target after ensureCapacity: schedd answered at
		// capacity for instances this gateway cannot route to yet, or every
		// cached instance was evicted since. Only a true count of live
		// instances is the customer's limit (#5709).
		wakeExecution.ambiguous = true
		var wakeErr error
		pick, wakeErr = h.settleAtCapacity(r.Context(), app, "", limits, effectiveAppConcurrencyLimit(app, limits.MaxConcurrency), func() PickResult {
			return h.pickAfterCapacity(app, preferredInstanceID, versionKey)
		})
		if wakeErr != nil {
			h.markHealthFailure(app.ID, wakeErr)
			writeBurstCapacityError(w, r, wakeErr)
			h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
			return
		}
	}
	// ADR-201 §2 (H4-68): an instance whose circuit is open is not
	// selectable. Every public request picks an exact deployment once its
	// routing is pinned (ADR-570), so the re-pick stays within that
	// deployment (ADR-091 amendment 2026-10-27, GA hardening: the check used
	// to skip every exact-deployment pick, which left public traffic outside
	// the breaker). A deployment smoke or route probe verifies one
	// deployment's instance and is never re-picked.
	if !deploymentSmoke && !routeProbe {
		repick := func() PickResult { return h.pickAfterCapacity(app, "", versionKey) }
		if exactDeployment {
			repick = func() PickResult { return pickPublicDeployment(h.backend, app.ID, exactDeploymentID, "") }
		}
		var allowed, probe bool
		pick, allowed, probe = h.selectByCircuit(app.ID, pick, repick)
		if !allowed {
			writeCircuitOpen(w)
			h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
			return
		}
		if probe {
			defer h.releaseCircuitProbe(app.ID, pick.Target.InstanceID)
		}
	}
	// The wake admission result is now known. Replace the hot default before
	// any response body is committed by the proxy.
	w.Header().Set(canonicalWakeHeader, wakeResponseValue(cold, wakeMethod))
	// Enforce the plan's per-instance request bound only after a concrete
	// target exists. A saturated target first gives the picker a chance to
	// place the request on another warm VM; when every routable VM is full,
	// the request waits under the plan's bounded capacity-admission allowance.
	var vmRelease func()
	var vmWaited bool
	queuePolicy := concurrencyAdmissionPolicy(app)
	capacityWaitCtx, cancelCapacityWait := context.WithTimeout(r.Context(), queuePolicy.MaxWait)
	defer cancelCapacityWait()
	capacityWaitStarted := time.Now()
	capacityCtx, capacitySpan := pkgtrace.StartSpan(capacityWaitCtx, "gateway.capacity_wait",
		attribute.String("app_id", app.ID),
		attribute.String("instance_id", pick.Target.InstanceID),
		attribute.Int("concurrency_per_vm", perVMConcurrency),
	)
	if preferredInstanceID == "" {
		// An instance-affinity pick stays where the session is.
		capacityCtx = h.localFirstContext(capacityCtx)
	}
	pick, vmRelease, vmWaited, err = h.acquireVMTarget(withRoutePriorityRequest(capacityCtx, r), app, pick, perVMConcurrency, exactDeploymentID, versionKey)
	capacitySpan.SetAttributes(
		attribute.Bool("waited", vmWaited),
		attribute.String("selected_instance_id", pick.Target.InstanceID),
	)
	if err != nil {
		capacitySpan.RecordError(err)
	}
	capacitySpan.End()
	if vmWaited {
		// The audit row marks the platform's per-VM bound. An app that
		// declares a lower per_instance_concurrency is full by design
		// (ADR-20261022203523); its waits are in the queue-wait metric, not
		// one events row per queued request.
		if perVMConcurrency >= limits.RequestConcurrencyBound() {
			h.emitVMConcurrencyThreshold(r.Context(), app, pick.Target, perVMConcurrency)
		}
		waitedFor := time.Since(capacityWaitStarted)
		outcome := "admitted"
		switch {
		case errors.Is(err, ErrConcurrencyQueueFull):
			outcome = "full"
		case errors.Is(err, ErrConcurrencyQueueWaitTimeout), errors.Is(err, context.DeadlineExceeded):
			outcome = "timeout"
		case errors.Is(err, context.Canceled):
			outcome = "canceled"
		case err != nil:
			outcome = "error"
		}
		if h.metrics != nil {
			h.metrics.ObserveConcurrencyQueueWait(app.ID, string(app.Plan), outcome, waitedFor)
		}
		if err == nil {
			waitedMS := waitedFor.Milliseconds()
			w.Header().Set(api.QueueWaitHeader, strconv.FormatInt(waitedMS, 10))
			w.Header().Add("Server-Timing", fmt.Sprintf("gregale_queue;dur=%d", waitedMS))
		}
	}
	if err != nil {
		if h.metrics != nil {
			if isWakeConcurrencyDrop(err) {
				h.metrics.ObserveConcurrencyThrottled(app.ID, api.ConcurrencyOverflowDrop)
			} else if errors.Is(err, ErrConcurrencyQueueFull) || errors.Is(err, ErrConcurrencyQueueWaitTimeout) {
				h.metrics.ObserveConcurrencyThrottled(app.ID, api.ConcurrencyOverflowQueue)
			}
		}
		writeBurstCapacityError(w, r, err)
		h.observe(r, rec.status, app.ID, string(app.Plan), cold, pick.Target)
		return
	}
	defer vmRelease()
	target := pick.Target
	if browserGranted {
		if target.AppID != app.ID || target.DeploymentID != app.PinnedDeploymentID {
			api.WriteProblem(w, previewBrowserDenied())
			return
		}
		if _, active := h.checkPreviewBrowserGrant(w, r, app, browserDigest); !active {
			return
		}
		rec.previewBrowserDeploymentID = target.DeploymentID
		rec.previewBrowserFailure = h.browserFailureCapture(r.Context(), r, app, target.DeploymentID, browserDigest)
		r = r.WithContext(context.WithValue(r.Context(), previewBrowserDeploymentContextKey{}, target.DeploymentID))
	}
	if enrollTrafficScopes(w, r, h.trafficRevocations, trafficrevocation.Scope{Kind: "deployment", ID: target.DeploymentID}) {
		h.observe(r, rec.status, app.ID, string(app.Plan), cold, target)
		return
	}
	servedDeploymentID = target.DeploymentID
	if waitedForBurst {
		wakeExecution.ambiguous = true
	}
	execution := wakeExecution.finish(cold || !platformWakeStart.IsZero())
	r = r.WithContext(context.WithValue(r.Context(), requestExecutionKey{}, execution))
	r = h.applyDeploymentRouteLifecycle(w, r, app, target.DeploymentID, declaredPath, declaredMethod)
	if !deploymentSmoke && app.RevisionPinTTLSeconds > 0 && target.DeploymentID != "" {
		w.Header().Set(api.RevisionHeader, target.DeploymentID)
	}
	// This is platform-authored deployment evidence and is exposed only to an
	// authenticated hosting smoke. Guest response headers with the same name
	// are stripped by forwardedResponseHeader.
	if h.authorizedDeploymentSmoke(r, app) {
		w.Header().Set(api.DeploymentIDHeader, target.DeploymentID)
		r = r.WithContext(withDeploymentSmokeResponse(r.Context(), target.DeploymentID, r.Header.Get(apihostingreceipt.PlatformSmokeTokenHeader)))
	} else if routeProbe && target.DeploymentID == probeDeploymentID {
		// The same upstream-only proof lets the prober attribute a response
		// to the probed deployment (ADR-847).
		if comparisonProbeResponse(r.Context()) != nil {
			r = r.WithContext(withServingProbeResponse(r.Context(), probeDeploymentID, requestIDFrom(r), probeToken))
		} else {
			r = r.WithContext(withDeploymentSmokeResponse(r.Context(), probeDeploymentID, probeToken))
		}
	}
	if servingProbeApp == app.ID && servingProbeApp != "" && !deploymentSmoke && !routeProbe && clientRevisionID == "" && app.PinnedDeploymentID == "" {
		r = r.WithContext(context.WithValue(r.Context(), servingProbeTokenKey{}, servingTokens[0]))
	}

	// A selected target proves the app is live, including a newly completed
	// wake. Health probes can reuse this state while the app later parks.
	h.markHealthReady(app.ID)
	// A coalesced wake can return several VMs. Correlate this newly woken
	// request with the selected VM, while keeping ordinary warm responses
	// free of cached historical wake IDs.
	if cold && wakeID != "" && target.WakeID != "" {
		wakeID = target.WakeID
	}
	// Consume the wake generation's first-byte metadata exactly once. This
	// also covers the first warm-looking browser retry after a detached wake
	// page: the cached target still carries the completed wake ID even though
	// this retry did not perform admission itself.
	r, target = h.armWakeFirstByte(r, app.ID, target, wakeID)

	// Start the customer-configurable execution budget only after upload, wake,
	// routing, and per-VM capacity admission have completed. From this point it
	// bounds the guest forward path and all propagated downstream calls.
	h.applyEdgeRuleBudget(w, r, app)
	r.Header.Del(trafficdeadline.Header)
	if !isUpgradeRequest(r) && decideProtocol(app) != "grpc" && !streamingFor(h, r, app) && stampManagedDeadline(w, r, h.trafficDeadlines, app.ID, app.AccountID) {
		h.observe(r, rec.status, app.ID, string(app.Plan), cold, target)
		return
	}

	if app.APISandboxRun && rec.sandboxPartnerKeyID != "" && !h.claimSandboxPartnerStep(w, r, rec, app, target) {
		h.observe(r, rec.status, app.ID, string(app.Plan), cold, target)
		return
	}

	// Stamp the per-instance identity on the request BEFORE proxying so
	// the per-node vmmd forwarder (issue #98 / ADR-028) can attribute
	// the HTTP bytes to this exact instance. A retry restamps for its own
	// target inside the forward closures below.
	var identity api.PlatformIdentity
	r = h.withFlagRequestAttributes(r)
	r, identity = stampTargetIdentity(r, app, target)
	requestAttrs.addIdentity(identity)

	// Semantic bridge span. The request context is passed through the existing
	// otelgrpc client instrumentation, so vmmd's forwarding server span and
	// the guest-side bridge remain children of this span. Stable identifiers
	// are used here; request paths and headers are intentionally excluded.
	forwardAttrs := pkgtrace.AppendPlatformIdentityAttributes(make([]attribute.KeyValue, 0, 14), identity)
	forwardAttrs = append(forwardAttrs,
		attribute.String("protocol", decideProtocol(app)),
		attribute.Bool("cold", cold),
	)
	forwardCtx, forwardSpan := pkgtrace.StartSpan(r.Context(), "gateway.forward", forwardAttrs...)
	forwardSpanAttrs := collectSpanAttributes(forwardSpan)
	r = r.WithContext(h.instanceNodesContext(forwardCtx, app.ID))
	defer func() {
		forwardSpanAttrs.add(attribute.Int("http.status_code", rec.status))
		forwardSpanAttrs.flush()
		forwardSpan.End()
	}()

	// Mirror fan-out (issue #72 / ADR-124 / ADR-125 PR-A3). After
	// the customer request has been routed, fan out one goroutine
	// per enabled rule (closed set: bounded by Limits.MirrorTargetsPerApp ≤
	// 3 per app). The dispatch goroutine is fire-and-forget — it
	// derives its own detached ctx (ADR-098 pattern, mirror of
	// pkg/gateway/gate.go:172-205) so the customer's request
	// cancellation never reaches the mirror. A wedged mirror VM is
	// bounded by MirrorMaxLifetimeSeconds=5. Cache miss returns
	// (nil, false) and is treated as "no mirror", not an error —
	// the notifier-driven RefreshMirrorRules populates the cache
	// asynchronously. The lookup itself does NOT block on the
	// store read.
	//
	// The dispatch needs two distinct bounded snapshots: the source request
	// body to forward to v2, and the source response body to compare with v2.
	// The request body is captured before fanout and immediately restored. The
	// response is captured by statusRecorder as v1 writes it and handed to the
	// detached goroutines through mirrorSourceCapture.
	//
	//   - sourceBody: io.ReadAll(r.Body) capped at MirrorBodySnapshotCap
	//     bytes (default 64 KiB — more than enough for status_diff
	//     detection; larger bodies still go to the source VM
	//     unbuffered).
	//   - r.Body is restored to a fresh bytes.Reader so the proxy
	//     downstream sees the full body unchanged.
	if rules, ok := h.backend.LookupMirrorRules(r.Context(), app.ID); ok && !browserGranted && !hasDevBridgeScope(r.Context()) && h.capabilityOn(CapabilityTrafficMirroring, app) { //nolint:contextcheck // request ctx at handler boundary.
		requestBody, requestBodyTruncated, restoreBody := snapshotSourceBodyWithTruncation(r)
		// snapshotSourceBody consumes the captured prefix from r.Body. Restore
		// it before the source proxy runs; deferring this until ServeHTTP exits
		// leaves Content-Length non-zero with an empty body and turns mirrored
		// POST requests into upstream cancellations/502s.
		restoreBody()
		sourceCapture := newMirrorSourceCapture()
		rec.mirrorSourceCapture = sourceCapture
		defer sourceCapture.complete()
		requestID := requestIDFrom(r)
		for _, rule := range rules {
			rule := rule
			if !rule.AllowUnsafeMethods && !safeMirrorMethod(r.Method) {
				if h.metrics != nil {
					h.metrics.ObserveMirrorDispatched(rule.AppID, rule.ID, "unsafe_method_skipped")
				}
				continue
			}
			if !shouldMirrorRequest(rule.Percent, pick.Picked) {
				continue
			}
			if requestBodyTruncated {
				if h.metrics != nil {
					h.metrics.ObserveMirrorDispatched(rule.AppID, rule.ID, "request_body_too_large")
				}
				continue
			}
			go h.dispatchMirror(r.Context(), target.InstanceID, &target, rule, snapshotRequestForMirror(r), requestBody, requestID, sourceCapture)
		}
	}

	// Customer workloads get one unambiguous client address. The inbound
	// x-faas-client-ip value is never trusted; stampTrustedClientIP derives
	// it from the already-sanitized public-to-internal X-Forwarded-For hop.
	stampTrustedClientIP(r)
	r = stampMarketCall(r)

	// Per-request wake-timing recorder (spec §6.3) installed AFTER
	// upstream stamping so the trace sees only the proxy hop, not the
	// stamping overhead.
	firstByteRec := &firstByteRecorder{}
	//nolint:contextcheck // WithFirstByteRecorder wraps context.WithValue on r.Context(); lint can't trace through the function call.
	r = r.WithContext(WithFirstByteRecorder(r.Context(), firstByteRec))
	if call := marketCallFrom(r.Context()); call != nil {
		call.firstByte = firstByteRec
	}

	if wakeID != "" {
		// Per-wake correlation handle (gaps analysis 2026-07-23). Sits
		// next to x-faas-wake so the two are co-located on every
		// response, and never set on a Phase-1 fast-path response.
		w.Header().Set("X-Faas-Wake-Id", wakeID)
	}

	// The forwarding bridge can detect a terminal vmmd/netns failure after
	// routing has already selected this target. Evict that one cache entry so
	// the next request can ask schedd for a fresh instance instead of replaying
	// the same dead target forever. The signal is internal and only set by the
	// bridge on transport/liveness failures; ordinary guest 502/503 responses
	// are therefore left untouched.
	staleContext := r.Context()
	// retireStaleTarget is shared by the plain path's signal below and by the
	// ADR-201 §1 retry loop, which reports each attempt's own failed target.
	// Extracted so both report identically — a retry that evicted differently
	// from a non-retry failure would make the two paths diverge in exactly the
	// situation an operator is trying to read.
	retireStaleTarget := func(failed Target) {
		frozen := failed.frozenRefusal
		// A frozen guest (ADR-1151) is idle, not dead: withdraw its route
		// without the stale-target quarantine or a circuit failure, so the
		// recovery admission below can thaw it under the same instance ID.
		if withdrawer, ok := h.backend.(interface {
			WithdrawInstance(appID, instanceID string)
		}); frozen && ok {
			withdrawer.WithdrawInstance(app.ID, failed.InstanceID)
		} else {
			h.recordCircuitFailure(app.ID, failed.InstanceID)
			// Evict synchronously with the transport failure so a
			// concurrent request cannot pick this known-dead target.
			// RecoverStaleTarget detaches and bounds lifecycle work in
			// the production backend; it does not inherit the client
			// cancellation even though the request context is passed in.
			if evictStaleTarget(h.backend, app.ID, failed) {
				h.log.Warn("gateway: evicted stale target", "app_id", app.ID,
					"instance_id", failed.InstanceID, "node_id", failed.NodeID)
			}
		}
		if recovery, ok := h.backend.(staleTargetRecovery); ok {
			recoveryCtx := staleContext
			if !frozen {
				// Name the dead target so schedd can ask its vmmd and fail
				// a row whose VM is gone instead of answering at capacity.
				recoveryCtx = sched.WithStaleInstanceHint(staleContext, failed.InstanceID)
			}
			recovery.RecoverStaleTarget(recoveryCtx, app.ID, app.Scope, limits.MaxConcurrency)
		}
	}
	staleSignal := &staleTargetSignal{}
	staleSignal.onStale = func() {
		failed := target
		failed.frozenRefusal = staleSignal.frozen.Load()
		retireStaleTarget(failed)
	}
	//nolint:contextcheck // withStaleTargetSignal intentionally inherits r.Context.
	r = r.WithContext(withStaleTargetSignal(r.Context(), staleSignal))

	// Streaming decision (PR-B / ADR-047). Four-way AND: the operator
	// must have opted the process in (h.streamingEnabled, set via
	// FAAS_GATEWAY_STREAMING), the per-app apps.streaming_enabled flag
	// must be true (set on build / PATCH / plan default), the
	// per-request Accept header must not opt out, AND the request
	// must NOT be an Upgrade (issue #708 / PR-3 review finding). The
	// Accept: application/json override is the customer-visible
	// contract from spec §4.1 — a client can force the buffered
	// path for one request without a per-app PATCH.
	//
	// Placement: AFTER Backend.Pick so the per-flush onFlush hook
	// has target.InstanceID to attribute egress bytes. BEFORE the
	// proxy runs so the wrapped ResponseWriter (which is both an
	// http.ResponseWriter and an http.Flusher via embed) is in
	// place when the upstream first calls Write. The wrap is
	// nil-safe in the sense that when the gate is false, w stays
	// the original ResponseWriter and the recorder is never
	// installed — the buffered path is a strict pass-through.
	//
	// Issue #708 (PR-3 review finding): an upgrade request is
	// ALWAYS long-lived; wrapping it in capWriter (which enforces
	// plan.MaxResponseBodyBytes, 100 MiB for Hobby+) would fire
	// onCap mid-WS-frame and break the WS protocol. The raw path
	// has its own 101 Switching Protocols contract that runs
	// before any body bytes flow, so the cap is meaningless on
	// the upgrade path. Skipping the wrap here keeps the WS
	// session alive past 100 MiB of cumulative response bytes.
	// ADR-102 D2 + D4: resolve the per-request streaming decision
	// once. The decision carries:
	//   - Status: the Streaming-Status enum value, stamped
	//     UNCONDITIONALLY below so buffered responses also carry
	//     the header (and pinned-SDK customers with Accept:
	//     application/json see the accept-json-downgrade variant
	//     + the advisory header per D3).
	//   - Cap: the effective response body byte cap. For non-
	//     streaming variants this is the plan-level buffered cap;
	//     for StreamingStatusStreaming it may be overridden by a
	//     matched edge rule's MaxBodyBytesStreaming field (D4).
	//   - isStreaming: the same four-conjunct predicate as the
	//     legacy streamingFor helper, used to gate the writer
	//     wrap below.
	decision, isStreaming := decideStreaming(h, r, app)

	// ADR-20261125194510: an opted-in OAuth consumer's tools/list answer
	// gets the MCP account tools. The wrapper sits under the streaming and
	// cap writers, so it sees the app's bytes as they reach the client.
	// finishAccountTools runs once the app answered; the defer covers the
	// early returns and is a no-op after it.
	w, finishAccountTools := wrapMCPAccountToolsList(w, r)
	defer finishAccountTools()
	// ADR-20261125230541: remember a session whose client takes URL
	// elicitation, for plan refusals later in it.
	w = h.wrapMCPInitialize(w, r)

	// Streaming-Status header stamp (ADR-102 D2). UNCONDITIONAL —
	// the header must land on EVERY response (streaming AND
	// buffered) so customers can self-diagnose. Precedent:
	// x-faas-request-id at handler.go:3443-3451 (also stamped
	// before any Write). Status-only; the per-endpoint cap
	// doesn't go in the header — that's surfaced via the SDK
	// probe at GET /v1/apps/{slug}/streaming-cap (D6).
	w.Header().Set(api.StreamingStatusHeader, string(decision.Status))
	rec.trafficStreamingStatus = decision.Status

	// Advisory header (ADR-102 D3). One-cycle hint for pinned-SDK
	// customers whose Accept defaults to application/json. The
	// accept-json-downgrade status already tells them what
	// happened; the advisory header names the action ("would have
	// buffered pre-D3") so a customer grepping for the migration
	// marker finds the doc. Deleted in ADR-102-followup when
	// the enum variant is retired.
	if decision.Status == api.StreamingStatusAcceptJSONDowngrade {
		w.Header().Set(api.StreamingStatusAcceptHintHeader, api.StreamingStatusAcceptHintValue)
	}

	if isStreaming {
		writeTimeout := app.Plan.ResponseWriteTimeout()
		// The request budget governs guest forwarding and the first
		// response headers. The stream forwarder detaches it once those
		// headers are committed, so the per-flush deadline remains the
		// plan's independent write-safety bound for the session.
		w = h.setupStreamingWriter(w, rec, app, target, decision.Cap, writeTimeout)
		// Internal header stamp (PR-B + PR-C / ADR-047). The
		// forwarder (pkg/gateway/forwardproxy.go) reads this to
		// switch to the bidi ForwardHTTPStream RPC and lift the
		// per-request cap/timeout on the vmmd side. Not exposed
		// to the client (the request stays on the inbound HTTP
		// path); the forwarder strips x-faas-* headers before
		// bridging so the guest never sees it.
		r.Header.Set("X-Faas-Stream", "true")
		// ADR-124: per-app wire-protocol selector stamp. Same
		// internal-header contract as x-faas-stream above —
		// the forwarder reads x-faas-protocol as
		// observability (slog.Debug "framing selection" line
		// at forwardproxy.go::fwdStreamOnceWithEvents) and as
		// the framing knob for any future bridge-side
		// consumer (filed in spec §17 G19). Set
		// unconditionally on the streaming path so a
		// streaming gRPC call carries both the stream flag
		// and the protocol flag. Note: the actual framing
		// switch (so `grpc` actually reaches the guest's
		// `:8080` as gRPC trailers) is G19 — today the
		// bridge re-frames to H1+chunked on the guest side
		// per PR #750, so the per-app selector is metadata-
		// only on the read side.
		r.Header.Set("X-Faas-Protocol", decideProtocol(app))
		// ADR-047 PR-D: bookend the streaming concurrency gauge.
		// setupStreamingWriter installs the per-flush onFlush hook
		// that increments streamFlushes; this Inc opens the
		// streamActive window, balanced by the Dec below in the
		// defer after finalFlush. The buffered path never touches
		// the gauge — buffered requests durate the response in a
		// single Go-time transfer and don't participate in the
		// streaming concurrency model.
		if h.metrics != nil {
			h.metrics.ObserveStreamStart(app.ID, string(app.Plan))
		}
	}
	// Defer the Dec with the streaming flag captured so a panic
	// between ObserveStreamStart and finalFlush still drains the
	// gauge. The streaming path is the only path that incremented;
	// the buffered path is a no-op for the Dec.
	defer func() {
		if isStreaming && h.metrics != nil {
			h.metrics.ObserveStreamEnd(app.ID, string(app.Plan))
		}
	}()

	// Include admission, queueing, and restore from the ingress timestamp.
	// Starting here measures only the proxy after the guest is already ready.
	defer h.startMCPStream(r, app, isStreaming)()
	wakeStart := start
	// Issue #676 / ADR-080: detect inbound Connection: Upgrade +
	// Upgrade: <token> requests BEFORE the plain-HTTP forwarder
	// strips the hop-by-hop headers. The raw-bytes bridge carries
	// the verbatim bytes (including the upgrade headers) into the
	// guest's netns TCP socket via the ForwardRawStream RPC, so
	// the WS / h2c / MQTT-over-WS handshake survives. The
	// detector is shared between this dispatch point and the
	// public→internal hop (pkg/gateway/internal_proxy.go) so the
	// hop-by-hop strip is bypassed on both sides.
	//
	// Gate order: isUpgradeRequest first (cheapest), then the
	// per-app flag (cheap map lookup), then the rawByNode
	// installation (the production cmd/gatewayd-internal/main.go wires
	// it; tests that don't exercise the raw path leave it nil).
	//
	// Issue #707 (PR-3 review finding): an upgrade request on an
	// app with WebSocketEnabled=false (Hobby+ customer who PATCHed
	// the flag off) OR on a deployment where the raw forwarder
	// is not wired (FAAS_GATEWAY_RAW_STREAM_ENABLED=false
	// follow-up, or a unit test) MUST short-circuit to 501 with
	// x-faas-error-reason: websocket_not_on_plan. The previous
	// fall-through to proxyByNode stripped Connection + Upgrade
	// as hop-by-hop (RFC 7230 §6.1) and returned 502 from the
	// upstream — a confusing customer-facing failure that retried
	// the WS handshake in an infinite loop. A deterministic 501
	// names the cause and the WS client can back off cleanly.
	if isUpgradeRequest(r) {
		markTrafficPhase(r.Context(), trafficValidation)
		// Issue #676 / ADR-080 follow-up, PR-B: stamp
		// (plan, metrics) onto the request context so the
		// raw forwarder can label its gateway_ws_*
		// observations without a wider public signature
		// (see pkg/gateway/upgrade.go::withWSContext).
		// h.metrics is nil in the pre-metrics test corpus;
		// withWSContext no-ops on nil so the legacy test
		// path keeps compiling.
		r = r.WithContext(withWSContext(r.Context(), app.Plan, h.metrics)) //nolint:contextcheck // request ctx is the canonical inbound ctx at the HTTP handler boundary.
		if !app.WebSocketEnabled {
			if h.metrics != nil {
				h.metrics.IncWSUpgrade(string(app.Plan), WSOutcomePlanDenied)
			}
			h.writeWebSocketNotAllowed(w, app.ID, false)
			return
		}
		if h.rawByNode == nil {
			if h.metrics != nil {
				h.metrics.IncWSUpgrade(string(app.Plan), WSOutcomeBridgeDisabled)
			}
			h.writeWebSocketNotAllowed(w, app.ID, true)
			return
		}
		if h.metrics != nil {
			h.metrics.IncWSUpgrade(string(app.Plan), WSOutcomeAccepted)
		}
		// ADR-064 wake-timeline vocab: stamp the upgrade flag so
		// downstream observability (slog fields, dashboards)
		// can distinguish raw-bytes sessions from plain HTTP
		// without re-deriving from Connection/Upgrade.
		r.Header.Set("X-Faas-Upgrade", "true")
		platformWakeTrace.markProxyStarted(time.Now())
		if h.sessionAffinity(app) {
			if _, ok := h.backend.(affinityPicker); ok {
				h.setSessionAffinityCookie(w, app.ID, target.InstanceID)
			}
		}
		recordTrafficAttempt(r.Context())
		h.armUsageCommit(r, target)
		if h.requestTelemetry != nil || h.usageOutbox != nil {
			r = r.WithContext(withRawUpgradeObservation(r.Context(), func(request *http.Request) {
				status := http.StatusSwitchingProtocols
				pendingRoute, _ := resolvePendingRouteLabel(request, status)
				elapsed := observedLatency(request, status, time.Since(startTime(request)))
				decision := trafficDecisionEvidence(request.Context(), status, false)
				h.observeCustomerRequest(request, status, string(app.Plan), cold, target, elapsed, pendingRoute, RouteLabelFrom(request), decision)
			}))
		}
		defer func() {
			if status := rec.forwardAbortStatus; status != 0 {
				h.observe(r, status, app.ID, string(app.Plan), cold, target)
			}
		}()
		h.rawByNode(target).ServeHTTP(w, r)
		// Per-request accounting still fires for the raw path
		// (issue #676 / ADR-080): the upgrade request is one
		// HTTP request for metrics purposes — the per-request
		// ObserveRequest histogram, top-N sampler, and lastSeen
		// touch all flow through observe(). What we SKIP is
		// the streamingFallbackLog (the raw path has no
		// buffered fallback concept; a WS handshake that
		// succeeded is exactly the success case the customer
		// wants). The raw forwarder emits its own
		// gateway_ws_session_duration_seconds / bytes counters
		// via evts.Platform so the session-level accounting
		// doesn't double-count.
		h.observe(r, rec.status, app.ID, string(app.Plan), cold, target)
		if !isRouteProbe(r.Context()) {
			h.recordUsageRequest(target, cold && wakeMethod == WakeMethodColdBoot)
		}
		return
	}
	// Keep the original target immutable: wake metrics, streaming hooks and
	// detached mirrors retain it. Completion belongs to the last dispatch.
	var completionTarget Target
	h.armUsageCommit(r, target)
	if h.proxyByNode != nil {
		platformWakeTrace.markProxyStarted(time.Now())
		// Issue #98 / ADR-028: Target.NodeID is the compute_node.id;
		// the forwarder dials the per-node vmmd over the overlay and
		// bridges the HTTP bytes through the instance netns via the
		// ForwardHTTPStream RPC. target stays in scope for the
		// metrics labels and observe() last-seen hook below.
		//
		// PR-C (issue #460 / ADR-053): the callback receives the
		// full Target so the forwarder can stamp
		// ForwardHTTPRequestInit.port with the per-deployment
		// override port cached at admit time.
		//
		// Issue #995 Phase 2 / ADR-121: wrap w with the buffered
		// capWriter so the forwarder surface honours the same
		// per-plan response body cap as the addr-based path
		// (cap is per-app.Plan.MaxResponseBodyBytes()). The
		// capWriter's onCap surfaces 413 problem+json if the
		// upstream Write trips the cap mid-response; the
		// connection-reset fallback that stdlib takes when Write
		// returns ErrHandlerTimeout is the hardening path firing
		// (see pkg/gateway/buffered_cap_test.go).
		planCap := app.Plan.MaxResponseBodyBytes()
		capped := h.setupBufferedCapWriter(w, r.Method, app, planCap)
		// ADR-124: per-app wire-protocol selector on the
		// buffered path. Same observability-only contract as
		// the streaming stamp above — the forwarder reads
		// x-faas-protocol as observability (slog.Debug) and
		// as the framing knob for the future bridge-side
		// consumer (G19). Set unconditionally so a buffered
		// HTTP/2 / gRPC request still carries the header for
		// the forwarder to log. The actual framing switch on
		// the inner leg is a separate file (the bridge today
		// re-frames to H1+chunked on the guest side per
		// PR #750).
		r.Header.Set("X-Faas-Protocol", decideProtocol(app))
		// ADR-201 §1. Retry only wraps the BUFFERED path: a streaming
		// response commits on its first flush, so a replay is impossible by
		// construction, and wrapping it would put a buffering writer in front
		// of the very path whose point is not to buffer. Upgrade requests
		// returned above and never reach here.
		completionTarget = h.proxyAttempt(capped, r, target, isStreaming, retireStaleTarget,
			func(w http.ResponseWriter, req *http.Request, tgt Target) {
				req, _ = stampTargetIdentity(req, app, tgt)
				req, endTracking := h.trackSlowRequest(req, app, tgt, isStreaming)
				defer endTracking()
				defer func() {
					// The terminal outcome belongs to this dispatched
					// target, including when forwarding aborts the wire.
					if status := rec.forwardAbortStatus; status != 0 {
						h.observe(req, status, app.ID, string(app.Plan), cold, tgt)
					}
				}()
				h.proxyByNode(tgt).ServeHTTP(w, req)
			}, app)
	} else {
		platformWakeTrace.markProxyStarted(time.Now())
		// Legacy addr-based path. Target.NodeID is treated as a
		// host:port by defaultProxy — preserved for tests and the
		// e2e harness without a vmmd overlay.
		//
		// Issue #995 Phase 2 / ADR-121: wrap w with the buffered
		// capWriter before the proxy runs. See the proxyByNode
		// branch above for the onCap-vs-connection-reset contract.
		planCap := app.Plan.MaxResponseBodyBytes()
		capped := h.setupBufferedCapWriter(w, r.Method, app, planCap)
		completionTarget = h.proxyAttempt(capped, r, target, isStreaming, retireStaleTarget,
			func(w http.ResponseWriter, req *http.Request, tgt Target) {
				// Only vmmd adds sealed edge-rule headers
				// (ADR-20261110210000 slice 3i); without it the
				// request would reach the app without its credential.
				if len(edgeSecretHeadersFrom(req.Context())) > 0 {
					writeForwarderProblem(w, http.StatusServiceUnavailable)
					return
				}
				req, _ = stampTargetIdentity(req, app, tgt)
				req, endTracking := h.trackSlowRequest(req, app, tgt, isStreaming)
				defer endTracking()
				h.proxyFor(tgt.NodeID, planCap).ServeHTTP(w, req)
			}, app)
	}
	// The held-back tools/list answer reaches the client before the
	// request's bytes and latency are recorded.
	finishAccountTools()
	if completionTarget.DeploymentID != "" && r.Context().Err() == nil {
		h.recordSandboxPartnerSuccess(r.Context(), app.ID, rec)
	}
	identity = platformIdentityForTarget(r.Context(), r, app, completionTarget)
	r = r.WithContext(wire.WithPlatformIdentity(r.Context(), identity))
	requestAttrs.addTarget(completionTarget)
	forwardSpanAttrs.addTarget(completionTarget)
	// ADR-733: a serving instance that answered 5xx may be captured for a
	// crash snapshot. Asynchronous and throttled; never affects this
	// response.
	h.maybeRequestCrashCapture(r, app, completionTarget, rec.status)
	// Issue #471 / ADR-047 PR-A buffered-fallback AC. The
	// per-app streaming_enabled flag (ap.StreamingEnabled,
	// propagated through pgRouter.toApp) is the load-bearing
	// signal for the fallback log — the customer asked for
	// streaming, apid's plan-gate (CodePlanStreamingNotAllowed)
	// should already have rejected the request on a non-paid
	// plan, but a misconfiguration could land a Free app with
	// streaming_enabled=true here. PR-D tightens the gate:
	//
	//   !streaming — the buffered path actually got used. A
	//     valid Hobby+ SSE on the streaming path is the
	//     normal-flush case, NOT a fallback; logging it would
	//     be a noisy false positive.
	//   app.Plan == PlanFree — the misconfig surface is
	//     specifically Free+flag. Hobby/Pro/Scale plans
	//     default streaming_enabled=true at the apid layer
	//     (per PR-A), so the buffered path on those plans is
	//     the operator's FAAS_GATEWAY_STREAMING flag being
	//     off, not a customer misconfig. Log only when both
	//     gates fire.
	//
	// The dedup in streamingFallbackLog keeps the hot path
	// allocation-free after the first observation per
	// (appID, contentType), so the log fires at most once per
	// misconfigured app.
	// streamingFallbackLog gate (ADR-102). Pre-ADR-102 this fired
	// whenever a Free app with streaming_enabled=true served a
	// text/event-stream response — the silent buffered fallback
	// that D5 closes at apid. Post-ADR-102 the gate fires on
	// plan-disallows (legacy Free rows that pre-date D5) and on
	// flag-disabled (a customer with streaming_enabled=false who
	// is hitting a text/event-stream endpoint). D3's
	// accept-json-downgrade variant does NOT fire — that case
	// streams for real, the status is informational only.
	if !isStreaming && app.StreamingEnabled &&
		app.Plan == api.PlanFree &&
		strings.HasPrefix(strings.ToLower(rec.ContentType), "text/event-stream") {
		h.streamingFallbackLog(app.ID, rec.ContentType)
	}
	// Retain the safe response-header shape for a future parked HEAD / edge
	// answer. This is deliberately after the origin leg and before observe so
	// only live responses can populate the cache.
	if !hasDevBridgeScope(r.Context()) {
		h.cacheHeadResponse(app.ID, rec)
	}
	h.recordPreAuthFailedResponse(r, rec.status)
	h.recordPreAuthTargetResponse(r, rec, app)
	if h.cacheWakeRefills != nil && (wakeID != "" || target.WakeID != "") &&
		rec.status >= 200 && rec.status < 300 && !rec.isPlatformResponse() && !deploymentSmoke && rec.cacheCheck == nil && r.Context().Err() == nil &&
		!isRouteProbe(r.Context()) && !isNonUserTriggerClass(triggerClass) {
		rec.cacheWakeRefill = h.cacheWakeRefillStart(r.Context(), app, target, completionTarget, wakeID, time.Now())
	}
	h.observe(r, rec.status, app.ID, string(app.Plan), cold, completionTarget)
	// A route probe (canary or protection-baseline health check) is the
	// platform's request, not the customer's: it is not a customer request,
	// cold boot or response byte in usage_minutes (ADR-20261121231500).
	probe := isRouteProbe(r.Context())
	if !probe {
		h.recordUsageRequest(completionTarget, cold && wakeMethod == WakeMethodColdBoot)
	}
	// PR-B residual capture. On the streaming path the per-flush
	// deltas already attributed every byte that hit the wire; the
	// one outstanding delta is the trailing slice between the
	// last periodic flush and the upstream finishing. finalFlush
	// fires one more onFlush with rec.Bytes (the cumulative
	// count) which the hook subtracts against its lastReported.
	// The buffered path short-circuits via nil-safe flusher ==
	// nil. The streaming flag is set by setupStreamingWriter
	// alongside flusher, so checking streaming here would be
	// equivalent to checking flusher != nil; we use flusher
	// directly to keep the helper self-contained.
	if rec.flusher != nil {
		rec.finalFlush()
	}
	// ADR-046 (per-instance egress metering, telemetry only):
	// record the response body bytes that egressed the gateway on
	// this instance. An app's own 4xx/5xx body egresses like any
	// other and is billed; a response the gateway wrote itself
	// (statusRecorder.isPlatformResponse) is not. nil-safe for
	// unit tests.
	if !probe {
		h.recordEgress(rec, completionTarget, app)
	}
	// A request that found no routable target went through wake admission:
	// it admitted a wake (cold, with the scheduler's method) or joined one
	// already in flight. The latter is cold on the pinned path but admitted
	// nothing, so it carries no method of its own.
	waitedOnWake := cold || !platformWakeStart.IsZero()
	if cold && wakeMethod != WakeMethodUnspecified {
		h.recordPlatformProbeWake(r, app.ID, target.InstanceID, wakeStart)
	}
	if waitedOnWake && h.metrics != nil {
		// Wake latency is "request-received to first upstream byte". The
		// wake-timing RoundTripper stamps the inbound request's recorder at
		// GotFirstResponseByte; reading it back here yields the actual wake
		// slice, not "wake + full upstream body copy" (the prior proxy return
		// measurement). On any path where the stamp never landed (proxy error
		// before headers), we fall back to the full duration with a Warn so
		// the gap is observable but the dashboard still gets a sample. The
		// platform wake series excludes such a wake instead (below).
		firstByteAt, stamped := FirstByteFrom(r)
		if !stamped {
			h.log.Warn("gateway: wake-timing first-byte stamp missing; observing full request duration",
				"app", app.ID, "node", target.NodeID, "instance", target.InstanceID)
			firstByteAt = time.Now()
		}
		traceID := traceIDFromContext(r.Context())
		// What every caller saw, including the queue behind a wake in flight.
		h.metrics.ObserveWakeRequestLatencyWithTrace(firstByteAt.Sub(wakeStart), traceID)
		// The §12 wake SLO, its per-node and platform views, the phase
		// breakdown, the cold-boot counter, locality and tier hold one sample
		// per admitted wake. Counting joiners too filed each one as
		// local_coldboot (8,497 in a 2026-10-31 load test whose 15 wakes were
		// all restores) and weighted the SLO by how many requests piled up
		// behind a wake rather than by how long the wake took.
		if cold && wakeMethod != WakeMethodUnspecified {
			h.metrics.ObserveColdBootWithTrace(app.ID, firstByteAt.Sub(wakeStart), target.NodeID, traceID)
			h.metrics.environmentRequests.observeColdBoot(r.Context(), app.ID)
			if !platformWakeStart.IsZero() {
				switch {
				case wakeExclusions.AnyStartupOOM():
					// The app ran out of memory while a wake this request
					// admitted booted it: the kernel's OOM kill, not the
					// platform, set the latency this request waited out,
					// whichever instance the final pick routed it to. The
					// app's own wake latency (above) keeps it; the phase
					// breakdown follows the SLO series it decomposes.
					// Checked before the smoke case so a candidate that OOMs
					// on its first boot still moves the startup_oom rate the
					// ADR treats as a platform signal.
					h.metrics.ObservePlatformWakeExcluded(platformWakeExcludedStartupOOM)
				case deploymentSmoke:
					// A deployment smoke verifies a candidate, not customer
					// demand. It is admitted while the candidate's first-boot
					// instance is still capturing the snapshot the smoke then
					// restores, so its wait is the deploy pipeline's
					// (2026-11-24: 24 of 32 platform wakes over 350 ms were
					// smokes; customer restores held p95 157 ms). The app's
					// own wake latency (above) keeps it.
					h.metrics.ObservePlatformWakeExcluded(platformWakeExcludedDeploymentSmoke)
				case wakeExclusions.AnySnapshotGrace():
					// The wake cold-booted inside the first minute after its
					// deployment's snapshot on that node stopped being usable
					// (a release, a failed restore, a park that queued a clean
					// recapture), while the platform makes it again
					// (api.PlatformWakeSnapshotGrace). 2026-11-30: one parked
					// app's cold boots set the public p95 at 4.9 s. A cold
					// boot after the grace counts. Checked after the startup
					// OOM and smoke cases so their own rates stay whole.
					h.metrics.ObservePlatformWakeExcluded(platformWakeExcludedSnapshotGrace)
				case !stamped:
					// The first upstream byte never arrived, so the wake has
					// no platform interval (spec §6.3): the fallback above
					// timed the whole request, the rest of the application
					// response included (2026-12-19: one such wake helped
					// flip the status page). The app's own wake latency keeps
					// it (ADR-20261219122834). Checked after the other
					// reasons so their rates stay whole.
					h.metrics.ObservePlatformWakeExcluded(platformWakeExcludedFirstByteUnstamped)
				default:
					platformLatency := firstByteAt.Sub(platformWakeStart)
					h.metrics.ObservePlatformWakeWithTrace(platformLatency, traceID)
					h.metrics.ObservePlatformWakeOverTarget(app.ID, platformLatency)
					platformWakeTrace.observe(h.metrics, firstByteAt)
				}
			}
			// Wake-locality classifier (PR scale-out readiness). Increment
			// AFTER the first-byte observation so the 350 ms measurement
			// path is unchanged. Today's outcomes are local_snapshot /
			// local_coldboot; remote_* outcomes slot in when a second
			// compute node joins.
			h.metrics.ObserveWakeLocality(wakeMethod.String())
			// Snapshot-tier counter (issue #470 / PR #470-FU-B). The
			// tier ∈ {warm, init, cold} refinement of the wake
			// outcome is produced by PR #470-FU-A (engine
			// usableSnapshotForWake). Until the engine threads the
			// tier onto the Admit response, we map the existing
			// WakeMethod to the closest tier: snapshot→init (today
			// every restored snapshot is init; warm is a refinement)
			// and cold-boot→cold. Update to the real tier field once
			// PR #470-FU-A lands; the Observe method's empty-string
			// fallback already covers the transition seam.
			h.metrics.ObserveWakeSnapshotTier(tierFromWakeMethod(wakeMethod))
		}
	}
}

// observe emits one metric increment + one structured log line per request.
// Always called exactly once on the ServeHTTP exit path; missing it would
// skew the §12 dashboard. On a 2xx response it also Touches the LastSeenSink
// keyed by InstanceID (issue #168 — per-instance attribution survives the
// multi-instance fan-out where multiple instances share a single node).
//
// ADR-093: routeLabel is the per-request route label computed
// at the post-Lookup derivation site (handler.go's `haveApp:`
// block) and stashed on the request context via withRouteLabel.
// Empty when the app is not opted in. observe() reads the
// context here so the call sites stay agnostic of the
// routeLabelSet; the empty-string sentinels mirror the
// `gateway_requests_total{app="-"}` pattern.
func (h *Handler) observe(r *http.Request, status int, appID, plan string, cold bool, target Target) {
	status = observedStatus(r, status)
	code := statusClass(status)
	requestID := requestIDFrom(r)
	// Read the stashed route label BEFORE the sentinel-coercion
	// below — the route label is independent of appID and stays
	// empty when the app is not opted in OR the request didn't
	// resolve to an app.
	routeLabel := RouteLabelFrom(r)
	// A route still waiting for a label gets it from this response
	// (ADR-20261026143210); telemetry reads the same decision below.
	pendingRoute, pendingMetrics := resolvePendingRouteLabel(r, status)
	if routeLabel == "" && pendingMetrics {
		routeLabel = pendingRoute
	}
	// Measure elapsed against the same start stamp set at the top of
	// ServeHTTP (issue #273 / ADR-042 fixed the WithStartTime dead-code
	// bug so this is now request-received → handler-return, not
	// "now() — now()").
	elapsed := observedLatency(r, status, time.Since(startTime(r)))
	h.observeMCPRequest(r, status, appID, elapsed)
	// A route probe (ADR-847) writes no customer telemetry, and the app's
	// request series are customer telemetry too: a rollout's probes (twenty a
	// minute) inflated an app's request count tenfold and diluted its error
	// rate, SLOs and error-rate alerts (ADR-20261110090000). The canary
	// counts probe results from its own record.
	//
	// A deployment smoke is left out for the same reason, and because a
	// candidate that never starts answers each of its smokes with a gateway
	// 503: one crash-looping deploy marked Networking degraded on the status
	// page while no customer request failed (2026-12-29, ADR-20261123170000
	// amendment). The deployment's own result reports that failure.
	if h.metrics != nil && !isRouteProbe(r.Context()) && !isDeploymentSmoke(r.Context()) {
		// Use placeholder labels for the unknown-host path so 404s show up on
		// the dashboard under a sentinel app_id (e.g. "-" or "").
		if appID == "" {
			appID = "-"
			plan = "-"
		}
		h.metrics.ObserveRequest(appID, plan, code)
		if platformErrorForSLO(r, status) {
			h.metrics.ObservePlatformError(appID, plan)
			ObservedRouteCarrierFrom(r.Context()).MarkUnanswered5xx()
		}
		refused := capacityRefusalForSLO(r, status)
		if refused {
			h.metrics.ObserveCapacityRefusal(appID)
		}
		class := statusClassBucket(status)
		h.metrics.environmentRequests.observe(r.Context(), appID, class, elapsed, refused)
		// Per-app full request duration histogram (issue #273 / ADR-042).
		// The class label is the 3-digit status bucketed to 2xx/3xx/4xx/5xx
		// to keep cardinality bounded — full status codes would explode
		// per-app series count past 60× the class-based set.
		// Per-app full request duration histogram with the bounded
		// deployment label (issue #273 / ADR-042 + ADR-127 §Decision
		// 4 / Debugger UX v1). The deployment id is admitted via
		// deploymentLabelSet, capped per-app at the customer's plan
		// cap (Free=0, Hobby=10, Pro=50, Scale=200 — see
		// pkg/api/limits.go:DebugTelemetryDeploymentsPerApp). Empty
		// deployment (legacy single-targetSet) routes to the ""
		// reserved sentinel without consuming capacity. Over-cap
		// collapses to "__other__". Replaces the prior
		// ObserveRequestDuration call; that helper is retained for
		// test paths that don't carry a deployment id.
		deploymentLabel := h.metrics.deploymentLabels.admit(appID, api.Plan(plan), target.DeploymentID)
		h.metrics.ObserveRequestDurationByDeploymentWithTrace(appID, class, deploymentLabel, elapsed, traceIDFromContext(r.Context()))
		// ADR-093: per-route emission. Gated on a non-empty
		// routeLabel (the routeLabelSet always returns a non-empty
		// label for an opted-in app — the empty string is the
		// reserved "no appID" sentinel and would create a
		// route="__empty__" series that nobody reads). The plan
		// for non-opt-in apps is the per-app counters above
		// (preserved per ADR-042 §1 deviation). The gateway's series
		// budget may decline a route it has no room for
		// (ADR-20261024154324).
		if routeLabel != "" && h.metrics.AdmitRouteSeries(appID, plan, routeLabel, code, class, time.Now()) {
			h.metrics.ObserveRequestRoute(appID, plan, routeLabel, code)
			h.metrics.ObserveRequestDurationRoute(appID, routeLabel, class, elapsed)
			if status >= 400 {
				h.metrics.RequestFailureRoute(appID, plan, routeLabel, code)
			}
		}
	}
	// Issue #300: feed the per-tenant rolling count for the
	// 5s gateway_top_tenant_rps sampler (cmd/gatewayd-internal/topn.go).
	// The sentinel "-" id keeps unknown-host traffic off the
	// top-N gauge (it would otherwise flood the gauge with one
	// series per scanner host). Cheap path — the sampler is
	// the only writer to the gauge; this call only bumps the
	// rolling count. Separated from the h.metrics != nil check
	// because the sampler is wired via SetTopNSample and has
	// its own nil-handling (topNSample is nil in unit tests
	// that construct Handler without metrics).
	if appID != "" && appID != "-" && h.topNSample != nil {
		h.topNSample(appID)
	}
	// Use the locally-measured elapsed (request-received → handler-return).
	// WithStartTime was dead code in the repo (issue #273 / ADR-042); the
	// WithContext call at the top of ServeHTTP now stamps the real start
	// time so the slog latency_ms field is no longer effectively ~0. Doing
	// the time.Since(startTime(r)) call here would yield the same result
	// but recomputes; `elapsed` was already measured above.
	// A warm 2xx is logged at Debug, which production does not write: build
	// the line's attributes only when the handler will take it.
	// An Info line also spends the request-log budget: past it the line is
	// not built (see requestLogBudget).
	decision := trafficDecisionEvidence(r.Context(), status, false)
	if status >= http.StatusOK && status < http.StatusMultipleChoices && decision.path == "public_http" &&
		decision.outcome == "upstream_response" && !decision.edgeResponse && !decision.deploymentPinned &&
		decision.cache != "hit" && !strings.HasPrefix(decision.cache, "stale_") &&
		target.InstanceID != "" && target.DeploymentID != "" && truncatedResponse(r) == nil && !isRouteProbe(r.Context()) {
		if backend, ok := h.backend.(*PGBackend); ok {
			backend.observeProjectRollbackResponse(r.Context(), appID, target.DeploymentID, startTime(r), time.Now())
		}
	}
	level := requestLogLevel(code, cold)
	if requestLog := h.log; requestLog != nil && requestLog.Enabled(r.Context(), level) && h.requestLogBudget.admit(level, h.metrics) {
		if suppressed := h.requestLogBudget.takeSuppressed(); suppressed > 0 {
			requestLog = requestLog.With("suppressed_before", suppressed)
		}
		if decision.path != "" {
			requestLog = requestLog.With(decision.logAttribute())
		}
		if truncated := truncatedResponse(r); truncated != nil {
			requestLog = requestLog.With("response_truncated", true, "sent_status", truncated.status, "response_bytes", truncated.Bytes)
		}
		if revision := TrafficPolicyRevision(r.Context()); revision != "" {
			requestLog = requestLog.With("traffic_policy_revision", revision)
		}
		if fields, ok := wire.FromContext(r.Context()); ok {
			requestLog = wire.WithCorrelationFields(requestLog, fields)
		} else if target.InstanceID != "" || target.DeploymentID != "" {
			identity := target.PlatformIdentity("", requestID)
			if identity.AppID == "" {
				identity.AppID = appID
			}
			requestLog = wire.WithPlatformIdentityLogger(requestLog, identity)
		}
		(&requestLogger{log: requestLog}).Log(appID, code, elapsed, cold, requestID)
	}

	// Idle reaper hook (spec §4.1): 2xx → the instance is alive. 4xx/5xx are
	// not evidence of activity (a misconfigured client can hammer a dead
	// instance with 401s forever and we'd never park it).
	//
	// A route probe (ADR-847) is platform traffic, not customer activity: it
	// still refreshes the gateway's cached target below, but it never resets
	// the idle timer. A probed app otherwise never parked, kept its RAM and
	// its billed running time, and never captured a snapshot (ADR-847
	// amendment 2026-11-19).
	if h.lastSeen != nil && status >= 200 && status < 300 && target.InstanceID != "" {
		now := time.Now()
		if !isRouteProbe(r.Context()) {
			h.lastSeen.Touch(target.InstanceID, now)
		}
		if recorder, ok := h.backend.(targetActivityRecorder); ok {
			recorder.TouchTarget(appID, target.InstanceID, now)
		}
	}
	if !rawUpgradeObserved(r.Context()) {
		h.observeCustomerRequest(r, status, plan, cold, target, elapsed, pendingRoute, routeLabel, decision)
		if appID != "" && appID != "-" && h.requestTelemetry.enabled() && !isRouteProbe(r.Context()) &&
			(accountIDFromContext(r.Context()) == uuid.Nil || appIDFromContext(r.Context()) == uuid.Nil) {
			// Counted in gateway_requests_total for an app, but with no
			// account or app ID the request recorded no telemetry row.
			h.metrics.IncRequestTelemetryUnrecorded()
		}
	}
}

func (h *Handler) observeCustomerRequest(r *http.Request, status int, plan string, cold bool, target Target, elapsed time.Duration,
	pendingRoute, routeLabel string, decision trafficDecisionSnapshot) {
	// Enqueue one request outcome at completion, or at the accepted raw
	// upgrade handshake. Unresolved apps and platform probes never emit
	// customer telemetry or usage.
	// Only the authorized confirmation probe can retain failed debugger
	// evidence, and only after an upstream response has been attested.
	comparison := comparisonProbeResponse(r.Context())
	captureComparisonFailure := comparison != nil && comparison.served.Load() && status >= 500 && status <= 599
	if (h.requestTelemetry != nil || h.usageOutbox != nil) && (!isRouteProbe(r.Context()) || captureComparisonFailure) {
		acctUUID := accountIDFromContext(r.Context())
		appUUID := appIDFromContext(r.Context())
		if acctUUID != uuid.Nil && appUUID != uuid.Nil {
			var deploymentUUID uuid.UUID
			if deploymentID := decision.telemetryDeployment(target, status); deploymentID != "" {
				deploymentUUID, _ = uuid.Parse(deploymentID)
			}
			telemetryRoute := requestTelemetryRouteFrom(r)
			if telemetryRoute == "" {
				telemetryRoute = pendingRoute
			}
			if telemetryRoute == "" {
				telemetryRoute = routeLabel
			}
			if telemetryRoute == "" {
				// Route metrics are optional; the telemetry schema requires a label.
				telemetryRoute = otherRouteLabel
			}
			if captureComparisonFailure && len(comparison.path) <= api.RouteHealthMaxPathBytes {
				telemetryRoute = http.MethodGet + " " + comparison.path
			}
			var uaFamily, referrerHost, country string
			var guestEvidence guestExecutionEvidenceSnapshot
			if h.requestTelemetry != nil {
				uaFamily, referrerHost, country = h.requestTelemetryDimensions(r)
				guestEvidence, _ = guestExecutionEvidenceFromContext(r.Context())
			}
			attr := requestUsageAttribution(r)
			consumerID, platformTenantID := attr.ConsumerID, attr.PlatformTenantID
			platformTenantSurfaceID, platformTenantJWTAuthorizationRuleID := attr.PlatformTenantSurfaceID, attr.PlatformTenantJWTAuthorizationRuleID
			requestTraceID := ""
			if h.requestTelemetry != nil {
				requestTraceID = traceIDForTelemetry(r.Context())
			}
			if h.requestTelemetry != nil && requestTraceID == "" {
				// Keep the legacy request-id fallback for deployments where the
				// OTel provider is disabled. Traced requests always use the real
				// W3C trace id so cross-service lookup is unambiguous.
				requestTraceID = telemetryTraceID(requestIDFrom(r))
			}
			execution, _ := r.Context().Value(requestExecutionKey{}).(requestExecution)
			if execution.path == "" {
				execution.path = "unknown"
			}
			requestID := requestIDFrom(r)
			publicRequestID, _ := r.Context().Value(previewTelemetryRequestIDKey{}).(string)
			servingToken, _ := r.Context().Value(servingProbeTokenKey{}).(string)
			preserveServingRequest := (servingToken != "" || captureComparisonFailure) && deploymentUUID != uuid.Nil && api.ValidPromotionServingRequestID(requestID)
			if preserveServingRequest {
				publicRequestID = requestID
			}
			row := RequestTelemetryRow{
				PublicRequestID:                      publicRequestID,
				EventID:                              uuid.New(),
				AccountID:                            acctUUID,
				AppID:                                appUUID,
				DeploymentID:                         deploymentUUID,
				Route:                                telemetryRoute,
				Method:                               api.NormalizeRequestAnalyticsMethod(r.Method),
				Status:                               status,
				LatencyMS:                            int(elapsed / time.Millisecond),
				ColdBoot:                             cold,
				TraceID:                              requestTraceID,
				ReceivedAt:                           time.Now(),
				WakeID:                               target.WakeID,
				ExecutionPath:                        execution.path,
				ExecutionWakeID:                      execution.wakeID,
				WakeWaitMS:                           int(execution.wait.Milliseconds()),
				InstanceID:                           target.InstanceID,
				UAFamily:                             uaFamily,
				ReferrerHost:                         referrerHost,
				Country:                              country,
				GuestDurationMS:                      guestEvidence.DurationMS,
				GuestRuntime:                         guestEvidence.Runtime,
				GuestOutcome:                         guestEvidence.Outcome,
				GuestErrorClass:                      guestEvidence.ErrorClass,
				FlagEvidenceJSON:                     flagEvidenceWithEdge(r.Context(), guestEvidence.FlagEvidenceJSON),
				GuestCPUTimeMS:                       guestEvidence.CPUTimeMS,
				GuestPeakRSSMB:                       guestEvidence.PeakRSSMB,
				GuestResourceUsageAvailable:          guestEvidence.ResourceUsageAvailable,
				ConsumerID:                           consumerID,
				PlatformTenantID:                     platformTenantID,
				PlatformTenantSurfaceID:              platformTenantSurfaceID,
				PlatformTenantJWTAuthorizationRuleID: platformTenantJWTAuthorizationRuleID,
				SubjectHash:                          attr.SubjectHash,
				NodeID:                               target.NodeID,
				Region:                               target.Region,
				CommitSHA:                            target.CommitSHA,
				DeploymentTag:                        target.DeploymentTag,
				DeploymentCreatedAt:                  target.DeploymentCreatedAt,
				ImageDigest:                          target.ImageDigest,
				ContentOutcome:                       contentOutcome(r.Context(), target, time.Now()),
				PlatformRefusal:                      decision.platformRefusal(status),
				DeploymentPinned:                     decision.deploymentPinned || captureComparisonFailure,
				LongLived:                            status == http.StatusSwitchingProtocols || decision.longLived(requestOutlivedBudget(r.Context())),
				exactSample:                          status >= http.StatusInternalServerError || exactRequestTelemetryFrom(r.Context()),
				preserveExact:                        preserveServingRequest,
			}
			if started, ok := StartTimeFromContext(r.Context()); ok {
				row.AdmittedMinute = started.UTC().Truncate(time.Minute)
			}
			unbillable := usageUnbillable(r, status)
			commit := usageCommitFrom(r.Context())
			if captureComparisonFailure {
				// Retain an individual debugger row without charging or counting it.
				row.UsageOutboxed, row.AnalyticsCounted = true, true
			} else if rec, _ := r.Context().Value(responseRecorderKey{}).(*statusRecorder); rec != nil && rec.forwardAbortStatus != 0 {
				// The abort outcome is telemetry. The response's existing
				// usage commit owns the financial record.
				row.UsageOutboxed = true
				if commit != nil {
					row.EventID = commit.eventID
				}
			} else if commit != nil {
				// ADR-1505: the response's completion already waited for (or
				// is aborted by) this event; never append it twice.
				row.EventID = commit.eventID
				_ = commit.commit(status, commit.writtenBytes())
				row.UsageOutboxed = true
			} else if r.Context().Value(suppressFinancialUsageKey{}) == true {
				// Rejected admissions remain visible in request telemetry but
				// cannot become billable via either the outbox or debugger fallback.
				row.UsageOutboxed = true
			} else if h.usageOutbox != nil {
				usageEvent := h.usageEvent(r, usageEventInput{eventID: row.EventID, accountID: row.AccountID, appID: row.AppID,
					attr: attr, status: status, at: row.ReceivedAt, latencyMS: row.LatencyMS, requestID: requestIDFrom(r), target: target})
				if unattributedUsage(usageEvent) {
					// ADR-234 amendment: an anonymous request with no tenant,
					// audit, or discovery evidence only bumped the
					// __anonymous__ minute aggregate, which nothing reads.
					// Skipping it removes a write transaction per request.
					// Marking it outboxed keeps the debugger fallback from
					// writing the same fact.
					row.UsageOutboxed = true
				} else if err := h.usageOutbox.Enqueue(usageEvent); err != nil {
					h.metrics.IncUsageOutboxFailure()
					h.log.Error("consumer usage outbox append failed", "err", err, "event_id", row.EventID)
					// The debugger fallback bills every row it writes, so a
					// response the guest never answered must not reach it.
					row.UsageOutboxed = unbillable
				} else {
					row.UsageOutboxed = true
				}
			} else if unbillable {
				// Without an outbox the debugger fallback is the only ledger
				// writer and bills every row; keep unanswered responses out of it.
				row.UsageOutboxed = true
			}
			h.recordRequestTelemetry(row)
			if !row.PlatformRefusal && !row.DeploymentPinned {
				h.countInstanceRoute(acctUUID, appUUID, plan, row.InstanceID, row.Route, row.Method, row.ReceivedAt, elapsed)
			}
		}
	}
}

// recordRequestTelemetry hands one row to the request telemetry recorder and
// counts it in gateway_request_telemetry_recorded_total. Every path that
// records a row goes through here, so the counter FaasRequestTelemetryUnaccounted
// reads covers public requests and service calls alike.
func (h *Handler) recordRequestTelemetry(row RequestTelemetryRow) {
	if h.requestTelemetry == nil {
		return
	}
	h.requestTelemetry.RecordFromObserve(row)
	if h.requestTelemetry.enabled() {
		h.metrics.IncRequestTelemetryRecorded()
	}
}

// traceIDFromContext returns only sampled trace IDs. Unsampled spans are not
// exported by the SDK, so linking their IDs from a metric would create a
// misleading dead-end in Grafana. Empty/invalid contexts preserve the normal
// metrics-only behavior when tracing is disabled.
func traceIDFromContext(ctx context.Context) string {
	sc := pkgtrace.SpanFromContext(ctx).SpanContext()
	if !sc.IsValid() || !sc.IsSampled() {
		return ""
	}
	return sc.TraceID().String()
}

// traceIDForTelemetry returns the valid W3C trace id even when the span is
// unsampled. Retained request evidence is the lookup surface for a customer;
// sampling must not make an otherwise correlated request undiscoverable.
func traceIDForTelemetry(ctx context.Context) string {
	sc := pkgtrace.SpanFromContext(ctx).SpanContext()
	if !sc.IsValid() {
		return ""
	}
	return sc.TraceID().String()
}

// statusClass turns an HTTP status into a 3-digit label ("200", "404", "503").
func statusClass(status int) string {
	if status < 100 || status > 999 {
		status = http.StatusInternalServerError
	}
	const digits = "0123456789"
	return string([]byte{digits[(status/100)%10], digits[(status/10)%10], digits[status%10]})
}

// statusClassBucket turns an HTTP status into a class label for the
// gateway_request_duration_seconds histogram (issue #273 / ADR-042).
// Distinct from statusClass above: that one returns the FULL 3-digit
// code (used for the counter label so dashboards can drill into e.g.
// 404 vs 503); this one buckets to the closed 5-set so a histogram
// with ~13 series per label combo stays bounded per app.
//
// The 1xx arm (issue #709 / PR-3 review finding): a successful
// WebSocket / h2c handshake returns 101 Switching Protocols via
// rawStreamOnceWithEvents; bucketing that as 5xx would inflate the
// §12 dashboard's errors panel on every successful WS upgrade.
// 100 Continue / 102 Processing / 103 Early Hints are rare on the
// public edge but follow the same pattern — informational, not
// errors.
func statusClassBucket(status int) string {
	switch {
	case status >= 100 && status < 200:
		return "1xx"
	case status >= 200 && status < 300:
		return "2xx"
	case status >= 300 && status < 400:
		return "3xx"
	case status >= 400 && status < 500:
		return "4xx"
	default:
		// 5xx and anything outside 100-599 lands in 5xx — this
		// matches the §12 dashboard's "errors" panel definition.
		return "5xx"
	}
}

// preInstantiateApps deduplicates PreInstantiateApp calls per appID.
// Issue #273 / ADR-042 — PreInstantiateApp is cheap (returns the
// existing series on repeat calls), but the sync.Map.Load+Store
// short-circuits the work entirely after first sight so the hot path
// stays allocation-free. A value-typed field on Handler: the zero
// value is valid, so NewHandlerWith doesn't need to initialise it
// (avoiding a lazy-init write that would race with parallel
// ServeHTTP readers — the load test under -race caught that).
type preInstantiateApps struct{ m sync.Map }

func (p *preInstantiateApps) seen(appID string) bool {
	_, loaded := p.m.LoadOrStore(appID, struct{}{})
	return loaded
}

// routeSetFor returns the per-app *routeLabelSet for appID,
// creating a fresh one on the first sight of an opt-in app. The
// lookup is O(1) (sync.Map.Load). Returns nil when the app is not
// opted in (enabled=false) — the caller short-circuits the
// per-route emission on nil. The map is never deleted; a full
// routeLabelSet replaces only idle, undeclared labels and deletes
// their series (ADR-20261026143210 amendment 1).
//
// Concurrency: sync.Map handles the parallel first-sight race
// correctly. Two goroutines hitting the same opt-in app for the
// first time may each create a fresh *routeLabelSet; only one
// wins the LoadOrStore. The loser's *routeLabelSet is dereferenced
// by the GC and the in-flight admit() calls it observers are
// bounded by the cap, so the loser-drop is safe.
func (h *Handler) routeSetFor(appID string, enabled bool) *routeLabelSet {
	if !enabled || appID == "" {
		return nil
	}
	if v, ok := h.routeSets.Load(appID); ok {
		return v.(*routeLabelSet)
	}
	fresh := newRouteLabelSet()
	// A replaced idle label takes its per-route series with it
	// (ADR-20261026143210 amendment 1).
	metrics := h.metrics
	fresh.onEvict = func(route string) { metrics.DropRouteSeries(appID, route) }
	actual, _ := h.routeSets.LoadOrStore(appID, fresh)
	return actual.(*routeLabelSet)
}

// recordEgress attributes response body bytes to the (instanceID,
// minute) bucket in h.egressSink. Called after the proxy ServeHTTP
// returns so the recorder has observed every body chunk that hit
// the wire. Every status the app answered counts: an app's own 404
// page or 500 body leaves the platform like any other response, and
// since gateway response bytes are billed app egress
// (ADR-20261121210517) skipping them made error statuses a free
// channel (metering review 2026-11-23). Only bytes the gateway wrote
// itself (writeForwarderProblem marks the recorder) are left out.
//
// PR-B streaming path: when the recorder is armed with a flusher
// (rec.flusher != nil, set by setupStreamingWriter), the per-flush
// onFlush hook has ALREADY recorded every byte in deltas plus the
// residual from finalFlush(). Calling recordEgress again would
// double-count (rec.Bytes + sum(deltas) = 2 × total). The streaming
// gate short-circuits the function; the buffered path remains
// unchanged.
//
// The InstanceID guard means tests that exercise only fakeBackend
// (where pick-instance is empty) skip the recording without
// crashing. The sink is nil-safe itself (RecordResponseBytes
// no-ops on a nil/empty instance id and <= 0 bytes), but the early
// return here skips the function-call overhead on the hot path.
//
// Also increments the gateway_response_bytes_total counter for the
// (app.id, app.plan) tuple. The plan label uses the same string
// cast as the rest of handler.observe; if it changes, audit the
// §12 dashboard panels to keep the join on plan stable.
func (h *Handler) recordEgress(rec *statusRecorder, target Target, app App) {
	if h == nil || rec == nil {
		return
	}
	// PR-B streaming path: per-flush + residual already covered
	// the byte accounting; suppress the once-per-response call to
	// avoid double-counting.
	if rec.flusher != nil {
		return
	}
	if rec.status < 200 || rec.isPlatformResponse() {
		return
	}
	if rec.Bytes <= 0 {
		return
	}
	if h.egressSink != nil && target.InstanceID != "" {
		h.egressSink.RecordResponseBytes(target.InstanceID, rec.Bytes)
	}
	if h.metrics != nil && app.ID != "" {
		h.metrics.ObserveResponseBytes(app.ID, string(app.Plan), rec.Bytes)
	}
}

// recordUsageRequest attributes one request that reached an instance to the
// same minute-bucketed stream as response bytes. The wake method comes from
// schedd's authoritative wake result, so restores are not mislabeled as cold
// boots merely because the request had to wake a parked instance.
func (h *Handler) recordUsageRequest(target Target, coldBoot bool) {
	if h.egressSink == nil || target.InstanceID == "" {
		return
	}
	h.egressSink.RecordRequest(target.InstanceID, coldBoot)
}

// writeAppRateLimitHeaders writes the X-RateLimit-{Limit,Remaining,Reset}
// header trio for the per-app bucket after the most recent Allow has
// consumed one token. Skips silently when Peek returns ok=false (a
// noop limiter, an unknown plan, or a bucket the limiter has not yet
// seen for this app) — the absence of the headers is the loader-side
// signal that the value is "not yet established" rather than
// "exhausted". Set on the 2xx success path so dashboards that read
// X-RateLimit-* see the post-consume value, and on the per-app 429
// path so clients can compute Retry-After from the headers without
// parsing the problem+json body.
//
// Cross-process limitation (Finding 6 / ADR-040 follow-up): in a
// multi-gatewayd-internal fleet each gatewayd-internal process keeps its own bucket;
// the value reflects this gatewayd-internal's view. ADR-040 already flagged
// this; the X-RateLimit-* contract is documented to expose rather
// than to remove the limitation. When a shared-bucket design ships
// this method moves behind a shared-state seam with the same call
// signature.
func (h *Handler) writeAppRateLimitHeaders(w http.ResponseWriter, appID string, plan api.Plan) rateLimitBucket {
	if h == nil || h.limiter == nil {
		return rateLimitBucket{}
	}
	limit, remaining, reset, ok := h.limiter.Peek(appID, plan)
	if !ok {
		return rateLimitBucket{}
	}
	w.Header().Set("X-Ratelimit-Limit", intToString(limit))
	w.Header().Set("X-Ratelimit-Remaining", intToString(remaining))
	w.Header().Set("X-Ratelimit-Reset", intToString(reset))
	return rateLimitBucket{limit: limit, remaining: remaining, ok: true}
}

// writeAccountRateLimitHeaders writes the X-AccountRateLimit-*
// header trio for the per-account bucket (ADR-040 / Finding 6).
// Distinct header family from X-RateLimit-* so generic
// X-RateLimit-* consumers (e.g. browser DevTools) don't conflate the
// two scopes. Set only on the per-account 429 path today; the
// per-account value is rarely useful to a customer on the 2xx path
// (they care about their app's bucket, not their account-wide one).
func (h *Handler) writeAccountRateLimitHeaders(w http.ResponseWriter, accountID string, plan api.Plan) rateLimitBucket {
	if h == nil || h.accountLimiter == nil || accountID == "" {
		return rateLimitBucket{}
	}
	limit, remaining, reset, ok := h.accountLimiter.PeekAccount(accountID, plan)
	if !ok {
		return rateLimitBucket{}
	}
	w.Header().Set("X-Accountratelimit-Limit", intToString(limit))
	w.Header().Set("X-Accountratelimit-Remaining", intToString(remaining))
	w.Header().Set("X-Accountratelimit-Reset", intToString(reset))
	return rateLimitBucket{limit: limit, remaining: remaining, ok: true}
}

// writeRouteRateLimitHeaders writes the X-RouteRateLimit-* header
// trio for the per-rule bucket (ADR-091 D20.5 amendment,
// issue #881). Distinct header family from X-RateLimit-* and
// X-AccountRateLimit-* so generic X-RateLimit-* consumers (e.g.
// browser DevTools) don't conflate the three scopes. Set on the
// per-rule 429 path so a customer debugging a 429 storm can see
// which throttle tripped.
//
// rps is the rule's requests_per_second (post-clamp at apid +
// post-clamp at compile); burst is the rule's burst ceiling
// (same dual-clamp story). The limiter's PeekWithParams takes
// the same rps/burst so the visible reset time uses the same
// denominator the rule actually refills at — mirroring the
// per-app + per-account paths.
//
// policy is the X-RouteRateLimit-Policy value (ADR-104 amendment
// 5, issue #881 Phase 4 H1): "route" for rules where KeyBy ∈
// {"", "none"} (back-compat default — the value pre-Phase 4
// callers expect to read), or "per-consumer" for a dimensional rule.
// The header is emitted on EVERY call site (never silently
// omitted) so dashboards that key off its presence don't break;
// pre-Phase 4 callers observed only the trio and the new header
// is additive.
func (h *Handler) writeRouteRateLimitHeaders(w http.ResponseWriter, bucketKey string, rps float64, burst int, policy string) {
	if h == nil {
		return
	}
	h.writeRouteRateLimitHeadersFromLimiter(w, h.routeLimiter, bucketKey, rps, burst, policy)
}

func (h *Handler) writeRouteRateLimitHeadersFromLimiter(w http.ResponseWriter, limiter *Limiter, bucketKey string, rps float64, burst int, policy string) rateLimitBucket {
	if limiter == nil || bucketKey == "" {
		return rateLimitBucket{}
	}
	limit, remaining, reset, ok := limiter.PeekWithParams(bucketKey, rps, float64(burst))
	if !ok {
		return rateLimitBucket{}
	}
	w.Header().Set("X-Routeratelimit-Limit", intToString(limit))
	w.Header().Set("X-Routeratelimit-Remaining", intToString(remaining))
	w.Header().Set("X-Routeratelimit-Reset", intToString(reset))
	// ADR-104 amendment 5 (issue #881 Phase 4 H1): the policy
	// hint is emitted unconditionally so dashboards that key off
	// its presence don't break; the value distinguishes the
	// route vs per-consumer bucket family without polluting
	// the existing x-faas-rate-limit-scope enum.
	if policy == "" {
		policy = rateLimitScopeRoute
	}
	w.Header().Set("X-Routeratelimit-Policy", policy)
	return rateLimitBucket{limit: limit, remaining: remaining, ok: true}
}

// intToString is a tiny strconv.Itoa shim so handler.go doesn't grow
// a strconv import for three call sites. Avoids the existing
// scheduler.go itoa(uint64) so the package keeps a single per-type
// convention.
func intToString(i int) string {
	// Local format avoids the strconv import. Negative values render
	// with a leading "-" so a Peek that observes (somehow) a negative
	// token count is visible to the client; in practice limit /
	// remaining are non-negative by construction (the floor in Peek).
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

// preInstantiateApp records appID once and delegates to
// Metrics.PreInstantiateApp. Safe on a nil h (test seam) and a nil
// Metrics (also nil-safe inside the method).
func (h *Handler) preInstantiateApp(appID string) {
	if h == nil || h.metrics == nil || appID == "" {
		return
	}
	if h.piApps.seen(appID) {
		return
	}
	h.metrics.PreInstantiateApp(appID)
}

// RouteSetForTest is the test-only seam that exposes the
// lazy-create behaviour of routeSetFor. Production must use
// the gated-with-RouteMetricsEnabled call site at the
// post-Lookup block (handler.go:2333). Exists so a unit test
// can seed a known state without standing up the full Backend +
// Edge-Rule matcher; tests should call RoutesFor on the
// returned set and AdmitForTest on the underlying *routeLabelSet.
func (h *Handler) RouteSetForTest(appID string) *routeLabelSet {
	return h.routeSetFor(appID, true)
}

// RoutesFor (ADR-093) returns a copy of the admitted route labels
// for appID, in deterministic order (insertion order via sorted
// keys). The caller is the /v1/internal/apps/{slug}/routes
// control-listener handler; the snapshot is read-only and
// allocation-bounded: at most routeLabelSetCap + reservedCount
// entries per call. Returns nil when the app is not opted in
// (Handler.routeSetFor returns nil for disabled apps) — the
// control handler renders an empty Routes array on nil so the
// dashboard can distinguish "feature off" from "no traffic yet".
//
// Concurrency: routeLabelSet.mu guards the snapshot read; the
// returned slice is a copy so the caller can iterate without
// holding the lock. Returning the underlying map directly would
// race with admit() on the hot path.
//
// Returns (routes, overflowed) so the dashboard-side caller can
// render "you have hit the 50-route cap" without counting Routes
// (which is ambiguous: 5 real routes + __route_other__ for a
// one-off wildcard probe is indistinguishable from 50 real routes
// + overflow). overflowed is true iff the app's routeLabelSet has
// reached its cap (routeLabelSetCap = 50 in production, smaller
// in tests) and additional routes are collapsing into
// __route_other__. The cap constant is exported separately as
// `routeLabelSetCap`; the function returns only the values the
// caller actually consumes (PR-B1 code-review finding: the
// earlier 3-tuple widened the surface for a value no production
// caller read).
//
// On unknown apps (routeSetFor never created the set, either
// because the app isn't opted in or because no traffic has
// reached the per-route path yet) the function returns (nil,
// false) — the caller normalises nil routes to [] and treats the
// empty state as "no data", not "below cap".
func (h *Handler) RoutesFor(appID string) (routes []string, overflowed bool) {
	if h == nil {
		return nil, false
	}
	v, ok := h.routeSets.Load(appID)
	if !ok {
		return nil, false
	}
	s := v.(*routeLabelSet)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.admitted))
	for k := range s.admitted {
		out = append(out, k)
	}
	sort.Strings(out)
	// Cap-hit is the same condition admit() checks at
	// route_label_set.go:152: len(admitted) - reservedCount >= cap.
	// Duplicated here rather than exported as a method on
	// routeLabelSet to avoid widening the type's surface (the
	// only callers are the dashboard-side wire reader and the
	// observe_route tests; both can carry the trivially-cheap
	// subtraction).
	const reservedCount = 2
	return out, len(s.admitted)-reservedCount >= s.cap
}

// statusRecorder is a thin ResponseWriter wrapper that records the HTTP status
// that was written so metrics can label without buffering headers/body.
//
// Bytes is the cumulative response body length observed via Write. Streaming
// responses (no Content-Length, Write called multiple times) accumulate the
// sum — the ADR-046 telemetry path doesn't need per-chunk fidelity, only the
// total. Negative or zero-byte callers (HEAD, 304 Not Modified, error paths
// without a body) leave Bytes at zero, which the post-proxy recording site
// treats as "no traffic to meter" (see recordEgress in ServeHTTP).
//
// ContentType (issue #471) captures the upstream response's Content-Type
// at WriteHeader time so the post-proxy site can decide whether the
// response was an SSE stream (text/event-stream) that got buffered on
// the way out. The field is read once after proxy.ServeHTTP returns.
//
// PR-B (issue #471) extends the recorder with optional streaming
// fields. The semantics: when `flusher` is nil, the recorder is a
// strict pass-through (today's buffered path) and `Write` ignores
// the onFlush hook + flush triggers. When `flusher` is non-nil
// (installed by Handler.setupStreamingWriter), `Write` calls
// maybeFlush() after the underlying write; maybeFlush triggers
// a flush when bytes-since-last-flush ≥ flushBytes
// (StreamingFlushBytesDefault, 256 KiB) OR
// time-since-last-flush ≥ flushInterval (StreamingFlushIntervalDefault,
// 200 ms) AND bytes-since-last-flush > 0. The first flush after
// WriteHeader unconditionally fires (to set the per-flush write
// deadline via http.ResponseController) and is the onFlush hook's
// caller-side gate for the per-flush tx_bytes increment. Event-stream
// and NDJSON responses bypass the byte/time window and flush after
// every non-empty write so token-sized messages are not held for the
// full interval.
//
// `streaming` is the boolean the gateway sets when it has decided
// to take the streaming path (operator flag + per-app flag +
// Accept opt-out). The handler reads it once at the post-proxy
// branch to decide whether to call finalFlush (the residual
// capture) and whether to skip the once-per-response recordEgress
// (the per-flush deltas already account for everything on the
// streaming path).
type statusRecorder struct {
	http.ResponseWriter
	status                     int
	wroteHeader                bool
	sandboxPartnerKeyID        string
	sandboxPartnerStepResponse func(int)
	// platformResponse marks a response the gateway wrote itself (a
	// forwarder problem), not the app: its bytes are not app egress.
	platformResponse bool
	// platformProblem is whether the committed headers carried
	// api.ErrorCodeHeader (prepareResponseHeaders).
	platformProblem bool
	// headerAt is when the response headers were committed: a long-lived
	// response's latency (ADR-20261109153000).
	headerAt                 time.Time
	request                  *http.Request
	Bytes                    int64
	ContentType              string
	trafficPolicyRevision    string
	trafficStreamingStatus   api.StreamingStatus
	trafficResponseContext   func() context.Context
	trafficResponseLongLived func(int) bool
	trafficResponseStop      func()
	trafficResponseCancel    context.CancelFunc
	trafficBudgetError       bool
	// Retain the origin's privacy veto before response-header rules can
	// remove it. The parked HEAD cache is shared with anonymous callers.
	headCachePrivate                         bool
	cacheCheck                               *cacheCheck
	cacheActivityAppID                       string
	cacheActivityRuleID                      string
	cacheWakeReason                          cacheWakeReason
	cacheCutoverHost, cacheCutoverDeployment string
	cacheCutoverWoke                         bool
	cacheWakeRefill                          *cacheWakeRefillStart

	// responseTruncated is set when the body passed the plan's cap after
	// the status went out (truncated_response_telemetry.go).
	responseTruncated bool
	// A forwarder abort can have a distinct outcome after headers were sent.
	forwardAbortStatus int

	// Capture the final rebound request context when the response commits.
	trafficResponseCommittedContext context.Context

	// headerOps (ADR-089 / issue #561 PR 4) is the per-request
	// list of EdgeRuleHeaderOp mutations a kind=headers rule
	// applied BEFORE the proxy leg. Applied at WriteHeader commit
	// time so the response headers are stamped on the wire BEFORE
	// the status code is sent. nil = no-op (default; tests + the
	// e2e harness without edge rules). installHeaderOps is the
	// setter the applyEdgeRuleHeaders helper calls; the ops run
	// in declared order (Cloudflare "first wins" semantics for
	// `set`).
	headerOps []EdgeRuleHeaderOp
	// Validated candidate probes must remain uncacheable after guest headers
	// and customer header rules, including gateway failures before forwarding.
	deploymentSmoke            bool
	servingProbe               bool
	previewBrowserTraffic      bool
	previewCommentFrame        bool
	previewBrowserDeploymentID string
	previewBrowserFailure      func(int)
	// sharedCachePrivate is set when an access control decided the request
	// (keepFromSharedCaches): no shared cache may store the answer.
	sharedCachePrivate bool

	// Streaming fields (PR-B, nil → buffered path). Install via
	// installFlushHook; the fields stay zero otherwise.
	flusher          http.Flusher
	onFlush          func(cumulativeBytes int64)
	lastFlushAt      time.Time
	lastFlushedBytes int64
	flushBytes       int64
	flushInterval    time.Duration
	// firstFlush sends the first chunk immediately, independently of the
	// byte/time batching thresholds and whether a write deadline is enabled.
	firstFlush bool
	// writeDeadline is the per-flush deadline installed via
	// http.ResponseController.SetWriteDeadline on the first flush
	// (and re-installed on every subsequent flush to keep the
	// deadline sliding forward — the plan enforces "no more than
	// this many seconds of blocking write per flush window").
	writeDeadline time.Duration
	// streaming is the Handle ctx-side flag: true when the gateway
	// took the streaming path on this request. Read by the post-
	// proxy site to decide whether to call finalFlush (residual
	// capture) and whether to skip the once-per-response
	// recordEgress call (the per-flush deltas already account for
	// everything on the streaming path).
	streaming bool
	// preAuthTarget is application response metadata, removed before the
	// response is committed. It is never sent to the client or logged.
	preAuthTarget      string
	preAuthTargetCount int

	// mirrorSourceCapture records the actual v1 response status and bounded
	// body. It is concurrency-safe because detached v2 goroutines consume it
	// after (or while) the source response is being written.
	mirrorSourceCapture *mirrorSourceCapture

	// usage holds a monetized request's usage commit (ADR-1505): the bytes
	// that complete the response wait until its usage is durable.
	usage               *usageCommitHolder
	upgradeUsageRefused bool
}

// Unwrap lets http.ResponseController reach the underlying server writer for
// per-chunk read deadlines during request-body admission.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// markPlatformResponse flags the statusRecorder under w (through any
// Unwrap chain) as carrying a gateway-written response. An uncommitted retry
// attempt keeps the mark itself until it commits or is discarded.
func markPlatformResponse(w http.ResponseWriter) {
	for w != nil {
		if rec, ok := w.(*statusRecorder); ok {
			// Once the app's status is on the wire the response is the
			// app's; a later platform write must not unbill it.
			if !rec.wroteHeader {
				rec.platformResponse = true
			}
			return
		}
		if rw, ok := w.(*retryWriter); ok {
			if !rw.committed {
				rw.platformResponse = true
				return
			}
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = u.Unwrap()
	}
}

// isPlatformResponse reports whether the gateway, not the app, wrote this
// response: either a writer marked it, or it carries api.ErrorCodeHeader,
// which api.WriteProblem stamps and both proxy paths strip from a guest's
// response (ADR-20261030115139). Its bytes are not billed app egress.
func (s *statusRecorder) isPlatformResponse() bool {
	if s.platformResponse {
		return true
	}
	if s.wroteHeader {
		return s.platformProblem
	}
	if s.ResponseWriter == nil {
		return false
	}
	return s.ResponseWriter.Header().Get(api.ErrorCodeHeader) != ""
}

// ProblemHTMLRequest lets the shared API problem writer negotiate the
// browser-facing error page for gateway requests. API handlers do not use this
// wrapper, so their RFC 7807 JSON responses remain unchanged.
func (s *statusRecorder) ProblemHTMLRequest() *http.Request {
	if s == nil {
		return nil
	}
	return s.request
}

// installFlushHook arms the recorder for streaming. After install,
// every Write triggers maybeFlush, and every flush fires onFlush.
// The hook is nil-safe: a nil flusher or nil onFlush silently
// no-ops on the flush attempt (the recorder still tracks Bytes
// for the buffered path).
func (s *statusRecorder) installFlushHook(flusher http.Flusher, onFlush func(int64), flushBytes int64, flushInterval, writeDeadline time.Duration) {
	if flusher == nil {
		return
	}
	s.flusher = flusher
	s.onFlush = onFlush
	s.flushBytes = flushBytes
	s.flushInterval = flushInterval
	s.writeDeadline = writeDeadline
	s.firstFlush = true
	s.streaming = true
}

// prepareResponseHeaders applies metadata and edge rules before an explicit
// status, an implicit body write, or a flush commits the response. It does not
// write to the client: a completing write or flush still needs durable usage.
func (s *statusRecorder) prepareResponseHeaders(code int) {
	if !s.wroteHeader {
		s.status = code
		s.wroteHeader = true
		s.headerAt = time.Now()
		s.mirrorSourceCapture.writeHeader(code)
		// Issue #471: capture the upstream Content-Type at header
		// commit time so the post-proxy site can detect a buffered
		// SSE response for the deprecation log. Header() returns the
		// current header map (mutable until WriteHeader fires), so
		// reading it here is race-free relative to the underlying
		// ResponseWriter.
		s.ContentType = s.ResponseWriter.Header().Get("Content-Type")
		// Who wrote the response is fixed when its headers commit; a header
		// set afterwards never unbills bytes already sent.
		s.platformProblem = s.ResponseWriter.Header().Get(api.ErrorCodeHeader) != ""
		if s.sandboxPartnerStepResponse != nil {
			s.sandboxPartnerStepResponse(code)
		}
		s.headCachePrivate = s.sharedCachePrivate || responseForbidsSharedCaching(s.Header())
		// ADR-089 / issue #561 PR 4: apply any EdgeRuleHeaderOp
		// mutations the applyEdgeRuleHeaders helper installed
		// BEFORE the status code is committed. The ops run in
		// declared order; `add` appends, `set` replaces,
		// `remove` deletes (see applyHeaderOp in handler.go).
		// Blacklist (Host, Content-Length, Transfer-Encoding,
		// Connection, x-faas-*) is enforced at apid-Validate-time
		// so we trust the slice here.
		// Read only the application's value. Edge header rules run afterward
		// and cannot impersonate or overwrite the abuse target signal.
		s.capturePreAuthTargetHeader()
		browserEvidence := s.previewBrowserDeploymentID != "" && s.Header().Get(api.DeploymentIDHeader) == s.previewBrowserDeploymentID
		proof := s.cacheCheckProof()
		for _, op := range s.headerOps {
			applyHeaderOp(s.Header(), op)
		}
		if s.previewBrowserTraffic {
			s.Header().Del(api.DeploymentIDHeader)
			if browserEvidence {
				s.Header().Set(api.DeploymentIDHeader, s.previewBrowserDeploymentID)
				if s.previewBrowserFailure != nil && code >= http.StatusInternalServerError && code <= 599 {
					s.previewBrowserFailure(code)
				}
			}
		}
		if proof != "" {
			s.Header().Set(routeprobe.CacheCheckProofHeader, proof)
			s.Header().Set("Cache-Control", "no-store")
			markSharedCachePrivate(s.Header())
		}
		s.Header().Del(preAuthTargetHeader)
		s.commitTrafficResponse(code)
		if s.trafficPolicyRevision != "" {
			s.Header().Set(TrafficPolicyRevisionHeader, s.trafficPolicyRevision)
		} else {
			s.Header().Del(TrafficPolicyRevisionHeader)
		}
		s.noteUsageLength(code)
	}
	if s.deploymentSmoke || s.servingProbe {
		s.Header().Set("Cache-Control", "no-store")
		keepRuleAnswer(s.Header(), code)
	}
	if s.previewBrowserTraffic {
		setPreviewBrowserHeaders(s.Header())
	}
	if s.previewCommentFrame {
		allowPreviewCommentFrame(s.Header())
		markSharedCachePrivate(s.Header())
	}
	if s.sharedCachePrivate || !declaresCachePolicy(s.Header()) {
		markSharedCachePrivate(s.Header())
	}
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wroteHeader && isInformationalStatus(code) {
		header := s.Header().Clone()
		for _, op := range s.headerOps {
			applyHeaderOp(header, op)
		}
		header.Del(preAuthTargetHeader)
		if s.deploymentSmoke {
			header.Set("Cache-Control", "no-store")
		}
		if s.previewBrowserTraffic {
			header.Del(api.DeploymentIDHeader)
			setPreviewBrowserHeaders(header)
		}
		writeInformationalResponse(s.ResponseWriter, code, header)
		return
	}
	if code == http.StatusSwitchingProtocols && !s.wroteHeader {
		if commit := s.usage.armed(); commit != nil && commit.commit(code, s.Bytes) != nil && commit.mustAbort() {
			// An upgrade completes the request. Publish the platform's
			// refusal before transferring ownership of the connection.
			s.upgradeUsageRefused = true
			s.platformResponse = true
			code = http.StatusServiceUnavailable
			for _, header := range []string{"Connection", "Upgrade", "Sec-WebSocket-Accept", "Sec-WebSocket-Protocol", "Sec-WebSocket-Extensions"} {
				s.Header().Del(header)
			}
			s.Header().Set("Content-Length", "0")
		}
	}
	s.prepareResponseHeaders(code)
	s.ResponseWriter.WriteHeader(code)
}

// noteUsageLength records, for an armed usage commit, how many body bytes
// complete the response.
func (s *statusRecorder) noteUsageLength(code int) {
	commit := s.usage.armed()
	if commit == nil || (code < http.StatusOK && code != http.StatusSwitchingProtocols) {
		return
	}
	method := ""
	if s.request != nil {
		method = s.request.Method
	}
	commit.noteDeclaredLength(method, code, s.Header())
}

// commitUsage makes an armed usage commit durable. It reports false when the
// response must not complete: its usage is billable and was not recorded.
func (s *statusRecorder) commitUsage(responseBytes int64) bool {
	commit := s.usage.armed()
	if commit == nil {
		return true
	}
	return commit.commit(s.status, responseBytes) == nil || !commit.mustAbort()
}

const preAuthTargetHeader = "X-Gregale-Abuse-Target"

func (s *statusRecorder) capturePreAuthTargetHeader() {
	values := s.Header().Values(preAuthTargetHeader)
	s.preAuthTargetCount = len(values)
	if len(values) == 1 {
		s.preAuthTarget = values[0]
	}
	s.Header().Del(preAuthTargetHeader)
}

// installHeaderOps (ADR-089 / issue #561 PR 4) arms the recorder
// with the kind=headers rule's response-side mutations. Called by
// applyEdgeRuleHeaders when a rule fires; nil-safe (a nil ops
// slice or a nil receiver is a no-op). The ops apply on the next
// WriteHeader call — the writer chain is unchanged (no wrapper
// insertion; we just mutate the inner Header map at commit time,
// matching the spec §4.1.2 "applied before status code" contract).
func (s *statusRecorder) installHeaderOps(ops []EdgeRuleHeaderOp) {
	if s == nil || len(ops) == 0 {
		return
	}
	// Accumulate: kind=headers, kind=cors (or the app's default CORS) and
	// validate-warn each install ops on the same request. Assigning here
	// let the last rule to fire silently discard the others — a matched
	// CORS rule dropped every kind=headers response op, and validate-warn
	// dropped Access-Control-Allow-Origin so browsers blocked the
	// response. Ops apply in install order, so a later rule still wins a
	// same-name "set". append on a nil slice copies, so the rule's own
	// slice is never aliased.
	s.headerOps = append(s.headerOps, ops...)
}

// lgtm[go/reflected-xss] false-positive: statusRecorder is a pass-through; every caller writes application/json, application/problem+json (api.WriteProblem at :326/:335/:366/:384/:906/:911/:914) or proxies to a Firecracker guest rendered via html/template. See statusRecorder doc-comment.
func (s *statusRecorder) Write(b []byte) (int, error) {
	s.prepareResponseHeaders(http.StatusOK)
	if commit := s.usage.armed(); commit != nil && commit.completes(s.Bytes, int64(len(b))) && !s.commitUsage(s.Bytes+int64(len(b))) {
		return 0, errUsageNotDurable
	}

	// lgtm[go/reflected-xss] false-positive: statusRecorder is a pass-through; every caller writes application/json, application/problem+json (api.WriteProblem at :326/:335/:366/:384/:906/:911/:914) or proxies to a Firecracker guest rendered via html/template. See statusRecorder doc-comment.
	n, err := s.ResponseWriter.Write(b)
	// bytes only advance when the underlying Write actually consumes
	// the buffer — a partial write (err != nil, n<len(b)) still counts
	// what made it to the wire, because that's what egressed. The
	// !s.hasBodyWrite guard prevents double-counting in the rare case
	// where the embedded ResponseWriter is itself wrapped; we don't
	// currently wrap a second layer so it's a no-op in practice but
	// cheap insurance for the future.
	if n > 0 {
		s.Bytes += int64(n)
		s.mirrorSourceCapture.write(b[:n])
	}
	if s.flusher != nil {
		s.maybeFlush()
	}
	return n, err
}

// Flush is the http.Flusher pass-through. The ReverseProxy doesn't
// call it directly today (the buffered path), but a streaming
// upstream that wants to push bytes between Writes can call it
// and the same onFlush hook fires. Used by Handler.finalFlush too.
// Nil-safe: returns instantly if the recorder is on the buffered
// path (no flusher installed).
func (s *statusRecorder) Flush() {
	if s.flusher != nil || strings.HasPrefix(strings.ToLower(s.contentTypeOrHeader()), "application/grpc") {
		s.prepareResponseHeaders(http.StatusOK)
	}
	if s.deploymentSmoke || s.servingProbe {
		s.Header().Set("Cache-Control", "no-store")
	}
	if commit := s.usage.armed(); commit != nil && commit.completes(s.Bytes, 0) && !s.commitUsage(s.Bytes) {
		return
	}
	if s.flusher == nil {
		// gRPC messages must reach the client while its request stream remains
		// open, including when the ordinary response streaming flag is off.
		if strings.HasPrefix(strings.ToLower(s.contentTypeOrHeader()), "application/grpc") {
			_ = http.NewResponseController(s.ResponseWriter).Flush()
		}
		return
	}
	s.doFlush()
}

// maybeFlush checks the periodic-flush triggers and calls doFlush
// when any are met. Cheap when no trigger fires: a bytes-delta
// subtract + a time.Since + a comparison.
func (s *statusRecorder) maybeFlush() {
	if s.firstFlush {
		s.doFlush()
		return
	}
	bytesDelta := s.Bytes - s.lastFlushedBytes
	if bytesDelta > 0 && flushEveryWrite(s.contentTypeOrHeader()) {
		s.doFlush()
		return
	}
	if bytesDelta >= s.flushBytes {
		s.doFlush()
		return
	}
	if bytesDelta > 0 && time.Since(s.lastFlushAt) >= s.flushInterval {
		s.doFlush()
		return
	}
}

// contentTypeOrHeader returns the response content type captured at header
// commit, falling back to the underlying header map for writers that commit
// their implicit 200 status from Write.
func (s *statusRecorder) contentTypeOrHeader() string {
	if s == nil {
		return ""
	}
	if s.ContentType != "" {
		return s.ContentType
	}
	if s.ResponseWriter == nil {
		return ""
	}
	return s.ResponseWriter.Header().Get("Content-Type")
}

// flushEveryWrite identifies protocols where buffering individual writes is
// user-visible latency. The normal byte/time window remains in place for all
// other streaming content, including binary responses.
func flushEveryWrite(contentType string) bool {
	mediaType := strings.TrimSpace(strings.ToLower(contentType))
	if i := strings.IndexByte(mediaType, ';'); i >= 0 {
		mediaType = strings.TrimSpace(mediaType[:i])
	}
	switch mediaType {
	case "text/event-stream", "application/x-ndjson":
		return true
	default:
		return false
	}
}

// doFlush is the single point that fires onFlush + pushes bytes
// to the wire. Called from maybeFlush (periodic triggers), Flush
// (explicit upstream call), and finalFlush (residual capture).
func (s *statusRecorder) doFlush() {
	s.prepareResponseHeaders(http.StatusOK)
	if commit := s.usage.armed(); commit != nil && commit.completes(s.Bytes, 0) && !s.commitUsage(s.Bytes) {
		return
	}
	if s.writeDeadline > 0 {
		// Renew the write window on every flush (ADR-047). A deadline set
		// only once cuts off a healthy stream even while it makes progress.
		// Writers without deadline support retain the server's safety net.
		controller := http.NewResponseController(s.ResponseWriter)
		_ = controller.SetWriteDeadline(time.Now().Add(s.writeDeadline))
		// An HTTP/1.1 server cancels the request context once the
		// whole-request read deadline (the listener's ReadTimeout) passes,
		// so an active stream over the HTTP/1.1 hop still ended at the
		// envelope. Slide it with the stream's idle window, which only
		// ever extends it.
		_ = controller.SetReadDeadline(time.Now().Add(streamIdleTimeout))
	}
	s.firstFlush = false
	if s.onFlush != nil {
		s.onFlush(s.Bytes)
	}
	s.flusher.Flush()
	s.lastFlushAt = time.Now()
	s.lastFlushedBytes = s.Bytes
}

// finalFlush is the residual capture. The post-proxy site calls
// this after the proxy returns on the streaming path. It fires
// onFlush one more time with the final Bytes (cumulative) so the
// per-flush tx_bytes deltas cover the trailing bytes between the
// last periodic flush and the upstream finishing. Nil-safe: no-op
// on the buffered path.
//
// The two-phase accounting (per-flush + residual) is documented
// in ADR-047; the contract is that the sum of every per-flush
// delta after proxy.ServeHTTP returns equals total egress bytes
// for the request.
func (s *statusRecorder) finalFlush() {
	if s.flusher == nil {
		return
	}
	s.doFlush()
}

// ensureCapacity (issue #168) is the request-side wake primitive.
//
// A request wakes an app only when there is no routable target. The plan's
// max_concurrency is a ceiling, not a request-per-instance target: admitting a
// new VM merely because HealthyCount < max_concurrency makes every sequential
// request cold until the ceiling is reached. Reactive scale-up belongs to the
// scheduler's signal-driven targets/scaleup workers, which have real inflight
// and RPS/CPU evidence before calling Backend.Admit.
//
// The cold path goes through the WakeGate, and the production backend's
// EnsureWarm capability delegates to schedd's cross-producer EnsureWake. This
// gives both the local gateway and other wake producers one authoritative
// single-flight operation while preserving the existing optional Backend test
// seam.
//
// Returns (cold, wakeID, method, err):
//   - cold=true on a fresh admit (one or more new instances reached RUNNING);
//     cold=false when the request hit an existing cached target with no
//     fresh admit fired.
//   - wakeID is non-empty on a fresh admit, empty when no admit fired.
//   - method reports what schedd actually did (snapshot restore or cold
//     boot) on the admitted path. WakeMethodUnspecified on
//     cold=false/at-capacity paths and on real failures.
//   - err is non-nil only on real admission failures (RAM headroom, chooser,
//     store). The benign app_concurrency_reached outcome is never lifted to
//     an error by Backend.Admit.
//
// scope (issue #272 / ADR-095 PR-B) is the per-lookup scope label
// forwarded to Backend.Admit so schedd's wake path resolves the
// preview app's deployment row (scope="pr-N") rather than the parent
// prod app's. Empty = prod (legacy). When the cold-start path calls
// coldStart and coldStart in turn calls Admit, scope is plumbed
// through both paths.
//
// trigger (ADR-123 vocabulary, ADR-196) is the wake-boot trigger stamped on
// the emitted wake.boot_started / wake.boot_completed rows. Request paths
// driven by an Internet client pass sched.TriggerGateway; the node-local
// service proxy passes sched.TriggerServiceMesh so internal fan-out is
// distinguishable from customer traffic in the wake timeline.
func (h *Handler) ensureCapacity(ctx context.Context, appID, accountID, scope string, maxConcurrency int, plan api.Plan, autoscaleTargetRPS int, trigger string, configs ...concurrencyAdmissionConfig) (cold bool, wakeID string, method WakeMethod, err error) {
	defer measureTrafficPhase(ctx, trafficWake)()
	// HealthyCount is intentionally process-local for the hot path, but an
	// empty process-local cache is not authoritative in a multi-node fleet.
	// The empty-cache reconciliation now runs inside coldStart's WakeGate
	// leader callback. That makes the whole cache-repair → wake decision one
	// single-flight operation instead of letting every request in a burst enter
	// the reconciliation path before the gate coalesces them.
	if h.backend.HealthyCount(appID) > 0 {
		return false, "", WakeMethodUnspecified, nil
	}
	var config concurrencyAdmissionConfig
	if len(configs) > 0 {
		config = configs[0]
	}
	cold, wakeID, method, err = h.coldStart(ctx, appID, accountID, scope, maxConcurrency, plan, autoscaleTargetRPS, trigger, config)
	if err != nil {
		return false, "", WakeMethodUnspecified, err
	}
	return cold, wakeID, method, nil
}

// EnsureServiceCapacity is the node-local service proxy's entry into the same
// wake machinery the public edge uses (ADR-196). A call to
// <slug>.svc.gregale for a parked app must hold and wake exactly like a
// public request does, otherwise an internal service can never scale to zero:
// its callers would see 503 on every cold call and customers would be forced
// to pin min_instances on every internal dependency.
//
// Reusing Handler.ensureCapacity — rather than giving the proxy its own
// admission path — is deliberate. The WakeGate is keyed on appID alone, so a
// public request and an internal service call that arrive for the same parked
// app coalesce into ONE restore instead of racing to create two instances.
// That coalescing is also what keeps invariant §6.2-1 (≤ max_concurrency
// instances in {WAKING, COLD_BOOTING, RUNNING}) intact across both entry
// points.
//
// The returned error is the admission error only. An at-capacity outcome is
// not an error: the caller re-reads the endpoint registry and surfaces
// "no healthy replicas" if the wake genuinely produced nothing.
func (h *Handler) EnsureServiceCapacity(ctx context.Context, app App) error {
	return h.ensureServiceCapacity(ctx, app, sched.TriggerServiceMesh)
}

// triggerServiceWakeAhead attributes ADR-977 wake-ahead restores.
const triggerServiceWakeAhead = sched.TriggerServiceWakeAhead

// ensureServiceCapacity is the shared body of service-mesh and wake-ahead
// restores. A parked target starting to wake may itself wake its measured
// targets ahead (ADR-977), up to the depth limit.
func (h *Handler) ensureServiceCapacity(ctx context.Context, app App, trigger string) error {
	ctx = withoutRequestExecution(ctx)
	limits, ok := api.LimitsFor(app.Plan)
	if !ok {
		limits = api.Limits{}
	}
	h.noteColdWake(ctx, app.ID)
	maxInstances := effectiveAppConcurrencyLimit(app, limits.MaxConcurrency)
	_, wakeID, _, err := h.ensureCapacity(ctx, app.ID, app.AccountID, app.Scope, maxInstances, app.Plan, app.AutoscaleTargetRPS, trigger, concurrencyConfigForApp(app))
	recordServiceWakeID(ctx, wakeID)
	return err
}

// EnsureServiceDeploymentCapacity restores the exact rollout cohort selected
// for a keyed service call. A warm stable revision must not make ensureCapacity
// short-circuit while the selected candidate remains parked.
func (h *Handler) EnsureServiceDeploymentCapacity(ctx context.Context, app App, deploymentID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deploymentID == "" {
		return h.EnsureServiceCapacity(ctx, app)
	}
	if pickPublicDeployment(h.backend, app.ID, deploymentID, "").OK {
		return nil
	}
	ctx = withoutRequestExecution(ctx)
	maximum := h.serviceRoutingWakeMaximum(ctx, app, deploymentID)
	wakeID, _, _, err := h.wakeDeployment(ctx, app, deploymentID, app.Scope, sched.TriggerServiceMesh, maximum)
	recordServiceWakeID(ctx, wakeID)
	return err
}

// EnsureRevisionDeploymentCapacity wakes one exact deployment for an
// owner-authorized deployment check. Like a revision-pinned public request,
// it gets the app's ceiling plus the rollout grant (ADR-199), so a
// just-released deployment can come up beside the instance still serving the
// previous one; schedd stays authoritative for the overlap.
func (h *Handler) EnsureRevisionDeploymentCapacity(ctx context.Context, app App, deploymentID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deploymentID == "" {
		return h.EnsureServiceCapacity(ctx, app)
	}
	if pickPublicDeployment(h.backend, app.ID, deploymentID, "").OK {
		return nil
	}
	ctx = withoutRequestExecution(ctx)
	maximum := h.publicRoutingWakeMaximum(app, PublicRoutingSnapshot{SelectionReason: "revision", SelectedDeploymentID: deploymentID})
	wakeID, _, _, err := h.wakeDeployment(ctx, app, deploymentID, app.Scope, sched.TriggerServiceMesh, maximum)
	recordServiceWakeID(ctx, wakeID)
	return err
}

func (h *Handler) warmTargetNeedsValidation(app App, target Target, now time.Time) bool {
	idleSeconds := app.IdleTimeoutS
	if idleSeconds <= 0 {
		if limits, ok := api.LimitsFor(app.Plan); ok {
			idleSeconds = limits.DefaultIdleTimeoutS(string(app.Type))
		}
	}
	if idleSeconds <= 0 || target.InstanceID == "" {
		return false
	}
	lastActivity := target.AddedAt
	if h.lastSeen != nil {
		if seen, ok := h.lastSeen.Get(target.InstanceID); ok && seen.After(lastActivity) {
			lastActivity = seen
		}
	}
	return lastActivity.IsZero() || !now.Before(lastActivity.Add(time.Duration(idleSeconds)*time.Second))
}

// coldStart is path 1 of ensureCapacity: HealthyCount == 0, so we go
// through the WakeGate's single-flight coalescing. shouldWake is held
// under the gate lock and re-runs HealthyCount; if a peer's admit has
// just landed, we skip the redundant cold boot.
func (h *Handler) coldStart(ctx context.Context, appID, accountID, scope string, maxConcurrency int, plan api.Plan, autoscaleTargetRPS int, trigger string, configs ...concurrencyAdmissionConfig) (bool, string, WakeMethod, error) {
	if trigger == "" {
		trigger = sched.TriggerGateway
	}
	var (
		admittedWakeID string
		cold           bool
		method         WakeMethod
	)
	acceptedAt := time.Now()
	if requestAt, ok := StartTimeFromContext(ctx); ok {
		acceptedAt = requestAt
	}
	h.beginWakePageCycle(appID, acceptedAt)
	var config concurrencyAdmissionConfig
	if len(configs) > 0 {
		config = configs[0]
	}
	policy := WakeAdmissionPolicyForAppWithWakeLimits(plan, config.overflow, config.maxQueueWaitMS, config.wakeMaxQueueDepth, config.wakeMaxQueueWaitSecs)
	if h.log != nil {
		// A request that joins a wake already in flight waits on that wake's
		// leader, which may have started before a schedd restart.
		h.log.Debug("gateway: wake gate enter", "app_id", appID, "joins_inflight", h.gate.WakeInProgress(appID), "trigger", trigger)
	}
	werr := h.gate.WaitWithPolicy(ctx, appID, accountID, policy,
		func() bool {
			// max_concurrency is a ceiling for scheduler-driven scale-up,
			// not a reason for the request path to create another VM. Once
			// any healthy target exists, this wake generation is satisfied.
			return h.backend.HealthyCount(appID) == 0
		},
		func(ctx context.Context) error {
			if h.log != nil {
				leaderStart := time.Now()
				h.log.Debug("gateway: wake leader ensure start", "app_id", appID)
				defer func() {
					h.log.Debug("gateway: wake leader ensure end", "app_id", appID, "took", time.Since(leaderStart).String())
				}()
			}
			_, hasCapacityEnsurer := h.backend.(capacityWarmEnsurer)
			_, hasWarmEnsurer := h.backend.(warmEnsurer)
			if scope == "" && (hasCapacityEnsurer || hasWarmEnsurer) && h.burstPressure != nil {
				// A RUNNING notification can make this target visible before
				// EnsureWarm returns. Publish the settling fence first so those
				// requests cannot race ahead and start sibling restores while the
				// primary restore is still completing.
				h.burstPressure.state(appID).settlingUntil.Store(time.Now().Add(burstInitialRestoreSettlingWindow).UnixNano())
			}
			// Only the WakeGate leader reaches this callback. The production
			// EnsureWarm path is already authoritative: schedd returns an
			// existing RUNNING instance or creates one under its own wake
			// coordinator. Avoid querying Postgres here first because that
			// remote read is directly on every snapshot-restore critical path.
			// Legacy and preview admission paths still need reconciliation to
			// avoid creating a duplicate instance from an empty local cache.
			if reconciler, ok := h.backend.(liveTargetReconciler); ok && (scope != "" || (!hasCapacityEnsurer && !hasWarmEnsurer)) {
				if reconcileErr := reconciler.ReconcileLiveTargets(ctx, appID); reconcileErr != nil {
					if h.log != nil {
						h.log.Warn("gateway: live target reconciliation failed", "app_id", appID, "err", reconcileErr)
					}
					h.finishWakePageCycle(ctx, appID, "")
					return reconcileErr
				} else if h.backend.HealthyCount(appID) > 0 {
					h.finishWakePageCycle(ctx, appID, "")
					return nil
				}
			}
			admit := func(admitCtx context.Context) error {
				if ensurer, ok := h.backend.(capacityWarmEnsurer); ok && scope == "" {
					id, m, atCapacity, e := h.ensureInitialWarm(admitCtx, ensurer, appID, scope, trigger, h.initialWakeDemand(appID, maxConcurrency, plan, autoscaleTargetRPS))
					if e != nil {
						return e
					}
					if atCapacity {
						h.finishWakePageCycle(admitCtx, appID, "")
						return nil
					}
					admittedWakeID, method, cold = id, m, true
					// Keep the capacity-aware production path identical to the
					// single-admit path below: publish the scheduler wake ID before
					// the first request is forwarded. Without this transition,
					// armWakeFirstByte cannot claim the cycle and silently drops the
					// per-wake proxy-first-byte event.
					h.finishWakePageCycle(admitCtx, appID, id)
					return nil
				}
				if ensurer, ok := h.backend.(warmEnsurer); ok && scope == "" {
					id, m, atCapacity, e := ensurer.EnsureWarm(admitCtx, appID, scope, trigger)
					if e != nil {
						return e
					}
					if atCapacity {
						h.finishWakePageCycle(admitCtx, appID, "")
						return nil
					}
					admittedWakeID = id
					method = m
					cold = true
					h.finishWakePageCycle(admitCtx, appID, id)
					return nil
				}
				id, m, atCapacity, e := h.backend.Admit(admitCtx, appID, "", scope, trigger, maxConcurrency)
				if e != nil {
					return e
				}
				if atCapacity {
					h.finishWakePageCycle(admitCtx, appID, "")
					return nil
				}
				admittedWakeID = id
				method = m
				cold = true
				h.finishWakePageCycle(admitCtx, appID, id)
				return nil
			}
			var admitErr error
			if h.admissionQueue == nil {
				admitErr = admit(ctx)
			} else {
				queued, wait, err := h.admissionQueue.Do(ctx, appID, accountID, string(plan), policy, admit)
				admitErr = err
				if h.metrics != nil {
					h.metrics.ObserveWakeAdmission(string(plan), admitErr, queued, wait)
				}
			}
			if admitErr != nil {
				// The detached leader owns the wake generation. If it
				// fails before an ID is returned, discard any page visits
				// so a later retry cannot attach them to a different wake.
				h.finishWakePageCycle(ctx, appID, "")
			}
			if admitErr == nil && cold {
				recordWakeResult(ctx, admittedWakeID, method)
			}
			if admitErr == nil && cold && method == WakeMethodSnapshotRestore && h.burstPressure != nil {
				h.burstPressure.state(appID).settlingUntil.Store(time.Now().Add(burstInitialRestoreSettlingWindow).UnixNano())
			}
			return admitErr
		},
		// ADR-098 C7: bootstrap-cap predicate. The detached leader
		// polls this on a 1s tick; if the queue drained (the gate
		// itself tracks waiters) and there's still no live instance,
		// the leader aborts with reason "queue_empty_no_instance"
		// instead of staying alive for the full TTL. The plan
		// MaxMinInstances check would require the coldStart path to
		// re-resolve the app; the gate's total waiter count already
		// reflects the relevant signal — the leader remains a waiter
		// while its request is waiting and reaches zero only after
		// the caller has left. coldStart only runs when the picker
		// fast-path found no live instance. onAbort bumps
		// the gateway_leader_bootstrap_aborts_total counter and
		// surfaces the abort reason on the §12 dashboard chip.
		func() bool {
			return h.gate.InflightWaiters(appID) == 0 && h.backend.HealthyCount(appID) == 0
		},
		func(reason string) {
			h.metrics.ObserveLeaderBootstrapAbort(reason)
		},
	)
	if werr != nil && config.overflow == api.ConcurrencyOverflowDrop && errors.Is(werr, ErrQueueFull) {
		werr = &WakeConcurrencyDropError{RetryAfter: policy.MaxWait}
	}
	if werr != nil {
		// A batch RPC can fail while a primary restore has already published
		// a healthy target. Expansion failure must not discard that capacity.
		// Reuse only the ordinary target cache; the picker and forwarding
		// limits below still decide whether this request can be served.
		if ctx.Err() == nil && h.backend.HealthyCount(appID) > 0 {
			return true, "", WakeMethodUnspecified, nil
		}
		return false, "", WakeMethodUnspecified, werr
	}
	return cold, admittedWakeID, method, nil
}

// pinnedDeploymentStatusReader reads an alias-pinned deployment's lifecycle
// state. It is consulted only on the refusal path, never per request.
type pinnedDeploymentStatusReader interface {
	PinnedDeploymentStatus(ctx context.Context, deploymentID string) (serving bool, label, status string, ok bool)
}

// pinnedDeploymentNotServing explains a refused deployment-alias request
// whose deployment no longer serves. production-us hunt #8: after a rollback
// superseded v2, its alias answered "App concurrency reached: max_concurrency
// is 3; 1 already live" - schedd refuses wakes of non-live deployments as
// at-capacity, and the gateway rendered that as a concurrency limit.
func (h *Handler) pinnedDeploymentNotServing(ctx context.Context, app App, deploymentID string) *api.Problem {
	if deploymentID == "" || app.PinnedDeploymentID != deploymentID {
		return nil
	}
	reader, ok := h.backend.(pinnedDeploymentStatusReader)
	if !ok {
		return nil
	}
	serving, label, status, found := reader.PinnedDeploymentStatus(ctx, deploymentID)
	if !found || serving {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Deployment not serving",
		fmt.Sprintf("deployment %s is %s and no longer serves traffic; point the alias at a live revision with `gregale deployments alias set`", label, status))
}

// writeRequestWakeError is writeWakeError for a request Handler.observe will
// count: it marks a capacity refusal first.
func writeRequestWakeError(w http.ResponseWriter, r *http.Request, err error) {
	if wakeCapacityRefusal(err) {
		markCapacityRefused(r)
	}
	markOldTabRefused(r)
	writeWakeError(w, err)
}

// wakeCapacityRefusal reports a wake error writeWakeError answers with 429
// because the app had no capacity: the drop overflow mode, a full
// concurrency queue, or the plan's concurrency reached.
func wakeCapacityRefusal(err error) bool {
	if isWakeConcurrencyDrop(err) || errors.Is(err, ErrConcurrencyQueueFull) {
		return true
	}
	var prob *api.Problem
	if !errors.As(err, &prob) || prob.Status != http.StatusTooManyRequests {
		return false
	}
	switch prob.Code {
	case api.CodeAppConcurReached, api.CodeConcurrencyThrottled, api.CodeConcurrencyQueueFull:
		return true
	}
	return false
}

func writeWakeError(w http.ResponseWriter, err error) {
	switch {
	case isWakeConcurrencyDrop(err):
		retryAfter := wakeRetryAfterSeconds(err, 1)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeConcurrencyThrottled,
			"Concurrency limit reached", "the app is configured to drop requests when its concurrency limit is saturated"))
	case errors.Is(err, ErrConcurrencyQueueFull):
		retryAfter := wakeRetryAfterSeconds(err, 1)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		w.Header().Set(api.ErrorCodeHeader, api.CodeConcurrencyQueueFull)
		problem := api.NewProblem(http.StatusTooManyRequests, api.CodeConcurrencyQueueFull,
			"Concurrency queue full", "the app's bounded warm-capacity queue is full; retry after capacity is released")
		var full *ConcurrencyQueueFullError
		if errors.As(err, &full) {
			problem = problem.WithLimit(int64(full.Limit), int64(full.Depth))
		}
		api.WriteProblem(w, problem)
	case errors.Is(err, ErrConcurrencyQueueWaitTimeout):
		retryAfter := wakeRetryAfterSeconds(err, 1)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		w.Header().Set(api.ErrorCodeHeader, api.CodeConcurrencyQueueTimeout)
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeConcurrencyQueueTimeout,
			"Concurrency queue wait expired", "no warm instance slot became available within the configured wait budget"))
	case errors.Is(err, ErrConcurrencyQueueAdmissionUnavailable):
		retryAfter := wakeRetryAfterSeconds(err, 1)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Concurrency queue temporarily unavailable", "the fleet-wide queue admission budget could not be checked; retry shortly"))
	case errors.Is(err, ErrWakeQueueWaitTimeout):
		retryAfter := wakeRetryAfterSeconds(err, 5)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Wake queue wait budget exceeded", "the app remained cold beyond its queue wait budget; retry shortly"))
	case errors.Is(err, ErrQueueFull):
		retryAfter := wakeRetryAfterSeconds(err, 5)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Briefly at capacity", "the wake queue is full; retry shortly"))
	case errors.Is(err, ErrWakeAdmissionQueueFull):
		retryAfter := wakeRetryAfterSeconds(err, 5)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Wake admission is busy", "the gateway is admitting other cold wakes; retry shortly"))
	case errors.Is(err, ErrInstanceSlotsSettling):
		w.Header().Set("Retry-After", "1")
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"App instance starting", "this app's instances are starting or stopping and none can take the request yet; retry shortly"))
	case errors.Is(err, ErrAppNotPlaced):
		w.Header().Set("Cache-Control", "no-store")
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeNoLiveDeployment,
			"App has no live deployment", "this app has nothing deployed to serve yet; its owner deploys it with `gregale deploy`"))
	case errors.Is(err, ErrBootstrapAborted):
		// ADR-098 C7: the leader aborted under the bootstrap cap
		// (queue empty AND no live instance). The customer should
		// retry — the next request finds the picker fast-path
		// still empty, so a fresh wake fires immediately.
		w.Header().Set("Retry-After", "1")
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"Leader bootstrap aborted", "no live instance and no plan floor; retry to wake"))
	default:
		var prob *api.Problem
		if errors.As(err, &prob) {
			// A budget expiry can arrive here as a canonical Problem when
			// the wake/forward layer converts its context deadline before
			// the outer middleware observes it. Preserve the edge marker
			// so the public Worker can distinguish it from a CDN/origin 504.
			if prob.Code == api.CodeRequestBudgetExceeded {
				w.Header().Set(api.ErrorCodeHeader, api.CodeRequestBudgetExceeded)
				w.Header().Set("Cache-Control", "no-store")
			}
			if prob.Code == api.CodeCapacity {
				writeFleetCapacityRefusal(w)
				return
			}
			if public, ok := publicWakeFailure(prob); ok {
				w.Header().Set("Cache-Control", "no-store")
				api.WriteProblem(w, public)
				return
			}
			api.WriteProblem(w, prob)
			return
		}
		api.WriteProblem(w, api.ErrCapacity("wake failed"))
	}
}

// publicWakeFailure is what an app's visitor sees when its instance could
// not be started. The wake error's detail is written for the app owner and
// operators: platform wake/instance ids, component names ("cold boot: vmm:
// readiness"), and for a crashed workload its last output lines, which
// routinely include connection strings and other secrets. A public caller gets
// the stable code and a generic detail; logWakeFailure keeps the original
// (production-us hunt #9: a crashing app answered every visitor with
// "500 vmmd operation failed" and the internal wake detail). 503 rather than
// 502: Cloudflare replaces 502 bodies.
func publicWakeFailure(p *api.Problem) (*api.Problem, bool) {
	switch p.Code {
	case api.CodeAppStartupCrash, api.CodeFunctionInitFailed, api.CodeAppNotListening, api.CodeAppStartupTimeout,
		api.CodeAppLoopbackBound, api.CodeAppRuntimeOOM, api.CodeAppArchMismatch, api.CodeDeployFailed:
		return api.NewProblem(http.StatusServiceUnavailable, p.Code, "App failed to start",
			"the app's process did not become ready; its owner can find the cause in the app's logs and deployment status"), true
	case "internal", api.CodeInternal:
		return api.NewProblem(http.StatusServiceUnavailable, p.Code, "App temporarily unavailable",
			"the platform could not start this app; retry shortly"), true
	}
	return nil, false
}

// logWakeFailure keeps the detail publicWakeFailure withholds from visitors,
// and the cause of an error writeWakeError answers with a bare "wake failed":
// that 503 otherwise leaves no record of why (container qualification
// 2026-10-27: a public-routing wake failed in 17 ms with nothing logged).
func (h *Handler) logWakeFailure(appID string, err error) {
	if h.log == nil || err == nil {
		return
	}
	var prob *api.Problem
	if !errors.As(err, &prob) {
		if unclassifiedWakeError(err) && !errors.Is(err, context.Canceled) {
			h.log.Warn("gateway: wake failed", "app_id", appID, "err", logsanitize.FieldAny(err))
		}
		return
	}
	if _, hidden := publicWakeFailure(prob); hidden {
		h.log.Warn("gateway: wake failed", "app_id", appID, "code", prob.Code, "detail", logsanitize.Field(prob.Detail))
	}
}

// unclassifiedWakeError reports an error writeWakeError has no answer for
// but the generic "wake failed". Keep it in step with writeWakeError's cases.
func unclassifiedWakeError(err error) bool {
	for _, known := range []error{ErrConcurrencyQueueFull, ErrConcurrencyQueueWaitTimeout,
		ErrConcurrencyQueueAdmissionUnavailable, ErrWakeQueueWaitTimeout, ErrQueueFull,
		ErrWakeAdmissionQueueFull, ErrBootstrapAborted, ErrAppNotPlaced} {
		if errors.Is(err, known) {
			return false
		}
	}
	return !isWakeConcurrencyDrop(err)
}

// fleetCapacityRetryAfterSeconds matches the gateway's own wake-queue
// refusals: capacity frees as instances park or finish waking.
const fleetCapacityRetryAfterSeconds = 5

// writeFleetCapacityRefusal answers a wake that schedd refused for fleet
// capacity (placement, per-node RAM, vCPU or host CPU). schedd's detail names
// compute nodes, their budgets and compute_nodes columns for operators, so a
// public caller gets the stable code, a generic detail and a Retry-After
// instead (production-us hunt #5, H5-30). logFleetCapacityRefusal keeps the
// operator detail.
func writeFleetCapacityRefusal(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(fleetCapacityRetryAfterSeconds))
	w.Header().Set("Cache-Control", "no-store")
	api.WriteProblem(w, api.ErrCapacity("the platform has no free capacity for this app right now; retry shortly"))
}

// logFleetCapacityRefusal records the detail writeFleetCapacityRefusal drops.
// Nothing else logs a placement refusal: schedd returns it to the caller and
// gateway_wake_admission_total counts it as a reasonless error.
func (h *Handler) logFleetCapacityRefusal(appID string, err error) {
	var prob *api.Problem
	if h.log == nil || !errors.As(err, &prob) || prob.Code != api.CodeCapacity {
		return
	}
	h.log.Warn("gateway: wake refused for fleet capacity", "app_id", appID, "detail", logsanitize.Field(prob.Detail))
}

func writeWakeInProgress(w http.ResponseWriter, requestID string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "1")
	w.Header().Set(canonicalWakeHeader, wire.ColdWakeValue)
	if requestID != "" {
		w.Header().Set(api.RequestIDHeader, requestID)
	}
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write(append(safetext.JSONObject(struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}{
		Status: http.StatusAccepted,
		Code:   api.CodeWakeInProgress,
		Title:  "App is waking",
		Detail: "retry the request after the Retry-After interval",
	}), '\n'))
}

func wakeRetryAfterSeconds(err error, fallback int) int {
	if fallback < 1 {
		fallback = 1
	}
	var retryAfter time.Duration
	var perAppFull *WakeQueueFullError
	var perAppTimeout *WakeQueueWaitTimeoutError
	var concurrencyDrop *WakeConcurrencyDropError
	var concurrencyFull *ConcurrencyQueueFullError
	var concurrencyTimeout *ConcurrencyQueueWaitTimeoutError
	var concurrencyAdmission *ConcurrencyQueueAdmissionError
	var globalFull *WakeAdmissionQueueFullError
	var globalTimeout *WakeAdmissionQueueWaitTimeoutError
	switch {
	case errors.As(err, &concurrencyDrop):
		retryAfter = concurrencyDrop.RetryAfter
	case errors.As(err, &concurrencyFull):
		retryAfter = concurrencyFull.RetryAfter
	case errors.As(err, &concurrencyTimeout):
		retryAfter = concurrencyTimeout.RetryAfter
	case errors.As(err, &concurrencyAdmission):
		retryAfter = concurrencyAdmission.RetryAfter
	case errors.As(err, &perAppFull):
		retryAfter = perAppFull.RetryAfter
	case errors.As(err, &perAppTimeout):
		retryAfter = perAppTimeout.RetryAfter
	case errors.As(err, &globalFull):
		retryAfter = globalFull.RetryAfter
	case errors.As(err, &globalTimeout):
		retryAfter = globalTimeout.RetryAfter
	default:
		return fallback
	}
	seconds := int(retryAfter / time.Second)
	if retryAfter%time.Second != 0 {
		seconds++
	}
	if seconds < 1 {
		return fallback
	}
	return seconds
}

// sharedUpstreamTransport is the single *http.Transport gatewayd-internal uses to
// proxy to all upstream microVMs. It is wrapped in a firstByteRoundTripper
// so the wake-timing trace can stamp the inbound request's recorder at
// "first upstream response byte" (spec §6.3, §12). Sharing one transport
// across requests matches Go's stdlib expectation (connection pooling
// requires a single transport per upstream) and the spec's "single public
// listener" invariant — gatewayd-internal owns this transport exclusively.
var sharedUpstreamTransport = newFirstByteRoundTripper(&http.Transport{
	ResponseHeaderTimeout: 60 * time.Second, // spec §4.1
	IdleConnTimeout:       90 * time.Second,
})

// defaultProxy returns a reverse proxy to addr (spec §4.1: 60 s to first
// response byte). The spec's "25 MB either direction" outbound cap is
// enforced at two sites (issue #995 Phase 2 / ADR-121):
//   - Downstream: setupBufferedCapWriter, installed by ServeHTTP at
//     the dispatch site once the resolved App is in scope.
//   - Upstream: this function's ModifyResponse hook wraps the
//     upstream body in io.LimitReader(body, cap+1) so the guest
//     EOFs at cap+1 bytes instead of streaming past the cap. The
//     cap parameter threads through h.proxyFor(addr, cap); cap<=0
//     disables the upstream guard.
//
// The proxy is constructed once per (addr, cap) pair; the cap is
// set by the caller at ServeHTTP time. The downstream capWriter
// emits 413 response_too_large on cap-exceeded; the upstream
// LimitReader prevents the guest from wasting CPU + egress after
// the cap fires.
func defaultProxy(addr string, cap int64) http.Handler {
	target := &url.URL{Scheme: "http", Host: addr}
	p := httputil.NewSingleHostReverseProxy(target)
	director := p.Director                 //nolint:staticcheck // SA1019: retain the qualified guest forwarding contract during the compiler patch.
	p.Director = func(req *http.Request) { //nolint:staticcheck // SA1019: supported API; Rewrite migration needs guest-contract qualification.
		director(req)
		req.Header.Del(apihostingreceipt.PlatformSmokeTokenHeader)
		req.Header.Del(apihostingreceipt.PlatformMCPContractHeader)
		req.Header.Del(apihostingreceipt.PlatformSmokeDeploymentHeader)
		req.Header.Del(apihostingreceipt.ServedResponseHeader)
	}
	p.Transport = sharedUpstreamTransport
	// Legacy addr-based forwarding uses net/http's ReverseProxy rather than
	// the gRPC stream, so consume the same runner markers in ModifyResponse.
	p.ModifyResponse = func(resp *http.Response) error {
		stripGuestEvidenceResponseHeaders(resp)
		for _, name := range []string{"Deprecation", "Sunset"} {
			if platformOwnsLifecycleHeader(resp.Request.Context(), name) {
				resp.Header.Del(name)
			}
		}
		stripGuestManagedPlatformCookiesResponseHeader(resp)
		stampDeploymentSmokeResponse(resp.Request.Context(), resp.Header)
		stampPreviewBrowserResponse(resp.Request.Context(), resp.Header)
		return nil
	}
	// Issue #995 Phase 2 / ADR-121 — the upstream guard. Wrap the
	// upstream's response body in io.LimitReader(body, cap+1) so a
	// runaway guest EOFs cleanly at cap+1 bytes instead of
	// continuing to stream into the downstream capWriter. The
	// downstream capWriter still emits 413 response_too_large on
	// its side; this hook is the upstream-side defence so the
	// guest's bytes stop flowing as soon as the cap is reached.
	//
	// cap <= 0 means no upstream guard (mirrors setupBufferedCapWriter's
	// no-op behaviour for a missing plan). The downstream capWriter
	// already guards against runaway bytes; the upstream LimitReader
	// just prevents the guest from wasting CPU + egress after the
	// cap has fired.
	if cap > 0 {
		limit := cap + 1
		previousModifyResponse := p.ModifyResponse
		p.ModifyResponse = func(resp *http.Response) error {
			if previousModifyResponse != nil {
				if err := previousModifyResponse(resp); err != nil {
					return err
				}
			}
			if resp.Body != nil {
				resp.Body = struct {
					io.Reader
					io.Closer
				}{io.LimitReader(resp.Body, limit), resp.Body}
			}
			return nil
		}
	}
	return p
}

// hostname strips any port from the Host header, lowercases it and drops a
// trailing root dot. "app.example.com." names the same host as
// "app.example.com"; keeping the dot missed the exact custom-domain row and
// host-scoped edge rules while the wildcard lookup, which trims it, still
// matched (bug hunt 32 M3).
func hostname(host string) string {
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// basicCredentialsMatch compares Basic credentials in time independent of
// which part differs and of either side's length: both values are hashed to
// SHA-256 first and both comparisons always run.
func basicCredentialsMatch(user, pass, expectedUser, expectedPass string) bool {
	gotUser, wantUser := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(expectedUser))
	gotPass, wantPass := sha256.Sum256([]byte(pass)), sha256.Sum256([]byte(expectedPass))
	userOK := subtle.ConstantTimeCompare(gotUser[:], wantUser[:])
	passOK := subtle.ConstantTimeCompare(gotPass[:], wantPass[:])
	return userOK&passOK == 1
}
