// request_telemetry.go — the request-hot-path component of the
// production debugger (ADR-127).
//
// The gateway's Handler.observe exit funnel (handler.go:5456)
// calls Recorder.RecordFromObserve on every gateway-served
// request — unlike app_errors_recorder.go (which only fires on
// 4xx/5xx), every request lands here so the data plane can answer
// "did v81 make it slow?".
//
// Cardinality discipline is NOT the recorder's job in PR-A — the
// publisher (request_telemetry_publisher.go) is where the
// (app_id, deployment_id, route, status, consumer identity, dimensions, minute,
// latency-bucket) dedupe collapses burst traffic to bounded
// representative rows + count. Doing it in the
// publisher keeps the recorder's hot path to O(1) under one mutex.
//
// The recorder NEVER opens a Postgres connection (CLAUDE.md
// ownership: apid is the sole writer). It hands rows to the
// publisher (request_telemetry_publisher.go) which dials apid via
// a unix-socket gRPC IncrementRequestTelemetry streaming RPC —
// same shape as app_errors_publisher.go.
//
// Concurrency: every method is safe under concurrent calls from
// many request goroutines. ringMu guards ring + head + len. The
// lock is held for O(1) work per row on the hot path (RecordFromObserve)
// and O(max) on the publisher drain path (DrainBatch).

package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

type previewTelemetryRequestIDKey struct{}

