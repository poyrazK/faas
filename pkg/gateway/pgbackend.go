package gateway

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/knownhosts"
	"github.com/onebox-faas/faas/pkg/publicrouting"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
	"golang.org/x/sync/singleflight"
)

// These additive seams let newer schedd clients return authoritative
// deployment provenance without widening Scheduler's long-standing tuple
// methods (which are implemented by older test doubles and integrations).
type provenanceAdmitter interface {
	AdmitInstanceWithIdentity(ctx context.Context, appID, deploymentID, scope, trigger string) (instanceID, nodeID, deploymentIDOut, wakeID string, method int32, atCapacity bool, port int, identity api.PlatformIdentity, err error)
}

type provenanceEnsurer interface {
	EnsureWakeWithIdentity(ctx context.Context, appID, trigger string) (instanceID, nodeID, deploymentIDOut, wakeID string, method int32, port int, identity api.PlatformIdentity, err error)
}

// WarmHintFunc is the sticky-warm affinity source for the picker
// (placement scheduler PR, ADR-025). It returns the compute_node.id
// that last warmed the given app, or "" with found=false if no hint
// is available (no record, expired, or stream disconnected). A nil
// WarmHintFunc is treated as "no hint always" — the picker falls
// through to least-loaded headroom identically to a fresh install.
//
// The hint is bias, never a gate — pkg/sched/ChoosePlacement
// ignores the hint when the preferred node is saturated. ADR-005
// (cold boot must always work) is preserved at the gateway too:
// the request picker itself uses global target round-robin; the hint is
// retained for compatibility with the scheduler-affinity event stream.
type WarmHintFunc func(appID string) (nodeID string, found bool)

// Router is the Postgres-backed routing seam PGBackend reads through. It is the
// narrow slice of the state.Store the edge needs to resolve a hostname to its
// app; cmd/gatewayd-internal/adapts state.Store to it. Keeping it gateway-local (rather
// than importing pkg/state here) keeps the hot request path unit-testable with
// a fake and keeps this package's dependency surface to pkg/api only.
type Router interface {
	// ResolveHost maps a request hostname (lowercased, port-stripped) to its
	// routing app. ok=false means "no app is routed here" (a 404, not an error);
	// a non-nil error means the lookup itself failed (Postgres down). It is
	// never cached; the host policy lookup retries it and then refuses with 503.
	ResolveHost(ctx context.Context, host string) (app App, ok bool, err error)
}

// DynamicRouteHostMatcher identifies a hostname whose target must be resolved
// afresh on every request. Named-environment URLs follow a mutable live
// release and must fail closed when their environment is removed, even if an
// invalidation notification is lost.
type DynamicRouteHostMatcher interface {
	IsDynamicRouteHost(host string) bool
}

// CachedCustomDomainRouteValidator rechecks custom-domain ownership on cache
// hits. A domain may be deleted and claimed by a different scope even if its
// invalidation notification is missed.
type CachedCustomDomainRouteValidator interface {
	CachedCustomDomainRouteActive(ctx context.Context, host, appID string) (bool, error)
}

// PlatformTenantHostResolver rechecks current tenant-surface state on cached
// custom-domain hits. Implemented by the production router; legacy test
// routers without tenant surfaces keep the original cache behavior.
type PlatformTenantHostResolver interface {
	ResolvePlatformTenantHost(context.Context, string) (PlatformTenantHostBinding, bool, error)
}

type PlatformTenantHostBinding struct {
	SurfaceID string
	AppID     string
	AccountID string
	TenantID  string
	Active    bool
	Verified  bool
	Suspended bool
}

// targetSet (issue #168, placement scheduler PR) is the per-deployment
// instance cache the gateway holds. Members are unique by InstanceID; Pick
// uses one global cursor across the currently routable subset, while unready
// members remain present to consume capacity. Warm affinity remains a
// scheduler placement hint; it must not pin a healthy multi-node fleet.
//
// PR-B (issue #556): one targetSet now corresponds to one *deployment*,
// not the whole app. The app-level picker (appPicker) holds a targetSet
// per live deployment and routes traffic to one of them by
// deployment.traffic_percent.
//
// Concurrency model:
//   - subCursors and nodeOrder are retained for mutation compatibility and
//     existing cache metadata; the request picker uses the global `next`
//     cursor so different nodes participate in the same rotation.
//   - entries is read-only inside Pick (RLock); mutation happens
//     under Lock (add / remove).
//   - nodeOrder and subCursors are maintained for cache mutation compatibility
//     and older introspection; they do not affect request selection.
type targetSet struct {
	next       atomic.Uint64 // global request round-robin cursor.
	localNext  atomic.Uint64 // local-first cursor (ADR-20261102081618 §5c).
	entries    []Target
	nodeOrder  []string                  // stable node-id order for tie-break
	subCursors map[string]*atomic.Uint64 // nodeID -> per-node cursor
}

type instanceReadiness struct {
	ready   bool
	at      time.Time
	eventID int64
}

const readinessStateRetention = 5 * time.Minute

// add appends a new Target to the set, replacing any existing entry with
// the same InstanceID. Callers must hold tgtMu (Lock).
func (s *targetSet) add(t Target) {
	if t.NodeID == "" || t.InstanceID == "" {
		return
	}
	for i, e := range s.entries {
		if e.InstanceID == t.InstanceID {
			// Re-admission of a known instance — overwrite in place.
			s.entries[i] = t
			return
		}
	}
	s.entries = append(s.entries, t)
	if _, ok := s.subCursors[t.NodeID]; !ok {
		s.subCursors[t.NodeID] = &atomic.Uint64{}
		s.nodeOrder = append(s.nodeOrder, t.NodeID)
	}
}

// remove drops the entry whose InstanceID matches. Returns the new slice
// length. Callers must hold tgtMu (Lock).
func (s *targetSet) remove(instanceID string) int {
	var removedNode string
	for i, e := range s.entries {
		if e.InstanceID == instanceID {
			removedNode = e.NodeID
			s.entries = append(s.entries[:i], s.entries[i+1:]...)
			break
		}
	}
	if removedNode == "" {
		return len(s.entries)
	}
	// Lazy GC: only drop the per-node cursor when no entry remains
	// for that node. Keeps the picker hot-path free of allocations
	// for steady-state traffic.
	stillUsed := false
	for _, e := range s.entries {
		if e.NodeID == removedNode {
			stillUsed = true
			break
		}
	}
	if !stillUsed {
		delete(s.subCursors, removedNode)
		for i, n := range s.nodeOrder {
			if n == removedNode {
				s.nodeOrder = append(s.nodeOrder[:i], s.nodeOrder[i+1:]...)
				break
			}
		}
	}
	return len(s.entries)
}

// pick returns one ready Target via global round-robin. Readiness-withdrawn
// entries stay in the set for capacity accounting but are skipped here. In
// particular, equal-sized nodes must not resolve to one stable lexicographic
// winner.
//
// Callers must hold tgtMu (RLock). Empty set → ok=false. warmHint is retained
// in the signature for compatibility with the picker call sites; affinity is
// deliberately not applied at request routing time.
func (s *targetSet) pick(_ string) (Target, bool) {
	readyCount := s.routableCount()
	if readyCount == 0 {
		return Target{}, false
	}
	idx := s.next.Add(1) - 1
	wanted := int(idx % uint64(readyCount))
	for _, target := range s.entries {
		if !target.routeReady() {
			continue
		}
		if wanted == 0 {
			return target, true
		}
		wanted--
	}
	return Target{}, false
}

func (s *targetSet) routableCount() int {
	n := 0
	for _, target := range s.entries {
		if target.routeReady() {
			n++
		}
	}
	return n
}

// PGBackend is gatewayd-internal's production Backend (spec §4.1, issue #168): a
// host→app routing cache over Postgres plus schedd over gRPC for
// per-instance admission. Replaces the M4-era unwiredBackend once schedd's
// gRPC surface (ADR-018) is up.
//
// Two caches, populated on different paths:
//
//   - routes/apps: host→app_id (RouteCache, spec §4.1 10k LRU) and app_id→App
//     (plan). Filled on a Lookup miss via Router; wholesale-reset on an
//     app/domain change (Reset / FlushRoutes).
//   - targets: app_id → *targetSet. Filled by Admit (issue #168) when
//     schedd returns a fresh instance, merged by RefreshLiveTargets when
//     an out-of-band RUNNING notification publishes a service replica, and
//     mutated by EvictInstance when an instance_changed notification says
//     a specific instance parked. Production's independent placement repair
//     also replaces membership from bounded current-state snapshots.
//     Pick is the ctx-less hot path, so it must be a pure in-memory read —
//     the notify/admit paths and independent repair keep it fresh without
//     per-request DB hits.
//
// Phase 2 / Gate A: schedd resolution is per-app (apps.node_id).
// The PGBackend exposes WithAppResolver + WithClientForApp hooks so
// production wiring can hand it a per-node schedd client cache
// without changing the legacy Scheduler contract tests rely on.
// When the hooks are unset, Admit falls through to the legacy single
// schedd field — matching pre-Gate-A behaviour.
//
// PR-B (issue #556) — traffic splitting across deployments:
//
// The PGBackend's hot-path picker is per-app + per-deployment.
// apps maps appID → *appPicker. Each appPicker holds:
//
//   - weights []deploymentWeight, sorted (Percent DESC, DeploymentID ASC)
//     for stable tie-break on the cumulative-weight binary search.
//   - cum []int, the cumulative sum of weights (last entry is always 100
//     once PR-A's UpdateDeploymentTraffic has stamped Σ=100 on the row).
//   - cursor atomic.Uint64 — Pick increments it and binary-searches cum
//     with (cursor mod 100) as the slot index. O(log N) per request, where
//     N is the number of live deployments for that app (small — Pro+ canary
//     is bounded by a handful of slots per app).
//   - sets map[string]*targetSet — one per live deployment. Pick chooses
//     a deployment via the weighted stride, then hands off to its targetSet
//     for the per-node sub-cursor round-robin.
//
// Single-deployment fast path: when weights has length 1, Pick skips
// the weighted stride and goes straight to the sole targetSet's
// pick(warmHint) — byte-identical to the pre-PR-B behaviour. The
// backward-compat test (TestPGBackend_PickSingleDeployment_ByteIdenticalToLegacy)
// pins this so a pre-PR-A app sees zero behaviour change.
//
// When a request lands on a deployment with an empty targetSet (cold
// deployment, no admitted instances yet), the picker falls through
// to the largest-weight deployment's targetSet — biases warm
// deployments but does not deadlock the request. PR-C ships
// wake-fan-out to remove this fallback.
type PGBackend struct {
	projectRollbackWatches sync.Map // app ID -> *projectRollbackWatch
	trafficRevocations     atomic.Pointer[trafficrevocation.Registry]
	publicRoutingView      atomic.Pointer[publicrouting.Registry]
	workloadAdmissions     workloadAdmissionCache
	// flagKills caches each deployment's X-Faas-Flag-Kills value
	// (ADR 20261114150000 §3); nil until WithFlagKillLoader.
	flagKills *FlagKillCache
	// edgeFlags caches each app environment's edge-routed flags
	// (ADR-20261124212701); nil until WithEdgeFlagLoader.
	edgeFlags *EdgeFlagCache
	// flagCohorts caches each deployment and customer's
	// X-Faas-Flag-Cohorts value (ADR 20261119102741 §4); nil until
	// WithFlagCohortLoader.
	flagCohorts *FlagCohortCache
	// flagTenantPlans caches each customer's X-Faas-Flag-Tenant-Plan value
	// (ADR-20261217171317 §1); nil until WithFlagTenantPlanLoader.
	flagTenantPlans *FlagCohortCache
	// flagEdgeCohorts serves gregale.cohort to edge-routed flags, keyed by
	// app and environment; see WithFlagEdgeCohortLoader.
	flagEdgeCohorts *FlagCohortCache
	// consumerCredentials drops the handler's consumer credential cache
	// for an app ("" for all) on consumer_credentials_changed
	// (ADR-20261206150000); nil until SetConsumerCredentialInvalidator.
	consumerCredentials atomic.Pointer[func(appID string)]
	// boots tracks other gateways' boots in progress (at-capacity waits).
	boots   bootTracker
	router  Router
	sched   Scheduler
	log     *slog.Logger
	metrics *Metrics

	routes *RouteCache // host -> app_id (LRU)
	// rechecks keeps the warm custom-domain registry rechecks briefly.
	rechecks *routeRecheckMemo
	// stale (ADR-190) is the last-known-good host -> App tier consulted
	// only when the Router errors. See stale_routes.go.
	stale *staleRoutes
	// misses remembers hosts that route nowhere and budgets reads of hosts
	// this gateway has never seen route. See route_miss_guard.go.
	misses *routeMissGuard

	appsMu sync.RWMutex
	apps   map[string]App // app_id -> App (plan)

	// warmHint is the sticky-warm affinity source for the picker
	// (placement scheduler PR, ADR-025). nil = no hint; pick() falls
	// through to per-node healthyCount scoring. Set via WithWarmHint.
	warmHint WarmHintFunc

	tgtMu sync.RWMutex
	// appsPicker (PR-B / issue #556) is the hot-path app_id → *appPicker cache.
	// Each appPicker holds one *targetSet per live deployment of the app,
	// plus the weighted-pick state. Pre-PR-B code used `targets
	// map[string]*targetSet`; the new shape preserves the per-instance
	// round-robin (targetSet.pick) while adding the per-deployment
	// weighted stride. PR-B keeps targetSet.pick unchanged.
	appsPicker map[string]*appPicker

	// store (PR-B / issue #556) is the gateway-side seam for the
	// RefreshDeploymentWeights notify handler. nil = no refresh; the
	// picker retains its initial weights until the daemon restarts.
	// Production wires this from cmd/gatewayd-internal so a deployment
	// row's traffic_percent change invalidates the in-memory cache
	// without restarting the edge. Tests inject a fake Store.
	store deploymentWeightsStore
	// ADR-693: serialize read/install/receipt; striped locks bound memory.
	weightsRefresh [64]weightsRefreshLock

	// certIssuer (ADR-100 / issue #879) is the per-surface
	// cert-remint seam. nil = feature dark; the notify subscriber
	// no-ops so a misconfigured rollout can't crash the edge.
	// Production wires this from cmd/gatewayd-internal so a
	// tenant_surface_changed notification triggers a fresh SAN
	// mint; tests inject a fake that records the call.
	certIssuer CertIssuer

	// appResolver (Phase 2 / Gate A) maps appID → App when the normal
	// hostname lookup has not already populated the app cache. Optional: nil
	// falls through to the single-sched path. Production wires this to
	// state.Store.AppByID; tests can return a synthetic App.
	appResolver            func(ctx context.Context, appID string) (App, bool, error)
	revisionPinResolver    func(context.Context, string, string, string) (bool, error)
	projectReleaseResolver func(context.Context, string, string, string) (string, string, error)
	projectCanaryResolver  func(context.Context, string, string, string) (string, string, error)

	// clientForApp (Phase 2 / Gate A) returns the schedd client that
	// owns the given app. Mandatory when appResolver is set. Production wires
	// this to scheddRouter.ScheddForApp using the cached NodeID; tests inject a
	// closure that returns a static fake. Returning ok=false surfaces a
	// definitive routing error.
	clientForApp func(ctx context.Context, app App) (Scheduler, bool, error)

	// liveTargetLoader hydrates the process-local picker when schedd reports
	// app-level capacity but this gateway just restarted and missed the
	// original Admit notification. The narrow hook keeps gateway independent
	// of pkg/state.
	liveTargetLoader         func(ctx context.Context, appID string) ([]Target, error)
	placementLoader          TargetPlacementLoader
	placementRefreshMu       sync.Mutex
	placementCursor          string
	placementLast            atomic.Pointer[TargetPlacementRefreshStatus]
	placementHydrationFences map[string]*placementHydrationFence // active absent-picker reads; tgtMu
	// deploymentSmokeTargetLoader reads an unpromoted RUNNING candidate for
	// authenticated verification only. It must not populate the ordinary
	// picker, whose weights represent customer-routable live deployments.
	deploymentSmokeTargetLoader func(ctx context.Context, appID, deploymentID string) (Target, bool, error)
	// forkTargetLoader resolves an ADR-732 fork request to its instance; it
	// validates the token and fork state (ForkTargetFromState).
	forkTargetLoader func(ctx context.Context, appID, forkID, token string) (Target, bool, error)
	// crashCaptureRequest records an ADR-733 crash capture request; nil
	// when crash snapshots are disabled on this node.
	crashCaptureRequest func(ctx context.Context, appID, instanceID string, statusCode int, route string)
	// probeWakeRecorder writes the ADR-20261116120000 probe wake ledger;
	// nil leaves unbilled health probes billed like route probes.
	probeWakeRecorder PlatformProbeWakeRecorder
	// liveTargetHydration coalesces cache-reconciliation reads for the same
	// app. A gateway restart can receive a burst before the first request has
	// populated the process-local picker; those requests must share one
	// authoritative database read rather than stampeding Postgres.
	liveTargetHydration singleflight.Group
	// staleTargetRecovery coalesces replacement admissions after a stale
	// target eviction. Without this guard, a burst that discovers the same
	// dead instance could start one replacement per failed request.
	staleTargetRecovery singleflight.Group
	// routeResolution coalesces route-cache-miss reads of one host
	// (resolveHostShared).
	routeResolution singleflight.Group
	// routeInvalidations orders app and route cache invalidations against
	// the route reads in flight when they happen (routeInvalidationLog).
	routeInvalidations routeInvalidationLog
	// staleTargets quarantines VM lifetimes that the forwarding transport has
	// proved unusable. The database row can remain RUNNING until vmmd's
	// liveness report reaches schedd; without this short-lived fence,
	// ReconcileLiveTargets can immediately put the same dead instance back
	// into the picker and recreate a 503 storm.
	staleTargets map[string]time.Time
	// readinessState carries events that can arrive before a target is admitted
	// or hydrated. Keys include app ID because instance IDs are not globally
	// unique in every supported legacy store.
	readinessState map[string]instanceReadiness

	// publicAuthCache is the unsealed basic-auth credential
	// cache (issue #477 / ADR-079). nil = no caching; the
	// basic-auth path falls back to per-request unsealing
	// (slower but safe). Production wires it from
	// cmd/gatewayd-internal so the 60s TTL + per-key
	// invalidation through db.NotifyKeyChanged both apply.
	publicAuthCache *PublicAuthCache
	// responseCache (ADR-122 §Decision) is the in-process
	// kind=cache response cache consulted by the Handler on
	// every request. PGBackend holds a pointer so the cmd-side
	// invalidator can drop per-app entries on NotifyAppChanged
	// (a deploy) and wholesale entries on NotifyEdgeRuleChanged
	// (a cache rule creation / mutation / delete). nil-safe: an
	// unwired cache short-circuits the invalidation arms so the
	// notify subscriber doesn't need a wiring branch.
	responseCache *ResponseCache
	// accountAppIDs lists an account's app IDs, so a wildcard edge-rule
	// change drops only that account's cached responses (ADR-091 amendment
	// 2026-10-27, GA hardening). nil keeps the wholesale flush.
	accountAppIDs func(ctx context.Context, accountID string) ([]string, error)
	// edgeRules (ADR-089 / issue #561 PR 3) is the
	// per-host edge-rule matcher the invalidator drives.
	// nil = no matcher wired (default; pre-PR-3 behaviour
	// preserved). cmd/gatewayd-internal wires it via
	// WithEdgeRules next to WithPublicAuthCache so the
	// db.NotifyEdgeRuleChanged subscriber in
	// cmd/gatewayd-internal/backend.go can call Reset()
	// on it. ResetEdgeRules is nil-safe so the
	// subscriber never has to branch.
	edgeRules EdgeRuleMatcher

	// scopeMu (issue #272 / ADR-095 PR-B) guards scopeAudit. The
	// map records the most recent scope string the gateway passed
	// to Backend.Admit for each appID, so the unit test
	// (TestPGBackend_AdmitScope) can assert which scope the call
	// carried. Production code never reads this; the schedd
	// client receives scope via the gRPC request once the proto
	// widens (PR-B step 5).
	scopeMu    sync.Mutex
	scopeAudit map[string]string // appID -> last scope arg

	// mirrorMu + mirrorRules (issue #72 / ADR-125 PR-A3) cache
	// the per-app set of enabled mirror rules. RefreshMirrorRules
	// loads from the store, filters to Enabled=true, and swaps
	// the slice under mirrorMu.Lock. LookupMirrorRules is
	// cache-only — no store hop on the customer hot path. The
	// mirror goroutine (PR-A3 commit 3) reads this slice to
	// decide whether to fan out. The map is bounded at the
	// tenant fleet scale (one entry per app that has at least
	// one enabled rule); a rule-less app's slice is an empty
	// non-nil slice (the cache-miss signal) that the lookup
	// returns as (nil, false). PR-A3 does NOT add eviction —
	// Limits.MirrorTargetsPerApp ≤ 3 per app keeps the working
	// set trivial; an app that deletes its last rule has its
	// cache entry overwritten to the empty slice on the next
	// pg_notify refresh.
	mirrorMu    sync.RWMutex
	mirrorRules map[string][]MirrorRuleRow

	// mirrorStore (issue #72 / ADR-125 PR-A3) is the gateway-side
	// seam the RefreshMirrorRules notify handler reads. nil =
	// no refresh; LookupMirrorRules stays in cache-miss mode
	// for every app until a rule is poked (test seam; production
	// wires this from cmd/gatewayd-internal).
	mirrorStore         mirrorRulesStore
	readinessLoader     TargetReadinessLoader
	readinessRefreshMu  sync.Mutex
	readinessCursor     string
	readinessGeneration uint64 // guarded by tgtMu
	readinessLast       atomic.Pointer[TargetReadinessRefreshStatus]

	smokeMu         sync.Mutex
	smokeChallenges map[string][]deploymentSmokeChallenge
	// probeMu/probeChallenges hold ADR-847 route probe tokens, separate
	// from smoke tokens so a probe never authorizes the smoke bypass.
	probeMu         sync.Mutex
	probeChallenges map[string][]routeProbeChallenge
}

