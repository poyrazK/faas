// Package imaged — daemon loop. The Loop is the M8 readiness glue: it owns
// the LISTEN subscriber (notifications arrive as db.Notification), the
// nightly GC tick (spec §4.6: keep the bounded rollback window per app,
// fleet budget pressure evicts biggest accounts first), and the one-shot FC-version
// sweep (spec §4.4: "on FC upgrade, mark all snapshots stale", ADR-005).
//
// All filesystem + state mutation goes through Handler. The Loop only
// orchestrates when each subsystem acts.
package imaged

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

const (
	staleDeploymentSweepEvery = 5 * time.Minute
	// signatureRevalidationEvery bounds how long a rolled-back image the
	// current trust list rejects can serve (ADR-20261020085706 amendment 14).
	signatureRevalidationEvery = 5 * time.Minute
	staleDeploymentThreshold   = 2 * time.Hour
	staleDeploymentBatchSize   = 64
	securityScanSweepEvery     = 6 * time.Hour
	// Evidence leases are checked much more frequently than the expensive
	// scanner sweep so an enforce-mode app cannot continue serving after its
	// last verified result has expired.
	securityScanLeaseSweepEvery = time.Minute
)

// Loop is the imaged M8 daemon loop. cmd/imaged constructs it after wiring
// the Handler's collaborators (store, notifier, OCI puller, builder).
type Loop struct {
	handler *Handler
	store   state.Store
	// signatureSweep keeps periodic signature revalidations from overlapping.
	signatureSweep sync.Mutex
	// leaseRescans records when an expired-evidence rescan started, per
	// deployment, so the security lease waits for it once (amendment 14).
	leaseRescanMu sync.Mutex
	leaseRescans  map[string]time.Time
	// rescanBackoff spaces out live rescans that keep failing to run.
	rescanBackoff rescanBackoff
	// sweepNode caches this imaged's compute node ID for the node-scoped
	// security sweeps (bug hunt O32).
	sweepNodeMu sync.Mutex
	sweepNode   string
	// crashCaptureCryptoEvery overrides the ADR-733 crash capture
	// encryption cadence in tests; zero uses crashCaptureCryptoEvery.
	crashCaptureCryptoEvery time.Duration
	pool                    *pgxpool.Pool
	log                     *slog.Logger
	now                     func() time.Time
	lvUsedPct               func(ctx context.Context) (float64, error)
	gcEvery                 time.Duration // default 24h; tests shrink to ms
	securityScanEvery       time.Duration // default 6h; tests shrink to ms
	securityLeaseEvery      time.Duration // default 1m; tests shrink to ms
	detectFC                func(ctx context.Context) (string, error)
	appsRoot                string
	storageRoot             string
	gcMu                    sync.Mutex
	// securityScanRunning keeps the start-up rescan goroutine and the loop's
	// ticks from sweeping at the same time.
	securityScanRunning atomic.Bool
	// prep prepares deployments' images off the loop; nil prepares inline.
	prep *imagePrepWorkers
	// releaseApprovalOffset rotates the bounded approval recovery scan.
	releaseApprovalOffset int
	// staleDeploymentOffset rotates past active builds and intentional holds.
	// Both offsets are owned by the loop goroutine.
	staleDeploymentOffset int

	remoteDeleteBacklogCount     prometheus.Gauge
	remoteDeleteBacklogOldestAge prometheus.Gauge
	remoteDeleteFailures         prometheus.Counter
	mcpRecoveryAttempts          *prometheus.CounterVec
	mcpHoldDuration              prometheus.Histogram
	crashMetrics                 *crashCaptureMetrics

	// Injected channels so tests never block on time.Sleep. Defaults are
	// built in NewLoop and can be overridden by the With*Channel helpers.
	gcCh            <-chan time.Time
	fcCh            <-chan struct{}
	securityScanCh  <-chan time.Time
	securityLeaseCh <-chan time.Time
}

// LoopConfig bundles the dependencies NewLoop needs. Kept as a struct so
// tests can build it once with stub collaborators instead of threading six
// positional args through.
type LoopConfig struct {
	Handler            *Handler
	Store              state.Store
	Pool               *pgxpool.Pool
	Log                *slog.Logger
	Now                func() time.Time
	LvUsedPct          func(ctx context.Context) (float64, error)
	DetectFC           func(ctx context.Context) (string, error)
	AppsRoot           string
	StorageRoot        string
	GCEvery            time.Duration
	SecurityScanEvery  time.Duration
	SecurityLeaseEvery time.Duration
	// ImagePrepWorkers is how many deployments the loop prepares at once
	// (ADR-20261029174438). Zero or one prepares inline on the loop.
	ImagePrepWorkers int
}

// NewLoop returns a Loop wired with sane defaults. The caller (cmd/imaged)
// supplies real collaborators; tests build a LoopConfig with fakes.
func NewLoop(cfg LoopConfig) *Loop {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	if cfg.GCEvery == 0 {
		cfg.GCEvery = 24 * time.Hour
	}
	if cfg.SecurityScanEvery == 0 {
		cfg.SecurityScanEvery = securityScanSweepEvery
	}
	if cfg.SecurityLeaseEvery == 0 {
		cfg.SecurityLeaseEvery = securityScanLeaseSweepEvery
	}
	loop := &Loop{
		handler:            cfg.Handler,
		store:              cfg.Store,
		pool:               cfg.Pool,
		log:                cfg.Log,
		now:                cfg.Now,
		lvUsedPct:          cfg.LvUsedPct,
		detectFC:           cfg.DetectFC,
		prep:               newImagePrepWorkers(cfg.ImagePrepWorkers),
		appsRoot:           cfg.AppsRoot,
		storageRoot:        cfg.StorageRoot,
		gcEvery:            cfg.GCEvery,
		securityScanEvery:  cfg.SecurityScanEvery,
		securityLeaseEvery: cfg.SecurityLeaseEvery,
	}
	if cfg.Handler != nil && cfg.Handler.ops != nil {
		loop.remoteDeleteBacklogCount = prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "imaged_snapshot_remote_delete_backlog_count",
			Help: "Number of stale snapshot rows retained because remote artifact deletion has not completed.",
		})
		loop.remoteDeleteBacklogOldestAge = prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "imaged_snapshot_remote_delete_backlog_oldest_age_seconds",
			Help: "Age in seconds of the oldest stale snapshot awaiting verified remote deletion.",
		})
		loop.remoteDeleteFailures = prometheus.NewCounter(prometheus.CounterOpts{
			Name: "imaged_snapshot_remote_delete_failures_total",
			Help: "Remote snapshot artifact deletion failures; the snapshot row remains as a retryable durable tombstone.",
		})
		loop.mcpRecoveryAttempts = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "imaged_mcp_task_promotion_recovery_attempts_total", Help: "Durable MCP promotion recovery attempts by outcome."}, []string{"outcome"})
		loop.mcpHoldDuration = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "imaged_mcp_task_promotion_hold_duration_seconds", Help: "Hold duration when MCP promotion recovery completes.", Buckets: []float64{5, 15, 30, 60, 300, 900, 3600, 86400}})
		cfg.Handler.ops.Registry().MustRegister(loop.mcpRecoveryAttempts, loop.mcpHoldDuration)
		cfg.Handler.ops.Registry().MustRegister(
			loop.remoteDeleteBacklogCount,
			loop.remoteDeleteBacklogOldestAge,
			loop.remoteDeleteFailures,
		)
		loop.crashMetrics = newCrashCaptureMetrics(cfg.Handler.ops.Registry())
	}
	return loop
}

