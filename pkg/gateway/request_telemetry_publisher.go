// request_telemetry_publisher.go — the out-of-process shipping loop
// of the production debugger (ADR-127).
//
// Runs in a single goroutine in gatewayd-internal (NOT in the
// request hot path). Every FlushInterval it calls
// recorder.DrainBatch(FlushBatchSize) and ships the rows to apid
// via the ShipFn. The ShipFn is wired at daemon boot; in production
// it's the unix-socket gRPC IncrementRequestTelemetry streaming
// client (added in PR-B alongside the apid receiver); in unit
// tests it's a recorder into a slice.
//
// Back-pressure shape (mirrors app_errors_publisher.go:147-278):
// - If the gRPC stream is blocked, the publisher drops rows with a
//   warning log + a dropped_total counter. The recorder's ring
//   buffer protects the hot path either way.
// - On error from apid (transient), retry with exponential backoff
//   up to MaxRetries, then drop the batch.
//
// Cardinality discipline lands HERE, not in the recorder. Before
// shipping, the publisher collapses burst traffic by
// (app_id, deployment_id, route, status, analytics dimensions, cold_boot,
// minute_bucket, latency_bucket) to one representative row + count.
// The bounded latency bucket is part of the key so percentile queries
// retain the request-latency distribution instead of seeing one
// minute-level maximum.

package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// RequestTelemetryPublisherConfig bundles the knobs the publisher
// reads at boot. Defaults set via setPublisherDefaults.
type RequestTelemetryPublisherConfig struct {
	// Enabled is the kill-switch. Mirrors the recorder's Enabled
	// (they're tied — both flip on FAAS_REQUEST_TELEMETRY_ENABLED).
	// When false, the publisher goroutine does not start.
	Enabled bool

	// FlushInterval is how often the goroutine drains the
	// recorder. 5s matches app_errors_publisher.go default.
	FlushInterval time.Duration

	// FlushBatchSize caps how many rows the publisher pulls
	// per tick. 256 matches app_errors_publisher.go default.
	FlushBatchSize int

	// MaxRetries caps per-tick retries on transient apid
	// errors before dropping the batch. 3 matches
	// app_errors_publisher.go default.
	MaxRetries int

	// ShutdownTimeout is one budget for joining an interrupted RPC and flushing
	// all remaining evidence. Values above the API ceiling are clamped.
	ShutdownTimeout time.Duration

	// Now is injectable for tests. nil ⇒ time.Now.
	Now func() time.Time

	// OnDropped and OnShipped receive the number of original requests
	// represented by a batch, rather than only the number of collapsed rows.
	// They are optional hooks for daemon metrics.
	OnDropped func(int64)
	OnShipped func(int64)
	// OnPlatformDropped receives the part of OnDropped the platform lost
	// (delivery gave up, backlog or deadline), excluding rows apid refused
	// for the app (an ingest quota, a row it will never accept).
	OnPlatformDropped func(int64)

	// OnCoverage runs even when idle, after every delivery attempt.
	OnCoverage func(context.Context, RequestTelemetryCoverage) error

	// MinuteCollapse holds each minute's buckets open and ships them once
	// the minute closes, instead of collapsing every drained batch on its
	// own (ADR-20261101085552; FAAS_REQUEST_TELEMETRY_MINUTE_COLLAPSE).
	MinuteCollapse bool
}

func (c *RequestTelemetryPublisherConfig) setDefaults() {
	if c.FlushInterval <= 0 {
		c.FlushInterval = 5 * time.Second
	}
	if c.FlushBatchSize <= 0 {
		c.FlushBatchSize = 256
	}
	if c.MaxRetries <= 0 {
		c.MaxRetries = 3
	}
	maximumShutdown := time.Duration(api.GatewayRequestTelemetryShutdownTimeoutSeconds) * time.Second
	if c.ShutdownTimeout <= 0 || c.ShutdownTimeout > maximumShutdown {
		c.ShutdownTimeout = maximumShutdown
	}
	if c.Now == nil {
		c.Now = time.Now
	}
}

// ShipFn is the contract the daemon wires up at boot. Production
// implementation: a gRPC streaming client that opens an
// IncrementRequestTelemetry RPC against apid's unix socket and
// streams the rows. Test implementation: appends the rows to a
// slice for assertion.
//
// The callback must honor context cancellation. Returning a non-nil error tells the publisher to retry with
// exponential backoff. After MaxRetries retries, the batch is
// dropped with a warn log + droppedTotal counter increment.
type ShipFn func(ctx context.Context, rows []RequestTelemetryRow) error