type deploymentSmokeChallenge struct {
	token     string
	expiresAt time.Time
}

// recordScope (issue #272 / ADR-095 PR-B) is the test seam that
// captures which scope string Admit was last called with for a
// given appID. The unit test asserts the value after exercising
// the prod/preview Lookup-then-Admit sequence to prove scope is
// threaded through to the schedd boundary.
func (b *PGBackend) recordScope(appID, scope string) {
	if b == nil {
		return
	}
	b.scopeMu.Lock()
	defer b.scopeMu.Unlock()
	if b.scopeAudit == nil {
		b.scopeAudit = make(map[string]string)
	}
	b.scopeAudit[appID] = scope
}

// LastScope (issue #272 / ADR-095 PR-B) returns the most recent
// scope the backend recorded for appID. Test-only; production
// code never calls this. Returns ("", false) when no Admit has
// run yet for the appID.
func (b *PGBackend) LastScope(appID string) (string, bool) {
	if b == nil {
		return "", false
	}
	b.scopeMu.Lock()
	defer b.scopeMu.Unlock()
	s, ok := b.scopeAudit[appID]
	return s, ok
}

// AppResolverFunc is the typed alias for WithAppResolver. Mirrors
// Router.ResolveHost so the wire-up is symmetric.
type AppResolverFunc func(ctx context.Context, appID string) (App, bool, error)

// ClientForAppFunc is the typed alias for WithClientForApp.
type ClientForAppFunc func(ctx context.Context, app App) (Scheduler, bool, error)

// WithAppResolver sets the appID → state.App hook used by Admit to
// find apps.node_id (Phase 2 / Gate A). nil clears the hook —
// production wires a closure that calls state.Store.AppByID; tests
// pass an in-memory map lookup.
func (b *PGBackend) WithAppResolver(fn AppResolverFunc) *PGBackend {
	b.appResolver = fn
	return b
}

// WithRevisionPinResolver installs the durable client-pin validator. The
// public handler fails closed when this seam is absent.
func (b *PGBackend) WithRevisionPinResolver(fn func(context.Context, string, string, string) (bool, error)) *PGBackend {
	b.revisionPinResolver = fn
	return b
}

func (b *PGBackend) ResolveRevisionPin(ctx context.Context, appID, scope, deploymentID string) (bool, error) {
	if b == nil || b.revisionPinResolver == nil {
		return false, errors.New("revision pin resolver unavailable")
	}
	return b.revisionPinResolver(ctx, appID, scope, deploymentID)
}

func (b *PGBackend) WithProjectReleaseResolver(fn func(context.Context, string, string, string) (string, string, error)) *PGBackend {
	b.projectReleaseResolver = fn
	return b
}

func (b *PGBackend) ResolveProjectRelease(ctx context.Context, appID, scope, requestedID string) (string, string, error) {
	if b == nil || b.projectReleaseResolver == nil {
		return "", "", errors.New("project release resolver unavailable")
	}
	return b.projectReleaseResolver(ctx, appID, scope, requestedID)
}

func (b *PGBackend) WithProjectCanaryResolver(fn func(context.Context, string, string, string) (string, string, error)) *PGBackend {
	b.projectCanaryResolver = fn
	return b
}
func (b *PGBackend) ResolveProjectCanary(ctx context.Context, appID, scope, key string) (string, string, error) {
	if b != nil && b.projectCanaryResolver != nil {
		return b.projectCanaryResolver(ctx, appID, scope, key)
	}
	return b.ResolveProjectRelease(ctx, appID, scope, "")
}

// WithClientForApp sets the per-app schedd client factory used by
// Admit to find the owner schedd (Phase 2 / Gate A). nil clears
// the hook — production wires a closure that calls
// scheddRouter.ScheddForApp. Tests pass an in-memory map lookup.
//
// The factory returns (client, ok, err): ok=true means the hook
// produced a client and Admit should use it; ok=false (with nil
// err) means the hook can't resolve (no node_id / no row) and Admit
// should fall back to the legacy b.sched field; a non-nil err means
// the hook is configured but the resolution failed, and Admit
// surfaces the error.
func (b *PGBackend) WithClientForApp(fn ClientForAppFunc) *PGBackend {
	b.clientForApp = fn
	return b
}

// WithLiveTargetLoader retains the legacy slice hook for integrations. The
// bounded placement/readiness loader takes precedence when both are installed.
func (b *PGBackend) WithLiveTargetLoader(fn func(context.Context, string) ([]Target, error)) *PGBackend {
	if b != nil {
		b.liveTargetLoader = fn
	}
	return b
}

// WithDeploymentSmokeTargetLoader installs the narrow lookup used when a
// candidate was woken by another gateway replica before promotion.
func (b *PGBackend) WithDeploymentSmokeTargetLoader(fn func(context.Context, string, string) (Target, bool, error)) *PGBackend {
	if b != nil {
		b.deploymentSmokeTargetLoader = fn
	}
	return b
}

// WithForkTargetLoader installs the ADR-732 fork routing lookup.
func (b *PGBackend) WithForkTargetLoader(fn func(context.Context, string, string, string) (Target, bool, error)) *PGBackend {
	if b != nil {
		b.forkTargetLoader = fn
	}
	return b
}

// WithCrashCaptureRequester installs the ADR-733 5xx trigger.
func (b *PGBackend) WithCrashCaptureRequester(fn func(context.Context, string, string, int, string)) *PGBackend {
	if b != nil {
		b.crashCaptureRequest = fn
	}
	return b
}

// RequestCrashCapture forwards a 5xx to the installed requester, if any.
func (b *PGBackend) RequestCrashCapture(ctx context.Context, appID, instanceID string, statusCode int, route string) {
	if b == nil || b.crashCaptureRequest == nil {
		return
	}
	b.crashCaptureRequest(ctx, appID, instanceID, statusCode, route)
}

// ResolveForkTarget routes a fork request. It always reads durable state:
// forks are never cached in the serving picker.
func (b *PGBackend) ResolveForkTarget(ctx context.Context, appID, forkID, token string) (Target, bool, error) {
	if b == nil || b.forkTargetLoader == nil || appID == "" || forkID == "" || token == "" {
		return Target{}, false, nil
	}
	return b.forkTargetLoader(ctx, appID, forkID, token)
}

// ResolveDeploymentSmokeTarget consults durable instance state without
// publishing the unpromoted candidate into the customer-traffic picker.
func (b *PGBackend) ResolveDeploymentSmokeTarget(ctx context.Context, appID, deploymentID string) (Target, bool, error) {
	if err := ctx.Err(); err != nil {
		return Target{}, false, err
	}
	if b == nil || b.deploymentSmokeTargetLoader == nil || appID == "" || deploymentID == "" {
		return Target{}, false, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, api.TrafficPlacementReadTimeout)
	defer cancel()
	target, found, err := b.deploymentSmokeTargetLoader(readCtx, appID, deploymentID)
	if err == nil {
		err = readCtx.Err()
	}
	if err != nil || !found {
		return Target{}, false, err
	}
	if target.InstanceID == "" || target.NodeID == "" || target.DeploymentID != deploymentID ||
		(target.AppID != "" && target.AppID != appID) || target.Port < 0 || target.Port > 65535 {
		return Target{}, false, fmt.Errorf("gateway: invalid deployment smoke target for app %q deployment %q", appID, deploymentID)
	}
	if target.AppID == "" {
		target.AppID = appID
	}
	target, err = b.VerifyTargetReadiness(readCtx, target)
	if err == nil {
		err = readCtx.Err()
	}
	if err != nil {
		return Target{}, false, fmt.Errorf("gateway: verify deployment smoke target: %w", err)
	}
	return target, true, nil
}

// ReconcileLiveTargets hydrates the process-local picker from the authoritative
// instance state when this gateway has no routable target for appID.
//
// The picker is intentionally a hot-path cache, but an empty cache is not
// proof that an app is cold: an instance may have been admitted by another
// gateway process, by cron/floor, or before this process restarted. The old
// implementation only attempted this hydration after schedd returned
// at-capacity, which was too late because the empty-cache path had already
// started another VM.
//
// The bounded reader fences membership and weight changes during its read.
// The legacy slice hook only populates a cache that remains empty.
func (b *PGBackend) ReconcileLiveTargets(ctx context.Context, appID string) error {
	if b != nil && appID != "" && b.placementLoader != nil {
		return b.reconcileCurrentTargets(ctx, appID)
	}
	if b == nil || appID == "" || b.liveTargetLoader == nil {
		return nil
	}
	if err := b.ensureDeploymentWeights(ctx, appID); err != nil {
		return err
	}
	if b.CapacityCount(appID) > 0 {
		return nil
	}
	_, err, _ := b.liveTargetHydration.Do(appID, func() (any, error) {
		if b.CapacityCount(appID) > 0 {
			return nil, nil
		}
		targets, err := b.liveTargetLoader(ctx, appID)
		if err != nil {
			return nil, fmt.Errorf("gateway: reconcile live targets for app %s: %w", appID, err)
		}
		if len(targets) == 0 {
			return nil, nil
		}

		b.tgtMu.Lock()
		defer b.tgtMu.Unlock()
		// An Admit or RecordTarget may have completed while the loader was
		// querying Postgres. Do not overwrite that newer local observation.
		if b.targetCountLocked(appID) > 0 {
			return nil, nil
		}
		for _, target := range targets {
			b.recordTargetLocked(appID, target)
		}
		return nil, nil
	})
	return err
}

// reconcileCurrentTargets is the wake leader's read before admission. A
// placement change during that read means a newer observation reached the
// picker first, which is no reason to refuse the wake: take one fresh read, as
// the at-capacity path and the control-plane repair poll do, and after a
// second collision leave the newer picker to the caller, which routes to a
// ready target or admits through schedd. Returning the collision failed the
// wake with 503 (prod rc.304, h14-grpc 2026-10-29 17:20:26, Hunt 14 H14-119).
func (b *PGBackend) reconcileCurrentTargets(ctx context.Context, appID string) error {
	err := b.hydrateCurrentTargets(ctx, appID)
	if errors.Is(err, ErrTargetPlacementChanged) {
		err = b.hydrateCurrentTargets(ctx, appID)
	}
	if errors.Is(err, ErrTargetPlacementChanged) {
		return nil
	}
	return err
}

// RefreshLiveTargets merges the authoritative RUNNING target set into the
// process-local picker even when that picker already contains a healthy target.
// This is the out-of-band counterpart to Admit: service replicas are admitted
// by schedd's desired-count reconciler, not by a gateway request, so a
// running-instance notification must publish the new replica for real fan-out.
// Complete bounded snapshots also remove confirmed absent residents. Only the
// legacy slice hook remains additive. Single-flight coalesces RUNNING bursts.
func (b *PGBackend) RefreshLiveTargets(ctx context.Context, appID string) error {
	if b != nil && appID != "" && b.placementLoader != nil {
		return b.hydrateCurrentTargets(ctx, appID)
	}
	if b == nil || appID == "" || b.liveTargetLoader == nil {
		return nil
	}
	_, err, _ := b.liveTargetHydration.Do(appID, func() (any, error) {
		targets, err := b.liveTargetLoader(ctx, appID)
		if err != nil {
			return nil, fmt.Errorf("gateway: refresh live targets for app %s: %w", appID, err)
		}
		b.tgtMu.Lock()
		defer b.tgtMu.Unlock()
		for _, target := range targets {
			b.recordTargetLocked(appID, target)
		}
		return nil, nil
	})
	return err
}

// ValidateLiveTarget verifies one idle-aged cache entry against the same
// authoritative RUNNING-instance loader used for reconciliation. Requests that
// arrive just after the reaper commits PARKED can otherwise race a delayed
// notification, spend their full budget on the vanished netns, and return 503.
func (b *PGBackend) ValidateLiveTarget(ctx context.Context, appID, instanceID string) (bool, error) {
	if b != nil && appID != "" && instanceID != "" && b.placementLoader != nil {
		old, wasCached := b.cachedTargetPlacement(appID, instanceID)
		if err := b.hydrateCurrentTargets(ctx, appID); err != nil {
			return false, err
		}
		current, cached := b.cachedTargetPlacement(appID, instanceID)
		return wasCached && cached && sameTargetPlacement(old, current) && current.routeReady(), nil
	}
	if b == nil || appID == "" || instanceID == "" || b.liveTargetLoader == nil {
		return true, nil
	}
	value, err, _ := b.liveTargetHydration.Do("validate\x00"+appID+"\x00"+instanceID, func() (any, error) {
		targets, loadErr := b.liveTargetLoader(ctx, appID)
		if loadErr != nil {
			return false, fmt.Errorf("gateway: validate live target for app %s: %w", appID, loadErr)
		}
		live := false
		for _, target := range targets {
			if target.InstanceID == instanceID {
				live = true
			}
			b.RecordTarget(appID, target)
		}
		if !live {
			b.EvictInstance(appID, instanceID)
		}
		return live, nil
	})
	if err != nil {
		return false, err
	}
	live, _ := value.(bool)
	return live, nil
}

// TouchTarget records successful local activity on the cached target. AddedAt
// doubles as the last locally confirmed activity stamp, so the idle-age check
// stays off the normal warm path without maintaining a second target map.
func (b *PGBackend) TouchTarget(appID, instanceID string, at time.Time) {
	if b == nil || appID == "" || instanceID == "" || at.IsZero() {
		return
	}
	b.tgtMu.Lock()
	defer b.tgtMu.Unlock()
	picker := b.appsPicker[appID]
	if picker == nil {
		return
	}
	for _, set := range picker.sets {
		for i := range set.entries {
			if set.entries[i].InstanceID == instanceID {
				set.entries[i].AddedAt = at
			}
		}
	}
}

