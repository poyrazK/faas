package snapshothipd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

const (
	// DefaultInterval keeps queue wait below the 200 ms prepositioned-wake
	// budget. Reconciliation is event-cursor based, so this tighter cadence
	// does not rescan the complete snapshots table.
	DefaultInterval = 100 * time.Millisecond
	// DefaultIdleInterval is the tick a runner with a wake signal keeps once
	// its node is caught up. No notification announces the time-based work:
	// retries (5 s and longer), stale leases and revalidation (5 minutes).
	DefaultIdleInterval = time.Second
	// DefaultMaxPerTick avoids making a registry outage or a large snapshot
	// backlog monopolise a schedd process.
	DefaultMaxPerTick = 4
	// DefaultLeaseRenewInterval is comfortably below the five-minute reclaim
	// timeout used by the durable replica queue. A long storage read therefore
	// keeps its claim while still allowing a crashed worker to be reclaimed.
	DefaultLeaseRenewInterval = time.Minute
)

// Runner reconciles the local node's snapshot cache. It is deliberately
// node-local and is hosted by vmmd: all coordination is through the database
// and shared storage, so no private IP, SSH path, or provider-specific API is
// needed.
type Runner struct {
	store        state.SnapshotReplicaLeaseStore
	backend      storage.StorageBackend
	nodeID       string
	log          *slog.Logger
	metrics      Metrics
	interval     time.Duration
	idleInterval time.Duration
	// wake, when set, ends an idle wait early; nil keeps the fixed interval.
	wake               <-chan struct{}
	maxTick            int
	leaseRenewInterval time.Duration
	// memory shares snapshot memory pages with image blocks (ADR-956); nil
	// disables it.
	memory *memorySharer
	// memoryPeersOff keeps memory pages from being shared with other memory
	// files (ADR-956 amendment 2026-10-31), which is on by default.
	memoryPeersOff bool
	// retention is what rows still reference (ADR-20261114182830); nil
	// leaves the node cache to plain oldest-first eviction.
	retention state.NodeCacheRetentionReader
	// owned lists and re-queues the live snapshots of the apps this node
	// owns (ADR-20261118160000); nil when the store has no such reads.
	owned state.NodeOwnedSnapshotStore
	// retired lists layers deleted from shared storage, whose cached copies
	// the sweep removes; nil when the store has no such read.
	retired state.RetiredLayerReader

	// refetched is when each snapshot's evicted replica was last fetched
	// back (ADR-20261115140000).
	refetchMu sync.Mutex
	refetched map[string]time.Time
	now       func() time.Time
}

func New(store state.SnapshotReplicaLeaseStore, backend storage.StorageBackend, nodeID string, log *slog.Logger) *Runner {
	if log == nil {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	return &Runner{
		store:              store,
		backend:            backend,
		nodeID:             nodeID,
		log:                log,
		interval:           DefaultInterval,
		idleInterval:       DefaultIdleInterval,
		maxTick:            DefaultMaxPerTick,
		leaseRenewInterval: DefaultLeaseRenewInterval,
		refetched:          map[string]time.Time{},
		now:                time.Now,
	}
}

func (r *Runner) WithMetrics(metrics Metrics) *Runner {
	r.metrics = metrics
	return r
}

func (r *Runner) WithInterval(interval time.Duration) *Runner {
	if interval > 0 {
		r.interval = interval
	}
	return r
}

// Interval returns the effective reconciliation cadence for startup logs and
// operator tests.
func (r *Runner) Interval() time.Duration {
	if r == nil || r.interval <= 0 {
		return DefaultInterval
	}
	return r.interval
}

// WithWake lets a caught-up runner wait for wake, or DefaultIdleInterval,
// instead of probing the database every interval. vmmd signals it on
// db.NotifySnapshotFanout and after a LISTEN reconnect. A tick that finds
// work keeps the fast interval until the node is caught up again.
func (r *Runner) WithWake(wake <-chan struct{}) *Runner {
	r.wake = wake
	return r
}

// WithIdleInterval changes the caught-up tick of a runner with a wake signal.
func (r *Runner) WithIdleInterval(interval time.Duration) *Runner {
	if interval > 0 {
		r.idleInterval = interval
	}
	return r
}

func (r *Runner) WithMaxPerTick(max int) *Runner {
	if max > 0 {
		r.maxTick = max
	}
	return r
}

// WithLeaseRenewInterval changes the lease heartbeat cadence. It is mainly
// useful for fast-running tests; production should keep the default well
// below the queue's reclaim timeout.
func (r *Runner) WithLeaseRenewInterval(interval time.Duration) *Runner {
	if interval > 0 {
		r.leaseRenewInterval = interval
	}
	return r
}

// Run performs one reconciliation immediately, then keeps the local cache
// current until ctx is cancelled. Each reconciliation consumes the durable
// event cursor, rather than scanning the complete snapshots table. A tick
// error is logged and does not stop the daemon; the next tick retries.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	go r.runMemorySharing(ctx)
	go r.runCacheRetention(ctx)
	t := time.NewTimer(r.nextTick(r.runTick(ctx)))
	defer t.Stop()
	for {
		// A nil wake channel never fires, which keeps the fixed interval.
		select {
		case <-ctx.Done():
			return nil
		case <-r.wake:
		case <-t.C:
		}
		t.Reset(r.nextTick(r.runTick(ctx)))
	}
}