// requestTelemetryPublisher is the goroutine-owning publisher.
// Construct via NewRequestTelemetryPublisher, then call Start
// to launch the goroutine and Stop to halt it (Stop drains any
// pending rows synchronously).
type requestTelemetryPublisher struct {
	cfg      RequestTelemetryPublisherConfig
	recorder *requestTelemetryRecorder
	ship     ShipFn
	log      *slog.Logger

	// droppedTotal counts rows dropped due to ship errors after
	// exhausting MaxRetries. Surfaced via /metrics + tests.
	// atomic.Int64 — read from /metrics goroutine + write from
	// publisher goroutine.
	droppedTotal atomic.Int64
	// platformDroppedTotal is the part of droppedTotal apid did not refuse.
	platformDroppedTotal atomic.Int64

	// shippedTotal counts rows successfully shipped. Surfaced
	// via /metrics + tests.
	shippedTotal atomic.Int64

	// wakeCh is a buffered channel (cap 1) used to wake the
	// publisher immediately when the recorder is in danger of
	// overflowing. Producers call non-blocking send; the loop
	// wakes early.
	wakeCh chan struct{}

	// Only the actor owns pending, including its final flush. A canceled RPC
	// retains the exact collapsed payload and event IDs for receiver deduplication.
	pending []RequestTelemetryRow
	// receiverAnswered is true when the receiver accepted or rejected rows of
	// the current pending batch, so a later drop of its remainder is that
	// app's loss, not a platform gap.
	receiverAnswered bool
	// minutes is non-nil when MinuteCollapse is on; the actor owns it too.
	minutes *requestTelemetryMinutes

	lifecycleMu      sync.Mutex
	started, stopped bool
	parentCtx        context.Context
	cancel           context.CancelFunc
	finalCtx         context.Context
	finalCancel      context.CancelFunc
	stopCh           chan struct{}
	doneCh           chan struct{}
}

// NewRequestTelemetryPublisher wires a publisher. The recorder +
// ship callback must already be constructed; the publisher takes
// references and starts the goroutine in Start.
func NewRequestTelemetryPublisher(cfg RequestTelemetryPublisherConfig, recorder *requestTelemetryRecorder, ship ShipFn, log *slog.Logger) *requestTelemetryPublisher {
	cfg.setDefaults()
	if log == nil {
		log = slog.Default()
	}
	p := &requestTelemetryPublisher{
		cfg:      cfg,
		recorder: recorder,
		ship:     ship,
		log:      log,
		wakeCh:   make(chan struct{}, 1),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	if cfg.MinuteCollapse {
		p.minutes = newRequestTelemetryMinutes()
	}
	return p
}

// Wake nudges the publisher to drain immediately (non-blocking).
// Producers (recorder-side) call Wake when PendingCount crosses
// the half-full threshold. The send on wakeCh is non-blocking —
// if the channel is already full, the existing wake is sufficient.
func (p *requestTelemetryPublisher) Wake() {
	select {
	case p.wakeCh <- struct{}{}:
	default:
	}
}

// DroppedTotal returns rows dropped due to ship errors after
// exhausting retries. Read-only.
func (p *requestTelemetryPublisher) DroppedTotal() int64 {
	return p.droppedTotal.Load()
}

// ShippedTotal returns rows successfully shipped. Read-only.
func (p *requestTelemetryPublisher) ShippedTotal() int64 {
	return p.shippedTotal.Load()
}

// run is the goroutine loop. Drains on FlushInterval (or on Wake)
// until stopCh closes. Its bounded final flush ships remaining evidence or
// accounts for loss before every Stop caller returns.
func (p *requestTelemetryPublisher) run(ctx context.Context) {
	defer func() {
		// A stop is clean only if the final drain delivered every row: a
		// batch given up on during it is a loss the next boot cannot carry.
		// Either way the last heartbeat reports what the drain lost.
		// Rows apid refused for their app (an ingest quota) are that app's
		// gap, which the next boot's coverage already tolerates.
		lost := func() int64 { return p.platformDroppedTotal.Load() + p.recorder.OverwrittenTotal() }
		before, started := lost(), time.Now()
		shippedBefore, droppedBefore, platformBefore := p.shippedTotal.Load(), p.droppedTotal.Load(), p.platformDroppedTotal.Load()
		delivered := p.drainFinal()
		clean := delivered && lost() == before
		// The process exits right after this drain, before the next metrics
		// scrape, so its counter increments are never seen: the requests a
		// gateway counted but shipped here looked lost on every restart
		// (load day 2026-11-23). This line is the drain's record.
		p.log.Info("request telemetry final drain",
			slog.Int64("shipped_requests", p.shippedTotal.Load()-shippedBefore),
			slog.Int64("lost_requests", lost()-before),
			slog.Int64("refused_requests", (p.droppedTotal.Load()-droppedBefore)-(p.platformDroppedTotal.Load()-platformBefore)),
			slog.Duration("elapsed", time.Since(started)),
			slog.Bool("clean", clean))
		p.reportFinalCoverage(ctx, clean)
		p.finalCancel()
		close(p.doneCh)
	}()

	ticker := time.NewTicker(p.cfg.FlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-p.stopCh:
			return
		case <-ctx.Done():
			// HTTP producers can finish after daemon cancellation. Quiesce
			// ordinary shipping until their owner calls Stop after draining.
			<-p.stopCh
			return
		case <-ticker.C:
			p.tick(ctx)
		case <-p.wakeCh:
			// Wake-on-near-full. Tick once, then go back to
			// sleeping on the FlushInterval ticker.
			p.tick(ctx)
		}
	}
}