// RequestTelemetryRow is the unit of work shared between recorder +
// publisher + apid receiver. Field names match the
// request_telemetry table columns in migrations/00427_ verbatim so
// the apid gRPC handler can pass them straight to sqlc params.
//
// PR-B adds Count — the collapse aggregate. The recorder always sets
// Count=1 (one observed request). The publisher's
// collapseRequestTelemetry increments Count when multiple rows fold
// into the same (app, deployment, route, method, status, consumer identity, dimensions,
// minute, latency-bucket) bucket. The apid receiver passes Count
// verbatim to the sqlc
// INSERT. Pre-PR-B clients (the recorder compiled against PR-A)
// never set Count; Go zero-value 0 is corrected to 1 at the
// recorder's enqueue boundary (RecordFromObserve) so a publisher
// collapse never has to reason about zero.
type RequestTelemetryRow struct {
	// preserveExact marks an authoritatively resolved scenario target or an
	// authenticated production serving check. The bounded ring still applies.
	preserveExact bool
	// exactSample marks a request the debugger is likely to be asked about:
	// a server error, or a request to an app with in-guest tracing. The
	// collapse keeps the first requestTelemetryExactPerBucket of these per
	// bucket as their own rows, so their trace ID, time and latency survive
	// and guest spans have a row to merge into (ADR-127 amendment
	// 2026-10-31).
	exactSample      bool
	FlagEvidenceJSON string
	// ContentOutcome is how an anonymous GET body compared with the previous
	// response for its URL (ADR-1188); empty when not observed.
	ContentOutcome string
	// EventID identifies the collapsed usage increment represented by this
	// row. It is generated once at the recorder boundary and retained through
	// publisher retries for idempotent apid ledger writes.
	EventID         uuid.UUID
	AccountID       uuid.UUID
	AppID           uuid.UUID
	DeploymentID    uuid.UUID
	Route           string // route template (e.g. "GET /v1/users/{id}"), NOT expanded URL
	Method          string // closed enum: GET/POST/PUT/PATCH/DELETE/HEAD/OPTIONS
	Status          int    // 100-599 (CHECK constraint)
	LatencyMS       int    // wall-clock from Handler.ServeHTTP entry to observe exit
	ColdBoot        bool   // true when this request woke a fresh instance
	PublicRequestID string // Gateway-minted ID for exact preview or production check evidence.
	TraceID         string // W3C trace-id hex (32 chars); "" when unset
	ReceivedAt      time.Time
	AdmittedMinute  time.Time // Public request start minute used by release comparisons.
	Count           int       // PR-B: collapse aggregate; >= 1 (CHECK in 00428). Recorder sets to 1.
	// AnalyticsCounted is set when the gateway counted the row into its own
	// analytics rollups, so apid must not count it again
	// (ADR-20261103113952 amendment 5).
	AnalyticsCounted bool
	// Causal identifiers retained for the debugger timeline. WakeID is set
	// only when this request admitted a new wake; InstanceID identifies the
	// selected VM when the request reached a target. They are opaque strings
	// and never contain customer payloads.
	WakeID          string
	ExecutionPath   string
	ExecutionWakeID string
	WakeWaitMS      int
	// LatencySumMS and LatencyMaxMS are the exact latency of the requests
	// the row stands for, kept when collapse quantizes LatencyMS to its
	// bucket's upper bound; latencyExact says they are set. apid reads them
	// for analytics request time and max latency.
	LatencySumMS int64
	LatencyMaxMS int
	latencyExact bool
	InstanceID   string
	// TraceInferred marks a TraceID that Gregale inferred for a service call
	// whose caller sent no traceparent (ADR-1138), not propagated context.
	TraceInferred bool
	// PlatformRefusal marks a 5xx the gateway returned because a Gregale
	// dependency could not admit the request; route evidence skips it
	// (ADR-20261028110044 amendment 3).
	PlatformRefusal bool
	// DeploymentPinned marks a request that named its deployment (a
	// deployment preview or alias URL, or a revision pin); LongLived marks a
	// response that stayed open past its request budget. Route evidence skips
	// the first and leaves the second out of latency (ADR-20261028110044
	// amendment 5).
	DeploymentPinned bool
	LongLived        bool
	// ConsumerID is the stable API consumer identity resolved by the
	// consumer-key middleware. It is empty for anonymous/legacy traffic.
	// Credentials are deliberately never persisted in telemetry.
	ConsumerID string
	// PlatformTenantID is the verified account-level customer at request
	// time. The publisher must not merge rows across a link transition.
	PlatformTenantID string
	// Set only for anonymous traffic on an authoritative tenant surface.
	PlatformTenantSurfaceID              string
	PlatformTenantJWTAuthorizationRuleID string
	// SubjectHash is api.SubjectHash of the verified JWT's sub, with a tenant
	// only (ADR-20261209093623 slice 3c). Only exact rows keep it: a bucket
	// representative is not one request, so collapse clears it.
	SubjectHash string
	// UsageOutboxed suppresses the debugger's legacy financial increment when
	// usage is in the outbox or this is deliberately nonfinancial evidence
	// (rejected admissions and internal dependency observations). It is not
	// itself proof that an outbox write occurred.
	UsageOutboxed bool
	// These dimensions are normalized at the edge. Raw User-Agent, referrer
	// URLs, and IP addresses never enter this row or the gRPC payload.
	UAFamily     string // normalized family, e.g. chrome, safari, bot
	ReferrerHost string // lower-case hostname only; __none__ when absent
	Country      string // ISO alpha-2 uppercase; __unknown__ when unavailable
	// Guest execution evidence is emitted by the platform-owned runtime
	// runner. Values are closed/bounded and contain no customer payload.
	GuestDurationMS             int
	GuestRuntime                string
	GuestOutcome                string
	GuestErrorClass             string
	GuestCPUTimeMS              int
	GuestPeakRSSMB              int
	GuestResourceUsageAvailable bool
	// Deployment provenance copied from the target identity. Empty values
	// preserve compatibility with legacy targets that predate metadata.
	NodeID              string
	Region              string
	CommitSHA           string
	DeploymentTag       string
	DeploymentCreatedAt string
	ImageDigest         string
}

// RequestTelemetryConfig bundles the knobs the recorder reads at
// boot. Defaults set via setDefaults.
type RequestTelemetryConfig struct {
	// Enabled is the kill-switch (FAAS_REQUEST_TELEMETRY_ENABLED).
	// When false, RecordFromObserve is a no-op and the publisher
	// goroutine does not start.
	Enabled bool

	// RingSize caps the in-process ringbuffer. Past the cap,
	// the oldest row is overwritten (next publisher tick drops
	// further rows if the channel stays full). Sized to absorb
	// a 1k-RPS app at 1s flush cadence (4096 = 4× headroom).
	RingSize int

	// Now is injectable for tests. nil ⇒ time.Now.
	Now func() time.Time

	// OnOverwrite is called once for each row evicted after the ring reaches
	// capacity. It is a callback so the recorder stays independent of metrics.
	OnOverwrite func()
}

func (c *RequestTelemetryConfig) setDefaults() {
	if c.RingSize <= 0 {
		c.RingSize = 4096
	}
	if c.Now == nil {
		c.Now = time.Now
	}
}