// nextTick is the wait after a tick: the fast interval while there is work
// or no wake signal, the idle interval otherwise.
func (r *Runner) nextTick(busy bool) time.Duration {
	if busy || r.wake == nil {
		return r.interval
	}
	return r.idleInterval
}

func (r *Runner) validate() error {
	switch {
	case r == nil:
		return errors.New("snapshothipd: nil runner")
	case r.store == nil:
		return errors.New("snapshothipd: snapshot replica store is required")
	case r.backend == nil:
		return errors.New("snapshothipd: storage backend is required")
	case r.nodeID == "":
		return errors.New("snapshothipd: node_id is required")
	default:
		return nil
	}
}

// replicaReconciler is the optional store probe behind idle ticks:
// state.PgStore reconciles and reports in one read whether a claim could find
// a job. A store without it reconciles and claims on every tick.
type replicaReconciler interface {
	ReconcileSnapshotReplicas(ctx context.Context, nodeID string) (added int, claimable bool, err error)
}

// runTick reconciles and claims, and reports whether the node had work: the
// probe found something to claim or enqueue, failed, or there is no probe.
func (r *Runner) runTick(ctx context.Context) bool {
	reconciler, ok := r.store.(replicaReconciler)
	if !ok {
		r.reconcile(ctx)
		r.runWorkTick(ctx)
		return true
	}
	added, claimable, err := reconciler.ReconcileSnapshotReplicas(ctx, r.nodeID)
	if err != nil {
		// Fail open: a failed probe must not hide claimable work.
		r.log.Warn("snapshothipd: reconcile failed", "node_id", r.nodeID, "err", err)
		claimable = true
	}
	if added > 0 {
		r.log.Info("snapshothipd: snapshot replica jobs enqueued", "node_id", r.nodeID, "count", added)
	}
	if claimable {
		r.runWorkTick(ctx)
	}
	return claimable || added > 0
}

func (r *Runner) reconcile(ctx context.Context) {
	added, err := r.store.EnqueueSnapshotReplicasForNode(ctx, r.nodeID)
	if err != nil {
		r.log.Warn("snapshothipd: reconcile failed", "node_id", r.nodeID, "err", err)
		return
	}
	if added > 0 {
		r.log.Info("snapshothipd: snapshot replica jobs enqueued", "node_id", r.nodeID, "count", added)
	}
}

