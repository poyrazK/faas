// Command builderd — build orchestrator + ephemeral builder microVMs (spec
// §4.5, ADR-003, ADR-005).
//
// builderd consumes `build_queued` notifications emitted by apid when a
// source tarball is uploaded, claims the build row, and runs it inside an
// ephemeral Firecracker microVM (or short-circuits via the content-addressed
// cache). The produced app-layer ext4 is stamped onto the deployment row;
// from there the existing imaged→schedd snapshot_prime handshake takes over.
//
// wiring follows the schedd/apid runDeps pattern: production uses defaultDeps,
// tests swap fields. The metal VM driver is selected at build time via the
// `metal` build tag (vm_metal.go vs vm_stub.go).
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/builderslots"
	"github.com/onebox-faas/faas/pkg/capdecl/runtimecheck"
	"github.com/onebox-faas/faas/pkg/daemonunit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/durableentity/validatorbundle"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/sourcespool"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
	"github.com/onebox-faas/faas/pkg/state/agentsetups"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/wire"

	builderdpkg "github.com/onebox-faas/faas/pkg/builderd"
)

func main() {
	wire.Daemon("builderd", run)
}

// runDeps is the DI seam for run. Production uses the defaults; tests swap
// fields to drive run without Postgres or vmmd.
type runDeps struct {
	configPath       string
	openDB           func(context.Context, string) (*pgxpool.Pool, error)
	migrate          func(context.Context, *pgxpool.Pool) error
	newDriver        func(ctx context.Context, target string, tlsCfg *tls.Config, builderBase, driveDir, exportDir string) (builderdpkg.VM, error)
	newResidentProbe func(ctx context.Context, url string) builderdpkg.ResidencyProbe
	// capCheck: DEPLOY-1 / ADR-075 capdecl gate seam (review
	// finding M2). nil → runtimecheck.MustCheckOnBoot(capsDecl,
	// log, nil) which exits on violation in production. Tests
	// inject func() error { return nil } to bypass the live
	// /proc/self/status check (the test runner doesn't carry
	// the production capset).
	capCheck func() error
}

func defaultDeps() runDeps {
	return runDeps{
		// FAAS_BUILDERD_CONFIG lets the e2e harness (and operators) point
		// at a writable per-test config in /tmp rather than the immutable
		// /etc/faas/builderd.toml on the EX44. Mirrors FAAS_SCHEDD_CONFIG,
		// FAAS_VMMD_CONFIG (cmd/schedd, cmd/vmmd).
		configPath: envOr("FAAS_BUILDERD_CONFIG", "/etc/faas/builderd.toml"),
		// OpenWithAppName tags every connection — including the
		// long-lived LISTEN one — with application_name=faas-builderd
		// so the e2e harness (and operators) can identify this daemon
		// in pg_stat_activity without grepping query text.
		openDB: func(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
			return db.OpenWithAppName(ctx, dsn, "faas-builderd")
		},
		migrate: db.MigrateUp, // F2 / ADR-124: acquires pg_advisory_lock; safe for fleet bootstrap
		// newDriver is set per build tag at link time: metal uses vmmd
		// over gRPC; non-metal uses the stub that returns ErrNotMetal.
		// The *Context form (issue #95) threads ctx + tlsCfg through to
		// wire.DialContext.
		newDriver: func(ctx context.Context, target string, tlsCfg *tls.Config, builderBase, driveDir, exportDir string) (builderdpkg.VM, error) {
			return builderdpkg.NewVMMDriverContext(ctx, target, tlsCfg, builderBase, driveDir, exportDir)
		},
		// newResidentProbe wires the 2nd-slot gate (spec §4.5, §13). The
		// default polls schedd's /metrics endpoint on cfg.ScheddMetricsURL;
		// tests can inject a fixed probe to drive slot decisions without
		// standing up schedd.
		newResidentProbe: builderdpkg.NewMetricsResident,
	}
}

// envOr returns os.Getenv(key) when set, otherwise fallback. Mirrors the
// helper in cmd/schedd/main.go and cmd/imaged/main.go.
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run(ctx context.Context, log *slog.Logger) error {
	return runWithDeps(ctx, log, defaultDeps())
}

func builderNotificationChannels() []string {
	return []string{db.NotifyBuildQueued, db.NotifyBuildChanged}
}

const (
	// The durable worker remains the recovery path, so the fast path can use a
	// small fixed queue without allowing notification volume to become process
	// memory. Two workers match a one-slot node's maximum VM build concurrency
	// while still allowing one worker to handle a cache hit or cancellation
	// promptly; a node with more reserved slots runs one per reserved slot
	// (notificationWorkers).
	buildNotificationQueueCapacity = 64
	buildNotificationWorkers       = 2
)

// notificationWorkers is the build and cancellation notification worker
// count for a node with reserved guaranteed builder slots: one per reserved
// slot, and never fewer than buildNotificationWorkers. With the durable
// worker that covers the fixed allocator's reserved slots plus its
// opportunistic one.
func notificationWorkers(reserved int) int {
	return max(buildNotificationWorkers, reserved)
}

