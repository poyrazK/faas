// Package builderd — build orchestrator + ephemeral builder microVMs (spec
// §4.5, ADR-003, ADR-005).
//
// builderd is the ONLY process that runs Railpack/buildkit (spec §4.5). It
// claims a queued build, sources the source tarball, detects the framework,
// spawns a builder microVM, streams logs back, and on success hands the
// produced app layer to imaged via the existing snapshot_prime handshake.
//
// Build slots (CLAUDE.md "Builder slots"):
//   - The node's provisioned reserved slots (FAAS_BUILDER_RESERVED_SLOTS,
//     default 1) — they live in faas-cp-build.slice, which node_join sizes
//     for exactly that many builders (ADR-20261118154632 amendment 1).
//   - Local overcommit is disabled; another compute node adds capacity.
//
// The VM spawn itself is `//go:build metal`; this file holds the pure-Go
// orchestration so the slot/cache/log/detect logic is unit-tested without
// /dev/kvm.
package builderd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/buildpublisher"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/markers"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/whycopy"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Notifier is the pg_notify surface builderd uses. db.Notify satisfies it.
type Notifier interface {
	Notify(ctx context.Context, channel, payload string) error
}

// ResidencyProbe reports live tenant-RAM residency. schedd's Ledger is the
// authoritative source; builderd retains this probe for admission telemetry
// and future capacity-aware placement. A nil probe is safe: it keeps only the
// reserved slots open.
type ResidencyProbe interface {
	ResidentMB() int
}

// VM is the small builder-VM surface. The metal implementation lives in vm_metal.go
// (//go:build metal); the non-metal stub returns ErrNotMetal so unit tests
// skip the spawn without panicking.
//
// Spawn returns when vmmd has accepted the cold-boot (NOT when the build
// itself finishes) — the orchestrator then calls WaitForCompletion to
// block on the in-VM build.

// ErrNotMetal is the sentinel returned by the non-metal VM stub.
var ErrNotMetal = errors.New("builderd: VM spawn is metal-only; use a fake VM in unit tests")

// ErrNoSlot is returned when the slot allocator (DecideSlot) rules
// the build out — every local builder slot is consumed by other
// in-flight builds (spec §14). processClaimedBuild
// REQUEUES the row (preserving FIFO position) before returning
// ErrNoSlot, so the durability-net worker (cmd/builderd/main.go::workerLoop)
// and any later LISTEN-driven caller both observe the row as
// queued-and-awaiting-slot. PR-B §B.5 — the requeue lives inside
// processClaimedBuild so the LISTEN path and the poll path share one
// implementation.
var ErrNoSlot = errors.New("builderd: no builder slot available")

// ErrCoalesced is returned when a build that missed the cache is deferred
// behind an identical build another claim is already building
// (ADR-20261102100000). Like ErrNoSlot, the row is back in the queue; it is
// claimed again once that build is done, on the node whose cache holds it.
var ErrCoalesced = errors.New("builderd: deferred behind an identical running build")

// ErrDraining is returned when a new build arrives after builderd has begun
// shutting down. The durable queue remains the source of truth, so rejecting
// new work here lets the next builderd instance claim it cleanly.
var ErrDraining = errors.New("builderd: draining")

const activeVMCancelTimeout = 15 * time.Second

// DefaultCacheAffinityGrace is deliberately short: it covers notification and
// polling jitter while adding only a bounded delay if the preferred node is
// unavailable. The normal durable-worker poll interval is two seconds.
const DefaultCacheAffinityGrace = 5 * time.Second

// Config is the on-disk shape of /etc/faas/builderd.toml. Every field has a
// working default.
type Config struct {
	// CacheDir is where built app layers are content-addressed for cache hits.
	// Empty => /var/cache/faas/builds.
	CacheDir string `toml:"cache_dir"`
	// SourceSpoolDir mirrors apid's source and build-log spool. When set,
	// persisted source/log paths must remain below this root.
	SourceSpoolDir string `toml:"source_spool_dir"`
	// ImageExportDir is the build export root (cmd/builderd's
	// build_export_dir). An uploaded prebuilt image is placed there in the
	// canonical <root>/<build-id>/build/out/image.tar shape, so the export
	// sweeper and imaged's reader lease treat it like a VM build's output
	// (ADR-20261127120000). Empty refuses uploaded images.
	ImageExportDir string `toml:"-"`
	// BuildLogMaxBytes bounds each persisted build log. Zero uses the safe
	// default; values above the hard ceiling are clamped in New.
	BuildLogMaxBytes int64 `toml:"build_log_max_bytes"`
	// SourceWaitTimeout is how long a claimed build waits for its
	// source tarball to appear in the spool before requeueing.
	// The LISTEN/NOTIFY claim races the box-to-box spool sync
	// (pg_notify lands in ~ms; the tarball rsync needs ~1s), so on a
	// split-box fleet the notify-driven claim can observe the spool
	// dir before the file lands. Zero falls back to the 10s default
	// in New — the legacy instant-fail behaviour is gone.
	SourceWaitTimeout time.Duration `toml:"source_wait_timeout"`
	// ResidentProbeSocket is where builderd reaches schedd's residency
	// reporting. Empty uses the safe no-headroom sentinel.
	ResidentProbeSocket string `toml:"resident_probe_socket"`
	// MetricsAddr is the bind address for /metrics. Empty disables it.
	MetricsAddr string `toml:"metrics_addr"`
	// BuildTimeoutSeconds mirrors pkg/api/limits.go BuildTimeoutSeconds;
	// the per-build deadline. 0 falls back to the limit.
	BuildTimeoutSeconds int `toml:"build_timeout_seconds"`
	// FairnessWindow is the per-account claim-fairness lookback
	// (issue #196 B2.2). A claim that finds an account in
	// recent_build_claims within this window will skip that account's
	// queued builds and prefer a quieter one. If every queued
	// account is in the window, the claim falls back to FIFO so no
	// build is starved. Zero disables the fairness filter (worker
	// behaves like the pre-B2.2 FIFO claim). Default 30s; a longer
	// window trades queue latency for fairness.
	FairnessWindow time.Duration `toml:"fairness_window"`
	// CacheAffinityGrace is the bounded period in which a queued rebuild
	// prefers the node that completed the app's latest successful build. That
	// node is the best candidate to hold the app's node-local artifact and
	// BuildKit dependency caches. After the grace period any builder may claim
	// the row, so locality never becomes an availability dependency. Zero uses
	// DefaultCacheAffinityGrace.
	CacheAffinityGrace time.Duration `toml:"cache_affinity_grace"`
	// WarmIdle is how long a captured builder snapshot remains eligible for
	// reuse. The guaranteed builder slot uses this bound for every capture
	// and restore decision.
	WarmIdle time.Duration `toml:"warm_idle"`
	// DisableWarmBuilders turns off warm-builder capture and restore; every
	// build cold-boots a fresh builder VM (the dependency cache still applies).
	// cmd/builderd sets it unless the operator opts in, because a restore
	// resumes a guest kernel whose mounted ext4 state predates builderd's
	// offline edits of the same drive (see prepareWarmBuilder).
	DisableWarmBuilders bool `toml:"-"`
	// LayerCompression is "" (gzip) or api.BuildLayerCompressionZstd, from
	// LayerZstdEnv. It reaches every build manifest and cache key.
	LayerCompression string `toml:"-"`
	// BuildKitSnapshotter is "" (fuse-overlayfs) or api.BuildKitSnapshotterAuto,
	// from KernelOverlayEnv. It changes how layers are produced, not what they
	// hold, so it stays out of the cache key.
	BuildKitSnapshotter string `toml:"-"`
	// DeferCacheExport, from DeferCacheExportEnv, exports a build's
	// dependency cache after the image handoff (ADR-20261029171525).
	DeferCacheExport bool `toml:"-"`
	// BuildKitSeed, from BuildKitSeedEnv, keeps a per-node BuildKit seed
	// that Railpack builds start from (ADR-20261030122204). The VM driver
	// must have it on too (VMMDriver.WithBuildKitSeed).
	BuildKitSeed bool `toml:"-"`
	// BuilderNodeID is the compute_node name stamped onto every
	// provenance row this Builderd writes (ADR-038, Tier 3 / issue
	// #197 B3.1). Defaulted to "default-local" on the one-box by
	// cmd/builderd. Empty in unit tests; recordProvenance treats an
	// empty value as NOT-NULL-allowed-via-nullString so the
	// stamp is benign.
	BuilderNodeID string `toml:"builder_node_id"`
}

// Builderd is the orchestrator. It is the cmd/builderd main loop.
type Builderd struct {
	executionEnvironmentsEnabled bool
	// composeBuildOptions sends the Compose build-time options
	// (WithComposeBuildOptions, ADR-20261208130000).
	composeBuildOptions         bool
	executionEnvironmentStorage storage.StorageBackend
	// contextImages builds agent context images (ADR-20261027090019 §2,
	// rollout step 3) when the app and environment queues are empty.
	contextImages *contextImageDeps
	// releasePaused reports the break-glass release pause (ADR
	// 20261022140000); while it is true no queued build is claimed.
	releasePaused func() bool
	// developerOwnerAffinity is dev_layer_upload_async_enabled (WithDeveloperOwnerAffinity).
	developerOwnerAffinity func() bool
	buildPublisher         buildpublisher.Signer
	validatorBuild         func(context.Context, string, string, string, string) error
	store                  state.Store
	notif                  Notifier
	vm                     VM
	vmmInterruptions       vmmInterruptionTracker
	baseScanWaits          vmmInterruptionTracker
	cache                  *Cache
	detector               *Detector
	resid                  ResidencyProbe
	cfg                    Config
	log                    *slog.Logger
	// ops is the build-metrics sink (ADR-030). nil in unit tests that
	// don't care about metrics; all observations guard on nil (the
	// ObserveBuild* methods are also nil-safe). Wired in production via
	// WithOpsMetrics from cmd/builderd.
	ops      *wire.OpsMetrics
	pipeline *PipelineMetrics
	// events is the pkg/events.Platform (issue #517 / PR-C /
	// ADR-064). When non-nil, the markSucceeded / markFailed
	// helpers emit wake.build_succeeded / wake.build_failed on
	// the events table. nil opts out (the unit-test default +
	// pre-PR-C fixtures). Mirrors schedd/vmmd/gatewayd-internal wiring.
	events *events.Platform
	// builderNodeID is the compute_node name builderd writes onto every
	// provenance row (ADR-038). Defaulted to "default-local" on the
	// one-box; cmd/builderd sets it from a Config field. test
	// fixtures can leave it empty; recordProvenance stamps empty
	// which pgstore's NULLIF / nullString roundtrip permits.
	builderNodeID string
	// slotDecide is the slot-allocation hook. Production leaves it nil
	// so acquireSlot uses DecideSlot; tests inject a closure to
	// exercise the no-slot requeue path without standing up a full
	// ResidencyProbe rig. nil falls back to DecideSlot(b.resid, …)
	// inside processClaimedBuild.
	slotDecide func(ResidencyProbe, int) SlotDecision
	// slotMu and activeSlots enforce the process-wide builder budget the
	// node's faas-cp-build.slice is sized for (its reserved slots).
	// DecideSlot still reports opportunistic eligibility but cannot bypass
	// this host fence.
	slotMu      sync.Mutex
	activeSlots int
	// activeReserved counts the slots in faas-cp-build.slice (the fixed
	// allocator's slots and the BuildKit seed run count here too) and
	// activeBorrowed those in faas-borrowed.slice; borrowedBuilds tracks the
	// borrowed ones for the give-back (ADR-20261118154632). All under slotMu.
	activeReserved int
	activeBorrowed int
	borrowedBuilds map[string]*borrowedBuild
	// provisionedReserved is the node's reserved builder slots
	// (FAAS_BUILDER_RESERVED_SLOTS; 0 means one), and sliceBuilds marks the
	// builds in faas-cp-build.slice that shared it with another builder, whose
	// slice-wide oom_kill delta is then not theirs alone
	// (ADR-20261118154632 amendment 1). sliceBuilds is under slotMu.
	provisionedReserved int
	sliceBuilds         map[string]*atomic.Bool
	// elastic is elastic builder slots; nil or off keeps the fixed
	// allocator.
	elastic *ElasticSlots
	// sliceFreeMB overrides the builder-slice memory read in tests.
	sliceFreeMB func() (int, bool)
	// sourceStorage is the optional remote source handoff used by split-box
	// deployments. Local/single-box deployments leave it nil and continue to
	// read the source spool directly.
	sourceStorage storage.StorageBackend
	// warm owns the guaranteed-slot state machine. It is deliberately kept
	// separate from VM so an implementation can add warm capture/restore
	// without changing the existing cold-build interface.
	warm *WarmLifecycle
	// warmCleanup retains backing-store cleanup obligations that failed after
	// the lifecycle had already evicted the snapshot. The sweep loop retries
	// these while the daemon is alive; Drain makes one final attempt during
	// shutdown.
	warmOpMu           sync.Mutex
	warmCleanupMu      sync.Mutex
	warmCleanupPending map[warmSnapshotCleanupKey]WarmSnapshot
	// lifecycleMu closes the admission race between ProcessOne/ProcessNext and
	// Drain. Once draining is true no new process call can increment processWG.
	lifecycleMu sync.Mutex
	draining    bool
	processWG   sync.WaitGroup
	activeVMs   map[string]BuildHandle
}

// New wires a Builderd. vm may be nil in unit tests (the orchestrator still
// runs the orchestration; spawn returns ErrNotMetal).
func New(store state.Store, notif Notifier, vm VM, cache *Cache, det *Detector, resid ResidencyProbe, cfg Config, log *slog.Logger) *Builderd {
	if log == nil {
		log = slog.Default()
	}
	if cache == nil {
		cache = NewCache(defaultCacheDir(cfg))
	}
	if det == nil {
		det = NewDetector()
	}
	if cfg.BuildTimeoutSeconds == 0 {
		cfg.BuildTimeoutSeconds = api.BuildTimeoutSeconds
	}
	if cfg.SourceWaitTimeout == 0 {
		cfg.SourceWaitTimeout = 10 * time.Second
	}
	if cfg.CacheAffinityGrace == 0 {
		cfg.CacheAffinityGrace = DefaultCacheAffinityGrace
	}
	if cfg.WarmIdle <= 0 {
		cfg.WarmIdle = DefaultWarmIdle
	}
	if cfg.BuildLogMaxBytes <= 0 {
		cfg.BuildLogMaxBytes = DefaultBuildLogMaxBytes
	}
	if cfg.BuildLogMaxBytes > maxBuildLogMaxBytes {
		cfg.BuildLogMaxBytes = maxBuildLogMaxBytes
	}
	return &Builderd{
		store:              store,
		notif:              notif,
		vm:                 vm,
		cache:              cache,
		detector:           det,
		resid:              resid,
		cfg:                cfg,
		log:                log,
		builderNodeID:      cfg.BuilderNodeID,
		warm:               NewWarmLifecycle(cfg.WarmIdle),
		warmCleanupPending: make(map[warmSnapshotCleanupKey]WarmSnapshot),
	}
}

// StartWarmBuilder reserves the guaranteed warm slot and returns the
// consumed snapshot, if any. The caller must remove that snapshot from its
// storage backend after a miss or stale result. Restore hits retain the same
// snapshot metadata for the VM driver to consume.
func (b *Builderd) StartWarmBuilder(now time.Time, currentFCVersion string) (WarmRestoreResult, WarmSnapshot, error) {
	b.warmOpMu.Lock()
	defer b.warmOpMu.Unlock()
	return b.warm.StartWithSnapshot(now, currentFCVersion)
}

func (b *Builderd) observeWarmRestore(result WarmRestoreResult) {
	if b != nil && b.ops != nil {
		b.ops.ObserveBuilderWarmRestore(string(result))
	}
}

// CompleteWarmBuilder publishes a successfully captured snapshot into the
// lifecycle. Invalid metadata returns the lifecycle to cold.
func (b *Builderd) CompleteWarmBuilder(now time.Time, snapshot WarmSnapshot) error {
	b.warmOpMu.Lock()
	defer b.warmOpMu.Unlock()
	return b.warm.Complete(now, snapshot)
}