func (r *Runner) runWorkTick(ctx context.Context) {
	for i := 0; i < r.maxTick; i++ {
		if ctx.Err() != nil {
			return
		}
		job, err := r.store.ClaimSnapshotReplica(ctx, r.nodeID)
		if errors.Is(err, state.ErrNotFound) {
			return
		}
		if err != nil {
			r.log.Warn("snapshothipd: claim failed", "node_id", r.nodeID, "err", err)
			return
		}
		if err := r.syncJob(ctx, job); err != nil {
			if storage.IsNotFound(err) {
				// The canonical object is gone: schedd retires a snapshot
				// recorded this way once it is past its upload grace, so the
				// hourly requeue stops failing it forever (prod hunt r72).
				err = state.SnapshotOriginMissingError(err)
			}
			if !job.Revalidation {
				r.metricsObserve("failed", job.Region)
			}
			if markErr := r.markReplicaFailed(ctx, job, err); markErr != nil {
				r.log.Warn("snapshothipd: mark failed", "snapshot_id", job.SnapshotID, "node_id", job.NodeID, "err", markErr)
			}
			if errors.Is(err, errReplicaEvicted) {
				r.log.Info("snapshothipd: snapshot replica evicted from the local cache; no longer advertised", "snapshot_id", job.SnapshotID, "deployment_id", job.DeploymentID, "node_id", job.NodeID)
				continue
			}
			r.log.Warn("snapshothipd: snapshot preposition failed", "snapshot_id", job.SnapshotID, "deployment_id", job.DeploymentID, "node_id", job.NodeID, "attempt", job.Attempts, "err", err)
			continue
		}
		if err := r.markReplicaReady(ctx, job); err != nil {
			if !job.Revalidation {
				r.metricsObserve("failed", job.Region)
			}
			r.log.Warn("snapshothipd: mark ready failed", "snapshot_id", job.SnapshotID, "node_id", job.NodeID, "err", err)
			continue
		}
		if !job.Revalidation {
			r.metricsObserve("ready", job.Region)
			if !job.QueuedAt.IsZero() {
				if latency := time.Since(job.QueuedAt); latency >= 0 {
					r.metricsObserveLatency(job.Region, latency)
				}
			}
		}
		r.log.Debug("snapshothipd: snapshot prepositioned", "snapshot_id", job.SnapshotID, "deployment_id", job.DeploymentID, "node_id", job.NodeID, "attempt", job.Attempts)
	}
}

func (r *Runner) syncJob(ctx context.Context, job state.SnapshotReplicaJob) error {
	if job.Revalidation && r.refetchEvicted(job) {
		job.Revalidation = false
	}
	driveKey := state.SnapshotDriveKey(state.Snapshot{StorageKey: job.StorageKey})
	fetchDrive := false
	if driveKey != "" && len(job.LayerStorageKeys) > 0 && !job.Revalidation {
		cached, known, err := storage.CachedLocally(r.backend, driveKey)
		fetchDrive = err == nil && known && !cached
	}
	if err := syncJobWithLease(ctx, r.store, r.backend, job, r.leaseRenewInterval); err != nil {
		return err
	}
	if fetchDrive {
		r.shareDriveWithLayer(ctx, job, driveKey)
	}
	if driveKey != "" {
		r.replicateBackingIdentity(ctx, job)
	}
	// Every node holding the snapshot gets a job, the capturing node included,
	// and revalidation repeats it, so this also reaches existing snapshots.
	r.offerMemoryShare(job)
	return nil
}