// requestTelemetryRecorder is the in-process hot-path component.
// Construct via NewRequestTelemetryRecorder and have the publisher
// call DrainBatch on its tick (5s default per
// app_errors_publisher.go:50). Handler.observe calls
// RecordFromObserve to enqueue rows.
type requestTelemetryRecorder struct {
	cfg RequestTelemetryConfig
	log *slog.Logger

	// ringMu guards ring + head + len. The recorder holds the
	// lock for O(1) work per row; the publisher holds it for the
	// duration of DrainBatch (typically < 1ms for a 256-row
	// batch).
	ringMu sync.Mutex
	ring   []RequestTelemetryRow
	head   int
	len    int

	appLosses          map[uuid.UUID]int64
	unattributedLosses int64
	// analyticsLosses and analyticsUnattributed journal the requests lost to
	// analytics while the gateway counts its own (ADR-20261103113952
	// amendment 6): rollup batches given up, and lost raw rows the gateway
	// did not count. A lost raw row it counted is no analytics loss.
	analyticsLosses       map[uuid.UUID]int64
	analyticsUnattributed int64

	// overwrittenTotal counts rows lost before the publisher can drain them.
	overwrittenTotal atomic.Int64

	// wakeFn is installed by the publisher after construction. wakeArmed
	// prevents a callback on every enqueue while the ring remains near full.
	// All three fields are guarded by ringMu.
	wakeFn        func()
	wakeThreshold int
	wakeArmed     bool

	// analytics counts rows into per-minute rollups before the ring; nil
	// unless EnableAnalyticsRollups ran.
	analytics *requestAnalyticsRollups
}

// NewRequestTelemetryRecorder wires the recorder. The publisher
// obtains a reference to this struct and calls DrainBatch on its
// tick (see request_telemetry_publisher.go).
func NewRequestTelemetryRecorder(cfg RequestTelemetryConfig, log *slog.Logger) *requestTelemetryRecorder {
	cfg.setDefaults()
	threshold := cfg.RingSize / 2
	if threshold < 1 {
		threshold = 1
	}
	return &requestTelemetryRecorder{
		cfg:             cfg,
		log:             log,
		ring:            make([]RequestTelemetryRow, cfg.RingSize),
		appLosses:       make(map[uuid.UUID]int64),
		analyticsLosses: make(map[uuid.UUID]int64),
		wakeThreshold:   threshold,
		wakeArmed:       true,
	}
}

// RecordFromObserve is the seam Handler.observe uses to enqueue
// a row at the gateway's single exit funnel (handler.go:5456).
// The caller (observe) has already resolved the status + elapsed +
// cold + target from its arguments, so it passes the row in
// pre-built rather than reading from request context.
//
// Safe under concurrent calls — goes through enqueue() under
// ringMu, same path as any future publisher-side append.
//
// PR-B: the recorder always sets Count=1 at this boundary. Pre-PR-B
// callers leave Count=0; without the explicit assignment the
// collapse aggregate would propagate a zero into the apid INSERT
// and trip the count >= 1 CHECK. (Collapsed rows have Count >= 2
// by definition; a Count=1 row is "no collapse happened".)
func (r *requestTelemetryRecorder) RecordFromObserve(row RequestTelemetryRow) {
	if !r.cfg.Enabled {
		return
	}
	if row.Count < 1 {
		row.Count = 1
	}
	if row.EventID == uuid.Nil {
		row.EventID = uuid.New()
	}
	row.AnalyticsCounted = row.AnalyticsCounted || r.analytics.count(row)
	r.enqueue(row)
}

// enabled reports whether RecordFromObserve keeps rows. Nil-safe.
func (r *requestTelemetryRecorder) enabled() bool {
	return r != nil && r.cfg.Enabled
}

// EnableAnalyticsRollups makes the gateway count requests into per-minute
// analytics rollups itself and ship them through cfg.Ship
// (ADR-20261103113952 amendment 5;
// FAAS_REQUEST_ANALYTICS_GATEWAY_ROLLUPS). Call it at boot, before request
// traffic and before the publisher starts.
func (r *requestTelemetryRecorder) EnableAnalyticsRollups(cfg RequestAnalyticsRollupsConfig, log *slog.Logger) {
	g := newRequestAnalyticsRollups(cfg, log)
	// A batch given up loses analytics only: its raw rows were shipped.
	g.losses = func(byApp map[uuid.UUID]int64) {
		r.ringMu.Lock()
		defer r.ringMu.Unlock()
		for app, n := range byApp {
			r.recordAnalyticsLossLocked(app, n)
		}
	}
	r.analytics = g
}