// tick drains batches from the recorder while a full one is waiting,
// collapses each by (app, deployment, route, status, minute), and ships it
// via ShipFn.
// Errors are logged + retried with exponential backoff up to
// MaxRetries; final failure increments droppedTotal.
func (p *requestTelemetryPublisher) tick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	defer p.reportCoverage(ctx)
	p.recorder.analytics.tick(ctx, false)
	if p.minutes != nil {
		p.tickMinutes(ctx, false)
		return
	}
	// Keep draining while a full batch is waiting. The recorder's wake hook
	// re-arms only when a drain leaves it under half full, so one batch per
	// tick under a backlog fell back to the FlushInterval ticker: 256 rows
	// per 5 s, whatever apid could take. The bound is one pass over the ring.
	for range p.recorder.cfg.RingSize/p.cfg.FlushBatchSize + 1 {
		if !p.tickBatch(ctx) || p.recorder.PendingCount() < p.cfg.FlushBatchSize {
			return
		}
	}
}

// tickBatch ships one batch: the pending retry or a fresh drain. It reports
// whether the batch was delivered, so the caller may drain another.
func (p *requestTelemetryPublisher) tickBatch(ctx context.Context) bool {
	if len(p.pending) == 0 {
		p.pending = collapseRequestTelemetry(p.recorder.DrainBatch(p.cfg.FlushBatchSize))
	}
	if len(p.pending) == 0 {
		return false
	}
	if p.ship == nil {
		p.dropPending("request telemetry ship unavailable; dropping batch")
		return false
	}
	if p.shipPending(ctx) {
		p.pending = nil
		return ctx.Err() == nil
	}
	if ctx.Err() == nil {
		p.dropPending("request telemetry ship exhausted retries; dropping batch")
	}
	return false
}

// tickMinutes drains everything queued into the open minutes, readies the
// minutes that have closed (every minute when final), and ships the ready
// rows a batch at a time. A batch that exhausts its retries is dropped and
// the rest wait for the next tick, as one batch per tick does on the
// per-batch path.
func (p *requestTelemetryPublisher) tickMinutes(ctx context.Context, final bool) {
	// Folding is cheap and the ring overwrites when full, so take all of it.
	// The bound stops a producer that outpaces the drain from holding the
	// actor here.
	for range p.recorder.cfg.RingSize/p.cfg.FlushBatchSize + 1 {
		rows := p.recorder.DrainBatch(p.cfg.FlushBatchSize)
		for _, row := range rows {
			p.minutes.add(row)
		}
		if len(rows) < p.cfg.FlushBatchSize {
			break
		}
	}
	if final {
		p.minutes.closeAll()
	} else {
		grace := time.Duration(api.GatewayRequestTelemetryMinuteGraceSeconds) * time.Second
		p.minutes.close(p.cfg.Now(), grace, api.GatewayRequestTelemetryOpenBucketsMax)
	}
	if dropped := p.minutes.trimReady(api.GatewayRequestTelemetryOpenBucketsMax); len(dropped) != 0 {
		p.log.Warn("request telemetry backlog full; dropping oldest rows", slog.Int("rows", len(dropped)))
		p.recordPlatformDroppedRows(dropped)
	}
	for {
		if len(p.pending) == 0 {
			p.pending = p.minutes.takeReady(p.cfg.FlushBatchSize)
		}
		if len(p.pending) == 0 {
			return
		}
		if p.ship == nil {
			p.dropPending("request telemetry ship unavailable; dropping batch")
			continue
		}
		if p.shipPending(ctx) {
			p.pending = nil
			continue
		}
		if ctx.Err() == nil {
			p.dropPending("request telemetry ship exhausted retries; dropping batch")
		}
		return
	}
}