// ExpireWarmBuilder evicts an idle snapshot and returns its metadata so the
// VM driver can delete the backing-store objects.
func (b *Builderd) ExpireWarmBuilder(now time.Time) (WarmSnapshot, bool) {
	b.warmOpMu.Lock()
	defer b.warmOpMu.Unlock()
	return b.warm.ExpireSnapshot(now)
}

// InvalidateWarmBuilder returns the warm slot to cold and returns retained
// snapshot metadata for best-effort backing-store cleanup.
func (b *Builderd) InvalidateWarmBuilder() (WarmSnapshot, bool) {
	b.warmOpMu.Lock()
	defer b.warmOpMu.Unlock()
	return b.warm.InvalidateSnapshot()
}

// WarmState reports the current guaranteed-slot lifecycle state.
func (b *Builderd) WarmState() WarmState {
	return b.warm.State()
}

// openImageBuildStage closes source_download and opens image_build when a
// build starts, at both start sites: the VM spawn and the cache hit. The
// source has been materialized, validated, hashed, and classified; everything
// after this boundary belongs to the customer-visible image build phase,
// including imaged's preparation of the layer. A cache hit that skipped this
// left imaged's queue wait recorded as source download (up to 12 minutes in
// production on 2026-10-30). Keep this projection best-effort, matching
// imaged's transition helper; the durable build/deployment status remains
// authoritative if the stage write is temporarily unavailable.
func (b *Builderd) openImageBuildStage(ctx context.Context, deploymentID string, build state.Build, buildStart time.Time) {
	if _, err := b.store.AppendDeploymentStage(ctx, deploymentID, state.StageSourceDownload, state.StageImageBuild, buildStart, builderQueueWaitReason(build)); err != nil {
		b.log.Warn("builderd: open image-build stage", "deployment", deploymentID, "err", err)
	}
}

// Production keeps warm builders off (Config.DisableWarmBuilders). A captured
// builder is snapshotted with drive1 mounted, and refreshWarmBuilderDrive then
// rewrites build.json, src.tar, and the entropy seed in the image with debugfs.
// The restored guest kernel still holds its pre-edit dentry, inode, and ext4
// block-group state. On production-us (2026-10-04) the restored build failed
// with "read build entropy seed: no such file or directory": the seed's cached
// negative dentry hid the new file. The same staleness can serve the previous
// manifest or source, or let the guest allocate blocks debugfs just used. A
// second warm attempt fell back to cold boot after 24 s. Re-enable only once
// per-build inputs reach the guest without editing a mounted filesystem.
func (b *Builderd) prepareWarmBuilder(ctx context.Context, slot SlotDecision, req VMRequest) (WarmVM, WarmRestoreResult, WarmSnapshot, bool) {
	if b.cfg.DisableWarmBuilders || slot.Label != "guaranteed" || req.WarmScopeKey == "" {
		return nil, "", WarmSnapshot{}, false
	}
	warmVM, ok := b.vm.(WarmVM)
	if !ok {
		return nil, "", WarmSnapshot{}, false
	}
	fcVersion, err := warmVM.FirecrackerVersion(ctx)
	if err != nil {
		b.log.Warn("builderd: warm builder disabled; vmmd version unavailable", "err", err)
		if snapshot, retained := b.InvalidateWarmBuilder(); retained {
			// cleanupWarmSnapshot logs failures; this path must continue with a cold builder.
			_ = b.cleanupWarmSnapshot(ctx, warmVM, snapshot)
		}
		return nil, "", WarmSnapshot{}, false
	}
	result, snapshot, err := b.StartWarmBuilder(time.Now(), fcVersion)
	if err != nil {
		b.log.Warn("builderd: warm builder disabled; lifecycle start failed", "err", err)
		return nil, "", WarmSnapshot{}, false
	}
	if snapshot.hasCleanupTarget() && (result != WarmRestoreHit || snapshot.ScopeKey == "" || snapshot.ScopeKey != req.WarmScopeKey) {
		// cleanupWarmSnapshot logs failures; this path must continue with a cold builder.
		_ = b.cleanupWarmSnapshot(ctx, warmVM, snapshot)
		snapshot = WarmSnapshot{}
		result = WarmRestoreMiss
	}
	// A lifecycle hit is only an attempted restore. Defer recording it until
	// the VM transport accepts the restore; misses and stale snapshots are
	// final at this point.
	if result != WarmRestoreHit {
		b.observeWarmRestore(result)
	}
	return warmVM, result, snapshot, true
}

func (b *Builderd) cleanupWarmSnapshot(ctx context.Context, warmVM WarmVM, snapshot WarmSnapshot) error {
	b.warmOpMu.Lock()
	defer b.warmOpMu.Unlock()
	return b.cleanupWarmSnapshotLocked(ctx, warmVM, snapshot)
}

func (b *Builderd) cleanupWarmSnapshotLocked(ctx context.Context, warmVM WarmVM, snapshot WarmSnapshot) error {
	if warmVM == nil || !snapshot.hasCleanupTarget() {
		return nil
	}
	if err := warmVM.DeleteWarmSnapshot(context.WithoutCancel(ctx), snapshot); err != nil {
		b.enqueueWarmSnapshotCleanup(snapshot)
		b.log.Warn("builderd: warm snapshot cleanup failed", "mem_key", snapshot.StorageKey, "vmstate_key", snapshot.VMStateStorageKey, "err", err)
		return err
	}
	b.removeWarmSnapshotCleanup(snapshot)
	return nil
}

// WithOpsMetrics attaches the build-metrics sink (ADR-030) and returns the
// same Builderd for chaining. Mirrors pkg/sched.Engine.WithOpsMetrics.
// cmd/builderd wires the daemon's real *wire.OpsMetrics; leaving it unset
// (the unit-test default) makes every observation a no-op.
func (b *Builderd) WithOpsMetrics(ops *wire.OpsMetrics) *Builderd {
	b.ops = ops
	return b
}

// WithReleasePause makes the claim paths check the break-glass release
// pause (ADR 20261022140000). While paused() is true a queued build stays
// queued; the polling worker claims it after the pause is lifted.
func (b *Builderd) WithReleasePause(paused func() bool) *Builderd {
	b.releasePaused = paused
	return b
}

func (b *Builderd) claimsPaused() bool {
	return b.releasePaused != nil && b.releasePaused()
}

// WithDeveloperOwnerAffinity makes the affinity claims prefer a developer
// build's owner node while enabled() is true (dev_layer_upload_async_enabled,
// ADR-20261204195146): imaged hands a developer layer off before its upload
// only when it was built there.
func (b *Builderd) WithDeveloperOwnerAffinity(enabled func() bool) *Builderd {
	b.developerOwnerAffinity = enabled
	return b
}

func (b *Builderd) claimContext(ctx context.Context) context.Context {
	return state.WithDeveloperBuildOwnerAffinity(ctx, b.developerOwnerAffinity != nil && b.developerOwnerAffinity())
}

// WithEvents attaches the events Platform (issue #517 / PR-C /
// ADR-064) and returns the same Builderd for chaining. Mirrors
// schedd.Engine.WithEvents / vmmd.Server.WithEvents. When non-nil,
// the markSucceeded / markFailed helpers emit
// wake.build_succeeded / wake.build_failed; nil opts out (the
// unit-test default + pre-PR-C fixtures).
func (b *Builderd) WithEvents(p *events.Platform) *Builderd {
	b.events = p
	return b
}

// WithSourceStorage attaches the optional source-archive backend used by a
// split-box deployment and returns the same Builderd for chaining. The
// backend is consulted only when the local source path is absent; this keeps
// local deployments on their existing filesystem path and makes retries
// idempotent after a successful materialization.
func (b *Builderd) WithSourceStorage(be storage.StorageBackend) *Builderd {
	b.sourceStorage = be
	return b
}

// withSlotDecider swaps the slot-allocation function for tests so the
// no-slot requeue path (PR-B §B.5) can be exercised without standing
// up a full ResidencyProbe rig. Unexported so production callers
// cannot reach it — DecideSlot is the canonical implementation and
// the build-path security invariant "builds never outrank tenant
// wakes" must not be bypassable from outside `package builderd`.
// Tests inside the package re-export it as `WithSlotDecider` via
// `pkg/builderd/testhelpers_test.go` (which is in `package builderd`,
// not `package builderd_test`, so the unexported field stays
// reachable).
func (b *Builderd) withSlotDecider(f func(ResidencyProbe, int) SlotDecision) *Builderd {
	b.slotDecide = f
	return b
}

func (b *Builderd) beginProcess() error {
	b.lifecycleMu.Lock()
	defer b.lifecycleMu.Unlock()
	if b.draining {
		return ErrDraining
	}
	b.processWG.Add(1)
	return nil
}

func (b *Builderd) endProcess() {
	b.processWG.Done()
}

func (b *Builderd) registerActiveVM(buildID string, handle BuildHandle) bool {
	b.lifecycleMu.Lock()
	defer b.lifecycleMu.Unlock()
	if b.draining {
		return false
	}
	if b.activeVMs == nil {
		b.activeVMs = make(map[string]BuildHandle)
	}
	b.activeVMs[buildID] = handle
	return true
}

func (b *Builderd) unregisterActiveVM(buildID string) {
	b.lifecycleMu.Lock()
	delete(b.activeVMs, buildID)
	b.lifecycleMu.Unlock()
}

// Drain stops new build admission, interrupts active builder VMs, and waits
// for in-flight orchestration calls to release their durable claims. The
// caller supplies the shutdown budget; a detached context is used by the
// claim cleanup defer in processClaimedBuild because the worker context is
// already cancelled by the time shutdown reaches this method.
func (b *Builderd) Drain(ctx context.Context) error {
	b.lifecycleMu.Lock()
	b.draining = true
	buildIDs := make([]string, 0, len(b.activeVMs))
	for buildID := range b.activeVMs {
		buildIDs = append(buildIDs, buildID)
	}
	b.lifecycleMu.Unlock()

	if b.vm != nil && len(buildIDs) > 0 {
		var cancelWG sync.WaitGroup
		cancelWG.Add(len(buildIDs))
		for _, buildID := range buildIDs {
			go func(id string) {
				defer cancelWG.Done()
				if err := b.vm.Cancel(ctx, id); err != nil && !errors.Is(err, context.Canceled) {
					b.log.Warn("builderd: drain active build", "build", id, "err", err)
				}
			}(buildID)
		}
		cancelDone := make(chan struct{})
		go func() {
			cancelWG.Wait()
			close(cancelDone)
		}()
		select {
		case <-cancelDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	processDone := make(chan struct{})
	go func() {
		b.processWG.Wait()
		close(processDone)
	}()
	select {
	case <-processDone:
		return b.CleanupWarmBuilder(ctx)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// BuildResult is the outcome of one queued build.
type BuildResult struct {
	BuildID           string
	LayerPath         string
	LayerBytes        int64
	CacheHit          bool
	BuildkitVer       string
	RailpackVer       string
	BuilderBaseDigest string
	RuntimeBaseRef    string
	// Runtime is the runtime the artifact was built FROM: the app's own, or
	// the shared runner base it was built on (H10-140). The export claim
	// signs it.
	Runtime                    string
	DevPatch                   *api.DevPatchSourceMap
	IssueSourceMaps            *api.PublishIssueSourceMapsRequest
	IssueSourceMapsImageSHA256 string
}

// ProcessOne claims the next queued build (or processes the buildID passed in
// by the pg_notify handler) and runs it end-to-end:
//
//  1. ClaimQueuedBuild — atomic queued → running CAS. Returns
//     ErrNotFound when the row is missing or already running/succeeded/
//     failed; we drop duplicate build_queued notifications (apid write
//     path + imaged reaper, PR-A) silently.
//  2. Detect framework from the source tarball.
//  3. Cache lookup — if hit, skip the VM spawn entirely.
//  4. Allocate a slot (gate against tenant residency if 2nd).
//  5. Spawn the builder VM.
//  6. On success: SetDeploymentRootfs + snapshot_prime (the existing
//     imaged handshake — same as a registry image deploy).
//  7. On failure: classify (oom/timeout/user_error/infra) and write it.
//
// The caller (cmd/builderd's loop) is the only writer to the build row.
func (b *Builderd) ProcessOne(ctx context.Context, buildID string) (BuildResult, error) {
	if err := b.beginProcess(); err != nil {
		return BuildResult{}, err
	}
	defer b.endProcess()
	if b.claimsPaused() {
		// Leave the build queued: no claim was acquired.
		return BuildResult{}, nil
	}

	var build state.Build
	var err error
	if affinity, ok := b.store.(state.BuildAffinityClaimStore); ok && b.builderNodeID != "" && b.cfg.CacheAffinityGrace > 0 {
		build, err = affinity.ClaimQueuedBuildWithNodeAffinity(b.claimContext(ctx), buildID, b.builderNodeID, b.cfg.CacheAffinityGrace)
	} else {
		build, err = b.store.ClaimQueuedBuild(ctx, buildID)
	}
	b.pipeline.observeClaim(ctx, "notification", err)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			// Missing, already claimed/terminal, or affinity-deferred.
			// No claim was acquired; this does not prove an empty queue.
			return BuildResult{}, nil
		}
		return BuildResult{}, fmt.Errorf("builderd: claim build %s: %w", buildID, err)
	}
	return b.processClaimedBuild(ctx, build)
}

// ProcessNext is the durability-net worker surface (PR-B). It picks
// the next queued build via SELECT … FOR UPDATE SKIP LOCKED, runs the
// canonical pipeline, and returns ErrNotFound when no eligible row is
// claimed (empty, locked or affinity-deferred). On slot
// denial (DecideSlot returns !Allowed) the row is re-queued rather
// than marked failed — processClaimedBuild requeues before returning
// ErrNoSlot so the build stays in the FIFO position
// until a slot opens up. cmd/builderd's workerLoop in main.go owns
// the cadence.
//
// B2.2 (issue #196): the claim switches to
// ClaimNextQueuedBuildWithFairness(cfg.FairnessWindow) which prefers
// accounts whose last claim is older than the window. Zero window
// disables the filter (falls back to FIFO via the CTE's
// "not exists" branch). The fairness record is written by
// processClaimedBuild after AppByID resolves the account — see
// that comment for the +1 SQL trip rationale.
func (b *Builderd) ProcessNext(ctx context.Context) (BuildResult, error) {
	if err := b.beginProcess(); err != nil {
		return BuildResult{}, err
	}
	defer b.endProcess()
	if b.claimsPaused() {
		// The same answer as an empty queue, so the poller backs off.
		return BuildResult{}, state.ErrNotFound
	}

	var build state.Build
	var err error
	if affinity, ok := b.store.(state.BuildAffinityClaimStore); ok && b.builderNodeID != "" && b.cfg.CacheAffinityGrace > 0 {
		build, err = affinity.ClaimNextQueuedBuildWithNodeAffinity(b.claimContext(ctx), b.builderNodeID, b.cfg.CacheAffinityGrace, b.cfg.FairnessWindow)
	} else if b.cfg.FairnessWindow > 0 {
		build, err = b.store.ClaimNextQueuedBuildWithFairness(ctx, b.cfg.FairnessWindow)
	} else {
		build, err = b.store.ClaimNextQueuedBuild(ctx)
	}
	b.pipeline.observeClaim(ctx, "poll", err)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			res, envErr := b.processNextEnvironment(ctx)
			if errors.Is(envErr, state.ErrNotFound) {
				return b.processNextContextImage(ctx)
			}
			return res, envErr
		}
		return BuildResult{}, fmt.Errorf("builderd: claim next build: %w", err)
	}
	return b.processClaimedBuild(ctx, build)
}

// stopIfBuildCancelled rejects claims that are no longer running. If the
// status lookup is unavailable, recover the claim before returning. This
// prevents a transient store error from leaving it running until the
// stuck-build reaper fires. The final CompleteBuild transaction also fences
// the claim's started_at, closing the
// check-to-publication race with cancellation, reaping, and requeueing.
func (b *Builderd) stopIfBuildCancelled(ctx context.Context, claim state.Build) bool {
	current, err := b.store.BuildByID(ctx, claim.ID)
	if err != nil {
		b.log.Warn("builderd: cannot verify running build", "build", claim.ID, "err", err)
		b.recoverClaimAfterLookupFailure(ctx, claim, "verify running build", err)
		return true
	}
	if current.Status == state.BuildRunning {
		return false
	}
	b.emitBuildLog(ctx, claim.ID, "build no longer running — stopping\n")
	return true
}