// enqueue is the single entry point for the ringbuffer append.
// O(1) under ringMu. Burst traffic overwrites the oldest row
// past the cap — the publisher's drain is the back-pressure
// signal (it should drain faster than the ring fills).
func (r *requestTelemetryRecorder) enqueue(row RequestTelemetryRow) {
	var wakeFn func()
	overwrote := false
	r.ringMu.Lock()
	if r.len < len(r.ring) {
		// ring not full — append at tail
		tail := (r.head + r.len) % len(r.ring)
		r.ring[tail] = row
		r.len++
	} else {
		// ring full — overwrite head, advance head by 1
		r.recordAppLossLocked(r.ring[r.head])
		r.ring[r.head] = row
		r.head = (r.head + 1) % len(r.ring)
		r.overwrittenTotal.Add(1)
		overwrote = true
	}
	if r.wakeFn != nil && r.wakeArmed && r.len >= r.wakeThreshold {
		wakeFn = r.wakeFn
		r.wakeArmed = false
	}
	r.ringMu.Unlock()
	if overwrote && r.cfg.OnOverwrite != nil {
		r.cfg.OnOverwrite()
	}
	if wakeFn != nil {
		wakeFn()
	}
}

// DrainBatch returns up to max rows from the head of the ringbuffer
// and removes them. Returns an empty slice when the ring is empty.
// The publisher calls this on its tick (5s default) and ships the
// batch to apid via gRPC.
func (r *requestTelemetryRecorder) DrainBatch(max int) []RequestTelemetryRow {
	if max <= 0 {
		return nil
	}
	r.ringMu.Lock()
	defer r.ringMu.Unlock()
	if r.len == 0 {
		return nil
	}
	n := r.len
	if n > max {
		n = max
	}
	out := make([]RequestTelemetryRow, n)
	for i := 0; i < n; i++ {
		out[i] = r.ring[(r.head+i)%len(r.ring)]
	}
	// Advance head by n, shrink len by n. The ring slot positions
	// stay allocated (no realloc) — the publisher will overwrite
	// them on the next enqueue.
	r.head = (r.head + n) % len(r.ring)
	r.len -= n
	if r.len < r.wakeThreshold {
		r.wakeArmed = true
	}
	return out
}

// PendingCount returns the number of rows currently in the
// ringbuffer waiting for the publisher. Read-only; useful for
// /metrics + tests.
func (r *requestTelemetryRecorder) PendingCount() int {
	r.ringMu.Lock()
	defer r.ringMu.Unlock()
	return r.len
}

// RingCapacity returns the configured ringbuffer size. Read-only;
// useful for /metrics + tests.
func (r *requestTelemetryRecorder) RingCapacity() int {
	return len(r.ring)
}

// OverwrittenTotal returns the number of rows evicted because the ring was
// full. These rows are lost before the publisher can collapse or ship them.
func (r *requestTelemetryRecorder) OverwrittenTotal() int64 {
	return r.overwrittenTotal.Load()
}

// SetWakeHook installs the publisher wake callback. Call it during daemon
// boot, before request traffic starts. The callback is invoked outside ringMu
// and must be non-blocking.
func (r *requestTelemetryRecorder) SetWakeHook(fn func()) {
	var wakeFn func()
	r.ringMu.Lock()
	r.wakeFn = fn
	r.wakeArmed = r.len < r.wakeThreshold
	if fn != nil && !r.wakeArmed {
		// The hook may be attached after a recorder has already accepted
		// traffic (for example, during dependency wiring in a test). Make
		// the existing near-full backlog visible immediately instead of
		// waiting for the next periodic ticker.
		wakeFn = fn
	}
	r.ringMu.Unlock()
	if wakeFn != nil {
		wakeFn()
	}
}

// --- context-key helpers for the ServeHTTP-side stamping ---

// accountIDContextKey / appIDContextKey are the typed context keys
// that ServeHTTP uses (via withAppAndAccount below) to thread the
// resolved account_id + app_id from the haveApp: label to
// Handler.observe. Both values are uuid.UUID; the zero UUID is the
// "not stamped" sentinel.
type (
	accountIDContextKey struct{}
	appIDContextKey     struct{}
)