// EnsureWarm ensures one running instance for an actually cold production
// app. It uses schedd's Engine.EnsureWake coordinator, which is shared by all
// wake producers and runs the leader lifecycle on a detached bounded context.
// Deployment-scoped preview wakes continue through Admit because the legacy
// EnsureWake RPC does not yet carry a scope/deployment selector.
//
// This method is deliberately an additive optional backend capability so the
// existing Backend interface and its test doubles remain stable.
func (b *PGBackend) EnsureWarm(ctx context.Context, appID, scope, trigger string) (string, WakeMethod, bool, error) {
	if b == nil || scope != "" {
		return "", WakeMethodUnspecified, false, errors.New("gateway: EnsureWarm requires production scope")
	}
	sched, err := b.resolveSched(ctx, appID)
	if err != nil {
		return "", WakeMethodUnspecified, false, err
	}
	markWakeAdmissionStarted(ctx)
	if b.log != nil {
		rpcStart := time.Now()
		b.log.Debug("gateway: ensure wake rpc start", "app_id", appID, "trigger", trigger)
		defer func() {
			b.log.Debug("gateway: ensure wake rpc end", "app_id", appID, "took", time.Since(rpcStart).String(), "err", err)
		}()
	}
	var identity api.PlatformIdentity
	var instanceID, nodeID, deploymentID, wakeID string
	var rawMethod int32
	var port int
	if rich, ok := sched.(provenanceEnsurer); ok {
		instanceID, nodeID, deploymentID, wakeID, rawMethod, port, identity, err = rich.EnsureWakeWithIdentity(ctx, appID, trigger)
	} else {
		instanceID, nodeID, deploymentID, wakeID, rawMethod, port, err = sched.EnsureWake(ctx, appID, trigger)
	}
	markWakeSchedulerComplete(ctx)
	if err != nil {
		return "", WakeMethodUnspecified, false, err
	}
	if instanceID == "" || nodeID == "" {
		return "", WakeMethodUnspecified, true, nil
	}
	if identity.DeploymentID != "" {
		deploymentID = identity.DeploymentID
	}
	target := Target{
		NodeID:              nodeID,
		InstanceID:          instanceID,
		WakeID:              wakeID,
		Port:                port,
		DeploymentID:        deploymentID,
		AppID:               appID,
		Region:              identity.Region,
		CommitSHA:           identity.CommitSHA,
		DeploymentTag:       identity.DeploymentTag,
		DeploymentCreatedAt: identity.DeploymentCreatedAt,
		ImageDigest:         identity.ImageDigest,
	}
	readinessErr := b.RecordTargetWithReadiness(ctx, appID, target)
	markWakeTargetPublished(ctx)
	return wakeID, scheddWakeMethodToGateway(rawMethod), false, readinessErr
}

// WithWarmHint attaches the sticky-warm affinity source for the picker.
// nil is tolerated (the picker remains global round-robin).
// cmd/gatewayd-internal/wires this from the WarmHint stream that schedd exposes
// via the gRPC surface; tests pass a closure that reads from a fake
// or a fixed map.
//
// As of PR #429 the WarmHint stream gRPC RPC is not yet wired, so
// production gateways leave this unset. The picker correctly returns
// "no hint" and continues global request rotation. Sticky-warm remains an
// admission-placement concern (follow-up stream work is tracked in
// docs/adr/025 — see plan file).
func (b *PGBackend) WithWarmHint(fn WarmHintFunc) *PGBackend {
	b.warmHint = fn
	return b
}

// WithMetrics attaches the gateway registry used by notification consumers
// and app-series priming.
func (b *PGBackend) WithMetrics(metrics *Metrics) *PGBackend {
	if b != nil {
		b.metrics = metrics
		b.refreshResponseCacheMetrics()
	}
	return b
}

// ObserveEdgeListenerHeartbeat records that the invalidation loop stamped
// this gateway's edge listener heartbeat at at.
func (b *PGBackend) ObserveEdgeListenerHeartbeat(at time.Time) {
	if b != nil {
		b.metrics.SetEdgeRuleListenerHeartbeat(at)
	}
}

// ForgetDeletedAppRequestCounts drops a deleted app's request counters
// (ADR 20261104091530).
func (b *PGBackend) ForgetDeletedAppRequestCounts(appID string) {
	if b == nil || b.metrics == nil || appID == "" {
		return
	}
	b.metrics.ForgetAppRequestCounts(appID)
}

// PreInstantiateAppMetrics publishes the aggregate app/class histogram rows at
// zero. app_changed calls this before invalidating routing so a newly created
// app is visible to Prometheus before its first request completes.
func (b *PGBackend) PreInstantiateAppMetrics(appID string) {
	if b == nil || b.metrics == nil || appID == "" {
		return
	}
	b.metrics.PreInstantiateApp(appID)
}

// ObserveNotificationPayloadRejected is the optional invalidator metric seam.
func (b *PGBackend) ObserveNotificationPayloadRejected() {
	if b != nil {
		b.metrics.ObserveNotificationPayloadRejected()
	}
}

// compile-time assertion PGBackend satisfies the edge seam.
var _ Backend = (*PGBackend)(nil)

// NewPGBackend wires the production backend. log may be nil (slog default).
func NewPGBackend(router Router, sched Scheduler, log *slog.Logger) *PGBackend {
	if log == nil {
		log = slog.Default()
	}
	return &PGBackend{
		router:          router,
		sched:           sched,
		log:             log,
		routes:          NewRouteCache(RouteCacheCap),
		rechecks:        newRouteRecheckMemo(),
		stale:           newStaleRoutes(RouteCacheCap, routeStaleTTL()),
		misses:          newRouteMissGuard(),
		apps:            map[string]App{},
		appsPicker:      map[string]*appPicker{},
		mirrorRules:     map[string][]MirrorRuleRow{},
		staleTargets:    map[string]time.Time{},
		smokeChallenges: map[string][]deploymentSmokeChallenge{},
	}
}

// PreloadKnownHosts lets every host in known skip the new-host lookup
// budget (ADR-20261103163954 §4). Call it before the backend serves.
func (b *PGBackend) PreloadKnownHosts(known *knownhosts.Set) {
	b.misses.preloaded = known
}

func smokeChallengeKey(appID, deploymentID string) string { return appID + "\x00" + deploymentID }

// AuthorizeDeploymentSmoke installs a short-lived challenge delivered over
// the private database notification channel. At-least-once snapshot delivery
// can start concurrent verifiers for one deployment, so unexpired tokens must
// coexist instead of overwriting each other. Tokens are memory-only and may be
// replayed only until expiresAt.
func (b *PGBackend) AuthorizeDeploymentSmoke(appID, deploymentID, token string, expiresAt time.Time) {
	if b == nil || appID == "" || deploymentID == "" || token == "" || !expiresAt.After(time.Now()) {
		// An already-expired challenge lands here too, which is worth counting
		// separately from one that never arrived: it means the publish-to-
		// receive gap exceeded the token lifetime.
		if b != nil {
			b.metrics.ObserveSmokeChallenge("rejected")
		}
		return
	}
	b.smokeMu.Lock()
	defer b.smokeMu.Unlock()
	now := time.Now()
	for key, challenges := range b.smokeChallenges {
		live := challenges[:0]
		for _, challenge := range challenges {
			if challenge.expiresAt.After(now) {
				live = append(live, challenge)
			}
		}
		if len(live) == 0 {
			delete(b.smokeChallenges, key)
		} else {
			b.smokeChallenges[key] = live
		}
	}
	key := smokeChallengeKey(appID, deploymentID)
	b.smokeChallenges[key] = append(b.smokeChallenges[key], deploymentSmokeChallenge{token: token, expiresAt: expiresAt})
	b.metrics.ObserveSmokeChallenge("stored")
}

// ValidateDeploymentSmoke authenticates the edge-health bypass. A valid token
// is bound to both app and deployment, so it cannot authorize another tenant.
func (b *PGBackend) ValidateDeploymentSmoke(appID, deploymentID, token string) bool {
	if b == nil || token == "" {
		if b != nil {
			b.metrics.ObserveSmokeValidation("missing_token")
		}
		return false
	}
	b.smokeMu.Lock()
	defer b.smokeMu.Unlock()
	key := smokeChallengeKey(appID, deploymentID)
	challenges, ok := b.smokeChallenges[key]
	if !ok {
		// No challenge under this (app, deployment). Either the pg_notify
		// never reached THIS gateway process — the map is process-local, so a
		// restart or a missed notification looks identical — or the publisher
		// and this gateway disagree on the app identity.
		b.metrics.ObserveSmokeValidation("no_challenge")
		return false
	}
	now := time.Now()
	live := challenges[:0]
	matched := 0
	for _, challenge := range challenges {
		if !challenge.expiresAt.After(now) {
			continue
		}
		live = append(live, challenge)
		matched |= subtle.ConstantTimeCompare([]byte(challenge.token), []byte(token))
	}
	if len(live) == 0 {
		delete(b.smokeChallenges, key)
		b.metrics.ObserveSmokeValidation("expired")
		return false
	}
	b.smokeChallenges[key] = live
	if matched == 1 {
		b.metrics.ObserveSmokeValidation("match")
		return true
	}
	b.metrics.ObserveSmokeValidation("token_mismatch")
	return false
}

// appPicker (PR-B / issue #556) is the per-app picker state the
// gateway holds when traffic is split across N deployments. One app
// → one appPicker → N *targetSets keyed by deployment ID.
//
// The picker algorithm:
//
//  1. Pick a deployment: sequence[cursor mod 100] when the weights sum
//     to 100 (smooth weighted round-robin, see smoothWeightSequence);
//     otherwise binary-search cum for the smallest i with cum[i] > slot.
//     cum is the cumulative-weight array (last entry = 100 once
//     UpdateDeploymentTraffic stamps Σ=100).
//  2. Look up the chosen targetSet. If empty (cold deployment), fall
//     through to the largest-weight deployment's targetSet — biases
//     warm deployments but never deadlocks the request.
//  3. Hand off to the targetSet's per-node sub-cursor round-robin
//     (issue #168 + ADR-025 — unchanged).
//
// Concurrency: cursor is the only mutable atomic; weights and cum are
// rebuilt atomically by RefreshDeploymentWeights under tgtMu.Lock.
// targetSet instances live inside sets and are protected by their own
// mu (b.tgtMu).
type appPicker struct {
	placementGeneration  uint64 // membership, placement, quarantine and weight changes
	weights              []deploymentWeight
	weightsAuthoritative bool
	cum                  []int // cum[i] = Σ_{j≤i} weights[j].Percent; cum[len-1] = 100
	affinityWeights      []deploymentWeight
	affinityCum          []int
	affinityNamespace    string
	sequence             []uint8               // weights index per pick slot; nil unless Σ weights = 100
	cursor               atomic.Uint64         // Pick increments; (cursor-1) mod 100 is the slot
	sets                 map[string]*targetSet // deploymentID → targetSet
}

// deploymentWeight is the per-deployment row of the picker's
// weight table (PR-B / issue #556). Percent is the live traffic
// share (0–100, Σ=100 within an app, enforced under PR-A's
// UpdateDeploymentTraffic FOR UPDATE lock).
type deploymentWeight struct {
	DeploymentID string
	Percent      int
}

// deploymentWeightsStore is the gateway-side seam used by
// RefreshDeploymentWeights (PR-B / issue #556). It is the narrow
// slice of state.Store the picker needs; production wires
// pkg/state.PgStore, tests inject a fake. Declared gateway-local so
// the picker has no pkg/state import — same shape as Router above.
type deploymentWeightsStore interface {
	LiveDeployments(ctx context.Context, appID string) ([]DeploymentWeightsRow, error)
}

// MirrorRuleRow (issue #72 / ADR-125 PR-A3) is the gateway-side
// projection of a state.MirrorRule. The mirror dispatch goroutine
// (commit 3) needs every field of the rule at run-time — source
// deployment, mirror deployment, sampling percent, body-capture
// flag, customer redact list — so the projection is 1:1 with the
// state type modulo CreatedAt / UpdatedAt (diagnostics-only,
// unread on the hot path). cmd/gatewayd-internal/backend.go does
// the translation from state.MirrorRule to this shape; the gateway
// package never imports pkg/state.
//
// Field semantics live on state.MirrorRule (pkg/state/types.go);
// this is the wire-shape the gateway cares about.
type MirrorRuleRow struct {
	ID                 string
	AccountID          string
	AppID              string
	SourceDeploymentID string
	MirrorDeploymentID string
	Percent            int
	Enabled            bool
	IncludeBody        bool
	AllowUnsafeMethods bool
	RedactHeaders      []string
}

// mirrorRulesStore is the gateway-side seam used by
// RefreshMirrorRules (issue #72 / ADR-125 PR-A3). Returns every
// rule for appID (enabled or not); RefreshMirrorRules filters to
// Enabled=true before caching so a customer who PATCHes a rule
// disabled = true drops out of the picker on the next pg_notify
// refresh. The production adapter wires state.PgStore.ListMirrorRules;
// tests inject a fake that returns canned rows. Mirrors the
// deploymentWeightsStore shape so the cmd-side wire is symmetric.
type mirrorRulesStore interface {
	ListMirrorRules(ctx context.Context, appID string) ([]MirrorRuleRow, error)
}

// DeploymentWeightsRow is the gateway-side projection of the
// live-deployment row the picker needs (PR-B / issue #556). The
// gateway does not import pkg/state, so the production wiring
// adapter (cmd/gatewayd-internal/main.go) translates from
// state.Deployment to this shape. Only fields the picker reads are
// exposed: the live deployment's ID and its traffic percent.
type DeploymentWeightsRow struct {
	ID             string
	TrafficPercent int
}

// RouteCacheCap is the host→app_id cache ceiling (spec §4.1: 10,000 routes).
const RouteCacheCap = 10_000

// Lookup resolves a hostname to its app, cache-first (spec §4.1). A cache miss
// is one indexed Postgres lookup through the Router; the result is memoized in
// both the route (host→app_id) and app (app_id→plan) caches. An unknown host
// yields ok=false so the handler writes a 404. A Router error (ADR-190) is
// answered from the stale tier when the host resolved successfully within
// FAAS_GATEWAY_ROUTE_STALE_TTL, so a Postgres outage does not take down
// routes that were invalidated or evicted. Without a stale entry the host
// policy lookup gets the error, so the handler retries it within the cold
// bound and then refuses with 503 (ADR-20261027085556 amendment 3); Lookup's
// callers, which have no error path, still treat it as a miss. A host the
// store just said routes nowhere is answered from
// memory, and a read of a host this gateway has never seen route spends a
// per-gateway budget; a read past the budget is errRouteLookupShed
// (route_miss_guard.go).
func (b *PGBackend) LookupHostPolicy(ctx context.Context, host string) (App, bool, error) {
	resolve := b.lookup
	if b.requiresFreshHostPolicy() {
		resolve = b.router.ResolveHost
	}
	app, found, err := resolve(ctx, host)
	// The route cache pins this preview, not the production app it depends
	// on. A stale binding must refuse traffic even with a warm guest.
	if err == nil && found && app.IsPreview {
		if guard, ok := b.router.(interface {
			CheckSupabasePreviewRoute(context.Context, App) error
		}); ok {
			if err := guard.CheckSupabasePreviewRoute(ctx, app); err != nil {
				return App{}, false, err
			}
		}
	}
	return app, found, err
}

func (b *PGBackend) requiresFreshHostPolicy() bool {
	router, ok := b.router.(FreshHostPolicyRouter)
	return ok && router.RequiresFreshHostPolicy()
}

// Lookup is LookupHostPolicy for callers without an error path: a shed or
// failed read is a miss there.
func (b *PGBackend) Lookup(ctx context.Context, host string) (App, bool) {
	app, found, _ := b.LookupHostPolicy(ctx, host)
	return app, found
}

// lookup returns an error when the route miss guard refused the store read,
// or when a read failed and no last-known-good route answers it, so the host
// policy lookup retries it and then refuses with 503 instead of calling the
// host unknown (ADR-20261027085556 amendment 3).
func (b *PGBackend) lookup(ctx context.Context, host string) (App, bool, error) {
	matcher, dynamic := b.router.(DynamicRouteHostMatcher)
	if fresh := b.requiresFreshHostPolicy(); fresh || dynamic && matcher.IsDynamicRouteHost(host) {
		if !fresh {
			if err := b.misses.admit(ctx, host); err != nil {
				return b.refusedLookup(err)
			}
		}
		app, found, err := b.router.ResolveHost(ctx, host)
		if err != nil {
			if b.log != nil {
				b.log.Warn("gateway: authoritative host policy lookup failed", "host", host, "err", err)
			}
			return App{}, false, err
		}
		if found && !fresh {
			b.misses.found(host)
		}
		return app, found, nil
	}
	// Lookup is on every request. Use the read-mostly cache operation so
	// concurrent hits do not serialize behind LRU promotion; route changes
	// still invalidate the cache through the existing notifier path.
	if target, ok := b.routes.PeekTarget(host); ok {
		if target.CustomDomain {
			active, err := b.cachedCustomDomainRouteActive(ctx, host, target.AppID)
			if err != nil {
				// The validation could not reach the registry. Treat it like
				// any other route lookup error (ADR-190, ADR-1344 §5): serve
				// the last-known-good route within the stale TTL instead of
				// failing every request to the domain.
				return b.lookupStale(ctx, host, err)
			}
			if !active {
				b.routes.Invalidate(host)
				b.stale.Delete(host)
				b.rechecks.forget(host)
				ok = false
			}
		}
		if !ok {
			// Continue below with a fresh authoritative route lookup.
		} else if app, ok := b.getApp(target.AppID); ok {
			valid, deny := b.cachedPlatformTenantRouteValid(ctx, host, target, &app)
			if deny {
				return App{}, false, nil
			}
			if valid {
				app.PinnedDeploymentID = target.PinnedDeploymentID
				app.PinnedDeploymentScope = target.PinnedDeploymentScope
				app.RoutedSurfaceID = target.RoutedSurfaceID
				app.CustomDomainRoute = target.CustomDomain
				if err := b.prepareProductionWeights(ctx, app); err != nil {
					return App{}, false, err
				}
				if target.CustomDomain {
					// The registry just confirmed this route, so its stale
					// TTL restarts from now rather than from the first
					// resolution that filled the cache.
					b.stale.Put(host, app)
				}
				return app, true, nil
			}
			// Route ownership changed. A later lookup error must not revive the
			// old app from the last-known-good fallback.
			b.routes.Invalidate(host)
			b.stale.Delete(host)
		}
	}
	if b.misses.missed(host) {
		b.metrics.ObserveRouteLookupUnknownHost("remembered_miss")
		return App{}, false, nil
	}
	app, ok, readSeq, err := b.resolveHostShared(ctx, host)
	if errors.Is(err, errRouteLookupShed) {
		return b.refusedLookup(err)
	}
	if err != nil {
		return b.lookupStale(ctx, host, err)
	}
	if !ok {
		// Positive "no such route": never serve it stale again.
		b.stale.Delete(host)
		b.rememberMiss(host, readSeq)
		return App{}, false, nil
	}
	b.misses.found(host)
	if app.DynamicRoute || app.PinnedDeploymentID != "" || app.EnvironmentNotReady {
		// Exact routes carry deployment-specific settings. Caching that App
		// by app ID would replace production's settings with a stage's.
		return app, true, nil
	}
	if err := b.prepareProductionWeights(ctx, app); err != nil {
		return App{}, false, err
	}
	if !b.routeInvalidations.unchangedSince(app.ID, readSeq) {
		// The app changed while the read was in flight, so the row may be
		// from before the change: answer this request, cache nothing.
		return app, true, nil
	}
	b.cacheResolvedRoute(host, app)
	if !b.routeInvalidations.unchangedSince(app.ID, readSeq) {
		// An invalidation landed between the check and the writes; it may
		// have run before them, so drop what this read stored.
		b.routes.Invalidate(host)
		b.ResetApp(app.ID)
		b.stale.Delete(host)
	}
	return app, true, nil
}

