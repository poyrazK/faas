// Prometheus instrumentation for gatewayd-internal (spec §4.1, §12). The metric names
// here are dashboard dependencies — DO NOT rename without coordinating with
// the dashboards in deploy/grafana/. We register on a per-Handler registry
// (not the global default) so concurrent tests don't collide.
//
// Emitted series:
//   - gateway_requests_total{app, plan, code}        counter
//   - gateway_request_duration_seconds{app, class}   histogram (issue #273 /
//     ADR-042; full request-received → handler-return duration, not TTFB;
//     class ∈ {2xx,3xx,4xx,5xx}; per-app series pre-instantiated by
//     PreInstantiateApp so the §12 panel surfaces from first request)
//     Observations made inside a sampled request also carry a trace_id
//     Prometheus exemplar; the trace_id is metadata on a sample, not a
//     time-series label, so it does not expand cardinality.
//   - gateway_guest_dns_duration_seconds{qtype, phase, outcome} histogram
//   - gateway_wake_latency_seconds                    histogram
//   - gateway_platform_wake_latency_seconds           histogram (public-beta
//     platform-only admission-to-first-byte release gate)
//   - gateway_wake_queue_wait_seconds                 histogram (M8 §12 dashboard)
//   - gateway_queue_depth{app, account_id}           gauge (set/cleared by
//     WakeGate.SetGaugeSink). The account_id label is admitted
//     through the bounded accountLabelSet primitive (cap=10k,
//     overflow="__other__") — see SetQueueDepth below.
//   - gateway_rate_limited_total{app, plan}          counter
//   - gateway_pre_auth_rate_limit_total{app, outcome} counter
//   - gateway_pre_auth_policy_shadow_total{app, policy, outcome} counter
//   - gateway_ratelimit_degraded_total{scope}        counter (central-store
//     admission refusals after a central consume failed or while the consult
//     breaker is open; scope is a closed app|account|rule|preauth|other set)
//   - gateway_ratelimit_lease_requests_total{scope, result}  counter
//     (ADR-1520 lease statements: granted|partial|empty|failed)
//   - gateway_ratelimit_lease_tokens_total{scope, outcome}   counter
//     (granted|spent|allowance|over_admitted|expired|returned)
//   - gateway_ratelimit_sync_consults_total{scope}           counter
//     (requests that waited for Postgres; only traffic at its limit should)
//   - gateway_cold_boot_total{app}                   counter (renamed from
//     gateway_cold_wake_total in #273 / ADR-042; zero external consumers so
//     it is a straight rename, not a dual-emit migration)
//   - gateway_top_tenant_rps{account_id}             gauge (issue #300;
//     label value is the resolved app_id — gatewayd-internal's only
//     tenant-attributable key — see ObserveTopTenantRPS)
//   - gateway_tls_cert_expiry_seconds                gauge (ADR-024 H3, closed
//     in PR #345; refreshed every 5 min by StartCertExpiryRefresher; smallest
//     remaining lifetime across cached certs on disk; negative when a cert
//     is already expired — the page rule fires regardless)
//   - gateway_tls_on_demand_denied_total{reason}     counter (ADR-024 H3, closed
//     in PR #345; reason ∈ {allowlist, dns01, token} — only allowlist is wired
//     today; dns01 + token pre-instantiate at 0 so the panel surfaces from
//     boot and a missing wire-incrementation is visible as a frozen zero.
//     ADR-024 H3.b is the still-open follow-up to bridge the certmagic zap
//     logger into this counter)
//   - gateway_response_bytes_total{app, plan}      counter (ADR-046 PR-2;
//     per-(app, plan) HTTP response body bytes the gateway observed
//     from the ReverseProxy. Canonical persisted metric is
//     usage_minutes.tx_bytes; this counter is the §12
//     FaasTenantEgressSpike real-time operator view — "rate > 1GiB/min
//     sustained 5m on a single (app, plan) pair". Lives on the
//     gatewayd-internal-local registry (the daemon's /metrics scrape); the
//     cross-daemon contract is not duplicated here becausegatewayd-internal
//     does not construct pkg/wire.OpsMetrics today. If a future
//     daemon ever needs to surface this counter alongside its
//     own, instantiate it via a fresh CounterVec — do NOT bring
//     back a wire-side mirror without a real consumer.)
//   - gateway_wake_locality_total{outcome}          counter (PR scale-out
//     readiness; outcome ∈ {local_snapshot, local_coldboot} today;
//     remote_* outcomes slot in transparently when the second compute
//     node joins — pins the wake-locality ratio so the sticky-vs-shared
//     snapshot-store decision is a measurement, not a guess)
//   - gateway_compute_node_changed_subscriber_alive  unlabelled gauge (PR
//     scale-out readiness; bumped every 30s by the LISTEN
//     compute_node_changed subscriber loop in cmd/gatewayd-internal/nodecache.go.
//     Stale gauge means the NodeClientCache is silently out of date and
//     the next compute_nodes UPSERT is invisible to placement — page
//     rule fires when the gauge freezes or drops to 0. The hook is the
//     OBSERVABILITY point; the alert rule + dashboard panel + window
//     choice live in ops wiring, out of scope for this PR.)
//   - gateway_stream_flushes_total{app, plan}    counter (ADR-047 PR-B;
//     one inc per statusRecorder.doFlush on the streaming path — periodic
//     256 KiB / 200 ms triggers plus the residual capture. Ratio of
//     stream_flushes_total to requests_total for streaming apps
//     approximates avg flush count per response. Bounded to (app, plan)
//     per the responseBytes counter; the streaming app set is
//     plan-bounded via pgRouter.)
//   - gateway_stream_active{app, plan}          gauge (ADR-047 PR-D;
//     concurrent in-flight streaming requests. Inc'd in
//     setupStreamingWriter when the streaming path is chosen; Dec'd
//     in the handler's defer after the final flush. Pre-instantiated
//     under the `__other__` placeholder for every closed plan so the
//     §12 panel surfaces from boot — a quiet daemon reads "0 active
//     streams" rather than "no data". Nil-safe via the ObserveStreamStart
//     / ObserveStreamEnd wrappers so the handler hot path doesn't need
//     to gate on every call.)
//   - gateway_vm_inflight_requests{plan}         gauge (issue #1052;
//     requests occupying per-instance concurrency slots. The plan label is
//     closed; instance identity remains in vmmd's bounded stats stream.)
//   - gateway_route_lookup_stale_served_total    counter (ADR-190; requests
//     routed from the last-known-good tier because the Postgres route
//     lookup errored. Unlabelled — the signal is "Postgres unreachable
//     from this gateway", not per-app.)
package gateway

import (
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/chaos"
	"github.com/onebox-faas/faas/pkg/logsanitize"
)

// Metrics is the gatewayd-internal Prometheus bundle. Construct once per Handler via
// NewMetrics and pass into NewHandlerWith.
type Metrics struct {
	mcpRequests *prometheus.CounterVec
	mcpDuration *prometheus.HistogramVec
	mcpActive   *prometheus.GaugeVec
	registry    *prometheus.Registry

	requests *prometheus.CounterVec
	// serviceRequests is the service-to-service part of requests, which
	// the platform availability figure leaves out of its denominator.
	serviceRequests *prometheus.CounterVec
	platformErrors  *prometheus.CounterVec
	// capacityRefusals counts 429s the gateway answered because the app had
	// no capacity (capacityRefusalForSLO).
	capacityRefusals            *prometheus.CounterVec
	appInflight                 *prometheus.GaugeVec
	notificationPayloadRejected *prometheus.CounterVec
	// requestTelemetry* are gateway-side data-plane health counters. They
	// deliberately have no app/route labels: per-tenant detail belongs to
	// apid's ingest outcome metric.
	requestTelemetryDropped         prometheus.Counter
	requestTelemetryPlatformDropped prometheus.Counter
	// requestIDJournalEvicted counts node-local journal records removed to fit
	// the disk budget before they expired (ADR-20261101085552).
	requestIDJournalEvicted     prometheus.Counter
	requestTelemetryShipped     prometheus.Counter
	requestTelemetryRecorded    prometheus.Counter
	requestTelemetryUnrecorded  prometheus.Counter
	requestAnalyticsRollups     *prometheus.CounterVec
	instanceRouteMinutesDropped prometheus.Counter
	requestTelemetryOverwritten prometheus.Counter
	requestIDJournalWrites      *prometheus.CounterVec
	requestIDJournalWriteTime   prometheus.Histogram
	usageOutboxPending          prometheus.Gauge
	usageOutboxBytes            prometheus.Gauge
	usageOutboxFailures         prometheus.Counter
	usageCommitAborts           prometheus.Counter
	usageDelivered              prometheus.Counter
	usageDeliveryFailures       prometheus.Counter
	usageQuarantined            prometheus.Counter
	guestDNSDuration            *prometheus.HistogramVec
	wakeLatency                 prometheus.Histogram
	// wakeRequestLatency is wakeLatency's per-request sibling: every request
	// that waited on a wake, including those that joined another request's
	// wake. wakeLatency keeps one sample per admitted wake.
	wakeRequestLatency prometheus.Histogram
	// platformWakeLatency is the public-beta restore gate: gateway
	// capacity-admission start through the first upstream byte. It excludes
	// request routing/auth work before admission and every public edge/client
	// hop, while retaining scheduler, VM restore, and internal proxy overhead.
	platformWakeLatency prometheus.Histogram
	// platformWakeExcluded counts admitted wakes kept out of
	// platformWakeLatency because the app or the deploy pipeline, not the
	// platform's wake path, set their latency, or because the wake has no
	// first upstream byte to end its interval.
	// reason ∈ {startup_oom, deployment_smoke, snapshot_grace,
	// first_byte_unstamped}.
	platformWakeExcluded *prometheus.CounterVec
	// platformWakeOverTarget counts, per app, the wakes platformWakeLatency
	// recorded above the status page's wake p95 target
	// (api.StatusTargetWakeP95MS). apid degrades App execution on a wake p95
	// breach only when these came from two or more accounts
	// (ADR-20261219122834). Series exist only for apps that had such a wake.
	platformWakeOverTarget *prometheus.CounterVec
	// drainWaitSeconds (issue #587 / PR-A) is the per-daemon
	// graceful-shutdown drain histogram (see ObserveDrainWait).
	drainWaitSeconds *prometheus.HistogramVec
	// smokeChallenge and smokeValidation make the deployment-smoke bypass
	// diagnosable. Before these, the receive path logged only on a parse
	// failure and the validate path logged nothing at all, so a failing
	// post-readiness smoke could not be told apart from a challenge that
	// never arrived — which is exactly the state cd-platform sat in.
	smokeChallenge  *prometheus.CounterVec
	smokeValidation *prometheus.CounterVec
	// versionAffinityKeys counts bounded parsing outcomes for the public
	// rollout-cohort header without recording the customer-controlled value.
	versionAffinityKeys *prometheus.CounterVec
	// routeLookupStaleServed (ADR-190) counts requests answered from
	// the last-known-good route tier because the Router errored. A
	// non-zero rate means Postgres is unreachable from this gateway
	// and the data plane is coasting on cached routes.
	routeLookupStaleServed prometheus.Counter
	// routeLookupUnknownHost (ADR-20261103163954 §4) counts host lookups
	// answered without a store read by the route miss guard, by outcome:
	// remembered_miss (404 from a remembered miss) or shed (503, the
	// new-host budget was spent). A sustained shed rate is a flood of names
	// that route nowhere.
	routeLookupUnknownHost *prometheus.CounterVec
	// requestLogSuppressed counts gateway_request lines not written
	// because the request-log budget (api.GatewayRequestLogLinesPerSecond)
	// was spent.
	requestLogSuppressed prometheus.Counter
	// inflightRequests (issue #587 / PR-A) is the per-daemon
	// drain.Tracker in-flight gauge (see SetInflightRequests).
	inflightRequests *prometheus.GaugeVec
	// vmInflightRequests tracks the requests currently occupying a
	// per-instance concurrency slot, grouped by plan. Unlike the drain gauge
	// above, this is the capacity signal for the VM multiplexing gate.
	vmInflightRequests *prometheus.GaugeVec
	// Customer runtime log-drain delivery health. `kind` is the closed
	// {http_json, otlp} vocabulary and `app` is the existing app identity.
	logDrainDropped          *prometheus.CounterVec
	logDrainDelivered        *prometheus.CounterVec
	logDrainFailed           *prometheus.CounterVec
	logDrainActive           *prometheus.GaugeVec
	logDrainQueueDepth       *prometheus.GaugeVec
	logDrainQueueCapacity    *prometheus.GaugeVec
	logDrainPendingRecords   *prometheus.GaugeVec
	logDrainPendingBytes     *prometheus.GaugeVec
	logDrainPendingCapacity  *prometheus.GaugeVec
	logDrainDeadLetters      *prometheus.GaugeVec
	logDrainOldestPending    *prometheus.GaugeVec
	logDrainDeliveryLatency  *prometheus.HistogramVec
	logDrainRetries          *prometheus.CounterVec
	logDrainStreamReconnects *prometheus.CounterVec
	logDrainGaps             *prometheus.CounterVec
	logDrainLastSuccess      *prometheus.GaugeVec
	logDrainLastFailure      *prometheus.GaugeVec
	// wakeLatencyByNode (PR #4 / ADR-092 §3.5) is the per-node
	// labelled twin of wakeLatency. The unlabeled histogram stays
	// untouched — it's the §12 SLA contract and is consumed by
	// pkg/appmetrics/appmetrics.go:175 for the fleet p95. The new
	// histogram is operator-side only; the obsNodeWakeLatency
	// handler in cmd/apid PromQL-evals it for per-node quantiles.
	// The label is the compute_node.id (UUID) rather than the
	// human-readable name because gatewayd-internal has no
	// node-id → node-name cache on the wake path; the obs handler
	// resolves id → name via the existing ListComputeNodes call
	// before returning. Label cardinality is bounded by
	// compute_nodes count (today: 1, tomorrow: tens). ADR-091
	// §3.6 documents the label cardinality constraint.
	wakeLatencyByNode *prometheus.HistogramVec
	// appWakeLatency is wakeLatency per app, for the app's own wake p95 on
	// its metrics card (Observe audit 2026-11-21, finding 6).
	appWakeLatency *prometheus.HistogramVec
	wakeQueueWait  prometheus.Histogram
	// wakePhaseDuration (ADR-098 C11): phase-decomposed wake
	// latency vector. Closed phase set pre-instantiated below so
	// the §12 panel surfaces zero on an idle gateway.
	wakePhaseDuration *prometheus.HistogramVec
	queueDepth        *prometheus.GaugeVec
	wakeQueueDepth    *prometheus.GaugeVec
	// wakeAdmissionQueueDepth is the number of distinct app leaders
	// waiting for a gateway-wide cold-wake slot, grouped by plan. The
	// plan label is closed; app IDs intentionally do not appear here.
	wakeAdmissionQueueDepth *prometheus.GaugeVec
	// wakeAdmissionTotal records the bounded admission result. The
	// outcome set is closed and pre-instantiated in NewMetrics.
	wakeAdmissionTotal *prometheus.CounterVec
	// wakeAdmissionWait measures only requests that actually waited for
	// the cross-app admission queue.
	wakeAdmissionWait *prometheus.HistogramVec
	// wakeAdmissionPreemptTotal counts lower-tier app leaders bypassed by a
	// higher-tier leader entering the bounded queue.
	wakeAdmissionPreemptTotal *prometheus.CounterVec
	// concurrencyThrottled records app-local saturation outcomes. The mode
	// label is closed to queue|drop and the app label is the existing gateway
	// app identity used by request metrics.
	concurrencyThrottled *prometheus.CounterVec
	// trafficFenceOff counts requests served without the revocation fence
	// because an operator turned its kill switch off (ADR-570).
	trafficFenceOff *prometheus.CounterVec
	// trafficRefusals counts ADR-570 refused and deadline outcomes once per
	// sealed request decision. path and reason are closed sets.
	trafficRefusals *prometheus.CounterVec
	// concurrencyQueueDepth and concurrencyQueueWait expose warm-instance
	// backpressure separately from the cold-wake queue. Without this split a
	// customer cannot tell whether latency came from booting or saturation.
	concurrencyQueueDepth *prometheus.GaugeVec
	concurrencyQueueWait  *prometheus.HistogramVec
	rateLimited           *prometheus.CounterVec
	preAuthRateLimited    *prometheus.CounterVec
	edgeRejections        *prometheus.CounterVec
	wafInspections        *prometheus.CounterVec
	wafDetections         *prometheus.CounterVec
	wafRuleMatches        *prometheus.CounterVec
	wafEmergencyChecks    *prometheus.CounterVec
	wafEmergencySkips     *prometheus.CounterVec
	wafEmergencySpare     *prometheus.CounterVec
	wafEmergencyMatches   *prometheus.CounterVec
	wafEmergencySeconds   prometheus.Histogram
	wafInline             *prometheus.CounterVec
	wafInlineSkips        *prometheus.CounterVec
	wafInlineSeconds      prometheus.Histogram
	edgeChallenge         *prometheus.CounterVec
	aiCrawlerRequests     *prometheus.CounterVec
	edgePenalty           *prometheus.CounterVec
	edgeChallengeRaised   *prometheus.CounterVec
	// ADR-831 amendment 17: which key this gateway signs challenges with.
	edgeChallengeKeyInfo *prometheus.GaugeVec
	// ADR-20261024082000 amendment 1: penalty box sharing and attack mode.
	edgePenaltyShare        *prometheus.CounterVec
	edgePenaltyShareDropped prometheus.Counter
	edgePenaltyShareSeconds *prometheus.HistogramVec
	edgeAttackMode          *prometheus.CounterVec
	wafInspectionSeconds    prometheus.Histogram
	preAuthPolicyShadow     *prometheus.CounterVec
	// rateLimitDegraded counts every central-counter error that caused a
	// refusal of unverified admission. The closed scope label keeps cardinality fixed;
	// warning logs and audit events are separately cooled down by Handler.
	rateLimitDegraded *prometheus.CounterVec
	// rateLimitLocalFallback counts central-mode requests decided by the
	// gateway's own bucket inside the outage grace (ADR-20261027173012).
	rateLimitLocalFallback *prometheus.CounterVec
	rateLimitShared        prometheus.Gauge
	// ADR-1520 token leasing: lease statements, token outcomes, and requests
	// that waited for Postgres. Scope is the closed app|account|rule|other set.
	rateLimitLeaseRequests *prometheus.CounterVec
	rateLimitLeaseTokens   *prometheus.CounterVec
	rateLimitSyncConsults  *prometheus.CounterVec
	// leaderBootstrapAborts (ADR-098 C7): counter labelled by
	// reason — closed set {queue_empty_no_instance, ttl_expired,
	// app_deleted}. Pre-instantiated in NewMetrics so the §12
	// dashboard chip surfaces from first scrape.
	leaderBootstrapAborts *prometheus.CounterVec
	// edgeRuleMatch: ADR-089 PR 3. Counter labelled by
	// (kind, outcome) — `kind` is the EdgeRuleKind
	// (route|rewrite|redirect|headers|cors|jwt|ip; closed set
	// per migrations/00192_edge_rules.sql:49-51), `outcome` is
	// one of {match, miss, blocked}. The handler increments
	// from matchAndSubstituteRoute (handler.go:1449-1451) so the
	// §12 dashboard panel "edge rule match rate" surfaces from
	// first scrape — the closed label set is pre-instantiated
	// at boot below. PR 4-7 extend kind; the outcome set is
	// stable across all kinds.
	edgeRuleMatch *prometheus.CounterVec
	// edgeRuleLoadedGeneration is the latest durable policy generation this
	// gateway acknowledged. Prometheus's scrape target identifies the node.
	edgeRuleLoadedGeneration prometheus.Gauge
	// edgeRuleConvergingHosts is the number of hostnames with a prepared,
	// not yet applied, two-phase policy mutation (ADR-20261101141123: they
	// keep serving their current rules meanwhile).
	edgeRuleConvergingHosts prometheus.Gauge
	// edgeRuleGenerationLag is the distance from the newest prepared policy
	// generation to the last applied generation on this gateway.
	edgeRuleGenerationLag prometheus.Gauge
	// edgeRuleListenerHeartbeat is the Unix time this gateway last stamped
	// its edge listener heartbeat (ADR-091 amendment 2026-10-27); zero on a
	// gateway without a node name, which stamps none.
	edgeRuleListenerHeartbeat prometheus.Gauge
	// edgeRuleApply (ADR-091 hardening PR-A): counter of apply-path
	// outcomes, distinct from edgeRuleMatch (which counts the
	// matcher's pick). A rule can MATCH the matcher but FAIL at apply
	// time (e.g. JWT verify returns ErrJWKSNotRegistered, or an IP
	// rule's CIDR list is empty after redaction). The {kind, result}
	// labels partition success / error so the §12 dashboard chip
	// "edge rule apply rate" surfaces from first scrape. result is
	// one of {success, error} — a 2-element closed set; expanding it
	// requires a new metric (the apply-error mix is its own surface).
	edgeRuleApply *prometheus.CounterVec
	// publicAuthConfigErrors counts requests fenced because the app's
	// public-auth mode is missing or outside the closed set. The reason
	// label is deliberately closed so a malformed database value cannot
	// create unbounded metric cardinality.
	publicAuthConfigErrors *prometheus.CounterVec
	// edgeRuleValidateFailures (issue #975 #3 / Mega-Foundation #979-a):
	// counter of kind=validate body mismatches, labelled by
	// {mode, reason}. `mode` is the rule's validate_mode
	// (observe|warn|block — closed set; the schema enforces the
	// values at column level). `reason` is the bounded taxonomy
	// emitted by pkg/edgevalidate (required_missing |
	// type_mismatch | additional_properties_not_allowed |
	// enum_violation | format_violation | other — 6 elements, also
	// closed). The counter increments in every mode — the reject
	// decision is independent of the count, so the dashboard can
	// read the same series for "how often does this rule fail?" in
	// observe mode and for "how often would this rule have failed?"
	// in block mode. The {app_id, rule_id} pair is NOT a label on
	// this counter; the per-rule break-out is queryable via the
	// existing edgeRuleApply{result=error} counter, which is
	// incremented on the block-mode reject path. Cardinality is
	// therefore `mode × reason` = 4 × 6 = 24 (modes: observe, warn,
	// block, other — `other` is the coerce-on-unknown bucket;
	// reasons: required_missing, type_mismatch,
	// additional_properties_not_allowed, enum_violation,
	// format_violation, other), well below the 50-counter budget
	// any single Metrics instance ships.
	//
	// DEPRECATED (ADR-128 §5): the canonical metric for new
	// dashboards is `validateFailures` below (named
	// gateway_validate_failures_total per the issue spec).
	// edgeRuleValidateFailures is shadow-emitted for one release
	// so existing dashboards keep working, then dropped.
	edgeRuleValidateFailures *prometheus.CounterVec
	// validateFailures (issue #975 #3 / ADR-128): the spec-named
	// counter at gateway_validate_failures_total{app_id, rule_id,
	// mode, reason}. Replaces edgeRuleValidateFailures above as
	// the canonical observability surface. The (app_id, rule_id)
	// pair is bounded by ruleLabelSet (pkg/gateway/rule_label_set.go)
	// at 256 distinct rule IDs per app; overflow collapses to
	// rule_id="__other__" so the Prometheus series set stays
	// bounded over the daemon's lifetime. Worst-case per-app
	// cardinality is (256 rules + 1 __other__) × 4 modes × 6
	// reasons = 6168 series per app, well under Prometheus'
	// per-instance label budget.
	//
	// Pre-instantiation: NONE — Prometheus CounterVec requires
	// all labels at WithLabelValues time, so the (app_id, rule_id)
	// pair cannot be pre-instantiated without knowing runtime
	// inputs. Series surface on first scrape as rules fire.
	// Operators alerting on rate == 0 must handle the cold-start
	// window (no failure has been observed yet → no series exists
	// → rate returns no data, not zero). The legacy
	// edgeRuleValidateFailures counter above IS pre-instantiated
	// (24 combos — mode × reason only) for the §12 panel-at-day-1
	// contract; once validateFailures graduates out of the
	// shadow window, that pre-instantiation can move here as
	// synthetic (app_id, rule_id, mode, reason) tuples for the
	// known fleet.
	validateFailures *prometheus.CounterVec
	// ADR-201 traffic-resilience metrics, on the gatewayd-internal-local
	// registry per the rule at the top of this file: no wire-side mirror
	// without a cross-daemon consumer, and the instance breaker + retry
	// loop both run here.
	retryAttempts          *prometheus.CounterVec
	retryExhausted         *prometheus.CounterVec
	retryBudgetShared      prometheus.Gauge
	retryBudgetBackendInfo *prometheus.GaugeVec
	retryBudgetBackend     *prometheus.CounterVec
	circuitTransitions     *prometheus.CounterVec
	// circuitOpenTargets is a COUNT per app, deliberately not a per-instance
	// state gauge. ADR-201's original sketch had {app_id, target} keyed by
	// instance_id; instance IDs churn on every wake, so that series set
	// grows for the daemon's lifetime. A count answers the same operator
	// question — is this app losing instances — at one series per app.
	circuitOpenTargets *prometheus.GaugeVec
	// ruleLabels (ADR-128 §D3) is the per-app admission set
	// backing the (app_id, rule_id) label pair on
	// validateFailures. See pkg/gateway/rule_label_set.go for
	// the contract — mirror of boxLabelSet / accountLabelSet with
	// per-app (instead of global) cap.
	ruleLabels *ruleLabelSet
	// routeConsumerThrottleDecisions (ADR-104, issue #881 Phase 3):
	// counter of per-consumer throttle decisions, labelled by
	// {kind, outcome}. `kind` is the KeyBy dimension
	// (none | api_key | consumer_id | jwt_subject | jwt_claim | country | ip — closed set per
	// pkg/api.ThrottleKeyBy* constants). `outcome` is the
	// decision (admit | throttle | anonymous — the third covers
	// anonymous traffic on a per-consumer rule, which the limiter
	// passes through to the rule-only bucket). Distinct from
	// edgeRuleApply (which tracks the per-rule throttle path
	// separately) so a §12 dashboard panel can read both:
	// edgeRuleApply tracks per-rule bucket denies, this counter
	// tracks per-consumer denies within the per-rule scope.
	routeConsumerThrottleDecisions *prometheus.CounterVec
	// responseCache (ADR-122 §Decision) is the kind=cache outcome
	// counter, labelled by `outcome` ∈ {hit, miss, bypass_authed,
	// bypass_uncacheable, stale_while_revalidate_served,
	// stale_if_error_served, store_skipped}.
	// hit_rate = hit / (hit + miss + bypass_* + stale_*); the
	// bypass_* + stale_* outcomes are reported separately so an
	// operator can see when their hit-rate numerator is being
	// muted by auth bypasses (suggesting traffic that the cache
	// will never serve) vs. uncacheable-method bypasses
	// (suggesting a rule that doesn't match the customer's actual
	// verb mix). store_skipped captures the cacheability
	// predicate veto (Set-Cookie / Cache-Control / cap overflow)
	// so a customer seeing "why isn't my cache populating?"
	// has a dashboard chip to consult.
	responseCache *prometheus.CounterVec
	// responseCacheByApp is the additive customer-facing view of the
	// response-cache outcome counter. The operator counter above keeps its
	// historical global shape; this one adds the app label needed by the
	// per-app metrics API without changing existing PromQL consumers.
	// Outcomes use the same closed vocabulary as responseCache.
	responseCacheByApp               *prometheus.CounterVec
	responseCacheRefresh             *prometheus.CounterVec
	responseCacheRuleActivity        *prometheus.CounterVec
	responseCacheRuleActivityCreated *prometheus.GaugeVec
	cacheActivitySeries              *routeSeriesBudget
	cacheActivityDrops               *cacheActivityDrops
	responseCacheCutover             *prometheus.CounterVec
	responseCacheLastFreshHit        *prometheus.GaugeVec
	cacheCutoverSeries               *routeSeriesBudget
	// responseCacheWakesAvoided (ADR-122 §Decision) counts cache
	// hits that genuinely displaced a cold boot — i.e. a hit
	// against an app with zero healthy instances at the moment
	// of the hit. A hit against an already-warm app saves
	// latency but no compute, and must NOT be counted as savings
	// (the honesty property behind the saved-cost figure). Per-
	// app label (closed by appID cardinality).
	responseCacheWakesAvoided *prometheus.CounterVec
	// cacheStaleWhileWaking counts stale kind=cache responses served while
	// another request is already waiting on the app's wake gate. The app label
	// keeps the customer-visible impact attributable without changing the
	// existing response-cache outcome vocabulary.
	cacheStaleWhileWaking *prometheus.CounterVec
	// responseCacheBytes (ADR-122 §Decision) is the in-process
	// store occupancy gauge; entryBytes is the per-entry
	// distribution (avg over recent entries). Both surface on
	// the §12 panel so operators can tune the byte ceiling.
	responseCacheBytes   prometheus.Gauge
	responseCacheEntries prometheus.Gauge
	// edgeAnswered counts bounded static answers that never reached an
	// instance. Kind is the closed M1 set: favicon, robots, or head.
	edgeAnswered *prometheus.CounterVec
	// corsPreflightEdge counts CORS OPTIONS responses completed by the
	// gateway before the request reaches auth, limiting, or wake work.
	// The app label matches the existing per-app gateway counters and makes
	// the no-wake benefit attributable to the customer app.
	corsPreflightEdge *prometheus.CounterVec
	// healthEdgeAnswered is deliberately separate from request metrics: health
	// probes answered from the edge must not enter the app SLO denominator.
	healthEdgeAnswered *prometheus.CounterVec
	// edgeRuleCompileError (ADR-091 hardening PR-A): counter of
	// compile-time failures inside the cmd-side loader
	// (cmd/gatewayd-internal/edge_rules.go::warnPathGlobErrs). A
	// non-zero value here means a rule shipped broken — the loader
	// silently dropped the offending rule and is serving traffic
	// without it. The {kind} label is one of the seven shipped
	// kinds; the counter surfaces the signal even when the
	// loader's WARN log is drowned by other gatewayd-internal noise.
	edgeRuleCompileError *prometheus.CounterVec
	// edgeRuleLoad (ADR-091 amendment 2026-10-26): outcome of each read of a
	// host's rule set from Postgres: loaded, last_known (the read failed and
	// the host's last compiled set is served) or failed (nothing to serve:
	// the host's requests are refused with 503).
	edgeRuleLoad *prometheus.CounterVec
	// envelopeCapWarns (issue #995 Phase 4 / ADR-121): warn
	// counters for the body-cap surfaces (request, response,
	// raw-bridge). Labels: {app_id, bucket}; bucket ∈
	// {near_threshold, exceeded}. The app_id label is bounded by
	// the platform's per-account app count (~100s) — see ADR-093
	// §cardinality for the precedent. route_label is intentionally
	// NOT admitted (could explode per ADR-093 cap of 50 per app).
	responseBodyWarnTotal *prometheus.CounterVec
	// internalAuthMatch (ADR-119 / issue #477 #4): counter of
	// apps.public_auth_mode='internal_only' ingress verifications,
	// labelled by outcome (matched | blocked). `matched` = a
	// valid Authorization: Bearer JWT with aud='gregale.internal'
	// was verified against the per-service public-key allowlist
	// (pkg/internalsvc.Verify). `blocked` = verification failed
	// (missing/invalid/expired/unknown svc). Round-2 peer-review
	// (#6) removed the `bypass_stripped` label that no code path
	// incremented (the Header.Del on internal_proxy.go was
	// unconditional, so the strip was never bypassed and the
	// counter stayed at zero forever). Distinct from edgeRuleMatch
	// (which counts per-rule edge-rule decisions, not auth events);
	// re-using edgeRuleMatch would conflate "an edge rule fired"
	// with "a JWT was verified" and break the §12 dashboard
	// "internal auth match rate" chip. Closed (outcome) set,
	// pre-instantiated at boot below.
	internalAuthMatch *prometheus.CounterVec
	// appMaintenance (ADR-091 amendment / §4.1.2.0): counter of
	// apps.maintenance_mode coarse-gate matches. Distinct from the
	// edgeRule* family because the coarse gate is not an edge
	// rule — there's no matcher, no audit row beyond the
	// app.maintenance_mode_match emit, no per-rule cap, no
	// cross-account defense. The {plan} label is the closed
	// {Free, Hobby, Pro, Scale} set so the §12 dashboard panel
	// "apps in maintenance by plan" surfaces from first scrape.
	// Pre-instantiated at boot in NewMetrics via the closed plan
	// loop below (mirrors streamActive / accountRateLimited
	// pre-instantiation pattern).
	appMaintenance *prometheus.CounterVec
	// responseBytes: ADR-046 PR-2 producer observability.
	// Counter labelled by app (UUID, bounded by per-plan app
	// quotas) and plan (Free|Hobby|Pro|Scale — closed set). The
	// canonical persisted metric is usage_minutes.tx_bytes;
	// this counter is the real-time operator view (egress
	// per app), and backs the §12 FaasTenantEgressSpike alert
	// ("rate > 1GiB/min sustained for 5m on a single app").
	// See ObserveResponseBytes below.
	responseBytes *prometheus.CounterVec
	// streamFlushes backs the streaming flush counter (ADR-047
	// PR-B). One inc per statusRecorder.doFlush on the streaming
	// path. Same (app, plan) labels as responseBytes so the
	// §12 dashboard can ratio them. See ObserveStreamFlush
	// below.
	streamFlushes *prometheus.CounterVec
	// streamActive backs the ADR-047 PR-D concurrent-stream
	// gauge. Inc'd in setupStreamingWriter when the streaming
	// path is chosen; Dec'd in the handler's defer after the
	// final flush completes. Pre-instantiated under the
	// `__other__` placeholder for every closed plan so the §12
	// panel surfaces from boot ("0 active streams" rather than
	// "no data" for a quiet daemon). See ObserveStreamStart /
	// ObserveStreamEnd below.
	streamActive *prometheus.GaugeVec
	// geoipDBBuildTime is geoip_db_build_timestamp_seconds: when the
	// loaded country database was built, read at scrape time from the
	// function TrackGeoIPDatabase installs (so a watcher reload shows).
	// FaasGeoIPDatabaseStale alerts on its age (ADR-091 amendment
	// 2026-11-02, later). It replaced geoip_db_age_seconds, which was
	// registered but never set.
	geoipDBBuildTime prometheus.GaugeFunc
	geoipDBBuiltAtMu sync.RWMutex
	geoipDBBuiltAtFn func() time.Time
	// accountRateLimited backs the per-account throttling introduced by
	// ADR-040 (issue #292). Labels: account_id, plan. Pre-instantiates
	// the four plan rows under the `__other__` placeholder so the §12
	// dashboard panel never shows "no data" before the first 429.
	// Real account_id rows are bounded by accountLabels (see
	// account_label_set.go) — overflow collapses to `__other__` so the
	// §12 panel stays bounded past customer-count growth (issue #278
	// precedent in pkg/wire/metrics.go).
	accountRateLimited *prometheus.CounterVec
	// accountLabels bounds the dynamic `account_id` label set on
	// accountRateLimited (and any future account-labelled metric in
	// this package). Mirrors pkg/wire/metrics.go's accountLabelSet
	// (issue #278); the duplicate type is deliberate — pkg/gateway
	// has no dependency on pkg/wire today, and importing pkg/wire
	// solely for an unexported primitive would couple this package
	// to the cross-daemon metrics graph. See account_label_set.go
	// for the behavioural contract and the rationale for non-eviction.
	accountLabels *accountLabelSet
	// hostnameLabels bounds the dynamic `hostname` label set on
	// tlsCertExpiryByHost. Same non-evicting, map+mutex shape as
	// accountLabels; see hostname_label_set.go for the contract and
	// the rationale for non-eviction. The cap (hostnameLabelSetCap)
	// is intentionally documented as a daemon-lifetime ceiling.
	hostnameLabels *hostnameLabelSet
	// deploymentLabels bounds the dynamic `deployment` label set on
	// requestDuration (ADR-127 §Decision 4 / Debugger UX v1). Same
	// non-evicting, map+mutex shape as accountLabels / hostnameLabels;
	// the cap is per-app (api.MustLimitsFor(plan).DebugTelemetryDeploymentsPerApp)
	// and varies by plan — Free=0, Hobby=10, Pro=50, Scale=200.
	// Over-cap deployment ids collapse to `__other__`. See
	// deployment_label_set.go for the behavioural contract and the
	// rationale for non-eviction (an LRU would let evicted
	// deployments re-admit later and grow the per-app series set
	// unbounded over the daemon's lifetime).
	deploymentLabels *deploymentLabelSet
	// hostKinds remembers the (hostname, kind) tuple the refresher
	// wrote via ObserveHostCertExpiry so the stale-delete path in
	// nanStaleAdmittedHostCertExpiry can target the exact tuple
	// (DeleteLabelValues is tuple-keyed). hostnameLabelSet is
	// hostname-keyed only; the kind is set at write time and isn't
	// recoverable from the set later. Stored as a plain string so
	// metrics.go doesn't import CertKind from cert_expiry.go.
	//
	// Concurrency: single-writer by design. ONLY refreshCertExpiryOnce
	// (and its callees ObserveHostCertExpiry / DeleteHostCertExpiry)
	// touch this map, and it runs as a single-goroutine ticker
	// (cmd/gatewayd-internal/main.go). The /metrics scrape path doesn't read it
	// — Gather walks the *Vec by label, not by hostKinds. If a future
	// change introduces a second writer, this map must grow its own
	// mutex.
	hostKinds map[string]string
	// requestDuration backs issue #273 / ADR-042: per-app full
	// request-received → handler-return duration. Labels: app, class
	// (2xx/3xx/4xx/5xx — derived by statusClassBucket, NOT the full
	// status code, to keep cardinality bounded; see ADR-042 for the
	// math). The per-app rows are pre-instantiated by PreInstantiateApp
	// at the first Backend.Lookup hit so dashboards surface from the
	// first request rather than after the first observation. The
	// 11-bucket spread is deliberately different from wakeLatency's
	// SLO-clustered buckets (0.35/0.8s): this histogram must resolve
	// sub-100ms warm responses AND multi-second slow ones.
	//
	// The stable aggregate intentionally stays {app,class}. ADR-127's
	// deployment drill-down is a separate histogram below, avoiding a
	// series reset whenever a deployment changes.
	requestDuration *prometheus.HistogramVec
	// requestDurationByDeployment is the bounded debugger drill-down. Keep it
	// separate from requestDuration so the customer aggregate retains its
	// documented {app,class} schema and can be pre-instantiated before the
	// first deployment-specific observation. Mixing the deployment label into
	// the aggregate caused Prometheus increase() to discard the first request
	// for every newly seen deployment.
	requestDurationByDeployment *prometheus.HistogramVec
	environmentRequests         *environmentRequestMetrics
	// requestsByRoute backs the per-route observability counter
	// (ADR-093 / issue #273 — opt-in follow-up to ADR-042 §1).
	// Labels: app, plan, route, code. The `route` label admits
	// through the bounded routeLabelSet per app (cap = 50 + the
	// reserved __route_other__ overflow bucket); the cap is
	// app.RouteMetricsEnabled AND the operator kill-switch
	// (cmd/gatewayd-internal/config.go [route_metrics] enabled).
	// When the cap is disabled, all admission collapses to the
	// reserved empty-string "no appID" sentinel so the column
	// never appears on /metrics — same shape as the existing
	// `gateway_requests_total{app="-"}` series. The
	// pre-instantiation loop in NewMetrics below must come AFTER
	// the operator kill-switch is read — the daemon reads the
	// config before NewMetrics returns, so the loop only emits
	// the closed (plan) set under the empty-row placeholder when
	// the operator has the feature disabled.
	requestsByRoute *prometheus.CounterVec
	// durationByRoute backs the per-route histogram
	// (ADR-093 D4). Labels: app, route, class. Same bucket
	// choice as the per-app requestDuration above (warm-friendly
	// 0.005s..10s spread). The per-app per-route closed `class`
	// set is pre-instantiated by PreInstantiateAppRoute after
	// the route is admitted through routeLabelSet.
	durationByRoute *prometheus.HistogramVec
	// failuresByRoute backs the per-route failures counter
	// (ADR-093 D4). Labels: app, plan, route, code. Mirrors
	// the existing gateway_requests_total shape but adds
	// `route`; the counter is incremented only when status
	// ≥ 400 so the dashboard can compute error_rate_pct directly
	// from the ratio without a separate error-rate histogram.
	// Same operator kill-switch + customer-opt-in gate as
	// requestsByRoute.
	failuresByRoute *prometheus.CounterVec
	// routeSeries bounds the three per-route series above on this gateway
	// and evicts idle apps' series (ADR-20261024154324).
	routeSeries          *routeSeriesBudget
	routeSeriesRejected  prometheus.Counter
	routeSeriesEvictions prometheus.Counter
	// coldBoot backs the renamed gateway_cold_boot_total counter
	// (issue #273 / ADR-042). Renamed outright from coldWake —
	// gateway_cold_wake_total had zero external consumers (no
	// dashboard panel, alert rule, runbook, ADR, or spec mention),
	// so a dual-emit migration would have doubled the cold-boot
	// rate for no benefit.
	coldBoot *prometheus.CounterVec
	// topTenantRPS is the gateway-side mirror of apid's
	// apid_top_tenant_rps gauge (issue #300). It shares the
	// label name `account_id` with apid so a single Grafana
	// panel can join both surfaces — but the label VALUE at
	// the gateway is the resolved app_id, not an authenticated
	// principal. The public edge (gatewayd-public) is pre-auth (TLS + hostname routing
	// only); the only tenant-attributable key on the request
	// path is the app_id (the apps table's owner is in apid's
	// domain). Operators reading the panel should treat
	// gateway_top_tenant_rps as "noisy apps seen at the edge"
	// and apid_top_tenant_rps as "noisy customers on the API".
	//
	// The 5s sample cadence + 24h rolling reset are owned by
	// the same sampler pattern as apid's (cmd/gatewayd-internal/main.go
	// runs a parallel topNSampler); see pkg/wire/topn.go for
	// the cardinality contract.
	topTenantRPS *prometheus.GaugeVec
	// ADR-024 H3 (closed in PR #345): TLS observability closures. The
	// counter is incremented from pkg/gateway/tls_wire.go's
	// allowlistToDecisionFunc on a denied mint (today only the
	// allowlist branch is wired; the dns01 + token branches
	// pre-instantiate at 0 and gain their wire-incrementation in the
	// ADR-024 H3.b follow-up). The gauge is refreshed every 5 min by
	// StartCertExpiryRefresher (see pkg/gateway/cert_expiry.go) — it
	// reports the smallest remaining lifetime across cached certs on
	// disk so the §12 panels can surface both "expires soon" (warn at
	// 30 d) and "about to expire" (page at 14 d) without a per-host
	// fan-out. A negative value means a cert on disk is already past
	// its NotAfter; the page rule fires regardless.
	tlsCertExpiry prometheus.Gauge
	// tlsCertExpiryByHost is the per-host mirror of tlsCertExpiry
	// (ADR-024 H3 follow-up, Finding 2). Labels: hostname, kind.
	// Same remaining-lifetime semantics as the aggregate (negative
	// when expired; NaN when the host is no longer observed, so
	// Prometheus drops the series and the alert's < expression
	// returns false for the absent series). bounded by
	// hostnameLabels; overflow collapses to hostname="__other__".
	// `kind` is "wildcard" or "ondemand" (or "unknown" — see
	// cert_expiry.go for the classification rules). The aggregate
	// tlsCertExpiry stays as a daemon-level compatibility metric so
	// existing alert rules (FaasTLSCertExpiryPage / Warn) keep
	// firing unchanged; new per-host rules query tlsCertExpiryByHost.
	tlsCertExpiryByHost *prometheus.GaugeVec
	// tlsCertExpiryRefresherWalkComplete is a counter the refresher
	// ticks once per tick with a {result} label ∈ {complete,
	// partial, empty}. Operators page on `increase(...{result="partial"}[1h]) > 0`
	// to catch a refresher silently failing (e.g. a filesystem blip
	// where the root is unreachable). Empty ticks are also counted
	// so a fresh daemon or a post-cutover box doesn't page on
	// "no certs" (the rule's `result="partial"` filter excludes them).
	tlsCertExpiryRefresherWalkComplete *prometheus.CounterVec
	tlsOnDemandDenied                  *prometheus.CounterVec
	// tenantSurfaceCert (ADR-100 / issue #879) counts every cert
	// remint driven by a tenant_surface_changed pg_notify.
	// Labels: result ∈ {issued, failed, skipped} and kind ∈
	// {per_host_san, shared_wildcard}. Pre-instantiated at boot
	// so the §12 panel surfaces from first scrape; an idle
	// daemon shows zeros, a quiet one shows counts climbing
	// only on real customer mutations. Bounded label sets
	// (no per-surface cardinality) keep the time-series
	// footprint flat.
	tenantSurfaceCert *prometheus.CounterVec
	// wakeLocality is the increment-only wake-outcome classifier that
	// backs the multiplex scale-out decision (PR scale-out readiness,
	// ADRs 025/028). Outcome ∈ {local_snapshot, local_coldboot} today;
	// when a second compute node joins, remote_* outcomes slot in
	// transparently without a metric rename. Nil-safe via the
	// ObserveWakeLocality wrapper so the Handler hot path doesn't need
	// to gate on every call.
	wakeLocality *prometheus.CounterVec
	// wakeSnapshotTier (issue #470 / PR #470-FU-A and B) is the
	// per-wake-counter that backs the warm-tier dashboard panel.
	// Tier ∈ {warm, init, cold}; counted on every wake
	// completion. The dashboard panel "p50 wake latency by
	// snapshot tier" joins this counter with the wake-latency
	// histogram (the histogram stays unlabeled by tier to keep
	// cardinality bounded; the counter is the join key).
	wakeSnapshotTier *prometheus.CounterVec
	// wsUpgradeTotal (issue #676 / ADR-080 follow-up, PR-B) counts
	// every Connection: Upgrade + Upgrade: <token> request that
	// crosses the cmd/gatewayd-internal three-input gate
	// (pkg/gateway/handler.go:2899). Labels {plan, outcome}:
	//   plan     ∈ api.Plans (Free/Hobby/Pro/Scale)
	//   outcome  ∈ {accepted, plan_denied, bridge_disabled}
	// "plan_denied" surfaces from both the request-time 501
	// (writeWebSocketNotAllowed) and the PATCH-time 403
	// (cmd/apid/handlers_ext.go:261-268). "bridge_disabled" is
	// the FAAS_GATEWAY_RAW_STREAM_ENABLED=false / h.rawByNode==nil
	// branch (PR-A follow-up). The closed label cross-product is
	// pre-instantiated at boot so dashboards render with zero
	// rows from idle fleet, non-zero as soon as production WS
	// traffic arrives.
	wsUpgradeTotal *prometheus.CounterVec
	// serviceCallTotal (ADR-196 / ADR-197) counts every call that reaches the
	// node-local service proxy, labelled by a closed outcome set. It is the
	// only view of internal service-to-service traffic: these calls never
	// touch the public edge, so gateway_requests_total cannot see them.
	// Deliberately NOT labelled by app — the label set must stay bounded, and
	// per-app attribution already exists in the wake timeline.
	serviceCallTotal *prometheus.CounterVec
	// serviceChaosInjected is the event counter for synthetic scenario faults.
	// Kind is a closed label; scenario and app IDs are deliberately excluded.
	serviceChaosInjected *prometheus.CounterVec
	// serviceDependencyCalls is the unsampled, per-caller-deployment outcome
	// signal for managed service-proxy calls. Only trusted UUID identities from
	// the node-local instance resolver are admitted; service names and paths
	// are intentionally not labels.
	serviceDependencyCalls *prometheus.CounterVec
	// Unsampled caller-to-target outcome and latency, labelled only by UUIDs.
	serviceDependencyEdges *prometheus.CounterVec
	// serviceDependencyEdgeWakes counts the edge calls that had to restore a
	// parked target (ADR-196); the service map divides it by the edge calls
	// for its cold-call share (ADR-1131).
	serviceDependencyEdgeWakes *prometheus.CounterVec
	// serviceTCPEdgeSessions and serviceTCPEdgeWakes put private TCP
	// sessions (ADR-576) on the service map's caller -> target edges.
	serviceTCPEdgeSessions    *prometheus.CounterVec
	serviceTCPEdgeWakes       *prometheus.CounterVec
	serviceDependencyDuration *prometheus.HistogramVec
	// serviceWakeLatency (ADR-196) observes how long an internal caller was
	// held while a parked target service was restored. ADR-196 defers
	// speculative wake-ahead along depends_on edges "until measured evidence";
	// this histogram is that evidence.
	serviceWakeLatency prometheus.Histogram
	// serviceWakeAhead (ADR-977) counts speculative wake-ahead decisions by
	// outcome. used/unused close the loop on whether a prediction helped.
	serviceWakeAhead *prometheus.CounterVec
	// Per-edge wake-ahead evidence (ADR-1152), labelled by caller and target
	// app UUID. Bounded by the learner: top edges of callers with enough
	// wakes, and outcomes only for edges that were actually woken ahead.
	serviceWakeAheadEdgeShare   *prometheus.GaugeVec
	serviceWakeAheadCallerWakes *prometheus.GaugeVec
	serviceWakeAheadEdgeTotal   *prometheus.CounterVec
	// routePriorityQueue (ADR-978) counts warm-capacity queue entries by route
	// priority class and outcome.
	routePriorityQueue *prometheus.CounterVec
	// routePriorityWake (ADR-20261018181846) counts cold-wake queue outcomes
	// that route priority decided.
	routePriorityWake *prometheus.CounterVec
	// servicePreviewToProduction counts internal calls made by a PR preview
	// app into a production service because no same-PR sibling was available.
	// This is the fleet-wide signal that preview traffic is exercising live
	// dependencies.
	servicePreviewToProduction prometheus.Counter
	// servicePreviewToPreview counts calls whose target resolved inside the
	// caller's account/project/PR scope. It is the positive isolation signal
	// paired with servicePreviewToProduction.
	servicePreviewToPreview prometheus.Counter
	// wsActiveSessions (issue #676 / ADR-080 follow-up, PR-B) is
	// the in-flight raw-bytes Upgrade session gauge, labelled by
	// plan. Inc/Dec happens via IncWSSessionStart /
	// DecWSSessionEnd inside rawStreamOnceWithEvents; the defer
	// pair keeps Inc/Dec symmetric across every return branch
	// (init_failed / upstream_unavailable / client_disconnect /
	// accepted).
	wsActiveSessions *prometheus.GaugeVec
	// wsSessionDuration (issue #676 / ADR-080 follow-up, PR-B) is
	// the histogram of wall-clock seconds per session. Buckets
	// span 50 ms (one TCP round-trip) to 24 h (the
	// rawStreamSessionDeadline ceiling at
	// pkg/gateway/forwardproxy.go:464); intermediate buckets
	// align with the plan wake_idle_timeout matrix so a panel
	// can read "how long past the per-plan idle timeout did
	// this session hold" without a custom
	// histogram_quantile interpolation. Labels {plan, outcome}:
	//   outcome ∈ {accepted, init_failed, upstream_unavailable,
	//              client_disconnect} (no plan_denied /
	//              bridge_disabled — those never open a
	//              session)
	wsSessionDuration *prometheus.HistogramVec
	// wsSessionBytes (issue #676 / ADR-080 follow-up, PR-B) is
	// the counter of bytes that traverse the raw-bytes bridge,
	// labelled by {plan, direction}. direction ∈ {tx, rx}:
	//   tx — bytes flowing customer → guest (request body + raw
	//        HTTP request line + headers that the bridge carries
	//        verbatim); incremented in the body-copy goroutine
	//        at pkg/gateway/forwardproxy.go:~558
	//   rx — bytes flowing guest → customer (response body + raw
	//        HTTP status line + headers); incremented in the
	//        receiver loop at pkg/gateway/forwardproxy.go:~651
	// Raw-stream egress bytes ALSO flow through the
	// per-instance egress ring via egressSink.RecordResponseBytes
	// (PR-C follow-up) so usage_minutes.tx_bytes reflects WS
	// workloads without a separate meterd surface.
	wsSessionBytes *prometheus.CounterVec
	// computeNodeChangedSubscriberAlive is the per-process liveness
	// gauge for the LISTEN compute_node_changed subscriber loop
	// (cmd/gatewayd-internal/nodecache.go:102-141). PR scale-out readiness:
	// bumped every `subscriberHeartbeatInterval` (30s) while the
	// subscriber is alive. On ctx cancel, channel close, or the
	// initial subscribe failure, the heartbeat goroutine stops and
	// the gauge freezes at its last value — operators see "I'm stale"
	// without a separate series per channel. Unlabelled: cardinality
	// is per-process, not per node / channel / daemon. Nil-safe via
	// TouchComputeNodeChangedSubscriber so cmd/gatewayd-internal's wiring can
	// pass nil *Metrics in tests without a guarded call site.
	computeNodeChangedSubscriberAlive prometheus.Gauge
	// mirrorDispatched (issue #72 / ADR-124 PR-A3) is the
	// per-mirror-invocation counter, labelled by
	// {app_id, rule_id, result}. `result` is the closed set
	// {ok, mirror_5xx, status_diff, body_diff, cap_at_max,
	// sched_error, slot_store_error, mirror_roundtrip_error,
	// build_request_error} —
	// the dispatch goroutine (pkg/gateway/mirror_dispatch.go) is
	// the only incrementer. `app_id` is unbounded but addressable
	// via PromQL; `rule_id` is bounded by Limits.MirrorTargetsPerApp
	// (≤ 3 per app) so the per-app cardinality is small. This is
	// the §12 dashboard chip "MirrorPanel dispatched" surface
	// (issue #72 / ADR-124).
	mirrorDispatched *prometheus.CounterVec
	// mirrorLatency (issue #72 / ADR-124 PR-A3) is the per-
	// mirror-invocation latency histogram, labelled by
	// {app_id, rule_id}. Buckets span 5ms to 10s — the
	// MirrorMaxLifetimeSeconds cap (5s) is the upper bound;
	// anything beyond is the budget exceeded. Powers the
	// §12 mirror latency p99 panel.
	mirrorLatency *prometheus.HistogramVec
	// mirrorBodyDiff (issue #72 / ADR-124 PR-A3) is the
	// per-mirror-invocation body-drift counter, labelled by
	// {app_id, rule_id}. Increment happens when
	// CompareMirrorResponses reports bodyDiff=true when the opt-in response
	// value fingerprints differ. Powers the §12 mirror
	// drift-rate alert (mirror_drift_rate > 0.5 for 5m → page
	// per ADR-127-style precedent on v2mmd_wake_failure_total).
	mirrorBodyDiff *prometheus.CounterVec
}