// WithGCChannel swaps the GC tick channel. Used by tests to drive a
// deterministic tick boundary without sleeping.
func (l *Loop) WithGCChannel(ch <-chan time.Time) *Loop {
	if ch != nil {
		l.gcCh = ch
	}
	return l
}

// WithFCSweepCh swaps the one-shot FC sweep channel. Tests send on this
// channel to fire the sweep manually.
func (l *Loop) WithFCSweepCh(ch <-chan struct{}) *Loop {
	if ch != nil {
		l.fcCh = ch
	}
	return l
}

// WithSecurityScanChannel swaps the periodic security re-scan channel. Tests
// use it to drive a deterministic re-evaluation without waiting six hours.
func (l *Loop) WithSecurityScanChannel(ch <-chan time.Time) *Loop {
	if ch != nil {
		l.securityScanCh = ch
	}
	return l
}

// WithSecurityLeaseChannel swaps the continuous evidence-lease channel. Tests
// use it to drive lease expiry without waiting for the one-minute ticker.
func (l *Loop) WithSecurityLeaseChannel(ch <-chan time.Time) *Loop {
	if ch != nil {
		l.securityLeaseCh = ch
	}
	return l
}

// Run blocks until ctx is cancelled. It owns the LISTEN subscriber, the GC
// tick, the one-shot FC sweep, the scanner sweep, the evidence lease sweep,
// and ctx.Done. Mirrors
// pkg/sched/loop.go::Run.
//
// PR-B: builderd owns the build-queue durability surface now (its
// in-process worker polls with FOR UPDATE SKIP LOCKED). imaged no
// longer re-emits db.NotifyBuildQueued on a reap tick; only the
// deployment-side signals (NotifyDeploymentChanged,
// NotifySnapshotBoot, NotifySnapshotWritten, NotifyDeploymentReady,
// NotifyAppTaskChanged,
// NotifyAppChanged) drive
// imaged's handlers.
//
// Tests can drive the loop without a pool by passing nil Pool; in that
// mode the LISTEN subscriber is skipped and the loop is purely ticker
// driven.
func (l *Loop) Run(ctx context.Context) error {
	if l.handler != nil && l.handler.postCaptureMetrics != nil {
		m := l.handler.postCaptureMetrics
		observeCtx, stopObservation := context.WithCancel(ctx)
		defer stopObservation()
		m.start(ctx)
		defer m.stop()
		reader, _ := l.store.(state.PostCaptureObservationStore)
		go m.run(observeCtx, reader, l.log)
	}
	if l.handler != nil && l.handler.preparationMetrics != nil {
		m := l.handler.preparationMetrics
		observeCtx, stopObservation := context.WithCancel(ctx)
		defer stopObservation()
		m.start(ctx)
		defer m.stop()
		reader, _ := l.store.(state.ImagePreparationProgressObservationStore)
		go m.run(observeCtx, reader, l.handler.nodeName, l.log)
	}
	if l.handler != nil && l.handler.handoffMetrics != nil {
		m := l.handler.handoffMetrics
		observeCtx, stopObservation := context.WithCancel(ctx)
		defer stopObservation()
		m.start(ctx)
		defer m.stop()
		reader, _ := l.store.(state.BuildImageHandoffObservationStore)
		go m.run(observeCtx, reader, l.handler.nodeName, l.log)
	}
	// Image preparations still running on workers return before Run does.
	defer l.prep.wait()
	// Serialize recovery with notification handling: replay cannot race an
	// imaged conversion in this process, and deployment status deduplicates it.
	// With workers on, both hand a deployment to the workers instead, which
	// never prepare one deployment twice at once.
	buildTicker := time.NewTicker(2 * time.Second)
	defer buildTicker.Stop()
	jobMaterializationTicker := time.NewTicker(30 * time.Second)
	defer jobMaterializationTicker.Stop()
	staleDeploymentTicker := time.NewTicker(staleDeploymentSweepEvery)
	defer staleDeploymentTicker.Stop()
	releaseApprovalTicker := time.NewTicker(releaseApprovalHoldSweepEvery)
	defer releaseApprovalTicker.Stop()
	signatureTicker := time.NewTicker(signatureRevalidationEvery)
	defer signatureTicker.Stop()
	securityScanEvery := l.securityScanEvery
	if securityScanEvery <= 0 {
		securityScanEvery = securityScanSweepEvery
	}
	securityScanTicker := time.NewTicker(securityScanCheckEvery(securityScanEvery))
	defer securityScanTicker.Stop()
	securityLeaseEvery := l.securityLeaseEvery
	if securityLeaseEvery <= 0 {
		securityLeaseEvery = securityScanLeaseSweepEvery
	}
	securityLeaseTicker := time.NewTicker(securityLeaseEvery)
	defer securityLeaseTicker.Stop()

	if l.gcCh == nil {
		t := time.NewTicker(l.gcEvery)
		defer t.Stop()
		l.gcCh = t.C
	}
	if l.fcCh == nil {
		// One-shot FC sweep at startup. The channel yields exactly one
		// struct{} after construction.
		once := make(chan struct{}, 1)
		once <- struct{}{}
		l.fcCh = once
	}
	if l.securityScanCh == nil {
		l.securityScanCh = securityScanTicker.C
	}
	if l.securityLeaseCh == nil {
		l.securityLeaseCh = securityLeaseTicker.C
	}

	var notif <-chan db.Notification
	if l.pool != nil {
		var err error
		// F-11: switched from Subscribe to SubscribeWithReconnect — the
		// outer channel stays open across Postgres restarts so the daemon
		// keeps reacting to deploys/rolls/deletes instead of going silent
		// (the silent-LISTEN-close bug). The wrapper owns its own cancel
		// via its deferred goroutine; ctx cancel propagates.
		//
		// PR-B: NotifyBuildQueued is no longer here — builderd owns the
		// build-queue durability surface (in-process worker + SKIP
		// LOCKED) and is the single consumer of the build_queued
		// channel. imaged reacts to NotifyDeploymentChanged +
		// NotifySnapshotBoot for the deploy pipeline, and job_changed
		// for OCI job-image materialization.
		notif, err = db.SubscribeWithReconnect(ctx, l.pool, []string{
			db.NotifyDeploymentChanged,
			db.NotifyEnvironmentWorkloadImage,
			db.NotifyJobChanged,
			db.NotifySnapshotBoot,
			db.NotifySnapshotWritten,
			db.NotifyDeploymentReady,
			db.NotifyAppTaskChanged,
			db.NotifyAppChanged,
			// Issue #472 / ADR-054: cosign trusted-publisher CRUD
			// (apid → imaged refresh) + imaged-side audit emits
			// (imaged → apid-side pkg/audit writer). Both are
			// routed via pg_notify so the audit write surface
			// stays single-sourced in apid.
			db.NotifyTrustedSignerChanged,
			db.NotifyAuditEvent,
		}, l.log)
		if err != nil {
			return err
		}
	}

	l.recoverBuildHandoffs(ctx)
	l.recoverMCPTaskPromotions(ctx)
	l.reconcileStaleDeployments(ctx)
	if l.handler != nil {
		if err := l.handler.MaterializeExecutionEnvironments(ctx); err != nil {
			l.log.Warn("imaged: Run environment reconciliation failed")
		}
		if err := l.handler.MaterializePendingJobs(ctx); err != nil {
			l.log.Warn("imaged: reconcile pending job images", "err", err)
		}
	}
	// A daemon that restarts more often than gcEvery would otherwise never
	// reclaim anything because every restart resets the ticker. Run one sweep
	// after recovery so cleanup makes progress on frequently updated nodes.
	go l.runGCTick(ctx, l.now())
	// ADR-733: crash capture encryption, staging, purge and expiry run on
	// their own goroutine (they stream whole guest memory images) and
	// expire on time regardless of disk pressure.
	go l.runCrashCaptureCrypto(ctx)
	go l.runScannerDBRefresh(ctx)
	go l.reconcileSecurityScans(ctx, l.now(), securityScanEvery)
	go l.runProducedEvidenceRenewal(ctx)
	go l.reconcileSecurityLeases(ctx, l.now(), securityScanEvery)
	go l.reconcileSecuritySignatures(ctx, l.now())

	for {
		select {
		case <-ctx.Done():
			return nil
		case n, ok := <-notif:
			// F-11: outer channel never closes on conn drop (the wrapper
			// resubscribes internally). The only `ok==false` path is ctx
			// cancel. Leave the safety branch for paranoia.
			if !ok {
				return nil
			}
			l.handleLoopNotification(ctx, n)
		case <-buildTicker.C:
			l.recoverBuildHandoffs(ctx)
			l.recoverMCPTaskPromotions(ctx)
		case <-jobMaterializationTicker.C:
			if l.handler != nil {
				if err := l.handler.MaterializeExecutionEnvironments(ctx); err != nil {
					l.log.Warn("imaged: Run environment reconciliation failed")
				}
				if err := l.handler.MaterializePendingJobs(ctx); err != nil {
					l.log.Warn("imaged: reconcile pending job images", "err", err)
				}
			}
		case <-staleDeploymentTicker.C:
			l.reconcileStaleDeployments(ctx)
		case <-releaseApprovalTicker.C:
			l.resumeReleaseApprovalHolds(ctx)
		case <-signatureTicker.C:
			// ADR-20261020085706 amendment 14: a rollback (manual or
			// automatic) or signing turned on later can put an image the
			// current trust list rejects back into service; revalidate every
			// live signed image periodically, not only on start and signer
			// changes.
			if l.signatureSweep.TryLock() {
				go func() {
					defer l.signatureSweep.Unlock()
					l.reconcileSecuritySignatures(ctx, l.now())
				}()
			}
		case tick := <-l.securityScanCh:
			l.reconcileSecurityScans(ctx, tick, securityScanEvery)
		case tick := <-l.securityLeaseCh:
			l.reconcileSecurityLeases(ctx, tick, securityScanEvery)
		case <-l.gcCh:
			l.runGCTick(ctx, l.now())
		case <-l.fcCh:
			// F-08: drain fcCh only on a successful sweep. A failed
			// detectFC leaves the buffered value on the channel so the
			// next select iteration retries the detect.
			if l.runFCSweep(ctx) {
				l.fcCh = nil
			}
		}
	}
}