// refusedLookup answers a store read the route miss guard refused. A shed
// read is counted, not logged: under a flood of random names every request
// would log.
func (b *PGBackend) refusedLookup(err error) (App, bool, error) {
	if errors.Is(err, errRouteLookupShed) {
		b.metrics.ObserveRouteLookupUnknownHost("shed")
	}
	return App{}, false, err
}

// rememberMiss records the store's answer that host routes nowhere, unless a
// route invalidation overtook the read: that invalidation may be the route
// that now exists. One landing after the second check forgets every
// remembered miss itself.
func (b *PGBackend) rememberMiss(host string, readSeq uint64) {
	if b.routeInvalidations.current() != readSeq {
		return
	}
	b.misses.notFound(host)
	if b.routeInvalidations.current() != readSeq {
		b.misses.forget(host)
	}
}

// cacheResolvedRoute stores a host's resolved route: its target, the app
// without route-specific fields, and the last-known-good fallback.
func (b *PGBackend) cacheResolvedRoute(host string, app App) {
	b.routes.PutTarget(host, RouteTarget{
		AppID:                 app.ID,
		RoutedSurfaceID:       app.RoutedSurfaceID,
		PinnedDeploymentID:    app.PinnedDeploymentID,
		PinnedDeploymentScope: app.PinnedDeploymentScope,
		CustomDomain:          app.CustomDomainRoute,
	})
	baseApp := app
	baseApp.PinnedDeploymentID = ""
	baseApp.PinnedDeploymentScope = ""
	baseApp.RoutedSurfaceID = ""
	baseApp.PlatformTenantID = ""
	baseApp.CustomDomainRoute = false
	b.putApp(baseApp)
	b.stale.Put(host, app)
}

// PrepareRouteTarget gives a kind=route target the routing state Lookup
// gives a host it resolves: production deployment weights and the cached App.
func (b *PGBackend) PrepareRouteTarget(ctx context.Context, app App) bool {
	if app.PinnedDeploymentID != "" || app.DynamicRoute || app.EnvironmentNotReady {
		return true
	}
	if b.prepareProductionWeights(ctx, app) != nil {
		return false
	}
	if _, cached := b.getApp(app.ID); !cached {
		b.putApp(app)
	}
	return true
}

// prepareProductionWeights hydrates weights once before an ordinary route can
// use targets learned from any scope. Exact deployment routes use their own
// target sets and do not require production to exist.
func (b *PGBackend) prepareProductionWeights(ctx context.Context, app App) error {
	if app.PinnedDeploymentID != "" {
		return nil
	}
	if err := b.ensureDeploymentWeights(ctx, app.ID); err != nil {
		b.log.Warn("gateway: production deployment weights unavailable", "app_id", app.ID, "err", err)
		return err
	}
	return nil
}

func (b *PGBackend) ensureDeploymentWeights(ctx context.Context, appID string) error {
	if b.store == nil {
		return nil
	}
	known := func() bool {
		b.tgtMu.RLock()
		defer b.tgtMu.RUnlock()
		picker := b.appsPicker[appID]
		return picker != nil && picker.weightsAuthoritative
	}
	if known() {
		return nil
	}
	_, err, _ := b.liveTargetHydration.Do("weights\x00"+appID, func() (any, error) {
		if known() {
			return nil, nil
		}
		return nil, b.RefreshDeploymentWeights(ctx, appID)
	})
	return err
}

func (b *PGBackend) cachedCustomDomainRouteActive(ctx context.Context, host, appID string) (bool, error) {
	validator, ok := b.router.(CachedCustomDomainRouteValidator)
	if !ok {
		return true, nil
	}
	if active, ok := b.rechecks.domain(host, appID); ok {
		return active, nil
	}
	active, err := validator.CachedCustomDomainRouteActive(ctx, host, appID)
	if err == nil {
		b.rechecks.rememberDomain(host, appID, active)
	}
	return active, err
}

func (b *PGBackend) cachedPlatformTenantRouteValid(ctx context.Context, host string, target RouteTarget, app *App) (valid, deny bool) {
	resolver, ok := b.router.(PlatformTenantHostResolver)
	if !ok {
		return true, false
	}
	binding, found, memoized := b.rechecks.tenant(host)
	var err error
	if !memoized {
		binding, found, err = resolver.ResolvePlatformTenantHost(ctx, host)
		if err == nil && !found {
			// Only "no tenant surface" is kept: a bound host's suspension
			// must take effect on its next request.
			b.rechecks.rememberTenant(host, binding, found)
		}
	}
	if err != nil || (found && binding.Verified && binding.Suspended) {
		// A control-plane error cannot justify serving a possibly suspended
		// customer. Do not enter the stale route tier for this host.
		return false, true
	}
	if found && binding.Active && binding.Verified {
		if binding.SurfaceID == target.RoutedSurfaceID && binding.AppID == app.ID && binding.AccountID == app.AccountID {
			app.PlatformTenantID = binding.TenantID
			return true, false
		}
		return false, false // newly linked or moved hostname: resolve afresh
	}
	return target.RoutedSurfaceID == "", false // deleted/inactive surface: resolve legacy route afresh
}

// resolveHostShared resolves a route-cache miss once for every concurrent
// request to the host. An app change empties the cache, and each request of
// the burst that followed read the route from Postgres through gatewayd's
// eight connections: on production-us 93 acquisitions in one minute were
// canceled and the lookups fell back to stale routes (PulseWatch F13). The
// shared read keeps the first caller's deadline but not its cancellation;
// every caller still stops waiting at its own deadline.
func (b *PGBackend) resolveHostShared(ctx context.Context, host string) (App, bool, uint64, error) {
	type resolved struct {
		app App
		ok  bool
	}
	// readSeq precedes the read. Callers after an invalidation get a new key
	// and their own read, instead of joining one that may hold the row from
	// before the change.
	readSeq := b.routeInvalidations.current()
	key := host + "\x00" + strconv.FormatUint(readSeq, 10)
	ch := b.routeResolution.DoChan(key, func() (any, error) {
		readCtx := context.WithoutCancel(ctx)
		if deadline, bounded := ctx.Deadline(); bounded {
			var cancel context.CancelFunc
			readCtx, cancel = context.WithDeadline(readCtx, deadline)
			defer cancel()
		}
		// Only the shared read spends the new-host budget, once per host.
		if err := b.misses.admit(readCtx, host); err != nil {
			return resolved{}, err
		}
		app, ok, err := b.router.ResolveHost(readCtx, host)
		return resolved{app: app, ok: ok}, err
	})
	select {
	case <-ctx.Done():
		return App{}, false, readSeq, ctx.Err()
	case result := <-ch:
		value, _ := result.Val.(resolved)
		return value.app, value.ok, readSeq, result.Err
	}
}

// routeInvalidationLog orders app and route cache invalidations against the
// route reads in flight when they happen. A read that an invalidation of its
// app overtook may hold the row from before the change; storing it refilled
// the app cache, which has no TTL, with the old settings until the app's next
// invalidation. PulseWatch F5: `--maintenance` had reached every gateway and
// requests were still answered 200 for up to two seconds.
type routeInvalidationLog struct {
	mu      sync.Mutex
	seq     uint64
	flushed uint64            // seq of the last invalidation of every app
	apps    map[string]uint64 // seq of each app's last invalidation
}

func (l *routeInvalidationLog) current() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}

// invalidate records an invalidation of appID, or of every app when appID
// is empty. Callers record it before dropping cache entries.
func (l *routeInvalidationLog) invalidate(appID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	if appID == "" {
		l.flushed, l.apps = l.seq, nil
		return
	}
	if l.apps == nil {
		l.apps = map[string]uint64{}
	}
	l.apps[appID] = l.seq
}

// unchangedSince reports whether appID has not been invalidated since a read
// that began at seq.
func (l *routeInvalidationLog) unchangedSince(appID string, seq uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.flushed <= seq && l.apps[appID] <= seq
}

// lookupStale is the Router-error branch of Lookup (ADR-190). Without a
// last-known-good route it returns the read's error.
func (b *PGBackend) lookupStale(ctx context.Context, host string, err error) (App, bool, error) {
	app, ok, shouldLog := b.stale.Get(host)
	if !ok {
		b.log.Warn("gateway: route lookup failed", "host", host, "err", err)
		return App{}, false, err
	}
	valid, _ := b.cachedPlatformTenantRouteValid(ctx, host,
		RouteTarget{AppID: app.ID, RoutedSurfaceID: app.RoutedSurfaceID}, &app)
	if !valid {
		// A stale route cannot bypass a newly linked or suspended tenant
		// surface while the authoritative router is unavailable.
		return App{}, false, nil
	}
	b.metrics.ObserveRouteLookupStaleServed()
	if shouldLog {
		b.log.Warn("gateway: route lookup failed; serving last-known-good route",
			"host", host, "app_id", app.ID, "err", err)
	}
	return app, true, nil
}

// Pick returns one routable Target for appID via the per-app
// weighted picker (PR-B / issue #556). Returns ("", false) when
// the cache is empty (no wake has populated it yet, every cached
// instance was evicted, or the app has no live deployments).
// The handler must ensure capacity before calling Pick so this
// only returns false on the rare eviction race.
//
// Algorithm:
//
//  1. Look up the appPicker. nil or empty weights → false.
//  2. Single-deployment fast path: skip the weighted stride and
//     hand off to the sole targetSet's per-node sub-cursor
//     (byte-identical to pre-PR-B).
//  3. Multi-deployment: cursor.Add(1) mod 100 → slot, binary
//     search cum for the chosen deployment. If that targetSet is
//     empty (cold deployment), fall through to the largest-weight
//     deployment's targetSet (PR-C ships wake-fan-out to remove
//     the fallback).
//
// Sticky-warm affinity (ADR-025) applies at scheduler admission time. The
// targetSet request picker intentionally rotates across every routable
// instance so a multi-node burst is not pinned to the warm node.
// PickResult (issue #556 / PR-C) widens the legacy (Target, bool)
// tuple with two signals the handler needs to drive wake-fan-out:
//
//   - Picked: the deploymentID the weighted stride landed on. May be
//     empty when no live deployment is known (empty weights). Set on
//     every success path (warm single-dep, warm multi-dep, AND cold
//     multi-dep where the fallback is the same bucket).
//   - ColdBucket: when non-empty, signals "the bucket we landed on
//     has no routable Targets". Set ONLY on the cold multi-dep
//     fallback path. The handler uses this to decide whether to call
//     Backend.Admit(ctx, appID, ColdBucket, max) and retry Pick.
//
// On the legacy single-deployment fast path (byte-identical to
// pre-PR-B), Picked=weights[0].DeploymentID and ColdBucket="".
//
// PR-B's pre-existing behaviour is preserved: OK=false on empty
// cache / picker miss (the handler maps this to
// api.ErrAppConcurrencyReached — the WakeGate will retry). PR-C
// adds the signal tuple but does NOT change the failure semantics.
type PickResult struct {
	Target     Target
	OK         bool
	Picked     string
	ColdBucket string
}