// Wake-snapshot-tier counter label set. The engine drives these
// values (pkg/sched/engine.go::Wake writes warm / init / cold per
// the resolved snapshot row); the gateway forwards them to the
// dashboard panel "wake latency by snapshot-tier" (PR #470-FU-C
// Grafana dashboard). Stable strings — renames here are a metric
// break (deletion of series).
const (
	tierWarm = "warm"
	tierInit = "init"
	tierCold = "cold"
)

// wakeLatencyBuckets is the shared envelope of gateway_wake_latency_seconds,
// its _by_node twin and gateway_wake_phase_duration_seconds. The finite
// buckets reach past the wake gate's 30 s TTL so a stalled wake reads as its
// real duration: with 10 s on top, every slower wake landed in +Inf and
// histogram_quantile reported 10 s. The added buckets sit above 10 s, so
// quantiles below 10 s are unchanged and the §12 calibration still holds.
func wakeLatencyBuckets() []float64 {
	return []float64{0.05, 0.1, 0.2, 0.3, 0.35, 0.5, 0.8, 1.0, 1.5, 3.0, 5.0, 10.0, 20.0, 30.0, 60.0}
}

// platformWakeLatencyBuckets keeps the fine resolution around the 0.35 s
// public-beta gate and extends the tail to the same 60 s ceiling, so a
// regression past 3 s reads as its real duration rather than 3 s.
func platformWakeLatencyBuckets() []float64 {
	return []float64{0.05, 0.1, 0.15, 0.2, 0.25, 0.3, 0.325, 0.35, 0.4, 0.5, 0.8, 1.0, 1.5, 3.0, 5.0, 10.0, 30.0, 60.0}
}