// withAppAndAccount stamps account_id + app_id onto r's context.
// Called once per request from Handler.ServeHTTP at the haveApp:
// label (handler.go:4620) so observe can read both via
// accountIDFromContext / appIDFromContext.
//
// Returns the original request unchanged when either id is the
// zero UUID — pre-picker paths (auth failure, no host) skip the
// stamp so observe sees an absent key and drops the row silently
// (the same pre-picker posture app_errors_recorder.go uses).
func withAppAndAccount(r *http.Request, accountID, appID uuid.UUID) *http.Request {
	if r == nil {
		return r
	}
	if accountID == uuid.Nil || appID == uuid.Nil {
		return r
	}
	ctx := context.WithValue(r.Context(), accountIDContextKey{}, accountID)
	ctx = context.WithValue(ctx, appIDContextKey{}, appID)
	return r.WithContext(ctx)
}

// exactRequestTelemetryKey marks a request whose telemetry row should keep
// its own identity (the app has in-guest tracing).
type exactRequestTelemetryKey struct{}

// ExactLatency is the exact latency sum and maximum of the requests row
// stands for; ok is false when collapse did not record them, and LatencyMS
// is then the only latency the row carries.
func (row RequestTelemetryRow) ExactLatency() (sumMS int64, maxMS int, ok bool) {
	return row.LatencySumMS, row.LatencyMaxMS, row.latencyExact
}

// withExactRequestTelemetry marks r's telemetry row as an exact sample.
func withExactRequestTelemetry(r *http.Request) *http.Request {
	if r == nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), exactRequestTelemetryKey{}, true))
}

// exactRequestTelemetryFrom reports whether ctx was marked by
// withExactRequestTelemetry.
func exactRequestTelemetryFrom(ctx context.Context) bool {
	exact, _ := ctx.Value(exactRequestTelemetryKey{}).(bool)
	return exact
}

// accountIDFromContext reads the account_id stamped on ctx.
// Returns uuid.Nil when absent (pre-picker paths).
func accountIDFromContext(ctx context.Context) uuid.UUID {
	v, _ := reqContextUUID(ctx, accountIDContextKey{})
	return v
}

// appIDFromContext reads the app_id stamped on ctx.
// Returns uuid.Nil when absent (pre-picker paths).
func appIDFromContext(ctx context.Context) uuid.UUID {
	v, _ := reqContextUUID(ctx, appIDContextKey{})
	return v
}

// reqContextUUID reads a uuid.UUID from ctx by the given key.
// Returns uuid.Nil + false when absent.
func reqContextUUID(ctx context.Context, key any) (uuid.UUID, bool) {
	v, ok := ctx.Value(key).(uuid.UUID)
	return v, ok
}

// A caller-supplied request ID need not be a W3C trace ID. Preserve the
// request record while omitting an incompatible optional trace reference.
func telemetryTraceID(requestID string) string {
	if len(requestID) != 32 {
		return ""
	}
	for _, c := range requestID {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return requestID
}

// Loss journal cardinality is bounded by ring capacity. Unknown/overflow losses
// retain a global counter, preventing pressure from hiding missing evidence.
func (r *requestTelemetryRecorder) recordAppLossLocked(row RequestTelemetryRow) {
	n := int64(normalizedRequestTelemetryCount(row.Count))
	if !row.AnalyticsCounted {
		r.recordAnalyticsLossLocked(row.AppID, n)
	}
	if row.AppID == uuid.Nil {
		r.unattributedLosses += n
		return
	}
	if _, ok := r.appLosses[row.AppID]; !ok && len(r.appLosses) >= len(r.ring) {
		r.unattributedLosses += n
		return
	}
	r.appLosses[row.AppID] += n
}

// recordAnalyticsLossLocked journals n requests lost to analytics, bounded
// like the raw journal. It journals nothing unless the gateway counts its own
// analytics: otherwise apid's raw evidence is the analytics evidence.
func (r *requestTelemetryRecorder) recordAnalyticsLossLocked(app uuid.UUID, n int64) {
	if r.analytics == nil {
		return
	}
	if app == uuid.Nil {
		r.analyticsUnattributed += n
		return
	}
	if _, ok := r.analyticsLosses[app]; !ok && len(r.analyticsLosses) >= len(r.ring) {
		r.analyticsUnattributed += n
		return
	}
	r.analyticsLosses[app] += n
}