func (b *PGBackend) Pick(appID string) PickResult {
	var warmHint string
	if b.warmHint != nil {
		if n, found := b.warmHint(appID); found {
			warmHint = n
		}
	}
	b.tgtMu.RLock()
	defer b.tgtMu.RUnlock()
	picker := b.appsPicker[appID]
	if picker == nil || len(picker.weights) == 0 {
		return PickResult{}
	}
	// Single-deployment fast path: byte-identical to pre-PR-B.
	if len(picker.weights) == 1 {
		deploymentID := picker.weights[0].DeploymentID
		return pickDeploymentLocked(picker, deploymentID, warmHint, "")
	}
	// Multi-deployment weighted stride.
	slot := int(picker.cursor.Add(1)-1) % 100
	if len(picker.sequence) == 100 {
		return pickDeploymentLocked(picker, picker.weights[picker.sequence[slot]].DeploymentID, warmHint, "")
	}
	chosen := picker.weights[0].DeploymentID // safe fallback if binary search misses
	// Binary search cum for smallest i with cum[i] > slot.
	lo, hi := 0, len(picker.cum)
	for lo < hi {
		mid := (lo + hi) / 2
		if picker.cum[mid] > slot {
			chosen = picker.weights[mid].DeploymentID
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return pickDeploymentLocked(picker, chosen, warmHint, "")
}

// AffinityDeployment resolves a stable customer key to the rollout bucket
// without requiring that bucket to be warm. The service proxy and response
// cache use this before endpoint selection so they share the public picker's
// exact cohort boundary.
func (b *PGBackend) AffinityDeployment(appID, key string) (string, bool) {
	if b == nil || appID == "" {
		return "", false
	}
	key, ok := normalizeVersionAffinityKey(key)
	if !ok {
		return "", false
	}
	b.tgtMu.RLock()
	defer b.tgtMu.RUnlock()
	return affinityDeployment(appID, key, b.appsPicker[appID])
}

// PickForVersionKey deterministically selects a rollout deployment, then
// rotates within that deployment's routable instances. A session-affinity
// instance is preferred only when it belongs to the selected deployment.
func (b *PGBackend) PickForVersionKey(appID, key, preferredInstanceID string) PickResult {
	if b == nil || appID == "" {
		return PickResult{}
	}
	key, ok := normalizeVersionAffinityKey(key)
	if !ok {
		return b.Pick(appID)
	}
	var warmHint string
	if b.warmHint != nil {
		if nodeID, found := b.warmHint(appID); found {
			warmHint = nodeID
		}
	}
	b.tgtMu.RLock()
	defer b.tgtMu.RUnlock()
	picker := b.appsPicker[appID]
	chosen, ok := affinityDeployment(appID, key, picker)
	if !ok {
		return PickResult{}
	}
	return pickDeploymentLocked(picker, chosen, warmHint, preferredInstanceID)
}

// pickDeploymentLocked selects inside chosen and preserves the existing cold
// bucket fallback. Callers must hold b.tgtMu.RLock.
func pickDeploymentLocked(picker *appPicker, chosen, warmHint, preferredInstanceID string) PickResult {
	set := picker.sets[chosen]
	if set == nil || set.routableCount() == 0 {
		// Cold deployment — fall through to the largest-weight
		// deployment's targetSet. Find by max Percent.
		//
		// PR-C: signal the handler via ColdBucket=chosen so it can
		// admit an instance on `chosen` and retry Pick. The
		// fallback below keeps the legacy "warmest bucket" path
		// operational during the rollout window (before any
		// wake-fan-out has run).
		var (
			fallbackID  string
			fallbackSet *targetSet
			best        int
		)
		for _, w := range picker.weights {
			s := picker.sets[w.DeploymentID]
			if s == nil || s.routableCount() == 0 {
				continue
			}
			if w.Percent > best || fallbackSet == nil {
				best = w.Percent
				fallbackID = w.DeploymentID
				fallbackSet = s
			}
		}
		if fallbackSet == nil {
			return PickResult{Picked: chosen, ColdBucket: chosen}
		}
		t, ok := fallbackSet.pick(warmHint)
		if !ok {
			return PickResult{Picked: chosen, ColdBucket: chosen}
		}
		t.DeploymentID = fallbackID
		return PickResult{Target: t, OK: true, Picked: chosen, ColdBucket: chosen}
	}
	if preferredInstanceID != "" {
		for _, target := range set.entries {
			if target.InstanceID == preferredInstanceID && target.routeReady() {
				target.DeploymentID = chosen
				return PickResult{Target: target, OK: true, Picked: chosen}
			}
		}
	}
	t, ok := set.pick(warmHint)
	if !ok {
		return PickResult{Picked: chosen, ColdBucket: chosen}
	}
	t.DeploymentID = chosen
	return PickResult{Target: t, OK: true, Picked: chosen}
}

// PinnedDeployment is the gateway-side projection of the deployment an alias
// pins: only what the not-serving refusal renders.
type PinnedDeployment struct {
	ID       string
	Revision int
	Status   string
	Live     bool
}

// PinnedDeploymentLookup reads one deployment's lifecycle state. The
// production weights store (cmd/gatewayd-internal weightsStoreAdapter)
// implements it; the picker itself never needs it.
type PinnedDeploymentLookup interface {
	PinnedDeployment(ctx context.Context, deploymentID string) (PinnedDeployment, error)
}

// The handler consults the production backend through this optional
// interface; keep the wiring a compile error rather than a silent fallback.
var _ pinnedDeploymentStatusReader = (*PGBackend)(nil)

// PinnedDeploymentStatus reports whether an alias-pinned deployment still
// serves, with a vN label and its status for the refusal message. ok is
// false when the store cannot answer.
func (b *PGBackend) PinnedDeploymentStatus(ctx context.Context, deploymentID string) (bool, string, string, bool) {
	lookup, isLookup := b.store.(PinnedDeploymentLookup)
	if !isLookup {
		return false, "", "", false
	}
	dep, err := lookup.PinnedDeployment(ctx, deploymentID)
	if err != nil {
		return false, "", "", false
	}
	label := dep.ID
	if dep.Revision > 0 {
		label = fmt.Sprintf("v%d", dep.Revision)
	}
	return dep.Live, label, dep.Status, true
}

// PickForDeployment selects only from deploymentID's routable target set.
// It is intentionally separate from the weighted customer picker: an
// authenticated promotion smoke must never verify a stable sibling by chance.

func (b *PGBackend) PickForDeployment(appID, deploymentID string) PickResult {
	return b.PickForDeploymentInstance(appID, deploymentID, "")
}

// A session hint is valid only inside the already selected deployment.
func (b *PGBackend) PickForDeploymentInstance(appID, deploymentID, preferredInstanceID string) PickResult {
	if b == nil || appID == "" || deploymentID == "" {
		return PickResult{}
	}
	b.tgtMu.RLock()
	picker := b.appsPicker[appID]
	if picker == nil {
		b.tgtMu.RUnlock()
		return PickResult{Picked: deploymentID, ColdBucket: deploymentID}
	}
	set := picker.sets[deploymentID]
	if set == nil {
		b.tgtMu.RUnlock()
		return PickResult{Picked: deploymentID, ColdBucket: deploymentID}
	}
	if preferredInstanceID != "" {
		for _, target := range set.entries {
			if target.InstanceID == preferredInstanceID && target.routeReady() {
				b.tgtMu.RUnlock()
				target.DeploymentID = deploymentID
				return PickResult{Target: target, OK: true, Picked: deploymentID}
			}
		}
	}
	target, ok := set.pick("")
	b.tgtMu.RUnlock()
	if !ok {
		return PickResult{Picked: deploymentID, ColdBucket: deploymentID}
	}
	target.DeploymentID = deploymentID
	return PickResult{Target: target, OK: true, Picked: deploymentID}
}

// PickForInstance prefers the supplied instance when it is still routable.
// Session affinity is deliberately best effort: a parked, failed, or
// deployment-retired instance is ignored and ordinary weighted round-robin
// selection resumes immediately.
func (b *PGBackend) PickForInstance(appID, instanceID string) PickResult {
	if b == nil {
		return PickResult{}
	}
	if appID == "" || instanceID == "" {
		return b.Pick(appID)
	}
	b.tgtMu.RLock()
	picker := b.appsPicker[appID]
	if picker != nil {
		for _, weight := range picker.weights {
			set := picker.sets[weight.DeploymentID]
			if set == nil {
				continue
			}
			for _, target := range set.entries {
				if target.InstanceID == instanceID && target.routeReady() {
					target.DeploymentID = weight.DeploymentID
					b.tgtMu.RUnlock()
					return PickResult{Target: target, OK: true, Picked: weight.DeploymentID}
				}
			}
		}
	}
	b.tgtMu.RUnlock()
	return b.Pick(appID)
}

// PickWarm is the production-only warm-path probe used by Handler. It keeps
// the fast path explicit at the seam: a routable target is sufficient evidence
// to skip HealthyCount and the wake gate, while an empty picker falls back to
// the existing ensureCapacity path. The method delegates to Pick so there is
// only one picker implementation and no divergence in deployment weighting or
// stale-target handling.
func (b *PGBackend) PickWarm(appID string) PickResult {
	return b.Pick(appID)
}

// HealthyCount returns the number of routable Targets currently cached for
// appID across all live deployments. It drives the WakeGate's no-routable-target
// predicate; readiness-withdrawn entries are not routable but remain included
// in CapacityCount and the admission cap. Σ over deployments — splitting
// traffic across N deployments does NOT double-bill the cap.
func (b *PGBackend) HealthyCount(appID string) int {
	b.tgtMu.RLock()
	n := b.routableTargetCountLocked(appID)
	b.tgtMu.RUnlock()
	return n
}

// ReadyNodeCounts returns appID's routable instances per node across its live
// deployments, sorted by node id (ADR-20261102081618 §5a).
func (b *PGBackend) ReadyNodeCounts(appID string) []NodeCount {
	b.tgtMu.RLock()
	defer b.tgtMu.RUnlock()
	picker := b.appsPicker[appID]
	if picker == nil {
		return nil
	}
	byNode := map[string]int{}
	for _, set := range picker.sets {
		for _, t := range set.entries {
			if t.routeReady() && t.NodeID != "" {
				byNode[t.NodeID]++
			}
		}
	}
	counts := make([]NodeCount, 0, len(byNode))
	for node, n := range byNode {
		counts = append(counts, NodeCount{NodeID: node, Ready: n})
	}
	sort.Slice(counts, func(i, j int) bool { return counts[i].NodeID < counts[j].NodeID })
	return counts
}

// LocalReadyTargets returns deploymentID's routable instances on nodeID,
// starting at a rotating offset so local first spreads a node's requests over
// its instances (ADR-20261102081618 §5c).
func (b *PGBackend) LocalReadyTargets(appID, deploymentID, nodeID string) []Target {
	b.tgtMu.RLock()
	defer b.tgtMu.RUnlock()
	picker := b.appsPicker[appID]
	if picker == nil || nodeID == "" {
		return nil
	}
	set := picker.sets[deploymentID]
	if set == nil {
		return nil
	}
	var local []Target
	for _, t := range set.entries {
		if t.routeReady() && t.NodeID == nodeID {
			t.DeploymentID = deploymentID
			local = append(local, t)
		}
	}
	if len(local) > 1 {
		start := int(set.localNext.Add(1)-1) % len(local)
		local = append(local[start:], local[:start]...)
	}
	return local
}

// CapacityCount returns all live cached instances, including targets
// temporarily withdrawn by readiness. These still consume scheduler capacity.
func (b *PGBackend) CapacityCount(appID string) int {
	b.tgtMu.RLock()
	n := b.targetCountLocked(appID)
	b.tgtMu.RUnlock()
	return n
}

// LaneCapacityCount counts the live cached instances of one serving lane of
// the app. An exact deployment outside the production weights (a stage or
// preview environment) is its own lane; otherwise the lane is the production
// traffic set. Environments carry their own max_concurrency, so a warm stage
// instance must not count against production's ceiling (prod 2026-11-19).
func (b *PGBackend) LaneCapacityCount(appID, deploymentID string) int {
	b.tgtMu.RLock()
	defer b.tgtMu.RUnlock()
	return b.laneCapacityCountLocked(appID, deploymentID)
}

// admitFastPathCountLocked counts the instances that let Admit answer at
// capacity without asking schedd. An exact deployment of a stage counts only
// its own: two warm production releases of an app with max_concurrency 1
// otherwise refused every wake of the stage, which schedd admits against the
// stage's own ceiling (prod 2026-12-23, a full clone answered 503). Weighted
// production traffic counts the production lane. An exact production revision
// outside the loaded weights counts the whole app, the cheap refusal
// ADR-20261123120000 keeps.
func (b *PGBackend) admitFastPathCountLocked(appID, deploymentID, scope string) int {
	picker := b.appsPicker[appID]
	if picker == nil {
		return 0
	}
	if !state.IsProductionScope(scope) {
		if deploymentID == "" {
			return b.targetCountLocked(appID)
		}
		if set := picker.sets[deploymentID]; set != nil {
			return len(set.entries)
		}
		return 0
	}
	weighted := deploymentID == "" && len(picker.weights) > 0
	for _, weight := range picker.weights {
		weighted = weighted || weight.DeploymentID == deploymentID
	}
	if !weighted {
		return b.targetCountLocked(appID)
	}
	return b.laneCapacityCountLocked(appID, deploymentID)
}

func (b *PGBackend) laneCapacityCountLocked(appID, deploymentID string) int {
	picker := b.appsPicker[appID]
	if picker == nil {
		return 0
	}
	production := make(map[string]bool, len(picker.weights))
	for _, weight := range picker.weights {
		production[weight.DeploymentID] = true
	}
	if deploymentID != "" && !production[deploymentID] {
		if set := picker.sets[deploymentID]; set != nil {
			return len(set.entries)
		}
		return 0
	}
	n := 0
	for id, set := range picker.sets {
		if production[id] {
			n += len(set.entries)
		}
	}
	return n
}

func (b *PGBackend) routableTargetCountLocked(appID string) int {
	picker := b.appsPicker[appID]
	if picker == nil {
		return 0
	}
	n := 0
	for _, weight := range picker.weights {
		if set := picker.sets[weight.DeploymentID]; set != nil {
			for _, target := range set.entries {
				if target.routeReady() {
					n++
				}
			}
		}
	}
	return n
}

func (b *PGBackend) targetCountLocked(appID string) int {
	picker := b.appsPicker[appID]
	if picker == nil {
		return 0
	}
	n := 0
	for _, set := range picker.sets {
		n += len(set.entries)
	}
	return n
}

// RecordTarget adds a target returned by an out-of-band wake path to the
// gateway picker. The normal HTTP admission path calls Admit, which records
// its own target; synth/cron wakes call schedd directly and must publish the
// same routing handle or the next public request will see a running VM as
// unavailable. Re-recording an instance is idempotent.
func (b *PGBackend) RecordTarget(appID string, target Target) {
	if b == nil || appID == "" || target.InstanceID == "" || target.NodeID == "" {
		return
	}
	if target.AppID == "" {
		target.AppID = appID
	}
	if target.AddedAt.IsZero() {
		target.AddedAt = time.Now()
	}
	b.tgtMu.Lock()
	defer b.tgtMu.Unlock()
	b.recordTargetLocked(appID, target)
}

func (b *PGBackend) recordTargetLocked(appID string, target Target) {
	if target.AppID != "" && target.AppID != appID {
		return
	}
	target.AppID = appID
	if b.readinessLoader != nil {
		target.readinessVerificationRequired = true
		b.inheritTargetReadinessLocked(appID, &target)
		b.readinessGeneration++
		target.readinessGeneration = b.readinessGeneration
	}
	b.purgeStaleTargetsLocked(time.Now())
	b.purgeReadinessStateLocked(time.Now())
	if b.targetQuarantinedLocked(appID, target, time.Now()) {
		return
	}
	if b.metrics != nil {
		// A new release's request series start at zero from its first
		// routed instance, not its first request (prod hunt r58 follow-up).
		b.metrics.deploymentLabels.admitSeen(appID, target.DeploymentID)
	}
	if target.ReadinessGates != nil && len(target.ReadinessGates.RequiredSources) > 0 {
		target.RequiresReadiness = true
	}
	if !target.RequiresReadiness && !target.hasReadinessConfiguration() {
		if readiness, ok := b.readinessState[readinessLifetimeStateKey(appID, target.InstanceID, target.WakeID, target.NodeID, "")]; ok {
			target.RequiresReadiness = true
			applyReadinessState(&target, "", readiness)
		}
	}
	if b.readinessLoader != nil && target.RequiresReadiness && target.ReadinessVerifiedUntil.IsZero() && !target.ReadinessUnavailable {
		target.ReadinessVerifiedUntil = time.Now().Add(api.TrafficReadinessLease)
	}
	if target.RequiresReadiness {
		target.ReadinessGates = cloneReadinessGates(target.ReadinessGates)
		var sources []string
		if target.ReadinessGates != nil {
			sources = target.ReadinessGates.RequiredSources
		}
		if len(sources) == 0 {
			sources = []string{""}
		}
		for _, source := range sources {
			if readiness, ok := b.readinessState[readinessLifetimeStateKey(appID, target.InstanceID, target.WakeID, target.NodeID, source)]; ok {
				applyReadinessState(&target, source, readiness)
			}
		}
		if target.ReadinessGates == nil || len(target.ReadinessGates.RequiredSources) == 0 {
			readiness, ok := ReadinessState{}, false
			if target.ReadinessGates != nil {
				readiness, ok = target.ReadinessGates.States[""]
			}
			if ok {
				target.Ready = readiness.Ready
			} else if target.ReadinessUpdatedAt.IsZero() {
				target.Ready = false
			}
		} else {
			target.Ready = target.routeReady()
		}
	}
	picker := b.appsPicker[appID]
	if picker == nil {
		picker = &appPicker{sets: map[string]*targetSet{}}
		b.appsPicker[appID] = picker
	}
	bucket := target.DeploymentID
	if bucket == "" {
		bucket = "_legacy"
		target.DeploymentID = bucket
	}
	set := picker.sets[bucket]
	if set == nil {
		set = &targetSet{subCursors: map[string]*atomic.Uint64{}}
		picker.sets[bucket] = set
	}
	if b.store == nil && !picker.weightsAuthoritative && len(picker.weights) == 0 {
		setPickerWeights(picker, []deploymentWeight{{DeploymentID: bucket, Percent: 100}})
	}
	if b.placementLoader != nil && target.PlacementVerifiedUntil.IsZero() {
		// A scheduler publication starts a bounded lease. Replaying a cached
		// identity cannot renew verification or clear a prior repair failure.
		target.PlacementVerifiedUntil = time.Now().Add(api.TrafficPlacementLease)
		for _, old := range set.entries {
			if sameTargetPlacement(old, target) {
				target.PlacementVerifiedUntil = old.PlacementVerifiedUntil
				target.PlacementUnavailable = old.PlacementUnavailable
				break
			}
		}
	}
	set.add(target)
	b.markPlacementHydrationChangedLocked(appID)
	picker.placementGeneration++
}

// SetInstanceReadiness retains the legacy unscoped readiness update surface.
// New callers should use SetInstanceReadinessSource so independent probes are
// combined instead of overwriting one another.
func (b *PGBackend) SetInstanceReadiness(appID, instanceID, status string, at time.Time, eventID int64) {
	b.SetInstanceReadinessSource(appID, instanceID, "", status, at, eventID)
}

// SetInstanceReadinessSource applies one source's latest readiness transition
// to matching cached targets. Updates are ordered per source so one gate cannot
// mask or roll back another gate's independent state.
func (b *PGBackend) SetInstanceReadinessSource(appID, instanceID, source, status string, at time.Time, eventID int64) {
	b.SetInstanceReadinessForTarget(appID, instanceID, "", "", source, status, at, eventID)
}

// Identified wakes accept only observations from their current node and wake.
// The cache key also scopes events that arrive before admission.
func (b *PGBackend) SetInstanceReadinessForTarget(appID, instanceID, wakeID, nodeID, source, status string, at time.Time, eventID int64) {
	if b == nil || appID == "" || instanceID == "" || at.IsZero() {
		return
	}
	ready := false
	switch status {
	case "ready":
		ready = true
	case "unready":
	default:
		return
	}
	b.tgtMu.Lock()
	defer b.tgtMu.Unlock()
	b.purgeReadinessStateLocked(time.Now())
	if b.readinessState == nil {
		b.readinessState = make(map[string]instanceReadiness)
	}
	key := readinessLifetimeStateKey(appID, instanceID, wakeID, nodeID, source)
	current := b.readinessState[key]
	if !current.at.IsZero() && !readinessAfter(at, eventID, current.at, current.eventID) {
		return
	}
	if picker := b.appsPicker[appID]; picker != nil {
		for _, set := range picker.sets {
			for _, target := range set.entries {
				if target.InstanceID != instanceID || target.WakeID != wakeID || (wakeID != "" && target.NodeID != nodeID) || !target.requiresReadinessSource(source) {
					continue
				}
				if target.ReadinessGates != nil {
					if current, ok := target.ReadinessGates.States[source]; ok && !readinessAfter(at, eventID, current.UpdatedAt, current.EventID) {
						return
					}
				}
			}
		}
	}
	b.readinessState[key] = instanceReadiness{ready: ready, at: at, eventID: eventID}
	picker := b.appsPicker[appID]
	if picker == nil {
		return
	}
	for _, set := range picker.sets {
		for i := range set.entries {
			target := &set.entries[i]
			if target.InstanceID != instanceID || target.WakeID != wakeID || (wakeID != "" && target.NodeID != nodeID) || !target.requiresReadinessSource(source) {
				continue
			}
			if target.ReadinessGates == nil {
				target.ReadinessGates = &ReadinessGates{}
			}
			if target.ReadinessGates.States == nil {
				target.ReadinessGates.States = make(map[string]ReadinessState)
			}
			target.ReadinessGates.States[source] = ReadinessState{Ready: ready, UpdatedAt: at, EventID: eventID}
			target.RequiresReadiness = true
			if len(target.ReadinessGates.RequiredSources) == 0 {
				target.Ready = ready
			} else {
				target.Ready = target.routeReady()
			}
			noteReadinessFreshness(target, at, eventID)
		}
	}
}

func readinessStateKey(appID, instanceID, source string) string {
	return staleTargetKey(appID, instanceID) + "\x00" + source
}

func (b *PGBackend) targetQuarantinedLocked(appID string, target Target, now time.Time) bool {
	for _, key := range []string{staleTargetKey(appID, target.InstanceID), staleTargetWakeKey(appID, target.InstanceID, target.WakeID), staleTargetLifetimeKey(appID, target.InstanceID, target.WakeID, target.NodeID)} {
		if until, ok := b.staleTargets[key]; ok && until.After(now) {
			return true
		}
	}
	// Missing wake metadata cannot prove that this is a replacement VM.
	if target.WakeID == "" {
		prefix := staleTargetKey(appID, target.InstanceID) + "\x00"
		for key, until := range b.staleTargets {
			if strings.HasPrefix(key, prefix) && until.After(now) {
				return true
			}
		}
	}
	return false
}

func readinessLifetimeStateKey(appID, instanceID, wakeID, nodeID, source string) string {
	if wakeID == "" {
		return readinessStateKey(appID, instanceID, source)
	}
	return staleTargetLifetimeKey(appID, instanceID, wakeID, nodeID) + "\x00" + source
}

func staleTargetWakeKey(appID, instanceID, wakeID string) string {
	return staleTargetKey(appID, instanceID) + "\x00" + wakeID
}

func staleTargetLifetimeKey(appID, instanceID, wakeID, nodeID string) string {
	return staleTargetWakeKey(appID, instanceID, wakeID) + "\x00" + nodeID
}

func cloneReadinessGates(in *ReadinessGates) *ReadinessGates {
	if in == nil {
		return nil
	}
	out := &ReadinessGates{RequiredSources: append([]string(nil), in.RequiredSources...), States: make(map[string]ReadinessState, len(in.States))}
	for source, state := range in.States {
		out.States[source] = state
	}
	return out
}

func applyReadinessState(target *Target, source string, readiness instanceReadiness) {
	if target.ReadinessGates == nil {
		target.ReadinessGates = &ReadinessGates{}
	}
	if target.ReadinessGates.States == nil {
		target.ReadinessGates.States = make(map[string]ReadinessState)
	}
	current, ok := target.ReadinessGates.States[source]
	if !ok || readinessAfter(readiness.at, readiness.eventID, current.UpdatedAt, current.EventID) {
		target.ReadinessGates.States[source] = ReadinessState{Ready: readiness.ready, UpdatedAt: readiness.at, EventID: readiness.eventID}
	}
	noteReadinessFreshness(target, readiness.at, readiness.eventID)
}

func noteReadinessFreshness(target *Target, at time.Time, eventID int64) {
	if target.ReadinessUpdatedAt.IsZero() || readinessAfter(at, eventID, target.ReadinessUpdatedAt, target.ReadinessEventID) {
		target.ReadinessUpdatedAt = at
		target.ReadinessEventID = eventID
	}
}

func (t Target) requiresReadinessSource(source string) bool {
	if t.ReadinessGates == nil || len(t.ReadinessGates.RequiredSources) == 0 {
		return t.RequiresReadiness && source == ""
	}
	for _, required := range t.ReadinessGates.RequiredSources {
		if required == source {
			return true
		}
	}
	return false
}

func (b *PGBackend) purgeReadinessStateLocked(now time.Time) {
	for key, readiness := range b.readinessState {
		if now.Sub(readiness.at) > readinessStateRetention {
			delete(b.readinessState, key)
		}
	}
}

func readinessAfter(at time.Time, eventID int64, otherAt time.Time, otherEventID int64) bool {
	return at.After(otherAt) || (at.Equal(otherAt) && eventID > otherEventID)
}

func staleTargetKey(appID, instanceID string) string {
	return appID + "\x00" + instanceID
}

// purgeStaleTargetsLocked bounds the quarantine map without adding work to
// Pick. It runs only on cache mutation/reconciliation paths, which are already
// uncommon compared with request routing.
func (b *PGBackend) purgeStaleTargetsLocked(now time.Time) {
	for key, until := range b.staleTargets {
		if !until.After(now) {
			delete(b.staleTargets, key)
		}
	}
}

// Admit asks schedd to admit ONE additional instance for appID
// (issue #168). On the admitted path the new Target is added to
// the per-deployment targetSet keyed by deploymentID (PR-B /
// issue #556). On the at-capacity path the engine's typed result
// is passed through. On a real failure (RAM headroom, chooser,
// store) the error is preserved.
//
// PR-B: the cap check now sums across all per-deployment
// targetSets (issue #556 acceptance #3) so a burst cannot
// over-admit across deployments. Concurrent callers serialize on
// tgtMu. The Target is stamped with DeploymentID from the wire so
// the picker can route subsequent requests to the same bucket.
//
// scope (issue #272 / ADR-095 PR-B): the per-lookup scope label
// forwarded to schedd. Empty = prod (legacy). Non-empty = preview
// (e.g. "pr-42") — schedd uses it to resolve the preview app's
// live deployment row (LiveDeploymentForScope) and load the
// scope's env vars. The pre-PR-B schedd client signature does
// not carry scope; this method records it on the request shape
// for the test spy (PGBackend_AdmitScope) and forwards it
// through the full chain once the proto + schedd engine
// signature widen (PR-B step 5).
//
// method is the wake-outcome schedd actually performed (ADR-028).
// On the admitted path the value is WakeMethodSnapshotRestore or
// WakeMethodColdBoot; on at-capacity and error paths it is
// WakeMethodUnspecified.
//
// Phase 2 / Gate A: when WithAppResolver + WithClientForApp are
// configured, Admit first resolves the owning schedd via
// apps.node_id. Otherwise it falls through to the legacy single
// b.sched field.
// trigger (ADR-127): wake-boot trigger enum value forwarded to
// schedd's AdmitInstance RPC and stamped on the emitted
// wake.boot_started / wake.boot_completed events. The gateway
// always passes "gateway"; future callers (synth handler, replay
// worker) can pass a distinct closed-enum value.
const admissionLifecycleTimeout = 40 * time.Second

type admitResult struct {
	wakeID     string
	method     WakeMethod
	atCapacity bool
	err        error
}

// Admit keeps the request-facing wait cancellable while the underlying
// scheduler admission continues on a bounded lifecycle context. A client
// timeout must not cancel a VM restore after schedd has reserved it; the
// synchronous worker still publishes the target for the next request.
func (b *PGBackend) Admit(ctx context.Context, appID, deploymentID, scope, trigger string, maxConcurrency int) (string, WakeMethod, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", WakeMethodUnspecified, false, err
	}
	lifecycleCtx, lifecycleCancel := context.WithTimeout(context.WithoutCancel(ctx), admissionLifecycleTimeout)
	resultCh := make(chan admitResult, 1)
	go func() {
		defer lifecycleCancel()
		wakeID, method, atCapacity, err := b.admitSynchronous(lifecycleCtx, appID, deploymentID, scope, trigger, maxConcurrency)
		resultCh <- admitResult{wakeID: wakeID, method: method, atCapacity: atCapacity, err: err}
	}()
	select {
	case result := <-resultCh:
		return result.wakeID, result.method, result.atCapacity, result.err
	case <-ctx.Done():
		return "", WakeMethodUnspecified, false, ctx.Err()
	}
}

func (b *PGBackend) admitSynchronous(ctx context.Context, appID, deploymentID, scope, trigger string, maxConcurrency int) (string, WakeMethod, bool, error) {
	// Test seam (issue #272 / ADR-095 PR-B): the per-call scope arg
	// is recorded on the backend so the unit test (TestPGBackend_AdmitScope)
	// can assert which scope each admit carried. Production code
	// reads b.lastScope via the gateway's test infrastructure; the
	// field is intentionally exported-set via method so tests under
	// different packages can read it without a public field.
	b.recordScope(appID, scope)
	// Cheap fast path: refuse before we spend a gRPC round-trip.
	// Σ over the per-deployment targetSets of the requested lane (issue #556
	// acceptance #3). A deployment smoke always asks schedd (skipsAdmitFastPath).
	b.tgtMu.Lock()
	picker := b.appsPicker[appID]
	if picker != nil && !skipsAdmitFastPath(trigger) && b.admitFastPathCountLocked(appID, deploymentID, scope) >= maxConcurrency {
		b.tgtMu.Unlock()
		return "", WakeMethodUnspecified, true, nil
	}
	b.tgtMu.Unlock()

	sched, err := b.resolveSched(ctx, appID)
	if err != nil {
		return "", WakeMethodUnspecified, false, err
	}

	// PR-C wake-fan-out: forward the per-deployment hint to
	// schedd so the new instance is admitted on the specific
	// live deployment the picker landed on. Empty falls through
	// to schedd's default (newest live deployment) — the legacy
	// single-deployment path.
	markWakeAdmissionStarted(ctx)
	var identity api.PlatformIdentity
	var instanceID, nodeID, returnedDeploymentID, wakeID string
	var rawMethod int32
	var atCapacity bool
	var port int
	if rich, ok := sched.(provenanceAdmitter); ok {
		instanceID, nodeID, returnedDeploymentID, wakeID, rawMethod, atCapacity, port, identity, err = rich.AdmitInstanceWithIdentity(ctx, appID, deploymentID, scope, trigger)
	} else {
		instanceID, nodeID, returnedDeploymentID, wakeID, rawMethod, atCapacity, port, err = sched.AdmitInstance(ctx, appID, deploymentID, scope, trigger)
	}
	markWakeSchedulerComplete(ctx)
	// NOTE: ADR-098's `EnsureWake(ctx, appID)` is the new single-flight
	// hot-path primitive on the gateway's Wake flow (pkg/gateway/pgbackend.go
	// Wake method, issue #854 / PR #854 / 93059ff4). EnsureWake does NOT yet
	// take a scope — its scope support is a future ADR-098 follow-up. PR-B
	// (issue #272 / ADR-095) keeps AdmitInstance's 4-arg signature so the
	// preview path can route to the preview ledger. Both interfaces stay
	// additive per ADR-016.
	if err != nil {
		return "", WakeMethodUnspecified, false, err
	}
	return b.recordAdmissionWithIdentity(ctx, appID, deploymentID, instanceID, nodeID, returnedDeploymentID, wakeID, rawMethod, atCapacity, port, identity)
}

// recordAdmission applies one successful schedd result to the gateway's
// target picker. Keeping this separate from the RPC wrapper lets the bounded
// burst path reuse the exact same cache and deployment-bucket semantics as a
// normal Admit call.
func (b *PGBackend) recordAdmission(ctx context.Context, appID, deploymentID, instanceID, nodeID, returnedDeploymentID, wakeID string, rawMethod int32, atCapacity bool, port int) (string, WakeMethod, bool, error) {
	return b.recordAdmissionWithIdentity(ctx, appID, deploymentID, instanceID, nodeID, returnedDeploymentID, wakeID, rawMethod, atCapacity, port, api.PlatformIdentity{})
}

func (b *PGBackend) recordAdmissionWithIdentity(ctx context.Context, appID, deploymentID, instanceID, nodeID, returnedDeploymentID, wakeID string, rawMethod int32, atCapacity bool, port int, identity api.PlatformIdentity) (string, WakeMethod, bool, error) {
	// Use the deploymentID schedd actually used (matches the
	// bucket the picker will route to); fall through to the
	// caller's hint if schedd returned "".
	if returnedDeploymentID != "" {
		deploymentID = returnedDeploymentID
	}
	if identity.AppID == "" {
		identity.AppID = appID
	}
	if identity.DeploymentID != "" {
		deploymentID = identity.DeploymentID
	}
	if identity.InstanceID == "" {
		identity.InstanceID = instanceID
	}
	if identity.NodeID == "" {
		identity.NodeID = nodeID
	}
	method := scheddWakeMethodToGateway(rawMethod)
	// AdmitInstance carries atCapacity as a dedicated field
	// (issue #168). Empty nodeID/instanceID are the legacy
	// "no live deployment" signal — kept for parity with
	// the EnsureWake path main migrates the Wake flow onto
	// (ADR-098); AdmitInstance's typed at-capacity is the
	// primary signal here.
	if atCapacity || nodeID == "" || instanceID == "" {
		if atCapacity && b.placementLoader != nil {
			err := b.hydrateCurrentTargets(ctx, appID)
			if errors.Is(err, ErrTargetPlacementChanged) {
				// The replica the caller waits for can be admitted while this
				// read is in flight; that read is stale, not wrong. Take one
				// fresh read, as the control-plane repair poll does.
				err = b.hydrateCurrentTargets(ctx, appID)
			}
			return "", WakeMethodUnspecified, true, err
		}
		if atCapacity && b.liveTargetLoader != nil {
			targets, loadErr := b.liveTargetLoader(ctx, appID)
			if loadErr != nil {
				b.log.Warn("gateway: live target hydration failed", "app_id", appID, "err", loadErr)
			} else {
				for _, target := range targets {
					b.RecordTarget(appID, target)
				}
			}
		}
		return "", WakeMethodUnspecified, true, nil
	}
	target := Target{
		AppID:               appID,
		NodeID:              nodeID,
		InstanceID:          instanceID,
		WakeID:              wakeID,
		AddedAt:             time.Now(),
		Port:                port,
		DeploymentID:        deploymentID,
		Region:              identity.Region,
		CommitSHA:           identity.CommitSHA,
		DeploymentTag:       identity.DeploymentTag,
		DeploymentCreatedAt: identity.DeploymentCreatedAt,
		ImageDigest:         identity.ImageDigest,
	}
	readinessErr := b.RecordTargetWithReadiness(ctx, appID, target)
	markWakeTargetPublished(ctx)
	if readinessErr != nil {
		return wakeID, method, false, readinessErr
	}
	return wakeID, method, false, nil
}

// EvictInstance drops a specific instance from its app's per-deployment
// targetSets (PR-B / issue #556). The instance_changed notification
// loop calls this with the instance_id from the pg_notify payload;
// only that single entry is removed across all per-deployment
// buckets, leaving any other instances routable.
//
// Walks every per-deployment targetSet under the app's picker —
// we don't know which bucket owns the instance without an index.
// If the picker is empty after the walk and its weights did not come
// from the store, the picker is dropped.
// Per-bucket targetSets are preserved even when their entries
// become empty (cold deployment under non-zero weight); only the
// picker-level drop happens here. The per-deployment weight
// removal is RefreshDeploymentWeights's job — that's where we
// learn a deployment is no longer 'live'.
func (b *PGBackend) EvictInstance(appID, instanceID string) {
	b.evictTargetLifetime(Target{AppID: appID, InstanceID: instanceID}, false, false, true)
}

// WithdrawInstance removes an instance's routes without quarantining its ID.
// A frozen instance (ADR-1151) comes back under the same ID when schedd
// thaws it, so the next RUNNING record must be routable at once; the
// stale-target quarantine would hold it out for TrafficStaleTargetQuarantine.
func (b *PGBackend) WithdrawInstance(appID, instanceID string) {
	b.evictTargetLifetime(Target{AppID: appID, InstanceID: instanceID}, false, false, false)
}

// EvictInstanceForWake consumes lifecycle notifications without letting a
// delayed terminal event remove a replacement wake of the same instance.
func (b *PGBackend) EvictInstanceForWake(appID, instanceID, wakeID string) {
	if wakeID == "" {
		b.EvictInstance(appID, instanceID)
		return
	}
	b.evictTargetLifetime(Target{AppID: appID, InstanceID: instanceID, WakeID: wakeID}, true, false, true)
}

// EvictInstanceForRoutingIdentity also fences a migration's previous node.
func (b *PGBackend) EvictInstanceForRoutingIdentity(appID, instanceID, wakeID, nodeID string) {
	if nodeID == "" {
		b.EvictInstanceForWake(appID, instanceID, wakeID)
		return
	}
	b.evictTargetLifetime(Target{AppID: appID, InstanceID: instanceID, WakeID: wakeID, NodeID: nodeID}, true, true, true)
}

// EvictRoutedTarget is used by a forward already bound to one routing lifetime.
func (b *PGBackend) EvictRoutedTarget(target Target) {
	if target.routingWakeID != "" {
		target.WakeID = target.routingWakeID
	}
	b.evictTargetLifetime(target, true, true, true)
}

// evictTargetLifetime removes the matching routing lifetime. Eviction
// quarantines it; a withdrawal (quarantine=false) clears the instance's
// readiness and its own quarantine instead, so a thaw re-reports and routes
// at once, while quarantines of other lifetimes of the same ID stay.
func (b *PGBackend) evictTargetLifetime(captured Target, matchWake, matchNode, quarantine bool) {
	if b == nil || captured.AppID == "" || captured.InstanceID == "" {
		return
	}
	b.tgtMu.Lock()
	defer b.tgtMu.Unlock()
	b.markPlacementHydrationChangedLocked(captured.AppID)
	if b.staleTargets == nil {
		b.staleTargets = make(map[string]time.Time)
	}
	now := time.Now()
	b.purgeStaleTargetsLocked(now)
	if !quarantine {
		prefix := staleTargetKey(captured.AppID, captured.InstanceID) + "\x00"
		for key := range b.readinessState {
			if strings.HasPrefix(key, prefix) {
				delete(b.readinessState, key)
			}
		}
		delete(b.staleTargets, staleTargetKey(captured.AppID, captured.InstanceID))
	}
	picker := b.appsPicker[captured.AppID]
	removed, remaining := false, 0
	if picker != nil {
		picker.placementGeneration++
		for _, set := range picker.sets {
			for _, target := range set.entries {
				if target.InstanceID != captured.InstanceID || (matchWake && target.WakeID != captured.WakeID) || (matchNode && target.NodeID != captured.NodeID) {
					continue
				}
				target.AppID = captured.AppID
				if quarantine {
					b.quarantineTargetLocked(target, now)
				} else if target.WakeID != "" {
					delete(b.staleTargets, staleTargetLifetimeKey(target.AppID, target.InstanceID, target.WakeID, target.NodeID))
				}
				set.remove(target.InstanceID)
				removed = true
				break
			}
			remaining += len(set.entries)
		}
		// An empty picker keeps weights read from the store: deployment_changed
		// keeps them current, and a target recorded later (a thaw or restore
		// another request is waiting for) is routable only through them.
		// Without weights, HealthyCount and Pick never see it.
		if remaining == 0 && !picker.weightsAuthoritative {
			delete(b.appsPicker, captured.AppID)
		}
	}
	if !removed && quarantine {
		key := staleTargetKey(captured.AppID, captured.InstanceID)
		if matchWake {
			key = staleTargetWakeKey(captured.AppID, captured.InstanceID, captured.WakeID)
		}
		if matchNode {
			key = staleTargetLifetimeKey(captured.AppID, captured.InstanceID, captured.WakeID, captured.NodeID)
		}
		b.staleTargets[key] = now.Add(api.TrafficStaleTargetQuarantine)
	}
}

func (b *PGBackend) quarantineTargetLocked(target Target, now time.Time) {
	if b.staleTargets == nil {
		b.staleTargets = make(map[string]time.Time)
	}
	key := staleTargetKey(target.AppID, target.InstanceID)
	if target.WakeID != "" {
		key = staleTargetLifetimeKey(target.AppID, target.InstanceID, target.WakeID, target.NodeID)
	}
	b.staleTargets[key] = now.Add(api.TrafficStaleTargetQuarantine)
	prefix := key + "\x00"
	for stateKey := range b.readinessState {
		if strings.HasPrefix(stateKey, prefix) {
			delete(b.readinessState, stateKey)
		}
	}
}

// RecoverStaleTarget asynchronously restores one serving slot after the
// handler evicts a target that the forwarder proved stale. It is deliberately
// detached from the request context: the failed request must not cancel the
// replacement admission, and a bounded lifecycle context prevents a broken
// schedd from leaving a goroutine behind indefinitely.
func (b *PGBackend) RecoverStaleTarget(ctx context.Context, appID, scope string, maxConcurrency int) {
	if b == nil || appID == "" || maxConcurrency <= 0 {
		return
	}
	deploymentID := ""
	healthy := func() int { return b.HealthyCount(appID) }
	if routing, ok := publicRoutingSnapshot(ctx); ok {
		if routing.AppID != appID || routing.SelectedDeploymentID == "" {
			return
		}
		// Fresh public policy bypasses picker weights. Recovery must reuse a
		// healthy sibling in this captured cohort, or restore this same cohort
		// and scope without consulting a later traffic policy.
		deploymentID, scope = routing.SelectedDeploymentID, routing.admissionScope()
		healthy = func() int { return b.HealthyCountForDeployments(appID, []string{deploymentID}) }
	}
	if healthy() > 0 {
		return
	}
	go func() {
		_, err, _ := b.staleTargetRecovery.Do(appID, func() (any, error) {
			if healthy() > 0 {
				return nil, nil
			}
			lifecycleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), admissionLifecycleTimeout)
			defer cancel()
			_, _, atCapacity, err := b.admitSynchronous(lifecycleCtx, appID, deploymentID, scope, "stale_target_recovery", maxConcurrency)
			if err != nil {
				return nil, err
			}
			if atCapacity {
				// Another producer may have admitted the replacement while
				// the local cache was empty. Reconcile so this process does
				// not immediately send another request into a false cold
				// path.
				if reconcileErr := b.ReconcileLiveTargets(lifecycleCtx, appID); reconcileErr != nil {
					return nil, reconcileErr
				}
			}
			return nil, nil
		})
		if err != nil && b.log != nil {
			b.log.Warn("gateway: stale target recovery failed", "app_id", appID, "err", err)
		}
	}()
}