// shipPending records every acknowledged row as shipped. A partial response
// keeps only the rejected rows pending, with their original event IDs.
func (p *requestTelemetryPublisher) shipPending(ctx context.Context) bool {
	p.receiverAnswered = false
	for attempt := 0; attempt < p.cfg.MaxRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(time.Duration(1<<attempt) * 100 * time.Millisecond):
			}
		}
		if ctx.Err() != nil {
			return false
		}
		err := p.ship(ctx, p.pending)
		if err == nil {
			p.recordShipped(requestTelemetryCount(p.pending))
			return true
		}
		var partial *RequestTelemetryDeliveryError
		if errors.As(err, &partial) {
			p.receiverAnswered = p.receiverAnswered || len(partial.Accepted) != 0 || len(partial.Rejected) != 0
			p.acceptPartialDelivery(partial)
			if len(p.pending) == 0 {
				return true
			}
		}
		if ctx.Err() != nil {
			return false
		}
		p.log.Warn("request telemetry delivery incomplete", "attempt", attempt+1, "err", err)
	}
	return false
}

// acceptPartialDelivery keeps only the rows worth sending again. Accepted rows
// are shipped; rejected rows are dropped and journaled as losses now, so a row
// the receiver will never take (an app over its ingest cap) cannot hold the
// publisher in retry backoff while every other app's rows wait behind it.
func (p *requestTelemetryPublisher) acceptPartialDelivery(partial *RequestTelemetryDeliveryError) {
	remaining := make([]RequestTelemetryRow, 0, len(p.pending))
	var rejected []RequestTelemetryRow
	var shipped int64
	for _, row := range p.pending {
		switch {
		case partial.Accepted[row.EventID]:
			shipped += int64(normalizedRequestTelemetryCount(row.Count))
		case partial.Rejected[row.EventID]:
			rejected = append(rejected, row)
		default:
			remaining = append(remaining, row)
		}
	}
	p.recordShipped(shipped)
	if len(rejected) != 0 {
		p.recordDroppedRows(rejected, true)
	}
	p.pending = remaining
}

// Partial responses preserve accepted rows when another app is rejected.
// Rejected rows are final (the receiver must not be asked again); rows in
// neither map are retried.
type RequestTelemetryDeliveryError struct {
	Accepted map[uuid.UUID]bool
	Rejected map[uuid.UUID]bool
	Cause    error
}

func (e *RequestTelemetryDeliveryError) Error() string { return e.Cause.Error() }
func (e *RequestTelemetryDeliveryError) Unwrap() error { return e.Cause }

// recordDroppedRows journals rows lost to their apps. refused says apid
// refused them for the app (an ingest quota, a row it will never accept);
// otherwise the platform gave them up (the shutdown deadline).
func (p *requestTelemetryPublisher) recordDroppedRows(rows []RequestTelemetryRow, refused bool) {
	p.recorder.ringMu.Lock()
	for _, row := range rows {
		p.recorder.recordAppLossLocked(row)
	}
	p.recorder.ringMu.Unlock()
	p.recordDropped(requestTelemetryCount(rows), refused)
}

// recordPlatformDroppedRows records rows lost because the gateway could not
// deliver them (receiver unreachable, retries exhausted, backlog full). That
// is a platform gap, not one app's: it ends the node's healthy coverage so
// route health, the monitor and route removal treat the windows as
// incomplete. Attributing it to the apps in the batch left those windows
// "complete" with rows missing (prod 2026-11-09 19:20:16, 534 requests;
// ADR-20261028110044 amendment 8).
func (p *requestTelemetryPublisher) recordPlatformDroppedRows(rows []RequestTelemetryRow) {
	count := requestTelemetryCount(rows)
	if count <= 0 {
		return
	}
	p.recorder.ringMu.Lock()
	p.recorder.unattributedLosses += count
	p.recorder.ringMu.Unlock()
	p.recordDropped(count, false)
}

// requestTelemetryCount returns the number of original requests represented
// by rows. A row from an older caller may have Count=0; treat it as one so
// loss accounting never under-reports.
func requestTelemetryCount(rows []RequestTelemetryRow) int64 {
	var n int64
	for _, row := range rows {
		n += int64(normalizedRequestTelemetryCount(row.Count))
	}
	return n
}

func normalizedRequestTelemetryCount(count int) int {
	if count < 1 {
		return 1
	}
	return count
}

func (p *requestTelemetryPublisher) recordDropped(n int64, refused bool) {
	if n <= 0 {
		return
	}
	p.droppedTotal.Add(n)
	if p.cfg.OnDropped != nil {
		p.cfg.OnDropped(n)
	}
	if refused {
		return
	}
	p.platformDroppedTotal.Add(n)
	if p.cfg.OnPlatformDropped != nil {
		p.cfg.OnPlatformDropped(n)
	}
}

func (p *requestTelemetryPublisher) recordShipped(n int64) {
	if n <= 0 {
		return
	}
	p.shippedTotal.Add(n)
	if p.cfg.OnShipped != nil {
		p.cfg.OnShipped(n)
	}
}

// requestTelemetryExactPerBucket bounds the exact samples kept per collapse
// bucket: per drained batch on the per-batch path (at most 60 a minute with
// the default 5 s flush), per minute with MinuteCollapse. The receiver's
// per-account row budget (DebugTelemetryRequestsPerMinute) still bounds the
// total.
const requestTelemetryExactPerBucket = 5