func NewMetrics() *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		registry:            reg,
		accountLabels:       newAccountLabelSet(),
		hostnameLabels:      newHostnameLabelSet(),
		deploymentLabels:    newDeploymentLabelSet(),
		routeSeries:         newRouteSeriesBudget(api.RouteMetricsMaxRoutesPerGateway, api.RouteMetricsSeriesIdleTTL),
		cacheCutoverSeries:  newRouteSeriesBudget(api.RouteMetricsMaxRoutesPerGateway, api.RouteMetricsSeriesIdleTTL),
		cacheActivitySeries: newRouteSeriesBudget(api.RouteMetricsMaxRoutesPerGateway, api.RouteMetricsSeriesIdleTTL),
		cacheActivityDrops:  newCacheActivityDrops(api.RouteMetricsMaxRoutesPerGateway),
		hostKinds:           make(map[string]string),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_requests_total",
			Help: "Total gateway requests, labelled by app, plan, and HTTP status class.",
		}, []string{"app", "plan", "code"}),
		// platformErrors counts the 5xx the platform produced before any
		// guest response byte (wake, capacity, queue, unreachable target,
		// gateway budget). A 5xx the customer's app returned itself is not
		// platform unavailability: the API availability SLO, its paging
		// alerts and the public status page read this counter, so one
		// tenant's failing handler cannot page on-call (production-us
		// hunt #9: a test app answering 500 fired the availability page).
		platformErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_platform_errors_total",
			Help: "5xx responses the gateway produced before the guest sent any response byte, labelled by app and plan. Guest-authored 5xx are excluded.",
		}, []string{"app", "plan"}),
		// capacityRefusals is pre-instantiated per app (PreInstantiateApp)
		// so increase() counts the first refusal (ADR-20261121190000).
		capacityRefusals: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_capacity_refusals_total",
			Help: "429 responses the gateway answered before the guest sent any byte because the app had no capacity (plan concurrency reached, drop overflow, full concurrency queue, node refusal), labelled by app.",
		}, []string{"app"}),
		// appInflight is the gateway's per-app demand: requests that passed
		// the edge rate limits and have not completed, whether they are
		// waiting for capacity, queued for a slot, or being served. schedd's
		// scale-in reads it beside the completion counter because a stalled
		// or overloaded app completes almost nothing while this stays high.
		appInflight: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_app_inflight_requests",
			Help: "Requests per app that passed the edge rate limits and have not completed on this gateway.",
		}, []string{"app"}),
		smokeChallenge: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_smoke_challenge_total",
			Help: "Deployment-smoke challenges received over pg_notify, labelled by outcome (stored, rejected).",
		}, []string{"outcome"}),
		smokeValidation: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_smoke_validation_total",
			Help: "Deployment-smoke bypass authorizations, labelled by outcome (match, missing_token, no_challenge, expired, token_mismatch). Anything but match means the health path is edge-answered and the smoke sees an empty X-Faas-Deployment-Id.",
		}, []string{"outcome"}),
		versionAffinityKeys: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_version_affinity_key_total",
			Help: "Rollout version-affinity headers observed by the gateway, labelled by request surface and bounded parse outcome (missing, valid, invalid).",
		}, []string{"surface", "outcome"}),
		notificationPayloadRejected: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_notification_payload_rejected_total",
			Help: "Count of malformed cross-process notification payloads rejected by the gateway cache invalidator.",
		}, []string{"channel", "consumer"}),
		logDrainDropped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_log_drain_dropped_total",
			Help: "Runtime log records dropped because a customer log-drain queue was full or stopped, labelled by app and kind.",
		}, []string{"app", "kind"}),
		logDrainDelivered: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_log_drain_delivered_total",
			Help: "Runtime log records delivered to customer log-drain endpoints.",
		}, []string{"app", "kind"}),
		logDrainFailed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_log_drain_failed_total",
			Help: "Runtime log records that exhausted delivery attempts for customer log-drain endpoints.",
		}, []string{"app", "kind"}),
		logDrainActive: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_active",
			Help: "Whether a configured customer log-drain worker is active.",
		}, []string{"app", "kind"}),
		logDrainQueueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_queue_depth",
			Help: "Number of runtime log records waiting in a customer log-drain delivery queue.",
		}, []string{"app", "kind"}),
		logDrainQueueCapacity: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_queue_capacity",
			Help: "Configured capacity of a customer log-drain delivery queue.",
		}, []string{"app", "kind"}),
		logDrainPendingRecords: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_pending_records",
			Help: "Records waiting in the durable customer log-drain outbox.",
		}, []string{"app", "kind"}),
		logDrainPendingBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_pending_bytes",
			Help: "Bytes waiting in the durable customer log-drain outbox.",
		}, []string{"app", "kind"}),
		logDrainPendingCapacity: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_pending_bytes_capacity",
			Help: "Configured byte capacity of the durable customer log-drain outbox.",
		}, []string{"app", "kind"}),
		logDrainDeadLetters: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_dead_letter_total",
			Help: "Records retained in the bounded customer log-drain dead-letter file.",
		}, []string{"app", "kind"}),
		logDrainOldestPending: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_oldest_pending_timestamp_seconds",
			Help: "Unix timestamp of the oldest record waiting in the durable customer log-drain outbox.",
		}, []string{"app", "kind"}),
		logDrainDeliveryLatency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_log_drain_delivery_latency_seconds",
			Help:    "End-to-end seconds from enqueue to successful customer log-drain delivery.",
			Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60},
		}, []string{"app", "kind"}),
		logDrainRetries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_log_drain_retries_total",
			Help: "Retry attempts made for customer log-drain delivery.",
		}, []string{"app", "kind"}),
		logDrainStreamReconnects: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_log_drain_stream_reconnects_total",
			Help: "Customer log-drain source stream reconnects after an established stream ends.",
		}, []string{"app", "kind"}),
		logDrainGaps: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_log_drain_gaps_total",
			Help: "Runtime log ring gaps observed while feeding customer log drains.",
		}, []string{"app", "kind"}),
		logDrainLastSuccess: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_last_success_timestamp_seconds",
			Help: "Unix timestamp of the most recent successful customer log-drain delivery.",
		}, []string{"app", "kind"}),
		logDrainLastFailure: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_log_drain_last_failure_timestamp_seconds",
			Help: "Unix timestamp of the most recent terminal customer log-drain delivery failure.",
		}, []string{"app", "kind"}),
		requestIDJournalEvicted: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_request_id_journal_evicted_total",
			Help: "Node-local request-ID journal records removed to fit the per-node disk budget before their retention ended (ADR-20261101085552). Their request IDs no longer resolve.",
		}),
		requestTelemetryDropped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_request_telemetry_dropped_total",
			Help: "Original requests represented by telemetry rows dropped after publisher retries or an unavailable apid client.",
		}),
		requestTelemetryPlatformDropped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_request_telemetry_platform_dropped_total",
			Help: "The part of gateway_request_telemetry_dropped_total the platform lost (delivery gave up, a full backlog, the shutdown deadline), excluding rows apid refused for their app (an ingest quota, a row it will never accept).",
		}),
		requestTelemetryShipped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_request_telemetry_shipped_total",
			Help: "Original requests represented by telemetry rows successfully handed to apid.",
		}),
		requestTelemetryRecorded: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_request_telemetry_recorded_total",
			Help: "Requests the gateway handed to its request telemetry recorder, one row each. With apid_request_telemetry_received_requests_total and the drop counters it accounts for every recorded request; unlabelled and process-long, so increase() over it is exact, unlike over gateway_requests_total's per-app series.",
		}),
		requestTelemetryUnrecorded: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_request_telemetry_unrecorded_total",
			Help: "Requests counted in gateway_requests_total for an app that recorded no telemetry row: a public request without its account or app ID, or a service call too incomplete to record. Expected to stay at zero.",
		}),
		requestAnalyticsRollups: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_request_analytics_rollup_requests_total",
			Help: "Requests in gateway analytics rollup batches, by outcome: shipped (apid acknowledged the batch) or lost (the batch was given up).",
		}, []string{"outcome"}),
		instanceRouteMinutesDropped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_instance_route_minutes_dropped_total",
			Help: "Per-instance route minutes (route resource peaks) dropped because the buffer was full or apid did not take the batch.",
		}),
		requestTelemetryOverwritten: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_request_telemetry_overwritten_total",
			Help: "Telemetry rows evicted from the gateway ring because it was full before the publisher drained them.",
		}),
		requestIDJournalWrites: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_request_id_journal_write_total",
			Help: "Exact public request-ID journal records by outcome; result is recorded, rejected (apid refused the record), failed, or dropped (the asynchronous queue was full, ADR-634).",
		}, []string{"result"}),
		requestIDJournalWriteTime: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gateway_request_id_journal_write_duration_seconds",
			Help:    "Time spent writing one batch of exact public request-ID mappings to apid (asynchronous since ADR-634, batched since ADR-1521).",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2},
		}),
		usageOutboxPending:    prometheus.NewGauge(prometheus.GaugeOpts{Name: "gateway_consumer_usage_outbox_pending_records", Help: "Unacknowledged financial usage events on local disk."}),
		usageOutboxBytes:      prometheus.NewGauge(prometheus.GaugeOpts{Name: "gateway_consumer_usage_outbox_pending_bytes", Help: "Unacknowledged financial usage bytes on local disk."}),
		usageOutboxFailures:   prometheus.NewCounter(prometheus.CounterOpts{Name: "gateway_consumer_usage_outbox_failures_total", Help: "Financial usage events that could not be appended to the durable outbox."}),
		usageCommitAborts:     prometheus.NewCounter(prometheus.CounterOpts{Name: "gateway_usage_commit_aborts_total", Help: "Billable responses withheld because their usage could not be made durable (ADR-1505)."}),
		usageDelivered:        prometheus.NewCounter(prometheus.CounterOpts{Name: "gateway_consumer_usage_delivered_total", Help: "Financial usage events acknowledged by apid."}),
		usageDeliveryFailures: prometheus.NewCounter(prometheus.CounterOpts{Name: "gateway_consumer_usage_delivery_failures_total", Help: "Failed financial usage delivery attempts retained for replay."}),
		usageQuarantined:      prometheus.NewCounter(prometheus.CounterOpts{Name: "gateway_consumer_usage_quarantined_total", Help: "Financial usage events apid permanently rejected, moved to the outbox quarantine file."}),
		// ADR-089 PR 3 — kind=route substitution outcomes.
		// Pre-instantiated below so the §12 panel surfaces from
		// first scrape; PR 4-7 add (kind=rewrite, ...), (kind=jwt, ...).
		edgeRuleMatch: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_rule_match_total",
			Help: "Edge-rule matcher outcomes, labelled by kind and outcome (match|miss|blocked). ADR-089 PR 3.",
		}, []string{"kind", "outcome"}),
		edgeRuleLoadedGeneration: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_edge_rule_loaded_generation",
			Help: "Latest durable edge-rule policy generation acknowledged by this gateway.",
		}),
		edgeRuleConvergingHosts: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_edge_rule_converging_hosts",
			Help: "Hostnames with a prepared edge-rule change this gateway has not applied yet.",
		}),
		edgeRuleGenerationLag: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_edge_rule_generation_lag",
			Help: "Difference between the newest prepared edge-rule generation and the last applied generation on this gateway.",
		}),
		edgeRuleListenerHeartbeat: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_edge_rule_listener_heartbeat_timestamp_seconds",
			Help: "Unix time this gateway last stamped its edge-rule listener heartbeat; apid leaves a gateway out of rule changes once the stamp is 30 s old. Zero on a gateway without a node name.",
		}),
		// ADR-091 hardening PR-A — apply-path counter (distinct from
		// match). A rule can match the matcher but fail at apply time
		// (e.g. JWKS lookup returns ErrJWKSNotRegistered, or an IP
		// rule's CIDR list is empty after redaction). The {kind, result}
		// partition powers the §12 dashboard chip "edge rule apply rate".
		edgeRuleApply: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_rule_apply_total",
			Help: "Edge-rule apply-path outcomes (success|error), labelled by kind. ADR-091 hardening PR-A.",
		}, []string{"kind", "result"}),
		publicAuthConfigErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_public_auth_config_errors_total",
			Help: "Requests rejected because an app public-auth mode is empty or unknown, labelled by a closed reason set.",
		}, []string{"reason"}),
		// Issue #975 #3 / Mega-Foundation #979-a — kind=validate body
		// mismatches, labelled by {mode, reason}. The schema-side
		// counter is the (app, rule_id) tuple from rule load. Tagged
		// closed sets, so cardinality is bounded by mode × reason =
		// 4 × 6 = 24 (mode includes `other` as the coerce-on-unknown
		// bucket; reason is closed at 6).
		retryAttempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_retry_attempts_total",
			Help: "Request attempts observed by the ADR-201 §1 retry loop, labelled by outcome ∈ {original_ok, original_failed, replay_ok, replay_failed}. A non-zero replay_ok rate is the feature working: transport failures converted into successful responses by a healthy sibling. A rising replay_failed rate means siblings are failing too — a fleet problem rather than one dead instance.",
		}, []string{"outcome"}),
		retryExhausted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_retry_exhausted_total",
			Help: "Times the ADR-201 §1 retry loop declined to replay, labelled by the safety rule that stopped it (response_committed|non_idempotent_method|missing_idempotency_key|no_healthy_sibling|insufficient_budget|aggregate_budget|max_attempts|body_not_replayable). Lets an operator tell \"we chose not to retry\" from \"we tried and ran out\": a high missing_idempotency_key rate means opted-in POST/PATCH callers are missing their replay key; aggregate_budget means the app-wide retry allowance prevented an outage from multiplying traffic. A SUCCESSFUL attempt increments nothing here — that is the normal path and counting it would drown the signal.",
		}, []string{"reason"}),
		retryBudgetShared: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_retry_budget_shared",
			Help: "Whether this gateway uses the shared retry budget (1) or a process-local budget (0).",
		}),
		rateLimitShared: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_rate_limit_shared",
			Help: "Whether app/account/rule rate admission uses a shared authoritative backend (1) or explicit local counters (0).",
		}),
		retryBudgetBackendInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_retry_budget_backend_info",
			Help: "Shared retry-budget endpoint identity, hashed without credentials.",
		}, []string{"backend_id"}),
		retryBudgetBackend: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_retry_budget_backend_operations_total",
			Help: "Shared retry-budget operations by observe/admit and ok/allowed/denied/error. A backend error denies retry admission.",
		}, []string{"operation", "result"}),
		circuitTransitions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_circuit_transitions_total",
			Help: "ADR-201 §2 instance-breaker state changes, labelled by {from, to}. A sustained closed->open rate is instance churn; a repeating open->half_open->open cycle that never reaches half_open->closed means the target is persistently dead and the exponential backoff is doing its job.",
		}, []string{"from", "to"}),
		circuitOpenTargets: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_circuit_open_targets",
			Help: "Count of instance circuits currently open for an app (ADR-201 §2). A COUNT rather than a per-instance state gauge on purpose: instance IDs churn on every wake, so an {app_id, instance_id} series set would grow for the daemon's lifetime.",
		}, []string{"app_id"}),
		edgeRuleValidateFailures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_rule_validate_failures_total",
			Help: "Edge-rule kind=validate body mismatches, labelled by validate_mode (observe|warn|block|other) and reason (required_missing|type_mismatch|additional_properties_not_allowed|enum_violation|format_violation|other). The counter increments in every mode; the reject decision is independent. `other` is the coerce bucket for unknown inputs. Issue #975 #3 / Mega-Foundation #979-a. DEPRECATED (ADR-128 §5): use gateway_validate_failures_total instead.",
		}, []string{"mode", "reason"}),
		// validateFailures (ADR-128 §5 / issue #975 #3) — the
		// spec-named replacement for edgeRuleValidateFailures
		// above. Same {mode, reason} closed vocab; the new
		// labels are {app_id, rule_id} so operators can localize
		// failures to a specific rule on a specific app. The
		// rule_id axis is bounded by ruleLabelSet
		// (pkg/gateway/rule_label_set.go) — 256 distinct rule IDs
		// per app, overflow collapses to "__other__".
		validateFailures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_validate_failures_total",
			Help: "Edge-rule kind=validate body mismatches, labelled by app_id (unbounded but addressable via PromQL `app_id=...`), rule_id (bounded per-app by ruleLabelSet; overflow → \"__other__\"), mode (observe|warn|block|other) and reason (required_missing|type_mismatch|additional_properties_not_allowed|enum_violation|format_violation|other). The counter increments in every mode — the reject decision is independent of the count. `other` is the coerce-on-unknown bucket. Replaces gateway_edge_rule_validate_failures_total per ADR-128 §5. Issue #975 #3 / Mega-Foundation #979-a.",
		}, []string{"app_id", "rule_id", "mode", "reason"}),
		// ruleLabelSet admission (ADR-128 §D3) — see
		// pkg/gateway/rule_label_set.go for the contract.
		ruleLabels: newRuleLabelSet(),
		// ADR-104 (issue #881 Phase 3) — per-consumer throttle
		// decisions, distinct from the per-rule edgeRuleApply path.
		// `kind` ∈ {none, api_key, consumer_id, jwt_subject, jwt_claim, country, ip} tracks the
		// KeyBy dimension; `outcome` ∈ {admit, throttle, anonymous}
		// tracks the per-consumer admit/deny split. The anonymous
		// outcome covers anonymous traffic on a per-consumer rule —
		// the limiter passes through to the per-rule bucket, but the
		// dashboard surfaces this so an operator can see when an
		// authn-gated app is seeing unauthenticated traffic on a
		// per-consumer rule (which is a misconfiguration).
		routeConsumerThrottleDecisions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "route_consumer_throttle_decisions_total",
			Help: "Dimensional throttle decisions, labelled by KeyBy kind (none|api_key|consumer_id|jwt_subject|jwt_claim|country|ip) and outcome (admit|throttle|anonymous). ADR-104, issue #881 Phase 3.",
		}, []string{"kind", "outcome"}),
		// ADR-122 §Decision: kind=cache outcome counter.
		responseCache: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_response_cache_total",
			Help: "Edge response-cache outcomes, labelled by outcome (hit|miss|bypass_authed|bypass_uncacheable|stale_while_revalidate_served|stale_if_error_served|store_skipped). hit_rate = hit / (hit + miss). bypass_* and stale_* outcomes are NOT counted in hit_rate. ADR-122.",
		}, []string{"outcome"}),
		responseCacheByApp: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_response_cache_app_total",
			Help: "Per-app edge response-cache outcomes, labelled by app and outcome (hit|miss|bypass_authed|bypass_uncacheable|stale_while_revalidate_served|stale_if_error_served|store_skipped). hit_rate = hit / (hit + miss). ADR-122 customer analytics.",
		}, []string{"app", "outcome"}),
		responseCacheCutover: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_response_cache_cutover_total",
			Help: "Eligible GET responses, fresh hits, request-triggered wakes, and after-wake origin GETs by production cache rule and deployment.",
		}, []string{"app", "deployment", "host", "rule", "outcome"}),
		responseCacheLastFreshHit: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_response_cache_last_fresh_hit_timestamp_seconds",
			Help: "Timestamp of the latest fresh production cache hit by app, deployment, host and rule.",
		}, []string{"app", "deployment", "host", "rule"}),
		responseCacheRuleActivity: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_response_cache_rule_activity_total",
			Help: "Observed response-cache activity by app, matched rule and outcome.",
		}, []string{"app", "rule", "outcome", "cache_activity_generation"}),
		responseCacheRuleActivityCreated: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_response_cache_rule_activity_created_timestamp_seconds",
			Help: "Creation time of this gateway's cache activity counters by app and rule.",
		}, []string{"app", "rule", "cache_activity_generation"}),
		responseCacheRefresh: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_response_cache_refresh_total",
			Help: "Background response cache refresh events by app and outcome (origin_request, wake, deferred).",
		}, []string{"app", "outcome"}),
		responseCacheWakesAvoided: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_response_cache_wakes_avoided_total",
			Help: "Cache hits that genuinely displaced a cold boot (HealthyCount == 0 at hit time). Per-app; saved-cost surface. ADR-122.",
		}, []string{"app"}),
		cacheStaleWhileWaking: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_cache_stale_while_waking_total",
			Help: "Stale kind=cache responses served while an app wake is in progress, labelled by app.",
		}, []string{"app"}),
		responseCacheBytes: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_response_cache_bytes",
			Help: "In-process kind=cache store occupancy in bytes. ADR-122.",
		}),
		responseCacheEntries: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_response_cache_entries",
			Help: "In-process kind=cache store entry count. ADR-122.",
		}),
		edgeAnswered: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_answered_total",
			Help: "Gateway responses served without waking an app, labelled by edge answer kind (favicon|robots|head). Issue #1398 M1.",
		}, []string{"kind"}),
		corsPreflightEdge: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_cors_preflight_edge_total",
			Help: "CORS preflight responses completed at the gateway without waking an app, labelled by app. Issue #1398 M4.",
		}, []string{"app"}),
		healthEdgeAnswered: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_health_edge_answered_total",
			Help: "Health probes answered from the gateway without waking an app, labelled by app and outcome (healthy|unhealthy). Issue #1398 M2.",
		}, []string{"app", "outcome"}),
		// ADR-124 / issue #72 / PR-A3 — mirror dispatch surface.
		// rule_id cardinality is bounded by Limits.MirrorTargetsPerApp
		// (≤ 3 per app) so the (app_id, rule_id) pair is closed;
		// the `result` label is the closed vocabulary the dispatch
		// goroutine writes (ok, mirror_5xx, status_diff, body_diff,
		// cap_at_max, sched_error, slot_store_error,
		// mirror_roundtrip_error, build_request_error). See pkg/gateway/mirror_dispatch.go
		// for the call sites.
		mirrorDispatched: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_mirror_dispatched_total",
			Help: "Per-mirror-invocation outcome counter. Closed `result` vocabulary: ok | mirror_5xx | status_diff | body_diff | cap_at_max | sched_error | slot_store_error | mirror_roundtrip_error | build_request_error. ADR-124 / issue #72 PR-A3.",
		}, []string{"app_id", "rule_id", "result"}),
		mirrorLatency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_mirror_latency_seconds",
			Help:    "Per-mirror-invocation round-trip duration. Buckets span 5ms–10s; MirrorMaxLifetimeSeconds (5s) is the budget ceiling. ADR-124 / issue #72 PR-A3.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}, []string{"app_id", "rule_id"}),
		mirrorBodyDiff: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_mirror_body_diff_total",
			Help: "Per-mirror-invocation body-drift counter — incremented when sha256(mirror_body) != sha256(source_body). Powers the §12 mirror drift-rate alert. ADR-124 / issue #72 PR-A3.",
		}, []string{"app_id", "rule_id"}),
		// ADR-091 hardening PR-A — compile-time errors caught by
		// cmd/gatewayd-internal/edge_rules.go::warnPathGlobErrs. A
		// non-zero value here means a rule shipped broken and was
		// silently dropped by the loader; the dashboard chip surfaces
		// it even when the loader's WARN log is drowned in noise.
		edgeRuleCompileError: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_rule_compile_error_total",
			Help: "Edge-rule compile-time errors caught by the cmd-side loader, labelled by kind. ADR-091 hardening PR-A.",
		}, []string{"kind"}),
		edgeRuleLoad: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_rule_load_total",
			Help: "Reads of a host's edge-rule set from Postgres, by outcome: loaded, last_known (read failed, the last compiled set is served) or failed (read failed with nothing to serve; the host's requests get 503). ADR-091 amendment 2026-10-26.",
		}, []string{"outcome"}),
		// Issue #995 Phase 4 / ADR-121 — envelope-cap warn
		// counter for the response body (used by both the buffered
		// and streaming capWriter paths).
		responseBodyWarnTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_response_body_warn_total",
			Help: "Count of response bodies that approached or exceeded the per-plan MaxResponseBodyBytes cap, labelled by app_id and bucket (near_threshold|exceeded).",
		}, []string{"app_id", "bucket"}),
		// ADR-119 — apps.public_auth_mode='internal_only' ingress
		// verification outcomes. Closed outcome set; the pre-
		// instantiation below surfaces every tuple from first
		// scrape so the §12 dashboard chip "internal auth match
		// rate" starts at zero (not absent). Bounded to 3 series,
		// well below the 50-counter budget.
		internalAuthMatch: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_internal_auth_match_total",
			Help: "apps.public_auth_mode='internal_only' ingress verification outcomes (matched|blocked), labelled by outcome. ADR-119.",
		}, []string{"outcome"}),
		// ADR-091 amendment — coarse-gate apps.maintenance_mode
		// short-circuit counter. Distinct from edgeRule* family
		// because the coarse gate is per-app, not per-rule. Plan
		// label is the closed Free|Hobby|Pro|Scale set, pre-
		// instantiated at boot below.
		appMaintenance: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_app_maintenance_total",
			Help: "Apps.maintenance_mode coarse-gate short-circuits, labelled by plan. ADR-091 amendment / §4.1.2.0.",
		}, []string{"plan"}),
		// ADR-093 / issue #273 follow-up: per-route observability
		// counters. The `route` label is admitted through the
		// per-app routeLabelSet (cap = 50 + __route_other__
		// overflow). The constructor does NOT pre-instantiate
		// every (app, route, code) combo because the route label
		// is unbounded — the routeLabelSet is the cap. The
		// closed (plan, code) set is pre-instantiated below
		// under the empty placeholder so the §12 dashboard panel
		// for opt-in apps surfaces from the first scrape.
		//
		// The metric names carry the `_by_route` suffix to keep
		// them disjoint from the pre-existing {app, plan, code}
		// `gateway_requests_total` series — Prometheus rejects two
		// CounterVecs with the same name but different label sets
		// at registration time. Dashboards consuming
		// `gateway_requests_by_route_total` etc. read the opt-in
		// apps' per-route rows; the existing fleet-level
		// `gateway_requests_total{app, plan, code}` is unchanged.
		requestsByRoute: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_requests_by_route_total",
			Help: "Per-route counter (ADR-093). Adds {route} as a 4th label when the app has apps.route_metrics_enabled=true; the per-app ADR-042 view is the same series with route omitted. route is method + raw path (pre-rewrite); admit() collapses wildcard-path overflow into the reserved __route_other__ bucket (cap = 50 per app).",
		}, []string{"app", "plan", "route", "code"}),
		durationByRoute: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "gateway_request_duration_by_route_seconds",
			Help: "Per-route duration histogram (ADR-093). Adds {route} as a 3rd label when the app has apps.route_metrics_enabled=true; the per-app ADR-042 view is the same histogram with route omitted. The closed `class` set is pre-instantiated per app per admitted route via PreInstantiateAppRoute.",
			Buckets: []float64{
				0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10,
			},
		}, []string{"app", "route", "class"}),
		failuresByRoute: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_request_failures_by_route_total",
			Help: "Per-route failures counter (ADR-093). Increments on status ≥ 400; the dashboard computes error_rate_pct directly from the ratio to gateway_requests_total. Same route admission as gateway_requests_by_route_total above.",
		}, []string{"app", "plan", "route", "code"}),
		guestDNSDuration: newGuestDNSDuration(),
		wakeLatency: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "gateway_wake_latency_seconds",
			Help: "End-to-end latency from request received to first upstream byte, one sample per admitted wake (the request that admitted it). Requests that joined a wake in flight are in gateway_wake_request_latency_seconds.",
			// Buckets target the §12 SLO: p50 ≤ 0.35 s, p95 ≤ 0.8 s, page > 1.5 s.
			Buckets: wakeLatencyBuckets(),
		}),
		wakeRequestLatency: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "gateway_wake_request_latency_seconds",
			Help: "Latency from request received to first upstream byte for every request that waited on a wake, including requests that joined another request's wake: what callers see during a wake. gateway_wake_latency_seconds keeps one sample per admitted wake for the §12 SLO.",
			// The SLO histogram's buckets, so the two overlay on one panel.
			Buckets: wakeLatencyBuckets(),
		}),
		platformWakeExcluded: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_platform_wake_excluded_total",
			Help: "Admitted wakes kept out of gateway_platform_wake_latency_seconds because the app or the deploy pipeline set their latency. reason=startup_oom: the kernel killed an app process for memory while the wake booted it (vmmd WakeResponse.startup_oom). reason=deployment_smoke: a deployment smoke verification, which waits for its candidate's first-boot snapshot. reason=snapshot_grace: a cold boot within the first minute after its deployment's snapshot on that node stopped being usable, while the platform makes it again (schedd WakeResponse.snapshot_grace). reason=first_byte_unstamped: the first upstream byte was never stamped (the proxy failed before response headers), so the wake has no platform interval (ADR-20261219122834). The app's own wake latency still records the wake.",
		}, []string{"reason"}),
		platformWakeOverTarget: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_platform_wake_over_target_total",
			Help: "Wakes gateway_platform_wake_latency_seconds recorded above the status page's wake p95 target (350 ms), per app. The status page degrades App execution on a wake p95 breach only when these came from apps of two or more accounts in its 30-minute window (ADR-20261219122834). Series exist only for apps that had such a wake on this gateway.",
		}, []string{"app"}),
		platformWakeLatency: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gateway_platform_wake_latency_seconds",
			Help:    "Platform-only wake latency from gateway capacity-admission start to first upstream byte. Excludes pre-admission routing/auth, CDN, Internet, and client latency, wakes whose app ran out of memory while booting, deployment smoke verifications, cold boots in the first minute after a snapshot stopped being usable, and wakes whose first upstream byte was never stamped (all counted in gateway_platform_wake_excluded_total). Public-beta SSD gate: p95 < 0.35 seconds.",
			Buckets: platformWakeLatencyBuckets(),
		}),
		// PR #4 / ADR-092 §3.5. Same bucket layout as wakeLatency
		// — same distribution, same SLO targets — just labelled
		// by node_id so the per-node p95/p99 surfaces. Do NOT
		// change the existing unlabeled histogram's buckets
		// without re-running the §12 fleet p95 calibration; the
		// new histogram is opt-in and not part of any SLO.
		appWakeLatency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_app_wake_latency_seconds",
			Help:    "Wake latency of cold boots per app: gateway_wake_latency_seconds labelled by app. Series exist only for apps that woke on this gateway.",
			Buckets: wakeLatencyBuckets(),
		}, []string{"app"}),
		wakeLatencyByNode: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_wake_latency_seconds_by_node",
			Help:    "Per-node wake latency (operator-side only; the unlabeled gateway_wake_latency_seconds remains the §12 fleet p95 source). ADR-092 §3.5. node_id is the compute_nodes.id UUID; the obs handler resolves id to name via ListComputeNodes.",
			Buckets: wakeLatencyBuckets(),
		}, []string{"node_id"}),
		// Spec §12 row "wake queue wait p95". Observed by WakeGate.Wait
		// on every caller that joins a single-flight coalescing wake. The
		// leader (the request that actually triggers the wake) reads near
		// zero; followers (peer requests parked while the leader's restore
		// runs) read close to the restore latency.
		//
		// Buckets skew toward the wake-completion window (50ms..2s) so
		// the histogram exposes the p50/p95 cleanly; the long tail
		// (5s, 10s) catches pathological stalls where the gate's 30s TTL
		// is approaching.
		wakeQueueWait: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "gateway_wake_queue_wait_seconds",
			Help: "Time spent in the per-app wake queue (single-flight coalescing) before the request was released to upstream. Spec §12 row 'wake queue wait p95'.",
			Buckets: []float64{
				0.005, 0.01, 0.025, 0.05, 0.1, 0.2, 0.35, 0.5, 1.0, 2.0, 5.0, 10.0, 30.0,
			},
		}),
		// ADR-098 C11: phase-decomposed wake telemetry. Sibling of
		// wakeLatency (gateway_wake_latency_seconds). The aggregate
		// histogram stays byte-identical to pre-C11 buckets — that
		// series is the §12 SLO source-of-truth (p50 ≤ 0.35 s,
		// p95 ≤ 0.8 s). This vector adds the recovery dimension
		// when a regression fires. The request-side phases split scheduler
		// resolution/wake, target publication, dispatch, and the proxy hop.
		// Phases are
		// labelled by the emit site, not the boundary, so a stalled
		// coordinator shows up as coordinator_wait tail, not as a
		// generic wake latency regression.
		//
		// Pre-instantiated below with the closed phase set so the
		// §12 panel surfaces zero on an idle gateway.
		wakePhaseDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "gateway_wake_phase_duration_seconds",
			Help: "Phase-decomposed wake latency (ADR-098 C11). Each phase is observed once per request at the boundary it measures. The aggregate gateway_wake_latency_seconds is unchanged.",
			// Same bucket envelope as wakeLatency so the dashboards
			// can compare phase histograms to the aggregate without
			// re-bucketing.
			Buckets: wakeLatencyBuckets(),
		}, []string{"phase"}),
		queueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_queue_depth",
			Help: "Current number of waiters per app's wake queue (sampled). account_id label is admitted via accountLabelSet (cap=10k, overflow=__other__) — see SetQueueDepth.",
		}, []string{"app", "account_id"}),
		wakeQueueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_wake_queue_depth",
			Help: "Current number of waiters per app cold-wake queue, labelled by app and plan.",
		}, []string{"app", "plan"}),
		wakeAdmissionQueueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_wake_admission_queue_depth",
			Help: "Distinct app leaders waiting for a gateway-wide cold-wake admission slot, labelled by plan. This is intentionally not labelled by app ID to keep cardinality bounded.",
		}, []string{"plan"}),
		wakeAdmissionTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_wake_admission_total",
			Help: "Gateway cold-wake admission outcomes, labelled by plan and outcome (admitted|app_queue_full|gateway_queue_full|queue_timeout|canceled|error).",
		}, []string{"plan", "outcome"}),
		wakeAdmissionWait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_wake_admission_wait_seconds",
			Help:    "Time spent waiting for a gateway-wide cold-wake admission slot, labelled by plan.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30},
		}, []string{"plan"}),
		wakeAdmissionPreemptTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_wake_admission_preempt_total",
			Help: "Lower-tier cold-wake leaders bypassed by a higher-tier leader entering the bounded admission queue.",
		}, []string{"from_plan", "to_plan"}),
		concurrencyThrottled: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_concurrency_throttled_total",
			Help: "Requests rejected or delayed by an app concurrency boundary, labelled by app and overflow mode.",
		}, []string{"app", "mode"}),
		trafficFenceOff: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_traffic_revocation_fence_off_total",
			Help: "Requests served without the ADR-570 revocation fence because the traffic_revocation_fence kill switch is off, labelled by traffic path.",
		}, []string{"path"}),
		trafficRefusals: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_traffic_refusals_total",
			Help: "Requests the traffic controls refused or timed out (ADR-570), labelled by traffic path and refusal reason.",
		}, []string{"path", "reason"}),
		concurrencyQueueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_concurrency_queue_depth",
			Help: "Requests currently waiting for warm instance capacity on this gateway replica, labelled by app and plan.",
		}, []string{"app", "plan"}),
		concurrencyQueueWait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_concurrency_queue_wait_seconds",
			Help:    "Time spent waiting for warm instance capacity, labelled by app, plan, and outcome.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 120},
		}, []string{"app", "plan", "outcome"}),
		// ADR-098 C7: closed-set reasons pre-instantiated so the
		// §12 dashboard chip "leader bootstrap aborts" surfaces
		// zero rows from boot. Adding a new reason is a code +
		// dashboard change.
		leaderBootstrapAborts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_leader_bootstrap_aborts_total",
			Help: "Detached leader goroutine aborts on the bootstrap cap, labelled by reason (queue_empty_no_instance|ttl_expired|app_deleted). ADR-098 C7.",
		}, []string{"reason"}),
		rateLimited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_rate_limited_total",
			Help: "Requests rejected by the per-app rate limiter.",
		}, []string{"app", "plan"}),
		preAuthRateLimited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_pre_auth_rate_limit_total",
			Help: "Pre-auth source limit decisions by app and outcome, including shadow blocks and central fallback.",
		}, []string{"app", "outcome"}),
		edgeRejections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_rejections_total",
			Help: "Requests answered by an edge gate before wake, by app, gate kind (jwt|ip_allowlist|internal_only|ip|geo|limit|body_limit|throttle|waf|policy_unavailable) and status (401|403|413|429|503|other). Pre-auth and kind=validate decisions have their own per-app counters.",
		}, []string{"app", "kind", "status"}),
		wafInspections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_waf_inspections_total",
			Help: "kind=waf requests by app and outcome (clean|detected|sampled_out|dropped|error). Off-path samples (ADR-831): no outcome here blocks a request; in-path verdicts are gateway_waf_inline_checks_total.",
		}, []string{"app", "outcome"}),
		wafDetections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_waf_detections_total",
			Help: "kind=waf detections by app and OWASP CRS attack category (sqli|xss|rce|lfi|rfi|ssrf|ssti|php|java|generic|protocol|multipart|scanner|session_fixation|other). One detection may count several categories.",
		}, []string{"app", "category"}),
		wafRuleMatches: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_waf_rule_matches_total",
			Help: "OWASP CRS rules that scored in a kind=waf detection, by app and rule_id, for tuning exclude_rule_ids. rule_id is bounded to CRS detection rules (911000-948999) in the vendored rule set; excluded rules and clean requests are not counted.",
		}, []string{"app", "rule_id"}),
		wafEmergencyChecks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_waf_emergency_checks_total",
			Help: "In-path WAF emergency rule checks (ADR-20261202210153), by outcome (clean|matched|skipped|refused|error). skipped means the app's emergency check budget, the client network's share of it or the node's emergency check slots were exhausted and the request passed unchecked; refused that the client network was over its share while a block rule applied, so the request got 429 (amendment 4); gateway_waf_emergency_skips_total says which.",
		}, []string{"outcome"}),
		wafEmergencySkips: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_waf_emergency_skips_total",
			Help: "Skipped in-path WAF emergency rule checks (outcome=\"skipped\" or \"refused\" in gateway_waf_emergency_checks_total) by app and reason: budget (the app used its emergency check budget, as under a flood from many networks), network_budget (the client's /24 or IPv6 /48 used its share of it; refused with 429 while a block rule applies), busy (every emergency check slot on the node stayed busy through the slot wait, a capacity shortfall) or account_share (the app's account held its share of the slots while others waited).",
		}, []string{"app", "reason"}),
		wafEmergencySpare: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_waf_emergency_spare_checks_total",
			Help: "In-path WAF emergency rule checks that ran on the gateway's spare budget because the app had spent its own, by app (ADR-20261202210153 amendment 8). The spare is shared by every app on the gateway process: one app's flood spending it makes other apps' checks past their budget skip (budget).",
		}, []string{"app"}),
		wafEmergencyMatches: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_waf_emergency_matches_total",
			Help: "Requests a WAF emergency rule matched, by app, rule (GM-NNNN) and action (observed|blocked); a rule the app excluded is not checked.",
		}, []string{"app", "rule", "action"}),
		wafEmergencySeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gateway_waf_emergency_check_seconds",
			Help:    "Time to check one request in-path against the active WAF emergency rules, including any wait for a check slot; added to that request's latency. Only checks that ran are observed: a skipped check's wait is not.",
			Buckets: []float64{0.0001, 0.00025, 0.0005, 0.001, 0.0015, 0.002, 0.003, 0.005, 0.01, 0.025},
		}),
		wafInline: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_waf_inline_checks_total",
			Help: "In-path header/URI checks for kind=waf warn and block rules (ADR-831 amendment 4), by app and outcome (clean|warned|blocked|skipped|error). skipped means the app's inline budget or the node's check slots were exhausted and the request passed unchecked.",
		}, []string{"app", "outcome"}),
		wafInlineSkips: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_waf_inline_skips_total",
			Help: "Skipped in-path kind=waf checks (outcome=\"skipped\" in gateway_waf_inline_checks_total) by app and reason (ADR-831 amendment 12): budget (the app used its inline budget, as under a flood) or busy (every check slot on the node stayed busy through the slot wait, a capacity shortfall).",
		}, []string{"app", "reason"}),
		edgePenalty: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_penalty_total",
			Help: "Penalty box decisions (ADR-20261022105846), by app and outcome: boxed (a rule's threshold boxed a client), rejected (a boxed client's request refused).",
		}, []string{"app", "outcome"}),
		edgeChallenge: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_challenge_total",
			Help: "kind=challenge decisions (ADR-831 amendment 7), by app and outcome: passed (valid pass), bypassed (verified credential), issued (challenge page served), rejected (403 challenge_required), solved (pass set), invalid (bad solution), expired (solution after the token expired), preflight (CORS preflight answered at the edge, ADR-831 amendment 18).",
		}, []string{"app", "outcome"}),
		aiCrawlerRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_ai_crawler_requests_total",
			Help: "Requests whose User-Agent names an AI crawler (ADR-20261022083601), by app and crawler. Counts the claim, verified or not, before any edge rule acts.",
		}, []string{"app", "crawler"}),
		edgeChallengeRaised: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_challenge_raised_total",
			Help: "kind=challenge pages served at a difficulty raised under attack (ADR-831 amendment 8), by app; a subset of gateway_edge_challenge_total{outcome=\"issued\"}.",
		}, []string{"app"}),
		edgeChallengeKeyInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_edge_challenge_key_info",
			Help: "The key this gateway signs kind=challenge tokens and passes with (ADR-831 amendment 17): key_id names it without revealing it, source is fleet (FAAS_EDGE_CHALLENGE_KEY_FILE) or session (this host's session key). Gateways with different key_id refuse one another's passes.",
		}, []string{"key_id", "source"}),
		edgePenaltyShare: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_penalty_share_total",
			Help: "Penalty box sharing through Postgres (ADR-20261022105846 amendment 1), by op (flush: write this gateway's boxes; sync: read every gateway's; prune) and outcome (ok|error). A failed flush leaves its boxes on this gateway only.",
		}, []string{"op", "outcome"}),
		edgePenaltyShareDropped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_edge_penalty_share_dropped_total",
			Help: "Penalty boxes not shared because the flush queue was full (ADR-20261022105846 amendment 1); they hold on this gateway only.",
		}),
		edgePenaltyShareSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_edge_penalty_share_seconds",
			Help:    "How long a penalty box takes to reach the other gateways (ADR-20261024082000 criterion P2), by stage: queued (made here until written to Postgres) and propagated (written until read by this gateway, on the database clock). The two add up to the time a box takes to hold everywhere.",
			Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 15, 30},
		}, []string{"stage"}),
		edgeAttackMode: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_edge_attack_mode_total",
			Help: "Requests an app's attack mode decided (ADR-20261021220456), by app and outcome: issued (challenge page served), passed (valid pass), bypassed (verified credential), rejected (403 challenge_required to a non-browser request). A subset of gateway_edge_challenge_total.",
		}, []string{"app", "outcome"}),
		wafInlineSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gateway_waf_inline_seconds",
			Help:    "Time to check one request's headers and URI in-path for a kind=waf warn or block rule, including any wait for a check slot (ADR-831 amendment 12); added to that request's latency.",
			Buckets: []float64{0.00025, 0.0005, 0.001, 0.0015, 0.002, 0.003, 0.005, 0.01, 0.025},
		}),
		wafInspectionSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gateway_waf_inspection_seconds",
			Help:    "Worker CPU-bound time to evaluate one kind=waf sample, off the request path.",
			Buckets: []float64{0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25},
		}),
		preAuthPolicyShadow: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_pre_auth_policy_shadow_total",
			Help: "Observe-mode would-block decisions, final response classes, and optional target-failure signals by app and configured policy. Policy labels are bounded by one app policy plus 16 route, 16 failure, and 16 target policies; no source IP, path, or target is a label.",
		}, []string{"app", "policy", "outcome"}),
		rateLimitDegraded: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_ratelimit_degraded_total",
			Help: "Requests refused unverified shared admission because a central consume failed or recently failed (breaker open), labelled by closed scope (app|account|rule|preauth|other).",
		}, []string{"scope"}),
		rateLimitLocalFallback: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_ratelimit_local_fallback_total",
			Help: "Central-mode requests decided by this gateway's own bucket because the shared counter failed within the outage grace (ADR-20261027173012), labelled by closed scope (app|account|rule|other).",
		}, []string{"scope"}),
		rateLimitLeaseRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_ratelimit_lease_requests_total",
			Help: "Central rate-limit lease statements (ADR-1520) by closed scope (app|account|rule|other) and result (granted|partial|empty|failed).",
		}, []string{"scope", "result"}),
		rateLimitLeaseTokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_ratelimit_lease_tokens_total",
			Help: "Central rate-limit tokens by closed scope and outcome (ADR-1520): granted by a lease, spent from one, admitted by the local allowance, over_admitted when a grant could not cover the allowance, expired unspent, or returned to the shared bucket.",
		}, []string{"scope", "outcome"}),
		rateLimitSyncConsults: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_ratelimit_sync_consults_total",
			Help: "Requests that waited for a central rate-limit lease (ADR-1520), by closed scope. Only counters at or near their limit should wait.",
		}, []string{"scope"}),
		// ADR-046 PR-2 producer observability. Counter is
		// registered on the gatewayd-internal-local registry (this
		// daemon scrapes /metrics via the control listener).
		// The cross-daemon pkg/wire.OpsMetrics mirror was
		// removed in the PR-2 review pass — there was no
		// production caller, and dual registries with no
		// cross-daemon consumer is dead counter surface.
		responseBytes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_response_bytes_total",
			Help: "Per-(app, plan) HTTP response body bytes observed by the gateway (ADR-046, ADR-047). Sum of per-flush deltas on the streaming path plus the residual capture; single observation on the buffered path. Total equals the canonical persisted usage_minutes.tx_bytes for the same request. Real-time operator view for §12 anomaly detection.",
		}, []string{"app", "plan"}),
		// PR-B streaming flush counter (ADR-047). One inc per
		// statusRecorder.doFlush call on the streaming path —
		// covers both the periodic (256 KiB / 200 ms) triggers and
		// the residual capture. Multiply by average delta in a
		// scrape window to estimate bytes/flush on the §12
		// dashboard; ratio of stream_flushes_total to requests_total
		// across streaming apps approximates the avg flush count per
		// response. Bounded to (app, plan) like the rest of the
		// gateway counters; the cardinality lives on the streaming
		// app set which is already plan-bounded via pgRouter.
		streamFlushes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_stream_flushes_total",
			Help: "Per-(app, plan) streaming response flushes (ADR-047 PR-B). One increment per statusRecorder.doFlush call on the streaming path: periodic 256 KiB / 200 ms triggers plus the residual capture. Real-time view of streaming activity; ratio to gateway_requests_total for streaming apps estimates avg flush count per response.",
		}, []string{"app", "plan"}),
		// ADR-047 PR-D concurrent-stream gauge. Inc'd in
		// setupStreamingWriter when the streaming path is
		// chosen; Dec'd in the handler's defer after the final
		// flush. The buffered path never touches this gauge
		// (it durates the response into a single Go-time
		// transfer). Pre-instantiated below under the
		// `__other__` placeholder for every closed plan so the
		// §12 dashboard panel surfaces zero-valued series from
		// boot rather than "no data" for a quiet daemon.
		streamActive: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_stream_active",
			Help: "Per-(app, plan) concurrent in-flight streaming responses (ADR-047 PR-D). Inc'd when setupStreamingWriter installs the streaming path; Dec'd in the handler's defer after the final flush. Buffered-path requests are NOT counted. Real-time operator view of streaming concurrency; pairs with gateway_stream_flushes_total to estimate avg flush per response.",
		}, []string{"app", "plan"}),
		// Per-VM request slots (issue #1052 / issue #559). The instance
		// identity is deliberately omitted from the label set: it is a
		// high-churn identifier and the plan aggregate is the stable
		// capacity signal. Per-instance detail remains available from
		// vmmd's existing instance stats stream.
		vmInflightRequests: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_vm_inflight_requests",
			Help: "Current requests occupying gateway per-instance concurrency slots, labelled by plan. A slot spans the complete HTTP bridge lifetime, including streaming and Upgrade requests (issue #1052).",
		}, []string{"plan"}),
		// ADR-040 / issue #292. account_id label has cardinality O(active
		// accounts × 4 plans). Bounded admission lives in
		// accountLabels (account_label_set.go) — real ids over the
		// accountLabelSetCap collapse to "__other__" before they
		// reach this counter so the §12 panel stays bounded past
		// customer-count growth. Pre-instantiation only touches the
		// closed (plan) set under the "__other__" placeholder so the
		// §12 panel surfaces from boot. Real account_id rows appear
		// on first 429 (or via admit() pre-instantiation if a future
		// change wants the closed loop tightened).
		accountRateLimited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_per_account_rate_limited_total",
			Help: "Requests rejected by the per-account rate limiter (ADR-040 / issue #292). Labelled by account_id, plan. account_id=\"__other__\" is the bounded admission overflow placeholder for BOTH the closed (plan) pre-instantiation AND the accountLabelSet overflow (capacity = accountLabelSetCap = 10k). Past the cap the admit() helper collapses every distinct account_id to \"__other__\" so a flood of distinct accounts does not mint unbounded series.",
		}, []string{"account_id", "plan"}),
		// Issue #273 / ADR-042. Per-app full request duration.
		// Buckets resolve both warm (≤100ms) and slow (≥1s) traffic; the
		// ~50ms mark separates the two regimes for an at-a-glance
		// p50/p95 reading.
		requestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_request_duration_seconds",
			Help:    "Per-app full request duration (request received to handler return), labelled by HTTP status class (2xx/3xx/4xx/5xx). Issue #273 / ADR-042.",
			Buckets: requestDurationBuckets,
		}, []string{"app", "class"}),
		requestDurationByDeployment: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_request_duration_by_deployment_seconds",
			Help:    "Per-deployment request duration drill-down with bounded deployment admission (ADR-127).",
			Buckets: requestDurationBuckets,
		}, []string{"app", "class", "deployment"}),
		environmentRequests: newEnvironmentRequestMetrics(),
		// Issue #273 / ADR-042. Renamed outright from gateway_cold_wake_total.
		coldBoot: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_cold_boot_total",
			Help: "Requests that triggered a cold boot for an app. Issue #273 / ADR-042 (renamed from gateway_cold_wake_total).",
		}, []string{"app"}),
		topTenantRPS: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_top_tenant_rps",
			Help: "Top-N 5s request rate per tenant observed at the edge (issue #300). Label key is account_id for parity with apid_top_tenant_rps; the label VALUE at the gateway is the resolved app_id (gatewayd-internal is pre-auth and only sees hostname→app routing). Cardinality bounded at topAccountSetCap (1000) + 1 \"other\" overflow by pkg/wire/topn.go via the cmd/gatewayd-internal/topn.go sampler. The overflow bucket literally named \"other\" matches apid's gauge.",
		}, []string{"account_id"}),
		// ADR-024 H3: initialize to NaN until a certificate is observed.
		// Prometheus retains NaN, but expiry comparisons do not match it.
		// SetTLSCertExpiry preserves negative values for expired certificates.
		tlsCertExpiry: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_tls_cert_expiry_seconds",
			Help: "Smallest remaining lifetime across cached certs on disk (cfg.StorageDir). ADR-024 H3 (closed). Page at ≤14 d; warn at ≤30 d. Gauge is NaN until a certificate is observed; expiry comparisons do not match NaN. A negative value means a cert on disk is already past its NotAfter — the page rule fires regardless.",
		}),
		// ADR-024 H3 follow-up (Finding 2): per-host visibility. Same
		// gauge family as tlsCertExpiry but with hostname + kind
		// labels. Negative = expired. NaN = the host is no longer
		// observed (certmagic removed it; refresher NaN's the gauge
		// so Prometheus drops the series and the alert's < expression
		// returns false for the absent series). hostname="__other__"
		// is the bounded admission overflow for hostname (capacity
		// hostnameLabelSetCap = 10k); kind ∈ {wildcard, ondemand,
		// unknown} — see cert_expiry.go's classifyByIssuerKey for the
		// source-of-truth. kind="unknown" means the issuer key didn't
		// match either the wildcard or the on-demand bucket and is
		// excluded from the per-host page rules so operators don't
		// chase a misclassification.
		tlsCertExpiryByHost: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gateway_tls_cert_expiry_by_host_seconds",
			Help: "Per-host remaining cert lifetime (cfg.StorageDir). ADR-024 H3 follow-up (Finding 2). hostname=\"__other__\" is the bounded admission overflow for the hostname label (capacity hostnameLabelSetCap = 10k); kind ∈ {wildcard, ondemand, unknown}. Negative = expired; NaN = host no longer observed (Prometheus drops the series). Page rules query `hostname!=\"__other__\",kind!=\"unknown\"` so misclassification and overflow do not page.",
		}, []string{"hostname", "kind"}),
		// Walk completeness signal so an operator can page on "the
		// refresher silently failed" rather than waiting for the
		// gauge to drift. result ∈ {complete, partial, empty}.
		// `complete` = full walk succeeded with ≥1 cert;
		// `empty` = full walk succeeded with 0 certs (boot or
		// post-cutover state); `partial` = walk returned an error
		// after partial success OR the root was missing/inaccessible.
		// The page rule increments on result="partial".
		tlsCertExpiryRefresherWalkComplete: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_tls_cert_expiry_refresher_walk_complete_total",
			Help: "Cert-expiry refresher walk-completeness classifier (Finding 2). result ∈ {complete, partial, empty}. Increment once per tick. Page rule fires on increase of result=\"partial\" so a silently-failing refresher pages the operator before certs actually expire.",
		}, []string{"result"}),
		// ADR-024 H3 (closed in PR #345). The reason label set is closed
		// and pre-instantiated below so every reason series surfaces in
		// /metrics from boot. Only `allowlist` is wired today (from the
		// on-demand DecisionFunc); dns01 + token gain their wire-
		// incrementation in the still-open H3.b follow-up. The frozen-
		// zero is the visibility for that follow-up — operators see
		// the panel exist and a stuck-at-zero signals the follow-up
		// is unmerged.
		tlsOnDemandDenied: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_tls_on_demand_denied_total",
			Help: "On-demand cert mint denials, labelled by reason. ADR-024 H3 (closed in PR #345); H3.b is the still-open follow-up. reason=allowlist is incremented from pkg/gateway/tls_wire.go's allowlistToDecisionFunc today. reason=dns01 and reason=token are reserved for the H3.b follow-up that bridges the certmagic ACME-issuer logger through this counter; the series are pre-instantiated at 0 so the dashboard panel surfaces from boot and a missing wire-incrementation is visible as a frozen zero.",
		}, []string{"reason"}),
		// ADR-100 / issue #879 — per-surface cert-remint
		// counter. result ∈ {issued, failed, skipped} (skipped
		// is the "no verified hostnames" / "soft-deleted
		// surface" / "unsupported cert_kind" path that never
		// reaches the CA). kind ∈ {per_host_san,
		// shared_wildcard} (per_host_san is the only kind the
		// v1 issuer mints; shared_wildcard counts surface so
		// the dashboard surfaces the deferred-ADR backlog).
		tenantSurfaceCert: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_tenant_surface_cert_total",
			Help: "Tenant surface cert remint outcomes, labelled by result and kind. ADR-100 / issue #879. result ∈ {issued, failed, skipped}; kind ∈ {per_host_san, shared_wildcard}.",
		}, []string{"result", "kind"}),
		// PR scale-out readiness — wake-locality counter. The closed
		// (outcome) set is pre-instantiated below so the panel surfaces
		// from boot. New outcomes (remote_*) join by widening the
		// pre-instantiation loop; the metric name stays stable.
		wakeLocality: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_wake_locality_total",
			Help: "Wake-outcome classifier used to drive the sticky-vs-shared snapshot-store decision. outcome ∈ {local_snapshot, local_coldboot} today; remote_* outcomes slot in when a second compute node joins. Counting is restricted to admissions that actually brought up an instance — warm requests and at-capacity benign outcomes are not enumerated.",
		}, []string{"outcome"}),
		// PR #470-FU-B (issue #470): the per-wake snapshot-tier
		// counter for the warm-tier dashboard panel. Tier values
		// are {warm, init, cold}; the engine sets tier on the
		// wake outcome (PR #470-FU-A) and the gateway increments
		// here on every wake completion. Bounded cardinality
		// (3 tier values) — the counter is cheap.
		wakeSnapshotTier: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_wake_snapshot_tier_total",
			Help: "Wake outcomes classified by the snapshot tier the engine selected. tier ∈ {warm, init, cold}. The warm-tier bucked rises as the framework-ready signal (PR #470-FU-B) populates the per-instance column and the engine's captureWarmSnapshot (PR #470-FU-A) issues a warm-tier PauseAndSnapshot.",
		}, []string{"tier"}),
		// PR scale-out readiness — liveness gauge for the LISTEN
		// compute_node_changed subscriber. Bumped every
		// `subscriberHeartbeatInterval` (30s) by the goroutine in
		// cmd/gatewayd-internal/nodecache.go.WatchEvictions; the gauge freezes
		// at its last value when the heartbeat goroutine ends
		// (ctx cancel / channel close / initial subscribe failure)
		// so a frozen gauge is the "subscriber died" signal. Series
		// is absent before the first tick — the alert expression
		// handles absent correctly the same way it does for
		// gateway_tls_cert_expiry_seconds (H3, closed in PR #345).
		computeNodeChangedSubscriberAlive: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_compute_node_changed_subscriber_alive",
			Help: "Liveness gauge for the LISTEN compute_node_changed subscriber loop in cmd/gatewayd-internal/nodecache.go. Bumped every subscriberHeartbeatInterval (30s) while the subscriber is alive. A frozen or zero gauge means the NodeClientCache is silently out of date and the next compute_nodes UPSERT is invisible to placement. The hook is the observability point; the alert rule + window choice live in ops wiring, out of scope for this PR.",
		}),
		// Issue #676 / ADR-080 follow-up, PR-B: raw-bytes
		// Upgrade / WebSocket observability surface. Four series
		// registered against the per-Handler registry (matching
		// the rest of pkg/gateway/metrics.go — gateway_wake_*
		// / gateway_cold_boot_* / gateway_request_*, all
		// per-Handler). The dashboard panels "ws: upgrades by
		// plan (5m)", "ws: active sessions by plan",
		// "ws: session duration p50/p95/p99 by plan", and
		// "ws: session bytes (rx/tx) by plan" depend on these
		// existing from boot.
		//
		// Plan / outcome / direction closed sets are declared
		// alongside the helper methods below
		// (WSOutcome / WSDirection constants) so the constructor
		// pre-instantiate loop and the runtime helpers share one
		// source of truth.
		serviceRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_service_requests_total",
			Help: "The service-to-service part of gateway_requests_total, by app and status code. Service calls count toward customer SLOs and scale-up, but the platform availability figure (FaasApiAvailabilityLow, the status page) subtracts them: it counts only platform errors at the public edge, and one public request fanning out to N internal calls must not dilute it.",
		}, []string{"app", "code"}),
		serviceCallTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_service_call_total",
				Help: "Count of same-account service-to-service calls handled by the node-local service proxy (ADR-196 / ADR-197 / ADR-266). Labelled by outcome: forwarded (target was already warm), woken (target was parked and a wake produced a replica), no_replica, registry_unavailable, wake_failed, wake_queue_full, unauthenticated, denied, binding_denied, caller_denied, preview_denied, not_found, upgrade_rejected. Not labelled by app — the series count must stay bounded; per-app attribution lives in the wake timeline.",
			},
			[]string{"outcome"},
		),
		serviceChaosInjected: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_service_chaos_injected_total",
				Help: "Count synthetic request faults injected by the internal service proxy for isolated scenario tests. The closed kind label is latency or http_status; app and run IDs are excluded.",
			},
			[]string{"kind"},
		),
		serviceDependencyCalls: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_service_dependency_calls_total",
				Help: "Unsampled managed service-proxy calls attributed to the trusted caller app and deployment, labelled by final outcome (success or error). Errors are final 5xx responses; caller and target identity failures are excluded.",
			},
			[]string{"app", "deployment", "outcome"},
		),
		serviceDependencyEdges: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_service_dependency_edge_calls_total",
				Help: "Unsampled service calls by trusted caller and target app UUID and final outcome; excludes identity and authorization failures.",
			}, []string{"caller_app", "target_app", "outcome"},
		),
		serviceDependencyEdgeWakes: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_service_dependency_edge_wakes_total",
				Help: "Unsampled service calls, by trusted caller and target app UUID, that found the target parked and were held while it was restored (ADR-196). Divided by gateway_service_dependency_edge_calls_total it is the edge's cold-call share (ADR-1131).",
			}, []string{"caller_app", "target_app"},
		),
		serviceTCPEdgeSessions: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_service_tcp_edge_sessions_total",
				Help: "Authorized private TCP service sessions (ADR-576) by trusted caller and target app UUID and outcome (success or error); excludes identity, authorization and plan-limit refusals (ADR-1131).",
			}, []string{"caller_app", "target_app", "outcome"},
		),
		serviceTCPEdgeWakes: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_service_tcp_edge_wakes_total",
				Help: "Authorized private TCP service sessions that found the target parked and waited for it to restore, by trusted caller and target app UUID (ADR-1131).",
			}, []string{"caller_app", "target_app"},
		),
		serviceDependencyDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "gateway_service_dependency_duration_seconds",
				Help:    "Complete internal HTTP call duration, including routing, wake, forwarding, and retries, by trusted caller and target app UUID.",
				Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300},
			}, []string{"caller_app", "target_app", "outcome"},
		),
		// Buckets span 10 ms (a warm in-rack hop) to 30 s (the wake gate's
		// lifecycle TTL). The middle of the range is where the platform wake
		// budget lives (§6.3, p95 < 350 ms on the reference node), so the
		// resolution is deliberately densest there.
		serviceWakeAhead: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_service_wake_ahead_total",
				Help: "Opt-in service wake-ahead decisions (ADR-977) by outcome: started, used (the caller called the target while the wake-ahead was fresh), unused, skipped_residency, failed.",
			}, []string{"outcome"},
		),
		serviceWakeAheadEdgeShare: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Name: "gateway_service_wake_ahead_edge_share",
				Help: "Learned wake-ahead evidence per caller and target app UUID (ADR-1152): kind=call is the share of caller cold wakes followed by a call to the target, kind=cold the share of those calls that found it parked or pre-woken.",
			}, []string{"caller_app", "target_app", "kind"},
		),
		serviceWakeAheadCallerWakes: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Name: "gateway_service_wake_ahead_caller_wakes",
				Help: "Cold wakes of a caller app the wake-ahead learner holds evidence for (decayed; ADR-1152).",
			}, []string{"caller_app"},
		),
		serviceWakeAheadEdgeTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_service_wake_ahead_edge_total",
				Help: "Wake-ahead outcomes per caller and target app UUID (ADR-1152): started, used, unused, skipped_residency, failed.",
			}, []string{"caller_app", "target_app", "outcome"},
		),
		routePriorityQueue: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_route_priority_queue_total",
				Help: "Warm-capacity queue entries by route priority class (critical, normal, bulk) and outcome: queued, displacing (entered by taking a lower-class waiter's place), displaced (lost its place to a higher class), rejected (queue full).",
			}, []string{"app", "class", "outcome"},
		),
		routePriorityWake: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_route_priority_wake_total",
				Help: "Cold-wake queue outcomes decided by route priority class (critical, normal, bulk) (ADR-20261018181846): displacing (joined a full queue by taking a lower-class waiter's place), displaced (turned away for a higher class), rejected (full queue, no lower class to displace), released_later (released after a higher class when the wake finished).",
			}, []string{"app", "class", "outcome"},
		),
		serviceWakeLatency: prometheus.NewHistogram(
			prometheus.HistogramOpts{
				Name:    "gateway_service_wake_latency_seconds",
				Help:    "Time an internal service caller was held while a parked target was restored (ADR-196), measured across the wake-and-refresh cycle. Observed only on the cold path; a warm call records nothing.",
				Buckets: []float64{0.01, 0.05, 0.1, 0.2, 0.35, 0.5, 1, 2, 5, 10, 30},
			},
		),
		servicePreviewToProduction: prometheus.NewCounter(
			prometheus.CounterOpts{
				Name: "gateway_service_preview_to_production_total",
				Help: "Internal service calls made by a PR preview app into a production service because no same-PR preview workload was available; a non-zero rate means PR traffic is exercising production services.",
			},
		),
		servicePreviewToPreview: prometheus.NewCounter(
			prometheus.CounterOpts{
				Name: "gateway_service_preview_to_preview_total",
				Help: "Internal service calls whose target resolved inside the calling app's account, project, and pull-request preview scope.",
			},
		),
		wsUpgradeTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_ws_upgrade_total",
				Help: "Count of Connection: Upgrade + Upgrade: <token> requests crossing the cmd/gatewayd-internal three-input gate (issue #676 / ADR-080). Labelled by {plan, outcome}: plan ∈ api.Plans (Free/Hobby/Pro/Scale), outcome ∈ {accepted, plan_denied, bridge_disabled}. 'plan_denied' is the WebSocketResponseAllowed()=false branch; 'bridge_disabled' is FAAS_GATEWAY_RAW_STREAM_ENABLED=false / h.rawByNode==nil. 12 series total.",
			},
			[]string{"plan", "outcome"},
		),
		wsActiveSessions: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Name: "gateway_ws_active_sessions",
				Help: "In-flight raw-bytes Upgrade sessions (issue #676 / ADR-080), labelled by plan. Inc/Dec via IncWSSessionStart / DecWSSessionEnd inside pkg/gateway/forwardproxy.go's rawStreamOnceWithEvents (the defer pair keeps symmetry across every return branch). 4 series total.",
			},
			[]string{"plan"},
		),
		// Buckets span 50 ms (one TCP round-trip) to 24 h (the
		// rawStreamSessionDeadline ceiling at
		// pkg/gateway/forwardproxy.go:464). Intermediate buckets
		// align with the plan wake_idle_timeout matrix (Hobby
		// 60 s, Pro 300 s, Scale 600 s).
		wsSessionDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name: "gateway_ws_session_duration_seconds",
				Help: "Wall-clock seconds per raw-bytes Upgrade session (issue #676 / ADR-080). Labelled by {plan, outcome}: plan ∈ api.Plans, outcome ∈ {accepted, init_failed, upstream_unavailable, client_disconnect}. Buckets span 50 ms (one TCP round-trip) to 24 h (the rawStreamSessionDeadline); intermediate buckets align with the plan wake_idle_timeout matrix.",
				Buckets: []float64{
					0.05, 0.25, 1, 5, 30, 60, 300, 600, 1800, 7200, 21600, 86400,
				},
			},
			[]string{"plan", "outcome"},
		),
		wsSessionBytes: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "gateway_ws_session_bytes_total",
				Help: "Bytes that traverse the raw-bytes bridge (issue #676 / ADR-080), labelled by {plan, direction}: plan ∈ api.Plans, direction ∈ {tx, rx}. tx = customer→guest request body+headers; rx = guest→customer response body+headers. 8 series total.",
			},
			[]string{"plan", "direction"},
		),
	}
	m.deploymentLabels.onAdmit = m.preInstantiateDeploymentClasses
	m.deploymentLabels.onEvict = m.deleteDeploymentClasses
	// Pre-instantiate the WS closed label cross-product (issue
	// #676 / ADR-080 follow-up, PR-B). Same precedent as
	// tlsOnDemandDenied / accountRateLimited above. The
	// ws_session_duration_seconds histogram excludes plan_denied
	// / bridge_disided because those never open a session — the
	// counter is sufficient for the rejected-at-gate outcomes.
	// Pre-instantiate every service-call outcome so an idle node renders
	// zeros rather than absent series — a dashboard cannot distinguish "no
	// internal traffic" from "the proxy is not wired" without them.
	for _, outcome := range ServiceCallOutcomes {
		m.serviceCallTotal.WithLabelValues(string(outcome))
	}
	for _, kind := range []string{chaos.KindLatency, chaos.KindHTTPStatus, chaos.KindHTTPMalformedJSON, chaos.KindHTTPTruncatedBody, chaos.KindHTTPResponseLost} {
		m.serviceChaosInjected.WithLabelValues(kind)
	}
	// The sentinel keeps the metric family visible even when no workload has
	// made a managed service call yet, allowing meterd to distinguish a
	// healthy zero-call window from missing instrumentation.
	for _, outcome := range []string{"success", "error"} {
		m.serviceDependencyCalls.WithLabelValues("__other__", "__other__", outcome)
	}
	wsOutcomes := []WSOutcome{WSOutcomeAccepted, WSOutcomePlanDenied, WSOutcomeBridgeDisabled}
	wsSessionOutcomes := []WSOutcome{WSOutcomeAccepted, WSOutcomeInitFailed, WSOutcomeUpstreamUnavailable, WSOutcomeClientDisconnect}
	wsDirections := []WSDirection{WSDirectionTx, WSDirectionRx}
	wsPlans := []api.Plan{api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale}
	for _, plan := range wsPlans {
		planStr := string(plan)
		m.wsActiveSessions.WithLabelValues(planStr)
		for _, outcome := range wsOutcomes {
			m.wsUpgradeTotal.WithLabelValues(planStr, string(outcome))
		}
		for _, outcome := range wsSessionOutcomes {
			m.wsSessionDuration.WithLabelValues(planStr, string(outcome))
		}
		for _, direction := range wsDirections {
			m.wsSessionBytes.WithLabelValues(planStr, string(direction))
		}
	}
	// Pre-instantiate the ("other",) row on gateway_top_tenant_rps so
	// the gauge surfaces from boot, mirroring the apid precedent
	// (pkg/wire/metrics.go:632). Without this, a quiet daemon would
	// emit zero series for the first 5s and a dashboard reader would
	// see "no data" until the first observation + first sampler tick.
	// (Issue #300.)
	m.topTenantRPS.WithLabelValues("other")
	// Pre-instantiate every closed (reason) label tuple on
	// gateway_tls_on_demand_denied_total so the counter's HELP/TYPE
	// and zero-valued series surface in /metrics from the moment the
	// daemon binds — same precedent as auditWriteFail / requestFailures
	// pre-instantiation above and the egress-deny / scale-decisions
	// catalog pre-instantiation in pkg/wire/metrics.go. Without this
	// loop, the `reason="dns01"` / `reason="token"` rows would only
	// appear after the first denial, hiding the "frozen zero =
	// follow-up unmerged" signal we depend on for the §12 dashboard
	// panel. NewMetrics is called exactly once per daemon
	// (cmd/gatewayd-internal/main.go:269), so each daemon gets exactly one set
	// of pre-instantiated series; if you ever construct a second
	// *Metrics, that's by design, not a bug. (ADR-024 H3, PR #345.)
	for _, reason := range []string{"allowlist", "dns01", "token"} {
		m.tlsOnDemandDenied.WithLabelValues(reason)
	}
	// ADR-040 / issue #292. Pre-instantiate the closed (plan) row set
	// under the "__other__" placeholder so the §12 dashboard panel
	// surfaces a zero-valued series from boot. Real account_id rows
	// appear on first 429 — bounded admission is the alert + runbook
	// concern, not the limiter's.
	for _, plan := range []string{"free", "hobby", "pro", "scale"} {
		m.accountRateLimited.WithLabelValues("__other__", plan)
	}
	// Gateway-wide cold-wake admission is a bounded cross-app queue.
	// Keep its plan/outcome series present from boot so operators can
	// distinguish an idle zero from a missing instrumentation path.
	for _, plan := range []string{"free", "hobby", "pro", "scale", "__other__"} {
		m.wakeAdmissionQueueDepth.WithLabelValues(plan)
		for _, outcome := range []string{"admitted", "app_queue_full", "gateway_queue_full", "queue_timeout", "canceled", "error"} {
			m.wakeAdmissionTotal.WithLabelValues(plan, outcome)
		}
		m.wakeAdmissionWait.WithLabelValues(plan)
	}
	for _, from := range []string{"free", "hobby", "pro", "scale", "__other__"} {
		for _, to := range []string{"free", "hobby", "pro", "scale", "__other__"} {
			m.wakeAdmissionPreemptTotal.WithLabelValues(from, to)
		}
	}
	// PR scale-out readiness. Pre-instantiate the closed (outcome)
	// set so the panel surfaces from boot. Mirrors the
	// tlsOnDemandDenied / accountRateLimited pre-instantiation
	// pattern above. To add a new outcome (e.g. remote_*):
	// extend this slice; the metric name stays stable.
	// ADR-089 PR 3 + PR 4 — pre-instantiate the closed (kind, outcome)
	// cross product for every shipped kind. PR 5-7 add kinds to
	// the outer loop (cors / jwt / ip). PR-B (kind=validate)
	// widens the outer loop with the "failed" outcome (broken
	// schema compile + 415 + 413 audit rows all land here). JWT
	// additionally has "failed" + "missing" outcomes (the
	// verifier path emits those — kind=jwt has more distinct
	// failure modes than the other kinds because every sentinel
	// error in pkg/edgejwks maps to a separate outcome for the
	// dashboard). CORS + IP keep the closed {match, miss, blocked}
	// triple. The D20.5 amendment (issue #881) widens the loop
	// with `throttle` so the §12 dashboard panel surfaces
	// per-rule throttle match/deny rates from first scrape. The
	// closed set guarantees the §12 dashboard panel "edge rule
	// match rate" surfaces every (kind, outcome) tuple from
	// first scrape.
	for _, kind := range []string{"route", "rewrite", "redirect", "headers", "cors", "ip", "validate", "limit", "maintenance", "geo", "throttle", "async", "waf", "challenge", "ingress_ip"} {
		for _, outcome := range []string{"match", "miss", "blocked", "failed"} {
			m.edgeRuleMatch.WithLabelValues(kind, outcome)
		}
	}
	// ADR-122 §Decision: pre-instantiate the closed
	// `outcome` set on the response-cache counter so the §12
	// panel surfaces every outcome from boot. Adding a new
	// outcome is a code + dashboard change (the closed set
	// is intentional — label cardinality stays bounded).
	for _, outcome := range []string{"hit", "miss", "bypass_authed", "bypass_uncacheable", "stale_while_revalidate_served", "stale_if_error_served", "store_skipped"} {
		m.responseCache.WithLabelValues(outcome)
	}
	for _, kind := range []string{"favicon", "robots", "head"} {
		m.edgeAnswered.WithLabelValues(kind)
	}
	// Phase 3 (ADR-104, issue #881): pre-instantiate the closed
	// (kind, outcome) cross product for the per-consumer throttle
	// decision counter. `kind` matches the KeyBy dimension
	// (api.ThrottleKeyBy* constants); `outcome` is the per-request
	// admit/deny split. The "anonymous" outcome covers
	// unauthenticated traffic on a per-consumer rule — a
	// misconfiguration signal for the dashboard.
	for _, kind := range []string{"none", "api_key", "consumer_id", "jwt_subject", "jwt_claim", "country", "ip"} {
		for _, outcome := range []string{"admit", "throttle", "anonymous"} {
			m.routeConsumerThrottleDecisions.WithLabelValues(kind, outcome)
		}
	}
	for _, scope := range []string{"app", "account", "rule", "preauth", "other"} {
		m.rateLimitDegraded.WithLabelValues(scope)
	}
	for _, scope := range []string{"app", "account", "rule", "other"} {
		m.rateLimitLocalFallback.WithLabelValues(scope)
	}
	for _, scope := range []string{"app", "account", "rule", "other"} {
		for _, result := range []string{LeaseResultGranted, LeaseResultPartial, LeaseResultEmpty, LeaseResultFailed} {
			m.rateLimitLeaseRequests.WithLabelValues(scope, result)
		}
		for _, outcome := range []string{LeaseTokensGranted, LeaseTokensSpent, LeaseTokensAllowance, LeaseTokensOverAdmitted, LeaseTokensExpired, LeaseTokensReturned} {
			m.rateLimitLeaseTokens.WithLabelValues(scope, outcome)
		}
		m.rateLimitSyncConsults.WithLabelValues(scope)
	}
	for _, outcome := range []string{"match", "miss", "blocked", "failed", "missing", "customer_link_pending"} {
		m.edgeRuleMatch.WithLabelValues("jwt", outcome)
	}
	for _, outcome := range []string{"local_snapshot", "local_coldboot"} {
		m.wakeLocality.WithLabelValues(outcome)
	}
	// PR #470-FU-B (issue #470): pre-instantiate the closed
	// (tier) set on the per-wake snapshot-tier counter so the
	// warm-tier dashboard panel surfaces from boot. The set is
	// intentionally small (warm / init / cold) — the engine
	// drives the actual value. To add a new tier (e.g. "cold"
	// vs "lifecycle_init"): extend this slice; the metric name
	// stays stable.
	for _, tier := range []string{tierWarm, tierInit, tierCold} {
		m.wakeSnapshotTier.WithLabelValues(tier)
	}
	// Pre-instantiated so a zero exclusion count is visible from boot.
	m.platformWakeExcluded.WithLabelValues(platformWakeExcludedStartupOOM)
	m.platformWakeExcluded.WithLabelValues(platformWakeExcludedDeploymentSmoke)
	m.platformWakeExcluded.WithLabelValues(platformWakeExcludedSnapshotGrace)
	m.platformWakeExcluded.WithLabelValues(platformWakeExcludedFirstByteUnstamped)
	// ADR-098 C7: pre-instantiate the closed (reason) set on the
	// leader-bootstrap-aborts counter so the §12 dashboard chip
	// "leader bootstrap aborts" surfaces every reason from boot.
	// Adding a new reason is a code + dashboard change.
	for _, reason := range []string{"queue_empty_no_instance", "ttl_expired", "app_deleted"} {
		m.leaderBootstrapAborts.WithLabelValues(reason)
	}
	// ADR-119 — pre-instantiate the closed (outcome) set on the
	// internal-auth-match counter so the §12 dashboard chip
	// "internal auth match rate" surfaces from first scrape.
	// Round-2 peer-review (#6): the previous shape pre-instantiated
	// a `bypass_stripped` label that no code path incremented —
	// the Header.Del on internal_proxy.go was unconditional →
	// the counter stayed at zero forever, wasting 1 of the
	// 50-counter-per-app budget (ADR-093 cap) and undermining
	// operator trust in the metric family. The label is removed.
	// The set is {matched, blocked}; if a future hardening pass
	// adds a third label, it's a code + dashboard change.
	for _, outcome := range []string{"matched", "blocked"} {
		m.internalAuthMatch.WithLabelValues(outcome)
	}
	// ADR-128 §5: pre-instantiate the closed (mode, reason) cross
	// product on the LEGACY edgeRuleValidateFailures counter
	// (24 = 4 modes × 6 reasons) for the §12 panel-at-day-1
	// contract. The canonical validateFailures counter carries
	// (app_id, rule_id, mode, reason) and cannot be
	// pre-instantiated without runtime inputs (CounterVec
	// requires all labels at WithLabelValues time). Operators
	// alerting on rate == 0 must handle the cold-start window
	// for the canonical counter; the legacy one is kept warm
	// for one release per ADR-128 §5 so existing dashboards
	// stay populated while the migration lands.
	for _, mode := range []string{"observe", "warn", "block", "other"} {
		for _, reason := range []string{
			"required_missing",
			"type_mismatch",
			"additional_properties_not_allowed",
			"enum_violation",
			"format_violation",
			"other",
		} {
			m.edgeRuleValidateFailures.WithLabelValues(mode, reason)
		}
	}
	// ADR-024 H3 follow-up (Finding 2): pre-instantiate the closed
	// (result) set on the walk-completeness counter so the §12
	// dashboard panel surfaces from boot. result="partial" is the
	// page signal — pre-instantiating it lets the rule fire on
	// increase without waiting for a first partial event.
	for _, result := range []string{"complete", "partial", "empty"} {
		m.tlsCertExpiryRefresherWalkComplete.WithLabelValues(result)
	}
	// ADR-100 / issue #879 — pre-instantiate the closed
	// (result, kind) cartesian product so the §12 panel
	// surfaces from boot. Bounded (3 results × 3 kinds = 9
	// series) so the time-series footprint is flat. An idle
	// daemon shows all nine counters at zero; a quiet one
	// climbs only on real customer mutations. kind="" is
	// stamped because the "surface deleted between notify and
	// lookup" path (cert_issuer_tenant_surface.go:180) emits
	// under an empty kind label — the row is gone, so its
	// CertKind is unrecoverable. Surfacing kind="" from boot
	// keeps the dashboard chip visible without waiting for the
	// first clean-up race; the kind={per_host_san,
	// shared_wildcard} entries match CertKind constants and
	// any future kind (ADR-114 deferred work) widens this
	// slice.
	for _, result := range []string{"issued", "failed", "skipped"} {
		for _, kind := range []string{"", "per_host_san", "shared_wildcard"} {
			m.tenantSurfaceCert.WithLabelValues(result, kind)
		}
	}
	// ADR-047 PR-D: pre-instantiate the closed (plan) set on
	// gateway_stream_active under the "__other__" placeholder so the
	// §12 dashboard panel surfaces zero-valued series from the moment
	// the daemon binds, mirroring the streamFlushes / accountRateLimited
	// pre-instantiation pattern above. Real app rows appear on the
	// first streaming request. The bound is the (app, plan) tuple set
	// (same shape as accountRateLimited); bounded admission is the
	// alert + runbook concern, not the gauge's.
	for _, plan := range []string{"free", "hobby", "pro", "scale"} {
		m.streamActive.WithLabelValues("__other__", plan)
		m.vmInflightRequests.WithLabelValues(plan)
	}
	// PR #4 doesn't touch the edge-rule label set, but the
	// ADR-091 hardening PR-A pre-instantiation must remain present
	// so the §12 dashboard chip "edge rule apply rate" + "edge rule
	// compile errors" surface every tuple from first scrape. Closed
	// set: {route, rewrite, redirect, headers, cors, jwt, ip, validate,
	// limit, maintenance, geo, throttle, ingress_ip}. Adding a new
	// kind requires extending this slice — the metric name is
	// stable. `ingress_ip` was added by ADR-118 for the per-app
	// ingress IP allowlist (pkg/gateway/handler.go::
	// applyIngressIPAllowlist).
	for _, kind := range []string{"route", "rewrite", "redirect", "headers", "cors", "jwt", "ip", "validate", "limit", "maintenance", "geo", "throttle", "async", "ingress_ip"} {
		for _, result := range []string{"success", "error"} {
			m.edgeRuleApply.WithLabelValues(kind, result)
		}
		m.edgeRuleCompileError.WithLabelValues(kind)
	}
	m.edgeRuleApply.WithLabelValues("policy", "error")
	for _, outcome := range []string{"loaded", "last_known", "failed"} {
		m.edgeRuleLoad.WithLabelValues(outcome)
	}
	for _, reason := range []string{"empty_mode", "unknown_mode"} {
		m.publicAuthConfigErrors.WithLabelValues(reason)
	}
	// ADR-091 amendment — pre-instantiate the closed (plan) set on
	// the coarse-gate counter so the §12 dashboard panel "apps in
	// maintenance by plan" surfaces from boot. Closed set mirrors
	// streamActive / accountRateLimited pre-instantiation above.
	for _, plan := range []string{"free", "hobby", "pro", "scale"} {
		m.appMaintenance.WithLabelValues(plan)
	}
	// ADR-098 C11: pre-instantiate the closed phase set so the §12
	// panel reads zero on an idle gateway. queue_wait is the
	// legacy scalar (gateway_wake_queue_wait_seconds) folded into
	// a labelled histogram here; the scalar stays for one release
	// per the dual-write plan. coordinator_wait is the per-app
	// wake-coordinator spin-up at schedd. schedd_admit is the
	// schedd.EnsureWake RPC. vmmd_wake is the vmmd.Wake RPC
	// latency. guest_ready is the framework-ready handshake
	// stamp propagation. cold_fallback_reason is the wake that
	// fell through to cold boot — labelled to match the vmmd
	// result enum (closed set).
	for _, phase := range []string{
		"queue_wait", "coordinator_wait", "schedd_admit",
		"vmmd_wake", "guest_ready", "cold_fallback_reason",
		"pre_admission", "scheduler_wake", "target_publication",
		"post_publication", "internal_proxy",
	} {
		m.wakePhaseDuration.WithLabelValues(phase)
	}
	// ADR-091 D21 (kind=geo) + issue #676 / ADR-080 follow-up,
	// PR-B (raw-bytes Upgrade / WebSocket observability). Registered
	// alongside the rest of the gateway_* series so the §12 dashboard
	// panels (ws_upgrade / ws_active / ws_duration / ws_bytes /
	// geoip_db_age_seconds) surface from boot. The pre-instantiate
	// loops above stamp every closed label cell — a missing
	// registration here would cause /metrics to omit the series
	// entirely even with the WithLabelValues calls in place.
	//
	// ADR-100 / issue #879 PR-A: also register m.tenantSurfaceCert
	// (the per-surface cert-remint outcome counter) so the
	// gateway_tenant_surface_cert_total{result,kind} series
	// surfaces from boot. The pre-instantiate loop above (where
	// tenantSurfaceCert is stamped across the closed (result, kind)
	// cartesian) is the same pattern as the rest of the family.
	// No certificate observation is distinct from a certificate expiring now.
	m.tlsCertExpiry.Set(math.NaN())
	m.notificationPayloadRejected.WithLabelValues("app_changed", "cache")
	for _, surface := range []string{versionAffinitySurfacePublic, versionAffinitySurfaceService} {
		for _, outcome := range []string{versionAffinityKeyMissing, versionAffinityKeyValid, versionAffinityKeyInvalid} {
			m.versionAffinityKeys.WithLabelValues(surface, outcome)
		}
	}
	for _, result := range []string{"recorded", "failed"} {
		m.requestIDJournalWrites.WithLabelValues(result)
	}
	m.geoipDBBuildTime = prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "geoip_db_build_timestamp_seconds",
		Help: "Unix time the loaded geoip country database was built (its build_epoch); NaN when none is loaded. time() minus it is the database's age (ADR-091 amendment 2026-11-02, later).",
	}, m.geoipDBBuildTimestamp)
	reg.MustRegister(m.requests, m.platformErrors, m.capacityRefusals, m.appInflight, m.smokeChallenge, m.smokeValidation, m.versionAffinityKeys, m.notificationPayloadRejected, m.logDrainDropped, m.logDrainDelivered, m.logDrainFailed, m.logDrainActive, m.logDrainQueueDepth, m.logDrainQueueCapacity, m.logDrainPendingRecords, m.logDrainPendingBytes, m.logDrainPendingCapacity, m.logDrainDeadLetters, m.logDrainOldestPending, m.logDrainDeliveryLatency, m.logDrainRetries, m.logDrainStreamReconnects, m.logDrainGaps, m.logDrainLastSuccess, m.logDrainLastFailure, m.requestTelemetryDropped, m.requestTelemetryPlatformDropped, m.serviceRequests, m.requestIDJournalEvicted, m.requestTelemetryShipped, m.requestTelemetryRecorded, m.requestTelemetryUnrecorded, m.requestAnalyticsRollups, m.instanceRouteMinutesDropped, m.requestTelemetryOverwritten, m.requestDuration, m.requestDurationByDeployment, m.wakeLatency, m.wakeRequestLatency, m.platformWakeLatency, m.platformWakeExcluded, m.platformWakeOverTarget, m.wakeLatencyByNode, m.appWakeLatency, m.wakeQueueWait, m.wakePhaseDuration, m.queueDepth, m.wakeQueueDepth, m.wakeAdmissionQueueDepth, m.wakeAdmissionTotal, m.wakeAdmissionWait, m.wakeAdmissionPreemptTotal, m.concurrencyThrottled, m.trafficFenceOff, m.trafficRefusals, m.concurrencyQueueDepth, m.concurrencyQueueWait, m.rateLimited, m.rateLimitDegraded, m.rateLimitLocalFallback, m.rateLimitLeaseRequests, m.rateLimitLeaseTokens, m.rateLimitSyncConsults, m.rateLimitShared, m.accountRateLimited, m.coldBoot, m.tlsCertExpiry, m.tlsCertExpiryByHost, m.tlsCertExpiryRefresherWalkComplete, m.tlsOnDemandDenied, m.tenantSurfaceCert, m.wakeLocality, m.wakeSnapshotTier, m.computeNodeChangedSubscriberAlive, m.responseBytes, m.streamFlushes, m.streamActive, m.vmInflightRequests, m.edgeRuleMatch, m.edgeRuleLoadedGeneration, m.edgeRuleConvergingHosts, m.edgeRuleGenerationLag, m.edgeRuleListenerHeartbeat, m.edgeRuleApply, m.publicAuthConfigErrors, m.edgeRuleValidateFailures, m.validateFailures, m.retryAttempts, m.retryExhausted, m.retryBudgetShared, m.retryBudgetBackend, m.circuitTransitions, m.circuitOpenTargets, m.edgeRuleCompileError, m.edgeRuleLoad, m.responseBodyWarnTotal, m.internalAuthMatch, m.appMaintenance, m.requestsByRoute, m.durationByRoute, m.failuresByRoute, m.leaderBootstrapAborts, m.wsUpgradeTotal, m.wsActiveSessions, m.wsSessionDuration, m.wsSessionBytes, m.geoipDBBuildTime, m.routeConsumerThrottleDecisions, m.responseCache, m.responseCacheByApp, m.responseCacheWakesAvoided, m.cacheStaleWhileWaking, m.responseCacheBytes, m.responseCacheEntries, m.edgeAnswered, m.corsPreflightEdge, m.healthEdgeAnswered, m.mirrorDispatched, m.mirrorLatency, m.mirrorBodyDiff, m.serviceCallTotal, m.serviceChaosInjected, m.serviceDependencyCalls, m.serviceWakeLatency)
	reg.MustRegister(m.guestDNSDuration)
	reg.MustRegister(m.environmentRequests.duration, m.environmentRequests.refusals, m.environmentRequests.coldBoots)
	reg.MustRegister(m.responseCacheRuleActivity, m.responseCacheRuleActivityCreated, m.cacheActivityDrops.byApp, m.cacheActivityDrops.overflow, m.responseCacheCutover, m.responseCacheLastFreshHit, m.responseCacheRefresh)
	cacheActivityStartedAt := float64(time.Now().UnixNano()) / float64(time.Second)
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "gateway_response_cache_automatic_wake_telemetry_supported",
			Help: "Whether this gateway reports automatic cache refresh wakes separately from publication wakes.",
		}, func() float64 { return 1 }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "gateway_response_cache_activity_start_timestamp_seconds",
			Help: "Unix time when this gateway initialized its cache activity counters.",
		}, func() float64 { return cacheActivityStartedAt }),
	)
	reg.MustRegister(m.retryBudgetBackendInfo)
	reg.MustRegister(m.requestIDJournalWrites, m.requestIDJournalWriteTime)
	reg.MustRegister(m.preAuthRateLimited, m.preAuthPolicyShadow, m.edgeRejections)
	reg.MustRegister(m.wafInspections, m.wafDetections, m.wafRuleMatches, m.wafEmergencyChecks, m.wafEmergencySkips, m.wafEmergencySpare, m.wafEmergencyMatches, m.wafEmergencySeconds, m.wafInspectionSeconds, m.wafInline, m.wafInlineSkips, m.wafInlineSeconds, m.edgeChallenge, m.edgeChallengeRaised, m.edgeChallengeKeyInfo, m.edgePenalty, m.aiCrawlerRequests,
		m.edgePenaltyShare, m.edgePenaltyShareDropped, m.edgePenaltyShareSeconds, m.edgeAttackMode)
	reg.MustRegister(m.servicePreviewToProduction, m.servicePreviewToPreview)
	reg.MustRegister(m.serviceDependencyEdges, m.serviceDependencyDuration, m.serviceDependencyEdgeWakes)
	reg.MustRegister(m.serviceTCPEdgeSessions, m.serviceTCPEdgeWakes)
	reg.MustRegister(m.serviceWakeAhead)
	reg.MustRegister(m.routePriorityQueue, m.routePriorityWake, m.serviceWakeAheadEdgeShare, m.serviceWakeAheadCallerWakes, m.serviceWakeAheadEdgeTotal)
	m.routeSeriesRejected = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "gateway_route_metrics_rejected_total",
		Help: "Per-route observations not exported because this gateway already holds gateway_route_metrics_budget_routes live (app, route) pairs (ADR-20261024154324). The request still counts in the per-app series and request telemetry.",
	})
	m.routeSeriesEvictions = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "gateway_route_metrics_evictions_total",
		Help: "Apps whose per-route series this gateway deleted after RouteMetricsSeriesIdleTTL without a request (ADR-20261024154324).",
	})
	reg.MustRegister(m.routeSeriesRejected, m.routeSeriesEvictions,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "gateway_route_metrics_routes",
			Help: "(app, route) pairs with live per-route series on this gateway (ADR-20261024154324).",
		}, func() float64 { return float64(m.routeSeries.live()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "gateway_route_metrics_budget_routes",
			Help: "Most (app, route) pairs this gateway exports per-route series for; FAAS_GATEWAY_ROUTE_METRICS_MAX_ROUTES overrides the default (ADR-20261024154324).",
		}, func() float64 { return float64(m.routeSeries.limit()) }),
	)
	reg.MustRegister(m.usageOutboxPending, m.usageOutboxBytes, m.usageOutboxFailures, m.usageCommitAborts, m.usageDelivered, m.usageDeliveryFailures, m.usageQuarantined)
	// Issue #587 / PR-A: per-daemon graceful-shutdown drain
	// observability. Same shape as the wire.OpsMetrics series,
	// registered on the gateway.Metrics registry so it surfaces
	// in the existing /metrics scrape (gatewayd-internal uses
	// gateway.Metrics; gatewayd-public uses wire.OpsMetrics).
	// Both daemons see the same metric NAME; only the registry
	// differs. The {daemon, op} labels are pre-instantiated
	// here so the dashboard surfaces rows from boot.
	m.drainWaitSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "gateway_drain_wait_seconds",
		Help:    "Wall-clock seconds the graceful-shutdown drain (issue #587 / PR-A / pkg/gateway/drain) waited before every in-flight request goroutine finished. Labelled by {daemon, outcome}; outcome ∈ {clean, deadline_exceeded, ctx_cancelled} so an operator can tell a fast clean drain from a forced one without re-reading the daemon log. Bucket set covers <100ms idle drain up to the full DrainGrace=25s ceiling.",
		Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 15, 20, 25},
	}, []string{"daemon", "outcome"})
	m.drainWaitSeconds.WithLabelValues("gatewayd-internal", "clean")
	m.drainWaitSeconds.WithLabelValues("gatewayd-internal", "deadline_exceeded")
	m.drainWaitSeconds.WithLabelValues("gatewayd-internal", "ctx_cancelled")
	m.drainWaitSeconds.WithLabelValues("gatewayd-public", "clean")
	m.drainWaitSeconds.WithLabelValues("gatewayd-public", "deadline_exceeded")
	m.drainWaitSeconds.WithLabelValues("gatewayd-public", "ctx_cancelled")
	m.inflightRequests = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "gateway_inflight_requests",
		Help: "Current in-flight request count tracked by the per-daemon drain.Tracker (issue #587 / PR-A / pkg/gateway/drain). Labelled by {daemon, op}; op ∈ {http, upgrade, control}. NO plan or app label — Prometheus cardinality discipline (per the cluster plan's 'Decisions baked in' §2).",
	}, []string{"daemon", "op"})
	m.inflightRequests.WithLabelValues("gatewayd-internal", "http")
	m.inflightRequests.WithLabelValues("gatewayd-internal", "upgrade")
	m.inflightRequests.WithLabelValues("gatewayd-internal", "control")
	m.inflightRequests.WithLabelValues("gatewayd-public", "http")
	m.inflightRequests.WithLabelValues("gatewayd-public", "upgrade")
	m.inflightRequests.WithLabelValues("gatewayd-public", "control")
	m.routeLookupStaleServed = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "gateway_route_lookup_stale_served_total",
		Help: "Requests routed from the last-known-good route tier because the authoritative route lookup errored (ADR-190). Bounded by FAAS_GATEWAY_ROUTE_STALE_TTL; a sustained rate means Postgres is unreachable from this gateway.",
	})
	m.routeLookupUnknownHost = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_route_lookup_unknown_host_total",
		Help: "Host lookups answered without a store read (ADR-20261103163954 §4): outcome=remembered_miss is a 404 from a recent store answer that the host routes nowhere; outcome=shed is a 503 because this gateway spent its budget of reads for hosts it has never seen route. A sustained shed rate means a flood of names that route nowhere.",
	}, []string{"outcome"})
	m.routeLookupUnknownHost.WithLabelValues("remembered_miss")
	m.routeLookupUnknownHost.WithLabelValues("shed")
	m.requestLogSuppressed = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "gateway_request_log_suppressed_total",
		Help: "gateway_request log lines (cold requests and non-2xx answers) not written because this gateway spent its request-log budget (GatewayRequestLogLinesPerSecond in pkg/api/limits.go). The next written line carries suppressed_before. A sustained rate means a flood of errors or of names that route nowhere; gateway_requests_total still counts every request.",
	})
	m.initMCPMetrics(reg)
	reg.MustRegister(m.drainWaitSeconds, m.inflightRequests, m.routeLookupStaleServed, m.routeLookupUnknownHost, m.requestLogSuppressed)
	return m
}