// EvictTarget drops ALL cached targets for appID (legacy contract).
// Kept for callers that don't yet parse the instance_id from the
// instance_changed payload — under-evicts nothing because the next
// request will Pick from what's left and miss if everything's gone,
// then re-admit. New code should prefer EvictInstance.
func (b *PGBackend) EvictTarget(appID string) {
	b.tgtMu.Lock()
	b.markPlacementHydrationChangedLocked(appID)
	delete(b.appsPicker, appID)
	b.tgtMu.Unlock()
}

// RefreshDeploymentWeights (PR-B / issue #556) reloads the
// per-deployment weight table for appID from the store. The
// notify loop calls this on db.NotifyDeploymentChanged so a
// `faas traffic set --percent 25` takes effect within ~1s
// without restarting the edge.
//
// Behaviour:
//
//   - Reads LiveDeployments(appID). An empty result retains an authoritative
//     empty weight table, so later target hydration cannot create default
//     traffic for an explicitly routed stage or retained deployment.
//   - Builds a new weights slice filtered to Percent > 0, sorted
//     (Percent DESC, DeploymentID ASC) for stable tie-break on the
//     cumulative-weight binary search.
//   - Rebuilds cum so cum[len-1] = 100. PR-A's UpdateDeploymentTraffic
//     enforces Σ=100 under FOR UPDATE; the test data may carry
//     a deployment with Percent=0 (sibling of a 100% primary),
//     which we filter out.
//   - Existing per-deployment targetSets are preserved. Instances
//     stay routable through the picker; only the weight table
//     flips.
//
// Returns the error wrapped with operation context. The notify
// handler logs-and-continues on a non-nil error — a brief
// staleness window is preferable to crashing the edge.
func (b *PGBackend) RefreshDeploymentWeights(ctx context.Context, appID string) error {
	if b.store == nil {
		// No store wired — nothing to refresh. The picker
		// retains its initial weights until the daemon
		// restarts. Production always wires the store from
		// cmd/gatewayd-internal so this branch is a test seam.
		return nil
	}
	unlock, err := b.lockWeightsRefresh(ctx, appID)
	if err != nil {
		return err
	}
	defer unlock()
	snapshot, err := readDeploymentWeightsSnapshot(ctx, b.store, appID)
	if err != nil {
		return fmt.Errorf("gatewayd-internal: refresh deployment weights app=%s: %w", appID, err)
	}
	rows := snapshot.Rows
	next := buildDeploymentWeights(rows)
	b.tgtMu.Lock()
	b.markPlacementHydrationChangedLocked(appID)
	picker, ok := b.appsPicker[appID]
	if !ok {
		picker = &appPicker{sets: map[string]*targetSet{}}
		b.appsPicker[appID] = picker
	}
	setPickerWeights(picker, next)
	picker.placementGeneration++
	picker.weightsAuthoritative = true
	// Existing per-deployment targetSets in picker.sets are
	// preserved — instances stay routable through the picker.
	//
	// PR-C stale-set pruning: if a deployment is no longer in
	// the live weight table AND its targetSet is empty, drop it
	// from picker.sets. Without this prune, a deployment that
	// has been superseded would linger in picker.sets and
	// HealthyCount would over-count on the empty-set branch
	// (sets are walked by len(set.entries) but stale entries
	// stay until the next instance_changed notification — and a
	// deployment that's been superseded will never produce
	// another instance_changed). Empty-set + not-in-weights is
	// the precise signal that the deployment is gone.
	for id, set := range picker.sets {
		if len(set.entries) == 0 && !pickerHasDeploymentByID(next, id) {
			delete(picker.sets, id)
		}
	}
	b.tgtMu.Unlock()
	if observer, ok := b.store.(InstalledWeightsSnapshotObserver); ok {
		if err := observer.DeploymentWeightsSnapshotInstalled(ctx, appID, snapshot); err != nil {
			return fmt.Errorf("confirm installed deployment snapshot: %w", err)
		}
		return nil
	}
	if observer, ok := b.store.(InstalledWeightsObserver); ok {
		if err := observer.DeploymentWeightsInstalled(ctx, appID, rows); err != nil {
			return fmt.Errorf("confirm installed deployment weights: %w", err)
		}
	}
	return nil
}

