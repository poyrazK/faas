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
	"github.com/onebox-faas/faas/pkg/objectgc"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/sourcespool"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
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
	if err != n