// exactTelemetryRow is an exact sample as it ships: the request's own trace,
// time and latency, with the event ID and count bucketed gave it.
func exactTelemetryRow(original, bucketed RequestTelemetryRow) RequestTelemetryRow {
	original.EventID = bucketed.EventID
	original.Count = bucketed.Count
	original.LatencySumMS, original.LatencyMaxMS, original.latencyExact = bucketed.LatencySumMS, bucketed.LatencyMaxMS, bucketed.latencyExact
	return original
}

// collapseRequestTelemetry collapses burst traffic into one row per
// (app_id, deployment_id, route, method, status, dimensions,
// minute_bucket, latency_bucket) with a Count field that aggregates
// the number of original rows that folded into the bucket. The latency
// bucket is deliberately part of the key: a single minute-level maximum
// makes p95/p99 mathematically impossible after collapse. The bounded
// buckets preserve the distribution with a small, documented quantization
// error while still keeping storage cardinality bounded.
//
// Aggregation rules (PR-B):
//
//   - Key tuple: (AccountID, AppID, DeploymentID, Route, Method,
//     Status, normalized dimensions, MinuteBucket(received_at),
//     LatencyBucket(LatencyMS), WakeID). Minute bucket = received_at. The
//     instance identifier is carried as representative metadata and is
//     cleared when a collapsed bucket spans multiple instances.
//     truncated to the minute so all rows within a 60-second window
//     fold together. LatencyBucket uses fine-grained 10ms buckets for
//     normal request latencies and progressively wider buckets for very
//     slow requests; the maximum quantization error is bounded by the
//     selected bucket width.
//   - LatencyMS in the aggregate: the inclusive upper bound of the
//     latency bucket. Percentile queries expand Count over these bounded
//     representatives, so p50/p95/p99 no longer collapse to a weighted
//     per-minute maximum. Values are conservative by at most one bucket
//     width, which is preferable to silently reporting a false exact
//     percentile.
//   - Count: starts at 1, increments per duplicate key. The
//     CHECK constraint count >= 1 (migrations/00428) keeps a
//     bug from persisting zero.
//   - ColdBoot is part of the bucket key. Warm and cold-boot requests
//     must remain separate so weighted cold-boot counts and percentiles
//     don't mistake every request in a mixed bucket for a cold wake.
//   - TraceID: first non-empty string in iteration order. The
//     W3C trace propagates across requests inside the bucket
//     99% of the time, so the first one is representative.
//     Empty buckets (no trace_ids) get "" — same as the
//     recorder's behavior on a single request with no
//     trace context.
//   - ReceivedAt: MinuteBucket of the FIRST row. Same key as
//     the bucket, so the apid receiver doesn't have to
//     re-truncate; lets the query plan match the (received_at
//     DESC) index ordering exactly.
//   - Exact samples (ADR-127 amendment 2026-10-31): the first
//     requestTelemetryExactPerBucket rows marked exactSample (server
//     errors, apps with in-guest tracing) in a bucket are shipped as
//     their own rows with their own trace ID, exact time and exact
//     latency, so a request ID resolves to that request and its guest
//     spans have a row to merge into. Later ones fold into the bucket as
//     before; Count totals are unchanged.
//
// Output ordering: insertion-order of the FIRST row per bucket.
// Stable so tests can assert against the output slice without
// sort. The order matters for the publisher's ship semantics:
// the ship function streams in slice order, so the resulting
// Postgres rows land in the same order — same query plan
// every run, no flaky dashboard rendering.
func collapseRequestTelemetry(rows []RequestTelemetryRow) []RequestTelemetryRow {
	if len(rows) == 0 {
		return nil
	}
	// Map keyed by canonical-bucket string. Value: index into
	// the output slice. Pre-size the map so the common case
	// (single bucket dominating) avoids rehash.
	bucketIdx := make(map[string]int, len(rows)/4+1)
	var exactKept map[string]int
	out := make([]RequestTelemetryRow, 0, len(rows)/4+1)
	for _, original := range rows {
		row, key := requestTelemetryBucketed(original)
		if key == "" {
			out = append(out, row)
			continue
		}
		if original.exactSample && exactKept[key] < exactSamplesPerBucket(original) {
			if exactKept == nil {
				exactKept = make(map[string]int)
			}
			exactKept[key]++
			out = append(out, exactTelemetryRow(original, row))
			continue
		}
		idx, ok := bucketIdx[key]
		if !ok {
			out = append(out, row)
			bucketIdx[key] = len(out) - 1
			continue
		}
		mergeRequestTelemetry(&out[idx], row)
	}
	return out
}