func runWithDeps(ctx context.Context, log *slog.Logger, deps runDeps) error {
	// DEPLOY-1 / ADR-075 capdecl gate. builderd is unprivileged —
	// no Allow, no Deny. The build queue consumer, the vmmd
	// gRPC dial, the content-addressed cache read/write, and
	// the Postgres migrations all run inside the unit's
	// systemd hardening (NoNewPrivileges, ProtectSystem,
	// PrivateTmp, etc.). The ephemeral builder microVM itself
	// (firecracker + jailer) is owned by vmmd, not builderd;
	// vmmd's capsDecl is the gating authority for any cap_ the
	// VM lifecycle needs. The capCheck seam (review finding
	// M2) lets tests stub the live /proc/self/status check.
	capCheck := deps.capCheck
	if capCheck == nil {
		capCheck = func() error { return runtimecheck.MustCheckOnBoot(capsDecl, log, nil) }
	}
	if err := capCheck(); err != nil {
		return err
	}
	ops := wire.NewOpsMetrics("builderd")
	traceShutdown, traceErr := trace.InitTracerWithRegistry(ctx, "builderd", wire.Version, log, ops.Registry(), ops.MetricPrefix())
	if traceErr != nil {
		return fmt.Errorf("builderd: init tracing: %w", traceErr)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := traceShutdown(shutdownCtx); err != nil {
			log.Warn("builderd: trace shutdown failed", "err", err)
		}
	}()

	cfg, err := LoadConfig(deps.configPath)
	if err != nil {
		return err
	}
	var sourceStorage storage.StorageBackend
	if storage.IsRemoteBackendKind(os.Getenv("FAAS_STORAGE_BACKEND")) {
		sourceStorage, err = storage.BackendFromEnvContext(ctx)
		if err != nil {
			return fmt.Errorf("builderd: source storage: %w", err)
		}
		log.Info("source storage enabled", "backend", os.Getenv("FAAS_STORAGE_BACKEND"))
	}
	var environmentStorage storage.StorageBackend
	if os.Getenv("FAAS_EXECUTION_ENVIRONMENTS_ENABLED") == "1" {
		environmentStorage, err = storage.BackendFromEnvContext(ctx)
		if err != nil {
			return fmt.Errorf("builderd: Run environment storage: %w", err)
		}
	}
	// Gate-B box-role gate. builderd is a compute-only daemon —
	// it refuses to start under RoleControlPlane. The role is
	// set from TOML or FAAS_BUILDERD_ROLE at deploy time;
	// default is RoleSingleBox so single-box dev boots unmoved.
	if err := role.Require("builderd", cfg.Role, role.RoleSingleBox, role.RoleComputeOnly); err != nil {
		return err
	}
	vmmTarget := cfg.ResolveVMMTarget()
	log.Info("config",
		"vmmd_target", vmmTarget,
		"vmmd_socket", cfg.VMMDSocket)

	pool, err := deps.openDB(ctx, cfg.DBURL)
	if err != nil {
		return fmt.Errorf("builderd: open db: %w", err)
	}
	defer pool.Close()
	if err := deps.migrate(ctx, pool); err != nil {
		return err
	}

	// Issue #571 / PR-A2: builderd /readyz probe. Four signals —
	// PG ping (queued-build backlog stays reachable), vmmd RPC
	// dialable (the build-volume microVM host), and
	// cfg.BuildDriveDir and cfg.BuildExportDir writable (the overlay mount
	// source and post-build export destination).
	// Constructed after openDB so the pool is live; the vmmd
	// dial signal races alongside the driver dial below.

	// Issue #95 / ADR-025: dial vmmd through the location-transparent
	// helper. tcp/dns targets require the tls_* cluster; nil TLS on a
	// unix target keeps single-box behaviour unchanged.
	vmmTLS, err := cfg.LoadVMMTLS()
	if err != nil {
		return fmt.Errorf("builderd: load vmmd TLS: %w", err)
	}
	builderBasePath, err := resolveBuilderBasePath(cfg.BuilderBase, sourceStorage)
	if err != nil {
		return err
	}
	// Resolve the sidecar through the same backend as the base; deriving it
	// from builderBasePath is wrong whenever that path came from the OCI
	// read-through cache. Empty keeps the sibling derivation.
	builderBaseDigestPath, err := resolveBuilderBaseDigestPath(ctx, sourceStorage)
	if err != nil {
		return err
	}
	builderdProbe := buildReadinessProbeForDirs(ctx, pool, []string{cfg.BuildDriveDir, cfg.BuildExportDir}, vmmTarget, tlsReadinessDialer(vmmTLS))
	baseSig, baseStop := builderBaseReadySignal(ctx, builderBasePath, builderBaseDigestPath, runtime.GOOS+"/"+runtime.GOARCH, 5*time.Second)
	builderdProbe.RegisterSignal(baseSig, baseStop)

	driver, err := deps.newDriver(ctx, vmmTarget, vmmTLS, builderBasePath, cfg.BuildDriveDir, cfg.BuildExportDir)
	if err != nil {
		return fmt.Errorf("builderd: vmmd driver: %w", err)
	}
	// ADR-20261025114554: every builder's BuildKit daemon tries the
	// operator's Docker Hub mirrors before Docker Hub.
	mirrors, err := api.ParseDockerHubMirrors(os.Getenv(api.DockerHubMirrorsEnv))
	if err != nil {
		return fmt.Errorf("builderd: %w", err)
	}
	// ADR-20261031103801: dependency caches share platform image layers,
	// off by default.
	sharePlatformBlobs, err := builderdpkg.ParseSharedPlatformBlobs(os.Getenv(builderdpkg.SharedPlatformBlobsEnv))
	if err != nil {
		return fmt.Errorf("builderd: %w", err)
	}
	// ADR-20261030122204: a per-node BuildKit seed Railpack builds start
	// from, off by default.
	buildkitSeed, err := builderdpkg.ParseBuildKitSeed(os.Getenv(builderdpkg.BuildKitSeedEnv))
	if err != nil {
		return fmt.Errorf("builderd: %w", err)
	}
	if d, ok := driver.(*builderdpkg.VMMDriver); ok {
		d.WithBuilderBaseDigest(builderBaseDigestPath)
		d.WithDockerHubMirrors(mirrors)
		d.WithSharedPlatformBlobs(sharePlatformBlobs)
		d.WithBuildKitSeed(buildkitSeed)
		// The node artifact cache shares the build drive filesystem and keeps
		// less free than one build needs (#5709, ADR-20261027173012).
		if sourceStorage != nil {
			d.WithDriveSpaceReclaimer(func(_ context.Context, need int64) error {
				if err := storage.ReclaimFreeBytes(sourceStorage, need); err != nil {
					log.Warn("builderd: could not reclaim artifact cache space for a build drive", "need_bytes", need, "err", err)
					return err
				}
				return nil
			})
		}
	}
	// ADR-20261028084018: zstd build layers, off until this node's imaged
	// reads them.
	layerCompression, err := builderdpkg.ParseLayerZstd(os.Getenv(builderdpkg.LayerZstdEnv))
	if err != nil {
		return fmt.Errorf("builderd: %w", err)
	}
	// ADR-20261029105325: kernel overlayfs for builder BuildKit, on by default.
	buildkitSnapshotter, err := builderdpkg.ParseKernelOverlay(os.Getenv(builderdpkg.KernelOverlayEnv))
	if err != nil {
		return fmt.Errorf("builderd: %w", err)
	}
	// ADR-20261029171525: export the dependency cache after the image
	// handoff, off by default.
	deferCacheExport, err := builderdpkg.ParseDeferCacheExport(os.Getenv(builderdpkg.DeferCacheExportEnv))
	if err != nil {
		return fmt.Errorf("builderd: %w", err)
	}
	if c, ok := driver.(*builderdpkg.VMMDriver); ok {
		defer func() { _ = c.Close() }()
	}

	store := state.NewPgStore(pool, state.WithTrafficAppsDomain(cfg.GetAppsDomain(os.Getenv)))
	if sourceStorage != nil {
		// ADR-20261115180000 / ADR-20261117190000: builderd's source deletes
		// defer to the control plane like imaged's and vmmd's, and with
		// FAAS_STORAGE_ACCESS=secretd its reads go through secretd grants.
		_, closeGrants, err := nodeStoreAccess(ctx, os.Getenv, sourceStorage, store, log)
		if err != nil {
			return err
		}
		defer closeGrants()
	}
	notif := dbNotifier{pool: pool}
	resid := deps.newResidentProbe(ctx, cfg.ScheddMetricsURL)
	// Single OpsMetrics for the daemon: builderd both records build
	// telemetry on it (ObserveBuild*) and serves it at /metrics. Building
	// it once (not inline in the /metrics block) is what makes the build
	// series real rather than a throwaway (ADR-030).
	wire.BootStamps(ctx, "builderd", ops)
	wire.RegisterDefaultOps(ops)
	// ADR-190 follow-up: export this pool's live statistics so the
	// DaemonMaxConnections cap above is measurable rather than arithmetic.
	wire.RegisterPoolMetrics(ops, pool)
	builderdProbe.SetReadyObserver(func(ready bool, reason string) {
		ops.MarkReady("builderd", ready, reason)
	})
	// issue #517 / PR-C / ADR-064: thread the events Platform
	// so markSucceeded / markFailed emit
	// wake.build_succeeded / wake.build_failed on the events
	// table. nil opts out (the cmd/builderd tests still drive
	// Builderd without an events Platform). The Platform writes
	// the events row + bumps wake_phase_emitted_total.
	eventsPlatform := events.NewPlatform("builderd", store, log, ops, nil)
	cache := builderdpkg.NewCache(cfg.CacheDir).WithLeaseReferenceChecker(
		func(ctx context.Context, deploymentID, leasePath string) (bool, error) {
			dep, err := store.DeploymentByID(ctx, deploymentID)
			if errors.Is(err, state.ErrNotFound) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			return dep.RootfsPath == leasePath, nil
		},
	).WithMinFreeFraction(cfg.CacheMinFreeFraction)
	validatorArtifacts, artifactErr := validatorbundle.OpenArtifacts(os.Getenv)
	if artifactErr != nil {
		return artifactErr
	}
	b := builderdpkg.New(store, notif, driver, cache, nil, resid, builderdpkg.Config{
		CacheDir:            cfg.CacheDir,
		SourceSpoolDir:      cfg.SourceSpoolDir,
		ImageExportDir:      cfg.BuildExportDir,
		BuildLogMaxBytes:    cfg.BuildLogMaxBytes,
		MetricsAddr:         cfg.MetricsAddr,
		BuildTimeoutSeconds: cfg.BuildTimeoutSeconds,
		FairnessWindow:      cfg.FairnessWindow,
		CacheAffinityGrace:  cfg.CacheAffinityGrace,
		WarmIdle:            cfg.WarmIdle,
		DisableWarmBuilders: !cfg.WarmBuilders,
		LayerCompression:    layerCompression,
		BuildKitSnapshotter: buildkitSnapshotter,
		DeferCacheExport:    deferCacheExport,
		BuildKitSeed:        buildkitSeed,
		// ADR-038: BuilderNodeID is stamped onto every
		// build_provenance row builderd writes. Defaulted to
		// "default-local" in LoadConfig; multi-node deployments
		// override per-builder via the toml field.
		BuilderNodeID: cfg.BuilderNodeID,
	}, log).WithOpsMetrics(ops).WithPipelineMetrics(ops.Registry()).WithEvents(eventsPlatform).WithSourceStorage(sourceStorage).WithExecutionEnvironments(os.Getenv("FAAS_EXECUTION_ENVIRONMENTS_ENABLED") == "1", environmentStorage).WithComposeBuildOptions(os.Getenv("FAAS_BUILDER_COMPOSE_BUILD_OPTIONS") == "1").WithValidatorBuild(validatorArtifacts.Build)
	// ADR-20261118154632 amendment 1: the guaranteed builds this node's build
	// slice and tenant fence are sized for.
	b.WithReservedSlots(cfg.BuilderReservedSlots)
	// ADR-20261027090019 rollout step 3: build agent context images after
	// the app and Run environment queues, in the same builder slots.
	if os.Getenv("FAAS_BUILDER_AGENT_CONTEXTS") == "1" {
		contextStorage, err := storage.BackendFromEnvContext(ctx)
		if err != nil {
			return fmt.Errorf("builderd: agent context storage: %w", err)
		}
		deferred, closeGrants, err := nodeStoreAccess(ctx, os.Getenv, contextStorage, store, log)
		if err != nil {
			return fmt.Errorf("agent context storage: %w", err)
		}
		defer closeGrants()
		b.WithAgentContextImages(agentcontexts.New(pool), contextStorage, wire.ExecRunner{}, cfg.BuilderNodeID)
		if deferred {
			// The control plane deletes no context image by request; agentd
			// sweeps them (ADR-20261117190000 amendment 4).
			b.WithoutAgentContextSweep()
		}
		log.Info("builderd: agent context images enabled")
	}
	// ADR-20261231150500 §4: build the setups of hosted agents.
	if os.Getenv("FAAS_BUILDER_AGENT_SETUPS") == "1" {
		setupStorage, err := storage.BackendFromEnvContext(ctx)
		if err != nil {
			return fmt.Errorf("builderd: agent setup storage: %w", err)
		}
		// agentd sweeps the images, so it is no matter here that a node may
		// have to defer its deletes.
		_, closeGrants, err := nodeStoreAccess(ctx, os.Getenv, setupStorage, store, log)
		if err != nil {
			return fmt.Errorf("agent setup storage: %w", err)
		}
		defer closeGrants()
		b.WithAgentSetups(agentsetups.New(pool), setupStorage, wire.ExecRunner{}, cfg.BuilderNodeID)
		log.Info("builderd: agent setups enabled")
	}
	log.Info("builderd: reserved builder slots", "reserved", cfg.BuilderReservedSlots, "env", builderslots.ReservedSlotsEnv)
	publisher, err := loadBuildPublisher()
	if err != nil {
		return err
	}
	b.WithBuildPublisher(publisher)
	startReleasePauseWatcher(ctx, store, pool, b, log)
	notifCh, err := db.SubscribeWithReconnect(ctx, pool, builderNotificationChannels(), log)
	if err != nil {
		return err
	}
	// SubscribeWithReconnect owns its own cancel inside the wrapper.
	// Start the independent builder liveness signal only after all
	// database-backed startup wiring succeeds, so a failed boot cannot
	// leave a heartbeat goroutine using a pool that is about to close.
	go builderHeartbeatLoop(ctx, store, builderHeartbeatNodeName(cfg), defaultBuilderHeartbeatInterval, log)

	var httpSrv *http.Server
	if cfg.MetricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("/metrics", ops.Handler())
		// Issue #571 / PR-A2: operator-side /healthz + /readyz on
		// the metrics mux. ControlMuxLite is the canonical
		// shape — /readyz returns 503 with the failing reason
		// when the probe is degraded. Customer-facing routes
		// are on the apid mux (cmd/apid/handlers_ready.go).
		wire.ControlMuxLite(mux, builderdProbe.ReadyFunc(), builderdProbe.ReasonFunc())
		// ADR-122: apply the canonical metrics-listener shape —
		// RT/WT/IT/MHB from cfg.MetricsListener (cfg → constant
		// fallback). ReadHeaderTimeout=10s stays from before ADR-122.
		readTimeout, writeTimeout, idleTimeout, maxHeaderBytes := cfg.MetricsListener()
		httpSrv = &http.Server{
			Addr:              cfg.MetricsAddr,
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       readTimeout,
			WriteTimeout:      writeTimeout,
			IdleTimeout:       idleTimeout,
			MaxHeaderBytes:    int(maxHeaderBytes),
		}
		go func() {
			if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Error("builderd: metrics http", "err", err)
			}
		}()
		log.Info("builderd: metrics listening", "addr", cfg.MetricsAddr)
	}

	log.Info("builderd ready",
		"vmmd_target", vmmTarget,
		"builder_base_path", builderBasePath,
		"cache_dir", cfg.CacheDir,
		"poll_interval", cfg.PollInterval,
		"cache_affinity_grace", cfg.CacheAffinityGrace)

	// LISTEN/NOTIFY is the low-latency hint path, not the durable queue. Keep
	// both build processing and cancellation work bounded so a notification
	// burst cannot create an unbounded number of goroutines. Dropped build
	// notifications are recovered by workerLoop; running-build cancellation
	// teardown is also persisted for the reaper to retry.
	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()
	notificationCtx, stopNotificationWorkers := context.WithCancel(runCtx)
	defer stopNotificationWorkers()
	buildQueue := newIDWorkQueue(notificationCtx, buildNotificationQueueCapacity, notificationWorkers(cfg.BuilderReservedSlots), func(workCtx context.Context, buildID string) {
		if _, err := b.ProcessOne(workCtx, buildID); err != nil {
			if errors.Is(err, builderdpkg.ErrCoalesced) {
				log.Debug("builderd: build deferred behind an identical build", "build", buildID)
				return
			}
			if errors.Is(err, builderdpkg.ErrPreempted) {
				return
			}
			log.Warn("builderd: process", "build", buildID, "err", err)
		}
	})
	cancelQueue := newIDWorkQueue(notificationCtx, buildNotificationQueueCapacity, notificationWorkers(cfg.BuilderReservedSlots), func(workCtx context.Context, buildID string) {
		cancelBuild(workCtx, driver, ops, buildID, log)
	})
	registerIDWorkQueueMetrics(ops.Registry(), buildQueue, cancelQueue)

	// PR-B: durable worker. LISTEN/NOTIFY above is the fast path
	// (apid emits on build_queued immediately after CreateBuild); this
	// worker is the recovery net for missed notify / apid crashed
	// mid-deploy / Postgres-restart windows. It polls the queue with
	// SELECT … FOR UPDATE SKIP LOCKED via store.ClaimNextQueuedBuild
	// (the same SQL the LISTEN path eventually runs when the
	// notification reaches us, so an apid-emit + a worker-poll both
	// racing the same row is CAS-safe — one wins, the other gets
	// ErrNotFound and sleeps).
	pollInterval := cfg.PollInterval
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}

	// Stuck-running build reaper (issue #195 B1.4). Free-function
	// goroutine next to workerLoop; cadence + threshold come from
	// cfg with sensible defaults set by LoadConfig. Sweeps orphaned
	// 'running' rows that bypassed markSucceeded/markFailed (builder
	// VM crash, OOM-kill, kernel panic).
	reapInterval := cfg.StuckBuildSweepInterval
	if reapInterval <= 0 {
		reapInterval = 10 * time.Minute
	}
	reapThreshold := cfg.StuckBuildThreshold
	if reapThreshold <= 0 {
		reapThreshold = 15 * time.Minute
	}
	workerMetrics := newBuildWorkerMetrics(ops.Registry(), pollInterval, reapThreshold)
	go workerLoopWithMetrics(runCtx, b, pollInterval, log, workerMetrics)
	startElasticSlots(ctx, runCtx, cfg, store, pool, b, pollInterval, log)
	go b.RunBuildKitSeedLoop(runCtx)

	reaperMetrics := builderdpkg.NewReaperMetrics(ops.Registry(), reapInterval, reapThreshold)
	go builderdpkg.ReaperLoopWithMetrics(runCtx, store, driver, reapInterval, reapThreshold, log, reaperMetrics)

	// Build cache GC (issue #196 B2.1). Content-addressed cache at
	// cfg.CacheDir grows forever as builds accumulate; a sweep at startup
	// and then hourly enforces TTL, size cap and the free-space floor
	// (defaults: 30 days, 50 GiB, 20% free). The sweep shares the Cache
	// instance used by build workers so lookup+lease, Store and Sweep
	// cannot race over the same entry.
	gcInterval := cfg.CacheGCSweepInterval
	if gcInterval <= 0 {
		gcInterval = time.Hour
	}
	go builderdpkg.CacheGCSweepLoop(runCtx, cache, gcInterval, cfg.CacheMaxBytes, cfg.CacheMaxAge, log)

	// Completed VM exports are a separate tree from the content-addressed
	// cache. Sweep immediately at startup and then periodically, consulting the
	// durable rootfs_path handoff before taking an exclusive artifact lease.
	go builderdpkg.BuildExportSweepLoop(runCtx, store, ops, builderdpkg.BuildExportGCConfig{
		Root: cfg.BuildExportDir, MaxBytes: cfg.BuildExportMaxBytes,
		MaxAge: cfg.BuildExportMaxAge, OrphanMinAge: cfg.BuildExportOrphanMinAge,
	}, cfg.BuildExportSweepInterval, log)

	// Warm builder snapshots own both vmmd storage objects and a retained
	// local BuildKit drive. Expire them on the configured idle window even when
	// no later build arrives to observe the stale state; Drain performs the
	// final shutdown cleanup after active builds have released the slot.
	go builderdpkg.WarmBuilderSweepLoop(runCtx, b, builderdpkg.WarmBuilderSweepInterval(cfg.WarmIdle), log)

	// Split-box source retention. apid publishes sources/<build>.tar.gz
	// before it creates the durable build row, so an apid crash can leave a
	// remote object with no database owner. The sweep preserves queued and
	// running builds and removes terminal/orphaned objects after the bounded
	// retention window. Local single-box deployments have no sourceStorage,
	// so this loop is a no-op there.
	if sourceStorage != nil {
		sourceGCInterval := cfg.SourceGCSweepInterval
		if sourceGCInterval <= 0 {
			sourceGCInterval = 24 * time.Hour
		}
		sourceMaxAge := cfg.SourceMaxAge
		if sourceMaxAge <= 0 {
			sourceMaxAge = 24 * time.Hour
		}
		go builderdpkg.SourceGCSweepLoop(runCtx, sourceStorage, store, sourceGCInterval, sourceMaxAge, log)
	}
	// ADR-20261026152731: materialized source archives and build logs in the
	// local spool. On a single box this is also apid's spool; both sweepers
	// keep whatever an in-flight deployment names, so running both is safe.
	if cfg.SourceSpoolDir != "" {
		go sourcespool.Sweeper{Root: cfg.SourceSpoolDir, Layout: sourcespool.BuildSpool, Store: store,
			MaxAge: api.SourceSpoolRetention, Log: log}.Run(runCtx, api.SourceSpoolSweepInterval)
	}

	var shutdownOnce sync.Once
	shutdown := func(shutdownBase context.Context) {
		shutdownOnce.Do(func() {
			builderdProbe.Drain("builderd", log)
			// Stop queue handlers before waiting on builderd so their
			// already-cancelled work contexts can unwind and requeue claims.
			stopNotificationWorkers()
			stopRun()
			shutdownCtx, shutdownCancel := context.WithTimeout(shutdownBase, 30*time.Second)
			defer shutdownCancel()
			if err := b.Drain(shutdownCtx); err != nil {
				log.Warn("builderd: build drain incomplete", "err", err)
			}
			if err := buildQueue.WaitContext(shutdownCtx); err != nil {
				log.Warn("builderd: notification queue drain incomplete", "queue", "build", "err", err)
			}
			if err := cancelQueue.WaitContext(shutdownCtx); err != nil {
				log.Warn("builderd: notification queue drain incomplete", "queue", "cancel", "err", err)
			}
			if httpSrv != nil {
				stopCtx, stopCancel := context.WithTimeout(shutdownBase, 5*time.Second)
				if err := httpSrv.Shutdown(stopCtx); err != nil {
					log.Warn("builderd: metrics shutdown", "err", err)
				}
				stopCancel()
			}
		})
	}

	notifyStop := daemonunit.NotifyReadyWhen(ctx, builderdProbe.ReadyFunc())
	defer notifyStop()
	defer wire.StartWatchdog(ctx, wire.NewLiveness(), ops, log)()

	for {
		select {
		case <-ctx.Done():
			shutdown(context.WithoutCancel(ctx))
			return nil
		case n, ok := <-notifCh:
			if !ok {
				shutdown(context.WithoutCancel(ctx))
				return nil
			}
			if n.Channel != db.NotifyBuildQueued {
				if n.Channel == db.NotifyBuildChanged {
					var p struct {
						BuildID string `json:"build_id"`
					}
					if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
						log.Warn("builderd: bad build_changed payload", "err", err)
						continue
					}
					if p.BuildID == "" {
						log.Warn("builderd: build_changed missing build_id", "payload", n.Payload)
						continue
					}
					if !cancelQueue.Enqueue(p.BuildID) {
						log.Debug("builderd: coalesced or deferred build cancellation", "build", p.BuildID)
					}
				}
				continue
			}
			var p struct {
				Build string `json:"build"`
			}
			if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
				log.Warn("builderd: bad build_queued payload", "err", err)
				continue
			}
			if p.Build == "" {
				log.Warn("builderd: build_queued missing build id", "payload", n.Payload)
				continue
			}
			if !buildQueue.Enqueue(p.Build) {
				log.Debug("builderd: coalesced or deferred build notification", "build", p.Build)
			}
		}
	}
}