// runScannerDBRefresh keeps the vulnerability database current on its own
// goroutine (ADR-20261028102540): at start, then every
// api.ScannerDBRefreshEvery, so a download never holds the main loop.
func (l *Loop) runScannerDBRefresh(ctx context.Context) {
	if l.handler == nil {
		return
	}
	ticker := time.NewTicker(api.ScannerDBRefreshEvery)
	defer ticker.Stop()
	for {
		l.handler.refreshScannerDB(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// reconcileStaleDeployments terminates old pipeline rows that have no active
// build behind them. The candidate query is bounded and the final
// CancelDeploymentTx transition is CAS-guarded, so a row that becomes live or
// terminal after selection is preserved. Builder-backed rows remain owned by
// builderd's stuck-build reaper and are skipped here.
func (l *Loop) reconcileStaleDeployments(ctx context.Context) {
	if l == nil || l.store == nil {
		return
	}
	now := l.now().UTC()
	cutoff := now.Add(-staleDeploymentThreshold)
	// Every candidate is visited: rows deliberately left in flight (a release
	// waiting for approval, an MCP hold, a running build) must not fill the
	// batch and hide a stuck deployment behind them (ADR-20261020085706
	// amendment 13).
	err := l.pageOperatorDeployments(ctx, staleDeploymentFilter(cutoff), func(rows []state.Deployment) int {
		kept := 0
		for _, deployment := range rows {
			if !l.reconcileStaleDeployment(ctx, deployment, now, cutoff) {
				kept++
			}
		}
		return kept
	}, &l.staleDeploymentOffset)
	if err != nil {
		l.log.Warn("imaged: list stale deployments", "err", err)
	}
	l.observeStaleDeploymentBacklog(ctx, cutoff, now)
}

func staleDeploymentFilter(cutoff time.Time) state.OperatorDeploymentFilter {
	return state.OperatorDeploymentFilter{
		ExcludeMCPTaskHolds: true,
		Statuses: []state.DeploymentStatus{
			state.DeployPending, state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting,
		},
		IncludeDeleted: true,
		CreatedBefore:  cutoff,
		OldestFirst:    true,
		Limit:          staleDeploymentBatchSize,
	}
}

// operatorDeploymentPages bounds read-only backlog observations. Mutating
// recovery carries its cursor between ticks and uses a single page.
const operatorDeploymentPages = 64

// pageOperatorDeployments lists filter page by page. visit returns how many
// of a page's rows it left in place (did not move out of the filter), so the
// next page starts after them and none is visited twice in a pass. A cursor
// limits mutating recovery to one batch per tick and continues on the next
// tick; read-only observations without a cursor can scan multiple pages.
func (l *Loop) pageOperatorDeployments(ctx context.Context, filter state.OperatorDeploymentFilter, visit func([]state.Deployment) int, cursor *int) error {
	pages := operatorDeploymentPages
	if cursor != nil {
		filter.Offset = *cursor
		pages = 1
	}

	for page := 0; page < pages && ctx.Err() == nil; page++ {
		rows, err := l.store.ListDeploymentsForOperator(ctx, filter)
		if err != nil {
			return err
		}
		kept := visit(rows)
		if len(rows) < filter.Limit {
			if cursor != nil {
				*cursor = 0
			}
			return nil
		}
		filter.Offset += kept
		if cursor != nil {
			*cursor = filter.Offset
		}
	}
	return ctx.Err()
}

// reconcileStaleDeployment cancels one stale candidate and reports whether
// the row left the candidate set (cancelled, or found live or terminal).
func (l *Loop) reconcileStaleDeployment(ctx context.Context, deployment state.Deployment, now, cutoff time.Time) bool {
	hold, holdErr := l.store.MCPTaskPromotionHold(ctx, deployment.ID)
	if holdErr != nil {
		l.log.Warn("imaged: inspect MCP task hold before stale cancellation", "deployment", deployment.ID, "err", holdErr)
		return false
	}
	if hold != nil {
		return false
	}
	entered := pipelineStageEnteredAt(deployment)
	if !entered.Before(cutoff) {
		// A rollback re-entered the pipeline recently; created_at alone
		// would cancel every rollback to a deployment older than the
		// threshold (hunt #9: a rollback cancelled six seconds in).
		return false
	}
	if deployment.EnvironmentWorkloadHeld() && deployment.Status == state.DeploySnapshotting && (deployment.RootfsPath != "" || deployment.RootfsKey != "") {
		// A staged artifact is deliberately waiting for its graph, rather
		// than a lost snapshot handoff. Its coordinator owns cancellation.
		return false
	}
	if l.releaseApprovalPending(ctx, deployment) {
		// Waiting for approval before its release command
		// (ADR-20261020085706 amendment 12); the policy's timeout
		// closes it.
		return false
	}
	build, buildErr := l.store.BuildByDeployment(ctx, deployment.ID)
	if buildErr == nil && (build.Status == state.BuildQueued || build.Status == state.BuildRunning) {
		return false
	}
	if buildErr != nil && !errors.Is(buildErr, state.ErrNotFound) {
		l.log.Warn("imaged: inspect stale deployment build", "deployment", deployment.ID, "err", buildErr)
		return false
	}
	started := time.Now()
	age := now.Sub(entered).Round(time.Second)
	principal := fmt.Sprintf("system:stale-deployment-reconciler:%s:%ds", deployment.Status, int64(age.Seconds()))
	_, _, cancelErr := l.store.CancelDeploymentTx(ctx, deployment.ID, principal, state.CancelReasonSystem)
	if l.handler != nil && l.handler.ops != nil {
		l.handler.ops.Observe("stale_deployment_reconcile", time.Since(started), cancelErr)
	}
	if cancelErr != nil {
		if !errors.Is(cancelErr, state.ErrInvalidStateTransition) && !errors.Is(cancelErr, state.ErrCancelLiveForbidden) {
			l.log.Warn("imaged: reconcile stale deployment", "deployment", deployment.ID, "prior_status", deployment.Status, "age", age, "err", cancelErr)
		}
		// An invalid transition means the row moved on (live or terminal).
		return errors.Is(cancelErr, state.ErrInvalidStateTransition) || errors.Is(cancelErr, state.ErrCancelLiveForbidden)
	}
	if l.handler != nil && l.handler.ops != nil {
		l.handler.ops.IncrementStaleDeploymentsReconciled()
	}
	l.log.Info("imaged: reconciled stale deployment", "deployment", deployment.ID, "prior_status", deployment.Status, "age", age, "actor", principal)
	return true
}

// observeStaleDeploymentBacklog refreshes the alert gauge after mutations, so
// repaired rows do not leave a false positive until the next five-minute
// sweep. Candidates are selected by created_at, but age counts from the
// current pipeline stage, so the oldest row is not necessarily the stalest:
// scan one bounded oldest-first batch and take the maximum.
func (l *Loop) observeStaleDeploymentBacklog(ctx context.Context, cutoff, now time.Time) {
	if l.handler == nil || l.handler.ops == nil {
		return
	}
	var oldest time.Duration
	err := l.pageOperatorDeployments(ctx, staleDeploymentFilter(cutoff), func(rows []state.Deployment) int {
		for _, deployment := range rows {
			if entered := pipelineStageEnteredAt(deployment); entered.Before(cutoff) && !l.releaseApprovalPending(ctx, deployment) {
				oldest = max(oldest, now.Sub(entered))
			}
		}
		return len(rows)
	}, nil)
	if err != nil {
		l.log.Warn("imaged: observe stale deployment backlog", "err", err)
		return
	}
	l.handler.ops.SetStaleDeploymentOldestAge(oldest)
}

// pipelineStageEnteredAt is when a deployment entered its current pipeline
// stage. A rollback moves an old superseded deployment back to snapshotting
// and stamps stage_state.current_started_at; rows without a readable stage
// start fall back to created_at.
func pipelineStageEnteredAt(d state.Deployment) time.Time {
	entered := d.CreatedAt
	if len(d.StageState) == 0 {
		return entered
	}
	var stages state.StageState
	if json.Unmarshal(d.StageState, &stages) != nil || stages.CurrentStartedAt == nil {
		return entered
	}
	if stages.CurrentStartedAt.After(entered) {
		return *stages.CurrentStartedAt
	}
	return entered
}

// HandleNotification exposes the handler to the durable replay worker while
// preserving handler errors for the outbox retry path. The replay worker owns
// completion of the row, so this method deliberately does not acknowledge it.
func (l *Loop) HandleNotification(ctx context.Context, n db.Notification) error {
	if l.handler == nil {
		return errors.New("imaged: notification handler unavailable")
	}
	if err := l.handler.HandleNotification(ctx, n); err != nil {
		return err
	}
	if n.Channel == db.NotifyTrustedSignerChanged {
		// HandleNotification refreshes the trust cache first. Revalidate only
		// after that succeeds so a signer removal can quarantine a live image
		// before this durable notification is acknowledged.
		observedAt := time.Now().UTC()
		if l.now != nil {
			observedAt = l.now().UTC()
		}
		l.reconcileSecuritySignatures(ctx, observedAt)
	}
	return nil
}

// handleLoopNotification handles one LISTEN delivery. A snapshot_boot this
// node prepares goes to the image preparation workers when they are on.
func (l *Loop) handleLoopNotification(ctx context.Context, n db.Notification) {
	deploymentID, ok := l.parallelImagePrep(n)
	if !ok {
		l.logNotificationError(ctx, n, l.dispatchNotification(ctx, n))
		return
	}
	if !l.prep.start(ctx, deploymentID, func(ctx context.Context) {
		l.logNotificationError(ctx, n, l.dispatchNotification(ctx, n))
	}) {
		l.log.Debug("imaged: snapshot_boot left to recovery; deployment already preparing", "deployment", deploymentID, "id", n.OutboxID)
	}
}

// parallelImagePrep returns the deployment a snapshot_boot asks this node to
// prepare, when the workers are on. Everything else stays on the loop,
// including a payload the handler will reject.
func (l *Loop) parallelImagePrep(n db.Notification) (string, bool) {
	if l.prep == nil || l.handler == nil || n.Channel != db.NotifySnapshotBoot {
		return "", false
	}
	var p snapshotBootPayload
	if err := json.Unmarshal([]byte(n.Payload), &p); err != nil || p.DeploymentID == "" || !handlesSnapshotBoot(l.handler.nodeName, p.NodeID) {
		return "", false
	}
	return p.DeploymentID, true
}

func (l *Loop) logNotificationError(ctx context.Context, n db.Notification, err error) {
	if err != nil && ctx.Err() == nil {
		l.log.Warn("imaged: notification handling failed", "id", n.OutboxID, "channel", n.Channel, "err", err)
	}
}

// dispatchNotification gives durable LISTEN deliveries the same renewable
// ownership as replay. Legacy and advisory notifications still run directly.
func (l *Loop) dispatchNotification(ctx context.Context, n db.Notification) error {
	if l.pool != nil && n.OutboxID > 0 && db.IsDurableNotificationChannel(n.Channel) {
		node := ""
		if l.handler != nil {
			node = l.handler.nodeName
		}
		return db.DeliverNotificationForNode(ctx, l.pool, "imaged", node, n, l.HandleNotification)
	}
	if err := l.HandleNotification(ctx, n); err != nil {
		if errors.Is(err, db.ErrNotificationNotOwned) {
			return nil
		}
		return err
	}
	return nil
}

// runGCTick is the F1 GC body. Always runs the per-app rollback-window
// cleanup. When lv-fc usage is at or above the alarm threshold, also walks
// biggest accounts first until pressure is relieved.
func (l *Loop) runGCTick(ctx context.Context, now time.Time) {
	if l.handler != nil {
		if err := l.handler.retryLayerArtifactDeletions(ctx); err != nil {
			l.log.Warn("imaged: retry layer artifact deletion", "err", err)
		}
	}
	l.gcMu.Lock()
	defer l.gcMu.Unlock()

	if l.handler != nil {
		if err := l.handler.ReconcileDeletedJobArtifacts(ctx); err != nil {
			l.log.Warn("imaged: reconcile deleted job artifacts", "err", err)
		}
		// ADR-20261225133000: shared image copies nothing uses any more.
		if err := l.handler.CollectSharedImages(ctx); err != nil {
			l.log.Warn("imaged: collect shared images", "err", err)
		}
		// ADR-20261205152258: upstream bases no deployment can boot.
		if err := l.handler.CollectUpstreamBases(ctx, now); err != nil {
			l.log.Warn("imaged: collect upstream bases", "err", err)
		}
		if err := l.handler.collectReplacedBuiltDeployments(ctx, now); err != nil {
			l.log.Warn("imaged: collect replaced build-only deployments", "err", err)
		}
	}

	pct, err := l.lvUsedPct(ctx)
	pctKnown := err == nil && !math.IsNaN(pct) && !math.IsInf(pct, 0)
	pressure := pctKnown && pct >= api.SnapshotBudgetAlarmPct
	pctForLog := pct
	if !pctKnown {
		pctForLog = 0
	}
	l.log.Info("imaged: gc tick",
		"now", now.Format(time.RFC3339),
		"lv_fc_pct", pctForLog, "lv_fc_pct_known", pctKnown, "pressure", pressure)

	// Retry durable stale rows before selecting new rollback-window work.
	// A remote registry failure leaves these rows in Postgres instead of
	// falsely reporting cleanup success, so every normal GC tick makes
	// progress as soon as the remote deletion path recovers.
	l.retryRemoteDeleteBacklog(ctx, now)

	// Stale rows inside a kept deployment (every re-captured init snapshot
	// supersedes the previous one) are outside the rollback window's reach.
	// Their retention eviction used to run only in the one-shot startup FC
	// sweep, so they accumulated until imaged restarted (production-us
	// hunt #9: 381 stale snapshots, 215 GB of 275 GB, one app 103 of them).
	if n, err := l.evictExpiredStaleSnapshots(ctx); err != nil {
		l.log.Warn("imaged: gc stale retention", "err", err)
	} else if n > 0 {
		l.log.Info("imaged: gc evicted expired stale snapshots", "evicted", n)
	}

	rows, err := l.store.ListSnapshotsForGC(ctx)
	if err != nil {
		l.log.Warn("imaged: gc list", "err", err)
		return
	}

	// Step A: bounded rollback window. The current deployment plus the two
	// previous generations retain their restore material; older rows are
	// reclaimed. The legacy perAppKeepTierFloor remains available for replay
	// and characterization tests of the pre-window policy.
	stale := perAppKeepRollbackWindow(rows, api.SnapshotRollbackRetentionDeployments)
	if len(stale) > 0 {
		if err := l.deleteSnapshotsAndFiles(ctx, stale); err != nil {
			l.log.Warn("imaged: per-app gc", "err", err)
		}
	}
	// Step A2: Free-tier disk reaper (spec §4.3, ADR-20261105120000).
	if n, err := l.evictDormantFreeSnapshots(ctx, rows, stale, now); err != nil {
		l.log.Warn("imaged: free dormant gc", "err", err)
	} else if n > 0 {
		l.log.Info("imaged: gc evicted dormant free snapshots", "evicted", n)
	}
	l.removeLocalSnapshotOrphans(ctx, now)
	if !pressure {
		return
	}

	// Step B: fleet budget pressure. Re-probe lv-fc after each delete;
	// exit when below threshold or no further evictions possible.
	for {
		pct, err = l.lvUsedPct(ctx)
		if err != nil || math.IsNaN(pct) || pct < api.SnapshotBudgetAlarmPct {
			return
		}
		rows, err = l.store.ListSnapshotsForGC(ctx)
		if err != nil {
			return
		}
		evicted := evictOldestFromHeaviestAccount(rows)
		if len(evicted) == 0 {
			l.log.Warn("imaged: pressure gc no candidates", "lv_fc_pct", pct)
			return
		}
		if err := l.deleteSnapshotsAndFiles(ctx, evicted); err != nil {
			l.log.Warn("imaged: pressure gc", "err", err)
			return
		}
	}
}

// evictDormantFreeSnapshots is the Free-tier disk reaper (spec §4.3,
// ADR-20261105120000): every snapshot of a Free app with no request, start,
// park or deployment for FreeTierColdEvictDays is deleted, at most
// FreeTierColdEvictAppsPerTick apps per tick. Snapshots are cache (ADR-005):
// the live deployment's app layer stays, so the app cold-boots on its next
// request. An audit event per app records the eviction.
func (l *Loop) evictDormantFreeSnapshots(ctx context.Context, rows []state.SnapshotForGC, already []deleteTarget, now time.Time) (int, error) {
	lister, ok := l.store.(state.DormantFreeAppLister)
	if !ok {
		return 0, nil
	}
	cutoff := now.Add(-time.Duration(api.FreeTierColdEvictDays) * 24 * time.Hour)
	ids, err := lister.ListDormantFreeSnapshotApps(ctx, cutoff, api.FreeTierColdEvictAppsPerTick)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	dormant := make(map[string]bool, len(ids))
	for _, id := range ids {
		dormant[id] = true
	}
	targets := dormantFreeTargets(rows, dormant, already)
	if len(targets) == 0 {
		return 0, nil
	}
	if err := l.deleteSnapshotsAndFiles(ctx, targets); err != nil {
		return 0, err
	}
	perApp := map[string][]deleteTarget{}
	for _, t := range targets {
		perApp[t.AppID] = append(perApp[t.AppID], t)
	}
	for appID, ts := range perApp {
		payload, err := json.Marshal(map[string]any{
			"app_id": appID, "snapshots": len(ts), "idle_days": api.FreeTierColdEvictDays,
		})
		if err != nil {
			continue
		}
		var accountID *string
		if ts[0].AccountID != "" {
			accountID = &ts[0].AccountID
		}
		if err := l.store.AppendEvent(ctx, "imaged", "snapshot.free_dormant_evicted", accountID, payload); err != nil {
			l.log.Warn("imaged: audit free dormant eviction", "app", appID, "err", err)
		}
	}
	return len(targets), nil
}

func (l *Loop) retryRemoteDeleteBacklog(ctx context.Context, now time.Time) {
	rows, err := l.store.ListSnapshotsPendingDelete(ctx)
	if err != nil {
		l.log.Warn("imaged: list remote delete backlog", "err", err)
		return
	}
	l.observeRemoteDeleteBacklog(rows, now)
	if len(rows) == 0 {
		return
	}
	if err := l.deleteSnapshotsAndFiles(ctx, snapshotTargets(rows)); err != nil {
		l.log.Warn("imaged: retry remote delete backlog", "count", len(rows), "err", err)
	}
	remaining, err := l.store.ListSnapshotsPendingDelete(ctx)
	if err != nil {
		l.log.Warn("imaged: refresh remote delete backlog", "err", err)
		return
	}
	l.observeRemoteDeleteBacklog(remaining, now)
}

func (l *Loop) observeRemoteDeleteBacklog(rows []state.SnapshotForGC, now time.Time) {
	if l.remoteDeleteBacklogCount == nil || l.remoteDeleteBacklogOldestAge == nil {
		return
	}
	l.remoteDeleteBacklogCount.Set(float64(len(rows)))
	oldestAge := time.Duration(0)
	for _, row := range rows {
		if age := now.Sub(row.CreatedAt); age > oldestAge {
			oldestAge = age
		}
	}
	l.remoteDeleteBacklogOldestAge.Set(math.Max(0, oldestAge.Seconds()))
}

const localSnapshotOrphanGrace = time.Hour

// removeLocalSnapshotOrphans reclaims the pre-OCI /srv/fc/snap layout after
// its database rows have disappeared. Every snapshot row, including a retained
// stale row, protects its deployment directory. The age guard avoids racing a
// newly-created directory before snapshot publication commits its row.
func (l *Loop) removeLocalSnapshotOrphans(ctx context.Context, now time.Time) {
	if strings.TrimSpace(l.storageRoot) == "" && (l.handler == nil || l.handler.nativeSnapshotRoot == "") {
		return
	}
	knownIDs, err := l.store.ListSnapshotDeploymentIDs(ctx)
	if err != nil {
		l.log.Warn("imaged: local snapshot orphan list", "err", err)
		return
	}
	// ADR-733 crash captures live under their deployment's directory and
	// can outlive its snapshot rows.
	captureIDs, err := l.store.LiveCrashCaptureDeploymentIDs(ctx)
	if err != nil {
		l.log.Warn("imaged: local snapshot orphan crash capture list", "err", err)
		return
	}
	// ADR-20261031193635: an environment branch capture also lives under its
	// parent deployment's directory and outlives the parent's snapshot rows.
	if branches, ok := l.store.(state.EnvironmentBranchCaptureStore); ok {
		branchIDs, err := branches.EnvironmentBranchCaptureDeploymentIDs(ctx)
		if err != nil {
			l.log.Warn("imaged: local snapshot orphan branch capture list", "err", err)
			return
		}
		captureIDs = append(captureIDs, branchIDs...)
	}
	known := make(map[string]struct{}, len(knownIDs)+len(captureIDs))
	for _, deploymentID := range append(knownIDs, captureIDs...) {
		known[deploymentID] = struct{}{}
	}
	// Platform Run templates have no application deployment. Their own
	// catalog-aware collector owns the reserved namespace.
	known[uuid.Nil.String()] = struct{}{}
	if err := l.CollectExecutionTemplateOrphans(ctx, now); err != nil {
		l.log.Warn("imaged: execution template orphan collection", "err", err)
	}
	cutoff := now.Add(-localSnapshotOrphanGrace)
	l.retireNativeRuntimeSnapshotOrphans(ctx, known, cutoff)
	if strings.TrimSpace(l.storageRoot) == "" {
		return
	}
	snapRoot := filepath.Join(filepath.Clean(l.storageRoot), "snap")
	entries, err := os.ReadDir(snapRoot)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		l.log.Warn("imaged: local snapshot orphan scan", "root", snapRoot, "err", err)
		return
	}
	removed := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return
		}
		if !entry.IsDir() {
			continue
		}
		deploymentID := entry.Name()
		if _, err := uuid.Parse(deploymentID); err != nil {
			continue
		}
		if _, ok := known[deploymentID]; ok {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		path := filepath.Join(snapRoot, deploymentID)
		info, err = os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			l.log.Warn("imaged: local snapshot orphan remove", "deployment", deploymentID, "err", err)
			continue
		}
		removed++
	}
	if removed > 0 {
		l.log.Info("imaged: local snapshot orphans removed", "count", removed, "root", snapRoot)
	}
}