// exactSamplesPerBucket is how many exact rows row's bucket keeps in a minute.
// Status is part of the bucket key, so a 5xx bucket keeps the server-error
// sample and a non-5xx bucket's exact rows are traced requests, whose guest
// spans need their own row (ADR-127 amendment 2026-11-10).
func exactSamplesPerBucket(row RequestTelemetryRow) int {
	if row.Status >= 500 {
		return requestTelemetryExactPerBucket
	}
	return api.GatewayRequestTelemetryTracedExactPerBucket
}

// requestTelemetryBucketed gives row an event ID and a count, quantizes it
// into its collapse bucket and returns the bucket key. An exact row
// (preserveExact) keeps its values and returns an empty key: it never folds.
func requestTelemetryBucketed(row RequestTelemetryRow) (RequestTelemetryRow, string) {
	if row.EventID == uuid.Nil {
		row.EventID = uuid.New()
	}
	row.Count = normalizedRequestTelemetryCount(row.Count)
	if !row.latencyExact {
		latency := max(row.LatencyMS, 0)
		row.LatencySumMS, row.LatencyMaxMS, row.latencyExact = int64(latency)*int64(row.Count), latency, true
	}
	if row.preserveExact {
		return row, ""
	}
	// A bucket representative cannot be read as an individual request.
	row.PublicRequestID = ""
	row.SubjectHash = ""
	row.LatencyMS = requestTelemetryLatencyBucketUpperBound(row.LatencyMS)
	row.WakeWaitMS = requestTelemetryLatencyBucketUpperBound(row.WakeWaitMS)
	row.GuestDurationMS = requestTelemetryLatencyBucketUpperBound(row.GuestDurationMS)
	row.GuestCPUTimeMS = requestTelemetryCPUTimeBucketUpperBound(row.GuestCPUTimeMS)
	row.GuestPeakRSSMB = requestTelemetryMemoryBucketUpperBound(row.GuestPeakRSSMB)
	bucket := row.ReceivedAt.Truncate(time.Minute)
	key := bucketKey{
		FlagEvidenceJSON:                     row.FlagEvidenceJSON,
		AccountID:                            row.AccountID,
		AppID:                                row.AppID,
		DeploymentID:                         row.DeploymentID,
		Route:                                row.Route,
		Method:                               row.Method,
		Status:                               row.Status,
		UAFamily:                             row.UAFamily,
		ReferrerHost:                         row.ReferrerHost,
		Country:                              row.Country,
		WakeID:                               row.WakeID,
		ExecutionPath:                        row.ExecutionPath,
		ExecutionWakeID:                      row.ExecutionWakeID,
		WakeWaitMS:                           row.WakeWaitMS,
		TraceInferred:                        row.TraceInferred,
		PlatformRefusal:                      row.PlatformRefusal,
		DeploymentPinned:                     row.DeploymentPinned,
		LongLived:                            row.LongLived,
		GuestRuntime:                         row.GuestRuntime,
		GuestOutcome:                         row.GuestOutcome,
		GuestErrorClass:                      row.GuestErrorClass,
		GuestDurationBucket:                  row.GuestDurationMS,
		GuestCPUBucket:                       row.GuestCPUTimeMS,
		GuestRSSBucket:                       row.GuestPeakRSSMB,
		GuestResourceUsageAvailable:          row.GuestResourceUsageAvailable,
		ConsumerID:                           row.ConsumerID,
		PlatformTenantID:                     row.PlatformTenantID,
		PlatformTenantSurfaceID:              row.PlatformTenantSurfaceID,
		PlatformTenantJWTAuthorizationRuleID: row.PlatformTenantJWTAuthorizationRuleID,
		UsageOutboxed:                        row.UsageOutboxed,
		NodeID:                               row.NodeID,
		Region:                               row.Region,
		CommitSHA:                            row.CommitSHA,
		DeploymentTag:                        row.DeploymentTag,
		DeploymentCreatedAt:                  row.DeploymentCreatedAt,
		ImageDigest:                          row.ImageDigest,
		ColdBoot:                             row.ColdBoot,
		LatencyBucket:                        row.LatencyMS,
		ContentOutcome:                       row.ContentOutcome,
		AnalyticsCounted:                     row.AnalyticsCounted,
		AdmittedMinute:                       row.AdmittedMinute,
		bucket:                               bucket,
	}.String()
	row.ReceivedAt = bucket
	return row, key
}

// mergeRequestTelemetry folds row into agg, a row of the same bucket.
func mergeRequestTelemetry(agg *RequestTelemetryRow, row RequestTelemetryRow) {
	agg.Count += row.Count
	agg.LatencySumMS += row.LatencySumMS
	agg.LatencyMaxMS = max(agg.LatencyMaxMS, row.LatencyMaxMS)
	agg.latencyExact = agg.latencyExact && row.latencyExact
	// First non-empty TraceID wins.
	if agg.TraceID == "" && row.TraceID != "" {
		agg.TraceID = row.TraceID
	}
	// Warm traffic can span multiple instances while retaining the same
	// bounded bucket. Keep an instance only when it is unambiguous.
	if agg.InstanceID != row.InstanceID {
		agg.InstanceID = ""
	}
}