// stopIfBuildOutpaced cancels a claimed build whose deployment a newer
// revision has already outpaced: promotion would supersede it, so building it
// only delays the newer deployment queued behind it (ADR-20261029103512).
func (b *Builderd) stopIfBuildOutpaced(ctx context.Context, claim state.Build) bool {
	store, ok := b.store.(state.OutpacedBuildStore)
	if !ok {
		return false
	}
	outpaced, err := store.SupersedeOutpacedBuild(ctx, claim)
	if err != nil {
		// Building is the safe default: promotion still fences the result.
		b.log.Warn("builderd: check outpaced build", "build", claim.ID, "deployment", claim.DeploymentID, "err", err)
		return false
	}
	if !outpaced {
		return false
	}
	b.log.Info("builderd: skipped outpaced build", "build", claim.ID, "deployment", claim.DeploymentID)
	b.emitBuildLog(ctx, claim.ID, "a newer deployment of this app was submitted; this build was skipped and the deployment superseded\n")
	return true
}

// recordBuildNode records this node on a build it just claimed
// (ADR-20261110210000 slice 3j-3): secretd admits only that node to pull the
// app's private base images for the builder VM. Under a per-node database
// login the claim already recorded it and this changes nothing. A failure
// is logged, not fatal: the build still runs, and only a mirrored private
// pull is refused.
func (b *Builderd) recordBuildNode(ctx context.Context, buildID string) {
	recorder, ok := b.store.(state.BuildNodeRecorder)
	if !ok || b.builderNodeID == "" {
		return
	}
	if err := recorder.RecordBuildNode(ctx, buildID, b.builderNodeID); err != nil {
		b.log.Warn("builderd: record the build's node; private base-image pulls through the mirror will be refused",
			"build", buildID, "err", err)
	}
}

// requeueClaim returns a worker-owned claim to the durable queue. Production
// stores implement the claim-fenced capability; the legacy fallback preserves
// compatibility with older state.Store implementations.
func (b *Builderd) requeueClaim(ctx context.Context, claim state.Build, reason string) error {
	var err error
	if fenced, ok := b.store.(state.BuildClaimRecoveryStore); ok {
		err = fenced.RequeueBuildIfClaim(ctx, claim)
	} else {
		err = b.store.RequeueBuild(ctx, claim.ID)
	}
	b.pipeline.observeRequeue(ctx, reason, err)
	return err
}