// ObserveSmokeChallenge records a deployment-smoke challenge arriving over
// pg_notify. outcome is "stored" or "rejected". Nil-safe.
func (m *Metrics) ObserveSmokeChallenge(outcome string) {
	if m == nil || m.smokeChallenge == nil {
		return
	}
	m.smokeChallenge.WithLabelValues(outcome).Inc()
}

// ObserveSmokeValidation records the outcome of a deployment-smoke bypass
// check. Anything other than "match" means the health path was edge-answered
// without the platform deployment header, which fails the post-readiness
// smoke with an empty served deployment. Nil-safe.
func (m *Metrics) ObserveSmokeValidation(outcome string) {
	if m == nil || m.smokeValidation == nil {
		return
	}
	m.smokeValidation.WithLabelValues(outcome).Inc()
}

// ObserveVersionAffinityKey records only the closed parser outcome; the key
// itself is never used as a metric label. Nil-safe.
func (m *Metrics) ObserveVersionAffinityKey(surface, outcome string) {
	if m == nil || m.versionAffinityKeys == nil {
		return
	}
	if surface != versionAffinitySurfacePublic && surface != versionAffinitySurfaceService {
		return
	}
	switch outcome {
	case versionAffinityKeyMissing, versionAffinityKeyValid, versionAffinityKeyInvalid:
		m.versionAffinityKeys.WithLabelValues(surface, outcome).Inc()
	}
}