// runFCSweep is the F2 startup body: detect this host's Firecracker
// version and evict stale rows past retention. It no longer marks rows
// of other FC versions stale (ADR-1344 §6, see the body). Returns true
// when FC detection succeeded. Run() uses the return
// value to decide whether to drain fcCh; on failure the channel stays
// open so the next tick retries the detect call (F-08). Errors are
// logged, never returned — FC detection failure must not block imaged
// startup (a degraded box still serves traffic).
//
// ADR-127 §D1 (Layer 6) extends this body with an F3 step:
// MarkAppProtocolSnapshotsStale, the app-protocol dimension of the
// F2/F3 stale-mark split. F3 runs at the tail of runFCSweep — after
// the F2 retention-eviction — and operates on the
// wire-protocol-capable close-set {http2, grpc} (ADR-126 §Decision
// 6). F3 returns the F2 result on partial failure so F2's success
// is preserved even if F3 hits a transient error.
func (l *Loop) runFCSweep(ctx context.Context) bool {
	if l.detectFC == nil {
		l.log.Warn("imaged: fc sweep skipped: no detectFC wired")
		// F3 (Layer 6) is independent of FC detection — run it
		// regardless of the F2 detect call so an FAAS_BASE_IMAGE_VERSION
		// bump gets swept on a box with no firecracker binary on PATH
		// (e.g. a remote storage-only node). Detect is the F2 trigger,
		// not the sweep body.
		l.runAppProtocolSweep(ctx)
		return false
	}
	ver, err := l.detectFC(ctx)
	if err != nil {
		// F-08: do not drain fcCh on error — next tick retries the
		// detect. A permanently-broken `firecracker` binary on PATH
		// produces repeated Warn logs; the daemon stays up so the
		// operator notices and fixes the path.
		l.log.Warn("imaged: fc detect", "err", err)
		// F3 still runs — see above.
		l.runAppProtocolSweep(ctx)
		return false
	}
	// ADR-1344 §6: no fleet-wide FC stale-mark here. imaged runs on every
	// compute node, so marking every snapshot whose fc_version differs from
	// this host's binary meant the first node upgraded in a rolling
	// Firecracker upgrade retired the warm snapshots of every node still on
	// the old version, and the next old-version imaged restart did the
	// reverse. Restore compatibility does not depend on the flag: schedd
	// (snapshotRejection) and vmmd (PlanWake) both refuse a snapshot whose
	// fc_version differs and cold-boot instead (ADR-005), and a new capture
	// replaces a live row of another FC version (Handler, snapshot_written).
	// MarkFCSnapshotsStale remains for an operator to run once the whole
	// fleet is on one version.
	evicted, err := l.evictExpiredStaleSnapshots(ctx)
	if err != nil {
		l.log.Warn("imaged: fc sweep evict", "err", err)
		// mark-stale succeeded; partial eviction still counts as progress.
		// F3 still runs.
		l.runAppProtocolSweep(ctx)
		return true
	}
	// F3 (Layer 6): app-protocol stale-mark sweep. ADR-127 §D1 —
	// flips non-stale {http2, grpc} snapshots whose persisted base-image
	// generation differs from this binary. Operates on the base-image
	// version stamp, not the FC version; F3 returns success/failure
	// is logged but does NOT roll back F2's success.
	apN, apErr := l.handler.MarkAppProtocolSnapshotsStale(ctx)
	if apErr != nil {
		l.log.Warn("imaged: app_protocol sweep mark", "err", apErr)
	} else if apN > 0 {
		l.log.Info("imaged: app_protocol sweep marked stale",
			"base_image_version", fcvm.FAAS_BASE_IMAGE_VERSION,
			"marked_stale", apN)
	}
	l.log.Info("imaged: fc sweep done",
		"fc_version", ver, "evicted", evicted,
		"app_protocol_marked_stale", apN)
	return true
}