// resolveBuilderBasePath selects the local file used only for builder-toolchain
// identity checks. vmmd still receives the canonical storage key and resolves
// the actual drive through the shared StorageBackend. On split-box nodes the
// OCI backend's cache exposes a node-local path once imaged pre-staging has
// completed; using that path avoids rebuilding the cache identity from a
// legacy compatibility filename. A missing cache deliberately falls back to
// the canonical path so readiness remains false with an actionable error.
func resolveBuilderBasePath(configured string, sourceStorage storage.StorageBackend) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		configured = filepath.Join(envOr("FAAS_STORAGE_ROOT", "/srv/fc"), "base", "runner-builder-"+runtime.GOARCH+".ext4")
	}
	if sourceStorage == nil {
		return configured, nil
	}
	key := storagekey.Base("builder")
	if resolver, ok := sourceStorage.(storage.LocalPathResolver); ok {
		path, local, err := resolver.LocalPath(key)
		if err != nil {
			return "", fmt.Errorf("builderd: resolve builder base %q: %w", key, err)
		}
		if local && strings.TrimSpace(path) != "" {
			return path, nil
		}
	}
	// A split-box service must never use the pre-ADR legacy spelling. If the
	// cache is cold, the canonical path gives readiness a stable target while
	// imaged pre-stage (or a later cache fill) makes it available.
	if filepath.Base(configured) == "builder-base.ext4" {
		return filepath.Join(envOr("FAAS_STORAGE_ROOT", "/srv/fc"), "base", "runner-builder-"+runtime.GOARCH+".ext4"), nil
	}
	return configured, nil
}