// ObserveRouteLookupStaleServed (ADR-190) increments
// gateway_route_lookup_stale_served_total. Nil-safe.
func (m *Metrics) ObserveRouteLookupStaleServed() {
	if m == nil || m.routeLookupStaleServed == nil {
		return
	}
	m.routeLookupStaleServed.Inc()
}

// ObserveRouteLookupUnknownHost increments
// gateway_route_lookup_unknown_host_total{outcome}. Nil-safe.
func (m *Metrics) ObserveRouteLookupUnknownHost(outcome string) {
	if m == nil || m.routeLookupUnknownHost == nil {
		return
	}
	m.routeLookupUnknownHost.WithLabelValues(outcome).Inc()
}

// ObserveRequestLogSuppressed counts one gateway_request line the request-log
// budget kept from being written. Nil-safe.
func (m *Metrics) ObserveRequestLogSuppressed() {
	if m == nil || m.requestLogSuppressed == nil {
		return
	}
	m.requestLogSuppressed.Inc()
}

// ObserveDrainWait (issue #587 / PR-A) records the wall-clock
// duration of a drain.Tracker.Drain call. outcome is one of
// drain.Outcome{Clean,DeadlineExceeded,Cancelled}; daemon ∈
// {gatewayd-public, gatewayd-internal}. Nil-safe.
func (m *Metrics) ObserveDrainWait(daemon, outcome string, seconds float64) {
	if m == nil || m.drainWaitSeconds == nil {
		return
	}
	m.drainWaitSeconds.WithLabelValues(daemon, outcome).Observe(seconds)
}

// SetInflightRequests (issue #587 / PR-A) sets the per-daemon
// per-op in-flight gauge. Nil-safe.
func (m *Metrics) SetInflightRequests(daemon, op string, count float64) {
	if m == nil || m.inflightRequests == nil {
		return
	}
	m.inflightRequests.WithLabelValues(daemon, op).Set(count)
}

// IncLogDrainDropped records a runtime line that could not enter a bounded
// customer drain queue. The labels use the same app identity and closed drain
// kind vocabulary as the other customer log-drain metrics.
func (m *Metrics) IncLogDrainDropped(app, kind string) {
	if m == nil || m.logDrainDropped == nil || app == "" || kind == "" {
		return
	}
	m.logDrainDropped.WithLabelValues(app, kind).Inc()
}

func (m *Metrics) ObserveLogDrainDelivered(app, kind string) {
	if m == nil || m.logDrainDelivered == nil || app == "" || kind == "" {
		return
	}
	m.logDrainDelivered.WithLabelValues(app, kind).Inc()
}

func (m *Metrics) ObserveLogDrainFailed(app, kind string) {
	if m == nil || m.logDrainFailed == nil || app == "" || kind == "" {
		return
	}
	m.logDrainFailed.WithLabelValues(app, kind).Inc()
}

func (m *Metrics) SetLogDrainActive(app, kind string, active bool) {
	if m == nil || m.logDrainActive == nil || app == "" || kind == "" {
		return
	}
	value := float64(0)
	if active {
		value = 1
	}
	m.logDrainActive.WithLabelValues(app, kind).Set(value)
}

// SetLogDrainQueue reports the current bounded-queue state. Capacity is
// emitted separately so operators can alert on saturation without relying on
// an implementation default.
func (m *Metrics) SetLogDrainQueue(app, kind string, depth, capacity int) {
	if m == nil || app == "" || kind == "" {
		return
	}
	if m.logDrainQueueDepth != nil {
		m.logDrainQueueDepth.WithLabelValues(app, kind).Set(float64(max(depth, 0)))
	}
	if m.logDrainQueueCapacity != nil {
		m.logDrainQueueCapacity.WithLabelValues(app, kind).Set(float64(max(capacity, 0)))
	}
}

// SetLogDrainDurableQueue reports the persistent outbox state. The timestamp
// is reset to zero when the outbox is empty so alerts do not retain stale age.
func (m *Metrics) SetLogDrainDurableQueue(app, kind string, pendingRecords int, pendingBytes, capacityBytes, deadLetters int64, oldestPending time.Time) {
	if m == nil || app == "" || kind == "" {
		return
	}
	if m.logDrainPendingBytes != nil {
		m.logDrainPendingBytes.WithLabelValues(app, kind).Set(float64(max(pendingBytes, 0)))
	}
	if m.logDrainPendingRecords != nil {
		m.logDrainPendingRecords.WithLabelValues(app, kind).Set(float64(max(pendingRecords, 0)))
	}
	if m.logDrainPendingCapacity != nil {
		m.logDrainPendingCapacity.WithLabelValues(app, kind).Set(float64(max(capacityBytes, 0)))
	}
	if m.logDrainDeadLetters != nil {
		m.logDrainDeadLetters.WithLabelValues(app, kind).Set(float64(max(deadLetters, 0)))
	}
	if m.logDrainOldestPending != nil {
		value := float64(0)
		if !oldestPending.IsZero() {
			value = float64(oldestPending.Unix())
		}
		m.logDrainOldestPending.WithLabelValues(app, kind).Set(value)
	}
}

// InitializeLogDrain creates a fresh health baseline for a worker. A zero
// last-success value is meaningful: it lets alert rules distinguish a drain
// that has never delivered from one that is merely idle.
func (m *Metrics) InitializeLogDrain(app, kind string) {
	if m == nil || app == "" || kind == "" {
		return
	}
	if m.logDrainLastSuccess != nil {
		m.logDrainLastSuccess.WithLabelValues(app, kind).Set(0)
	}
	if m.logDrainLastFailure != nil {
		m.logDrainLastFailure.WithLabelValues(app, kind).Set(0)
	}
}

// ObserveLogDrainDeliveryLatency records time from enqueue to a successful
// endpoint response, including queue wait and network/retry time.
func (m *Metrics) ObserveLogDrainDeliveryLatency(app, kind string, d time.Duration) {
	if m == nil || m.logDrainDeliveryLatency == nil || app == "" || kind == "" || d < 0 {
		return
	}
	m.logDrainDeliveryLatency.WithLabelValues(app, kind).Observe(d.Seconds())
}

func (m *Metrics) ObserveLogDrainRetry(app, kind string) {
	if m == nil || m.logDrainRetries == nil || app == "" || kind == "" {
		return
	}
	m.logDrainRetries.WithLabelValues(app, kind).Inc()
}

func (m *Metrics) ObserveLogDrainStreamReconnect(app, kind string) {
	if m == nil || m.logDrainStreamReconnects == nil || app == "" || kind == "" {
		return
	}
	m.logDrainStreamReconnects.WithLabelValues(app, kind).Inc()
}

func (m *Metrics) IncLogDrainGap(app, kind string) {
	if m == nil || m.logDrainGaps == nil || app == "" || kind == "" {
		return
	}
	m.logDrainGaps.WithLabelValues(app, kind).Inc()
}

func (m *Metrics) SetLogDrainLastSuccess(app, kind string, at time.Time) {
	if m == nil || m.logDrainLastSuccess == nil || app == "" || kind == "" || at.IsZero() {
		return
	}
	m.logDrainLastSuccess.WithLabelValues(app, kind).Set(float64(at.UnixNano()) / float64(time.Second))
}

func (m *Metrics) SetLogDrainLastFailure(app, kind string, at time.Time) {
	if m == nil || m.logDrainLastFailure == nil || app == "" || kind == "" || at.IsZero() {
		return
	}
	m.logDrainLastFailure.WithLabelValues(app, kind).Set(float64(at.UnixNano()) / float64(time.Second))
}

// ObserveVMInflightDelta updates the plan-level aggregate of requests
// occupying per-instance concurrency slots. The manager emits balanced +1/-1
// deltas, so the gauge returns to zero after every request drains. Nil-safe.
func (m *Metrics) ObserveVMInflightDelta(plan string, delta int64) {
	if m == nil || m.vmInflightRequests == nil || plan == "" || delta == 0 {
		return
	}
	m.vmInflightRequests.WithLabelValues(plan).Add(float64(delta))
}

// Registry returns the underlying *prometheus.Registry — pass to promhttp.
func (m *Metrics) Registry() *prometheus.Registry { return m.registry }

// Handler returns an http.Handler that serves the registry's metrics in the
// Prometheus text exposition format. Mount at /metrics on the control listener.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{Registry: m.registry})
}

// RequestCountHandler serves only the request counter consumed by schedd's
// reactive scale-up loop and the per-app in-flight gauge consumed by its
// scale-in. The full gateway registry contains many bounded
// histograms and can exceed the scheduler's defensive scrape limit even when
// the request counter itself is small. Registering the same collector in a
// dedicated registry keeps the internal control input proportional to the
// number of active app/status tuples.
func (m *Metrics) RequestCountHandler() http.Handler {
	registry := prometheus.NewRegistry()
	registry.MustRegister(m.requests, m.appInflight)
	return promhttp.HandlerFor(registry, promhttp.HandlerOpts{Registry: registry})
}