// evictExpiredStaleSnapshots reclaims rows that have been stale for longer
// than api.SnapshotStaleRetention together with their storage artifacts.
// Deleting rows first loses the deployment and app keys needed to find the
// files.
func (l *Loop) evictExpiredStaleSnapshots(ctx context.Context) (int, error) {
	expired, err := l.store.ListSnapshotsStaleOlderThan(ctx, api.SnapshotStaleRetention)
	if err != nil {
		return 0, fmt.Errorf("list expired stale snapshots: %w", err)
	}
	if len(expired) == 0 {
		return 0, nil
	}
	if err := l.deleteSnapshotsAndFiles(ctx, snapshotTargets(expired)); err != nil {
		return 0, fmt.Errorf("evict expired stale snapshots: %w", err)
	}
	return len(expired), nil
}

func snapshotTargets(rows []state.SnapshotForGC) []deleteTarget {
	targets := make([]deleteTarget, 0, len(rows))
	for _, row := range rows {
		targets = append(targets, targetForSnapshot(row))
	}
	return targets
}

// runAppProtocolSweep is the F3 standalone entry point — runs
// without F2 context. Used when F2 is skipped (no firecracker
// binary on PATH) or when F2 fails before its tail. Errors are
// logged, never returned; F3 is best-effort.
func (l *Loop) runAppProtocolSweep(ctx context.Context) {
	apN, apErr := l.handler.MarkAppProtocolSnapshotsStale(ctx)
	if apErr != nil {
		l.log.Warn("imaged: app_protocol sweep mark (standalone)", "err", apErr)
		return
	}
	if apN > 0 {
		l.log.Info("imaged: app_protocol sweep marked stale (standalone)",
			"base_image_version", fcvm.FAAS_BASE_IMAGE_VERSION,
			"marked_stale", apN)
	}
}