// resolveBuilderBaseDigestPath resolves the base's digest sidecar through the
// SAME backend that produced the base path, rather than appending ".digest" to
// it.
//
// Appending only works when the base is a plain file in the storage root. When
// resolveBuilderBasePath returns a read-through cache path the base lives at a
// content-addressed location (/var/lib/faas/cache/<aa>/<hash>) with no sibling
// sidecar, so the derived path can never exist and every build fails with
// "stat builder base digest sidecar: no such file or directory". The sidecar is
// its own storage key, so ask storage for it the same way.
//
// Returns "" when the sidecar is not locally resolvable, which tells
// pkg/builderd to keep the sibling derivation — correct for the local backend
// and the right fallback for a cold cache, where readiness stays false with an
// actionable error until imaged pre-stage fills it.
func resolveBuilderBaseDigestPath(ctx context.Context, sourceStorage storage.StorageBackend) (string, error) {
	if sourceStorage == nil {
		return "", nil
	}
	resolver, ok := sourceStorage.(storage.LocalPathResolver)
	if !ok {
		return "", nil
	}
	key := storagekey.BaseDigest("builder")
	path, local, err := resolver.LocalPath(key)
	if err != nil {
		return "", fmt.Errorf("builderd: resolve builder base digest sidecar %q: %w", key, err)
	}
	if local && strings.TrimSpace(path) != "" {
		return path, nil
	}

	// Not in the read-through cache yet. Returning "" here sends the caller
	// back to the sibling derivation (builderBase + ".digest"), and under an
	// OCI backend the base is a content-addressed blob whose sibling can never
	// exist — so every build fails with
	//
	//   stat builder base digest sidecar:
	//   /var/lib/faas/cache/<aa>/<hash>.digest: no such file or directory
	//
	// That is issue #2577 returning by a different route: #2578 stopped
	// DERIVING the path but still gave up when the sidecar had not been pulled.
	// A node that has never staged this base (a fresh acceptance host) is
	// exactly that case, while the node the fix was written on happened to
	// have it cached.
	//
	// Pull it. The sidecar is a few hundred bytes, the cache is read-through,
	// and this runs once at builderd startup.
	cache, relKey, routeErr := storage.CacheBackendForKey(sourceStorage, key)
	if routeErr != nil {
		return "", fmt.Errorf("builderd: route builder base digest sidecar %q: %w", key, routeErr)
	}
	if cache == nil {
		return "", nil
	}
	rc, refreshErr := cache.Refresh(ctx, relKey)
	if refreshErr != nil {
		// Deliberately swallowed. imaged pre-stage may still be in flight, and
		// builderd refusing to boot over a not-yet-published sidecar would turn
		// a transient into an outage. The caller falls back to the sibling
		// derivation, readBuildEnvironment then fails on the missing file, and
		// readiness stays false with an actionable error — which is the
		// behaviour a cold node should have.
		return "", nil //nolint:nilerr // intentional: a cold sidecar is a readiness state, not a boot failure
	}
	if closeErr := rc.Close(); closeErr != nil {
		return "", fmt.Errorf("builderd: close refreshed digest sidecar %q: %w", key, closeErr)
	}

	path, local, err = resolver.LocalPath(key)
	if err != nil {
		return "", fmt.Errorf("builderd: re-resolve builder base digest sidecar %q: %w", key, err)
	}
	if local && strings.TrimSpace(path) != "" {
		return path, nil
	}
	return "", nil
}