// bucketKey is the canonical-bucket hashable composite for the
// collapse aggregate. NOT exported — the collapse function is the only
// reader; the apid receiver never sees bucketKey, only the resulting
// RequestTelemetryRow.
type bucketKey struct {
	FlagEvidenceJSON                     string
	AccountID                            uuid.UUID
	AppID                                uuid.UUID
	DeploymentID                         uuid.UUID
	Route                                string
	Method                               string
	Status                               int
	UAFamily                             string
	ReferrerHost                         string
	Country                              string
	WakeID                               string
	ExecutionPath                        string
	ExecutionWakeID                      string
	WakeWaitMS                           int
	TraceInferred                        bool
	PlatformRefusal                      bool
	DeploymentPinned                     bool
	LongLived                            bool
	GuestRuntime                         string
	GuestOutcome                         string
	GuestErrorClass                      string
	GuestDurationBucket                  int
	GuestCPUBucket                       int
	GuestRSSBucket                       int
	GuestResourceUsageAvailable          bool
	ConsumerID                           string
	PlatformTenantID                     string
	PlatformTenantSurfaceID              string
	PlatformTenantJWTAuthorizationRuleID string
	UsageOutboxed                        bool
	NodeID                               string
	Region                               string
	CommitSHA                            string
	DeploymentTag                        string
	DeploymentCreatedAt                  string
	ImageDigest                          string
	ColdBoot                             bool
	LatencyBucket                        int
	ContentOutcome                       string
	AnalyticsCounted                     bool
	AdmittedMinute                       time.Time
	bucket                               time.Time
}

func (k bucketKey) String() string {
	// Include every dimension in the key; the Go-syntax representation
	// preserves field boundaries and avoids delimiter collisions in route or
	// deployment metadata.
	return fmt.Sprintf("%#v", k)
}

func requestTelemetryMemoryBucketUpperBound(megabytes int) int {
	if megabytes <= 0 {
		return 0
	}
	width := 256
	switch {
	case megabytes <= 64:
		width = 4
	case megabytes <= 256:
		width = 16
	case megabytes <= 1024:
		width = 64
	}
	return ((megabytes + width - 1) / width) * width
}

// requestTelemetryCPUTimeBucketUpperBound keeps CPU/request useful at the
// single-digit and low-double-digit millisecond range while still bounding
// cardinality for unusually expensive handlers.
func requestTelemetryCPUTimeBucketUpperBound(cpuMS int) int {
	if cpuMS <= 0 {
		return 0
	}
	width := 100
	switch {
	case cpuMS <= 100:
		width = 1
	case cpuMS <= 500:
		width = 5
	case cpuMS <= 2_000:
		width = 25
	}
	return ((cpuMS + width - 1) / width) * width
}

func requestTelemetryLatencyBucketUpperBound(latencyMS int) int {
	return api.RequestTelemetryLatencyBucketUpperBound(latencyMS)
}

// RequestTelemetryAppGap is a loss delta plus a complete backlog snapshot.
type RequestTelemetryAppGap struct {
	AppID        uuid.UUID
	DroppedCount int64
	PendingCount int
	// AnalyticsDroppedCount and AnalyticsPendingCount are the analytics
	// part (ADR-20261103113952 amendment 6): requests lost to analytics
	// since the last acknowledged heartbeat, and requests whose analytics
	// are late: rollups past their send time and raw rows the gateway did
	// not count still waiting to ship.
	AnalyticsDroppedCount int64
	AnalyticsPendingCount int
}

// RequestTelemetryAnalyticsCoverage is a heartbeat's analytics part, set
// only by a gateway that counts its own analytics.
type RequestTelemetryAnalyticsCoverage struct {
	Counting                 bool
	UnattributedDroppedTotal int64
}

// RequestTelemetryCoverage describes completed-request delivery, not client migration.
type RequestTelemetryCoverage struct {
	Enabled                  bool
	SamplingBasisPoints      int
	DroppedTotal             int64
	PendingCount             int
	SourceAt                 time.Time
	AppScoped                bool
	UnattributedDroppedTotal int64
	AppGaps                  []RequestTelemetryAppGap
	Analytics                *RequestTelemetryAnalyticsCoverage
	// CleanStop marks the last heartbeat of a publisher that delivered every
	// row before stopping: the node's next boot continues its coverage.
	CleanStop bool
}

// requestTelemetryCleanStopTimeout bounds the final heartbeat. The node's
// next boot must heartbeat within the receiver's silence grace of it.
const requestTelemetryCleanStopTimeout = 2 * time.Second