// ForgetAppRequestCounts drops a deleted app's request counters. Their
// series stayed for the gateway's lifetime, one per status code, and
// schedd reads them every second (ADR 20261104091530). The in-flight gauge
// stays: a request still finishing would bring it back below zero.
func (m *Metrics) ForgetAppRequestCounts(appID string) {
	if m == nil || appID == "" {
		return
	}
	m.requests.DeletePartialMatch(prometheus.Labels{"app": appID})
	m.serviceRequests.DeletePartialMatch(prometheus.Labels{"app": appID})
}

// AdjustAppInflight moves appID's in-flight request gauge by delta.
// Nil-receiver safe.
func (m *Metrics) AdjustAppInflight(appID string, delta float64) {
	if m == nil || appID == "" {
		return
	}
	m.appInflight.WithLabelValues(appID).Add(delta)
}

// ObserveRequest records a completed request's outcome. code is the HTTP
// status class as a 3-digit string ("200", "404", "503"...).
func (m *Metrics) ObserveRequest(appID, plan, code string) {
	m.requests.WithLabelValues(appID, plan, code).Inc()
}

// ObserveServiceRequest counts a service-to-service request in
// gateway_requests_total and in its service part.
func (m *Metrics) ObserveServiceRequest(appID, plan, code string) {
	m.requests.WithLabelValues(appID, plan, code).Inc()
	m.serviceRequests.WithLabelValues(appID, code).Inc()
}

// ObservePlatformError counts a 5xx the platform, not the guest, produced.
func (m *Metrics) ObservePlatformError(appID, plan string) {
	if m == nil {
		return
	}
	m.platformErrors.WithLabelValues(appID, plan).Inc()
}

// ObserveCapacityRefusal counts a 429 the gateway answered because the app had
// no capacity. Nil-receiver safe.
func (m *Metrics) ObserveCapacityRefusal(appID string) {
	if m == nil || m.capacityRefusals == nil {
		return
	}
	m.capacityRefusals.WithLabelValues(appID).Inc()
}

// ObserveResponseBytes increments the per-(app, plan) egress byte
// counter for ADR-046 PR-2. Nil-receiver safe (mirrors the rest of
// the Observe* family). Called from Handler.recordEgress on the
// 2xx/3xx path only. The counter lives on the gatewayd-internal-local
// registry; the cross-daemon pkg/wire mirror was removed (review
// pass: no production caller existed).
func (m *Metrics) ObserveResponseBytes(appID, plan string, n int64) {
	if m == nil || appID == "" || plan == "" || n <= 0 {
		return
	}
	m.responseBytes.WithLabelValues(appID, plan).Add(float64(n))
}

// ObserveResponseBodyWarn increments the response-body warn counter
// for issue #995 Phase 4 / ADR-121. Called from capWriter when a
// response crosses the near-threshold (80%) or exceeded (100%) mark
// for the per-plan MaxResponseBodyBytes cap. The two flags are
// mutually exclusive at the call site (exceeded wins); the
// implementation tolerates both true as a no-op guard, but the
// contract is "exactly one" so the counter increments in a single
// bucket. route_label is intentionally NOT admitted (ADR-093 cap of
// 50 per app); app_id is bounded by the platform's per-account app
// count (~100s) — same precedent as edgeRuleApply. Nil-receiver
// safe.
func (m *Metrics) ObserveResponseBodyWarn(appID string, nearThreshold, exceeded bool) {
	if m == nil || appID == "" {
		return
	}
	switch {
	case exceeded:
		m.responseBodyWarnTotal.WithLabelValues(appID, "exceeded").Inc()
	case nearThreshold:
		m.responseBodyWarnTotal.WithLabelValues(appID, "near_threshold").Inc()
	}
}

// ObserveStreamFlush increments the per-(app, plan) streaming
// flush counter for ADR-047 PR-B. Called from the per-flush
// onFlush closure installed by setupStreamingWriter; one inc per
// statusRecorder.doFlush call on the streaming path. The
// buffered path never calls this. Nil-receiver safe (the
// Handler.setupStreamingWriter site already nil-guards before
// the call, but the extra safety here matches the rest of the
// Observe* family and keeps the unit tests honest).
func (m *Metrics) ObserveStreamFlush(appID, plan string) {
	if m == nil || appID == "" || plan == "" {
		return
	}
	m.streamFlushes.WithLabelValues(appID, plan).Inc()
}

// ObserveStreamStart increments the per-(app, plan) concurrent
// streaming gauge for ADR-047 PR-D. Called from
// setupStreamingWriter when the streaming path is chosen.
// The buffered path never calls this — buffered requests
// durate the response in a single Go-time transfer and don't
// participate in the streaming concurrency model. Balanced by
// ObserveStreamEnd in the handler's defer after the final
// flush. Nil-receiver safe (mirrors the rest of the Observe*
// family).
func (m *Metrics) ObserveStreamStart(appID, plan string) {
	if m == nil || appID == "" || plan == "" {
		return
	}
	m.streamActive.WithLabelValues(appID, plan).Inc()
}

// ObserveStreamEnd decrements the per-(app, plan) concurrent
// streaming gauge. Always paired with ObserveStreamStart in
// the same handler goroutine (handler.go:setupStreamingWriter
// installs the Inc; the handler's defer installs the Dec after
// the final flush). The defer pattern makes the gauge
// leak-free under panic — the only way the gauge can drift is
// if a future PR moves the Dec out of the defer, which the
// TestMetricsStreamActiveStartEnd 1000-iteration stress loop
// catches. Nil-receiver safe.
func (m *Metrics) ObserveStreamEnd(appID, plan string) {
	if m == nil || appID == "" || plan == "" {
		return
	}
	m.streamActive.WithLabelValues(appID, plan).Dec()
}

// ObserveRequestDuration records the full request duration (received →
// handler return) for the {app, class} label tuple. class ∈ {"2xx",
// "3xx", "4xx", "5xx"}; anything outside that closed set falls through
// to prometheus's default behaviour (a new label tuple surfaces in
// /metrics). Issue #273 / ADR-042.
//
// ADR-127's deployment-specific drill-down is observed alongside this stable
// aggregate. Empty-string targets and over-cap deployments remain bounded by
// deploymentLabelSet on that additive metric.
//
// Nil-receiver safe (follows the ObserveWakeQueueWait precedent) so
// the Handler hot path doesn't need to nil-guard on every request.
func (m *Metrics) ObserveRequestDuration(appID, class string, d time.Duration) {
	if m == nil {
		return
	}
	// Observe without a deployment label — used by tests and
	// pre-deployment-label paths. The Handler hot path goes
	// through ObserveRequestDurationByDeployment which threads
	// the deployment id through deploymentLabelSet.
	m.ObserveRequestDurationByDeployment(appID, class, emptyDeploymentLabel, d)
}

// ObserveRequestDurationByDeployment records the full request
// duration for the {app, class, deployment} label tuple. The
// deployment id is admitted through deploymentLabelSet per
// app, capped at api.MustLimitsFor(plan).DebugTelemetryDeploymentsPerApp
// (Free=0, Hobby=10, Pro=50, Scale=200). Empty deployment
// (legacy single-targetSet) does NOT consume capacity.
//
// Nil-receiver safe. Used by the Handler.observe hot path
// after the bounded-admit lookup.
func (m *Metrics) ObserveRequestDurationByDeployment(appID, class, deployment string, d time.Duration) {
	if m == nil {
		return
	}
	m.ObserveRequestDurationByDeploymentWithTrace(appID, class, deployment, d, "")
}

// ObserveRequestDurationByDeploymentWithTrace records request duration and,
// when traceID is a sampled active request trace, attaches it as a Prometheus
// exemplar. Exemplars let Grafana jump from a latency sample to the exact
// request without turning trace IDs into unbounded metric labels.
//
// The traceID argument is derived from the active OTel SpanContext by the
// Handler; an empty value preserves the legacy no-trace path.
func (m *Metrics) ObserveRequestDurationByDeploymentWithTrace(appID, class, deployment string, d time.Duration, traceID string) {
	if m == nil {
		return
	}
	observeWithTraceExemplar(m.requestDuration.WithLabelValues(appID, class), d.Seconds(), traceID)
	observeWithTraceExemplar(m.requestDurationByDeployment.WithLabelValues(appID, class, deployment), d.Seconds(), traceID)
}

// PreInstantiateApp writes zero-valued series for the closed (class)
// label set under appID so dashboards surface from the first request
// rather than after the first observation (issue #273 / ADR-042). App
// IDs are runtime values that cannot be pre-instantiated at boot, but
// the inner class set is closed and bounded. Idempotent — calling
// twice for the same appID is cheap (prometheus's WithLabelValues
// returns the existing series). Call from the Handler's Backend.Lookup
// hit path, deduped via sync.Map so the hot path stays allocation-
// free after first sight.
//
// Debugger UX v1: also pre-instantiates the empty-deployment label
// (the legacy pre-PR-B single-targetSet sentinel) so the dashboard
// renders the empty series from the first request. Real deployment
// ids are pre-instantiated by PreInstantiateDeployment after the
// bounded-admit lookup (see deployment_label_set.go).
func (m *Metrics) PreInstantiateApp(appID string) {
	if m == nil || appID == "" {
		return
	}
	for _, class := range []string{"2xx", "3xx", "4xx", "5xx"} {
		m.requestDuration.WithLabelValues(appID, class)
		m.requestDurationByDeployment.WithLabelValues(appID, class, emptyDeploymentLabel)
	}
	if m.capacityRefusals != nil {
		m.capacityRefusals.WithLabelValues(appID)
	}
}

// ObserveResponseCacheOutcome records both the historical global cache
// outcome and the additive per-app customer-analytics outcome. Empty app IDs
// are accepted for test-only callers but do not mint an empty app series.
func (m *Metrics) ObserveResponseCacheOutcome(appID, outcome string) {
	if m == nil {
		return
	}
	m.responseCache.WithLabelValues(outcome).Inc()
	if appID != "" {
		m.responseCacheByApp.WithLabelValues(appID, outcome).Inc()
	}
}

// ObserveNotificationPayloadRejected records a malformed app_changed payload
// without attaching the payload or tenant identity to metrics.
func (m *Metrics) ObserveNotificationPayloadRejected() {
	if m == nil || m.notificationPayloadRejected == nil {
		return
	}
	m.notificationPayloadRejected.WithLabelValues("app_changed", "cache").Inc()
}

// preInstantiateDeploymentClasses creates an admitted deployment's
// status-class series at zero. Created on first observation instead, a
// release's 5xx series appeared with its first errors already counted, and
// increase() dropped them: app health read "10 of 41 requests returned 5xx
// (24.39%), too few to classify" while 30 of 62 had failed (prod hunt r58).
// It runs when the picker records the deployment's first instance for an app
// this gateway already serves (admitSeen), so all four classes exist before
// its first request; for an app it has not served yet it runs on that first
// request, and the first request's own class is created counted. The admitted set is capped per
// app; each class is a histogram (11 buckets + +Inf + sum + count), so this
// adds about 56 series per admitted deployment.
func (m *Metrics) preInstantiateDeploymentClasses(appID, deploymentID string) {
	if m == nil || m.requestDurationByDeployment == nil {
		return
	}
	for _, class := range []string{"2xx", "3xx", "4xx", "5xx"} {
		m.requestDurationByDeployment.WithLabelValues(appID, class, deploymentID)
	}
}

// deleteDeploymentClasses drops the zero series of a provisional
// deployment a request evicted from the admitted set.
func (m *Metrics) deleteDeploymentClasses(appID, deploymentID string) {
	if m == nil || m.requestDurationByDeployment == nil {
		return
	}
	m.requestDurationByDeployment.DeletePartialMatch(prometheus.Labels{"app": appID, "deployment": deploymentID})
}

// PreInstantiateDeployment is a no-op helper for symmetry with
// PreInstantiateApp. Real deployments are runtime values — the
// (app × class × deployment) cross-product would explode boot
// cardinality past the gateway's TSDB budget. The bounded-admit
// path in ObserveRequestDurationByDeployment handles the
// per-deployment series on demand; the first observation seeds
// the series. The helper exists so callers can document intent
// without paying the pre-instantiation cost.
//
// Idempotent and nil-receiver safe.
func (m *Metrics) PreInstantiateDeployment(_ string, _ string) {
	// No-op: see comment above. PreInstantiateApp pre-instantiates
	// the empty-deployment sentinel; real deployments are admitted
	// lazily via deploymentLabelSet.
}

// ObserveRequestRoute records one per-route counter increment for
// opt-in apps (ADR-093 / issue #273 follow-up to ADR-042 §1). The
// caller (Handler.observe) is responsible for routing the call
// here only when the app's RouteMetricsEnabled flag is true AND
// the operator kill-switch is enabled — the metrics graph
// itself is shared and accepts every label. nil-receiver safe
// (mirrors ObserveRequestDuration). The route argument is the
// post-admit value (caller routed through routeLabelSet so the
// caller has already paid the cap check); passing the pre-admit
// string would create a way to bypass the cap.
func (m *Metrics) ObserveRequestRoute(appID, plan, route, code string) {
	if m == nil || appID == "" || route == "" {
		return
	}
	m.requestsByRoute.WithLabelValues(appID, plan, route, code).Inc()
}

// ObserveRequestDurationRoute records the per-route histogram
// observation. Caller-routed through routeLabelSet on the
// routeLabelSet side (same module-private pointer); nil-receiver
// safe.
func (m *Metrics) ObserveRequestDurationRoute(appID, route, class string, d time.Duration) {
	if m == nil || appID == "" || route == "" {
		return
	}
	m.durationByRoute.WithLabelValues(appID, route, class).Observe(d.Seconds())
}

// RequestFailureRoute records one per-route failure counter
// increment for opt-in apps. Mirrors the existing per-app
// gateway_requests_total{code} reader pattern; the dashboard
// computes error_rate_pct as the ratio of this counter to
// ObserveRequestRoute for the same (app, route). Caller-routed
// through routeLabelSet. nil-receiver safe.
func (m *Metrics) RequestFailureRoute(appID, plan, route, code string) {
	if m == nil || appID == "" || route == "" {
		return
	}
	m.failuresByRoute.WithLabelValues(appID, plan, route, code).Inc()
}

// AdmitRouteSeries reports whether this observation's per-route series may
// be emitted under the gateway's series budget (ADR-20261024154324). The
// first admission of a route pre-instantiates its histogram classes. A
// rejected observation is counted and must not be emitted. nil-receiver
// safe.
func (m *Metrics) AdmitRouteSeries(appID, plan, route, code, class string, now time.Time) bool {
	if m == nil || m.routeSeries == nil || appID == "" || route == "" {
		return false
	}
	ok, fresh := m.routeSeries.admit(appID, routeSeriesKey{plan: plan, code: code, class: class}, route, now)
	if !ok {
		m.routeSeriesRejected.Inc()
		return false
	}
	if fresh {
		m.PreInstantiateAppRoute(appID, route)
	}
	return true
}

// SetRouteSeriesBudget overrides the per-gateway series bound; non-positive
// values keep the defaults from pkg/api/limits.go.
func (m *Metrics) SetRouteSeriesBudget(maxRoutes int, idleAfter time.Duration) {
	if m != nil && m.routeSeries != nil {
		m.routeSeries.configure(maxRoutes, idleAfter)
	}
}

// SweepRouteSeries deletes the per-route series of every app idle since
// now-RouteMetricsSeriesIdleTTL and returns how many apps it dropped.
func (m *Metrics) SweepRouteSeries(now time.Time) int {
	if m == nil || m.routeSeries == nil {
		return 0
	}
	if m.cacheActivitySeries != nil {
		m.cacheActivitySeries.sweep(now, m.dropCacheActivitySeries)
	}
	if m.cacheActivityDrops != nil {
		m.cacheActivityDrops.sweep(now)
	}
	if m.cacheCutoverSeries != nil {
		m.cacheCutoverSeries.sweep(now, m.dropCacheCutoverSeries)
	}
	return m.routeSeries.sweep(now, m.dropRouteSeries)
}

// DropRouteSeries deletes one route's per-route series for appID when the
// app's route label set gave that label to another route
// (ADR-20261026143210 amendment 1). nil-receiver safe.
func (m *Metrics) DropRouteSeries(appID, route string) {
	if m == nil || m.routeSeries == nil || appID == "" || route == "" {
		return
	}
	m.routeSeries.dropRoute(appID, route, m.dropRouteSeries)
}

func (m *Metrics) dropRouteSeries(appID string, routes map[string]map[routeSeriesKey]struct{}) {
	for route, keys := range routes {
		for _, class := range routeSeriesClasses {
			m.durationByRoute.DeleteLabelValues(appID, route, class)
		}
		for k := range keys {
			m.durationByRoute.DeleteLabelValues(appID, route, k.class)
			m.requestsByRoute.DeleteLabelValues(appID, k.plan, route, k.code)
			m.failuresByRoute.DeleteLabelValues(appID, k.plan, route, k.code)
		}
	}
	m.routeSeriesEvictions.Inc()
}

// PreInstantiateAppRoute writes zero-valued series for the
// closed (class) set under (appID, route) so dashboards surface
// from the first request rather than after the first observation
// (ADR-093 D4). The closed class set is the same as
// PreInstantiateApp above (2xx/3xx/4xx/5xx). Caller-routed
// through routeLabelSet — the route argument is post-admit, so
// the cap is enforced before this is called. AdmitRouteSeries calls it
// once per route the gateway's series budget admits, so eviction deletes
// what it created. nil-receiver safe.
func (m *Metrics) PreInstantiateAppRoute(appID, route string) {
	if m == nil || appID == "" || route == "" {
		return
	}
	for _, class := range routeSeriesClasses {
		m.durationByRoute.WithLabelValues(appID, route, class)
	}
}

// ObserveRateLimit records a 429 outcome.
func (m *Metrics) ObserveRateLimit(appID, plan string) {
	m.rateLimited.WithLabelValues(appID, plan).Inc()
}

// ObserveEdgeRejection counts a request an edge gate answered before wake.
// kind is a closed gate name; status collapses to a closed set so the series
// count per app stays bounded.
func (m *Metrics) ObserveEdgeRejection(appID, kind string, status int) {
	if m == nil || m.edgeRejections == nil {
		return
	}
	label := "other"
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestEntityTooLarge,
		http.StatusTooManyRequests, http.StatusServiceUnavailable:
		label = strconv.Itoa(status)
	}
	m.edgeRejections.WithLabelValues(appID, kind, label).Inc()
}

// ObserveWAFInspection counts one kind=waf outcome for an app. seconds is the
// evaluation time and is recorded only for evaluated samples (seconds > 0).
func (m *Metrics) ObserveWAFInspection(appID, outcome string, seconds float64) {
	if m == nil || m.wafInspections == nil {
		return
	}
	m.wafInspections.WithLabelValues(appID, outcome).Inc()
	if seconds > 0 {
		m.wafInspectionSeconds.Observe(seconds)
	}
}

// ObserveWAFDetection counts one CRS attack category seen in a detection.
func (m *Metrics) ObserveWAFDetection(appID, category string) {
	if m == nil || m.wafDetections == nil {
		return
	}
	m.wafDetections.WithLabelValues(appID, category).Inc()
}

// ObserveWAFInlineSkip counts why an in-path kind=waf check was skipped. A
// reason other than budget or busy counts as busy.
func (m *Metrics) ObserveWAFInlineSkip(appID, reason string) {
	if m == nil || m.wafInlineSkips == nil {
		return
	}
	if reason != WAFInlineSkipBudget && reason != WAFInlineSkipAccountShare {
		reason = WAFInlineSkipBusy
	}
	m.wafInlineSkips.WithLabelValues(appID, reason).Inc()
}

// ObserveWAFInline counts one in-path kind=waf check. seconds is recorded
// only for checks that ran (seconds > 0).
func (m *Metrics) ObserveWAFInline(appID, outcome string, seconds float64) {
	if m == nil || m.wafInline == nil {
		return
	}
	m.wafInline.WithLabelValues(appID, outcome).Inc()
	if seconds > 0 {
		m.wafInlineSeconds.Observe(seconds)
	}
}

// ObserveWAFEmergencySkip counts why an in-path emergency rule check was
// skipped. A reason other than budget or account_share counts as busy.
func (m *Metrics) ObserveWAFEmergencySkip(appID, reason string) {
	if m == nil || m.wafEmergencySkips == nil {
		return
	}
	if reason != WAFInlineSkipBudget && reason != WAFInlineSkipAccountShare && reason != WAFInlineSkipNetworkBudget {
		reason = WAFInlineSkipBusy
	}
	m.wafEmergencySkips.WithLabelValues(appID, reason).Inc()
}

// ObserveWAFEmergencySpare counts a check that ran on the gateway's spare
// emergency budget.
func (m *Metrics) ObserveWAFEmergencySpare(appID string) {
	if m == nil || m.wafEmergencySpare == nil {
		return
	}
	m.wafEmergencySpare.WithLabelValues(appID).Inc()
}

// ObserveWAFEmergencyCheck counts one in-path emergency rule check;
// seconds is recorded only for checks that ran (seconds > 0).
func (m *Metrics) ObserveWAFEmergencyCheck(outcome string, seconds float64) {
	if m == nil || m.wafEmergencyChecks == nil {
		return
	}
	m.wafEmergencyChecks.WithLabelValues(outcome).Inc()
	if seconds > 0 {
		m.wafEmergencySeconds.Observe(seconds)
	}
}

// ObserveWAFEmergencyMatch counts one request an emergency rule matched.
func (m *Metrics) ObserveWAFEmergencyMatch(appID, rule, action string) {
	if m == nil || m.wafEmergencyMatches == nil {
		return
	}
	m.wafEmergencyMatches.WithLabelValues(appID, rule, action).Inc()
}

// ObserveAICrawlerRequest counts one request whose User-Agent names an AI
// crawler. crawler is a catalog name, so the label set is closed.
func (m *Metrics) ObserveAICrawlerRequest(appID, crawler string) {
	if m == nil || m.aiCrawlerRequests == nil {
		return
	}
	m.aiCrawlerRequests.WithLabelValues(appID, crawler).Inc()
}

// ObserveEdgePenalty counts one penalty box decision.
func (m *Metrics) ObserveEdgePenalty(appID, outcome string) {
	if m == nil || m.edgePenalty == nil {
		return
	}
	m.edgePenalty.WithLabelValues(appID, outcome).Inc()
}

// Penalty box sharing stages for ObservePenaltyShareDelay.
const (
	PenaltyShareQueued     = "queued"
	PenaltySharePropagated = "propagated"
)

// ObservePenaltyShare counts one penalty box sharing operation.
func (m *Metrics) ObservePenaltyShare(op string, err error) {
	if m == nil || m.edgePenaltyShare == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	m.edgePenaltyShare.WithLabelValues(op, outcome).Inc()
}

// AddPenaltyShareDropped counts boxes left unshared at the queue bound.
func (m *Metrics) AddPenaltyShareDropped(n int64) {
	if m == nil || m.edgePenaltyShareDropped == nil || n <= 0 {
		return
	}
	m.edgePenaltyShareDropped.Add(float64(n))
}

// ObservePenaltyShareDelay records one box's delay at a sharing stage.
func (m *Metrics) ObservePenaltyShareDelay(stage string, d time.Duration) {
	if m == nil || m.edgePenaltyShareSeconds == nil {
		return
	}
	m.edgePenaltyShareSeconds.WithLabelValues(stage).Observe(max(d, 0).Seconds())
}

// ObserveEdgeAttackMode counts one request an app's attack mode decided.
func (m *Metrics) ObserveEdgeAttackMode(appID, outcome string) {
	if m == nil || m.edgeAttackMode == nil {
		return
	}
	m.edgeAttackMode.WithLabelValues(appID, outcome).Inc()
}

// ObserveEdgeChallenge counts one kind=challenge decision.
func (m *Metrics) ObserveEdgeChallenge(appID, outcome string) {
	if m == nil || m.edgeChallenge == nil {
		return
	}
	m.edgeChallenge.WithLabelValues(appID, outcome).Inc()
}

// SetEdgeChallengeKey records the key this gateway signs challenges with,
// so a fleet check can find gateways that refuse one another's passes.
func (m *Metrics) SetEdgeChallengeKey(keyID, source string) {
	if m == nil || m.edgeChallengeKeyInfo == nil || keyID == "" {
		return
	}
	m.edgeChallengeKeyInfo.WithLabelValues(keyID, source).Set(1)
}

// ObserveEdgeChallengeRaised counts one challenge page served at a raised
// difficulty.
func (m *Metrics) ObserveEdgeChallengeRaised(appID string) {
	if m == nil || m.edgeChallengeRaised == nil {
		return
	}
	m.edgeChallengeRaised.WithLabelValues(appID).Inc()
}

// ObserveWAFRuleMatch counts one CRS rule that scored in a detection.
func (m *Metrics) ObserveWAFRuleMatch(appID string, ruleID int) {
	if m == nil || m.wafRuleMatches == nil {
		return
	}
	m.wafRuleMatches.WithLabelValues(appID, strconv.Itoa(ruleID)).Inc()
}

func (m *Metrics) ObservePreAuthRateLimit(appID, outcome string) {
	if m == nil || m.preAuthRateLimited == nil {
		return
	}
	m.preAuthRateLimited.WithLabelValues(appID, outcome).Inc()
}

func (m *Metrics) ObservePreAuthPolicyShadow(appID, policy, outcome string) {
	if m == nil || m.preAuthPolicyShadow == nil {
		return
	}
	m.preAuthPolicyShadow.WithLabelValues(appID, policy, outcome).Inc()
}

// ObserveRateLimitDegraded records a failed authoritative central consume
// that fell back to a process-local bucket. Unknown scopes collapse to the
// closed "other" label so an error path cannot grow metric cardinality.
func (m *Metrics) ObserveRateLimitDegraded(scope string) {
	if m == nil || m.rateLimitDegraded == nil {
		return
	}
	switch scope {
	case "app", "account", "rule", "preauth":
	default:
		scope = "other"
	}
	m.rateLimitDegraded.WithLabelValues(scope).Inc()
}

// ObserveRateLimitLocalFallback records a central-mode request decided by the
// gateway's own bucket because the shared counter failed inside the outage
// grace (ADR-20261027173012).
func (m *Metrics) ObserveRateLimitLocalFallback(scope string) {
	if m == nil || m.rateLimitLocalFallback == nil {
		return
	}
	switch scope {
	case "app", "account", "rule":
	default:
		scope = "other"
	}
	m.rateLimitLocalFallback.WithLabelValues(scope).Inc()
}

// leaseScope closes the scope label of the leasing metrics.
func leaseScope(scope string) string {
	switch scope {
	case "app", "account", "rule":
		return scope
	}
	return "other"
}

// ObserveLeaseRequest records one central lease statement (ADR-1520).
func (m *Metrics) ObserveLeaseRequest(scope, result string) {
	if m == nil || m.rateLimitLeaseRequests == nil {
		return
	}
	switch result {
	case LeaseResultGranted, LeaseResultPartial, LeaseResultEmpty, LeaseResultFailed:
	default:
		return
	}
	m.rateLimitLeaseRequests.WithLabelValues(leaseScope(scope), result).Inc()
}

// ObserveLeaseTokens records n central tokens with one outcome (ADR-1520).
func (m *Metrics) ObserveLeaseTokens(scope, outcome string, n int) {
	if m == nil || m.rateLimitLeaseTokens == nil || n <= 0 {
		return
	}
	switch outcome {
	case LeaseTokensGranted, LeaseTokensSpent, LeaseTokensAllowance, LeaseTokensOverAdmitted, LeaseTokensExpired, LeaseTokensReturned:
	default:
		return
	}
	m.rateLimitLeaseTokens.WithLabelValues(leaseScope(scope), outcome).Add(float64(n))
}

// ObserveRateLimitSyncConsult records a request that waited for a central
// lease (ADR-1520).
func (m *Metrics) ObserveRateLimitSyncConsult(scope string) {
	if m == nil || m.rateLimitSyncConsults == nil {
		return
	}
	m.rateLimitSyncConsults.WithLabelValues(leaseScope(scope)).Inc()
}

// ObserveEdgeAnswered records a response completed by the gateway without an
// instance transition. kind is deliberately constrained to the M1 vocabulary
// so callers cannot create unbounded Prometheus label cardinality.
func (m *Metrics) ObserveEdgeAnswered(kind string) {
	if m == nil || m.edgeAnswered == nil {
		return
	}
	switch kind {
	case "favicon", "robots", "head":
		m.edgeAnswered.WithLabelValues(kind).Inc()
	}
}

// ObserveCORSPreflightEdge records a CORS OPTIONS response completed by the
// gateway before the request reaches an app instance. appID is the resolved
// app identifier used by the other per-app gateway metrics.
func (m *Metrics) ObserveCORSPreflightEdge(appID string) {
	if m == nil || m.corsPreflightEdge == nil || appID == "" {
		return
	}
	m.corsPreflightEdge.WithLabelValues(appID).Inc()
}

// ObserveHealthEdgeAnswered records a health probe completed without waking
// the app. It is intentionally not part of ObserveRequest.
func (m *Metrics) ObserveHealthEdgeAnswered(appID, outcome string) {
	if m == nil || m.healthEdgeAnswered == nil || appID == "" {
		return
	}
	if outcome != "healthy" && outcome != "unhealthy" {
		return
	}
	m.healthEdgeAnswered.WithLabelValues(appID, outcome).Inc()
}

// ObserveAccountRateLimit records a 429 outcome from the per-account
// limiter (ADR-040 / issue #292). Nil-receiver-safe — mirrors the
// ObserveWakeQueueWait / ObserveTLSOnDemandDenied pattern, unlike
// ObserveRateLimit (which the call site guards with `if h.metrics != nil`).
// Per-account 429s are the dashboard's primary abuse signal so the
// call site shouldn't have to remember the nil guard.
//
// accountID is routed through the bounded accountLabelSet (issue #278
// pattern from pkg/wire/metrics.go) before reaching the counter.
// Overflow past accountLabelSetCap collapses to "__other__" so the
// §12 panel stays bounded past customer-count growth; the literal
// label "anonymous" and the overflow "other" are passed through
// untouched so the closed (plan) pre-instantiated series keep working.
func (m *Metrics) ObserveAccountRateLimit(accountID, plan string) {
	if m == nil {
		return
	}
	if m.accountLabels != nil {
		accountID = m.accountLabels.admit(accountID)
	}
	m.accountRateLimited.WithLabelValues(accountID, plan).Inc()
}

// ObserveColdBoot records that this request caused a cold boot and observes
// the wake latency (request-received to first upstream byte). Issue #273 /
// ADR-042 renamed from ObserveColdWake; the gateway_cold_wake_total →
// gateway_cold_boot_total rename is intentional and not dual-emitted.
//
// PR #4 (ADR-092 §3.5) also observes the labelled per-node histogram
// `gateway_wake_latency_seconds_by_node`. The label value is the
// compute_node.id (UUID) — gatewayd-internal has no name cache on
// the wake path, and id is the durable shard key. nodeID=="" is
// possible only on a wake that lost its target (parked mid-wake);
// the labelled bucket "__unknown" preserves the observation
// without polluting the per-node quantiles — the unknown bucket
// is excluded from per-node PromQL by the obsNodeWakeLatency
// handler's matcher.

// ObserveLeaderBootstrapAbort (ADR-098 C7) records a detached-leader
// goroutine abort under the bootstrap cap. Closed (reason) set
// pre-instantiated in NewMetrics; nil-safe on the receiver.
func (m *Metrics) ObserveLeaderBootstrapAbort(reason string) {
	if m == nil {
		return
	}
	m.leaderBootstrapAborts.WithLabelValues(reason).Inc()
}

func (m *Metrics) ObserveColdBoot(appID string, latency time.Duration, nodeID string) {
	m.ObserveColdBootWithTrace(appID, latency, nodeID, "")
}

// ObserveColdBootWithTrace records a cold boot and its wake latency. When the
// request has a sampled OTel trace, the aggregate and per-node latency
// histograms receive the same trace_id exemplar so either dashboard view can
// be used to open the trace.
func (m *Metrics) ObserveColdBootWithTrace(appID string, latency time.Duration, nodeID, traceID string) {
	if m == nil {
		return
	}
	m.coldBoot.WithLabelValues(appID).Inc()
	observeWithTraceExemplar(m.wakeLatency, latency.Seconds(), traceID)
	if m.appWakeLatency != nil && appID != "" {
		observeWithTraceExemplar(m.appWakeLatency.WithLabelValues(appID), latency.Seconds(), traceID)
	}
	if m.wakeLatencyByNode == nil {
		return
	}
	label := nodeID
	if label == "" {
		label = "__unknown"
	}
	observeWithTraceExemplar(m.wakeLatencyByNode.WithLabelValues(label), latency.Seconds(), traceID)
}