// processClaimedBuild runs the canonical pipeline for a build that
// has already been CAS-claimed (via ClaimQueuedBuild or
// ClaimNextQueuedBuild). Both ProcessOne (LISTEN-driven) and
// ProcessNext (poll-driven) call into here so the only divergence
// between the two surfaces is the claim SQL — the rest of the
// pipeline (cache check, slot allocation, VM spawn, wait, classify,
// terminal write) is shared 1:1.
func (b *Builderd) processClaimedBuild(ctx context.Context, build state.Build) (BuildResult, error) {
	defer func() {
		if ctx.Err() != nil {
			b.requeueClaimAfterCancellation(ctx, build)
		}
	}()
	b.recordBuildNode(ctx, build.ID)

	dep, err := b.store.DeploymentByID(ctx, build.DeploymentID)
	if err != nil {
		b.recoverClaimAfterLookupFailure(ctx, build, "load deployment", err)
		return BuildResult{}, fmt.Errorf("builderd: load deployment: %w", err)
	}
	if b.stopIfBuildOutpaced(ctx, build) {
		return BuildResult{}, nil
	}
	buildGate, stop, gateErr := b.admitBuildDependencies(ctx, build, dep)
	if stop || gateErr != nil {
		return BuildResult{}, gateErr
	}
	buildDependencyDigest := state.BuildDependencyDigest(buildGate)
	app, err := state.AppForDeployment(ctx, b.store, dep)
	if err != nil {
		b.recoverClaimAfterLookupFailure(ctx, build, "load app", err)
		return BuildResult{}, fmt.Errorf("builderd: load app: %w", err)
	}
	app, err = state.AppForDeploymentRuntime(app, dep)
	if err != nil {
		b.markFailed(ctx, build, state.FailureInfra, "frozen environment workload: "+err.Error(), time.Now())
		return BuildResult{}, err
	}
	// Issue #197 B3.11: the cache key is partitioned by plan. A Hobby
	// customer's cached layer must not serve a Pro build (the layer
	// was built against the Hobby cap, not the Pro cap). Load the
	// account eagerly so the cache lookup below can include the plan.
	acct, acctErr := state.AppResourceAccount(ctx, b.store, app)
	if acctErr != nil {
		b.recoverClaimAfterLookupFailure(ctx, build, "load account", acctErr)
		return BuildResult{}, fmt.Errorf("builderd: load account: %w", acctErr)
	}
	if b.stopIfBuildCancelled(ctx, build) {
		return BuildResult{}, nil
	}
	lim, known := api.LimitsFor(acct.Plan)
	if !known {
		b.markFailed(ctx, build, state.FailureInfra, "unknown plan: "+string(acct.Plan), time.Now())
		return BuildResult{}, errors.New("builderd: unknown plan")
	}
	sourceBytes := dep.SourceBytes
	if sourceBytes == 0 {
		sourceBytes = build.SourceBytes
	}
	if sourceBytes < 0 || build.SourceBytes < 0 {
		msg := fmt.Sprintf("invalid declared source size: deployment=%d build=%d", dep.SourceBytes, build.SourceBytes)
		b.markFailed(ctx, build, state.FailureInfra, msg, time.Now())
		return BuildResult{}, errors.New("builderd: " + msg)
	}
	maxSourceBytes := sourceCapBytes(lim, dep)
	if sourceBytes > maxSourceBytes {
		msg := fmt.Sprintf("source archive %d bytes exceeds %s plan cap of %d bytes", sourceBytes, acct.Plan, maxSourceBytes)
		b.markFailed(ctx, build, state.FailureUserError, msg, time.Now())
		return BuildResult{}, errors.New("builderd: " + msg)
	}
	if err := validateSourcePath(dep.SourcePath, b.cfg.SourceSpoolDir); err != nil {
		b.markFailed(ctx, build, state.FailureInfra, "source path: "+err.Error(), time.Now())
		return BuildResult{}, err
	}
	// Zero-config Builderd instances are the historical in-process test seam;
	// their fixtures use synthetic SourceBytes values. Production always has a
	// configured spool root, so it retains exact size validation.
	validationBytes := sourceBytes
	if b.cfg.SourceSpoolDir == "" && b.sourceStorage == nil {
		validationBytes = 0
	}

	// B2.2 (issue #196): record the claim so the next
	// ClaimNextQueuedBuildWithFairness round excludes this account
	// from the "fresh" set. We do this AFTER the deployment/app load
	// (which already paid for the round-trip) — adding a separate
	// SQL trip just for the record would be wasteful. The record is
	// best-effort: a failure here is logged at WARN and the claim
	// itself succeeds (losing one window of fairness, not the build).
	// When FairnessWindow == 0 the fairness path is fully disabled
	// and we skip the record to keep the SQL footprint identical to
	// pre-B2.2.
	if b.cfg.FairnessWindow > 0 && app.AccountID != "" {
		if recErr := b.store.RecordRecentBuildClaim(ctx, app.AccountID, build.ID); recErr != nil {
			b.log.Warn("builderd: record recent build claim",
				"build", build.ID, "account", app.AccountID, "err", recErr)
		}
	}

	// started_at was set by ClaimQueuedBuild; the legacy UpdateBuildStatus
	// call here would clobber it, so we skip it. (Previously this line
	// started_at = now() via UpdateBuildStatus; the CAS covers that.)
	//
	// Note: we deliberately do NOT emit a "build started" log here.
	// "started" is a property of the spawn (or cache hit) decision,
	// not the claim. The two real "started" sites below — the cache
	// hit path and the spawn path — each emit the line so a no-slot
	// requeue, a detect-failure markFailed, or a spawn failure never
	// log a misleading "build started" before any actual work
	// happened.

	// Build telemetry (ADR-030). buildStart anchors the
	// build_duration_seconds histogram observed inside
	// markSucceeded/markFailed (the single choke points for every
	// terminal path). The queue-wait observation is deferred until
	// past the slot decision so a no-slot requeue does not inflate
	// the histogram (PR-B review finding M-3). buildStart is set
	// here so every terminal funnel — including no-slot — has a
	// valid wall-clock anchor; it is overwritten with a more precise
	// value at the two real "started" sites (cache hit, spawn)
	// below to keep the duration histogram honest about the
	// cache/scratch distinction. ObserveBuild* methods are
	// nil-safe at the call sites (M-6 fix).
	buildStart := time.Now()

	// Split-box spool sync is eventually consistent: pg_notify lands
	// on builderd in ~ms, while the apid→compute-node rsync of the
	// source tarball needs ~1s. A notify-driven claim can therefore
	// observe the spool before the file exists and previously failed
	// the build outright. When SourceWaitTimeout > 0, wait for the
	// source to appear; if it still hasn't by the deadline, requeue
	// (same contract as ErrNoSlot: the row stays queued, the durable
	// worker re-claims it on the next tick).
	if err := b.materializeSourceBounded(ctx, build.ID, dep.SourcePath, validationBytes, maxSourceBytes); err != nil {
		if errors.Is(err, ErrSourceBoundary) {
			b.markFailed(ctx, build, state.FailureInfra, "source boundary: "+err.Error(), buildStart)
			return BuildResult{}, err
		}
		b.emitBuildLog(ctx, build.ID, fmt.Sprintf("source storage unavailable — requeued (%v)\n", err))
		if rerr := b.requeueClaim(ctx, build, requeueSource); rerr != nil {
			b.log.Warn("builderd: requeue on source-storage failure", "build", build.ID, "err", rerr)
		}
		return BuildResult{}, err
	}
	if b.cfg.SourceWaitTimeout > 0 {
		if err := b.waitForSourceBounded(ctx, build.ID, dep.SourcePath, b.cfg.SourceWaitTimeout, validationBytes, maxSourceBytes); err != nil {
			if errors.Is(err, ErrSourceBoundary) {
				b.markFailed(ctx, build, state.FailureInfra, "source boundary: "+err.Error(), buildStart)
				return BuildResult{}, err
			}
			b.emitBuildLog(ctx, build.ID, fmt.Sprintf("source spool lag — requeued (%v)\n", err))
			if rerr := b.requeueClaim(ctx, build, requeueSource); rerr != nil {
				b.log.Warn("builderd: requeue on source-lag", "build", build.ID, "err", rerr)
			}
			return BuildResult{}, err
		}
	}
	if b.stopIfBuildCancelled(ctx, build) {
		return BuildResult{}, nil
	}
	if _, err := validateSourceFile(dep.SourcePath, b.cfg.SourceSpoolDir, validationBytes, maxSourceBytes); err != nil {
		b.markFailed(ctx, build, state.FailureInfra, "source validation: "+err.Error(), buildStart)
		return BuildResult{}, err
	}
	srcHash, err := hashAndVerifySource(dep.SourcePath, dep.SourceSHA256)
	if err != nil {
		b.markFailed(ctx, build, state.FailureInfra, "source integrity: "+err.Error(), buildStart)
		return BuildResult{}, err
	}
	if uploaded := uploadedImage(dep); uploaded != nil {
		return b.completeUploadedImage(ctx, build, dep, app, acct, srcHash, uploaded, buildStart)
	}

	if b.validatorBuild != nil {
		if err := b.validatorBuild(ctx, app.ID, dep.ID, dep.SourcePath, dep.SourceRoot); err != nil {
			b.markFailed(ctx, build, state.FailureInfra, "validator artifact unavailable", buildStart)
			return BuildResult{}, err
		}
	}

	var fw Framework
	var ver string
	frozen, _ := dep.ScopedWorkloadRuntime()
	if frozen != nil && frozen.Source != nil && (frozen.Source.Kind == "dockerfile" || frozen.Source.Dockerfile != "") {
		fw = FrameworkDocker
		b.emitBuildLog(ctx, build.ID, "using reviewed environment Dockerfile\n")
	} else if functionFW, ok := functionRuntimeFramework(app); ok {
		// Function runtime is explicit app configuration, so it wins over a
		// stale or misleading source marker/profile. This also keeps legacy
		// markerless function deployments buildable after upgrade.
		fw = functionFW
		b.emitBuildLog(ctx, build.ID, "using function runtime framework: "+string(fw)+"\n")
	} else if (frozen == nil || frozen.Source == nil) && hasInlineDockerfile(app, dep) {
		// Not for a reviewed environment source: it carries its own build selection.
		fw = FrameworkDocker
		b.emitBuildLog(ctx, build.ID, "using the Compose inline Dockerfile\n")
	} else if persistedFW, persistedVer, profileUsed := persistedProfileFramework(dep); profileUsed {
		fw, ver = persistedFW, persistedVer
		b.emitBuildLog(ctx, build.ID, "using persisted framework profile: "+string(fw)+"\n")
	} else {
		fw, ver, err = b.detector.DetectWithVersionAtRoot(dep.SourcePath, dep.SourceRoot)
		if err != nil {
			b.markDetectFailed(ctx, build, dep.SourceRoot, err, buildStart)
			return BuildResult{}, err
		}
		b.emitBuildLog(ctx, build.ID, "detected framework: "+string(fw)+"\n")
	}
	if ver != "" {
		b.emitBuildLog(ctx, build.ID, "inferred source-declared version: "+ver+"\n")
	}
	dockerfilePath := app.Manifest.BuildDockerfile
	if persistedPath, ok := persistedDockerfilePath(dep); ok {
		dockerfilePath = persistedPath
	}
	if frozen != nil && frozen.Source != nil {
		// A reviewed source selection replaces the shared app build setting,
		// including clearing a Dockerfile for autodetected source builds.
		dockerfilePath = frozen.Source.Dockerfile
	}
	if fw == FrameworkNode && dockerfilePath == "" {
		if problem := markers.NodePackageJSONProblemAtRoot(dep.SourcePath, dep.SourceRoot); problem != "" {
			err := fmt.Errorf("builderd: %s", problem)
			b.markFailed(ctx, build, state.FailureUserError, problem+"; fix the file and deploy again", buildStart)
			return BuildResult{}, err
		}
	}
	goCommand, goCommandErr := selectGoCommand(app, dockerfilePath, fw)
	if goCommandErr != nil {
		b.markFailed(ctx, build, state.FailureUserError, goCommandErr.Error(), buildStart)
		return BuildResult{}, goCommandErr
	}
	if goCommand != "" {
		b.emitBuildLog(ctx, build.ID, "building Go command cmd/"+goCommand+"\n")
	}
	functionImage, functionImageErr := selectFunctionImage(app, fw)
	if functionImageErr != nil {
		b.markFailed(ctx, build, state.FailureUserError, functionImageErr.Error(), buildStart)
		return BuildResult{}, functionImageErr
	}
	if functionImage != nil {
		b.emitBuildLog(ctx, build.ID, functionImageBuildLog(functionImage))
	}

	// Railpack must build FROM the same immutable runtime base that imaged
	// will use when it materialises the deployment layer. Without this handoff
	// Railpack starts from railpack-runtime and imaged correctly rejects the
	// resulting OCI chain as incompatible with the Gregale runner base.
	runtimeName := app.Runtime
	runtimeBaseRef, baseErr := resolveDeploymentRuntimeBaseRef(ctx, b.store, app, dep, fw, os.Getenv)
	if baseErr != nil {
		b.markFailed(ctx, build, state.FailureInfra, "resolve runtime base: "+baseErr.Error(), buildStart)
		return BuildResult{}, baseErr
	}
	// The runner base reaches imaged through the signed export claim, or, on
	// a node without a build publisher, through this build's provenance.
	sharedRuntime := sharedSourceAppRuntime(app, fw, sourceVersionSpecs(fw, dep.SourcePath, dep.SourceRoot), dockerfilePath, os.Getenv)
	if sharedRuntime != "" {
		ref, refErr := resolveBuildRuntimeBaseRef(sharedRuntime, fw, os.Getenv)
		if refErr != nil {
			b.markFailed(ctx, build, state.FailureInfra, "resolve shared runtime base: "+refErr.Error(), buildStart)
			return BuildResult{}, refErr
		}
		runtimeName, runtimeBaseRef = sharedRuntime, ref
		b.emitBuildLog(ctx, build.ID, "building on the shared "+sharedRuntime+" runtime base\n")
	}
	watch, watchErr := devWatch(ctx, b.store, app)
	if watchErr != nil {
		b.markFailed(ctx, build, state.FailureInfra, "load developer watch mode: "+watchErr.Error(), buildStart)
		return BuildResult{}, watchErr
	}
	if watch.Command != "" {
		b.emitBuildLog(ctx, build.ID, "watch mode: building a development image that starts "+watch.Command+"\n")
	}
	sourceMaps, mapsErr := buildIssueSourceMapConfig(dep.SourcePath, dep.SourceRoot)
	if mapsErr == nil && sourceMaps != nil && (fw != FrameworkNode || watch.Command != "") {
		mapsErr = errors.New("automatic source maps require a production Node source build")
	}
	if mapsErr != nil {
		b.markFailed(ctx, build, state.FailureUserError, "source-map build config: "+mapsErr.Error(), buildStart)
		return BuildResult{}, mapsErr
	}
	if sourceMaps != nil && sourceMaps.Directory != "" {
		if _, ok := b.store.(state.BuildIssueSourceMapStore); !ok {
			mapsErr = errors.New("source-map build publication store unavailable")
			b.markFailed(ctx, build, state.FailureInfra, mapsErr.Error(), buildStart)
			return BuildResult{}, mapsErr
		}
	}

	sourceMaps, browserMaps := b.splitSourceMapConfig(ctx, build.ID, app.ID, sourceMaps)

	// The cache recipe includes the selected member as well as the complete
	// source context. Sibling apps can share archive bytes without sharing
	// their produced artifact. Keep srcHash itself for source provenance.
	if b.stopIfBuildCancelled(ctx, build) {
		return BuildResult{}, nil
	}
	publicURLs, publicErr := deploymentPublicBuildURLs(ctx, b.store, app, dep)
	if publicErr != nil {
		b.markFailed(ctx, build, state.FailureInfra, "load public build URLs", buildStart)
		return BuildResult{}, publicErr
	}
	dockerfileBuild, buildOptionsIgnored, buildTimeDeferred, buildOptionsErr := selectDockerfileBuild(app, dep, frozen != nil && frozen.Source != nil, fw, b.composeBuildOptions)
	if buildOptionsErr != nil {
		reason := "invalid Compose build options: " + buildOptionsErr.Error()
		if errors.Is(buildOptionsErr, errBuildContextsUnavailable) {
			reason = buildOptionsErr.Error()
		}
		b.markFailed(ctx, build, state.FailureUserError, reason, buildStart)
		return BuildResult{}, buildOptionsErr
	}
	// ExportImage is builderd's (completeBuild); the guest never sees it.
	dockerfileBuild = dockerfileBuild.ForGuest()
	runnerBase, runnerErr := dockerfileRunnerBaseFor(app, dep, fw, dockerfilePath, dockerfileBuild)
	if runnerErr != nil {
		class := state.FailureInfra
		if errors.Is(runnerErr, errDockerfileRunnerBase) {
			class = state.FailureUserError
		}
		b.markFailed(ctx, build, class, runnerErr.Error(), buildStart)
		return BuildResult{}, runnerErr
	}
	if runnerBase.Arg != "" {
		dockerfileBuild = withRunnerBaseArg(dockerfileBuild, runnerBase)
		if runnerBase.Claimed {
			runtimeName, runtimeBaseRef, sharedRuntime = runnerBase.Runtime, runnerBase.Ref, runnerBase.Runtime
		}
		b.emitBuildLog(ctx, build.ID, "building on the shared "+runnerBase.Runtime+" runtime base ("+runnerBase.Arg+")\n")
	}
	if buildOptionsIgnored {
		b.emitBuildLog(ctx, build.ID, "Compose build options ignored: this service builds without a Dockerfile\n")
	}
	if buildTimeDeferred {
		b.emitBuildLog(ctx, build.ID, "Compose build.cache_from, network, extra_hosts, shm_size, ulimits and labels ignored: not enabled on this builder yet\n")
	}
	if dockerfileBuild != nil && dockerfileBuild.Target != "" {
		b.emitBuildLog(ctx, build.ID, "building Dockerfile stage "+dockerfileBuild.Target+"\n")
	}
	if shadowed := shadowedBuildArgs(dockerfileBuild, publicURLs); len(shadowed) > 0 {
		b.emitBuildLog(ctx, build.ID, "build arguments "+strings.Join(shadowed, ", ")+" are also public build URLs; the reviewed URLs are used\n")
	}
	var buildSecrets []SealedBuildSecret
	if dockerfileBuild != nil {
		var secretsErr error
		buildSecrets, secretsErr = loadBuildSecrets(ctx, b.store, app, dep, buildSecretRefs(dockerfileBuild))
		if secretsErr != nil {
			var missing *buildSecretsMissing
			if errors.As(secretsErr, &missing) {
				b.markBuildSecretsMissing(ctx, build, missing, buildStart)
				return BuildResult{}, secretsErr
			}
			class := state.FailureInfra
			if errors.Is(secretsErr, errBuildSecretMissing) {
				class = state.FailureUserError
			}
			b.markFailed(ctx, build, class, secretsErr.Error(), buildStart)
			return BuildResult{}, secretsErr
		}
		if len(dockerfileBuild.Secrets) > 0 {
			// Names only; vmmd opens the values into the builder VM.
			b.emitBuildLog(ctx, build.ID, fmt.Sprintf("mounting %d build secrets\n", len(dockerfileBuild.Secrets)))
		}
		if len(dockerfileBuild.SSH) > 0 {
			b.emitBuildLog(ctx, build.ID, fmt.Sprintf("forwarding %d SSH keys\n", len(dockerfileBuild.SSH)))
		}
	}
	// ADR-20261026091500: a Dockerfile build pulls its base images with the
	// app's registry credentials, so it can build FROM a private image.
	var registryCreds []SealedRegistryCredential
	if fw == FrameworkDocker {
		var skippedECR []string
		var credsErr error
		registryCreds, skippedECR, credsErr = loadBuildRegistryCredentials(ctx, b.store, app)
		if credsErr != nil {
			b.markFailed(ctx, build, state.FailureInfra, credsErr.Error(), buildStart)
			return BuildResult{}, credsErr
		}
		b.emitRegistryCredentialLog(ctx, build.ID, registryCreds, skippedECR)
	}
	recipe := BuildCacheRecipe{
		BuildDependencyDigest: buildDependencyDigest,
		PublicBuildURLs:       publicURLs,
		DockerfileBuild:       dockerfileBuild,
		GoCommand:             goCommand,
		FunctionImage:         functionImage,
		SourceSHA256:          srcHash, SourceRoot: dep.SourceRoot,
		DockerfilePath: dockerfilePath,
		Framework:      fw, Plan: acct.Plan, RuntimeBaseRef: runtimeBaseRef,
		Function:        app.Type == state.AppTypeFunction,
		DevWatchCommand: watch.Command,
		DevWatchHost:    watch.Host,
		AccountID:       app.AccountID,
	}
	recipe.LayerCompression = b.cfg.LayerCompression
	recipe.BuildSecretScope = buildSecretScope(app.AccountID, app.ID, dep.Scope, buildSecrets)
	recipe.RegistryAuthScope = registryAuthScope(app.ID, registryCreds)
	reuseScope, reuseOptedIn := gitOpsReuseScope(app, dep)
	recipe.GitOpsReuseScope = reuseScope
	if sourceMaps != nil {
		recipe.IssueSourceMapsDirectory = sourceMaps.Directory
	}
	recipe.IssueBrowserSourceMaps = browserMaps != nil
	buildEnvironment, cacheAvailable := b.resolveBuildEnvironment()
	bypassBuildCache := dep.BypassesBuildCache()
	if bypassBuildCache || reuseOptedIn && (reuseScope == "" || b.buildPublisher == nil) {
		cacheAvailable = false
	}
	if cacheAvailable {
		recipe.BuilderBaseIdentity = buildEnvironment.BuilderBaseIdentity
		recipe.TargetPlatform = buildEnvironment.TargetPlatform
	}
	cacheKeySHA256, cacheKeyErr := recipe.KeySHA256()
	if cacheKeyErr != nil {
		cacheKeySHA256 = ""
	}
	cached, cacheOutcome, cacheHit := b.lookupCurrentCacheEntry(recipe, buildEnvironment, cacheAvailable, dep.ID)
	if cacheHit && reuseOptedIn {
		trusted, ok := b.trustedGitOpsCacheEntry(ctx, app, dep, recipe, buildEnvironment, cached)
		if !ok || !b.buildEnvironmentStillCurrent(buildEnvironment) {
			b.cache.ReleaseLease(cached.Path)
			cached, cacheOutcome, cacheHit = CacheEntry{}, cacheOutcomeInvalidated, false
			b.emitBuildLog(ctx, build.ID, "[gitops] unchanged build reuse unavailable: origin is not a current same-app signed retained producer with matching inputs; building afresh\n")
		} else {
			cached.Toolchain = trusted
		}
	}
	if bypassBuildCache {
		if err := b.recordBuildCacheBypass(ctx, build); err != nil {
			b.markFailed(ctx, build, state.FailureInfra, "could not record clean build", buildStart)
			return BuildResult{}, err
		}
		cacheOutcome = api.BuildCacheBypassed
	} else {
		b.observeCacheOutcome(ctx, build.ID, cacheOutcome, cacheKeySHA256)
	}
	if cacheHit {
		if b.stopIfBuildCancelled(ctx, build) {
			b.cache.ReleaseLease(cached.Path)
			return BuildResult{}, nil
		}
		// Cache hit is one of the two real "build started" sites
		// (the other is the spawn path below). Observe the
		// queue-wait here so a no-slot requeue on a sibling row
		// does not inflate the histogram with sub-second noise
		// (PR-B review finding M-3).
		b.ops.ObserveBuildQueueWait(time.Since(build.EnqueuedAt))
		buildStart = time.Now()
		if reuseOptedIn {
			b.emitBuildLog(ctx, build.ID, fmt.Sprintf("[gitops] unchanged isolated context and recipe verified; reusing signed origin deployment %s build %s; target qualification remains required\n", cached.Toolchain.OriginDeploymentID, cached.Toolchain.OriginBuildID))
		}
		b.emitBuildLog(ctx, build.ID, "build started (cache hit)\n")
		b.openImageBuildStage(ctx, dep.ID, build, buildStart)
		b.emitBuildLog(ctx, build.ID, fmt.Sprintf("[build] cache hit (sha256:%s) — skipping vm spawn\n", cacheKeySHA256))
		completed, completeErr := b.completeBuild(ctx, build, dep, app, acct, srcHash, ver,
			BuildResult{BuildID: build.ID, LayerPath: cached.Path, LayerBytes: cached.Bytes, CacheHit: true,
				BuildkitVer: cached.Toolchain.BuildkitVer, RailpackVer: cached.Toolchain.RailpackVer,
				BuilderBaseDigest: buildEnvironment.BaseDigest, RuntimeBaseRef: runtimeBaseRef, Runtime: runtimeName,
				DevPatch:        cached.Toolchain.DevPatch,
				IssueSourceMaps: cached.Toolchain.IssueSourceMaps, IssueSourceMapsImageSHA256: cached.Toolchain.IssueSourceMapsImageSHA256}, buildStart)
		if completeErr != nil || completed.BuildID == "" {
			b.cache.ReleaseLease(cached.Path)
		}
		if completeErr == nil && completed.BuildID != "" && browserMaps != nil {
			b.copyBuildBrowserMaps(ctx, build, app, cached.Toolchain.OriginDeploymentID)
		}
		if completeErr == nil && completed.BuildID != "" && reuseOptedIn && b.buildEnvironmentStillCurrent(buildEnvironment) {
			// Keep the verified origin. After its own signed completion this
			// target becomes the fallback origin, used only once the current
			// one stops being a live signed producer; a target that never
			// goes live therefore cannot stall reuse. Bytes are unchanged, so
			// only the metadata is rewritten.
			metadata := cached.Toolchain
			metadata.NextOriginDeploymentID, metadata.NextOriginBuildID = dep.ID, build.ID
			if err := b.cache.UpdateBuildOrigins(recipe, cached.Path, metadata); err != nil {
				b.log.Warn("builderd: record GitOps cache fallback origin (continuing)", "err", err)
			}
		}
		return completed, completeErr

	}
	b.emitBuildLog(ctx, build.ID, "[build] cache "+cacheOutcome+", scheduling vm\n")
	if b.deferBehindIdenticalBuild(ctx, build, cacheAvailable && !reuseOptedIn, cacheKeySHA256) {
		return BuildResult{}, ErrCoalesced
	}

	// Slot allocation (CLAUDE.md: builds never outrank tenant wakes).
	slot, releaseSlot, acquired := b.acquireBuildSlot(ctx, build)
	if !acquired {
		// Requeue the row (NOT markFailed) so a later tick / notify
		// can re-attempt it. RequeueBuild clears started_at but
		// preserves enqueued_at so the FIFO position survives a
		// wake-surge. The build is observable as "queued" the
		// whole time — no false DeployFailed flip on the
		// deployment row. Best-effort: if the requeue itself
		// fails (Postgres restart, etc), the row is in a
		// running state with no live owner; the worker will
		// never see it again. PR-C follow-up: stuck-running
		// sweep (ADR-031).
		if err := b.requeueClaim(ctx, build, requeueNoSlot); err != nil {
			b.log.Warn("builderd: requeue on no-slot", "build", build.ID, "err", err)
		}
		b.emitBuildLog(ctx, build.ID, fmt.Sprintf("no slot (%s) — requeued\n", slot.Reason))
		return BuildResult{}, ErrNoSlot
	}
	defer releaseSlot()
	b.emitBuildLog(ctx, build.ID, builderSlotLogLine(slot.Label, time.Since(build.EnqueuedAt)))
	if b.stopIfBuildCancelled(ctx, build) {
		return BuildResult{}, nil
	}

	// Past the slot decision — this is one of the two real "build
	// started" sites (the other is the cache hit path above).
	// Observe queue-wait here so a no-slot requeue doesn't
	// double-count it (PR-B review finding M-3).
	b.ops.ObserveBuildQueueWait(time.Since(build.EnqueuedAt))
	buildStart = time.Now()
	b.emitBuildLog(ctx, build.ID, "build started\n")
	b.openImageBuildStage(ctx, dep.ID, build, buildStart)

	if b.vm == nil {
		b.markFailed(ctx, build, state.FailureInfra, "vm driver not wired (metal only)", buildStart)
		return BuildResult{}, ErrNotMetal
	}

	// Images of other services this build reads (ADR-20261209221722).
	serviceImages, removeServiceImages, serviceImagesErr := b.fetchServiceContextImages(ctx, app, dep.Scope, dockerfileBuild, buildGate, filepath.Join(defaultCacheDir(b.cfg), "service-images"))
	if serviceImagesErr != nil {
		class := state.FailureInfra
		if errors.Is(serviceImagesErr, errServiceImageUnavailable) {
			class = state.FailureUserError
		}
		b.markFailed(ctx, build, class, serviceImagesErr.Error(), buildStart)
		return BuildResult{}, serviceImagesErr
	}
	defer removeServiceImages()
	if len(serviceImages) > 0 {
		b.emitBuildLog(ctx, build.ID, fmt.Sprintf("reading the images of %d services this build names\n", len(serviceImages)))
	}
	dependencyCacheKey := dependencyCacheKeyForApp(app, fw, dep.SourceRoot, runtimeBaseRef)
	dependencyCacheSeedKey := ""
	if dependencyCacheKey != "" && len(buildSecrets) == 0 && len(registryCreds) == 0 {
		dependencyCacheSeedKey = dependencyCacheFamilyKey(app, fw, runtimeBaseRef)
	}
	vmReq := VMRequest{
		Borrowed:               slot.Label == slotLabelBorrowed,
		SliceShared:            b.sliceSharedProbe(build.ID),
		BuildDependencyDigest:  buildDependencyDigest,
		PublicBuildURLs:        publicURLs,
		DockerfileBuild:        dockerfileBuild,
		GoCommand:              goCommand,
		FunctionImage:          functionImage,
		BuildSecrets:           buildSecrets,
		RegistryCredentials:    registryCreds,
		BuildID:                build.ID,
		TenantID:               app.AccountID,
		DeploymentID:           dep.ID,
		SourcePath:             dep.SourcePath,
		ServiceContextArchives: serviceImages,
		SourceSHA256:           srcHash,
		SourceRoot:             dep.SourceRoot,
		DockerfilePath:         dockerfilePath,
		Framework:              fw,
		Runtime:                runtimeName,
		RuntimeBaseRef:         runtimeBaseRef,
		IssueSourceMaps:        sourceMaps,
		IssueBrowserSourceMaps: browserMaps,
		Function:               app.Type == state.AppTypeFunction,
		SharedRuntime:          sharedRuntime != "",
		NextStandalone:         nextStandaloneBuild(sharedRuntime, os.Getenv),
		NextDeploymentID:       nextDeploymentID(app, dep.ID),
		NodeTrace:              nodeTraceBuild(sharedRuntime, os.Getenv),
		StartCommand:           strings.TrimSpace(app.StartCommand),
		ReleaseCommand:         sharedruntime.CommandLine(dep.ReleaseCommand),
		DevWatchCommand:        watch.Command,
		DevWatchHost:           watch.Host,
		DependencyCacheKey:     dependencyCacheKey,
		DependencyCacheSeedKey: dependencyCacheSeedKey,
		BypassBuildCache:       bypassBuildCache,
		LayerCompression:       b.cfg.LayerCompression,
		BuildKitSnapshotter:    b.cfg.BuildKitSnapshotter,
		DeferCacheExport:       b.cfg.DeferCacheExport,
		LogPath:                dep.LogPath,
		RAMMB:                  api.BuildVMRAMMB,
		TimeoutSec:             b.cfg.BuildTimeoutSeconds,
		Plan:                   string(acct.Plan),
		WarmScopeKey:           builderWarmScopeKey(app.AccountID, app.ID, fw, runtimeBaseRef),
	}
	if len(buildSecrets) > 0 || len(registryCreds) > 0 {
		// A build with secrets or registry credentials never restores or
		// leaves a warm builder, so a value cannot outlive its build in a
		// snapshot (ADR-20261022185329, ADR-20261026091500). The second VM
		// of a deferred cache export gets neither, so such a build exports
		// its cache inline.
		vmReq.WarmScopeKey = ""
		vmReq.DeferCacheExport = false
	}
	if len(serviceImages) > 0 {
		// A warm restore refreshes only the source and manifest, and a
		// deferred cache export boots a second VM without the images.
		vmReq.WarmScopeKey = ""
		vmReq.DeferCacheExport = false
	}
	if bypassBuildCache {
		vmReq.DependencyCacheKey = ""
		vmReq.DependencyCacheSeedKey = ""
		vmReq.WarmScopeKey = ""
		vmReq.DeferCacheExport = false
	}
	warmVM, warmResult, warmSnapshot, warmStarted := b.prepareWarmBuilder(ctx, slot, vmReq)
	var warmCaptured WarmSnapshot
	warmCommitted := false
	if warmStarted {
		defer func() {
			if warmCommitted {
				return
			}
			if retained, ok := b.InvalidateWarmBuilder(); ok {
				// cleanupWarmSnapshot logs failures; claim teardown is best effort.
				_ = b.cleanupWarmSnapshot(ctx, warmVM, retained)
			}
			// cleanupWarmSnapshot logs failures; claim teardown is best effort.
			_ = b.cleanupWarmSnapshot(ctx, warmVM, warmCaptured)
		}()
	}
	vmReq.KeepWarm = warmStarted
	timeout := time.Duration(b.cfg.BuildTimeoutSeconds) * time.Second
	vmCtx, cancel := context.WithTimeout(ctx, timeout)

	// Phase timings: builds took minutes on production-us while the guest's
	// own build steps took seconds, and nothing recorded where the rest went
	// (Hunt 14 H14-11).
	phases := buildPhaseClock{start: time.Now()}
	var handle BuildHandle
	if warmStarted && warmResult == WarmRestoreHit {
		handle, err = warmVM.RestoreWarmBuilder(vmCtx, vmReq, warmSnapshot)
		if err != nil {
			var oomErr *builderSliceOOMError
			if !errors.As(err, &oomErr) {
				// The lifecycle found a reusable snapshot, but the transport
				// rejected it. This build takes the cold fallback path, so the
				// customer-visible restore outcome is a miss. A parent-cgroup OOM
				// is terminal: retrying immediately can cross the same fence again.
				b.observeWarmRestore(WarmRestoreMiss)
				b.log.Warn("builderd: warm restore failed; retrying cold", "build", build.ID, "err", err)
				// cleanupWarmSnapshot logs failures; the cold retry remains authoritative.
				_ = b.cleanupWarmSnapshot(ctx, warmVM, warmSnapshot)
				handle, err = b.vm.Spawn(vmCtx, vmReq)
			}
		} else {
			b.observeWarmRestore(WarmRestoreHit)
			// A successful restore has consumed the old memory/vmstate pair.
			// Keep the retained drive for the live builder, but release the old
			// snapshot objects so every warm build does not leak another pair.
			consumed := warmSnapshot
			consumed.LayerPath = ""
			if cleanupErr := b.cleanupWarmSnapshot(ctx, warmVM, consumed); cleanupErr != nil {
				b.log.Warn("builderd: consumed warm snapshot cleanup failed", "build", build.ID, "err", cleanupErr)
			}
		}
	} else {
		handle, err = b.vm.Spawn(vmCtx, vmReq)
	}
	if err != nil {
		var oomErr *builderSliceOOMError
		if errors.As(err, &oomErr) {
			b.ops.ObserveBuilderSliceOOMKills(oomErr.Delta)
			b.log.Error("builderd: parent builder slice OOM-killed build during spawn",
				"build", build.ID,
				"deployment", build.DeploymentID,
				"node", b.builderNodeID,
				"instance", handle.Instance,
				"oom_kills", oomErr.Delta)
			b.markFailedEx(ctx, build, state.FailureOOM, api.CodeBuildOOM, "", err.Error(), buildStart)
			cancel()
			return BuildResult{}, err
		}
		// A node without build disk is capacity, not a failed build: the
		// deployment waits in the queue (ADR-20261029103512).
		if errors.Is(err, ErrBuildDiskFull) {
			cancel()
			if b.requeueForBuildCapacity(ctx, build, err) {
				return BuildResult{}, nil
			}
			b.markFailed(ctx, build, state.FailureInfra, "vm spawn: "+err.Error(), buildStart)
			return BuildResult{}, err
		}
		// vmmd stopped running borrowed builders since it last said it did
		// (ADR-20261118154632): the build waits in the queue, it did not fail.
		if vmReq.Borrowed && status.Code(err) == codes.FailedPrecondition {
			cancel()
			if vm, ok := b.vm.(borrowedVM); ok {
				vm.ForgetBorrowedCapability()
			}
			if rqErr := b.requeueClaim(ctx, build, requeueNoSlot); rqErr != nil {
				b.log.Warn("builderd: requeue after vmmd refused a borrowed builder", "build", build.ID, "err", rqErr)
			}
			b.emitBuildLog(ctx, build.ID, "borrowed builder slot unavailable on this node — requeued\n")
			return BuildResult{}, ErrNoSlot
		}
		// imaged is still scanning a builder base it just replaced: the build
		// waits in the queue, it did not fail.
		if builderBaseAwaitsScan(err) && ctx.Err() == nil {
			cancel()
			if b.requeueForBaseScan(ctx, build, err) {
				return BuildResult{}, nil
			}
			b.markFailed(ctx, build, state.FailureInfra, "vm spawn: "+err.Error(), buildStart)
			return BuildResult{}, err
		}
		// vmmd went away (a release restart or a crash) as the builder VM
		// started: the build waits in the queue, it did not fail.
		if vmmdWentAway(err) && ctx.Err() == nil {
			cancel()
			if b.requeueAfterVMMInterruption(ctx, build, "spawn", err) {
				return BuildResult{}, nil
			}
			b.markFailed(ctx, build, state.FailureInfra, "vm spawn: "+err.Error(), buildStart)
			return BuildResult{}, err
		}
		// Translate a context-deadline to timeout-class; everything else is infra.
		fc := state.FailureInfra
		if errors.Is(err, context.DeadlineExceeded) {
			fc = state.FailureTimeout
		}
		b.markFailed(ctx, build, fc, "vm spawn: "+err.Error(), buildStart)
		cancel()
		return BuildResult{}, err
	}
	// Spawn only needs the build-scoped deadline while vmmd accepts the cold
	// boot. Do not carry that deadline into WaitForCompletion: Destroy must be
	// allowed to use its export headroom to collect build-done.json and the OCI
	// tarball after the in-guest build reaches its own timeout.
	cancel()
	if !b.registerActiveVM(build.ID, handle) {
		cancelCtx, cancelVM := context.WithTimeout(context.WithoutCancel(ctx), activeVMCancelTimeout)
		if cancelErr := b.vm.Cancel(cancelCtx, build.ID); cancelErr != nil {
			b.log.Warn("builderd: cancel build admitted during drain", "build", build.ID, "err", cancelErr)
		}
		cancelVM()
	}
	defer b.unregisterActiveVM(build.ID)
	phases.vmReady = time.Now()
	if handle.DependencyCacheKey != "" {
		if handle.DependencyCacheRestored {
			b.emitBuildLog(ctx, build.ID, "dependency cache restored — reusing matching install layers\n")
		} else {
			b.emitBuildLog(ctx, build.ID, "dependency cache cold — installing dependencies\n")
		}
	}

	watchCtx, stopWatch := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			current, readErr := b.store.BuildByID(watchCtx, build.ID)
			if readErr == nil && (current.Status != state.BuildRunning || !current.StartedAt.Equal(build.StartedAt)) {
				cancelCtx, cancelVM := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
				err := b.vm.Cancel(cancelCtx, build.ID)
				cancelVM()
				if err == nil {
					return
				}
				b.log.Warn("builderd: interrupt stale build", "build", build.ID, "err", err)
			}
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	stopSteps := b.followBuildSteps(ctx, build.ID, handle)
	var out BuildOutcome
	if warmStarted {
		out, warmCaptured, err = warmVM.WaitForWarmCompletion(ctx, handle)
	} else {
		out, err = b.vm.WaitForCompletion(ctx, handle)
	}
	stopSteps()
	stopWatch()
	<-watchDone
	// A borrowed slot that gave its memory back to tenants returns the build
	// to the queue at its place (ADR-20261118154632). A build that finished
	// before its VM stopped keeps its result.
	if actor, preempted := b.preemptionActor(build.ID, out); preempted && (err != nil || out.ExitCode != 0) {
		if rqErr := b.requeuePreempted(ctx, build, actor); rqErr != nil && !errors.Is(rqErr, state.ErrNotFound) {
			b.markFailed(ctx, build, state.FailureInfra, "borrowed build given back to tenants; requeue failed: "+rqErr.Error(), buildStart)
			return BuildResult{}, rqErr
		}
		return BuildResult{}, ErrPreempted
	}
	if err != nil {
		if ctx.Err() != nil {
			// Cancelling the wait context does not necessarily terminate the
			// builder VM. Ask vmmd to stop it explicitly before the active-VM
			// registration is removed, so a worker cancellation cannot strand
			// a build that Drain no longer has a chance to observe.
			cancelCtx, cancelVM := context.WithTimeout(context.WithoutCancel(ctx), activeVMCancelTimeout)
			cancelErr := b.vm.Cancel(cancelCtx, build.ID)
			cancelVM()
			if cancelErr != nil && !errors.Is(cancelErr, context.Canceled) {
				b.log.Warn("builderd: cancel build after wait context", "build", build.ID, "err", cancelErr)
			}
		} else if vmmdWentAway(err) && b.requeueAfterVMMInterruption(ctx, build, "wait", err) {
			// vmmd went away (a release restart or a crash) while the build
			// ran: the builder VM stopped with it, so the build retries.
			return BuildResult{}, nil
		}
		// Translate a context-deadline to timeout-class; everything else is infra.
		fc := state.FailureInfra
		if errors.Is(err, context.DeadlineExceeded) {
			fc = state.FailureTimeout
		}
		b.markFailed(ctx, build, fc, "vm wait: "+err.Error(), buildStart)
		return BuildResult{}, err
	}
	// The driver kept the drive of a deferred cache export: every return
	// below either exports the cache or discards the drive.
	deferredVM, cacheOwed := b.vm.(DeferredCacheVM)
	cacheOwed = cacheOwed && out.DependencyCacheDeferred
	defer func() {
		if cacheOwed {
			deferredVM.DiscardDeferredCache(handle)
		}
	}()
	phases.vmDone = time.Now()
	b.emitBuildLog(ctx, build.ID, phases.vmLine())
	if line := guestTimingsLog(out.Timings); line != "" {
		b.emitBuildLog(ctx, build.ID, line)
	}
	if out.BuildKitSeeded {
		b.emitBuildLog(ctx, build.ID, "[build] BuildKit started from this node's seed of platform images\n")
	}
	if out.WarmSnapshotError != "" {
		b.log.Warn("builderd: warm snapshot unavailable; build artifact preserved", "build", build.ID, "err", out.WarmSnapshotError)
		b.emitBuildLog(ctx, build.ID, "warm builder cache unavailable — deployment completed from the built artifact\n")
	}
	if out.BuilderSliceOOMKills > 0 {
		b.ops.ObserveBuilderSliceOOMKills(out.BuilderSliceOOMKills)
		b.log.Error("builderd: parent builder slice OOM-killed build",
			"build", build.ID,
			"deployment", build.DeploymentID,
			"node", b.builderNodeID,
			"instance", out.InstanceID,
			"oom_kills", out.BuilderSliceOOMKills)
	}
	if b.stopIfBuildCancelled(ctx, build) {
		return BuildResult{}, nil
	}
	if out.ExitCode == 0 && out.BuildDependencyDigest != buildDependencyDigest {
		err := errors.New("builder guest did not acknowledge the selected build dependencies")
		b.markFailed(ctx, build, state.FailureInfra, err.Error(), buildStart)
		return BuildResult{}, err
	}
	if out.ExitCode == 0 && out.PublicBuildURLsSHA256 != api.PublicBuildURLsSHA256(publicURLs) {
		err := fmt.Errorf("builder guest did not acknowledge the reviewed public build URLs")
		b.markFailed(ctx, build, state.FailureInfra, err.Error(), buildStart)
		return BuildResult{}, err
	}
	if out.ExitCode == 0 && out.DockerfileBuildSHA256 != dockerfileBuild.SHA256() {
		// An older builder guest ignores the options and builds the final
		// stage with default arguments; refuse that artifact.
		err := errors.New("builder guest did not acknowledge the Compose build arguments and target")
		b.markFailed(ctx, build, state.FailureInfra, err.Error(), buildStart)
		return BuildResult{}, err
	}
	if out.ExitCode == 0 && out.GoCommand != goCommand {
		// An older builder guest ignores the selection and builds the
		// module's default command; refuse that artifact.
		err := fmt.Errorf("builder guest did not acknowledge the Go command cmd/%s", goCommand)
		b.markFailed(ctx, build, state.FailureInfra, err.Error(), buildStart)
		return BuildResult{}, err
	}
	if out.ExitCode == 0 && out.FunctionImageSHA256 != functionImage.SHA256() {
		// An older builder guest ignores the image and builds on the plain
		// runtime base; refuse that artifact.
		err := errors.New("builder guest did not acknowledge the function's image")
		b.markFailed(ctx, build, state.FailureInfra, err.Error(), buildStart)
		return BuildResult{}, err
	}
	if out.DependencyCacheStoreError != "" {
		b.log.Warn("builderd: dependency cache store failed (continuing)", "build", build.ID, "err", out.DependencyCacheStoreError)
		b.emitBuildLog(ctx, build.ID, "dependency cache could not be saved — the next build may reinstall dependencies\n")
	} else if out.DependencyCacheUnchanged {
		b.emitBuildLog(ctx, build.ID, "dependencies unchanged — kept the dependency cache for the next build\n")
	} else if out.DependencyCacheStored {
		b.logSharedPlatformBytes(build, out)
		b.emitBuildLog(ctx, build.ID, "dependency cache saved for the next build\n")
	} else if cacheOwed {
		b.emitBuildLog(ctx, build.ID, "dependency cache will be saved after the image is handed off\n")
	}
	b.emitGuestBuildLog(ctx, build.ID, "[guest build output]", out.LogTail)
	if line := sharedRuntimeBuildLog(out.SharedRuntime); line != "" && out.ExitCode == 0 {
		b.emitBuildLog(ctx, build.ID, line)
	}
	if out.ExitCode != 0 {
		// Prefer the failure class the guest-init captured in build-done.json
		// (one of: "FailureUserError", "FailureInfra", "FailureOOM",
		// "FailureTimeout"). Falls back to the canonical exit-code table for
		// cases where the VM died before guest-init wrote it (kill -9, OOM at
		// guest-init, etc).
		fc := state.FailureUserError
		switch out.FailureClass {
		case "FailureUserError":
			fc = state.FailureUserError
		case "FailureInfra":
			fc = state.FailureInfra
		case "FailureOOM":
			fc = state.FailureOOM
		case "FailureTimeout":
			fc = state.FailureTimeout
		case "":
			switch {
			case out.ExitCode == 137:
				fc = state.FailureOOM
			case out.ExitCode == 124:
				fc = state.FailureTimeout
			case out.ExitCode < 0:
				// No exit status: the VM never ran, so the customer's source
				// was never evaluated. Mirrors classifyBuildFailure; see the
				// note there (#2577).
				fc = state.FailureInfra
			}
		}
		// Error-explanations cluster (spec §6.4 amendment 1): when
		// classifyBuildFailure populated a typed RFC 7807 code (the
		// BuildDone.FailureCode that guest-init stamps on the build
		// manifest), lift the whycopy prose + persist hint/why/fix
		// on the deployment row so `gregale inspect <slug> --errors`
		// surfaces the post-mortem. The legacy markFailed path stays
		// for the coarse-grained exit-code-only case (no code
		// emitted) — that's the path the `failure_class` UX copy
		// already covers; markFailedEx is the typed-code addition.
		failureCode, failurePkg := out.FailureCode, out.FailurePkg
		failureMsg := fmt.Sprintf("build exited %d", out.ExitCode)
		bareFailureMsg := failureMsg
		detail := readBuildFailure(out.LogTail)
		if fc == state.FailureUserError && failureCode == "" && platformBaseFetchFailed(out.LogTail, runtimeBaseRef) {
			// The builder could not fetch Gregale's own runtime base: the
			// customer's source never ran, so this is not their failure.
			fc = state.FailureInfra
		}
		if fc == state.FailureUserError && failureCode == "" {
			// A toolchain, build-tool or default-registry download the build
			// tooling chose failed upstream: deploying again is the fix, not
			// editing source (#6666).
			if host := upstreamFetchFailed(out.LogTail, fw == FrameworkDocker); host != "" {
				fc = state.FailureInfra
				failureMsg += ": a download from " + host + " failed upstream"
			}
		}
		if failureCode == "" && fc == state.FailureUserError {
			failureCode, failurePkg = classifyBuildOutput(out.LogTail)
		}
		if fc == state.FailureUserError && fw == FrameworkNode {
			if step := apihostingreceipt.NPMBuildFailureSummary(out.LogTail); step != "" {
				failureMsg += ": " + step
			}
		}
		if fc == state.FailureUserError && failureMsg == bareFailureMsg {
			// Name the failed step and what it printed: "build exited 1"
			// alone sent customers to a build log a push deploy never shows.
			if why := detail.message(); why != "" {
				failureMsg += ": " + why
			}
		}
		b.markBuildExitFailed(ctx, build, fc, failureCode, failurePkg, failureMsg, detail, buildStart)
		return BuildResult{}, fmt.Errorf("builderd: vm exit %d", out.ExitCode)
	}

	// Enforce AppLayerMaxMB before stamping the rootfs or populating the
	// cache (spec §4.5: 256 / 512 / 1024 / 2048 MB per plan). Without this
	// gate a customer could pay for Hobby but ship a 2 GB app layer that
	// would silently bloat the per-VM memory.overhead accounting on the
	// next cold boot. Use the produced tarball's on-disk size — that's
	// the truth we'll snapshot, not LogTailBytes (which only counts the
	// in-VM build log tail).
	artifactBytes, statErr := statBuildArtifact(out.OCIImage)
	if statErr != nil {
		b.markFailed(ctx, build, state.FailureInfra, "validate produced layer: "+statErr.Error(), buildStart)
		return BuildResult{}, statErr
	}
	if msg := artifactOverPlanCap(lim, artifactBytes, sharedRuntime); msg != "" {
		b.markFailed(ctx, build, state.FailureUserError, msg, buildStart)
		return BuildResult{}, errors.New("builderd: " + msg)
	}
	if b.stopIfBuildCancelled(ctx, build) {
		return BuildResult{}, nil
	}
	if warmStarted {
		if warmCaptured.StorageKey == "" || warmCaptured.LayerPath == "" || warmCaptured.ScopeKey != vmReq.WarmScopeKey {
			b.log.Warn("builderd: warm capture missing or mismatched scope; discarding", "build", build.ID)
		} else if err := b.CompleteWarmBuilder(time.Now(), warmCaptured); err != nil {
			b.log.Warn("builderd: warm capture could not be retained", "build", build.ID, "err", err)
		} else {
			warmCommitted = true
		}
	}

	buildResult := BuildResult{BuildID: build.ID, LayerPath: out.OCIImage, LayerBytes: artifactBytes,
		BuildkitVer: out.BuildkitVer, RailpackVer: out.RailpackVer,
		BuilderBaseDigest: buildEnvironment.BaseDigest, RuntimeBaseRef: runtimeBaseRef, Runtime: runtimeName,
		DevPatch: out.DevPatch}
	if sourceMaps != nil {
		set, digest, mapsErr := readBuildIssueSourceMaps(out.OCIImage, vmReq)
		if mapsErr != nil {
			b.markFailed(ctx, build, state.FailureInfra, "source-map build handoff: "+mapsErr.Error(), buildStart)
			return BuildResult{}, mapsErr
		}
		buildResult.IssueSourceMaps, buildResult.IssueSourceMapsImageSHA256 = &set.Request, digest
	}
	var browserMapSet buildBrowserMaps
	if browserMaps != nil {
		// Read now: imaging may remove the export once the build succeeds.
		browserMapSet = readBuildBrowserMaps(out.OCIImage, vmReq)
	}
	phases.published = time.Now()
	result, err := b.completeBuild(ctx, build, dep, app, acct, srcHash, ver, buildResult, buildStart)
	if err != nil || result.BuildID == "" {
		return result, err
	}
	if browserMaps != nil {
		b.publishBuildBrowserMaps(ctx, build, app, browserMapSet)
	}
	phases.completed = time.Now()
	b.log.Info("builderd: build phases", append(append([]any{"build", build.ID, "deployment", build.DeploymentID, "buildkit_seeded", out.BuildKitSeeded}, phases.attrs()...), guestTimingAttrs(out.Timings)...)...)
	// Only cache a successfully committed build produced by the same builder
	// environment observed before VM launch. A concurrent base restage leaves
	// the successful deployment intact but deliberately skips cache publication.
	if cacheAvailable && b.buildEnvironmentStillCurrent(buildEnvironment) {
		if err := b.cache.StoreBuildWithToolchain(recipe, out.OCIImage, artifactBytes, CacheToolchain{
			OriginDeploymentID: dep.ID, OriginBuildID: build.ID,
			BuildkitVer:                result.BuildkitVer,
			RailpackVer:                result.RailpackVer,
			DevPatch:                   result.DevPatch,
			IssueSourceMaps:            result.IssueSourceMaps,
			IssueSourceMapsDigest:      buildIssueSourceMapMetadata(result.IssueSourceMaps),
			IssueSourceMapsImageSHA256: result.IssueSourceMapsImageSHA256,
		}); err != nil {
			b.log.Warn("builderd: cache store failed (continuing)", "err", err)
		}
	}
	if cacheOwed {
		cacheOwed = false
		b.exportDeferredCache(ctx, deferredVM, build, handle)
	}
	return result, nil

}