// deleteSnapshotsAndFiles is the shared cleanup helper. Takes the tuples
// produced by the rollback-window / pressure policies;
// each tuple carries the snap row id (for MarkOldSnapshotsStale /
// DeleteSnapshotsByID) and the deployment id (for the storage key
// under sched.SnapshotMemKey / sched.SnapshotVMStateKey). Marks the rows
// stale first so schedd's per-row freshness check refuses them in the
// brief mark→delete window, deletes the storage artifacts, then removes only
// the rows whose remote deletes succeeded. A failed remote delete therefore
// leaves a durable stale-row tombstone for retry on the next GC tick. F-05 fixes the prior
// snapshot-id/deployment-id namespace mismatch that prevented any
// filesystem cleanup from running.
//
// Issue #96 (ADR-025 axis 2) reframes cleanup as storage.Delete calls;
// the LocalStorageBackend swallows ErrNotFound so a transient race with
// schedd's restore path can't turn into an error. A future remote
// backend without LocalArtifactLister compatibility will need its own
// GC; we log + skip in that case (a remote registry has its own
// lifecycle).
//
// Issue #470 / PR C / ADR-074: the tuple's Tier field drives the
// storage key — warm-tier targets delete WarmSnapMemKey +
// WarmSnapVMStateKey (under /snap/<dep>/warm/), init-tier targets
// delete SnapMemKey + SnapVMStateKey (under /snap/<dep>/). The
// per-app ext4 layer (drive1, storagekey.AppLayer) is shared across tiers for a
// deployment. It is removed only after the deployment has no remaining
// non-stale snapshot row; keeping it alongside the retained rows is what
// makes a historical rollback restore fast instead of falling back to cold
// boot because drive1 was already discarded on supersede.
func (l *Loop) deleteSnapshotsAndFiles(ctx context.Context, ts []deleteTarget) error {
	if len(ts) == 0 {
		return nil
	}
	ids := make([]string, len(ts))
	for i, t := range ts {
		ids[i] = t.ID
	}
	if _, err := l.store.MarkOldSnapshotsStale(ctx, ids); err != nil {
		return err
	}
	be, err := l.handler.storageFor()
	if err != nil {
		return fmt.Errorf("imaged: gc storageFor: %w", err)
	}
	var legacyLocal *storage.LocalStorageBackend
	if strings.TrimSpace(l.storageRoot) != "" {
		legacyLocal, err = storage.NewLocalStorageBackend(l.storageRoot)
		if err != nil {
			l.log.Warn("imaged: gc legacy storage root", "root", l.storageRoot, "err", err)
		}
	}
	succeeded := make([]deleteTarget, 0, len(ts))
	var deleteErrors []error
	for _, t := range ts {
		// snap blobs: pick the keys by tier. The storage backend
		// swallows missing keys so a transient race with restore
		// is harmless. The legacy init-only path was the
		// unconditional default before #470; the tier-aware path
		// preserves that for init-tier targets and switches to
		// the warm keys when the row was a warm-tier snapshot.
		snap := state.Snapshot{DeploymentID: t.DeploymentID, StorageKey: t.StorageKey, Tier: t.Tier}
		memKey := t.StorageKey
		if memKey == "" {
			memKey = state.SnapMemKey(t.DeploymentID)
			if t.Tier == state.SnapshotTierWarm {
				memKey = state.WarmSnapMemKey(t.DeploymentID)
			}
		}
		vmstateKey := state.SnapshotVMStateKey(snap)
		driveKey := state.SnapshotDriveKey(snap)
		// The ADR-510 backing identity sits beside every capture; leaving it
		// behind orphaned one object per collected snapshot (H5-13).
		backingKey := state.SnapshotBackingKey(snap)
		// A native runtime capture's objects are removed by vmmd (ADR
		// 20261022184951 amendment 1); every other object by the backend.
		memErr := l.handler.deleteSnapshotObject(ctx, be, memKey)
		vmstateErr := l.handler.deleteSnapshotObject(ctx, be, vmstateKey)
		var driveErr, backingErr error
		if driveKey != "" {
			driveErr = l.handler.deleteSnapshotObject(ctx, be, driveKey)
		}
		if backingKey != "" {
			backingErr = l.handler.deleteSnapshotObject(ctx, be, backingKey)
		}
		memQuarantined := errors.Is(memErr, storage.ErrDeleteQuarantined)
		vmstateQuarantined := errors.Is(vmstateErr, storage.ErrDeleteQuarantined)
		driveQuarantined := errors.Is(driveErr, storage.ErrDeleteQuarantined)
		backingQuarantined := errors.Is(backingErr, storage.ErrDeleteQuarantined)
		if memErr != nil && !memQuarantined {
			l.log.Warn("imaged: gc remove snap mem", "deployment", t.DeploymentID, "tier", t.Tier, "err", memErr)
			deleteErrors = append(deleteErrors, fmt.Errorf("delete %s: %w", memKey, memErr))
		}
		if vmstateErr != nil && !vmstateQuarantined {
			l.log.Warn("imaged: gc remove snap vmstate", "deployment", t.DeploymentID, "tier", t.Tier, "err", vmstateErr)
			deleteErrors = append(deleteErrors, fmt.Errorf("delete %s: %w", vmstateKey, vmstateErr))
		}
		if driveErr != nil && !driveQuarantined {
			l.log.Warn("imaged: gc remove snap drive", "deployment", t.DeploymentID, "tier", t.Tier, "err", driveErr)
			deleteErrors = append(deleteErrors, fmt.Errorf("delete %s: %w", driveKey, driveErr))
		}
		if backingErr != nil && !backingQuarantined {
			l.log.Warn("imaged: gc remove snap backing", "deployment", t.DeploymentID, "tier", t.Tier, "err", backingErr)
			deleteErrors = append(deleteErrors, fmt.Errorf("delete %s: %w", backingKey, backingErr))
		}
		if legacyLocal != nil {
			l.deleteLegacyLocalSnapshot(ctx, legacyLocal, t.DeploymentID, memKey, vmstateKey)
		}
		deletable := (memErr == nil || memQuarantined) && (vmstateErr == nil || vmstateQuarantined) &&
			(driveErr == nil || driveQuarantined) && (backingErr == nil || backingQuarantined)
		terminalDisposition := memQuarantined || vmstateQuarantined || driveQuarantined || backingQuarantined
		if terminalDisposition && deletable {
			payload, marshalErr := json.Marshal(map[string]any{
				"snapshot_id": t.ID, "deployment_id": t.DeploymentID, "app_id": t.AppID,
				"tier": t.Tier, "disposition": "remote_quarantine_manual_retention",
				"mem_quarantined": memQuarantined, "vmstate_quarantined": vmstateQuarantined, "drive_quarantined": driveQuarantined,
				"backing_quarantined": backingQuarantined,
			})
			var accountID *string
			if t.AccountID != "" {
				accountID = &t.AccountID
			}
			if marshalErr != nil {
				deleteErrors = append(deleteErrors, marshalErr)
				continue
			}
			if auditErr := l.store.AppendEvent(ctx, "imaged", "snapshot.remote_delete_quarantined", accountID, payload); auditErr != nil {
				deleteErrors = append(deleteErrors, fmt.Errorf("audit terminal snapshot deletion disposition: %w", auditErr))
				continue
			}
			l.log.Warn("imaged: remote snapshot retained in audited quarantine",
				"snapshot", t.ID, "deployment", t.DeploymentID, "tier", t.Tier)
		}
		if deletable {
			succeeded = append(succeeded, t)
		} else if l.remoteDeleteFailures != nil {
			l.remoteDeleteFailures.Inc()
		}
	}
	if len(succeeded) > 0 {
		succeededIDs := make([]string, len(succeeded))
		for i, target := range succeeded {
			succeededIDs[i] = target.ID
		}
		if _, err := l.store.DeleteSnapshotsByID(ctx, succeededIDs); err != nil {
			return errors.Join(append(deleteErrors, err)...)
		}
	}
	// A deployment may have one init and one warm row. Only discard its
	// shared app layer after both rows are gone; otherwise the surviving tier
	// would point at a drive1 that no longer exists and every restore would
	// degrade into a cold boot.
	seenDeployments := make(map[string]deleteTarget, len(succeeded))
	for _, t := range succeeded {
		seenDeployments[t.DeploymentID] = t
	}
	for deploymentID, t := range seenDeployments {
		if _, err := l.store.LatestSnapshot(ctx, deploymentID); err == nil {
			continue
		} else if !errors.Is(err, state.ErrNotFound) {
			l.log.Warn("imaged: gc layer retention lookup", "deployment", deploymentID, "err", err)
			continue
		}
		// Per-app ext4 (drive1) — derive the key the same way buildImageLayer
		// writes it. B1.1 (issue #195): AppSlug is on SnapshotForGC;
		// an empty AppSlug here is an invariant violation (the projection
		// JOIN broke) — log loudly and skip the ext4 delete rather than
		// silently paying 2 SQL round-trips per row to re-resolve it.
		if t.AppSlug == "" {
			l.log.Warn("imaged: gc evict without slug, skipping ext4 delete",
				"snapshot", t.ID, "deployment", deploymentID)
			continue
		}
		// A stale Firecracker snapshot may be incompatible with the current
		// runtime, but the live deployment's ext4 layer is still the source
		// for a cold boot. Deleting it makes an otherwise recoverable live
		// deployment permanently unwakeable. Superseded and terminal
		// generations remain eligible for normal rollback-window cleanup.
		if t.DeploymentStatus == state.DeployLive {
			l.log.Info("imaged: gc retained live deployment layer after snapshot eviction",
				"deployment", deploymentID, "layer", storagekey.AppLayer(t.AppSlug, deploymentID))
			continue
		}
		deployment := state.Deployment{ID: deploymentID, RootfsKey: t.DeploymentRootfsKey}
		if err := l.handler.deleteDeploymentLayers(ctx, be, deployment, t.AppSlug); err != nil {
			l.log.Warn("imaged: gc remove layers", "deployment", deploymentID, "err", err)
			deleteErrors = append(deleteErrors, err)
		}
	}
	// Best-effort: if the backend supports LocalArtifactLister (it does
	// in production via LocalStorageBackend + PrefixRouter) the next
	// nightly tick will see the smaller set without our help. We log a
	// debug-level hint when the backend isn't capable of list so the
	// remote-driver future is observable in the daemon's metrics.
	if _, ok := be.(storage.LocalArtifactLister); !ok {
		l.log.Warn("imaged: gc backend cannot list; rely on remote driver to reclaim space",
			"backend", fmt.Sprintf("%T", be))
	}
	return errors.Join(deleteErrors...)
}