// ObserveWakeRequestLatencyWithTrace records how long one caller waited from
// ingress to the first upstream byte when its request needed a wake, whether
// it admitted the wake or joined one already in flight.
func (m *Metrics) ObserveWakeRequestLatencyWithTrace(latency time.Duration, traceID string) {
	if m == nil || m.wakeRequestLatency == nil || latency < 0 {
		return
	}
	observeWithTraceExemplar(m.wakeRequestLatency, latency.Seconds(), traceID)
}

// ObservePlatformWakeWithTrace records the stricter public-beta boundary that
// starts when the gateway begins capacity admission. The legacy wake histogram
// intentionally keeps its ingress-to-first-byte contract for compatibility.
func (m *Metrics) ObservePlatformWakeWithTrace(latency time.Duration, traceID string) {
	if m == nil || m.platformWakeLatency == nil || latency < 0 {
		return
	}
	observeWithTraceExemplar(m.platformWakeLatency, latency.Seconds(), traceID)
}

// platformWakeExcludedStartupOOM is the gateway_platform_wake_excluded_total
// reason for a wake whose app ran out of memory while it booted.
const platformWakeExcludedStartupOOM = "startup_oom"

// platformWakeExcludedDeploymentSmoke is the
// gateway_platform_wake_excluded_total reason for a wake a deployment smoke
// verification admitted: it restores a candidate whose first-boot snapshot
// is still being captured, so its wait belongs to the deploy pipeline.
const platformWakeExcludedDeploymentSmoke = "deployment_smoke"

// platformWakeExcludedSnapshotGrace is the
// gateway_platform_wake_excluded_total reason for a wake schedd reported
// inside the snapshot grace: it cold-booted within api.PlatformWakeSnapshotGrace
// after its deployment's snapshot on that node stopped being usable, while
// the platform makes the snapshot again.
const platformWakeExcludedSnapshotGrace = "snapshot_grace"

// platformWakeExcludedFirstByteUnstamped is the
// gateway_platform_wake_excluded_total reason for a wake whose first upstream
// byte was never stamped (the proxy failed before response headers). Spec
// §6.3 ends the platform interval at that byte, so the wake has none; the
// fallback full-request duration would add the rest of the application
// response (ADR-20261219122834).
const platformWakeExcludedFirstByteUnstamped = "first_byte_unstamped"

// ObservePlatformWakeExcluded counts one admitted wake kept out of the
// platform wake histogram. Nil-safe.
func (m *Metrics) ObservePlatformWakeExcluded(reason string) {
	if m == nil || m.platformWakeExcluded == nil {
		return
	}
	m.platformWakeExcluded.WithLabelValues(reason).Inc()
}

// ObservePlatformWakeOverTarget counts a platform wake above the status
// page's wake p95 target for appID, so apid can tell whether a wake p95
// breach spans more than one account (ADR-20261219122834). Call it with the
// latency just observed in the platform wake histogram. Nil-safe; a wake at
// or under the target, or without an app, is not counted.
func (m *Metrics) ObservePlatformWakeOverTarget(appID string, latency time.Duration) {
	if m == nil || m.platformWakeOverTarget == nil || appID == "" {
		return
	}
	if latency <= time.Duration(api.StatusTargetWakeP95MS)*time.Millisecond {
		return
	}
	m.platformWakeOverTarget.WithLabelValues(appID).Inc()
}

// observeWithTraceExemplar keeps the exemplar path optional. Older/custom
// Prometheus observers may not implement ExemplarObserver; the measurement
// must still be recorded in that case. traceID is intentionally not a metric
// label because it is high-cardinality request metadata.
func observeWithTraceExemplar(observer prometheus.Observer, value float64, traceID string) {
	if traceID != "" {
		if exemplarObserver, ok := observer.(prometheus.ExemplarObserver); ok {
			exemplarObserver.ObserveWithExemplar(value, prometheus.Labels{"trace_id": traceID})
			return
		}
	}
	observer.Observe(value)
}

// ObserveWakeQueueWait records how long a request waited in the
// per-app wake queue before the gate released it (single-flight
// coalescing). Nil-safe so WakeGate can call it without branching.
//
// Deprecated: also observed via gateway_wake_phase_duration_seconds{phase="queue_wait"}.
// The scalar here stays for one release — dashboards migrate in
// the follow-up. ADR-098 C11.
func (m *Metrics) ObserveWakeQueueWait(d time.Duration) {
	if m == nil {
		return
	}
	m.wakeQueueWait.Observe(d.Seconds())
	// ADR-098 C11: dual-write into the labelled phase histogram so
	// dashboards querying the new name see the same series shape.
	m.wakePhaseDuration.WithLabelValues("queue_wait").Observe(d.Seconds())
}

// SetWakeAdmissionQueueDepth updates the bounded cross-app admission queue
// gauge. Unknown plan labels collapse to __other__ so a malformed app record
// cannot create an unbounded metric family.
func (m *Metrics) SetWakeAdmissionQueueDepth(plan string, depth int) {
	if m == nil {
		return
	}
	if plan != "free" && plan != "hobby" && plan != "pro" && plan != "scale" {
		plan = "__other__"
	}
	if depth < 0 {
		depth = 0
	}
	m.wakeAdmissionQueueDepth.WithLabelValues(plan).Set(float64(depth))
}

// ObserveWakeAdmission records one gateway-wide cold-wake admission result.
// Queue wait is recorded only when an app leader actually waited for a slot;
// immediate admissions and rejected requests do not distort the latency
// histogram.
func (m *Metrics) ObserveWakeAdmission(plan string, err error, queued bool, wait time.Duration) {
	if m == nil {
		return
	}
	if plan != "free" && plan != "hobby" && plan != "pro" && plan != "scale" {
		plan = "__other__"
	}
	m.wakeAdmissionTotal.WithLabelValues(plan, wakeAdmissionOutcome(err)).Inc()
	if queued && wait > 0 {
		m.wakeAdmissionWait.WithLabelValues(plan).Observe(wait.Seconds())
	}
}

// ObserveWakeAdmissionPreempt records one lower-tier leader bypassed by a
// higher-tier leader entering the bounded queue. Plan labels are closed so a
// malformed legacy record cannot expand the metric family.
func (m *Metrics) ObserveWakeAdmissionPreempt(fromPlan, toPlan string) {
	if m == nil {
		return
	}
	fromPlan = normalizeWakeAdmissionPlan(fromPlan)
	toPlan = normalizeWakeAdmissionPlan(toPlan)
	m.wakeAdmissionPreemptTotal.WithLabelValues(fromPlan, toPlan).Inc()
}

func normalizeWakeAdmissionPlan(plan string) string {
	switch plan {
	case "free", "hobby", "pro", "scale":
		return plan
	default:
		return "__other__"
	}
}

// observeTrafficFenceOff counts a request served with the revocation fence
// switched off. path is public_http or managed_service.
func (m *Metrics) observeTrafficFenceOff(path string) {
	if m == nil || m.trafficFenceOff == nil {
		return
	}
	if path != "public_http" && path != "managed_service" {
		path = "other"
	}
	m.trafficFenceOff.WithLabelValues(path).Inc()
}

// trafficRefusalReasons are the refusal values a sealed decision can carry;
// anything else is reported as "other" so the label family stays bounded.
var trafficRefusalReasons = map[string]bool{
	"deadline": true, "rate_limited": true, "rate_limit_unavailable": true, "security_revoked": true,
	"security_unavailable": true, "policy_unavailable": true, "capacity": true, "identity": true,
	"authorization": true, "circuit": true, "node_capacity": true, "node_admission_unavailable": true,
}

// observeTrafficDecision counts a sealed refused or deadline decision. It runs
// once per public request and once per managed service call.
func (m *Metrics) observeTrafficDecision(decision trafficDecisionSnapshot) {
	if m == nil || m.trafficRefusals == nil || decision.refusal == "" || decision.outcome != "refused" && decision.outcome != "deadline" {
		return
	}
	path := decision.path
	if path != "public_http" && path != "managed_service" {
		path = "other"
	}
	reason := decision.refusal
	if !trafficRefusalReasons[reason] && !strings.HasSuffix(reason, "_response") {
		reason = "other"
	}
	m.trafficRefusals.WithLabelValues(path, reason).Inc()
}

// ObserveConcurrencyThrottled records an app-local saturation outcome. Empty
// or unknown modes are normalized to queue so malformed legacy state cannot
// create an unbounded label family.
func (m *Metrics) ObserveConcurrencyThrottled(app, mode string) {
	if m == nil || app == "" {
		return
	}
	if mode != api.ConcurrencyOverflowDrop {
		mode = api.ConcurrencyOverflowQueue
	}
	m.concurrencyThrottled.WithLabelValues(app, mode).Inc()
}

func (m *Metrics) SetConcurrencyQueueDepth(app, plan string, depth int) {
	if m == nil || app == "" || m.concurrencyQueueDepth == nil {
		return
	}
	m.concurrencyQueueDepth.WithLabelValues(app, normalizeWakeAdmissionPlan(plan)).Set(float64(max(depth, 0)))
}

func (m *Metrics) ObserveConcurrencyQueueWait(app, plan, outcome string, d time.Duration) {
	if m == nil || app == "" || m.concurrencyQueueWait == nil {
		return
	}
	switch outcome {
	case "admitted", "full", "timeout", "canceled":
	default:
		outcome = "error"
	}
	if d < 0 {
		d = 0
	}
	m.concurrencyQueueWait.WithLabelValues(app, normalizeWakeAdmissionPlan(plan), outcome).Observe(d.Seconds())
}

// ObserveWakePhase records a single phase-decomposed wake boundary
// measurement (ADR-098 C11). phase ∈ {"queue_wait", "coordinator_wait",
// "schedd_admit", "vmmd_wake", "guest_ready", "cold_fallback_reason",
// "pre_admission", "scheduler_wake", "target_publication",
// "post_publication", "internal_proxy"}.
// Closed set is pre-instantiated in NewMetrics. Nil-safe so the
// gateway hot path doesn't branch.
func (m *Metrics) ObserveWakePhase(phase string, d time.Duration) {
	if m == nil {
		return
	}
	m.wakePhaseDuration.WithLabelValues(phase).Observe(d.Seconds())
}

// ObserveWakeLocality increments the wake-locality counter for the
// given outcome (PR scale-out readiness). outcome ∈ {local_snapshot,
// local_coldboot} today; unknown values fall through to Prometheus's
// default behaviour (a new label tuple surfaces in /metrics but the
// dashboard panel never queries for them). Nil-safe so the Handler
// hot path doesn't need a nil guard — mirrors ObserveWakeQueueWait
// and ObserveTLSOnDemandDenied. Only call from paths that actually
// admitted an instance; warm requests and at-capacity benign
// outcomes should NOT invoke this so the metric answers "what
// fraction of admissions were local?" not "what fraction of
// requests were local?".
func (m *Metrics) ObserveWakeLocality(outcome string) {
	if m == nil {
		return
	}
	m.wakeLocality.WithLabelValues(outcome).Inc()
}

// ObserveEdgeRuleMatch (ADR-089 PR 3) increments the edge-rule
// matcher counter. kind is the EdgeRuleKind (route today; PR 4-7
// extend), outcome ∈ {match, miss, blocked}. The label tuples are
// pre-instantiated at boot in NewMetrics so the §12 dashboard panel
// "edge rule match rate" surfaces from first scrape — see the
// tlsOnDemandDenied / wakeLocality pre-instantiation loop above.
// Nil-safe so the Handler hot path doesn't need a nil guard.
// "match" is fired only when a rule substituted the inbound App
// end-to-end; "blocked" is fired only on cross-account attempts
// (defense-in-depth on top of the apid create-time same-account
// guarantee); "miss" is fired on a clean miss (no rule for the
// host, or no rule whose path/method matched). PR 4-7 will call
// this with additional kind values from their own match paths.
func (m *Metrics) ObserveEdgeRuleMatch(kind, outcome string) {
	if m == nil {
		return
	}
	m.edgeRuleMatch.WithLabelValues(kind, outcome).Inc()
}

// SetEdgeRuleLoadedGeneration exposes the fleet policy generation applied by
// this process. The metric is node-scoped by the scrape target, so no dynamic
// label is needed.
func (m *Metrics) SetEdgeRuleLoadedGeneration(generation int64) {
	if m == nil || m.edgeRuleLoadedGeneration == nil {
		return
	}
	m.edgeRuleLoadedGeneration.Set(float64(generation))
}

// SetEdgeRuleConvergingHosts exposes how many hostnames have a pending change.
func (m *Metrics) SetEdgeRuleConvergingHosts(count int) {
	if m == nil || m.edgeRuleConvergingHosts == nil {
		return
	}
	m.edgeRuleConvergingHosts.Set(float64(count))
}

// SetEdgeRuleGenerationLag exposes whether this gateway has acknowledged the
// newest prepared generation. It reaches zero only after apply or abort.
func (m *Metrics) SetEdgeRuleGenerationLag(lag int64) {
	if m == nil || m.edgeRuleGenerationLag == nil {
		return
	}
	if lag < 0 {
		lag = 0
	}
	m.edgeRuleGenerationLag.Set(float64(lag))
}

// SetEdgeRuleListenerHeartbeat records a successful edge listener heartbeat.
func (m *Metrics) SetEdgeRuleListenerHeartbeat(at time.Time) {
	if m == nil || m.edgeRuleListenerHeartbeat == nil {
		return
	}
	m.edgeRuleListenerHeartbeat.Set(float64(at.Unix()))
}

// ObserveEdgeRuleApply (ADR-091 hardening PR-A) increments the
// apply-path counter. kind is the EdgeRuleKind; result is one of
// {success, error}. Distinct from ObserveEdgeRuleMatch, which counts
// the matcher's pick — a rule can match and still fail at apply time.
// Nil-safe so the Handler hot path doesn't need a nil guard. PR #4
// does not extend the result set; future error subclasses (e.g.
// "jwks_expired", "ip_empty") require a new metric to keep cardinality
// bounded (the §12 panel queries on {result=success}/{result=error}).
func (m *Metrics) ObserveEdgeRuleApply(kind, result string) {
	if m == nil {
		return
	}
	m.edgeRuleApply.WithLabelValues(kind, result).Inc()
}

// ObservePublicAuthConfigError increments the bounded counter for a request
// rejected because its public-auth mode is not safe to interpret. Unknown
// reasons collapse into the closed "unknown_mode" bucket.
func (m *Metrics) ObservePublicAuthConfigError(reason string) {
	if m == nil || m.publicAuthConfigErrors == nil {
		return
	}
	switch reason {
	case "empty_mode", "unknown_mode":
	default:
		reason = "unknown_mode"
	}
	m.publicAuthConfigErrors.WithLabelValues(reason).Inc()
}

// ObserveEdgeRuleValidateFailure (issue #975 #3 / Mega-Foundation #979-a
// / ADR-128 §5) increments the kind=validate failure counter. mode is
// the rule's validate_mode (observe|warn|block); reason is the
// bounded taxonomy from pkg/edgevalidate (required_missing |
// type_mismatch | additional_properties_not_allowed |
// enum_violation | format_violation | other). The metric is
// incremented in every mode — the reject decision is independent and
// handled by the handler. Nil-safe so the Handler hot path doesn't
// need a nil guard, mirroring ObserveEdgeRuleMatch /
// ObserveEdgeRuleApply above. Unknown mode values are coerced to
// "other" so a malformed wire payload cannot add a new label tuple
// and break the §12 dashboard panel.
//
// ADR-128 §5 — both the deprecated
// gateway_edge_rule_validate_failures_total{mode, reason} counter
// (legacy dashboards) AND the new gateway_validate_failures_total
// {app_id, rule_id, mode, reason} counter are incremented on each
// call. The legacy counter is shadow-emitted for one release, then
// dropped. The (appID, ruleID) pair is admitted through ruleLabelSet
// (cap 256 per app; overflow → "__other__") so the new metric's
// rule_id axis stays bounded. Pass appID=""/ruleID="" if the caller
// cannot supply them (defensive — the handler always does); the
// ruleLabel helper coerces empty inputs to "__other__".
func (m *Metrics) ObserveEdgeRuleValidateFailure(appID, ruleID, mode, reason string) {
	if m == nil {
		return
	}
	switch mode {
	case "observe", "warn", "block":
	default:
		mode = reasonOther
	}
	switch reason {
	case "required_missing",
		"type_mismatch",
		"additional_properties_not_allowed",
		"enum_violation",
		"format_violation":
	default:
		reason = reasonOther
	}
	// Legacy counter (ADR-128 §5 deprecation window).
	m.edgeRuleValidateFailures.WithLabelValues(mode, reason).Inc()
	// Canonical counter — rule_id is admitted through the
	// per-app set so the Prometheus series set stays bounded.
	resolvedRule := m.ruleLabel(appID, ruleID)
	m.validateFailures.WithLabelValues(appID, resolvedRule, mode, reason).Inc()
}

// ruleLabel exposes the per-app admission set as a Metrics
// method so callers don't need to know the underlying type. Safe
// on a nil receiver — returns the input unchanged for the daemon
// paths that don't wire Metrics (unit tests, see pkg/gateway
// test fixtures). Mirrors OpsMetrics.boxLabel
// (pkg/wire/metrics.go:5966).
func (m *Metrics) ruleLabel(appID, ruleID string) string {
	if m == nil || m.ruleLabels == nil {
		return ruleID
	}
	return m.ruleLabels.admit(appID, ruleID)
}

// ObserveRouteConsumerThrottleDecision (ADR-104, issue #881 Phase 3)
// increments the per-consumer throttle decision counter. Called
// from applyEdgeRuleThrottle after the AllowWithConsumerKey result
// is in. kind is the resolved KeyBy dimension
// (pkg/api.ThrottleKeyByNone | ...APIKey | ...JWTSubject | ...JWTClaim)
// — normalised to the closed set, with "" coerced to "none" so an
// empty wire payload doesn't add a new label tuple. outcome is
// one of {admit, throttle, anonymous} — anonymous is the
// authn-missing path on a per-consumer rule, a misconfiguration
// signal for the dashboard. Nil-safe.
func (m *Metrics) ObserveRouteConsumerThrottleDecision(kind, outcome string) {
	if m == nil {
		return
	}
	if kind == "" {
		kind = "none"
	}
	m.routeConsumerThrottleDecisions.WithLabelValues(kind, outcome).Inc()
}

// ObserveInternalAuthMatch (ADR-119) increments the
// apps.public_auth_mode='internal_only' verification outcome
// counter. Called from Handler.applyIngressInternalSvc (and the
// parallel SynthServer.applyIngressInternalSvc at synth.go:300,
// :340, :617) after the gate runs. outcome is one of
// {matched, blocked} — the closed set pre-instantiated at boot.
// Round-2 peer-review (#6) removed the dead `bypass_stripped`
// label. An unknown outcome is coerced to "blocked" so a future
// regression that ships a new outcome string does not blow up
// the §12 dashboard chip on first contact (same fallback
// posture as ObserveEdgeRuleMatch). Nil-safe.
func (m *Metrics) ObserveInternalAuthMatch(outcome string) {
	if m == nil {
		return
	}
	switch outcome {
	case "matched", "blocked":
		// known
	default:
		outcome = "blocked"
	}
	m.internalAuthMatch.WithLabelValues(outcome).Inc()
}

// ObserveEdgeRuleCompileError (ADR-091 hardening PR-A) increments the
// compile-time error counter. Called from
// cmd/gatewayd-internal/edge_rules.go::warnPathGlobErrs when a rule's
// glob/path/CIDR failed to parse at boot. kind is one of the seven
// shipped kinds; the loader dropped the offending rule and is serving
// traffic without it. Nil-safe so the loader doesn't need a nil guard.
func (m *Metrics) ObserveEdgeRuleCompileError(kind string) {
	if m == nil {
		return
	}
	m.edgeRuleCompileError.WithLabelValues(kind).Inc()
}

// ObserveEdgeRuleLoad counts one read of a host's edge-rule set by outcome
// (loaded, last_known, failed). Nil-safe.
func (m *Metrics) ObserveEdgeRuleLoad(outcome string) {
	if m == nil {
		return
	}
	m.edgeRuleLoad.WithLabelValues(outcome).Inc()
}

// ObserveAppMaintenance (ADR-091 amendment / §4.1.2.0) increments
// the coarse-gate apps.maintenance_mode short-circuit counter.
// plan is the matched app's plan (Free|Hobby|Pro|Scale). The
// counter is closed-set bounded by the pre-instantiation loop
// above; an unknown plan still emits (the metric accepts any label
// value) but only the four canonical plans surface in the §12
// dashboard panel. Nil-safe so the Handler hot path doesn't need
// a nil guard.
func (m *Metrics) ObserveAppMaintenance(plan string) {
	if m == nil {
		return
	}
	m.appMaintenance.WithLabelValues(plan).Inc()
}

// ObserveMirrorDispatched (issue #72 / ADR-124 PR-A3) increments
// the gateway_mirror_dispatched_total counter with a closed
// `result` vocabulary:
//
//	ok | mirror_5xx | status_diff | body_diff | cap_at_max |
//	sched_error | slot_store_error | mirror_roundtrip_error |
//	build_request_error.
//
// Dashboard readers and alerts MUST treat unknown result values as
// a bug — see the metric's doc-comment for the closed set.
// rule_id cardinality is bounded by Limits.MirrorTargetsPerApp ≤ 3.
func (m *Metrics) ObserveMirrorDispatched(appID, ruleID, result string) {
	if m == nil || appID == "" || ruleID == "" || result == "" {
		return
	}
	m.mirrorDispatched.WithLabelValues(appID, ruleID, result).Inc()
}

// ObserveMirrorLatency (issue #72 / ADR-124 PR-A3) records one
// per-mirror-invocation round-trip duration under the
// gateway_mirror_latency_seconds histogram. Caller is the dispatch
// goroutine in pkg/gateway/mirror_dispatch.go after the upstream
// round-trip returns (success or failure). nil-receiver safe.
func (m *Metrics) ObserveMirrorLatency(appID, ruleID string, seconds float64) {
	if m == nil || appID == "" || ruleID == "" {
		return
	}
	m.mirrorLatency.WithLabelValues(appID, ruleID).Observe(seconds)
}

// ObserveMirrorBodyDiff (issue #72 / ADR-124 PR-A3) increments the
// drift counter when sha256(mirror_body) != sha256(source_body).
// Feeds the §12 mirror_drift_rate alert (ADR-127-style precedent:
// pkg/gateway/metrics.go::v2mmd_wake_failure_total).
func (m *Metrics) ObserveMirrorBodyDiff(appID, ruleID string) {
	if m == nil || appID == "" || ruleID == "" {
		return
	}
	m.mirrorBodyDiff.WithLabelValues(appID, ruleID).Inc()
}

// ObserveWakeSnapshotTier (issue #470 / PR #470-FU-B) increments
// the per-wake snapshot-tier counter. tier ∈ {warm, init, cold};
// the engine sets tier on the wake outcome (PR #470-FU-A) and the
// handler increments here. The dashboard panel "p50 wake latency
// by snapshot tier" joins this counter with the wake-latency
// histogram on the wake completion time (the histogram is
// unlabeled by tier to keep cardinality bounded). The counter
// itself is bounded to 3 label values so the panel query is
// safe. Empty tier falls back to "init" — the engine's default
// tier when the snapshot is mid-creation or the wake outcome is
// the legacy (pre-#470) parked-then-restored path. Nil-safe so
// the Handler hot path doesn't need a nil guard.
func (m *Metrics) ObserveWakeSnapshotTier(tier string) {
	if m == nil {
		return
	}
	if tier == "" {
		tier = tierInit
	}
	m.wakeSnapshotTier.WithLabelValues(tier).Inc()
}

// TouchComputeNodeChangedSubscriber bumps the subscriber-liveness gauge
// by 1. Called every `subscriberHeartbeatInterval` (30s, see
// cmd/gatewayd-internal/nodecache.go) by the heartbeat goroutine that mirrors
// StartCertExpiryRefresher. The gauge value is monotonically
// increasing until the heartbeat goroutine ends (ctx cancel / channel
// close / initial subscribe failure) — the freeze is the "I'm stale"
// signal. The exact value is irrelevant; the alert cares about
// "frozen or still 0", not "=N". Gauge starts unset (Prometheus drops
// NaN) so the panel row is absent before the first tick; the
// freeze-detection rule will handle absent correctly the same way it
// does for gateway_tls_cert_expiry_seconds.
//
// The Prometheus rule itself (window, expression, severity) is ops
// wiring and out of scope for this PR. The hook is the
// observability point.
//
// Nil-safe: cmd/gatewayd-internal/tests may pass a nil *Metrics. Production
// passes deps.metrics which is always non-nil after NewMetrics.
func (m *Metrics) TouchComputeNodeChangedSubscriber() {
	if m == nil || m.computeNodeChangedSubscriberAlive == nil {
		return
	}
	m.computeNodeChangedSubscriberAlive.Inc()
}

// TopTenantRPSEmit drives the gateway_top_tenant_rps gauge from
// the sampler goroutine. topN is the sorted (id, rps) slice
// produced by the sampler; "other" is the overflow bucket rps.
// Called once per 5s tick; nil-safe.
//
// The sampler in cmd/gatewayd-internal/topn.go runs a local topAccountSet
// (mirroring pkg/wire/topn.go) and computes the top-N from its
// own snapshot. It passes the resulting (id, rps) list here
// rather than a closure because the gateway side has no
// topAccountSet of its own to query. Same cardinality bound
// (cap + 1) applies — the sampler caps the slice length before
// calling this method.
//
// Returns the number of series emitted.
func (m *Metrics) TopTenantRPSEmit(topN []TopNEntry, otherRPS float64) int {
	if m == nil || m.topTenantRPS == nil {
		return 0
	}
	for _, e := range topN {
		m.topTenantRPS.WithLabelValues(e.ID).Set(e.RPS)
	}
	m.topTenantRPS.WithLabelValues("other").Set(otherRPS)
	return len(topN) + 1
}

// TopNEntry is the (id, rps) tuple the gateway sampler passes to
// Metrics.TopTenantRPSEmit. Defined here (not in the sampler)
// because the gateway Metrics surface owns the gauge and the
// sampler just feeds it.
type TopNEntry struct {
	ID  string
	RPS float64
}

// SetQueueDepth records the current wake-queue depth for an
// (app, account_id) pair. account_id is admitted via the
// accountLabelSet primitive (pkg/gateway/account_label_set.go)
// so the gauge's cardinality stays bounded at accountLabelSetCap
// (=10_000) + the "__other__" overflow bucket. account_id="" or
// unknown IDs collapse to "__other__" so test code paths and
// pre-resolution emit windows don't mint a fresh series.
//
// The pre-instantiation loop at PreInstantiateAccountLabels
// surfaces the `account_id="__other__"` row for every known app
// at boot so the §12 panel renders zero rows from process start;
// real account_id rows appear on the first Wait for that app.
func (m *Metrics) SetQueueDepth(appID, accountID string, depth int) {
	if accountID == "" {
		accountID = "__other__"
	}
	m.queueDepth.WithLabelValues(appID, accountID).Set(float64(depth))
}

// SetWakeQueueDepth records the plan-labelled per-app wake backlog. Plan is
// normalized to the closed matrix so malformed legacy data cannot create an
// unbounded label family.
func (m *Metrics) SetWakeQueueDepth(appID, plan string, depth int) {
	if m == nil || appID == "" {
		return
	}
	m.wakeQueueDepth.WithLabelValues(appID, normalizeWakeAdmissionPlan(plan)).Set(float64(max(depth, 0)))
}

// PreInstantiateQueueDepth surfaces the `__other__` overflow row
// for the given app at boot, so the §12 wake-queue panel renders
// a zero-depth series from process start. Real account_id rows
// appear on the first Wait. Called from main once the metrics
// bundle + App registry are wired.
func (m *Metrics) PreInstantiateQueueDepth(appID string) {
	m.queueDepth.WithLabelValues(appID, "__other__").Set(0)
}

// ObserveTLSOnDemandDenied increments the per-reason counter that backs
// gateway_tls_on_demand_denied_total (ADR-024 H3). reason ∈ {allowlist,
// dns01, token}; unknown reasons fall through to the
// prometheus.NewCounterVec default behaviour (a new labelled series
// surfaces in /metrics but the operator panel never queries for them).
// Called from pkg/gateway/tls_wire.go's allowlistToDecisionFunc — today
// only with reason="allowlist"; the dns01 + token branches are wired in
// the H3.b follow-up that bridges certmagic's ACME-issuer logger. Safe
// on a nil receiver so callers running outside the daemon (tests with a
// stub Metrics) don't need a nil-check at every call site; matches the
// ObserveBuildCount / SetResidentGBPerCustomer nil-safe precedent.
func (m *Metrics) ObserveTLSOnDemandDenied(reason string) {
	if m == nil {
		return
	}
	m.tlsOnDemandDenied.WithLabelValues(reason).Inc()
}

// ObserveTenantSurfaceCert (ADR-100 / issue #879) increments the
// per-surface cert-remint counter. result ∈ {issued, failed,
// skipped} (skipped = no verified hostnames / soft-deleted
// surface / unsupported cert_kind — paths that never reach the
// CA). kind ∈ {per_host_san, shared_wildcard}. nil-safe so the
// pkg/gateway cert-issuer path can be exercised by tests that
// don't wire a full Metrics — same pattern as
// ObserveTLSOnDemandDenied above.
func (m *Metrics) ObserveTenantSurfaceCert(result, kind string) {
	if m == nil {
		return
	}
	m.tenantSurfaceCert.WithLabelValues(result, kind).Inc()
}

// SetTLSCertExpiry writes the smallest remaining lifetime across cached
// certs on disk to the gateway_tls_cert_expiry_seconds gauge (ADR-024
// H3, closed in PR #345). d is the time delta to the soonest-expiring
// cert — positive when at least one cert is on disk and unexpired,
// negative when a cert is already past its NotAfter (the page rule
// fires regardless of sign). Callers must NOT touch the gauge when
// there are no certs; the prometheus.Gauge default is "no series",
// and Prometheus's `<` comparator against a missing series returns
// false (so the alert is silent pre-first-mint). Refreshed every 5 min
// by StartCertExpiryRefresher (see pkg/gateway/cert_expiry.go). Safe
// on a nil receiver.
// TrackGeoIPDatabase installs the function geoip_db_build_timestamp_seconds
// reads at scrape time: the loaded country database's build time, zero when
// none is loaded.
func (m *Metrics) TrackGeoIPDatabase(builtAt func() time.Time) {
	if m == nil {
		return
	}
	m.geoipDBBuiltAtMu.Lock()
	m.geoipDBBuiltAtFn = builtAt
	m.geoipDBBuiltAtMu.Unlock()
}

func (m *Metrics) geoipDBBuildTimestamp() float64 {
	m.geoipDBBuiltAtMu.RLock()
	builtAt := m.geoipDBBuiltAtFn
	m.geoipDBBuiltAtMu.RUnlock()
	if builtAt == nil {
		return math.NaN()
	}
	t := builtAt()
	if t.IsZero() {
		return math.NaN()
	}
	return float64(t.Unix())
}

func (m *Metrics) SetTLSCertExpiry(d time.Duration) {
	if m == nil {
		return
	}
	m.tlsCertExpiry.Set(d.Seconds())
}

// ObserveHostCertExpiry writes the remaining lifetime for one host to
// the gateway_tls_cert_expiry_by_host_seconds gauge (Finding 2).
// hostname is routed through m.hostnameLabels.admit() before reaching
// the gauge; overflow collapses to hostname="__other__". The gauge
// value semantics mirror SetTLSCertExpiry: positive for a not-yet-
// expired cert, negative for an expired one (the per-host page rule
// fires regardless of sign).
//
// Records the (hostname, kind) tuple in m.hostKinds so the stale-
// delete path on subsequent ticks can target the exact tuple (the
// hostnameLabelSet is hostname-keyed only and cannot recover the
// kind later).
//
// kind ∈ {wildcard, ondemand, unknown}. Safe on a nil receiver.
func (m *Metrics) ObserveHostCertExpiry(hostname, kind string, d time.Duration) {
	if m == nil {
		return
	}
	if m.hostnameLabels != nil {
		hostname = m.hostnameLabels.admit(hostname)
	}
	m.tlsCertExpiryByHost.WithLabelValues(hostname, kind).Set(d.Seconds())
	if m.hostKinds != nil {
		m.hostKinds[hostname] = kind
	}
}