// exportDeferredCache runs a build's deferred dependency-cache export after
// its image was handed to imaged (ADR-20261029171525). The builder slot stays
// held, so the export never shares the builder with the next build. A failure
// costs only the next build's cache.
func (b *Builderd) exportDeferredCache(ctx context.Context, vm DeferredCacheVM, build state.Build, handle BuildHandle) {
	key := build.ID + DeferredCacheInstanceSuffix
	if !b.registerActiveVM(key, handle) {
		vm.DiscardDeferredCache(handle)
		return
	}
	defer b.unregisterActiveVM(key)
	start := time.Now()
	out, err := vm.ExportDeferredCache(ctx, handle)
	if err != nil && ctx.Err() != nil {
		// As after a build's own wait: stop the VM before Drain loses sight
		// of it.
		cancelCtx, cancelVM := context.WithTimeout(context.WithoutCancel(ctx), activeVMCancelTimeout)
		if cancelErr := b.vm.Cancel(cancelCtx, key); cancelErr != nil && !errors.Is(cancelErr, context.Canceled) {
			b.log.Warn("builderd: cancel deferred cache export", "build", build.ID, "err", cancelErr)
		}
		cancelVM()
	}
	if err != nil {
		b.log.Warn("builderd: deferred dependency cache export failed (continuing)", "build", build.ID,
			"deployment", build.DeploymentID, "duration_ms", time.Since(start).Milliseconds(), "err", err)
		// The run's output can carry the customer's build commands, so it
		// goes to the deployment's build log, as a failed build's does, and
		// never to the operator log.
		b.emitBuildLog(ctx, build.ID, "dependency cache could not be saved — the next build may reinstall dependencies\n")
		b.emitGuestBuildLog(ctx, build.ID, "[dependency cache export output]", out.LogTail)
		return
	}
	b.log.Info("builderd: deferred dependency cache saved", "build", build.ID,
		"deployment", build.DeploymentID, "duration_ms", time.Since(start).Milliseconds())
	b.logSharedPlatformBytes(build, out)
	b.emitBuildLog(ctx, build.ID, "dependency cache saved for the next build\n")
}