// cancelBuild is the bounded ADR-124 build-cancel worker. The deployment row
// flip already happened inside CancelDeploymentTx; this function asks the VM
// driver to drop the in-flight VM. A cancellation error is logged; the
// transaction has already persisted a cleanup obligation that ReaperLoop can
// retry after notification loss or a daemon restart. Record the result on the
// same OpsMetrics registry that serves /metrics so cancellation failures do
// not disappear into logs only.
func cancelBuild(ctx context.Context, driver any, ops *wire.OpsMetrics, buildID string, log *slog.Logger) {
	vm, ok := driver.(builderdpkg.VM)
	if !ok || vm == nil {
		// vm is the unit-test stub (interface{} nil) — nothing to do. Keep
		// the outcome visible because a not-wired production driver means
		// the durable cleanup obligation is relying entirely on the reaper.
		ops.ObserveBuildCancelled("not_wired")
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := vm.Cancel(cctx, buildID); err != nil {
		ops.ObserveBuildCancelled("vmmd_error")
		log.Warn("builderd: build cancel", "build", buildID, "err", err)
		return
	}
	ops.ObserveBuildCancelled("ok")
}

// workerLoop is the durable build-queue worker. ProcessNext claims eligible
// queued work and executes the full pipeline. On slot denial the pipeline
// requeues before returning ErrNoSlot. A direct ErrNotFound means no eligible
// claim (empty, locked or affinity-deferred); parent lookup failures are logged
// separately. Context cancellation and drain retain their existing exit behavior.
//
// Cadence is set by the caller (FAAS_BUILDER_POLL_INTERVAL, default
// 2 s); we hand-roll time.NewTicker rather than re-using imaged's
// WithGCChannel seam because the worker is short and the seam
// doesn't pay for itself here.
func workerLoop(ctx context.Context, b *builderdpkg.Builderd, interval time.Duration, log *slog.Logger) {
	workerLoopWithMetrics(ctx, b, interval, log, nil)
}

type buildWorkerProcessor interface {
	ProcessNext(context.Context) (builderdpkg.BuildResult, error)
}

func workerLoopWithMetrics(ctx context.Context, b buildWorkerProcessor, interval time.Duration, log *slog.Logger, metrics *buildWorkerMetrics) {
	normalStop := false
	defer func() { metrics.stop(normalStop) }()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			normalStop = true
			return
		case <-t.C:
		}
		metrics.begin()
		_, err := b.ProcessNext(ctx)
		metrics.finish(err)
		if err == nil {
			continue
		}
		if errors.Is(err, builderdpkg.ErrDraining) || errors.Is(err, context.Canceled) {
			normalStop = ctx.Err() != nil || errors.Is(err, builderdpkg.ErrDraining)
			return
		}
		// Distinguish the two "nothing to do" cases at the worker's
		// eye line: no eligible claim is normal idle (claim itself
		// surfaces ErrNotFound, no build row was ever touched); a
		// vanished-row means we CAS-claimed a build row but its
		// parent deployment/app was concurrently deleted between
		// claim and load — a real anomaly worth a WARN so an
		// operator can correlate it with an apid/schedd event.
		// state.ErrNotFound matches both because ProcessNext
		// wraps the inner DeploymentByID/AppByID misses with %w.
		// No eligible claim: ErrNotFound returned unwrapped. Log
		// signature: errors.Is is true AND the err chain has no
		// "load deployment"/"load app" wrap (those are the vanished
		// row markers).
		if errors.Is(err, state.ErrNotFound) {
			switch {
			case isVanishedRowErr(err):
				log.Warn("builderd: worker tick — vanished row (deployment/app deleted mid-claim)", "err", err)
			default:
				log.Debug("builderd: worker tick — no eligible build")
			}
			continue
		}
		// ErrNoSlot is the "slot budget exhausted" state —
		// processClaimedBuild already requeued the row (preserving
		// its FIFO enqueued_at), so the worker just waits for the
		// next tick without logging warn.
		if errors.Is(err, builderdpkg.ErrNoSlot) {
			log.Debug("builderd: worker tick — no slot, row requeued")
			continue
		}
		if errors.Is(err, builderdpkg.ErrCoalesced) {
			log.Debug("builderd: worker tick — deferred behind an identical build")
			continue
		}
		// A borrowed slot gave its build back to tenants; the build is back
		// in the queue at its place (ADR-20261118154632).
		if errors.Is(err, builderdpkg.ErrPreempted) {
			continue
		}
		log.Warn("builderd: worker tick — process next", "err", err)
	}
}