// reportFinalCoverage sends the stopping publisher's last heartbeat: the
// rows its final drain gave up on would otherwise never be reported. It runs
// after the drain, whose budget may be spent, so it has its own.
// ctx is the actor's, already cancelled when it stops; only its values carry.
func (p *requestTelemetryPublisher) reportFinalCoverage(ctx context.Context, clean bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTelemetryCleanStopTimeout)
	defer cancel()
	p.reportCoverageWith(ctx, clean)
}

func (p *requestTelemetryPublisher) reportCoverage(ctx context.Context) {
	p.reportCoverageWith(ctx, false)
}

func (p *requestTelemetryPublisher) reportCoverageWith(ctx context.Context, cleanStop bool) {
	if p.cfg.OnCoverage == nil {
		return
	}
	p.recorder.ringMu.Lock()
	coverage := RequestTelemetryCoverage{Enabled: p.recorder.cfg.Enabled, SamplingBasisPoints: 10000,
		DroppedTotal: p.DroppedTotal() + p.recorder.OverwrittenTotal(), PendingCount: p.recorder.len, SourceAt: p.cfg.Now().UTC(),
		AppScoped: true, UnattributedDroppedTotal: p.recorder.unattributedLosses, CleanStop: cleanStop}
	gaps := make(map[uuid.UUID]RequestTelemetryAppGap)
	for app, n := range p.recorder.appLosses {
		gaps[app] = RequestTelemetryAppGap{AppID: app, DroppedCount: n}
	}
	analytics := p.recorder.analytics
	for i := 0; i < p.recorder.len; i++ {
		row := p.recorder.ring[(p.recorder.head+i)%len(p.recorder.ring)]
		if row.AppID == uuid.Nil {
			continue
		}
		gap := gaps[row.AppID]
		gap.AppID = row.AppID
		gap.PendingCount++
		if analytics != nil && !row.AnalyticsCounted {
			gap.AnalyticsPendingCount += normalizedRequestTelemetryCount(row.Count)
		}
		gaps[row.AppID] = gap
	}
	if p.minutes != nil {
		// Requests in closed minutes still waiting to ship are pending; an
		// open minute is read by no window yet (ADR-20261028110044
		// amendment 4).
		for app, n := range p.minutes.undeliveredByApp() {
			coverage.PendingCount += n
			if app == uuid.Nil {
				continue
			}
			gap := gaps[app]
			gap.AppID = app
			gap.PendingCount += n
			gaps[app] = gap
		}
	}
	if analytics != nil {
		// The analytics part (ADR-20261103113952 amendment 6). Rollups
		// late past their send time, and raw rows the gateway did not
		// count, are pending for analytics; raw delivery does not wait on
		// rollups.
		coverage.Analytics = &RequestTelemetryAnalyticsCoverage{Counting: analytics.active.Load(), UnattributedDroppedTotal: p.recorder.analyticsUnattributed}
		late := analytics.undelivered()
		if p.minutes != nil {
			for app, n := range p.minutes.undeliveredWhere(func(row RequestTelemetryRow) bool { return !row.AnalyticsCounted }) {
				late[app] += int64(n)
			}
		}
		for app, n := range late {
			if app == uuid.Nil || n == 0 {
				continue
			}
			gap := gaps[app]
			gap.AppID = app
			gap.AnalyticsPendingCount += int(n)
			gaps[app] = gap
		}
		for app, n := range p.recorder.analyticsLosses {
			gap := gaps[app]
			gap.AppID = app
			gap.AnalyticsDroppedCount = n
			gaps[app] = gap
		}
	}
	for _, gap := range gaps {
		coverage.AppGaps = append(coverage.AppGaps, gap)
	}
	p.recorder.ringMu.Unlock()
	sort.Slice(coverage.AppGaps, func(i, j int) bool { return coverage.AppGaps[i].AppID.String() < coverage.AppGaps[j].AppID.String() })
	if err := p.cfg.OnCoverage(ctx, coverage); err != nil {
		p.log.Warn("request telemetry coverage heartbeat failed", "err", err)
		return
	}
	// Subtract only acknowledged deltas; concurrent losses remain in the journal.
	p.recorder.ringMu.Lock()
	for _, gap := range coverage.AppGaps {
		if n := p.recorder.appLosses[gap.AppID] - gap.DroppedCount; n > 0 {
			p.recorder.appLosses[gap.AppID] = n
		} else {
			delete(p.recorder.appLosses, gap.AppID)
		}
		if n := p.recorder.analyticsLosses[gap.AppID] - gap.AnalyticsDroppedCount; n > 0 {
			p.recorder.analyticsLosses[gap.AppID] = n
		} else {
			delete(p.recorder.analyticsLosses, gap.AppID)
		}
	}
	p.recorder.ringMu.Unlock()
}