// DeleteHostCertExpiry removes a (hostname, kind) series from the
// gateway_tls_cert_expiry_by_host_seconds gauge (Finding 2). Used
// by the cert-expiry refresher to drop stale-host series on every
// walk: a host that was present in tick N but absent in tick N+1
// must not carry a stale value into the next tick, so the gauge
// series is deleted (DeleteLabelValues is the Prometheus-canonical
// way to drop a labelled series — exposition drops absent series
// entirely, so the alert's < expression returns false).
//
// hostname is routed through m.hostnameLabels.admit() before the
// delete so the call matches the same label tuple the original
// ObserveHostCertExpiry would have written. Also forgets the
// (hostname, kind) tuple in m.hostKinds. Safe on a nil receiver;
// idempotent on a non-existent series (DeleteLabelValues returns
// false but does not error).
func (m *Metrics) DeleteHostCertExpiry(hostname, kind string) {
	if m == nil {
		return
	}
	if m.hostnameLabels != nil {
		hostname = m.hostnameLabels.admit(hostname)
	}
	m.tlsCertExpiryByHost.DeleteLabelValues(hostname, kind)
	if m.hostKinds != nil && m.hostKinds[hostname] == kind {
		delete(m.hostKinds, hostname)
	}
}

// ObserveCertExpiryRefresherWalkResult increments the
// gateway_tls_cert_expiry_refresher_walk_complete_total counter for
// the result ∈ {complete, partial, empty}. The refresher calls this
// once per tick. Safe on a nil receiver so unit tests can omit the
// metric bundle without nil-guarding every call site.
func (m *Metrics) ObserveCertExpiryRefresherWalkResult(result string) {
	if m == nil {
		return
	}
	m.tlsCertExpiryRefresherWalkComplete.WithLabelValues(result).Inc()
}

// requestLogger is a one-line structured slog request logger used by Handler.
// Built as a type so tests can replace WithLogger.
type requestLogger struct{ log *slog.Logger }

func (l *requestLogger) Log(appID, code string, latency time.Duration, cold bool, requestID string) {
	if l == nil || l.log == nil {
		return
	}
	// requestID flows from the x-faas-request-id HTTP header (pkg/gateway/observability.go:requestIDFrom)
	// and is therefore attacker-controllable. Strip CR/LF/NUL/DEL before logging so a forged
	// header cannot smuggle a new log line into the stream. appID and code are server-generated
	// (UUIDs / HTTP status class digit) and need no sanitization.
	//
	// codeql[go/log-injection] false-positive: logsanitize.Field is not in CodeQL's sanitizer model
	// (the query only recognizes inline strings.ReplaceAll), but it does strip the injection bytes
	// at runtime — matching the defense-in-depth precedent set for the synth RPC (47d5531).
	fields := []any{
		"app_id", appID,
		"code", code,
		"latency_ms", latency.Milliseconds(),
		"cold", cold,
		"request_id", logsanitize.Field(requestID),
	}
	if requestLogLevel(code, cold) == slog.LevelInfo {
		l.log.Info("gateway_request", fields...)
		return
	}
	l.log.Debug("gateway_request", fields...)
}

// requestLogLevel is the level requestLogger.Log writes a request at: a warm
// 2xx at Debug, anything else at Info.
func requestLogLevel(code string, cold bool) slog.Level {
	if cold || len(code) != 3 || code[0] != '2' {
		return slog.LevelInfo
	}
	return slog.LevelDebug
}

// Issue #676 / ADR-080 follow-up, PR-B: closed-set label constants
// for the gateway_ws_* Prometheus surface. Defining the sets here
// — alongside the per-Handler Metrics type — means the constructor
// pre-instantiate loop and the runtime helper methods share the
// same source of truth. Adding a fourth outcome or a third
// direction requires a deliberate constant edit; the alternative
// (string literals scattered across pkg/gateway + handler.go) is
// how §12 dashboard naming conventions get silently out of sync
// with the metric names.
type WSOutcome string

const (
	// WSOutcomeAccepted — request cleared the three-input gate
	// (isUpgradeRequest + plan allowed + h.rawByNode wired) and
	// the raw forwarder accepted the stream. The session
	// duration histogram and the byte counters both fire on
	// this outcome.
	WSOutcomeAccepted WSOutcome = "accepted"
	// WSOutcomePlanDenied — Plan.WebSocketResponseAllowed()
	// returned false (Free plan). Surfaced by both the request-
	// time 501 (pkg/gateway/handler.go writeWebSocketNotAllowed)
	// and the PATCH-time 403
	// (cmd/apid/handlers_ext.go:261-268).
	WSOutcomePlanDenied WSOutcome = "plan_denied"
	// WSOutcomeBridgeDisabled — either the
	// FAAS_GATEWAY_RAW_STREAM_ENABLED=false kill switch
	// (cmd/gatewayd-internal/run.go: PR-A) or h.rawByNode==nil
	// in tests. Surfaced as the forwarderMissing=true branch of
	// writeWebSocketNotAllowed with the same 501 +
	// x-faas-error-reason: websocket_not_on_plan response shape.
	WSOutcomeBridgeDisabled WSOutcome = "bridge_disabled"
	// WSOutcomeInitFailed — rawStreamOnceWithEvents failed to
	// open the bidi ForwardRawStream or send the init frame
	// (the gRPC dial refused, the box lost its mTLS cert, or
	// the bridge binary is missing). Distinct from
	// client_disconnect because the failure happens BEFORE
	// any bytes flow; the byte counters stay at zero.
	WSOutcomeInitFailed WSOutcome = "init_failed"
	// WSOutcomeUpstreamUnavailable — vmmd returned
	// codes.Unavailable mid-session (the box crashed, the
	// bridge binary lost its netns handle, etc.). Surfaced
	// as 503 + body="upstream unavailable" from the
	// receiver loop.
	WSOutcomeUpstreamUnavailable WSOutcome = "upstream_unavailable"
	// WSOutcomeClientDisconnect — the customer closed the
	// connection mid-stream (TCP FIN before EOF on the
	// body-copy goroutine). This is the normal-session-end
	// case for WS clients; the panel
	// rate(gateway_ws_session_duration_seconds{outcome=
	// "client_disconnect"}) is the customer-side churn signal.
	WSOutcomeClientDisconnect WSOutcome = "client_disconnect"
)

type WSDirection string

const (
	// WSDirectionTx — bytes flowing customer → guest
	// (request body + the raw HTTP request line + headers
	// that the raw bridge carries verbatim). Incremented in
	// the body-copy goroutine at
	// pkg/gateway/forwardproxy.go:~558.
	WSDirectionTx WSDirection = "tx"
	// WSDirectionRx — bytes flowing guest → customer
	// (response body + the raw HTTP status line + headers
	// that the bridge pipes back). Incremented in the
	// receiver loop at pkg/gateway/forwardproxy.go:~651.
	// Raw-stream egress bytes ALSO flow through the
	// per-instance egress ring via
	// egressSink.RecordResponseBytes (PR-C follow-up) so
	// usage_minutes.tx_bytes reflects WS workloads without a
	// separate meterd surface.
	WSDirectionRx WSDirection = "rx"
)

// IncWSUpgrade (issue #676 / ADR-080 follow-up, PR-B) bumps the
// {plan, outcome}-labeled gateway_ws_upgrade_total counter at the
// cmd/gatewayd-internal three-input gate
// (pkg/gateway/handler.go:2899). Caller passes the resolved plan
// (Free/Hobby/Pro/Scale from api.Plans) and one of the WSOutcome
// constants. The closed label set is pre-instantiated at boot
// (see NewMetrics) so this call always returns a real counter;
// nil only if m itself is nil (callers in the pre-metrics test
// corpus use nil-safe wrap patterns).
func (m *Metrics) IncWSUpgrade(plan string, outcome WSOutcome) {
	if m == nil {
		return
	}
	m.wsUpgradeTotal.WithLabelValues(plan, string(outcome)).Inc()
}

// IncServicePreviewToProduction records one preview-to-production internal
// call. nil-safe.
func (m *Metrics) IncServicePreviewToProduction() {
	if m == nil {
		return
	}
	m.servicePreviewToProduction.Inc()
}

// IncServicePreviewToPreview records one service call resolved inside the
// caller's pull-request preview scope. nil-safe.
func (m *Metrics) IncServicePreviewToPreview() {
	if m == nil {
		return
	}
	m.servicePreviewToPreview.Inc()
}

// ServiceCallOutcome is the closed label set for gateway_service_call_total.
// Declared alongside the helper so the constructor's pre-instantiate loop and
// the runtime call sites share one source of truth.
type ServiceCallOutcome string

const (
	// ServiceCallForwarded — the target was already warm.
	ServiceCallForwarded ServiceCallOutcome = "forwarded"
	// ServiceCallWoken — the target was parked; a wake produced a replica and
	// the held request was then forwarded. The ratio of this to Forwarded is
	// the internal cold-start rate.
	ServiceCallWoken ServiceCallOutcome = "woken"
	// ServiceCallNoReplica — the wake finished but nothing became routable
	// (typically the app sits at its plan concurrency ceiling).
	ServiceCallNoReplica ServiceCallOutcome = "no_replica"
	// ServiceCallRegistryUnavailable — the endpoint registry read failed. A
	// control-plane fault, not a parked service; no wake is attempted.
	ServiceCallRegistryUnavailable ServiceCallOutcome = "registry_unavailable"
	// ServiceCallWakeFailed — admission itself failed (no headroom, scheduler
	// unreachable, store error).
	ServiceCallWakeFailed ServiceCallOutcome = "wake_failed"
	// ServiceCallWakeQueueFull — the target's wake queue was saturated; the
	// caller received Retry-After.
	ServiceCallWakeQueueFull ServiceCallOutcome = "wake_queue_full"
	// ServiceCallUnauthenticated — no caller identity could be established.
	ServiceCallUnauthenticated ServiceCallOutcome = "unauthenticated"
	// ServiceCallDenied — caller and target belong to different accounts.
	ServiceCallDenied ServiceCallOutcome = "denied"
	// ServiceCallTransportDenied — the caller's HTTPS-only binding policy
	// rejected a plaintext service request.
	ServiceCallTransportDenied ServiceCallOutcome = "transport_denied"
	// ServiceCallBindingDenied — a same-account caller selected the declared
	// policy but did not declare the requested target service.
	ServiceCallBindingDenied ServiceCallOutcome = "binding_denied"
	// ServiceCallCallerDenied — the target rejected the caller by its allowlist.
	ServiceCallCallerDenied ServiceCallOutcome = "caller_denied"
	// ServiceCallScopeDenied — the target policy rejected this caller's method
	// or path before endpoint lookup or wake.
	ServiceCallScopeDenied ServiceCallOutcome = "scope_denied"
	// ServiceCallNotFound — the service name resolves to no app.
	ServiceCallNotFound ServiceCallOutcome = "not_found"
	// ServiceCallUpgradeRejected — an Upgrade request the target does not
	// accept, or no raw bridge is wired on this node (ADR-197).
	ServiceCallUpgradeRejected ServiceCallOutcome = "upgrade_rejected"
	// ServiceCallPreviewDenied — a project policy or production target rejects
	// a preview caller before the request is forwarded or the target is woken.
	ServiceCallPreviewDenied ServiceCallOutcome = "preview_denied"
	// ServiceCallOverrideRejected — malformed or non-live explicit deployment.
	ServiceCallOverrideRejected ServiceCallOutcome = "override_rejected"
	// ServiceCallOverrideUnavailable — no validator or a failed live-set read.
	ServiceCallOverrideUnavailable ServiceCallOutcome = "override_unavailable"
	// ServiceCallEnvironmentDenied — a stage caller's target has no
	// deployment in that stage; stages never reach production services.
	ServiceCallEnvironmentDenied ServiceCallOutcome = "environment_denied"
)

// ServiceCallOutcomes is the full closed set, used to pre-instantiate every
// series so an idle node still renders zeros rather than absent series.
var ServiceCallOutcomes = []ServiceCallOutcome{
	ServiceCallForwarded, ServiceCallWoken, ServiceCallNoReplica,
	ServiceCallRegistryUnavailable, ServiceCallWakeFailed, ServiceCallWakeQueueFull,
	ServiceCallUnauthenticated, ServiceCallDenied, ServiceCallTransportDenied, ServiceCallBindingDenied, ServiceCallCallerDenied, ServiceCallScopeDenied,
	ServiceCallNotFound, ServiceCallUpgradeRejected, ServiceCallPreviewDenied,
	ServiceCallOverrideRejected, ServiceCallOverrideUnavailable, ServiceCallEnvironmentDenied,
}

// IncServiceCall bumps gateway_service_call_total for one outcome.
// nil-safe: the pre-metrics test corpus constructs proxies without a Metrics.
func (m *Metrics) IncServiceCall(outcome ServiceCallOutcome) {
	if m == nil {
		return
	}
	m.serviceCallTotal.WithLabelValues(string(outcome)).Inc()
}

// ObserveServiceChaosInjection records one injected scenario fault. Only the
// validated HTTP fault kinds are admitted as labels.
func (m *Metrics) ObserveServiceChaosInjection(kind string) {
	if m == nil {
		return
	}
	switch kind {
	case chaos.KindLatency, chaos.KindHTTPStatus, chaos.KindHTTPMalformedJSON, chaos.KindHTTPTruncatedBody, chaos.KindHTTPResponseLost:
		m.serviceChaosInjected.WithLabelValues(kind).Inc()
	default:
		return
	}
}

// ObserveServiceDependencyCall records the final result of one managed
// service-proxy request for the exact caller deployment. It is deliberately
// updated on the request path, not by an OTel exporter, so trace sampling and
// slowest-span retention cannot bias the health signal.
func (m *Metrics) ObserveServiceDependencyCall(appID, deploymentID string, failed bool) {
	if m == nil {
		return
	}
	appUUID, err := uuid.Parse(appID)
	if err != nil {
		return
	}
	deploymentUUID, err := uuid.Parse(deploymentID)
	if err != nil {
		return
	}
	outcome := "success"
	if failed {
		outcome = "error"
	}
	m.serviceDependencyCalls.WithLabelValues(appUUID.String(), deploymentUUID.String(), outcome).Inc()
}

// ObserveServiceDependencyEdge records one final, unsampled managed HTTP call.
// Both identities come from the authorizer and resolver, never from a guest
// header. Invalid identities are excluded to keep metric labels bounded. A
// sampled trace ID is attached to the duration observation as an exemplar; it
// is never a metric label and does not affect the unsampled health counter.
func (m *Metrics) ObserveServiceDependencyEdge(callerAppID, targetAppID string, failed bool, duration time.Duration, traceID string) {
	if m == nil || m.serviceDependencyEdges == nil || m.serviceDependencyDuration == nil {
		return
	}
	caller, err := uuid.Parse(callerAppID)
	if err != nil {
		return
	}
	target, err := uuid.Parse(targetAppID)
	if err != nil {
		return
	}
	outcome := "success"
	if failed {
		outcome = "error"
	}
	labels := []string{caller.String(), target.String(), outcome}
	m.serviceDependencyEdges.WithLabelValues(labels...).Inc()
	observeWithTraceExemplar(m.serviceDependencyDuration.WithLabelValues(labels...), duration.Seconds(), traceID)
}

// ObserveServiceTCPEdge records one authorized private TCP session on its
// caller -> target edge. Labels are trusted UUIDs only.
func (m *Metrics) ObserveServiceTCPEdge(callerAppID, targetAppID string, failed, woke bool) {
	if m == nil || m.serviceTCPEdgeSessions == nil || m.serviceTCPEdgeWakes == nil {
		return
	}
	caller, err := uuid.Parse(callerAppID)
	if err != nil {
		return
	}
	target, err := uuid.Parse(targetAppID)
	if err != nil {
		return
	}
	outcome := "success"
	if failed {
		outcome = "error"
	}
	m.serviceTCPEdgeSessions.WithLabelValues(caller.String(), target.String(), outcome).Inc()
	if woke {
		m.serviceTCPEdgeWakes.WithLabelValues(caller.String(), target.String()).Inc()
	}
}

// IncServiceDependencyEdgeWake counts one edge call that restored a parked
// target. Labels follow ObserveServiceDependencyEdge: trusted UUIDs only.
func (m *Metrics) IncServiceDependencyEdgeWake(callerAppID, targetAppID string) {
	if m == nil || m.serviceDependencyEdgeWakes == nil {
		return
	}
	caller, err := uuid.Parse(callerAppID)
	if err != nil {
		return
	}
	target, err := uuid.Parse(targetAppID)
	if err != nil {
		return
	}
	m.serviceDependencyEdgeWakes.WithLabelValues(caller.String(), target.String()).Inc()
}

// ObserveServiceWakeLatency records how long an internal caller waited for a
// parked target to come back. Only the cold path calls this.
// IncServiceWakeAhead counts one wake-ahead outcome (ADR-977).
func (m *Metrics) IncServiceWakeAhead(outcome string) {
	if m == nil || m.serviceWakeAhead == nil {
		return
	}
	m.serviceWakeAhead.WithLabelValues(outcome).Inc()
}

// IncRoutePriorityQueue counts one warm-capacity queue outcome for an app
// (ADR-978, ADR-1152).
func (m *Metrics) IncRoutePriorityQueue(appID, class, outcome string) {
	if m == nil || m.routePriorityQueue == nil {
		return
	}
	m.routePriorityQueue.WithLabelValues(appID, class, outcome).Inc()
}

// IncRoutePriorityWake counts a cold-wake queue outcome decided by route
// priority (ADR-20261018181846). Nil-safe for gates without metrics.
func (m *Metrics) IncRoutePriorityWake(appID, class, outcome string) {
	if m == nil || m.routePriorityWake == nil {
		return
	}
	m.routePriorityWake.WithLabelValues(appID, class, outcome).Inc()
}

func wakeAheadAppIDs(ids ...string) bool {
	for _, id := range ids {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	return true
}

// WakeAheadOutcome counts one wake-ahead outcome fleet-wide and per edge.
func (m *Metrics) WakeAheadOutcome(caller, target, outcome string) {
	if m == nil {
		return
	}
	m.IncServiceWakeAhead(outcome)
	if m.serviceWakeAheadEdgeTotal != nil && wakeAheadAppIDs(caller, target) {
		m.serviceWakeAheadEdgeTotal.WithLabelValues(caller, target, outcome).Inc()
	}
}

// WakeAheadEdge publishes one learned edge.
func (m *Metrics) WakeAheadEdge(caller, target string, callShare, coldShare float64) {
	if m == nil || m.serviceWakeAheadEdgeShare == nil || !wakeAheadAppIDs(caller, target) {
		return
	}
	m.serviceWakeAheadEdgeShare.WithLabelValues(caller, target, "call").Set(callShare)
	m.serviceWakeAheadEdgeShare.WithLabelValues(caller, target, "cold").Set(coldShare)
}

// WakeAheadEdgeGone withdraws an edge that left the caller's top edges.
func (m *Metrics) WakeAheadEdgeGone(caller, target string) {
	if m == nil || m.serviceWakeAheadEdgeShare == nil {
		return
	}
	m.serviceWakeAheadEdgeShare.DeleteLabelValues(caller, target, "call")
	m.serviceWakeAheadEdgeShare.DeleteLabelValues(caller, target, "cold")
}

// WakeAheadCallerWakes publishes a caller's observed wake count.
func (m *Metrics) WakeAheadCallerWakes(caller string, wakes float64) {
	if m == nil || m.serviceWakeAheadCallerWakes == nil || !wakeAheadAppIDs(caller) {
		return
	}
	m.serviceWakeAheadCallerWakes.WithLabelValues(caller).Set(wakes)
}

// WakeAheadCallerGone withdraws an evicted caller.
func (m *Metrics) WakeAheadCallerGone(caller string) {
	if m == nil || m.serviceWakeAheadCallerWakes == nil {
		return
	}
	m.serviceWakeAheadCallerWakes.DeleteLabelValues(caller)
}

func (m *Metrics) ObserveServiceWakeLatency(d time.Duration) {
	if m == nil {
		return
	}
	m.serviceWakeLatency.Observe(d.Seconds())
}

// IncWSSessionStart (issue #676 / ADR-080 follow-up, PR-B)
// increments the {plan}-labeled gateway_ws_active_sessions
// gauge when a raw-bytes Upgrade session opens. MUST be paired
// with DecWSSessionEnd on every return path;
// pkg/gateway/forwardproxy.go's rawStreamOnceWithEvents uses a
// `IncWSSessionStart + defer DecWSSessionEnd` pair at the top of
// the function so symmetry is automatic across init_failed /
// upstream_unavailable / client_disconnect / accepted.
func (m *Metrics) IncWSSessionStart(plan string) {
	if m == nil {
		return
	}
	m.wsActiveSessions.WithLabelValues(plan).Inc()
}

// DecWSSessionEnd (issue #676 / ADR-080 follow-up, PR-B)
// decrements the {plan}-labeled gateway_ws_active_sessions
// gauge when a raw-bytes Upgrade session closes. MUST be paired
// with IncWSSessionStart; the defer-pair at
// rawStreamOnceWithEvents guarantees symmetry. Calling
// DecWSSessionEnd without a matching Inc is a programmer error
// and will produce negative gauge values.
func (m *Metrics) DecWSSessionEnd(plan string) {
	if m == nil {
		return
	}
	m.wsActiveSessions.WithLabelValues(plan).Dec()
}

// ObserveWSSessionDuration (issue #676 / ADR-080 follow-up, PR-B)
// records one wall-clock seconds sample in the
// {plan, outcome}-labeled gateway_ws_session_duration_seconds
// histogram. Buckets span 50 ms to 24 h; a session hitting the
// rawStreamSessionDeadline ceiling
// (pkg/gateway/forwardproxy.go:464) emits the top bucket
// cleanly. Outcome distinguishes the closed-session paths
// (accepted / client_disconnect) from the failure paths
// (init_failed / upstream_unavailable) so a Grafana panel can
// split "WS churn" (client_disconnect rate) from "WS
// availability" (accepted / (accepted + init_failed +
// upstream_unavailable) ratio).
func (m *Metrics) ObserveWSSessionDuration(plan string, outcome WSOutcome, d time.Duration) {
	if m == nil {
		return
	}
	m.wsSessionDuration.WithLabelValues(plan, string(outcome)).Observe(d.Seconds())
}

// AddWSSessionBytes (issue #676 / ADR-080 follow-up, PR-B) adds
// n bytes to the {plan, direction}-labeled
// gateway_ws_session_bytes_total counter. Use Add (not Inc)
// because a single Write or Read can carry more than 1 byte —
// e.g. a 16 KiB gorilla/websocket frame in the round-trip e2e
// (pkg/gateway/forwardproxy_handler_test.go). Counter math is
// identical to a per-byte Inc but the API surface documents the
// byte-volume intent. n<=0 is a no-op (handles short-reads where
// the body goroutine returned 0 bytes before EOF without
// double-counting).
func (m *Metrics) AddWSSessionBytes(plan string, direction WSDirection, n int64) {
	if m == nil {
		return
	}
	if n <= 0 {
		return
	}
	m.wsSessionBytes.WithLabelValues(plan, string(direction)).Add(float64(n))
}

// IncRequestTelemetryOverwritten records a row evicted from the in-process
// debugger ring before the publisher could drain it. Unlabelled by design.
func (m *Metrics) IncRequestTelemetryOverwritten() {
	if m == nil || m.requestTelemetryOverwritten == nil {
		return
	}
	m.requestTelemetryOverwritten.Inc()
}

// AddRequestTelemetryDropped records original requests lost after a drained
// batch could not be handed to apid. Unlabelled by design.
// AddRequestIDJournalEvicted counts journal records evicted for disk.
func (m *Metrics) AddRequestIDJournalEvicted(n int64) {
	if m == nil || m.requestIDJournalEvicted == nil || n <= 0 {
		return
	}
	m.requestIDJournalEvicted.Add(float64(n))
}

// AddRequestTelemetryPlatformDropped records the dropped requests apid did
// not refuse for their app.
func (m *Metrics) AddRequestTelemetryPlatformDropped(n int64) {
	if m == nil || m.requestTelemetryPlatformDropped == nil || n <= 0 {
		return
	}
	m.requestTelemetryPlatformDropped.Add(float64(n))
}

func (m *Metrics) AddRequestTelemetryDropped(n int64) {
	if m == nil || m.requestTelemetryDropped == nil || n <= 0 {
		return
	}
	m.requestTelemetryDropped.Add(float64(n))
}

// AddRequestTelemetryShipped records original requests represented by rows
// successfully handed to apid. Unlabelled by design.
// IncRequestTelemetryRecorded counts one request handed to the request
// telemetry recorder.
func (m *Metrics) IncRequestTelemetryRecorded() {
	if m == nil || m.requestTelemetryRecorded == nil {
		return
	}
	m.requestTelemetryRecorded.Inc()
}

// IncRequestTelemetryUnrecorded counts one request counted for an app that
// recorded no telemetry row.
func (m *Metrics) IncRequestTelemetryUnrecorded() {
	if m == nil || m.requestTelemetryUnrecorded == nil {
		return
	}
	m.requestTelemetryUnrecorded.Inc()
}

func (m *Metrics) AddRequestTelemetryShipped(n int64) {
	if m == nil || m.requestTelemetryShipped == nil || n <= 0 {
		return
	}
	m.requestTelemetryShipped.Add(float64(n))
}

// AddRequestAnalyticsRollupShipped records requests whose gateway rollup
// batch apid acknowledged (ADR-20261103113952 amendment 5).
func (m *Metrics) AddRequestAnalyticsRollupShipped(n int64) {
	m.addRequestAnalyticsRollups("shipped", n)
}

// AddRequestAnalyticsRollupLost records requests whose gateway rollup batch
// was given up.
func (m *Metrics) AddRequestAnalyticsRollupLost(n int64) {
	m.addRequestAnalyticsRollups("lost", n)
}

// AddInstanceRouteMinutesDropped records per-instance route minutes dropped
// (ADR-20261121170000).
func (m *Metrics) AddInstanceRouteMinutesDropped(n int64) {
	if m == nil || m.instanceRouteMinutesDropped == nil || n <= 0 {
		return
	}
	m.instanceRouteMinutesDropped.Add(float64(n))
}

func (m *Metrics) addRequestAnalyticsRollups(outcome string, n int64) {
	if m == nil || m.requestAnalyticsRollups == nil || n <= 0 {
		return
	}
	m.requestAnalyticsRollups.WithLabelValues(outcome).Add(float64(n))
}

// ObserveRequestIDJournalBatch records one batch write (ADR-1521): every
// record counts once as recorded, rejected or failed, and the duration is the
// batch's. A batch error counts all of its records as failed. Labels are a
// closed outcome set and intentionally omit tenant/request IDs.
func (m *Metrics) ObserveRequestIDJournalBatch(duration time.Duration, records int, result RequestIDJournalBatchResult, err error) {
	if m == nil || m.requestIDJournalWrites == nil || m.requestIDJournalWriteTime == nil || records <= 0 {
		return
	}
	m.requestIDJournalWriteTime.Observe(duration.Seconds())
	if err != nil {
		m.requestIDJournalWrites.WithLabelValues("failed").Add(float64(records))
		return
	}
	// Clamp to the batch so a miscounting writer cannot inflate the counters;
	// whatever is left over (result.Failed included) counts as failed.
	recorded := min(result.Recorded, records)
	rejected := min(result.Rejected, records-recorded)
	m.requestIDJournalWrites.WithLabelValues("recorded").Add(float64(recorded))
	m.requestIDJournalWrites.WithLabelValues("rejected").Add(float64(rejected))
	if failed := records - recorded - rejected; failed > 0 {
		m.requestIDJournalWrites.WithLabelValues("failed").Add(float64(failed))
	}
}

// IncRequestIDJournalDropped counts a journal record the queue had no room
// for (ADR-634). The request was still served.
func (m *Metrics) IncRequestIDJournalDropped() {
	if m == nil || m.requestIDJournalWrites == nil {
		return
	}
	m.requestIDJournalWrites.WithLabelValues("dropped").Inc()
}

func (m *Metrics) IncUsageOutboxFailure() {
	if m != nil {
		m.usageOutboxFailures.Inc()
	}
}

// IncUsageCommitAbort counts a billable response withheld because its usage
// could not be made durable (ADR-1505).
func (m *Metrics) IncUsageCommitAbort() {
	if m != nil {
		m.usageCommitAborts.Inc()
	}
}

func (m *Metrics) SetUsageOutboxPending(records, bytes int64) {
	if m != nil {
		m.usageOutboxPending.Set(float64(records))
		m.usageOutboxBytes.Set(float64(bytes))
	}
}

func (m *Metrics) IncUsageDelivered() {
	if m != nil {
		m.usageDelivered.Inc()
	}
}

func (m *Metrics) IncUsageDeliveryFailure() {
	if m != nil {
		m.usageDeliveryFailures.Inc()
	}
}

// IncUsageQuarantined counts a usage event apid permanently rejected.
func (m *Metrics) IncUsageQuarantined() {
	if m != nil && m.usageQuarantined != nil {
		m.usageQuarantined.Inc()
	}
}

// IncRetryAttempt records one attempt observed by the ADR-201 §1 retry loop.
// Satisfies retryObserver. Nil-safe.
func (m *Metrics) IncRetryAttempt(outcome string) {
	if m == nil || m.retryAttempts == nil {
		return
	}
	m.retryAttempts.WithLabelValues(outcome).Inc()
}

// IncRetryExhausted records a declined replay and the safety rule that
// stopped it. Satisfies retryObserver. Nil-safe.
func (m *Metrics) IncRetryExhausted(reason string) {
	if m == nil || m.retryExhausted == nil {
		return
	}
	m.retryExhausted.WithLabelValues(reason).Inc()
}

// SetRetryBudgetShared exposes the selected backend from process startup.
func (m *Metrics) SetRetryBudgetShared(shared bool) {
	if m == nil || m.retryBudgetShared == nil {
		return
	}
	if shared {
		m.retryBudgetShared.Set(1)
	} else {
		m.retryBudgetShared.Set(0)
	}
}

// SetRetryBudgetBackendID permits a fleet check for one common shared endpoint.
func (m *Metrics) SetRetryBudgetBackendID(id string) {
	if m == nil || m.retryBudgetBackendInfo == nil || id == "" {
		return
	}
	m.retryBudgetBackendInfo.WithLabelValues(id).Set(1)
}

// RecordRetryBudgetOperation records shared backend outcomes without tenant labels.
func (m *Metrics) RecordRetryBudgetOperation(operation, result string) {
	if m == nil || m.retryBudgetBackend == nil {
		return
	}
	m.retryBudgetBackend.WithLabelValues(operation, result).Inc()
}

// IncCircuitTransition records an ADR-201 §2 instance-breaker state change.
// Nil-safe.
func (m *Metrics) IncCircuitTransition(from, to string) {
	if m == nil || m.circuitTransitions == nil {
		return
	}
	m.circuitTransitions.WithLabelValues(from, to).Inc()
}

// SetCircuitOpenTargets publishes how many instance circuits are currently
// open for an app. Nil-safe.
func (m *Metrics) SetCircuitOpenTargets(appID string, count float64) {
	if m == nil || m.circuitOpenTargets == nil {
		return
	}
	m.circuitOpenTargets.WithLabelValues(appID).Set(count)
}

// DeleteCircuitOpenTargets removes a retired app's series after its breaker
// keys have aged out, so deleted apps do not retain gauge labels forever.
func (m *Metrics) DeleteCircuitOpenTargets(appID string) {
	if m == nil || m.circuitOpenTargets == nil {
		return
	}
	m.circuitOpenTargets.DeleteLabelValues(appID)
}

// PreInstantiateTrafficResilience surfaces the ADR-201 closed-set series at
// process start.
//
// Without it an operator alerting on `rate(...) == 0` cannot distinguish "no
// retries happened" from "the series does not exist yet" — the cold-start
// ambiguity called out for validateFailures above. Only the closed-vocabulary
// metrics are pre-instantiated; circuitOpenTargets is keyed by app_id and
// cannot be enumerated at boot.
func (m *Metrics) PreInstantiateTrafficResilience() {
	if m == nil {
		return
	}
	if m.retryAttempts != nil {
		for _, o := range []string{"original_ok", "original_failed", "replay_ok", "replay_failed"} {
			m.retryAttempts.WithLabelValues(o)
		}
	}
	if m.retryExhausted != nil {
		for _, r := range []string{
			RetrySkipCommitted, RetrySkipNonIdempotent, RetrySkipNoTarget,
			RetrySkipBudget, RetrySkipAttempts, RetrySkipBodyNotReplay,
			RetrySkipIdempotency, RetrySkipAggregate,
		} {
			m.retryExhausted.WithLabelValues(r)
		}
	}
	if m.retryBudgetBackend != nil {
		for _, pair := range [][2]string{{"observe", "ok"}, {"observe", "error"}, {"admit", "allowed"}, {"admit", "denied"}, {"admit", "error"}} {
			m.retryBudgetBackend.WithLabelValues(pair[0], pair[1])
		}
	}
	if m.circuitTransitions != nil {
		for _, t := range [][2]string{
			{"closed", "open"}, {"open", "half_open"},
			{"half_open", "closed"}, {"half_open", "open"},
		} {
			m.circuitTransitions.WithLabelValues(t[0], t[1])
		}
	}
}