// isVanishedRowErr reports whether a state.ErrNotFound matched by the
// caller came from processClaimedBuild's DeploymentByID/AppByID load
// (i.e. the build row was claimed but its parents vanished) instead
// of an empty queue. The wrap strings are stable — see
// pkg/builderd/builderd.go::processClaimedBuild. Using strings rather
// than sentinel errors keeps the original error stream readable in
// logs (the wrap is what an operator would grep for).
func isVanishedRowErr(err error) bool {
	s := err.Error()
	return strings.Contains(s, "builderd: load deployment") ||
		strings.Contains(s, "builderd: load app")
}

// dbNotifier adapts *pgxpool.Pool to builderdpkg.Notifier.
type dbNotifier struct{ pool *pgxpool.Pool }

func (d dbNotifier) Notify(ctx context.Context, channel, payload string) error {
	return db.Notify(ctx, d.pool, channel, payload)
}

// startReleasePauseWatcher follows the break-glass release pause (ADR
// 20261022140000): while it is on, builderd claims no queued build. A failed
// first read leaves builds flowing; the watcher keeps retrying.
func startReleasePauseWatcher(ctx context.Context, store *state.PgStore, pool *pgxpool.Pool, b *builderdpkg.Builderd, log *slog.Logger) {
	paused := runtimeconfig.NewBoolFlag(false)
	b.WithReleasePause(paused.Load)
	// ADR-20261204195146: developer builds prefer their owner node while
	// imaged may hand their layers off before the upload.
	devOwnerAffinity := runtimeconfig.NewBoolFlag(false)
	b.WithDeveloperOwnerAffinity(devOwnerAffinity.Load)
	watcher := runtimeconfig.New(store, pool, []string{runtimeconfig.KeyPlatformReleasePause, runtimeconfig.KeyDevLayerUploadAsync},
		func(_ context.Context, key string, value json.RawMessage, _ int64) error {
			on, err := runtimeconfig.Bool(value)
			if err != nil {
				return err
			}
			if key == runtimeconfig.KeyDevLayerUploadAsync {
				devOwnerAffinity.Store(on)
				return nil
			}
			if on != paused.Load() {
				log.Warn("builderd: break-glass release pause changed", "paused", on)
			}
			paused.Store(on)
			return nil
		}, log)
	watcher.Daemon = "builderd"
	if err := watcher.Reconcile(ctx); err != nil {
		log.Warn("builderd: initial release pause read failed; claiming builds", "err", err)
	}
	go func() {
		if err := watcher.Run(ctx); err != nil && !runtimeconfig.IsContextDone(err) {
			log.Error("builderd: release pause watcher exited", "err", err)
		}
	}()
}