// replicateBackingIdentity caches a v2 capture's ADR-510 backing identity
// (`…/backing`) with the rest of the replica. vmmd reads it before every
// restore; without it a replica restored on this node still read it from
// shared storage on the wake path (~340 ms on production-us, 2026-11-05).
// It is best-effort and never changes the replica's verdict: a capture from
// before ADR-510 has none and is refused at restore anyway, and a failed
// read only leaves the restore to read it remotely. Revalidation repeats
// it, so replicas made before this change gain the identity too; the object
// is a few hundred bytes, so unlike the snapshot files it is fetched again
// when missing.
func (r *Runner) replicateBackingIdentity(ctx context.Context, job state.SnapshotReplicaJob) {
	key := state.SnapshotBackingKey(state.Snapshot{StorageKey: job.StorageKey})
	if key == "" {
		return
	}
	if cached, known, err := storage.CachedLocally(r.backend, key); err != nil || !known || cached {
		return
	}
	rc, err := r.backend.Get(ctx, key)
	if err == nil {
		_, err = io.Copy(io.Discard, rc)
		if closeErr := rc.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil && !storage.IsNotFound(err) {
		r.log.Warn("snapshothipd: cache snapshot backing identity", "snapshot_id", job.SnapshotID, "deployment_id", job.DeploymentID, "key", key, "err", err)
	}
}

// shareUnchangedBlocks is storage.ShareUnchangedBlocks; tests observe it.
var shareUnchangedBlocks = storage.ShareUnchangedBlocks

// shareDriveWithLayer hands the unchanged blocks of a fetched snapshot drive
// back to its app layer (ADR-633). The parent stores the drive whole, so a
// replica would otherwise hold a second full copy of the layer. It is
// best-effort: a drive that keeps its own copy is still a correct replica.
func (r *Runner) shareDriveWithLayer(ctx context.Context, job state.SnapshotReplicaJob, driveKey string) {
	shared, err := shareUnchangedBlocks(ctx, r.backend, driveKey, job.LayerStorageKeys[0])
	if err != nil {
		r.log.Warn("snapshothipd: share snapshot drive blocks with its layer", "snapshot_id", job.SnapshotID, "deployment_id", job.DeploymentID, "err", err)
		return
	}
	if shared > 0 {
		r.log.Info("snapshothipd: snapshot drive shares its layer's unchanged blocks", "snapshot_id", job.SnapshotID, "deployment_id", job.DeploymentID, "shared_bytes", shared)
	}
}

func syncJobWithLease(ctx context.Context, store state.SnapshotReplicaLeaseStore, backend storage.StorageBackend, job state.SnapshotReplicaJob, renewInterval time.Duration) error {
	if renewInterval <= 0 {
		return syncJob(ctx, backend, job)
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	renewErr := make(chan error, 1)
	stop := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(renewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-workCtx.Done():
				return
			case <-ticker.C:
				renewCtx, renewCancel := context.WithTimeout(workCtx, renewInterval)
				err := store.RenewSnapshotReplicaLease(renewCtx, job.SnapshotID, job.NodeID, job.LeaseToken)
				renewCancel()
				if err == nil {
					continue
				}
				select {
				case renewErr <- err:
				default:
				}
				cancel()
				return
			}
		}
	}()

	syncErr := syncJob(workCtx, backend, job)
	close(stop)
	<-heartbeatDone
	select {
	case err := <-renewErr:
		return fmt.Errorf("snapshothipd: snapshot replica lease renewal failed: %w", err)
	default:
		return syncErr
	}
}

func (r *Runner) markReplicaReady(ctx context.Context, job state.SnapshotReplicaJob) error {
	return r.store.MarkSnapshotReplicaReadyWithLease(ctx, job.SnapshotID, job.NodeID, job.LeaseToken)
}

func (r *Runner) markReplicaFailed(ctx context.Context, job state.SnapshotReplicaJob, cause error) error {
	return r.store.MarkSnapshotReplicaFailedWithLease(ctx, job.SnapshotID, job.NodeID, job.LeaseToken, cause)
}

func (r *Runner) metricsObserve(outcome, region string) {
	if r.metrics != nil {
		r.metrics.ObserveFanout(outcome, region)
	}
}

func (r *Runner) metricsObserveLatency(region string, latency time.Duration) {
	if metrics, ok := r.metrics.(interface {
		ObserveFanoutLatency(region string, latency time.Duration)
	}); ok {
		metrics.ObserveFanoutLatency(region, latency)
	}
}

// errReplicaEvicted marks a ready replica the node's bounded cache has since
// evicted.
var errReplicaEvicted = errors.New("snapshothipd: replica evicted from the local cache")

// revalidateWithoutFetch checks that a ready replica is still on this node
// without downloading it again. ADR-063 bounds snapshot disk by the cache
// budget: once the fleet's snapshots outgrow it, re-fetching an evicted
// replica evicts another one, and on production-us that loop rewrote 1-2 GiB
// snapshot files every few seconds and kept vmmd at ~1 CPU on idle nodes. An
// evicted replica is therefore retired (no longer advertised as local); a
// later capture fans out as a new snapshot. done is false when the backend
// has no local notion, in which case the read-through path below applies.
func revalidateWithoutFetch(backend storage.StorageBackend, keys []string) (done bool, err error) {
	for _, key := range keys {
		cached, known, err := storage.CachedLocally(backend, key)
		if err != nil {
			return true, fmt.Errorf("check %q: %w", key, err)
		}
		if !known {
			return false, nil
		}
		if !cached {
			return true, state.PermanentSnapshotReplicaError(fmt.Errorf("%w: %s", errReplicaEvicted, key))
		}
	}
	return true, nil
}