// deleteLegacyLocalSnapshot removes snapshot files left in FAAS_STORAGE_ROOT
// before snap/ was routed to shared OCI storage. It is intentionally limited
// to snapshot keys selected by database GC; app layers retain their existing
// router-owned lifecycle.
func (l *Loop) deleteLegacyLocalSnapshot(ctx context.Context, local *storage.LocalStorageBackend, deploymentID string, keys ...string) {
	for _, key := range keys {
		if !strings.HasPrefix(key, "snap/") {
			continue
		}
		if err := local.Delete(ctx, key); err != nil {
			l.log.Warn("imaged: gc remove legacy local snapshot", "deployment", deploymentID, "key", key, "err", err)
			continue
		}
		removeEmptySnapshotParents(local.Root(), key)
	}
}

// removeEmptySnapshotParents prunes capture/tier/deployment directories after
// their files are gone. os.Remove only succeeds for an empty directory, so a
// surviving snapshot in the same deployment remains protected.
func removeEmptySnapshotParents(root, key string) {
	snapRoot := filepath.Join(filepath.Clean(root), "snap")
	full := filepath.Join(filepath.Clean(root), filepath.FromSlash(key))
	for dir := filepath.Dir(full); dir != snapRoot && strings.HasPrefix(dir, snapRoot+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if err := os.Remove(dir); err != nil {
			return
		}
	}
}