func (b *Builderd) resolveBuildEnvironment() (BuildEnvironment, bool) {
	environment, err := currentBuildEnvironment(b.vm)
	if err != nil {
		b.log.Warn("builderd: build cache unavailable; builder environment identity is not current", "err", err)
		return BuildEnvironment{}, false
	}
	return environment, true
}

func (b *Builderd) buildEnvironmentStillCurrent(want BuildEnvironment) bool {
	have, err := currentBuildEnvironment(b.vm)
	if err != nil {
		b.log.Warn("builderd: build cache skipped; builder environment identity is unavailable", "err", err)
		return false
	}
	if have != want {
		b.log.Warn("builderd: build cache skipped; builder environment changed",
			"before", want.BuilderBaseIdentity, "after", have.BuilderBaseIdentity,
			"before_platform", want.TargetPlatform, "after_platform", have.TargetPlatform)
		return false
	}
	return true
}

func (b *Builderd) lookupCurrentCacheEntry(recipe BuildCacheRecipe, environment BuildEnvironment, available bool, deploymentID string) (CacheEntry, string, bool) {
	if !available {
		return CacheEntry{}, cacheOutcomeMiss, false
	}
	outcome := b.cache.ClassifyBuild(recipe)
	cached, ok, err := b.cache.LeaseBuild(recipe, deploymentID)
	if err != nil {
		b.log.Warn("builderd: build cache lease failed; rebuilding", "deployment", deploymentID, "err", err)
		return CacheEntry{}, cacheOutcomeMiss, false
	}
	if !ok {
		return CacheEntry{}, outcome, false
	}
	if recipe.IssueSourceMapsDirectory != "" && !validCachedIssueSourceMaps(cached, recipe.IssueSourceMapsDirectory) {
		b.cache.ReleaseLease(cached.Path)
		return CacheEntry{}, cacheOutcomeInvalidated, false
	}
	if recipe.IssueSourceMapsDirectory == "" {
		cached.Toolchain.IssueSourceMaps = nil
		cached.Toolchain.IssueSourceMapsImageSHA256 = ""
	}
	if !b.buildEnvironmentStillCurrent(environment) {
		b.cache.ReleaseLease(cached.Path)
		return CacheEntry{}, cacheOutcomeInvalidated, false
	}
	return cached, cacheOutcomeHit, true
}

type buildCacheOutcomeWriter interface {
	SetBuildCacheOutcome(context.Context, string, string, string) error
}

// deferBehindIdenticalBuild requeues build to wait for an identical build (the
// same cache key) that an earlier claim is building, so the image is built
// once and this build takes the cache hit (ADR-20261102100000). Services of a
// project that share a build context, such as web, worker and beat on
// `build: .`, otherwise build the same image side by side and hold builder
// slots other services wait for. It waits only for a build claimed earlier,
// so two identical builds never wait for each other, and whenever it cannot
// tell it reports false and the build proceeds as before. A claim that is no
// longer current (cancelled, or taken over) stops here.
func (b *Builderd) deferBehindIdenticalBuild(ctx context.Context, build state.Build, cacheable bool, keySHA256 string) bool {
	store, ok := b.store.(state.BuildCoalescingStore)
	if !ok || !cacheable || keySHA256 == "" {
		return false
	}
	producer, err := store.RunningIdenticalBuild(ctx, build, keySHA256)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			b.log.Warn("builderd: look up an identical running build (building anyway)", "build", build.ID, "err", err)
		}
		return false
	}
	err = store.DeferBuildBehind(ctx, build, producer)
	b.pipeline.observeRequeue(ctx, requeueIdenticalBuild, err)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return true
	case err != nil:
		b.log.Warn("builderd: defer behind an identical build (building anyway)", "build", build.ID, "producer", producer, "err", err)
		return false
	}
	b.emitBuildLog(ctx, build.ID, fmt.Sprintf("[build] build %s is already building this image; waiting to reuse its result\n", producer))
	return true
}

func (b *Builderd) recordBuildCacheBypass(ctx context.Context, build state.Build) error {
	writer, ok := b.store.(buildCacheOutcomeWriter)
	if !ok {
		return errors.New("builderd: clean rebuild requires cache outcome storage")
	}
	return writer.SetBuildCacheOutcome(ctx, build.ID, api.BuildCacheBypassed, "")
}

// observeCacheOutcome persists the decision before the terminal build write
// and increments the closed-set metric. Both are best-effort so a telemetry
// failure cannot turn a valid build into a failed deployment.
func (b *Builderd) observeCacheOutcome(ctx context.Context, buildID, outcome, keySHA256 string) {
	if outcome != cacheOutcomeHit && outcome != cacheOutcomeMiss && outcome != cacheOutcomeInvalidated {
		outcome = cacheOutcomeMiss
	}
	b.ops.ObserveBuildCacheOutcome(outcome)
	if writer, ok := b.store.(buildCacheOutcomeWriter); ok {
		if err := writer.SetBuildCacheOutcome(ctx, buildID, outcome, keySHA256); err != nil && !errors.Is(err, state.ErrNotFound) {
			b.log.Warn("builderd: persist cache outcome", "build", buildID, "outcome", outcome, "err", err)
		}
	}
}

// snapshotBootPayload identifies the compute node that produced the local
// OCI export. snapshot_boot is a fleet-wide PostgreSQL notification, but the
// rootfs_path it carries indirectly is node-local until imaged publishes the
// app layer. Including the builder identity lets each imaged daemon discard
// work owned by a sibling node instead of opening a path it cannot see.
//
// An empty builderNodeID preserves the single-box/test shape and omits the
// optional field for backwards compatibility with existing fixtures.
func (b *Builderd) snapshotBootPayload(appID, deploymentID string) string {
	payload := fmt.Sprintf(`{"app_id":"%s","deployment_id":"%s"}`, appID, deploymentID)
	if b.builderNodeID == "" {
		return payload
	}
	return fmt.Sprintf(`{"app_id":"%s","deployment_id":"%s","node_id":"%s"}`,
		appID, deploymentID, b.builderNodeID)
}