// RefreshMirrorRules (issue #72 / ADR-125 PR-A3) reloads the
// per-app mirror-rule cache from the store. The notify loop
// calls this on db.NotifyDeploymentChanged when payload.kind ==
// "mirror" (the apid CRUD handlers stamp the discriminator — see
// cmd/apid/handlers_mirror.go + the kind="mirror" arm in
// cmd/gatewayd-internal/backend.go).
//
// Behaviour:
//
//   - Reads ListMirrorRules(appID). The store returns every rule
//     (enabled or not); the gateway filters to Enabled=true
//     because the dispatch goroutine (commit 3) only ever
//     fires for enabled rules.
//   - Swaps the slice under mirrorMu.Lock; the previous slice is
//     garbage once no goroutine holds a reference. The map entry
//     is created on the first refresh for an app; subsequent
//     refreshes overwrite in place.
//   - Empty slice ≠ cache miss: a rule-less app still gets a
//     map entry pointing at an empty non-nil slice, so the
//     handler's LookupMirrorRules returns ([]MirrorRuleRow{},
//     true) — the dispatch goroutine sees "no mirror" without
//     paying for a second cache check.
//
// Returns the error wrapped with operation context. The notify
// handler logs-and-continues on a non-nil error — a brief
// staleness window is preferable to crashing the edge.
func (b *PGBackend) RefreshMirrorRules(ctx context.Context, appID string) error {
	if b.mirrorStore == nil {
		// No store wired — nothing to refresh. The cache
		// stays empty (all lookups return cache-miss). This
		// is the test seam: tests that don't care about the
		// refresh path leave WithMirrorStore unwired.
		return nil
	}
	rows, err := b.mirrorStore.ListMirrorRules(ctx, appID)
	if err != nil {
		return fmt.Errorf("gatewayd-internal: refresh mirror rules app=%s: %w", appID, err)
	}
	enabled := make([]MirrorRuleRow, 0, len(rows))
	for _, r := range rows {
		if r.Enabled {
			enabled = append(enabled, r)
		}
	}
	b.mirrorMu.Lock()
	if b.mirrorRules == nil {
		b.mirrorRules = make(map[string][]MirrorRuleRow)
	}
	b.mirrorRules[appID] = enabled
	b.mirrorMu.Unlock()
	return nil
}

// LookupMirrorRules (issue #72 / ADR-125 PR-A3) is the cache
// reader the handler calls post-Pick to decide whether to fan out
// to a mirror VM. Returns (rules, true) on cache hit — including
// the empty-slice case (a rule-less app still returns true so the
// handler skips the dispatch loop without a second check).
//
// Cache miss returns (nil, false); the handler treats this as
// "no mirror" (mirror never blocks the customer response — the
// next pg_notify for kind="mirror" will populate the cache).
//
// Hot-path discipline: NO store call. RefreshMirrorRules is the
// only path that reads the store, and it runs from the notify
// subscriber on a separate goroutine. A customer who POSTs a
// mirror rule sees the first fan-out fire ~50ms after the apid
// kind="mirror" notify propagates.
func (b *PGBackend) LookupMirrorRules(ctx context.Context, appID string) ([]MirrorRuleRow, bool) {
	b.mirrorMu.RLock()
	rules, ok := b.mirrorRules[appID]
	b.mirrorMu.RUnlock()
	if ok {
		return rules, true
	}
	return nil, false
}

// ScheduleMirror (issue #72 / ADR-124 / ADR-125 PR-A3) is the
// Backend-side implementation of the mirror goroutine's "wake up
// the mirror VM" primitive. Forwards to the per-app schedd client
// (resolved via resolveSched, same path as Admit) so multi-box
// deployments route the mirror wake to the owning node.
//
// On cap-at-max the underlying Scheduler returns an error wrapping
// sched.ErrMirrorSlotAtCapacity; the dispatch goroutine detects
// that and writes a ledger entry with status_diff=true +
// gateway_mirror_dispatched_total{result="cap_at_max"}. We do NOT
// unwrap/re-wrap here — the goroutine inspects errors.Is directly.
func (b *PGBackend) ScheduleMirror(ctx context.Context, appID, mirrorDeploymentID, mirrorRuleID string) (instanceID, wakeID string, err error) {
	sched, err := b.resolveSched(ctx, appID)
	if err != nil {
		return "", "", err
	}
	return sched.AdmitMirrorInstance(ctx, appID, mirrorDeploymentID, mirrorRuleID)
}

// MirrorTargetBackend is the optional richer mirror-admission seam used by
// debugger replays. The legacy ScheduleMirror method remains unchanged for
// the fire-and-forget customer mirror path; this variant also returns the
// node/port needed to forward a replay to the admitted shadow instance.
type MirrorTargetBackend interface {
	ScheduleMirrorTarget(ctx context.Context, appID, mirrorDeploymentID, mirrorRuleID string) (Target, error)
}

// MirrorReplayRuleBackend is the optional authoritative rule lookup used by
// debugger replays. Unlike the customer hot path, replay always consults the
// store when one is wired so a stale cache cannot resurrect a disabled rule.
type MirrorReplayRuleBackend interface {
	LookupMirrorRuleForReplay(ctx context.Context, appID, ruleID string) (MirrorRuleRow, bool, error)
}

// LookupMirrorRuleForReplay reads the current enabled rule set for a replay.
// The store-backed path refreshes the cache as a side effect; cache-only
// adapters are retained for tests and single-process development.
func (b *PGBackend) LookupMirrorRuleForReplay(ctx context.Context, appID, ruleID string) (MirrorRuleRow, bool, error) {
	if b == nil || appID == "" || ruleID == "" {
		return MirrorRuleRow{}, false, nil
	}
	// Replay is a control-plane action, so prefer an authoritative store read
	// whenever one is wired. The hot-path cache can lag a disable/update notify;
	// trusting it here could replay against a rule the operator just removed.
	if b.mirrorStore != nil {
		rows, err := b.mirrorStore.ListMirrorRules(ctx, appID)
		if err != nil {
			return MirrorRuleRow{}, false, err
		}
		var selected MirrorRuleRow
		enabled := make([]MirrorRuleRow, 0, len(rows))
		for _, rule := range rows {
			if rule.Enabled {
				enabled = append(enabled, rule)
			}
			if rule.Enabled && rule.ID == ruleID {
				selected = rule
			}
		}
		b.mirrorMu.Lock()
		if b.mirrorRules == nil {
			b.mirrorRules = make(map[string][]MirrorRuleRow)
		}
		b.mirrorRules[appID] = enabled
		b.mirrorMu.Unlock()
		if selected.ID == "" {
			return MirrorRuleRow{}, false, nil
		}
		return selected, true, nil
	}

	// Test/dev adapters may not have a store; retain the cache-only fallback
	// used by the existing mirror dispatch seam in that case.
	b.mirrorMu.RLock()
	defer b.mirrorMu.RUnlock()
	for _, rule := range b.mirrorRules[appID] {
		if rule.ID == ruleID && rule.Enabled {
			return rule, true, nil
		}
	}
	return MirrorRuleRow{}, false, nil
}

// ScheduleMirrorTarget admits a mirror VM and returns a forwarding target
// without publishing it to the public request picker. Production schedd
// clients provide the node directly. Older scheduler implementations fall
// back to the source target's node, which is safe for the single-box mirror
// topology and preserves compatibility with existing test doubles.
func (b *PGBackend) ScheduleMirrorTarget(ctx context.Context, appID, mirrorDeploymentID, mirrorRuleID string) (Target, error) {
	sched, err := b.resolveSched(ctx, appID)
	if err != nil {
		return Target{}, err
	}
	if sched == nil {
		return Target{}, errors.New("gateway: mirror admission scheduler is not configured")
	}
	if rich, ok := sched.(interface {
		AdmitMirrorInstanceTarget(context.Context, string, string, string) (string, string, string, string, int, error)
	}); ok {
		instanceID, nodeID, deploymentID, wakeID, port, err := rich.AdmitMirrorInstanceTarget(ctx, appID, mirrorDeploymentID, mirrorRuleID)
		if err != nil {
			return Target{}, err
		}
		if instanceID == "" || nodeID == "" {
			return Target{}, errors.New("gateway: mirror admission returned incomplete target")
		}
		if deploymentID == "" {
			deploymentID = mirrorDeploymentID
		}
		return Target{AppID: appID, InstanceID: instanceID, NodeID: nodeID, DeploymentID: deploymentID, WakeID: wakeID, Port: port}, nil
	}
	instanceID, wakeID, err := sched.AdmitMirrorInstance(ctx, appID, mirrorDeploymentID, mirrorRuleID)
	if err != nil {
		return Target{}, err
	}
	pick := b.Pick(appID)
	if !pick.OK || pick.Target.NodeID == "" {
		return Target{}, errors.New("gateway: mirror admission has no forwarding node")
	}
	target := pick.Target
	target.InstanceID = instanceID
	target.WakeID = wakeID
	target.DeploymentID = mirrorDeploymentID
	return target, nil
}

// ParkMirrorInstance releases the shadow VM after its comparison. Mirror
// instances are deliberately absent from the normal request picker and idle
// reaper calculation, so the gateway addresses the owning schedd directly.
func (b *PGBackend) ParkMirrorInstance(ctx context.Context, appID, instanceID, traceID string) error {
	sched, err := b.resolveSched(ctx, appID)
	if err != nil {
		return err
	}
	parker, ok := sched.(interface {
		ParkInstance(context.Context, string, string, string) error
	})
	if !ok {
		return errors.New("gateway: mirror scheduler does not support ParkInstance")
	}
	return parker.ParkInstance(ctx, instanceID, "mirror_dispatch_complete", traceID)
}