// recoverBuildHandoffs resumes checkpointed preparations, then consumes
// successful builds that have not started image preparation.
func (l *Loop) recoverBuildHandoffs(ctx context.Context) {
	if l.handler == nil || l.store == nil {
		return
	}
	m := l.handler.handoffMetrics
	m.beginRecovery()
	defer m.finishRecovery()
	if images, ok := l.store.(state.DeploymentImagePreparationStore); ok {
		work, err := images.ListResumableImagePreparations(ctx, l.handler.nodeName, 16)
		m.observeQuery(ctx, "resume", err)
		if err != nil {
			l.log.Warn("imaged: list resumable image preparations", "err", err)
		} else {
			l.recoverImageWork(ctx, work, "resume")
		}
	}
	work, err := l.store.ListBuildsAwaitingImage(ctx, l.handler.nodeName, 16)
	m.observeQuery(ctx, "awaiting", err)
	if err != nil {
		l.log.Warn("imaged: recover build handoffs", "err", err)
		return
	}
	l.recoverImageWork(ctx, work, "awaiting")
}

func (l *Loop) recoverImageWork(ctx context.Context, work []state.BuildImageWork, source string) {
	for _, item := range work {
		if !l.handler.runtimeBaseRetries.due(item.DeploymentID) {
			// Its runtime-base staging lost to another node's base, or its
			// signed layer could not be published; wait out the backoff
			// instead of trying again on every tick.
			continue
		}
		prepare := func(ctx context.Context) {
			err := l.handler.handleSnapshotBoot(ctx, snapshotBootPayload{AppID: item.AppID, DeploymentID: item.DeploymentID, NodeID: item.NodeID})
			l.handler.handoffMetrics.observeWork(ctx, source, err)
			if err != nil {
				l.log.Warn("imaged: recovered build handoff failed", "deployment", item.DeploymentID, "err", err)
			}
		}
		if l.prep == nil {
			prepare(ctx)
			continue
		}
		// A deployment already preparing is skipped; the next pass re-reads it.
		l.prep.start(ctx, item.DeploymentID, prepare)
	}
}