// observeSucceeded records best-effort telemetry after CompleteBuild commits.
func (b *Builderd) observeSucceeded(ctx context.Context, buildID, code string, buildStart time.Time) {
	b.ops.ObserveBuildCount(code)
	b.ops.ObserveBuildDuration(code, time.Since(buildStart))
	b.recordBuilderUsage(ctx, buildID, buildStart, string(state.BuildSucceeded))
	b.emitBuildSucceeded(ctx, buildID, time.Since(buildStart))
}

// emitBuildSucceeded writes the wake.build_succeeded row. Extracted
// from observeSucceeded so the lookup logic stays clear of the build
// row's UpdateBuildStatus / recordBuilderUsage bookkeeping. The
// function is best-effort: every failure path is logged and
// counter'd; we never panic and never roll back the build row.
func (b *Builderd) emitBuildSucceeded(ctx context.Context, buildID string, duration time.Duration) {
	if b.events == nil {
		return
	}
	build, err := b.store.BuildByID(ctx, buildID)
	if err != nil {
		b.log.Warn("builderd: emit build_succeeded lookup", "build", buildID, "err", err)
		return
	}
	dep, err := b.store.DeploymentByID(ctx, build.DeploymentID)
	if err != nil {
		b.log.Warn("builderd: emit build_succeeded deployment lookup", "build", buildID, "err", err)
		return
	}
	b.events.Emit(ctx, events.BuildSucceeded{
		EmitAt:       time.Now().UTC(),
		AppID:        dep.AppID,
		DeploymentID: build.DeploymentID,
		ImageDigest:  dep.ImageDigest,
		DurationMs:   duration.Milliseconds(),
	})
}

// markFailed updates the build row with a failure_class + error and finished=true,
// and flips the owning deployment to DeployFailed so the dashboard reflects
// reality (instead of leaving it stuck in DeployBuilding forever).
// The empty-string fc guard in pkg/state means a non-empty fc must be passed.
// Also observes build_duration_seconds with outcome="failed".
//
// The deployment row also gets the failure class's code and guidance. Before,
// only markFailedEx's classified failures carried one; every other failed
// source deployment showed a bare message such as "build exited 1" or a
// daemon error with no hint (ADR-20261029103512).
func (b *Builderd) markFailed(ctx context.Context, claim state.Build, fc state.FailureClass, msg string, buildStart time.Time) bool {
	if !b.failBuild(ctx, claim, fc, msg, buildStart) {
		return false
	}
	b.explainBuildFailure(ctx, claim, buildFailureCode(fc), "", msg)
	return true
}

// buildFailureCode is the deployment error code for a failure class.
func buildFailureCode(fc state.FailureClass) string {
	switch fc {
	case state.FailureOOM:
		return api.CodeStageImageBuildOOM
	case state.FailureTimeout:
		return api.CodeStageImageBuildTimeout
	case state.FailureUserError:
		return api.CodeBuildFailed
	default:
		return api.CodeBuildInfrastructure
	}
}

// failBuild is the build-row, metrics, metering and event path shared by
// markFailed and markFailedEx.
func (b *Builderd) failBuild(ctx context.Context, claim state.Build, fc state.FailureClass, msg string, buildStart time.Time) bool {
	if ctx.Err() != nil {
		return false
	}
	depID, buildID := claim.DeploymentID, claim.ID
	if err := retryStateMutation(ctx, func() error {
		return b.store.FailBuild(ctx, claim, fc, msg)
	}); err != nil {
		b.log.Warn("builderd: mark failed", "build", buildID, "err", err)
		return false
	}

	// ops_total{op="build",code=<fc>} — the §12 build-success ratio counts
	// everything except code="user_error" as a success (ADR-030).
	b.ops.ObserveBuildCount(string(fc))
	b.ops.ObserveBuildDuration("failed", time.Since(buildStart))
	b.log.Warn("builderd: build failed", "build", buildID, "deployment", depID, "failure_class", fc, "msg", msg)
	line := "FAILED: " + msg + "\n"
	if claim.Kind == state.DeploymentKindPreview {
		// The preview failure transaction already persisted this line.
		b.mirrorBuildLog(ctx, buildID, line)
	} else {
		b.emitBuildLog(ctx, buildID, line)
	}
	// ADR-117 §3: stamp the active stage as failed so the SSE
	// `event: stage` consumer on /v1/deployments/{id}/logs emits
	// `status:"failed"` for the row that was in flight when the
	// build blew up. MarkDeploymentStageFailed (PR-A review fix)
	// moves the active stage into history with the failed stamp
	// rather than overwriting `history[len-1]` (which would have
	// been the previously-closed stage, not the one in flight).
	// Best-effort: stage stamps never roll back the deployment
	// status flip above. The deployment lookup matches the one
	// in emitBuildSucceeded (line 619) so we don't have a second
	// store reader.
	// ErrNotFound means no stage was in flight (the build failed after its
	// last stage closed, e.g. during artifact export): nothing to stamp.
	if _, serr := b.store.MarkDeploymentStageFailed(ctx, depID, time.Now(), msg); serr != nil && !errors.Is(serr, state.ErrNotFound) {
		b.log.Warn("builderd: stamp failed stage", "deployment", depID, "err", serr)
	}
	// ADR-048 §4: builder-time metering on terminal build
	// events, success or failure — the box burned cycles
	// either way. The AppendBuilderUsage call is idempotent on
	// (build_id) so a redelivered webhook / meterd restart /
	// sweeper re-flip is a no-op.
	b.recordBuilderUsage(ctx, buildID, buildStart, string(state.BuildFailed))
	// issue #517 / PR-C / ADR-064 — emit wake.build_failed on
	// the events table. The build row is already stamped
	// failed + the deployment is already flipped to
	// DeployFailed; the timeline gets the typed counterpart
	// alongside the legacy audit row. Best-effort: failures
	// are logged + counter'd, never rolled back.
	b.emitBuildFailed(ctx, buildID, string(fc), msg)
	return true
}

// markFailedEx is the error-explanations cluster (spec §6.4 amendment 1)
// counterpart of markFailed. It carries the typed RFC 7807 code that
// classifyBuildFailure lifted from build-done.json (one of
// app_arch_mismatch / dep_install_failed) plus the package manager
// discriminator for dep_install_failed (npm / pip / go / cargo). The
// whycopy catalog is consulted for hint/why/fix prose and persisted
// on the deployment row via SetDeploymentFailedEx so `gregale inspect
// <slug> --errors` surfaces the customer-facing post-mortem.
//
// The call still funnels through the legacy markFailed path for the
// build-row updates (UpdateBuildStatus, UpdateDeploymentStatus,
// recordBuilderUsage, emitBuildFailed) — those are unaffected by the
// typed-code addition. The only difference is the deployment row
// gets error_code + error_hint/why/fix/relevant_logs stamped in
// place of the bare error text flip.
//
// pkg is the observed value: the package-manager discriminator for
// dep_install_failed, or the configured source root for
// build_undetected; empty for all other codes. It flows through as the
// whycopy.Observed argument so the catalog can render "npm install
// failed" vs "pip install failed" copy.
func (b *Builderd) markFailedEx(ctx context.Context, claim state.Build, fc state.FailureClass, code, pkg, msg string, buildStart time.Time) {
	// 1. Run the legacy build-row / counters / metering path unchanged
	// so all downstream observers (metrics, dashboard, build row
	// table) see the same shape as a non-typed-code failure.
	if !b.failBuild(ctx, claim, fc, msg, buildStart) {
		return
	}
	b.explainBuildFailure(ctx, claim, code, pkg, msg)
}

// markBuildExitFailed fails a build that ran and exited non-zero. code is
// empty unless the output or guest-init classified the failure; the
// deployment row also gets the failed step's output as relevant logs.
func (b *Builderd) markBuildExitFailed(ctx context.Context, claim state.Build, fc state.FailureClass, code, pkg, msg string, detail buildFailureDetail, buildStart time.Time) {
	if !b.failBuild(ctx, claim, fc, msg, buildStart) {
		return
	}
	if code == "" {
		code = buildFailureCode(fc)
	}
	b.explainBuildFailureDetail(ctx, claim, code, pkg, msg, detail)
}

// markDetectFailed fails a build whose framework detection failed. No app at
// the source root is build_undetected, with copy naming the root searched and
// the files looked for: build_failed's copy would send the customer to a
// build step that never ran. Any other detection error stays build_failed.
func (b *Builderd) markDetectFailed(ctx context.Context, claim state.Build, sourceRoot string, err error, buildStart time.Time) {
	msg := "framework detect: " + err.Error()
	if !errors.Is(err, errNoAppMarkers) {
		b.markFailed(ctx, claim, state.FailureUserError, msg, buildStart)
		return
	}
	if isArchiveRoot(sourceRoot) {
		sourceRoot = "" // the catalog's static copy names the repository root
	}
	b.markFailedEx(ctx, claim, state.FailureUserError, api.CodeBuildUndetected, sourceRoot, msg, buildStart)
}

// markBuildSecretsMissing fails a build whose mounted secrets are not set.
// It stays build_failed, with copy that names the missing secrets and where
// to set them in place of the catalog's "a build step exited non-zero".
func (b *Builderd) markBuildSecretsMissing(ctx context.Context, claim state.Build, missing *buildSecretsMissing, buildStart time.Time) {
	msg := missing.Error()
	if !b.failBuild(ctx, claim, state.FailureUserError, msg, buildStart) {
		return
	}
	hint, why, fix := missing.copy()
	b.explainBuildFailureDetail(ctx, claim, api.CodeBuildFailed, "", msg, buildFailureDetail{Hint: hint, Why: why, Fix: fix})
}

// explainBuildFailure stamps code and its whycopy prose on the failed
// deployment row.
func (b *Builderd) explainBuildFailure(ctx context.Context, claim state.Build, code, pkg, msg string) {
	b.explainBuildFailureDetail(ctx, claim, code, pkg, msg, buildFailureDetail{})
}

// explainBuildFailureDetail is explainBuildFailure with what the build's
// output showed: a proven cause replaces the generic build_failed hint and
// fix (and its why, when the cause is known before a step ran), and the
// failed step's output becomes the relevant logs.
func (b *Builderd) explainBuildFailureDetail(ctx context.Context, claim state.Build, code, pkg, msg string, detail buildFailureDetail) {
	depID, buildID := claim.DeploymentID, claim.ID
	// 2. Lift the customer-facing prose from the whycopy catalog.
	// Decorate is a no-op when the catalog has no row for the code —
	// the legacy deployment row stays with the bare error text flip.
	problem := &api.Problem{
		Code:   code,
		Status: 422,
		Title:  code,
		Detail: msg,
	}
	var observed any
	if pkg != "" {
		observed = pkg
	}
	_ = whycopy.Decorate(problem, code, observed)
	if code == api.CodeBuildFailed && detail.Hint != "" {
		problem.Hint, problem.Fix = detail.Hint, detail.Fix
		if detail.Why != "" {
			problem.Why = detail.Why
		}
	}
	// 3. Persist the prose on the deployment row. Best-effort: a
	// failure here is logged but does not block the legacy
	// markFailed counters / metering / events — the deployment row
	// will be re-synced on the next build attempt over the same row.
	if _, err := b.store.SetDeploymentFailedEx(ctx, depID, code, msg, problem.Hint, problem.Why, problem.Fix, detail.relevantLogs(time.Now())); err != nil {
		b.log.Warn("builderd: stamp deployment failed (ex)", "deployment", depID, "build", buildID, "code", code, "err", err)
	}
}

// emitBuildFailed writes the wake.build_failed row. Mirrors
// emitBuildSucceeded in lookup shape + best-effort semantics.
// The reason parameter is "<fc>: <msg>" so the timeline surfaces
// the failure class + the original builderd error in one field.
func (b *Builderd) emitBuildFailed(ctx context.Context, buildID, fc, msg string) {
	if b.events == nil {
		return
	}
	build, err := b.store.BuildByID(ctx, buildID)
	if err != nil {
		b.log.Warn("builderd: emit build_failed lookup", "build", buildID, "err", err)
		return
	}
	dep, err := b.store.DeploymentByID(ctx, build.DeploymentID)
	if err != nil {
		b.log.Warn("builderd: emit build_failed deployment lookup", "build", buildID, "err", err)
		return
	}
	b.events.Emit(ctx, events.BuildFailed{
		EmitAt:       time.Now().UTC(),
		AppID:        dep.AppID,
		DeploymentID: build.DeploymentID,
		ImageDigest:  dep.ImageDigest,
		Reason:       fc + ": " + msg,
	})
}

// recordBuilderUsage is the ADR-048 §4 helper: looks up the
// build → deployment → app → account chain and stamps one
// builder_usage row at build completion. Best-effort — a
// failure logs Warn but does NOT propagate; the build row
// stays authoritative for the dashboard. Caller has already
// stamped the build status before this helper runs.
func (b *Builderd) recordBuilderUsage(ctx context.Context, buildID string, buildStart time.Time, kind string) {
	build, err := b.store.BuildByID(ctx, buildID)
	if err != nil {
		b.log.Warn("builderd: builder-usage lookup", "build", buildID, "err", err)
		return
	}
	dep, err := b.store.DeploymentByID(ctx, build.DeploymentID)
	if err != nil {
		b.log.Warn("builderd: builder-usage deployment lookup",
			"build", buildID, "deployment", build.DeploymentID, "err", err)
		return
	}
	app, err := b.store.AppByID(ctx, dep.AppID)
	if err != nil {
		b.log.Warn("builderd: builder-usage app lookup",
			"build", buildID, "app", dep.AppID, "err", err)
		return
	}
	finishedAt := time.Now()
	seconds := int64(finishedAt.Sub(buildStart).Seconds())
	if seconds < 0 {
		// Clock skew or buildStart stamped in the future;
		// clamp to 0 so the SUM rollup never inflates with
		// a negative delta.
		seconds = 0
	}
	if err := b.store.AppendBuilderUsage(ctx, app.AccountID, app.ID, buildID, finishedAt, string(build.Kind), seconds); err != nil {
		b.log.Warn("builderd: append builder usage", "build", buildID, "err", err)
	}
}