// buildDeploymentWeights filters rows to Percent > 0 and sorts
// (Percent DESC, DeploymentID ASC) for stable tie-break on the
// cumulative-weight binary search (PR-B / issue #556). A
// deployment with Percent == 0 is filtered out: the picker must
// never route to it (caller treats that as "no live deployment,
// 503" rather than a cold fallback).
//
// The slice is small (Pro+ canary is bounded by a handful of
// deployments per app), so an O(N log N) sort is fine. Test seam.
func buildDeploymentWeights(rows []DeploymentWeightsRow) []deploymentWeight {
	out := make([]deploymentWeight, 0, len(rows))
	for _, r := range rows {
		if r.TrafficPercent <= 0 {
			continue
		}
		out = append(out, deploymentWeight{
			DeploymentID: r.ID,
			Percent:      r.TrafficPercent,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Percent != out[j].Percent {
			return out[i].Percent > out[j].Percent
		}
		return out[i].DeploymentID < out[j].DeploymentID
	})
	return out
}

// buildCumulativeWeights builds the cumulative-weight array the
// picker binary-searches. cum[i] = Σ_{j≤i} weights[j].Percent.
// Σ within an app is 100 by construction (PR-A's
// UpdateDeploymentTraffic enforces it under FOR UPDATE); a
// production row set whose Σ is something else (test data,
// migration in flight) still works — the search returns the
// last index when slot ≥ cum[len-1].
func buildCumulativeWeights(weights []deploymentWeight) []int {
	cum := make([]int, len(weights))
	var sum int
	for i, w := range weights {
		sum += w.Percent
		cum[i] = sum
	}
	return cum
}

// pickerHasDeploymentByID is the slice-level predicate (PR-C
// stale-set prune). Walks the supplied weight table — caller
// passes either p.weights or a freshly-rebuilt next slice.
func pickerHasDeploymentByID(weights []deploymentWeight, id string) bool {
	for _, w := range weights {
		if w.DeploymentID == id {
			return true
		}
	}
	return false
}

// WithStore (PR-B / issue #556) arms the deployment-weights store
// for RefreshDeploymentWeights. nil = no store wired; the picker
// retains its initial weights until the daemon restarts (test
// seam). Production wires this from cmd/gatewayd-internal so a
// db.NotifyDeploymentChanged event triggers the refresh.
//
// The setter returns *PGBackend for fluent chaining (same shape
// as every other PGBackend.With*).
func (b *PGBackend) WithStore(s deploymentWeightsStore) *PGBackend {
	b.store = s
	return b
}

// WithMirrorStore (issue #72 / ADR-125 PR-A3) arms the
// mirror-rule store for RefreshMirrorRules. nil = no store
// wired; RefreshMirrorRules no-ops so the cache stays empty
// (every LookupMirrorRules returns cache-miss until the daemon
// restarts — the test seam). Production wires this from
// cmd/gatewayd-internal so a db.NotifyDeploymentChanged event
// with payload.kind == "mirror" triggers the refresh.
//
// Returns *PGBackend for fluent chaining (same shape as
// every other PGBackend.With*).
func (b *PGBackend) WithMirrorStore(s mirrorRulesStore) *PGBackend {
	b.mirrorStore = s
	return b
}

// FlushRoutes clears the host→app and app→plan caches. gatewayd-internal calls this on
// an app_changed / domain_changed notification so a renamed slug, plan change,
// or deleted app is re-resolved (or 404'd) on the next request.
func (b *PGBackend) FlushRoutes() {
	b.routeInvalidations.invalidate("")
	b.misses.forgetMisses()
	b.workloadAdmissions.reset()
	b.routes.Reset()
	b.rechecks.reset()
	b.appsMu.Lock()
	b.apps = map[string]App{}
	b.appsMu.Unlock()
}

// InvalidateRoutesForApp drops every host route and stale fallback for appID.
// Deployment changes can close an immutable preview URL without changing the
// app row, so the next request must re-resolve that hostname against storage.
func (b *PGBackend) InvalidateRoutesForApp(appID string) {
	if b == nil || appID == "" {
		return
	}
	b.routeInvalidations.invalidate(appID)
	// The app may be new, so any remembered miss may be its host.
	b.misses.forgetMisses()
	b.InvalidateWorkloadAdmission(appID)
	if b.routes != nil {
		b.routes.InvalidateApp(appID)
	}
	b.rechecks.reset()
	if b.stale != nil {
		b.stale.DeleteApp(appID)
	}
}

// InvalidatePublicAuth (issue #477 / ADR-079) drops every
// entry in the per-app basic-auth unsealed-credential cache.
// gatewayd-internal calls this on a db.NotifyKeyChanged notification
// (cmd/gatewayd-internal/backend.go) so a key rotation
// re-unseals on the next request. nil-safe: an unwired
// cache is a no-op.
func (b *PGBackend) InvalidatePublicAuth() {
	if b.publicAuthCache == nil {
		return
	}
	b.publicAuthCache.InvalidateAll()
}

// WithPublicAuthCache (issue #477 / ADR-079) arms the
// unsealed basic-auth credential cache. nil = no caching
// (the basic-auth path unseals per-request — slower but
// correct; tests prefer this). Production wires the
// gateway.NewPublicAuthCache() constructed in
// cmd/gatewayd-internal/main.go so the 60s TTL applies.
// The setter returns *PGBackend for fluent chaining
// (same shape as every other PGBackend.With*).
func (b *PGBackend) WithPublicAuthCache(cache *PublicAuthCache) *PGBackend {
	b.publicAuthCache = cache
	return b
}

// WithResponseCache (ADR-122 §Decision) arms the in-process
// kind=cache response cache so the cmd-side invalidator can
// drop entries on db.NotifyAppChanged (deploy → drop that app's
// entries) and db.NotifyEdgeRuleChanged (cache rule change →
// drop everything; the cache is per-host keyed and per-rule
// invalidation would require the notification to carry the
// rule's match_host, which it doesn't).
//
// nil = no caching (the handler's applyEdgeRuleCache short-
// circuits on a nil cache, so a misconfigured wiring degrades
// to "no cache" rather than "all requests fail"). Production
// wires gateway.NewResponseCache() in cmd/gatewayd-internal.
//
// Returns *PGBackend for fluent chaining (same shape as
// every other PGBackend.With*).
func (b *PGBackend) WithResponseCache(cache *ResponseCache) *PGBackend {
	b.responseCache = cache
	b.refreshResponseCacheMetrics()
	return b
}

// refreshResponseCacheMetrics keeps the occupancy gauges aligned with the
// cache after a control-plane invalidation. Request-side writes already
// refresh these gauges in Handler; invalidations bypass that path, so the
// backend must publish the post-purge snapshot itself.
func (b *PGBackend) refreshResponseCacheMetrics() {
	if b == nil || b.metrics == nil || b.responseCache == nil {
		return
	}
	b.metrics.responseCacheBytes.Set(float64(b.responseCache.Bytes()))
	b.metrics.responseCacheEntries.Set(float64(b.responseCache.Len()))
}

// WithEdgeRules (ADR-089 / issue #561 PR 3) arms the
// per-host edge-rule matcher the invalidator resets on
// db.NotifyEdgeRuleChanged. matcher may be nil (matcher
// disabled; pre-PR-3 behaviour preserved). The setter
// returns *PGBackend for fluent chaining (same shape as
// every other PGBackend.With*).
func (b *PGBackend) WithEdgeRules(matcher EdgeRuleMatcher) *PGBackend {
	b.edgeRules = matcher
	return b
}

// WithCertIssuer (ADR-100 / issue #879) arms the cert-remint
// seam. nil = feature dark; the notify subscriber no-ops so a
// misconfigured rollout can't crash the edge. Production wires
// this from cmd/gatewayd-internal so a tenant_surface_changed
// notification triggers a fresh SAN mint; tests inject a fake
// that records the call. The setter returns *PGBackend for
// fluent chaining (same shape as every other PGBackend.With*).
func (b *PGBackend) WithCertIssuer(issuer CertIssuer) *PGBackend {
	b.certIssuer = issuer
	return b
}

// ResetEdgeRules (ADR-089 / issue #561 PR 3) drops the
// edge-rule matcher's per-host LRU. cmd/gatewayd-internal
// calls this on db.NotifyEdgeRuleChanged (cmd/gatewayd-internal/backend.go
// handleInvalidation switch arm). nil-safe: an unwired
// matcher is a no-op so the notify subscriber never has
// to branch on a wiring check.
func (b *PGBackend) ResetEdgeRules() {
	if b.edgeRules == nil {
		return
	}
	b.edgeRules.Reset()
}

// InvalidateEdgeRuleHosts drops only the cached rule sets a mutation's
// match_host patterns can reach. Matchers without host-scoped invalidation
// fall back to the wholesale Reset.
func (b *PGBackend) InvalidateEdgeRuleHosts(patterns []string) {
	if b.edgeRules == nil {
		return
	}
	if matcher, ok := b.edgeRules.(interface{ InvalidateHosts([]string) }); ok {
		matcher.InvalidateHosts(patterns)
		return
	}
	b.edgeRules.Reset()
}

// InvalidateEdgeRuleAccountHosts is InvalidateEdgeRuleHosts for a mutation
// whose account is known (ADR-091 amendment 2026-10-26): sets that hold only
// another account's rules are kept. Matchers without it fall back to
// InvalidateEdgeRuleHosts.
func (b *PGBackend) InvalidateEdgeRuleAccountHosts(accountID, appID string, patterns []string) {
	if b.edgeRules == nil {
		return
	}
	if matcher, ok := b.edgeRules.(interface {
		InvalidateAccountHosts(string, string, []string)
	}); ok {
		matcher.InvalidateAccountHosts(accountID, appID, patterns)
		return
	}
	b.InvalidateEdgeRuleHosts(patterns)
}

// InvalidateEdgeRulesOfDeletedApp drops the compiled rule sets that can hold
// a just-deleted app's rules: every set of its account, since a rule on "*",
// a wildcard or another app's host applies to the account's other apps. The
// gateway's rule reads skip a deleted app's rules (ADR-091 amendment
// 2026-10-28), so the reload leaves them out. The account comes from the app
// cache; an app this gateway has not cached leaves its account's sets to
// expire with their 30 s TTL. Call it before ResetApp drops the cached app.
func (b *PGBackend) InvalidateEdgeRulesOfDeletedApp(appID string) {
	if b == nil {
		return
	}
	app, ok := b.getApp(appID)
	if !ok || app.AccountID == "" {
		return
	}
	b.InvalidateEdgeRuleAccountHosts(app.AccountID, appID, []string{"*"})
}

// BeginEdgeRuleConvergence forwards the prepare phase to matchers that support
// the distributed policy barrier. Legacy matchers retain reset-only behavior.
func (b *PGBackend) BeginEdgeRuleConvergence(accountID, appID string, hosts []string, generation int64) {
	if matcher, ok := b.edgeRules.(interface {
		BeginConvergence(string, string, []string, int64)
	}); ok {
		matcher.BeginConvergence(accountID, appID, hosts, generation)
	}
}

func (b *PGBackend) EndEdgeRuleConvergence(accountID, appID string, hosts []string, generation int64) {
	if matcher, ok := b.edgeRules.(interface {
		EndConvergence(string, string, []string, int64)
	}); ok {
		matcher.EndConvergence(accountID, appID, hosts, generation)
	}
}

func (b *PGBackend) SetEdgeRuleLoadedGeneration(generation int64) {
	if matcher, ok := b.edgeRules.(interface{ SetLoadedGeneration(int64) }); ok {
		matcher.SetLoadedGeneration(generation)
	}
}

// ResetCorsPresets (issue #975 #4 PR-B / ADR-129 D4) drops
// the edge-rule matcher's per-host LRU so the next request
// recompiles and re-fetches the up-to-date preset via
// state.GetCorsPresetByID. The compile path bakes the
// preset's allow_origins / allow_methods / etc. into the
// resolved EdgeRuleCORSResolved slice, so a preset edit
// leaves stale resolved shapes in the LRU. Also purge the
// response cache: a cached response may carry CORS headers
// produced by the prior policy. This is the wholesale fallback;
// gatewayd-internal drops only the changed account's sets and
// responses through the scoped edge-rule surface (ADR-091
// amendment 2026-10-28). nil-safe.
func (b *PGBackend) ResetCorsPresets(accountID string) {
	if b == nil {
		return
	}
	b.ResetEdgeRules()
	b.InvalidateResponseCacheAll()
}

func (b *PGBackend) getApp(appID string) (App, bool) {
	b.appsMu.RLock()
	app, ok := b.apps[appID]
	b.appsMu.RUnlock()
	return app, ok
}

func (b *PGBackend) putApp(app App) {
	b.appsMu.Lock()
	b.apps[app.ID] = app
	b.appsMu.Unlock()
}

// ResetApp (ADR-091 amendment / §4.1.2.0) drops a single app from
// the apps LRU so the next Backend.Lookup repopulates from PG with
// the up-to-date column values (most importantly
// apps.maintenance_mode). Called from the cmd-side pg_notify
// listener on db.NotifyAppChanged when the trigger fires only when
// maintenance_mode IS DISTINCT FROM old — see
// migrations/00221_apps_maintenance_mode.sql. The apps LRU has no
// TTL — without this listener the gateway keeps stale
// MaintenanceMode for the lifetime of the cache entry, and the
// first node to see the flip returns 503 forever.
//
// nil-safe: an unwired backend (no apps map) short-circuits so
// the notify subscriber doesn't need a wiring branch. Lock
// discipline mirrors ResetEdgeRules at line 1024: write-lock for
// the delete, RLock for reads elsewhere.
func (b *PGBackend) ResetApp(appID string) {
	if b == nil {
		return
	}
	b.routeInvalidations.invalidate(appID)
	b.appsMu.Lock()
	delete(b.apps, appID)
	b.appsMu.Unlock()
}

// InvalidateResponseCacheByApp (ADR-122 §Decision) drops every
// cached entry whose key has the given appID. Called from
// cmd/gatewayd-internal on db.NotifyAppChanged when the trigger
// fires on a per-app column flip — most importantly a deploy
// (cmd/apid fires NotifyAppChanged post-deploy at
// cmd/apid/handlers_deployments.go:248; the response cache
// must NOT serve the previous release's body under the new
// release's URL, even though the cache key's DeploymentID
// field is empty in v1).
//
// nil-safe: an unwired cache short-circuits so the notify
// subscriber doesn't need a wiring branch.
func (b *PGBackend) InvalidateResponseCacheByApp(appID string) {
	if b == nil || b.responseCache == nil {
		return
	}
	b.responseCache.InvalidateByApp(appID)
	b.refreshResponseCacheMetrics()
}

// InvalidateResponseCacheForDeploymentChange keeps staged groups private
// until the newly committed routing view proves which one can serve.
func (b *PGBackend) InvalidateResponseCacheForDeploymentChange(appID string) {
	if b == nil || b.responseCache == nil {
		return
	}
	_ = b.responseCache.invalidateByApp(appID, true)
	b.refreshResponseCacheMetrics()
}

// PurgeResponseCacheByApp is the error-reporting variant used by the durable
// explicit-purge path. Other invalidation callers retain their best-effort
// contract, while a purge watermark advances only after both tiers succeed.
func (b *PGBackend) PurgeResponseCacheByApp(appID string) error {
	if b == nil || b.responseCache == nil {
		return nil
	}
	err := b.responseCache.InvalidateByAppStrict(appID)
	b.refreshResponseCacheMetrics()
	return err
}

// PurgeResponseCacheAll performs a strict startup purge for unnamed single-box
// gateways, which have no stable per-node cursor to resume after restart.
func (b *PGBackend) PurgeResponseCacheAll() error {
	if b == nil || b.responseCache == nil {
		return nil
	}
	err := b.responseCache.InvalidateAllStrict()
	b.refreshResponseCacheMetrics()
	return err
}

// InvalidateResponseCacheByPath drops the matching cached paths for one app.
// A nil cache is treated as an already-completed purge.
func (b *PGBackend) InvalidateResponseCacheByPath(appID, pathGlob string) error {
	if b == nil || b.responseCache == nil {
		return nil
	}
	err := b.responseCache.InvalidateByAppPath(appID, pathGlob)
	b.refreshResponseCacheMetrics()
	return err
}

// InvalidateResponseCacheByTag drops the matching tagged entries for one app.
func (b *PGBackend) InvalidateResponseCacheByTag(appID, tag string) error {
	if b == nil || b.responseCache == nil {
		return nil
	}
	err := b.responseCache.InvalidateByAppTag(appID, tag)
	b.refreshResponseCacheMetrics()
	return err
}

// InvalidateResponseCacheAll (ADR-122 §Decision) drops every
// cached entry. Called from cmd/gatewayd-internal on
// db.NotifyEdgeRuleChanged when a kind=cache rule is created /
// updated / deleted (cmd/apid/handlers_edge_rules.go:256/455/511).
// Wholesale — per-rule invalidation would require the
// notification payload to carry the rule's match_host (it
// doesn't), and the cache is advisory so a brief miss-bump is
// strictly preferable to a stale serve against a deleted rule.
//
// nil-safe: same posture as InvalidateResponseCacheByApp.
// WithAccountAppLister installs the lookup InvalidateResponseCacheByAccount
// uses to find an account's apps.
func (b *PGBackend) WithAccountAppLister(list func(ctx context.Context, accountID string) ([]string, error)) *PGBackend {
	if b != nil {
		b.accountAppIDs = list
	}
	return b
}

// InvalidateResponseCacheByAccount drops the cached responses of accountID's
// apps, local and shared. It reports false when the apps cannot be listed
// (no lister, no account, or the lookup failed); the caller then flushes the
// whole cache, which is always safe.
func (b *PGBackend) InvalidateResponseCacheByAccount(ctx context.Context, accountID string) bool {
	if b == nil || b.responseCache == nil {
		return true
	}
	if b.accountAppIDs == nil || accountID == "" {
		return false
	}
	ids, err := b.accountAppIDs(ctx, accountID)
	if err != nil {
		if b.log != nil {
			b.log.Warn("gatewayd: list account apps for response cache invalidation; flushing the whole cache",
				"account", accountID, "err", err)
		}
		return false
	}
	for _, id := range ids {
		b.responseCache.InvalidateByApp(id)
	}
	b.refreshResponseCacheMetrics()
	return true
}

func (b *PGBackend) InvalidateResponseCacheAll() {
	if b == nil || b.responseCache == nil {
		return
	}
	b.responseCache.InvalidateAll()
	b.refreshResponseCacheMetrics()
}

// RequestCertForSurface (ADR-100 / issue #879) delegates to the
// configured CertIssuer so a tenant_surface_changed pg_notify
// re-mints the SAN-aggregated cert for the affected surface. nil-
// safe: an unwired backend (PR-A's default until the issuer is
// set on the production wiring) no-ops so a notify burst before
// the cert engine lands doesn't crash the edge. Errors flow
// through unchanged; the caller (cmd/gatewayd-internal handleInvalidation)
// logs-and-swallows so a transient CA failure can't block the
// notify loop.
func (b *PGBackend) RequestCertForSurface(ctx context.Context, surfaceID string) error {
	if b == nil || b.certIssuer == nil {
		return nil
	}
	return b.certIssuer.RequestCertForSurface(ctx, surfaceID)
}

// RequestCertForWildcardDomain delegates the optional F4 DNS-01 mint path.
// Backends without a wildcard-capable issuer remain a safe no-op.
func (b *PGBackend) RequestCertForWildcardDomain(ctx context.Context, domain string) error {
	if b == nil || b.certIssuer == nil {
		return nil
	}
	issuer, ok := b.certIssuer.(WildcardCertIssuer)
	if !ok {
		return nil
	}
	return issuer.RequestCertForWildcardDomain(ctx, domain)
}

// resolveSched picks the schedd client that should service appID
// (Phase 2 / Gate A). Returns the per-node client when both hooks
// are configured AND the app has a non-empty NodeID; otherwise
// returns a definitive error.
//
// Multi-host safety cluster PR-7 (audit F5): the legacy single-
// box fallback path is REMOVED. The previous implementation
// returned b.sched (the single-box field) on three transient
// triggers — resolver miss, empty NodeID, clientForApp miss.
// In a multi-box fleet that fallback would route a foreign-owned
// app through the wrong schedd and surface a FailedPrecondition
// storm. The current implementation always returns an error so
// the gateway surfaces a 503 with a useful message rather than a
// silent FailedPrecondition. The legacySingleBox gate that
// previously toggled the fallback was removed alongside the
// fallback itself (no callers remain after PR-7).
func (b *PGBackend) resolveSched(ctx context.Context, appID string) (Scheduler, error) {
	if b.appResolver != nil && b.clientForApp != nil {
		app, ok := b.getApp(appID)
		if !ok || app.NodeID == "" {
			var err error
			app, ok, err = b.appResolver(ctx, appID)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("gatewayd-internal: app %s: not found (transient resolver miss; legacy single-box fallback removed in PR-7)", appID)
			}
			b.putApp(app)
		}
		if app.NodeID == "" {
			if !app.HasLiveDeployment {
				return nil, fmt.Errorf("gatewayd-internal: app %s: %w", appID, ErrAppNotPlaced)
			}
			// Deployed but unplaced: the claim failed (capacity, no schedd
			// claiming). A platform fault; the SLO counts its 503.
			return nil, fmt.Errorf("gatewayd-internal: app %s has a live deployment but no compute node (placement claim pending or failing)", appID)
		}
		cli, ok, err := b.clientForApp(ctx, app)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("gatewayd-internal: app %s (node %s): client resolver declined (transient miss; legacy single-box fallback removed in PR-7)", appID, app.NodeID)
		}
		return cli, nil
	}
	return b.sched, nil
}