func syncJob(ctx context.Context, backend storage.StorageBackend, job state.SnapshotReplicaJob) error {
	if job.StorageKey == "" || job.VMStateStorageKey == "" {
		return errors.New("snapshothipd: snapshot replica has incomplete storage keys")
	}
	keys := make([]string, 0, 3+len(job.LayerStorageKeys))
	keys = append(keys, job.StorageKey, job.VMStateStorageKey)
	if driveKey := state.SnapshotDriveKey(state.Snapshot{StorageKey: job.StorageKey}); driveKey != "" {
		keys = append(keys, driveKey)
	}
	keys = append(keys, job.LayerStorageKeys...)
	for _, key := range keys {
		if key == "" {
			return errors.New("snapshothipd: snapshot replica has an empty dependency key")
		}
	}
	if job.Revalidation {
		if done, err := revalidateWithoutFetch(backend, keys); done {
			return err
		}
	}
	for _, key := range keys {
		if key == "" {
			return errors.New("snapshothipd: snapshot replica has an empty dependency key")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if resolver, ok := backend.(storage.LocalPathResolver); ok {
			if _, local, err := resolver.LocalPath(key); err != nil {
				return fmt.Errorf("resolve %q: %w", key, err)
			} else if local {
				continue
			}
		}
		rc, err := backend.Get(ctx, key)
		if err != nil {
			return fmt.Errorf("get %q: %w", key, err)
		}
		_, copyErr := io.Copy(io.Discard, rc)
		closeErr := rc.Close()
		if copyErr != nil {
			return fmt.Errorf("read %q: %w", key, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close %q: %w", key, closeErr)
		}
	}
	return nil
}

// refetchEvicted decides, for a revalidation that finds a replica evicted,
// whether to fetch it back instead of retiring it (ADR-20261115140000).
// Revalidation covers only non-stale snapshots of deployments that may still
// be woken, so the next wake on this node would otherwise pull the whole
// replica from shared storage (2-4 s for a 2 GiB drive, production-us
// 2026-11-13). A re-fetch never evicts anything for itself: the cache must
// keep the re-fetch margin (storage.RoomToRefetch), which a full cache, where
// the ADR-063 re-fetch/evict loop happened, never has. Each snapshot is
// fetched back at most once per api.SnapshotReplicaRefetchCooldown.
func (r *Runner) refetchEvicted(job state.SnapshotReplicaJob) bool {
	keys := []string{job.StorageKey, job.VMStateStorageKey}
	if driveKey := state.SnapshotDriveKey(state.Snapshot{StorageKey: job.StorageKey}); driveKey != "" {
		keys = append(keys, driveKey)
	}
	keys = append(keys, job.LayerStorageKeys...)
	done, err := revalidateWithoutFetch(r.backend, keys)
	if !done || !errors.Is(err, errReplicaEvicted) {
		return false
	}
	now := r.now()
	r.refetchMu.Lock()
	last, seen := r.refetched[job.SnapshotID]
	r.refetchMu.Unlock()
	if seen && now.Sub(last) < api.SnapshotReplicaRefetchCooldown {
		r.observeRefetch(RefetchCooldown)
		return false
	}
	room, known, err := storage.RoomToRefetch(r.backend, job.StorageKey, api.SnapshotReplicaRefetchMinMargin)
	if err != nil || !known || !room {
		r.observeRefetch(RefetchNoRoom)
		return false
	}
	r.refetchMu.Lock()
	r.refetched[job.SnapshotID] = now
	r.refetchMu.Unlock()
	r.observeRefetch(RefetchRefetched)
	r.log.Info("snapshothipd: fetching back an evicted live snapshot replica",
		"snapshot_id", job.SnapshotID, "deployment_id", job.DeploymentID, "node_id", job.NodeID)
	return true
}

func (r *Runner) observeRefetch(outcome string) {
	if m, ok := r.metrics.(interface{ ObserveRefetch(string) }); ok {
		m.ObserveRefetch(outcome)
	}
}