// completeBuild commits the claim, artifact and provenance before publishing
// any success signal. imaged polls the committed records if NOTIFY is lost.
func (b *Builderd) completeBuild(ctx context.Context, build state.Build, dep state.Deployment, app state.App, acct state.Account, srcSHA, frameworkVer string, result BuildResult, buildStart time.Time) (BuildResult, error) {
	if err := b.publishBuildExport(ctx, build, dep, app, srcSHA, result); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return BuildResult{}, nil
		}
		b.markFailed(ctx, build, state.FailureInfra, "approved build publication unavailable", buildStart)
		return BuildResult{}, fmt.Errorf("builderd: approved build publication: %w", err)
	}
	// Before the build succeeds: a build that reads this image waits for
	// that, then fetches it (ADR-20261209221722).
	if err := b.exportBuildImage(ctx, app, dep, result.LayerPath); err != nil {
		class := state.FailureInfra
		if errors.Is(err, errServiceImageUnavailable) {
			class = state.FailureUserError
		}
		b.markFailed(ctx, build, class, "could not keep the built image for the services that read it: "+err.Error(), buildStart)
		return BuildResult{}, fmt.Errorf("builderd: export build image: %w", err)
	}
	prov := state.BuildProvenance{
		BuildID: build.ID, SourceSHA256: srcSHA, SourceURL: dep.SourceURL,
		CommitSHA: dep.CommitSHA, Plan: string(acct.Plan), BuilderNodeID: b.builderNodeID,
		BuildkitVer: result.BuildkitVer, RailpackVer: result.RailpackVer,
		BaseDigest: result.BuilderBaseDigest, RuntimeBaseRef: result.RuntimeBaseRef,
		StartedAt: build.StartedAt, FinishedAt: time.Now(), FrameworkVer: frameworkVer,
		DevPatch: result.DevPatch, BuildOnly: buildOnly(app, dep),
	}
	if err := retryStateMutation(ctx, func() error {
		if result.IssueSourceMaps != nil {
			st, ok := b.store.(state.BuildIssueSourceMapStore)
			if !ok {
				return errors.New("source-map build publication store unavailable")
			}
			return st.CompleteBuildWithIssueSourceMaps(ctx, build, result.LayerPath, storagekey.AppLayer(app.Slug, dep.ID), result.LayerBytes, prov,
				state.BuildIssueSourceMapPublication{AccountID: app.AccountID, AppID: app.ID, Request: *result.IssueSourceMaps})
		}
		return b.store.CompleteBuild(ctx, build, result.LayerPath, storagekey.AppLayer(app.Slug, dep.ID), result.LayerBytes, prov)
	}); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return BuildResult{}, nil
		}
		if result.IssueSourceMaps != nil && (errors.Is(err, state.ErrIssueSourceMapsConflict) || errors.Is(err, state.ErrIssueQuota) || errors.Is(err, state.ErrInvalidArgument)) {
			b.markFailed(ctx, build, state.FailureUserError, "source-map publication: "+err.Error(), buildStart)
		}
		b.ops.ObserveProvenanceWrite("error")
		return BuildResult{}, fmt.Errorf("builderd: commit build completion: %w", err)
	}
	b.ops.ObserveProvenanceWrite("ok")
	code := "ok"
	if result.CacheHit {
		code = "cache_hit"
	}
	b.observeSucceeded(ctx, build.ID, code, buildStart)
	if result.IssueSourceMaps != nil {
		b.emitBuildLog(ctx, build.ID, fmt.Sprintf("source maps ready (%d maps)\n", len(result.IssueSourceMaps.Manifest.Artifacts)))
	}
	if b.notif != nil && !prov.BuildOnly {
		if err := b.notif.Notify(ctx, db.NotifySnapshotBoot, b.snapshotBootPayload(app.ID, dep.ID)); err != nil {
			b.log.Warn("builderd: image notification failed; durable imaged poll will recover", "build", build.ID, "err", err)
		}
	}
	return result, nil
}

// requeueClaimAfterCancellation is the shutdown recovery path. Worker
// contexts are cancelled before their handlers return, so ordinary state
// mutations using that context cannot repair a claim. Re-read the row with a
// detached bounded context and only requeue when it still matches the claim
// that this process started; a terminal write or a newer claim wins.
func (b *Builderd) requeueClaimAfterCancellation(ctx context.Context, claim state.Build) {
	recoveryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), activeVMCancelTimeout)
	defer cancel()

	current, err := b.store.BuildByID(recoveryCtx, claim.ID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			b.log.Warn("builderd: inspect cancelled claim", "build", claim.ID, "err", err)
		}
		return
	}
	if current.Status != state.BuildRunning || !current.StartedAt.Equal(claim.StartedAt) {
		return
	}
	if err := b.requeueInterruptedClaim(recoveryCtx, claim, requeueCancellation); err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			b.log.Warn("builderd: requeue cancelled claim", "build", claim.ID, "err", err)
		}
		return
	}
	b.log.Info("builderd: requeued build after context cancellation", "build", claim.ID)
}

// builderInterruptedNotice tells the customer that an interrupted build was
// retried for them, so they do not redeploy.
const builderInterruptedNotice = "Gregale: The builder was interrupted. Gregale returned this build to the queue for an automatic retry. No manual redeploy is needed for this interruption.\n"

// requeueInterruptedClaim returns a claim the builder lost through no fault
// of the build to the queue, with builderInterruptedNotice in the same
// transaction, then projects the notice for current build-log readers.
func (b *Builderd) requeueInterruptedClaim(ctx context.Context, claim state.Build, reason string) error {
	var err error
	if atomicStore, ok := b.store.(state.BuildInterruptionRecoveryStore); ok {
		err = retryStateMutation(ctx, func() error {
			return atomicStore.RequeueInterruptedBuild(ctx, claim, builderInterruptedNotice)
		})
		b.pipeline.observeRequeue(ctx, reason, err)
	} else {
		// Legacy store adapters can recover the claim, but cannot publish a
		// notice without breaking the atomicity guarantee.
		err = b.requeueClaim(ctx, claim, reason)
	}
	if err != nil {
		return err
	}
	// Try projection immediately for the existing log readers. A different
	// builder can finish it during a later reaper pass if this one is stopped.
	projectBuildInterruptionNotices(ctx, b.store, claim.DeploymentID, b.log)
	return nil
}

// recoverClaimAfterLookupFailure prevents a build claimed by builderd from
// being left running merely because a parent lookup failed. A missing parent
// is terminal for this build row; a transport or database error is retried by
// returning the row to the durable queue. The deployment update is best
// effort because the deployment itself may have been deleted concurrently.
func (b *Builderd) recoverClaimAfterLookupFailure(ctx context.Context, claim state.Build, phase string, cause error) {
	message := fmt.Sprintf("%s: %v", phase, cause)
	if errors.Is(cause, state.ErrNotFound) {
		if err := retryStateMutation(ctx, func() error {
			return b.store.UpdateBuildStatus(ctx, claim.ID, state.BuildFailed, state.FailureInfra, false, true)
		}); err != nil {
			b.log.Warn("builderd: terminalize orphaned claim", "build", claim.ID, "err", err)
		}
		if err := retryStateMutation(ctx, func() error {
			return b.store.UpdateDeploymentStatus(ctx, claim.DeploymentID, state.DeployFailed, message)
		}); err != nil && !errors.Is(err, state.ErrNotFound) {
			b.log.Warn("builderd: mark orphaned deployment failed", "build", claim.ID, "deployment", claim.DeploymentID, "err", err)
		}
		return
	}
	if err := retryStateMutation(ctx, func() error {
		return b.requeueClaim(ctx, claim, requeueLookup)
	}); err != nil && !errors.Is(err, state.ErrNotFound) {
		b.log.Warn("builderd: requeue after claim lookup failure", "build", claim.ID, "phase", phase, "err", err)
	}
}

// retryStateMutation handles short database/network interruptions around
// build state transitions. CompleteBuild is idempotent under the claim fence,
// so retrying after an uncertain commit is safe: a successful first commit
// makes the retry return ErrNotFound, which callers already treat as a stale
// claim. ErrNotFound and context cancellation are state decisions, not
// transient transport failures, and are returned without a delay.
func retryStateMutation(ctx context.Context, op func() error) error {
	const attempts = 3
	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		err = op()
		if err == nil || errors.Is(err, state.ErrNotFound) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if attempt == attempts-1 {
			break
		}
		timer := time.NewTimer(time.Duration(50*(1<<attempt)) * time.Millisecond)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

// emitBuildLog persists a line in the control-plane database, mirrors it to
// the node-local bounded file, and fans out a notification for live SSE
// subscribers. The database row is the durable cross-host source of truth;
// builderd and apid do not share a filesystem in production.
func (b *Builderd) emitBuildLog(ctx context.Context, buildID, line string) {
	if build, err := b.store.BuildByID(ctx, buildID); err != nil {
		b.log.Warn("builderd: resolve durable build log", "build", buildID, "err", err)
	} else if _, err := b.store.AppendDeploymentLog(ctx, build.DeploymentID, "build", line); err != nil {
		b.log.Warn("builderd: persist build log", "build", buildID, "deployment", build.DeploymentID, "err", err)
	}
	b.mirrorBuildLog(ctx, buildID, line)
}

func (b *Builderd) mirrorBuildLog(ctx context.Context, buildID, line string) {
	if err := appendLogBounded(ctx, b.store, buildID, line, b.cfg.SourceSpoolDir, b.cfg.BuildLogMaxBytes); err != nil {
		b.log.Warn("builderd: append node-local log", "build", buildID, "err", err)
	}
	if b.notif == nil {
		return
	}
	payload := safetext.JSONObject(struct {
		Build string `json:"build"`
		Line  string `json:"line"`
	}{Build: buildID, Line: line})
	if err := b.notif.Notify(ctx, db.NotifyBuildLog, string(payload)); err != nil {
		b.log.Warn("builderd: notify log", "build", buildID, "err", err)
	}
}

// boundedGuestBuildLogTail keeps the diagnostic recovered from build-done in
// the durable customer build log while staying below PostgreSQL NOTIFY's 8 KiB
// payload ceiling after JSON escaping. The guest already bounds its source
// tail; this tighter transport cap retains the newest, usually actionable,
// Railpack or BuildKit lines.
//
// A failed guest build reports "[build]\n<buildctl/Railpack output>" followed
// by "\n[buildkitd]\n<daemon log>". Cutting the newest bytes of that whole
// string kept only buildkitd's --debug stack traces and never the customer's
// failing step (production-us hunt #9: a RUN exiting 3 showed "ot complete
// successfully: exit code: 3" and Go frames). The customer's build output gets
// the budget first; the daemon log keeps only a short tail for operators.
//
// The tail used to be cut to one NOTIFY payload (3 KiB), which lost output a
// customer printed on purpose (Kroki feedback 2026-11-17: `du` sizes printed
// mid-build were pushed out by the export lines that followed). It is now
// guestBuildLogTailMaxBytes and emitGuestBuildLog sends it in NOTIFY-sized
// chunks.
func boundedGuestBuildLogTail(raw string) string {
	const (
		maxBytes       = guestBuildLogTailMaxBytes
		daemonTail     = 512
		daemonSection  = "\n[buildkitd]\n"
		customerHeader = "[build]\n"
	)
	raw = dropBuildkitdRefLockRetries(raw)
	build, daemon, split := strings.Cut(raw, daemonSection)
	body := strings.TrimPrefix(build, customerHeader)
	if split && strings.TrimSpace(body) != "" {
		daemon = strings.TrimSpace(tailWholeLines(daemon, daemonTail))
		budget := maxBytes - len(customerHeader) - len(daemonSection) - len(daemon)
		out := customerHeader + strings.TrimSpace(tailWholeLines(body, budget))
		if daemon != "" {
			out += daemonSection + daemon
		}
		return strings.TrimSpace(out)
	}
	return strings.TrimSpace(tailWholeLines(raw, maxBytes))
}

// dropBuildkitdRefLockRetries removes BuildKit content-store retries from
// a successful or failed build log. When the image and cache exporters write
// the same layer, buildkitd logs `level=error msg="(*service).Write failed"
// ... ref layer-sha256:... locked for ...` and retries; the export still
// succeeds. Customers read those lines as build errors (Hunt 11 H11-2) and
// they used most of the 3 KiB tail.
func dropBuildkitdRefLockRetries(raw string) string {
	if !strings.Contains(raw, "(*service).Write failed") {
		return raw
	}
	lines := strings.SplitAfter(raw, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.Contains(line, "(*service).Write failed") && strings.Contains(line, " locked for ") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "")
}

// tailWholeLines is safetext.TruncateTail that also drops the partial first
// line a byte cut leaves, so the log does not open mid-message. TruncateTail
// advances to the next rune boundary (no stray U+FFFD) and subsumes the
// ToValidUTF8 pass this used to do by hand.
func tailWholeLines(s string, maxBytes int) string {
	tail := safetext.TruncateTail(s, maxBytes)
	if len(tail) < len(safetext.Clean(s)) {
		if i := strings.IndexByte(tail, '\n'); i >= 0 && i < len(tail)-1 {
			tail = tail[i+1:]
		}
	}
	return tail
}

// materializeSource preserves the package-local helper used by older tests;
// production passes account-derived bounds through materializeSourceBounded.
func (b *Builderd) materializeSource(ctx context.Context, buildID, path string) error {
	return b.materializeSourceBounded(ctx, buildID, path, 0, 0)
}

// materializeSourceBounded downloads a split-box source archive into the
// local source spool when the apid-created path is not present. A missing
// remote object is intentionally not an error here: waitForSource retries the
// remote lookup within the existing bounded source-lag policy. The stream is
// capped before it reaches disk and the final install never replaces a file
// another producer won the race to create.
func (b *Builderd) materializeSourceBounded(ctx context.Context, buildID, path string, expectedBytes, maxBytes int64) error {
	if err := validateSourcePath(path, b.cfg.SourceSpoolDir); err != nil {
		return err
	}
	if _, err := validateSourceFile(path, b.cfg.SourceSpoolDir, expectedBytes, maxBytes); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("builderd: validate source: %w", err)
	}
	if b.sourceStorage == nil {
		return nil
	}
	rc, err := b.sourceStorage.Get(ctx, "sources/"+buildID+".tar.gz")
	if err != nil {
		if storage.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("builderd: fetch source archive: %w", err)
	}
	defer func() { _ = rc.Close() }()

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("builderd: create source spool: %w", err)
	}
	if err := validateSourcePath(path, b.cfg.SourceSpoolDir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".source-download-*")
	if err != nil {
		return fmt.Errorf("builderd: create source temp: %w", err)
	}
	tmpPath := tmp.Name()
	tmpClosed := false
	defer func() {
		if !tmpClosed {
			_ = tmp.Close()
		}
		_ = os.Remove(tmpPath)
	}()
	if _, err := copySourceBounded(tmp, rc, expectedBytes, maxBytes); err != nil {
		return fmt.Errorf("builderd: download source archive: %w", err)
	}
	if err := tmp.Chmod(0o640); err != nil {
		return fmt.Errorf("builderd: chmod source archive: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("builderd: sync source archive: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("builderd: close source archive: %w", err)
	}
	tmpClosed = true
	if err := os.Link(tmpPath, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			if _, validateErr := validateSourceFile(path, b.cfg.SourceSpoolDir, expectedBytes, maxBytes); validateErr == nil {
				return nil
			} else {
				return fmt.Errorf("builderd: source target already exists: %w", validateErr)
			}
		}
		return fmt.Errorf("builderd: install source archive: %w", err)
	}
	if _, err := validateSourceFile(path, b.cfg.SourceSpoolDir, expectedBytes, maxBytes); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("builderd: validate installed source: %w", err)
	}
	return nil
}

// waitForSource preserves the package-local helper used by older tests;
// production passes account-derived bounds through waitForSourceBounded.
func (b *Builderd) waitForSource(ctx context.Context, buildID, path string, timeout time.Duration) error {
	return b.waitForSourceBounded(ctx, buildID, path, timeout, 0, 0)
}

// waitForSourceBounded blocks until the source tarball at path exists and
// passes the same path/type/size checks used during materialization or until
// the timeout expires. It is the split-box spool-sync guard: pg_notify lands
// on builderd in ~ms, while the apid→compute-node rsync of the source tarball
// needs ~1s.
func (b *Builderd) waitForSourceBounded(ctx context.Context, buildID, path string, timeout time.Duration, expectedBytes, maxBytes int64) error {
	check := func() (bool, error) {
		_, err := validateSourceFile(path, b.cfg.SourceSpoolDir, expectedBytes, maxBytes)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if present, err := check(); err != nil {
		return err
	} else if present {
		return nil
	}
	deadline := time.Now().Add(timeout)
	localPoll := time.NewTicker(100 * time.Millisecond)
	defer localPoll.Stop()
	var remotePoll *time.Ticker
	var remoteC <-chan time.Time
	if b.sourceStorage != nil {
		remotePoll = time.NewTicker(500 * time.Millisecond)
		defer remotePoll.Stop()
		remoteC = remotePoll.C
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-localPoll.C:
			if present, err := check(); err != nil {
				return err
			} else if present {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("builderd: source %s did not appear within %s", path, timeout)
			}
		case <-remoteC:
			if err := b.materializeSourceBounded(ctx, buildID, path, expectedBytes, maxBytes); err != nil {
				return err
			}
			if present, err := check(); err != nil {
				return err
			} else if present {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("builderd: source %s did not appear within %s", path, timeout)
			}
		}
	}
}

// defaultCacheDir honours Config.CacheDir; an empty value falls back to the
// canonical /var/cache/faas/builds path.
func defaultCacheDir(cfg Config) string {
	if cfg.CacheDir != "" {
		return cfg.CacheDir
	}
	return "/var/cache/faas/builds"
}

// WithValidatorBuild installs publication from the verified source archive,
// before cache lookup, VM build and deployment priming.
func (b *Builderd) WithValidatorBuild(build func(context.Context, string, string, string, string) error) *Builderd {
	b.validatorBuild = build
	return b
}
