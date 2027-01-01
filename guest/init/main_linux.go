//go:build linux

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/extension"
	"github.com/onebox-faas/faas/pkg/functionlifetime"
	"github.com/onebox-faas/faas/pkg/overlaymetadata"
	"golang.org/x/sys/unix"
)

// Guest device layout (spec §4.6): the normal two-drive path uses drive0
// (vda) as the shared read-only base and drive1 (vdb) as the per-app writable
// layer. Full-rootfs artifacts also use drive1 for wire compatibility, but
// carry a trusted marker and are pivoted into directly without the shared-base
// overlay. When the roster declares sidecars, drive2+ are mounted as their own
// read-only roots below /run/faas/sidecars after the pivot.
const (
	layerMount         = "/overlay"
	newRoot            = "/overlay/merged"
	builderPATH        = "/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	railpackMiseSource = "/usr/local/lib/faas/mise/mise-2026.12.3"
	railpackMiseTarget = "/tmp/railpack/mise/mise-2026.12.3"

	// Sidecar roots are mounted read-only; /tmp is their only platform-owned
	// writable filesystem. Keep inherited sidecars bounded even when their
	// deployment omits an explicit RAM profile. Explicit sidecar RAM profiles
	// are reused as the scratch ceiling so tmpfs cannot grow beyond the
	// workload's declared memory budget.
	defaultSidecarTmpfsSizeMB = 64
	minSidecarProfileMB       = 32
	maxSidecarProfileMB       = 512
)

// bootMode is which workload branch guest-init took. decideMode is split out
// so unit tests can drive it with testing/fstest.MapFS.
type bootMode int

const (
	modeApp bootMode = iota
	modeBuild
	modeJob
	modeExecution
	modeAppTask
	modeDataRepair
	modeAgent
	modeSandbox
)

// main is guest PID 1. Any fatal error here panics the VM (panic=1 in boot args
// reboots it), which schedd observes as a failed wake.
func main() {
	if os.Getpid() != 1 && filepath.Base(os.Args[0]) == "gregale" {
		os.Exit(runSandboxCLI(os.Args[1:], os.Stdout, os.Stderr, dialSandboxCLIHost))
	}
	// PostgreSQL's archive_command and restore_command run guest-init as an
	// ordinary process (ADR-1027); only PID 1 boots.
	if os.Getpid() != 1 && len(os.Args) > 1 && os.Args[1] == "archive-wal" {
		os.Exit(runArchiveWAL(os.Args[2:]))
	}
	// A primary's replication bridge runs guest-init as the replication OS
	// user, one process per standby stream.
	if os.Getpid() != 1 && len(os.Args) == 2 && os.Args[1] == replicationBridgeCommand {
		os.Exit(runReplicationBridge())
	}
	if os.Getenv(dependencyInputsHelperEnv) == publicBuildURLsHelperValue && os.Getpid() != 1 {
		os.Exit(runPublicBuildURLs(os.Args[1:]))
	}
	if os.Getenv(dependencyInputsHelperEnv) == nextStandaloneHelperValue && os.Getpid() != 1 {
		os.Exit(runNextStandalone(os.Args[1:]))
	}
	if os.Getenv(dependencyInputsHelperEnv) == nextDeploymentHelperValue && os.Getpid() != 1 {
		os.Exit(runNextDeploymentID(os.Args[1:]))
	}
	if os.Getenv(dependencyInputsHelperEnv) == nodeTraceHelperValue && os.Getpid() != 1 {
		os.Exit(runNodeTrace(os.Args[1:]))
	}
	if os.Getenv(dependencyInputsHelperEnv) == compilerCacheHelperValue && os.Getpid() != 1 {
		os.Exit(runCompilerCache(os.Args[1:]))
	}
	if os.Getenv(dependencyInputsHelperEnv) == miseRuntimeHelperValue && os.Getpid() != 1 {
		os.Exit(runMiseRuntime(os.Args[1:]))
	}
	// A re-executed copy-out child (ADR-1037) never boots.
	if len(os.Args) > 0 && os.Args[0] == appTaskCopyOutHelperArg0 && os.Getpid() != 1 {
		os.Exit(runCopyOutHelper(os.Args[1:]))
	}
	// Nor does the helper that sets an app's Compose ulimits and execs it
	// (ADR-20261208170000).
	if len(os.Args) > 0 && os.Args[0] == appUlimitHelperArg0 && os.Getpid() != 1 {
		os.Exit(runUlimitExecHelper(os.Args[1:]))
	}
	// Nor does a debug session's helper (ADR-20261117070620).
	if len(os.Args) > 0 && os.Args[0] == appTaskDebugHelperArg0 && os.Getpid() != 1 {
		os.Exit(runAppTaskDebugHelper(os.Args[1:]))
	}
	// Nor does the builder's dependency-cache check, run by the build shell.
	if os.Getenv(dependencyInputsHelperEnv) == dependencyInputsHelperValue && os.Getpid() != 1 {
		os.Exit(runDependencyCacheInputs(railpackFrontendRef, os.Args[1:], os.Stdout))
	}
	// vmmd reads the status (0 when boot returned nil, else 1) from the
	// kernel's "Attempted to kill init! exitcode=" line.
	os.Exit(finishBoot(boot(), os.Stderr, func() { drainConsole(os.Stderr) }))
}

// drainConsole waits until the console has transmitted what guest-init wrote
// to f (tcdrain). PID 1's exit panics the kernel at once, and the panic dump
// cut guest-init's reason line short on the serial console: "guest-init: app
// [    3.600487] Kernel panic - not syncing: Attempted to kill init!" (Hunt 34
// H34-35, and the clean-exit line in the 2026-11-17 eval; see finishBoot).
// stdout and stderr are the same console, so draining one drains both. Not a
// terminal: nothing to wait for.
func drainConsole(f *os.File) {
	_ = unix.IoctlSetInt(int(f.Fd()), unix.TCSBRK, 1)
}

func boot() error {
	guestStage("boot")
	if err := mountBasics(); err != nil {
		return fmt.Errorf("mount basics: %w", err)
	}
	guestStage("mount-basics")
	// ADR-1027: a database VM's drive1 is its persistent volume, never an
	// overlay upper, so database mode is decided before overlay assembly.
	if cmdline, readErr := os.ReadFile("/proc/cmdline"); readErr == nil {
		database, major, parseErr := dbguest.ParseCmdline(string(cmdline))
		if parseErr != nil {
			_ = poweroffDatabase()
			return fmt.Errorf("database mode: %w", parseErr)
		}
		if database {
			guestStage("mode-database")
			target, restoring, targetErr := dbguest.RestoreTarget(string(cmdline))
			if targetErr == nil && restoring && !dbguest.ArchiveEnabled(string(cmdline)) {
				targetErr = errors.New("restore needs the archive relay")
			}
			if targetErr != nil {
				_ = poweroffDatabase()
				return fmt.Errorf("database restore mode: %w", targetErr)
			}
			timeline, timelineErr := dbguest.RestoreTimeline(string(cmdline))
			if timelineErr == nil && timeline != 0 && !restoring {
				timelineErr = errors.New("timeline needs a restore target")
			}
			if timelineErr != nil {
				_ = poweroffDatabase()
				return fmt.Errorf("database restore mode: %w", timelineErr)
			}
			upgradeFrom, upgradeErr := dbguest.UpgradeFrom(string(cmdline), major)
			if upgradeErr != nil {
				_ = poweroffDatabase()
				return fmt.Errorf("database upgrade mode: %w", upgradeErr)
			}
			boot := databaseBoot{major: major, archive: dbguest.ArchiveEnabled(string(cmdline)), restoreTarget: target, restoreTimeline: timeline, queryInsights: dbguest.QueryInsightsEnabled(string(cmdline)),
				restoreUntilEnd: dbguest.RestoreUntilEnd(string(cmdline)), spare: dbguest.Spare(string(cmdline)), standby: dbguest.Standby(string(cmdline)),
				promote: dbguest.Promote(string(cmdline)), upgradeFrom: upgradeFrom}
			if upgradeFrom != 0 && (boot.spare || boot.standby || restoring) {
				_ = poweroffDatabase()
				return errors.New("database mode: an upgrade boot is neither a spare, a standby nor a restore")
			}
			if boot.spare && (restoring || boot.standby) {
				_ = poweroffDatabase()
				return errors.New("database mode: a spare boots neither a restore nor a standby")
			}
			if (boot.standby && restoring) || (boot.promote && !boot.standby) {
				_ = poweroffDatabase()
				return errors.New("database mode: a standby cannot boot a restore, and only a standby promotes at boot")
			}
			return runDatabaseGuest(slog.Default(), boot)
		}
	}
	root, err := assembleOverlay()
	if err != nil {
		return fmt.Errorf("assemble overlay: %w", err)
	}
	guestStage("assemble-overlay")
	// The runtime base is unreachable after the pivot; a debug session
	// (ADR-20261117070620) needs its tools, so clone them first.
	captureAppTaskDebugTools(slog.Default())
	if err := pivotInto(root); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	guestStage("pivot")
	prepareGuestRuntime(slog.Default())
	configureTenantIPv6(slog.Default())
	if _, markerErr := fullRootfsMarkerPresent("/"); markerErr != nil {
		return fmt.Errorf("inspect full-rootfs marker after pivot: %w", markerErr)
	}
	// Mount every sidecar as its own root after pivot. This applies to both
	// optimized and full-rootfs main images: sharing the main overlay upper
	// would let one workload mutate its siblings' filesystem.
	if err := mountSidecarRoots("/"); err != nil {
		return fmt.Errorf("mount sidecar roots: %w", err)
	}
	mode, buildManifest, err := decideMode(os.DirFS("/"))
	if err != nil {
		return err
	}
	guestStage(fmt.Sprintf("mode-%d", mode))
	if mode != modeAppTask {
		releaseAppTaskDebugTools()
	}
	if mode == modeDataRepair {
		return runDataRepairGuest(slog.Default())
	}
	// Agent runs (ADR-20261027090010 §6) are one-shot like executions: one protocol
	// stream, one result, poweroff on every path.
	if mode == modeAgent {
		guestStage("before-agent-run")
		return runAgentGuest(slog.Default())
	}
	// Sandbox sessions (ADR-20261027090013 §4) serve many operations until
	// vmmd stops the VM.
	if mode == modeSandbox {
		guestStage("before-sandbox")
		return runSandboxGuest(slog.Default())
	}
	// The named volumes an app reads (ADR-20261228093500). Without them it
	// must not start: it would serve without its data.
	if mode == modeApp || mode == modeAppTask {
		if err := mountNamedVolumes(slog.Default()); err != nil {
			return err
		}
	}
	var extensionHooks *extensionLifecycle
	var afterRestore atomic.Pointer[afterRestoreRuntime]
	if mode == modeApp {
		// Extension hooks are optional observability/control callbacks. Keep
		// them outside the workload supervisor so a missing or slow extension
		// cannot change the app's boot or shutdown result.
		extensionHooks = newExtensionLifecycle(slog.Default())
		extensionHooks.emit(extension.PhaseInit)
		defer extensionHooks.emit(extension.PhaseShutdown)
	}
	// App-task and execution guests are disposable one-shot runtimes. They do
	// not start the app supervisor, health probes, telemetry, or a restart loop: the
	// dedicated listener accepts one protocol stream, returns one result, and
	// powers the VM off on every path. App tasks retain the app network and
	// scoped environment; source executions use their networkless sandbox.
	if mode == modeAppTask {
		guestStage("before-app-task")
		return runAppTaskGuest(slog.Default())
	}
	if mode == modeExecution {
		guestStage("before-execution")
		return runExecutionGuest(slog.Default())
	}
	if mode == modeApp {
		// Disk usage is an app-runtime signal. Jobs and builder VMs are
		// single-purpose artifacts whose writable space is not part of the
		// stateless app telemetry contract.
		diskCtx, diskCancel := context.WithCancel(context.Background())
		defer diskCancel()
		startDiskTelemetry(diskCtx)
		// Workload identity is served through a loopback-only metadata
		// endpoint. The proxy soft-fails on kernels without AF_VSOCK so
		// existing deployments retain their current boot contract.
		if err := startWorkloadIdentityProxy(slog.Default()); err != nil {
			slog.Default().Warn("workload identity proxy unavailable", "err", err)
		}
		// Workstream B: applications can publish tenant-scoped internal
		// events through the metadata address. The host-side vmmd receiver
		// derives account identity from the live instance before persisting
		// the event, so no bearer credential is staged in the guest.
		if err := startEventPublishProxy(slog.Default()); err != nil {
			slog.Default().Warn("event publish proxy unavailable", "err", err)
		}
		// ADR-989: managed outbound integrations (including the AI gateway)
		// through GREGALE_OUTBOUND_URL. vmmd binds the identity; no token or
		// provider key is staged in the guest.
		if err := startOutboundRelay(slog.Default()); err != nil {
			slog.Default().Warn("outbound relay unavailable", "err", err)
		}
		// ADR-732: host-only channel for commands in a quarantined fork.
		if err := startForkExecListener(slog.Default()); err != nil {
			slog.Default().Warn("fork exec listener unavailable", "err", err)
		}
	}
	// Job VMs (issue #1184 Workstream A / ADR-099) are
	// single-shot: load /etc/faas/job.json, exec the customer's
	// command, ship the vsock stream, poweroff. No readiness
	// probe, no listener port, no cgroup2 (the host-side
	// per-instance scope from vmmd is still enforced — same
	// contract as every other VM). runJob is total: it powers
	// off on every path, so we never reach the cgroup2 /
	// resume-hook bindings below.
	if mode == modeJob {
		guestStage("before-job-supervisor")
		_ = RunJob(slog.Default())
		// Unreachable: RunJob poweroff()s the VM on every path.
		return nil
	}
	// Builder VMs run BuildKit/runc as their only workload. The daemon needs a
	// cgroup mount, but its runc workers enter a user namespace so they do not
	// require host-level device-BPF policy support. The guest cgroup namespace
	// is private to this VM; the host-side vmmd cgroup fence remains the
	// authoritative outer limit.
	if mode == modeBuild {
		guestStage("before-builder-cgroup")
		if err := mountCgroup2(); err != nil {
			return writeAndPoweroff(buildManifest, fmt.Errorf("builder cgroup2 mount: %w", err), "")
		}
		guestStage("after-builder-cgroup")
		if buildManifest.KeepWarm {
			// A warm builder restore has no application listener to probe. The
			// host resumes it through this listener, and the successful resume
			// request is also the next-build handoff.
			enableWarmBuilderResume()
			if err := listenResumeHook(slog.Default()); err != nil {
				return writeAndPoweroff(buildManifest, fmt.Errorf("warm builder vsock listener: %w", err), "")
			}
		}
		return runBuild(buildManifest)
	}

	// Issue #463 / ADR-069 / PR-B AC #4: mount cgroup2
	// inside the guest AFTER pivot_root so the mount lives
	// on the new root. Tolerant: a guest kernel without
	// CONFIG_CGROUP_V2=y fails the mount silently and the
	// per-workload partition is skipped (the host-side
	// per-instance scope from vmmd is still enforced).
	if err := mountCgroup2(); err != nil {
		slog.Default().Warn("cgroup2 mount failed", "err", err)
	}

	// ADR-022: bind the AF_VSOCK resume listener BEFORE the supervisor starts
	// the app, so a post-restore dial from vmmd can never race the listener
	// coming up. We tolerate a bind failure (e.g. AF_VSOCK not compiled into
	// the guest kernel) on cold boot — fresh kernel entropy doesn't need a
	// resume hook. On restore, vmmd's TriggerResumeHook will then time out
	// dial-resume and fail closed (per spec §11 V6).
	if extensionHooks != nil {
		if err := listenResumeHookWithExtension(slog.Default(),
			func() { extensionHooks.emit(extension.PhasePostRestore) },
			func(req extensionHookRequest) error { return extensionHooks.emitWithMetadata(req.Phase, req.Metadata) },
			func() error {
				cfg := afterRestore.Load()
				if cfg == nil {
					return nil
				}
				return callAfterRestoreHook(cfg.hook, cfg.port)
			},
			updateMainWorkloadCPULimit,
		); err != nil {
			slog.Default().Warn("vsock resume listener unavailable", "err", err)
		}
	} else if err := listenResumeHook(slog.Default()); err != nil {
		slog.Default().Warn("vsock resume listener unavailable", "err", err)
	}

	// Issue #554 / ADR-078: bind the liveness probe listener on
	// vsock 1028 STREAM alongside the resume hook. Same direction
	// (host→guest), same wire envelope (4B msg-type + 4B body-len
	// + JSON body), different port. Like the resume hook we
	// tolerate a bind failure (e.g. AF_VSOCK not compiled into
	// the guest kernel) on cold boot — a working VM without
	// liveness still cold-boots; vmmd's poll goroutine will then
	// fail dial and the host's per-instance liveness receiver
	// logs at Debug, falling back to the §13 idle reaper.
	if err := listenLivenessHook(slog.Default()); err != nil {
		slog.Default().Warn("vsock liveness listener unavailable", "err", err)
	}

	// Issue #667 / ADR-078 (consolidated follow-up PR): the
	// tail-events unix-socket proxy. The proxy at
	// /run/guest-init/tail-events.sock is the runner-facing entry
	// point for waitUntil(promise) terminal events — the runner's
	// tail host (guest/runners/internal/tail_host.go) connects to
	// it with one line ("<outcome_byte> <elapsed_ms>") and the
	// proxy frames the 16-byte vsock DGRAM (port 1027, msg_type
	// 0x04) payload and forwards to the host. The proxy must
	// start BEFORE the supervisor starts the runners so the first
	// tail terminal can't race the proxy coming up. Soft-fail:
	// bind errors log at Warn and the platform contract is "no
	// telemetry" not "won't boot" — the snapshotAndPark 5s
	// watchdog on schedd handles a missing tail receipt.
	if err := startTailEventsProxy(slog.Default()); err != nil {
		slog.Default().Warn("tail_events proxy unavailable", "err", err)
	}

	// Issue #463 / ADR-069 / ADR-071 / PR-C §3,§4: the sidecar
	// events proxy. Outbound-only vsock DGRAM on the same port
	// (1027) as framework_ready; the leading type byte
	// disambiguates the event class (0x01 = framework_ready,
	// 0x02 = sidecar_init_exit, 0x03 = sidecar_restart,
	// 0x08 = sidecar_health). The
	// proxy is held by runWorkloads so the orchestrator can emit
	// init_ok / init_failed on the init sidecar exit paths and
	// surface restart events from supervisor.OnCrash. Soft-fail:
	// bind errors log at Warn and the contract is "no signal"
	// not "won't boot" — the supervisor's restart policy remains
	// the source of truth for "did the deploy succeed".
	sidecarProxy, sidecarErr := startSidecarEventsProxy(slog.Default())
	if sidecarErr != nil {
		slog.Default().Warn("sidecar events proxy unavailable", "err", sidecarErr)
	}

	//nolint:forbidigo // api.AppManifestPath is a compile-time constant defined in pkg/api (/etc/faas/app.json) — the manifest is written into the guest's rootfs by the builder before boot, the customer never writes it. Inside the microVM, the path is not customer-spoofable.
	f, err := os.Open(api.AppManifestPath)
	if err != nil {
		return fmt.Errorf("open manifest: %w", err)
	}
	manifest, err := api.ReadManifest(f)
	_ = f.Close()
	if err != nil {
		return err
	}
	if err := applyComposeHosts(guestHostsPath, manifest); err != nil {
		// Like the platform's own hosts entries, a failure only logs: the
		// app may not need the names (ADR-20261208090000).
		slog.Default().Warn("compose hostname and extra_hosts", "err", err)
	}
	// ADR-047 (amended 2026-11-12): watch state-shaped directories,
	// including data/ and db/ under the app's working directory, and ship
	// each written path once over vsock port 1025. Tolerated — the
	// contract is "no signal", not "won't boot".
	if err := runStatelessAdvisory(slog.Default(), manifest.EffectiveWorkingDir()); err != nil {
		slog.Default().Warn("stateless advisory unavailable", "err", err)
	}
	if manifest.EffectivePort() == api.ProfileBridgePort() {
		// The bridge would take the app's own port; an older imaged may
		// still have stamped collectors for it (ADR-1155).
		slog.Default().Warn("profile bridge skipped: the app listens on its port", "port", manifest.EffectivePort())
	} else if err := startProfileBridge(manifest.Profiling, manifest.ProfilingOnDemand, slog.Default()); err != nil {
		slog.Default().Warn("profile bridge unavailable", "err", err)
	}
	if err := startTraceBridge(manifest.Tracing, slog.Default()); err != nil {
		slog.Default().Warn("trace bridge unavailable", "err", err)
	}
	if err := ensureTracingNodeBundle(manifest.Tracing, api.TraceNodeBootstrapPath, tracingNodeBundlePath); err != nil {
		slog.Default().Warn("node tracing bundle unavailable", "err", err)
	}
	// ADR-20261223211542: without the spool no hook is stamped, so a failure
	// only leaves errors uncaptured.
	if err := startIssueCapture(manifest, slog.Default()); err != nil {
		slog.Default().Warn("automatic issue capture unavailable", "err", err)
	}
	// The VM powers off once boot returns, with or without sidecars: deliver
	// the error that ended the app first.
	defer flushIssueCapture()
	if manifest.AfterRestore != nil {
		afterRestore.Store(&afterRestoreRuntime{hook: *manifest.AfterRestore, port: manifest.EffectivePort()})
		if manifest.AfterRestore.ReloadsIdentity() {
			reload := newRestoreIdentityReload(*manifest.AfterRestore, manifest.EffectivePort(), lookupUID(manifest.EffectiveUser())).run
			restoreIdentityReloader.Store(&reload)
		}
	}
	if manifest.BeforeCheckpoint != nil {
		beforeCheckpoint.Store(&beforeCheckpointRuntime{hook: *manifest.BeforeCheckpoint, port: manifest.EffectivePort()})
	}
	if functionlifetime.NativeQualificationBuild {
		proxy, err := startFunctionExecutionProxy(lookupUID(manifest.EffectiveUser()))
		if err != nil {
			return fmt.Errorf("function lifetime proxy: %w", err)
		}
		functionExecutions.Store(proxy)
	}
	// Bind before starting the workload and grant only its configured group
	// access to the local signal socket. The runner does not inherit root UID.
	if err := startFrameworkReadyProxy(slog.Default(), lookupUID(manifest.EffectiveUser())); err != nil {
		slog.Default().Warn("framework_ready proxy unavailable", "err", err)
	}
	// ADR-687: without the reseed server, Node and Python processes restored
	// from a snapshot replay the captured random state. Env stamping injects
	// no preload when this fails, so a failure is loud but not fatal.
	if err := startRestoreReseedServer(slog.Default(), lookupUID(manifest.EffectiveUser())); err != nil {
		slog.Default().Error("restore reseed server unavailable", "err", err)
	}

	// G2: read /etc/faas/secrets.env (unsealed JSON, written by vmmd at
	// wake time) and stash the entry count on the supervisor via a small
	// closure so runAppWithEnv can pull them. A missing or malformed file is
	// not fatal — the app runs without env secrets (consistent with
	// the quota=0 path).
	secrets, secErr := loadSecrets(slog.Default())
	if secErr != nil {
		// Don't surface the value, just the fact that the file failed.
		slog.Default().Warn("secrets.env could not be loaded; proceeding without secrets", "err_kind", errorKind(secErr))
	}
	// Compose secrets declared as files (ADR-20261023090000) belong to the
	// main workload, which runs from this root in both the single-workload
	// and roster paths.
	secretFiles, err := newSecretFileWriter("", manifest, slog.Default())
	if err != nil {
		return err
	}
	if err := secretFiles.write(secrets); err != nil {
		return err
	}

	// Issue #395 / ADR-045: read /etc/faas/env.json (plaintext JSON
	// map, written by vmmd at wake time) and thread it into the
	// 4-layer precedence BuildEnvWithSecrets enforces. A missing or
	// malformed file is not fatal — the app runs without API env
	// (consistent with the secrets layer above). The path is
	// siblings-of secrets, deliberately separate so a JSON-decode
	// failure on one doesn't propagate to the other.
	apiEnv, apiErr := loadAPIEnv(slog.Default())
	if apiErr != nil {
		slog.Default().Warn("env.json could not be loaded; proceeding without api env", "err_kind", errorKind(apiErr))
	}
	// ADR-20261107160000: the identity file outlives the environment's
	// FAAS_INSTANCE_ID, which a snapshot restore cannot change.
	if err := publishBootInstanceIdentity(apiEnv, time.Now()); err != nil {
		slog.Default().Warn("instance identity file unavailable", "err", err)
	}
	qualificationReceiptToken, qualificationReceiptMACKey, qualificationReceiptErr := takeQualificationConfigReceiptControl(apiEnv)
	if qualificationReceiptErr != nil {
		slog.Default().Warn("qualification configuration receipt control is invalid")
		qualificationReceiptToken = ""
	} else if qualificationReceiptToken != "" && (secErr != nil || apiErr != nil) {
		slog.Default().Warn("qualification configuration was not fully loaded; withholding receipt")
		clear(qualificationReceiptMACKey)
		qualificationReceiptToken = ""
	}

	// Issue #463 / ADR-069 / PR-B: discover the workload roster
	// (deployment-level main + sidecars). A missing
	// /etc/faas/workloads.json is the legacy single-workload path
	// — boot falls through to the existing runAppWithEnv-driven
	// Supervisor and the characterize probe. A present file
	// hands off to runWorkloads which runs init sidecars
	// sequentially, then main + type="sidecar" workloads in
	// parallel under per-workload Supervisors.
	roster, rosterErr := discoverRoster(os.DirFS("/"))
	if manifest.SecretReloadSignal != "" {
		if rosterErr != nil && !isNotExist(rosterErr) {
			return fmt.Errorf("secret reload requires a readable workload roster: %w", rosterErr)
		}
	}
	if rosterErr == nil && len(roster.Sidecars) > 0 {
		var receiptControl *qualificationConfigReceiptControl
		if qualificationReceiptToken != "" {
			receiptControl = &qualificationConfigReceiptControl{token: qualificationReceiptToken, macKey: qualificationReceiptMACKey}
		}
		return runWorkloadsWithQualificationReceipt(manifest, roster, secrets, apiEnv, slog.Default(), sidecarProxy, receiptControl)
	}
	// Roster absent or empty Sidecars = legacy path. Log the
	// roster error if it was a parse failure (the legacy
	// "file missing" case is silent — most pre-PR-B VMs have
	// no roster file).
	if rosterErr != nil && !isNotExist(rosterErr) {
		slog.Default().Warn("workloads.json could not be parsed; proceeding without sidecars", "err_kind", errorKind(rosterErr))
	}
	if qualificationReceiptToken != "" {
		emitQualificationConfigReceipt(slog.Default(), "main", qualificationReceiptToken, qualificationReceiptMACKey, apiEnv, secrets, nil)
		clear(qualificationReceiptMACKey)
		// A native qualification restore of this guest re-attests the same
		// configuration under a fresh token (ADR 20261023093000).
		if err := rememberQualificationRestoreBasis(apiEnv, secrets); err != nil {
			slog.Default().Warn("qualification restore receipt basis unavailable", "err", err)
		}
	}

	// ADR-051 Phase 4: Supervisor holds atomic.Pointer (Run is a
	// pointer receiver, see supervise.go). We assign the struct
	// fields one at a time so the Start closure can refer to
	// `supRef` — referencing `&sup` from inside its own struct
	// literal would trip Go's "undefined: sup" before the
	// assignment. The wiring below is the canonical fix.
	policy, maxRestarts := supervisorPolicyFromManifest(manifest)
	supRef := &Supervisor{Max: maxRestarts, Policy: policy}
	mainStarted := make(chan struct{})
	supRef.onStart = func() { close(mainStarted) }
	var rotatingSecrets *runtimeSecretsState
	if manifest.SecretReloadSignal != "" {
		rotatingSecrets, err = prepareWorkloadRuntimeSecrets("", manifest, secrets, secretReloadFilePath, secretReloadRevisionFilePath)
		if err != nil {
			return err
		}
	}
	supRef.Start = func() error {
		if rotatingSecrets != nil {
			snapshot := rotatingSecrets.startupSnapshot()
			return runAppWithSecretStartup(manifest, snapshot.Secrets, apiEnv, supRef, 0, singleWorkloadEndpointEnv(manifest.EffectivePort()), &snapshot, rotatingSecrets.projection, rotatingSecrets)
		}
		return runAppWithEnv(manifest, secrets, apiEnv, supRef)
	}
	supRef.OnCrash = func(attempt int, err error) {
		fmt.Fprintf(os.Stderr, "guest-init: app restart (restart %d/%d policy=%s): %v\n", attempt, maxRestarts, policy, err)
	}
	supRef.OnCleanExit = func() {
		fmt.Fprintf(os.Stderr, "guest-init: app exited cleanly (status 0, policy=%s); a clean exit is not restarted\n", policy)
	}
	// ADR-051 Phase 4: characterize the workload by observing the
	// first cold boot. Runs in parallel with sup.Run() so the
	// PID-fd walk finds the customer's listener without blocking
	// the boot. The host (pkg/fcvm/vmm.go::WaitCharacterization
	// Report in PR-D) gates the RUNNING transition on the report
	// arriving; a timeout here falls back to scan-hint class (never
	// fails the deploy — that's worse than today's opaque "guest
	// not ready after 30s" path).
	go runCharacterizationForSup(supRef, manifest)
	// ADR-1170: a watch-mode development server may listen on another port
	// or on localhost only; bridge the runtime port to it.
	go runDevWatchBridge(supRef.LastAppPID, manifest.EffectivePort(), slog.Default())
	// M-2 / //code-review PR #1202 finding #7: a single boot-scoped
	// cancellable context is shared between the HEALTHCHECK poll
	// goroutine and the PID 1 signal-handler loop so both observe
	// the same shutdown boundary. The previous shape passed
	// context.Background() to both — the poll goroutine's DGRAM
	// socket stayed open after the supervisor exited and the
	// signal-handler loop returned, leaking fd + goroutine + a
	// stuck ring-buffer drain across guest-init restarts. The
	// cancel() is wired into the runSignalHandlers return path so
	// when the supervisor finishes (clean exit, crash-loop, or
	// graceful stop), both subsystems unwind together.
	bootCtx, bootCancel := context.WithCancel(context.Background())
	defer bootCancel()
	if rotatingSecrets != nil {
		startRuntimeSecretReloader(bootCtx, manifest, rotatingSecrets, supRef, slog.Default())
	}
	// ADR-740: developer environments receive live source patches. vmmd
	// answers dev_patch_disabled for every other app, which ends the loop
	// after a single request.
	startDevPatchLoop(bootCtx, supRef, slog.Default())
	// M-2 / ADR-139 §Decision 1: HEALTHCHECK poll goroutine.
	// Soft-fail on bind (e.g. guest kernel without AF_VSOCK) —
	// the engine's existing :8080 TCP-accept probe continues to
	// gate readiness, so the customer doesn't lose the boot.
	if err := runHealthcheckPoll(bootCtx, manifest, slog.Default(), healthcheckPollOptions{
		Started:      mainStarted,
		WorkloadLeaf: supRef.WorkloadLeaf,
		Environment: func() []string {
			currentSecrets := secrets
			if rotatingSecrets != nil {
				currentSecrets = rotatingSecrets.snapshot()
			}
			return BuildEnvWithSecrets(os.Environ(), manifest, currentSecrets, apiEnv)
		},
	}); err != nil {
		logHealthcheckPollUnavailable(slog.Default(), err)
	}
	// M-2 / ADR-138 §Decision 1 / issue #474 — install the PID 1
	// signal handler before invoking the supervisor. The handler
	// multiplexes (a) the customer's STOPSIGNAL forwarded to the
	// supervisor for graceful stop, (b) the SIGCHLD reaper loop
	// so every forked child is reaped (no zombies), and (c)
	// forwarding of guest-init-received signals to the tracked
	// workload. Returns when the supervisor exits (clean, crash-
	// loop exhausted, or graceful-stop completed).
	return runSignalHandlers(bootCtx, manifest, supRef, slog.Default())
}

func guestStage(stage string) {
	_, _ = fmt.Fprintf(os.Stderr, "guest-init: stage %s\n", stage)
	markKernelLog("stage " + stage)
}

// markKernelLog writes one debug-level line to the guest kernel log, which
// stamps it with the guest's uptime: dmesg then shows when each boot stage
// was reached, next to the kernel's own lines. The console line above has no
// time on it, and a cold sandbox start's 256 ms in the guest could not be
// split between the kernel and guest-init (2026-12-20). Debug level stays
// off the serial console, so a mark costs one write to the ring buffer.
// /dev/kmsg is missing before the kernel's devtmpfs mount and in a root that
// has no /dev: the mark is dropped.
func markKernelLog(line string) {
	//nolint:forbidigo // the guest kernel's own log device
	f, err := os.OpenFile("/dev/kmsg", os.O_WRONLY, 0)
	if err != nil {
		return
	}
	_, _ = f.WriteString("<7>guest-init: " + line + "\n")
	_ = f.Close()
}

// runAppWithEnv is the secrets+apiEnv-aware entrypoint — same execve
// path as runApp but with both layers merged over the manifest env.
// Empty/nil secrets AND empty/nil apiEnv short-circuits to the bare
// BuildEnv path; nil in one of them short-circuits to the other layer's
// 3-arg shape via BuildEnvWithSecrets's nil-tolerant map reads.
func runAppWithEnv(m api.AppManifest, secrets, apiEnv map[string]string, sup *Supervisor) error {
	return runAppWithRAM(m, secrets, apiEnv, sup, 0)
}

// runAppWithRAM is the workload-aware variant of runAppWithEnv. ramMB is
// supplied by the workload roster when present; zero preserves the legacy
// single-workload path, whose host-side cgroup is the authoritative cap.
// An optional CPU value adds the matching per-workload cpu.max leaf.
func runAppWithRAM(m api.AppManifest, secrets, apiEnv map[string]string, sup *Supervisor, ramMB int, cpuMillicoresOpt ...int) error {
	return runAppWithRAMAndWorkloadEnv(m, secrets, apiEnv, sup, ramMB, singleWorkloadEndpointEnv(m.EffectivePort()), cpuMillicoresOpt...)
}

// runAppWithRAMAndWorkloadEnv is the workload-set variant of runAppWithRAM.
// Endpoint variables are stamped after customer env and the platform PORT
// contract, so a workload cannot redirect its sibling endpoints by setting a
// reserved variable in its image or deployment env.
func runAppWithRAMAndWorkloadEnv(m api.AppManifest, secrets, apiEnv map[string]string, sup *Supervisor, ramMB int, workloadEnv map[string]string, cpuMillicoresOpt ...int) error {
	return runAppWithSecretStartup(m, secrets, apiEnv, sup, ramMB, workloadEnv, nil, nil, nil, cpuMillicoresOpt...)
}

func runAppWithSecretStartup(m api.AppManifest, secrets, apiEnv map[string]string, sup *Supervisor, ramMB int, workloadEnv map[string]string, snapshot *runtimeSecretSnapshot, projection *runtimeSecretProjection, processSecrets *runtimeSecretsState, cpuMillicoresOpt ...int) error {
	argv := m.Entrypoint
	credential, err := processCredential("", m.EffectiveUser())
	if err != nil {
		return fmt.Errorf("run app: %w", err)
	}
	env := withDefaultPath(BuildEnvWithSecrets(os.Environ(), m, secrets, apiEnv))
	// Issue #460 / ADR-053 (PR-C): stamp PORT=<m.EffectivePort()>
	// onto the exec'd env so the runner shim can bind the
	// per-deployment override port. Appended AFTER
	// BuildEnvWithSecrets so a customer-set PORT in manifest env,
	// apiEnv, or sealed secrets cannot accidentally override the
	// platform contract — guest-init is the canonical source of
	// truth for the override port. Unconditional: m.Port == 0
	// still injects PORT=8080, which is harmless for runners that
	// already bind :8080 and matches the vmmd wire-level default.
	// StampOverridePortEnv is the pure helper the unit test pins;
	// keeping the live edit here means the precedence assertion
	// tests the exact code path the production execve uses.
	env = StampOverridePortEnv(env, m.EffectivePort())
	env = StampDefaultHomeEnv(env, workloadHome(credential.Uid, credential.Gid))
	env = StampMiseCacheEnv(env)
	env = StampWorkloadIdentityEnv(env)
	env = StampEventPublishEnv(env)
	env = StampOutboundRelayEnv(env)
	env = StampEmailSubmissionEnv(env)
	env = StampRuntimeConfigEnv(env)
	if m.EffectivePort() != api.ProfileBridgePort() {
		// Collectors would poll the app's own port where the bridge belongs.
		env = stampProfileEnv(env, m.Profiling, m.ProfilingOnDemand)
	}
	env = stampTracingEnv(env, m.Tracing)
	env = StampIssueCaptureEnv(env, m)
	env = StampSecretsFileEnv(env, m.SecretReloadSignal != "")
	env = StampJVMHeapEnv(env, argv...)
	env = StampRestoreReseedEnv(env, argv...)
	env = StampInstanceIdentityEnv(env)
	env = stampWorkloadEndpointEnv(env, workloadEnv)
	serviceProxyTrust, trustErr := prepareServiceProxyTrust("/", "/")
	if trustErr != nil {
		return fmt.Errorf("prepare service proxy trust: %w", trustErr)
	}
	env = StampServiceProxyTrustEnv(env, serviceProxyTrust)
	// Issue #555 PR-4: stamp TRACEPARENT onto the runner env as the
	// boot/wake trace seed. The W3C trace context was shipped from the
	// host via the vsock resume hook; the supervisor reads it via
	// GetResumeTraceparent at Start() time. Request-scoped propagation
	// for warm handlers uses the traceparent HTTP header at the guest
	// boundary. Empty = no OTel configured, the env is unchanged.
	env = StampTraceparentEnv(env, GetResumeTraceparent())
	// ADR-741: `gregale dev --debug` starts the Node inspector for the main
	// workload only, and only in a developer environment: schedd owns the
	// marker, so the switch set on any other app is ignored.
	developer := apiEnv[api.PlatformDeveloperEnvironmentEnv] == "1"
	preload := ""
	if devDebugEnvValue(env, api.DevDebugEnv) == api.DevDebugRuntimeNode {
		switch {
		case !developer:
			slog.Warn("dev debug ignored: not a developer environment", "key", api.DevDebugEnv)
		default:
			if err := writeDevDebugPreload(devDebugPreloadPath); err != nil {
				slog.Warn("dev debug preload unavailable; inspecting the first node process", "err", err)
			} else {
				preload = devDebugPreloadPath
			}
		}
	}
	env = StampDevDebugEnv(env, preload, developer)
	// ADR-1170: a watch-mode developer image runs a development server that
	// reloads patched files itself.
	devWatchActive.Store(devDebugEnvValue(env, api.DevWatchEnv) == "1")
	env = stampDevWatchEnv(env, devWatchActive.Load())
	// exec.Command resolves a bare argv[0] immediately using guest-init's
	// own PATH. Direct OCI images expect Docker semantics: resolution uses
	// the image's PATH. Resolve against the mounted image after pivot_root,
	// before constructing the command, so entries such as
	// "docker-entrypoint.sh" find /usr/local/bin from the image contract.
	argv0 := resolveWorkloadCommandPath("/", argv[0], env)
	cmd := exec.Command(argv0, argv[1:]...)
	cmd.Dir = m.EffectiveWorkingDir()
	if err := ensureWorkingDir(cmd.Dir, credential.Uid, credential.Gid); err != nil {
		return fmt.Errorf("run app: prepare working directory: %w", err)
	}
	if devWatchActive.Load() {
		if err := prepareDevWatchWorkdir(cmd.Dir, credential.Uid, credential.Gid); err != nil {
			slog.Warn("dev watch: working directory stays read-only for the app user", "dir", cmd.Dir, "err", err)
		}
	}
	cmd.Env = env
	// ADR-051 Phase 4 Slice A PR-B: tee the customer's stdout/stderr
	// into the supervisor's ring buffer so the characterize probe can
	// populate the report's LogTail field. The MultiWriter preserves
	// the live console stream (os.Stdout) so operators watching
	// journalctl -u faas-vmmd still see the boot log in real time.
	// When sup is nil (unit tests that exercise runAppWithEnv directly
	// without a supervisor), we fall back to the legacy bare stdout
	// wiring — those tests don't read LogTail.
	var output io.Writer = os.Stdout
	if sup != nil {
		output = io.MultiWriter(os.Stdout, sup.LogBuffer())
	}
	// Spec §17 G2: sealed values never reach the logs in cleartext. A
	// reloadable app shares one redactor across restarts so reloaded values
	// are masked too (ADR-20261110090000).
	redactor := processSecrets.logRedactor()
	redactor.update(secrets)
	outputPipe, err := newWorkloadOutputPipe(redactor.writer(output), int(credential.Uid), int(credential.Gid))
	if err != nil {
		return fmt.Errorf("run app: workload output pipe: %w", err)
	}
	defer outputPipe.finish()
	cmd.Stdout, cmd.Stderr = outputPipe.w, outputPipe.w
	readyPath, guestReadyPath, err := prepareRuntimeSecretReadyFile(projection, "", m.SecretReloadReadiness)
	if err != nil {
		return err
	}
	if readyPath != "" {
		defer func() { _ = os.Remove(readyPath) }()
		cmd.Env = append(cmd.Env, SecretsReloadReadyEnv+"="+guestReadyPath)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: execProcessCredential(credential)}
	// Compose ulimits (ADR-20261208170000): the app starts through a helper
	// that sets them and execs it, under the same pid.
	if err := applyAppUlimits(cmd, m.Ulimits); err != nil {
		return fmt.Errorf("run app: ulimits: %w", err)
	}
	// Compose sysctls, shm_size and tmpfs are in place before it starts,
	// and cap_add/cap_drop shape its capabilities (ADR-20261213183620).
	if err := prepareContainerOptions(m.ContainerOptions, ramMB, slog.Default()); err != nil {
		return fmt.Errorf("run app: %w", err)
	}
	if err := applyAppCapabilities(cmd, m.ContainerOptions, credential.Uid); err != nil {
		return fmt.Errorf("run app: capabilities: %w", err)
	}
	if err := writeEnvironmentConfigFiles(m.ConfigFiles, cmd.Env, secrets, slog.Default()); err != nil {
		return fmt.Errorf("run app: %w", err)
	}
	// ADR-051 Phase 4: expose the forked cmd to the supervisor so
	// runCharacterizationForSup can read the PID via LastAppPID().
	// The supervisor's Run() loop captures the cmd at every
	// restart; runAppWithEnv executes once per restart.
	if sup != nil {
		if snapshot != nil {
			sup.trackRuntimeSecretCommand(cmd, *snapshot, readyPath)
			defer sup.retireRuntimeSecretCommand(cmd)
		} else {
			sup.TrackCommand(cmd)
		}
	}
	// Issue #463 / ADR-069 / PR-B AC #4: per-workload
	// in-guest cgroup v2 partition for the main workload.
	// mkdir + write memory.max BEFORE Start. The main
	// workload gets a "main-app" leaf so its OOM is
	// scoped separately from any sidecar's. Single-workload
	// wakes have no per-workload RAM value: their leaf has no
	// limit (the host-side writePlanCgroup remains the
	// authoritative cap) and exists so their OOM kills are
	// reported (ADR-121 amendment).
	mainLeaf, cgroupErr := prepareMainWorkloadCgroup(ramMB, slog.Default(), cpuMillicoresOpt...)
	if cgroupErr != nil {
		return fmt.Errorf("prepare main workload cgroup: %w", cgroupErr)
	}
	cgroupFile, err := attachWorkloadCgroup(cmd, mainLeaf)
	if err != nil {
		return fmt.Errorf("attach main workload cgroup: %w", err)
	}
	if sup != nil {
		sup.setWorkloadLeaf(mainLeaf)
	}
	if cgroupFile != nil {
		defer func() { _ = cgroupFile.Close() }()
	}
	retireGeneration, err := prepareRuntimeSecretProcess(cmd, processSecrets, sup, "")
	if err != nil {
		return err
	}
	defer retireGeneration()
	oomKillsBefore, oomKillsKnown := readVMStatOOMKills(procVMStat)
	// Cluster C / ADR-121: the per-workload oom_kill listener
	// (guest/init/cgroup_partition_linux.go::WatchOOM) runs
	// for the workload's lifetime. It starts before the
	// workload so a kill during startup is reported, and
	// stopping it after Wait reports a kill that the exit
	// raced past. The build VM classifies OOM separately
	// (classify(exitCode=137) → FailureOOM).
	oomWatch := startWorkloadOOMWatch(mainLeaf, ramMB, func(peakMB, planMB int) {
		fmt.Fprintf(os.Stderr, "guest-init: app out of memory: the kernel killed a workload process (peak %d MB)\n", peakMB)
		// ADR-1155: the host destroys the instance on this report, so a
		// running capture first returns its heap checkpoints.
		flushProfileCaptureOnOOM(api.ProfileCaptureOOMFlushTimeout, peakMB)
		if err := EmitWorkloadOOM(context.Background(), peakMB, planMB); err != nil {
			slog.Default().Warn("EmitWorkloadOOM failed", "peak_mb", peakMB, "plan_mb", planMB, "err", err)
		}
	}, slog.Default())
	defer oomWatch.stop()
	// ADR-20261121170000: the app cgroup's memory and CPU, per 10 s slot,
	// so apid can tell which routes the app's peaks come from.
	defer startResourceSlots(mainLeaf, slog.Default())()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("run %v: %w", argv, err)
	}
	if proxy := functionExecutions.Load(); proxy != nil {
		if err := proxy.bind(cmd.Process.Pid); err != nil {
			_ = cmd.Process.Kill()
			_ = sup.waitCmd(cmd)
			return err
		}
		defer proxy.retire(cmd.Process.Pid)
	}
	outputPipe.closeWriter()
	retireImageReadiness := installImageReadinessRuntime(cmd, m, func() []string {
		if processSecrets == nil {
			return cmd.Env
		}
		return imageReadinessSecretEnvironment(cmd.Env, m, secrets, processSecrets.snapshot(), apiEnv)
	})
	defer retireImageReadiness()
	if sup != nil {
		sup.markStarted()
		if sup.onHealthy != nil {
			uid := lookupUID(m.EffectiveUser())
			if err := runStartupHealthcheck(m, env, cmd.Dir, "", uid, cmd.SysProcAttr, slog.Default()); err != nil {
				_ = cmd.Process.Kill()
				_ = sup.waitCmd(cmd)
				return fmt.Errorf("run %v: %w", argv, err)
			}
		}
		sup.markHealthy()
	}
	// Report memory pressure on every app so app health can warn before an
	// OOM kill (ADR-20261102124306); a report made while a profile collector
	// is active also lets the control plane capture the heap (ADR-1155).
	pressureCtx, pressureCancel := context.WithCancel(context.Background())
	go WatchMemoryPressure(pressureCtx, "/proc/meminfo", profileCollectorsActive, EmitMemoryPressure, slog.Default())
	defer pressureCancel()
	// ADR-1155: a Go application serving net/http/pprof is profiled through
	// that endpoint, labelled with this run's process, when the deployment
	// names its port and the profile bridge is running.
	if bridge := activeProfileBridge(); bridge != nil && m.Profiling != nil && m.Profiling.PprofPort > 0 {
		scrapeCtx, scrapeCancel := context.WithCancel(context.Background())
		go runPprofScraper(scrapeCtx, bridge, m.Profiling.PprofPort, cmd.Process.Pid, slog.Default())
		defer scrapeCancel()
	}
	if err := sup.waitCmd(cmd); err != nil {
		// With a leaf, the OOM watch's report already flushed the capture.
		if mainLeaf == "" && oomKilled(err, oomKillsBefore, oomKillsKnown, func() (uint64, bool) { return readVMStatOOMKills(procVMStat) }) {
			// ADR-1155: a capture running when the app was OOM-killed returns
			// its heap checkpoints marked with the kill. The supervisor still
			// restarts the app; nothing waits on the reply here.
			go flushProfileCaptureOnOOM(api.ProfileCaptureOOMFlushTimeout, guestMemTotalMB())
		}
		return fmt.Errorf("run %v: %w", argv, err)
	}
	return nil
}

// errorKind collapses an error chain to a stable string suitable for a
// slog attribute. We never log the raw err (it could carry a malformed
// secrets file path or partial bytes), only its structural class.
func errorKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, fs.ErrPermission):
		return "permission"
	case isNotExist(err):
		return "absent"
	default:
		// JSON unmarshal failure or read failure other than ENOENT.
		if strings.HasPrefix(err.Error(), "secrets: parse") {
			return "parse"
		}
		if strings.HasPrefix(err.Error(), "secrets: read") {
			return "read"
		}
		return "other"
	}
}

// decideMode picks the boot branch by looking at which manifest file exists.
//
// Mode priority (ADR-171):
//  0. agent.json with kind=="agent"            → modeAgent (ADR-20261027090010), alone
//     sandbox.json with kind=="sandbox"        → modeSandbox (ADR-20261027090013), alone
//  1. app-task.json with kind=="app_task"     → modeAppTask
//  2. execution.json with kind=="execution"   → modeExecution
//  3. job.json with kind=="job"               → modeJob
//  4. build.json (kind=="build")              → modeBuild
//  5. else                                     → modeApp (legacy)
//
// Job VMs never co-exist with build.json (different workload
// class), so the precedence is "what file wins". If both
// somehow appear (vmmd staging bug), job wins — the customer's
// command is the authoritative intent.
//
// Split out from boot() so unit tests can drive it with
// testing/fstest.MapFS instead of touching the real root fs.
// The path passed to fs.ReadFile must be RELATIVE (no leading "/") —
// fs.FS rejects absolute paths, and the real os.DirFS("/") used
// at boot happily accepts the relative form on Linux.
func decideMode(fsys fs.FS) (bootMode, api.BuildManifest, error) {
	if data, err := fs.ReadFile(fsys, dataRepairManifestRelativePath); err == nil {
		if err = validateDataRepairManifest(data); err != nil {
			return modeDataRepair, api.BuildManifest{}, err
		}
		for _, other := range []string{appTaskManifestRelativePath, executionManifestRelativePath, agentManifestRelativePath, "etc/faas/job.json", "etc/faas/build.json"} {
			if _, err = fs.Stat(fsys, other); !errors.Is(err, fs.ErrNotExist) {
				return modeDataRepair, api.BuildManifest{}, errors.New("conflicting repair guest mode")
			}
		}
		return modeDataRepair, api.BuildManifest{}, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return modeDataRepair, api.BuildManifest{}, err
	}
	if data, err := fs.ReadFile(fsys, agentManifestRelativePath); err == nil {
		if markerErr := validateAgentManifest(data); markerErr != nil {
			return modeAgent, api.BuildManifest{}, fmt.Errorf("invalid agent manifest: %w", markerErr)
		}
		for _, other := range []string{sandboxManifestRelativePath, appTaskManifestRelativePath, executionManifestRelativePath, "etc/faas/job.json", "etc/faas/build.json"} {
			if _, err = fs.Stat(fsys, other); !errors.Is(err, fs.ErrNotExist) {
				return modeAgent, api.BuildManifest{}, errors.New("conflicting agent guest mode")
			}
		}
		return modeAgent, api.BuildManifest{}, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return modeAgent, api.BuildManifest{}, fmt.Errorf("read agent manifest: %w", err)
	}
	if data, err := fs.ReadFile(fsys, sandboxManifestRelativePath); err == nil {
		if markerErr := validateSandboxManifest(data); markerErr != nil {
			return modeSandbox, api.BuildManifest{}, fmt.Errorf("invalid sandbox manifest: %w", markerErr)
		}
		for _, other := range []string{appTaskManifestRelativePath, executionManifestRelativePath, "etc/faas/job.json", "etc/faas/build.json"} {
			if _, err = fs.Stat(fsys, other); !errors.Is(err, fs.ErrNotExist) {
				return modeSandbox, api.BuildManifest{}, errors.New("conflicting sandbox guest mode")
			}
		}
		return modeSandbox, api.BuildManifest{}, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return modeSandbox, api.BuildManifest{}, fmt.Errorf("read sandbox manifest: %w", err)
	}
	if data, err := fs.ReadFile(fsys, appTaskManifestRelativePath); err == nil {
		if markerErr := validateAppTaskManifest(data); markerErr != nil {
			return modeAppTask, api.BuildManifest{}, fmt.Errorf("invalid app task manifest: %w", markerErr)
		}
		return modeAppTask, api.BuildManifest{}, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return modeAppTask, api.BuildManifest{}, fmt.Errorf("read app task manifest: %w", err)
	}
	if data, err := fs.ReadFile(fsys, executionManifestRelativePath); err == nil {
		if markerErr := validateExecutionManifest(data); markerErr != nil {
			return modeExecution, api.BuildManifest{}, fmt.Errorf("invalid execution manifest: %w", markerErr)
		}
		return modeExecution, api.BuildManifest{}, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return modeExecution, api.BuildManifest{}, fmt.Errorf("read execution manifest: %w", err)
	}
	// Job VMs take precedence (issue #1184 Workstream A /
	// ADR-099). The presence of /etc/faas/job.json with
	// kind=="job" is the canonical signal — the supervisor
	// reads the rest of the manifest (command, env, task
	// timeout, lease token) at runJob time, not here.
	if hasJobManifest(fsys) {
		return modeJob, api.BuildManifest{}, nil
	}
	if data, err := fs.ReadFile(fsys, "etc/faas/build.json"); err == nil {
		var m api.BuildManifest
		if jErr := json.Unmarshal(data, &m); jErr == nil {
			return modeBuild, m, nil
		}
	}
	return modeApp, api.BuildManifest{}, nil
}

// ensureBuilderResolver makes the builder guest independent of container
// runtime setup. OCI-to-ext4 conversion does not carry Docker's injected
// /etc/resolv.conf, and Alpine images may omit it entirely. If a resolver is
// already present, preserve the operator-provided configuration; otherwise
// install the same public fallback used by the Debian builder image.
func ensureBuilderResolver() error {
	return ensureResolverFile("/etc/resolv.conf")
}

func ensureResolverFile(path string) error {
	if data, err := os.ReadFile(path); err == nil && hasNameserver(data) {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove stale resolver file: %w", err)
	}
	const fallback = "# Gregale builder VM resolver\nnameserver 1.1.1.1\nnameserver 1.0.0.1\n"
	if err := os.WriteFile(path, []byte(fallback), 0o644); err != nil {
		return fmt.Errorf("write resolver file: %w", err)
	}
	return nil
}

func hasNameserver(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "nameserver ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "nameserver ")) != ""
		}
	}
	return false
}

// ensureRailpackMise seeds Railpack's tmpfs-backed cache with the musl mise
// binary shipped in the builder image. The name must be the mise version
// Railpack pins (core/mise/version.txt); on a mismatch Railpack downloads its
// own copy on every build, beside this one in the same tmpfs.
func ensureRailpackMise() error {
	return stageExecutable(railpackMiseSource, railpackMiseTarget)
}

// builderShellCandidates follows builderPATH's lookup order. A real bash
// binary is required here: mise's python-build plugin invokes scripts with a
// #!/usr/bin/env bash shebang, and BusyBox sh is not a compatible substitute.
var builderShellCandidates = []string{
	"/usr/local/bin/bash",
	"/usr/sbin/bash",
	"/usr/bin/bash",
	"/sbin/bash",
	"/bin/bash",
}

// ensureBuilderShell verifies that the builder image provides a functioning
// bash executable. Do not synthesize /bin/bash -> /bin/sh: when /bin/sh is
// BusyBox, invoking it through the name "bash" makes BusyBox look for a bash
// applet and fail with the misleading "bash: applet not found" error.
func ensureBuilderShell() error {
	return validateBuilderShell(builderShellCandidates, builderEnv())
}

func validateBuilderShell(candidates, env []string) error {
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("stat %s: %w", candidate, err)
		}
		// BASH_VERSION is a Bash-only variable. A BusyBox shell reached through
		// a bash-named symlink may accept `-c` but is not a valid interpreter
		// for mise's Bash scripts.
		cmd := exec.Command(candidate, "-c", `test -n "${BASH_VERSION:-}"`)
		cmd.Env = env
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("builder shell %s is not a functional bash: %w (%s)", candidate, err, strings.TrimSpace(string(output)))
		}
		return nil
	}
	return errors.New("builder image does not contain a functional bash executable; install the bash package")
}

func stageExecutable(source, target string) error {
	in, err := os.Open(source) //nolint:forbidigo // source is the builder image's vetted mise path.
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("create target directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".mise-*")
	if err != nil {
		return fmt.Errorf("create target: %w", err)
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		_ = tmp.Close()
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		return fmt.Errorf("copy binary: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		return fmt.Errorf("chmod binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close binary: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("install binary: %w", err)
	}
	keep = true
	return nil
}

// runBuild is the builder-VM path (M6). A normal build runs once and powers
// off. An opt-in warm build returns to the host-controlled wait state after a
// successful build; the next vmmd resume request loads the refreshed manifest
// and starts another build in the same guest.
func runBuild(m api.BuildManifest) error {
	for {
		err := runBuildOnce(m)
		if err != nil || !m.KeepWarm {
			return err
		}
		waitWarmBuilderResume()

		data, readErr := os.ReadFile(api.BuildManifestPath)
		if readErr != nil {
			return writeAndPoweroff(m, fmt.Errorf("read warm builder manifest: %w", readErr), "")
		}
		var next api.BuildManifest
		if unmarshalErr := json.Unmarshal(data, &next); unmarshalErr != nil {
			return writeAndPoweroff(m, fmt.Errorf("parse warm builder manifest: %w", unmarshalErr), "")
		}
		if next.BuildID == "" {
			return writeAndPoweroff(m, errors.New("warm builder manifest has empty build_id"), "")
		}
		m = next
	}
}

// runBuildOnce executes one build attempt. It leaves the VM alive only when
// the attempt succeeded and the manifest opted into the warm handoff.
func runBuildOnce(m api.BuildManifest) error {
	clock := newBuildClock()
	if !api.ValidBuildDependencyDigest(m.BuildDependencyDigest) {
		return writeAndPoweroff(m, errors.New("invalid build dependency digest"), "")
	}
	if problem := api.ValidatePublicBuildURLs(m.PublicBuildURLs); problem != nil {
		return writeAndPoweroff(m, fmt.Errorf("invalid public build URLs"), "")
	}
	if m.BuildContext == "" {
		m.BuildContext = "/build/src"
	}
	if m.Workdir == "" {
		m.Workdir = "/build/src"
	}
	if m.OutDir == "" {
		m.OutDir = "/build/out"
	}
	if m.KeepWarm {
		if err := resetWarmBuilderWorkspace(m.BuildContext, m.OutDir); err != nil {
			return writeAndPoweroff(m, err, "")
		}
	}
	if err := os.MkdirAll(m.BuildContext, 0o755); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("mkdir build context: %w", err), "")
	}
	if err := os.MkdirAll(m.Workdir, 0o755); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("mkdir workdir: %w", err), "")
	}
	if err := os.MkdirAll(m.OutDir, 0o755); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("mkdir outdir: %w", err), "")
	}
	if m.CacheExportOnly {
		// The deferred run's image was already handed off, and vmmd exports
		// whatever the output still holds (ADR-20261029171525).
		if !m.DependencyCache || filepath.Clean(m.OutDir) == "/build" || !strings.HasPrefix(filepath.Clean(m.OutDir), "/build/") {
			return writeAndPoweroff(m, fmt.Errorf("cache export run with output %q and dependency cache %v", m.OutDir, m.DependencyCache), "")
		}
		if err := clearOutputExcept(m.OutDir, dependencyInputsFile); err != nil {
			return writeAndPoweroff(m, fmt.Errorf("clear deferred build output: %w", err), "")
		}
	}
	if err := prepareBuildIssueSourceMaps(m); err != nil {
		return writeAndPoweroff(m, err, "")
	}
	// BuildKit is launched rootless inside a user namespace. The build
	// workspace is disposable VM-local state, and OCI-to-ext4 materialisation
	// can preserve an image owner that does not match the mapped worker uid.
	// Make the exact build paths writable before starting the rootless daemon;
	// without this, BuildKit fails before it can create its worker state.
	for _, dir := range []string{"/build", m.BuildContext, m.Workdir, m.OutDir} {
		if err := os.Chmod(dir, 0o777); err != nil {
			return writeAndPoweroff(m, fmt.Errorf("chmod build workspace %s: %w", dir, err), "")
		}
	}
	if err := seedBuildEntropy(); err != nil {
		return writeAndPoweroff(m, err, "")
	}
	isDockerfile := m.Framework == api.FrameworkDockerfile
	if !isDockerfile {
		if err := os.MkdirAll(filepath.Join(m.OutDir, "rootfs"), 0o755); err != nil {
			return writeAndPoweroff(m, fmt.Errorf("mkdir railpack rootfs: %w", err), "")
		}
	}

	// 1. Extract source tarball. guest-init has no login-shell PATH. A cache
	// export run builds the tree the deferred run already unpacked; unpacking
	// again would undo flattenSingleSourceDir and change the build context.
	if m.SourceTarPath != "" && !m.CacheExportOnly {
		if out, err := exec.Command("/bin/tar", "-xaf", m.SourceTarPath, "-C", m.BuildContext).CombinedOutput(); err != nil {
			return writeAndPoweroff(m, fmt.Errorf("tar extract: %w (%s)", err, out), "")
		}
		// Staged local build contexts (ADR-20261209090000) leave the build
		// context first, so flattening and the main context ignore them.
		if err := extractBuildContexts(m.BuildContext, buildContextsRoot); err != nil {
			return writeAndPoweroff(m, err, "")
		}
		// Images of other services (ADR-20261209221722) staged by builderd.
		if err := unpackServiceContexts(m, api.DockerfileBuildServiceContextsDir); err != nil {
			return writeAndPoweroff(m, err, "")
		}
		// The legacy packer wraps a self-contained source directory in one
		// transport directory. Only flatten when the build context and
		// working directory are the same; a workspace build must preserve
		// repository-relative siblings below BuildContext.
		if m.BuildContext == m.Workdir {
			if err := flattenSingleSourceDir(m.BuildContext); err != nil {
				return writeAndPoweroff(m, fmt.Errorf("normalize source root: %w", err), "")
			}
		}
		// Prepare the entire repository context, including sibling workspace
		// packages, without erasing executable bits or following symlinks.
		if err := prepareBuildSourceModes(m.BuildContext); err != nil {
			return writeAndPoweroff(m, fmt.Errorf("prepare source modes and times: %w", err), "")
		}
		if _, err := os.Stat(buildContextsRoot); err == nil {
			if err := prepareBuildSourceModes(buildContextsRoot); err != nil {
				return writeAndPoweroff(m, fmt.Errorf("prepare build context modes and times: %w", err), "")
			}
		}
	}

	// 2. Start BuildKit inside the builder VM. Railpack is a BuildKit
	// frontend, as is the Dockerfile path, so both build modes need the
	// daemon. The VM is already the isolation boundary and the enclosing
	// unshare below is the user/mount boundary; keep the executor in the
	// guest's network namespace because the minimal image has no CNI setup.
	if err := os.MkdirAll("/run/buildkit", 0o755); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("mkdir buildkit run dir: %w", err), "")
	}
	if err := removeStaleSocket(buildkitSocketPath); err != nil {
		return writeAndPoweroff(m, err, "")
	}
	// The merged root is an overlayfs view whose writable upper is the same
	// builder drive. BuildKit keeps a BoltDB, lock, and runc state tree under
	// its root; those operations are more restrictive than a simple touch and
	// can be rejected by overlayfs from the nested user namespace. Mount the
	// builder drive directly and keep only this disposable state on ext4.
	builderDriveMount := "/run/faas-builder-drive"
	if err := os.MkdirAll(builderDriveMount, 0o755); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("mkdir builder drive mount: %w", err), "")
	}
	if err := syscall.Mount(layerDevice(), builderDriveMount, "ext4", 0, ""); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("mount builder drive scratch: %w", err), "")
	}
	for _, dir := range []string{builderDriveMount, builderDriveMount + "/upper", builderDriveMount + "/upper/build"} {
		if err := os.Chmod(dir, 0o777); err != nil {
			return writeAndPoweroff(m, fmt.Errorf("chmod builder scratch %s: %w", dir, err), "")
		}
	}
	// BuildKit is launched rootless in a separate user+mount namespace. Its
	// persistent worker root is on the direct ext4 scratch mount above, avoiding
	// the overlayfs lock/state failure while retaining rootless runc's guest-safe
	// mount policy. The VM plus this outer namespace remain the isolation
	// boundary.
	buildkitRoot := builderDriveMount + "/upper/build/.buildkit"
	// ADR-20261030122204: a seeded build keeps BuildKit's root on drive2,
	// which already holds the platform images. A build falls back to drive1
	// when drive2 is unusable; the seed run cannot.
	seedMounted := false
	if wantBuildKitSeed(m) {
		root, seedErr := mountBuildKitSeed()
		switch {
		case seedErr == nil:
			buildkitRoot, seedMounted = root, true
		case m.BuildKitSeedOnly:
			return writeAndPoweroff(m, fmt.Errorf("mount buildkit seed drive: %w", seedErr), "")
		default:
			fmt.Fprintf(os.Stderr, "guest-init: buildkit seed drive unusable, keeping BuildKit on the builder drive: %v\n", seedErr)
		}
	}
	if err := os.MkdirAll(buildkitRoot, 0o777); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("mkdir buildkit root: %w", err), "")
	}
	if err := os.Chmod(buildkitRoot, 0o777); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("chmod buildkit root: %w", err), "")
	}
	clock.stage("builder-workspace")
	if diagnostic, err := probeBuilderWorkspace(buildkitRoot); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("builder workspace preflight: %w", err), diagnostic)
	}
	clock.stage("workspace-probe")
	if err := ensureFuseDevice(); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("fuse device: %w", err), "")
	}
	clock.stage("fuse")
	if err := ensureBuilderResolver(); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("builder resolver: %w", err), "")
	}
	clock.stage("resolver")
	if err := ensureRailpackMise(); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("railpack mise: %w", err), "")
	}
	if err := ensureBuilderShell(); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("builder shell: %w", err), "")
	}
	clock.stage("mise")
	// Railpack resolves language toolchains and package registries from inside
	// the builder VM. Fail fast when the guest's DNS path is broken instead of
	// spending the whole build budget in a registry client retry loop.
	dnsCtx, dnsCancel := context.WithTimeout(context.Background(), 5*time.Second)
	dnsCheck := exec.CommandContext(dnsCtx, "/usr/bin/getent", "hosts", "registry.npmjs.org")
	dnsOut, dnsErr := dnsCheck.CombinedOutput()
	dnsCancel()
	if dnsErr != nil {
		return writeAndPoweroff(m, fmt.Errorf("registry DNS preflight: %w", dnsErr), string(dnsOut))
	}
	if m.Framework == api.FrameworkRailpackNode || m.Framework == api.FrameworkAuto {
		// A fresh Firecracker guest may need a few seconds for its first
		// routed TLS connection even after DNS is available. Keep this as a
		// fail-fast guard, but leave enough room for the initial handshake.
		if err := builderHTTPSPreflight(context.Background(), "node toolchain", "https://nodejs.org/dist/index.json",
			func(status int) bool { return status < http.StatusBadRequest }); err != nil {
			return writeAndPoweroff(m, err, "")
		}
	}
	// Railpack's generated plan pulls its builder/runtime layers from GHCR;
	// a registry challenge is healthy here and proves the guest can reach the
	// endpoint that BuildKit will subsequently authenticate against.
	if err := builderHTTPSPreflight(context.Background(), "GHCR", "https://ghcr.io/v2/",
		func(status int) bool { return status < http.StatusInternalServerError }); err != nil {
		return writeAndPoweroff(m, err, "")
	}
	clock.stage("network-preflight")
	runcCheck := exec.Command("/usr/local/bin/runc", "--version")
	runcCheck.Env = builderEnv()
	if runcOut, runcErr := runcCheck.CombinedOutput(); runcErr != nil {
		return writeAndPoweroff(m, fmt.Errorf("runc preflight: %w (%s)", runcErr, runcOut), string(runcOut))
	}
	if err := os.MkdirAll("/run/runc", 0o755); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("runc root: %w", err), "")
	}
	runcList := exec.Command("/usr/local/bin/runc", "--root", "/run/runc", "list")
	runcList.Env = builderEnv()
	if runcOut, runcErr := runcList.CombinedOutput(); runcErr != nil {
		return writeAndPoweroff(m, fmt.Errorf("runc list preflight: %w (%s)", runcErr, runcOut), string(runcOut))
	}
	clock.stage("runc-preflight")

	buildkitArgs := []string{
		"--debug",
		"--rootless",
		"--root", buildkitRoot,
		"--addr", "unix:///run/buildkit/buildkitd.sock",
		"--oci-worker-binary", "/usr/local/bin/runc",
		// The builder drive is deliberately 28 GiB. The image includes
		// fuse-overlayfs and the guest kernel has FUSE built in; use the
		// rootless COW snapshotter so committing a layer does not scan/copy the
		// complete native snapshot tree after every RUN instruction.
		"--oci-worker-snapshotter", buildkitSnapshotter(m),
		"--oci-worker-net", "host",
	}
	// ADR-20261110210000 slice 3j-3: vmmd may serve this build its app's
	// private registries as loopback mirrors; the guest holds no password.
	privateMirrors, mirrorErr := buildRegistryMirrors(m)
	if mirrorErr != nil {
		return writeAndPoweroff(m, mirrorErr, "")
	}
	if mirrorErr := startBuildRegistryForwarders(privateMirrors); mirrorErr != nil {
		return writeAndPoweroff(m, mirrorErr, "")
	}
	// ADR-20261025114554: BuildKit tries the operator's Docker Hub mirrors
	// before Docker Hub, which limits anonymous pulls per IP.
	if len(m.DockerHubMirrors) > 0 || len(privateMirrors) > 0 {
		config, err := buildkitRegistryConfig(m.DockerHubMirrors, privateMirrors)
		if err != nil {
			return writeAndPoweroff(m, fmt.Errorf("buildkit mirror config: %w", err), "")
		}
		if err := os.MkdirAll(filepath.Dir(buildkitConfigPath), 0o755); err != nil {
			return writeAndPoweroff(m, fmt.Errorf("buildkit config dir: %w", err), "")
		}
		if err := os.WriteFile(buildkitConfigPath, []byte(config), 0o644); err != nil {
			return writeAndPoweroff(m, fmt.Errorf("write buildkit config: %w", err), "")
		}
		buildkitArgs = append(buildkitArgs, "--config", buildkitConfigPath)
	}
	var buildkitLog bytes.Buffer
	bk := exec.Command(
		"/usr/bin/unshare",
		rootlessBuildkitUnshareArgs(append([]string{"/usr/local/bin/buildkitd"}, buildkitArgs...)...)...,
	)
	// Keep the daemon and its rootless worker tree in a private process group so
	// the timeout path can terminate BuildKit descendants before powering off.
	bk.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// BuildKit uses both the user namespace probe and USER when selecting its
	// rootless defaults. guest-init is PID 1 and can inherit a stale USER value
	// from the host-side launch environment, so make the mapped namespace root
	// unambiguous while keeping the worker's rootless flag explicit above.
	bk.Env = builderEnv("USER=root", "HOME=/root")
	// Keep the full daemon trace in the durable build marker while mirroring
	// it to the VM console. A rootless solve can spend minutes in an image
	// fetch/unpack step; without the console mirror the host only sees a hot
	// Firecracker process and cannot distinguish progress from a deadlock.
	bk.WaitDelay = 2 * time.Second
	// The console is the customer's build log: drop buildkitd's debug
	// entries and stack frames there. buildkitLog keeps them for the
	// start-failure tail.
	bk.Stdout = io.MultiWriter(newBuildkitConsoleFilter(os.Stdout), &buildkitLog)
	bk.Stderr = io.MultiWriter(newBuildkitConsoleFilter(os.Stderr), &buildkitLog)
	if err := bk.Start(); err != nil {
		return writeAndPoweroff(m, fmt.Errorf("start buildkitd: %w", err), tailOf(buildkitLog.Bytes(), m.LogTailBytes))
	}
	clock.stage("buildkit-started")
	bkDone := make(chan error, 1)
	go func() { bkDone <- bk.Wait(); close(bkDone) }()
	stopBuildkit := sync.OnceFunc(func() { stopBuildDaemon(bk, bkDone) })
	defer stopBuildkit()
	finish := func(err error, tail string) error {
		stopBuildkit()
		return writeAndPoweroffTimed(m, err, tail, clock.timings())
	}
	// A cold BuildKit on nested KVM can need more than five seconds to
	// initialize its rootless worker. Use the same bounded minute as the
	// subsequent worker readiness RPC; keep polling so fast boots pay no delay.
	startupDeadline := time.Now().Add(time.Minute)
	for time.Now().Before(startupDeadline) {
		if _, err := os.Stat(buildkitSocketPath); err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if _, err := os.Stat(buildkitSocketPath); err != nil {
		return finish(fmt.Errorf("buildkitd socket never appeared: %w", err), tailOf(buildkitLog.Bytes(), m.LogTailBytes))
	}
	clock.stage("buildkit-socket")
	checkCtx, checkCancel := context.WithTimeout(context.Background(), 60*time.Second)
	check := exec.CommandContext(checkCtx, "/usr/local/bin/buildctl", "debug", "workers")
	check.Env = builderEnv("BUILDKIT_HOST=unix:///run/buildkit/buildkitd.sock")
	workerOut, workerErr := check.CombinedOutput()
	checkCancel()
	if workerErr != nil {
		diagnostic := append(append([]byte(nil), buildkitLog.Bytes()...), []byte(workerErr.Error()+"\n")...)
		diagnostic = append(diagnostic, workerOut...)
		// A worker can fail after the socket is created but before the gRPC
		// readiness call observes it. Wait briefly so BuildKit's fatal exit
		// status is included in the build marker instead of reporting only
		// the client-side closed-socket error.
		_ = bk.Process.Signal(syscall.SIGQUIT)
		select {
		case waitErr := <-bkDone:
			time.Sleep(100 * time.Millisecond)
			diagnostic = append(diagnostic, buildkitLog.Bytes()...)
			diagnostic = append(diagnostic, []byte(fmt.Sprintf("buildkitd exit: %v\n", waitErr))...)
		case <-time.After(2 * time.Second):
			_ = bk.Process.Kill()
			select {
			case waitErr := <-bkDone:
				diagnostic = append(diagnostic, []byte(fmt.Sprintf("buildkitd exit after kill: %v\n", waitErr))...)
			case <-time.After(1 * time.Second):
				diagnostic = append(diagnostic, []byte("buildkitd exit: wait timeout\n")...)
			}
		}
		return finish(fmt.Errorf("buildkitd readiness: %w (%s)", workerErr, workerOut), tailOf(diagnostic, m.LogTailBytes))
	}
	clock.stage("buildkit-ready")

	if m.DevWatchCommand != "" && m.Framework == api.FrameworkDockerfile {
		return finish(errDevWatchUnsupported("watch mode needs an app Gregale builds without a Dockerfile; write a development stage in your Dockerfile instead"), "")
	}
	if m.Framework != api.FrameworkDockerfile && strings.TrimSpace(m.RuntimeBaseRef) == "" {
		return finish(fmt.Errorf("missing runtime_base_ref for %s build", m.Framework), "")
	}
	if err := checkGoCommand(m); err != nil {
		return finish(err, "")
	}
	var restoreRailpackConfig func() error
	if m.Framework != api.FrameworkDockerfile {
		var err error
		restoreRailpackConfig, err = prepareRailpackConfig(m)
		if err != nil {
			return finish(fmt.Errorf("prepare Railpack runtime base: %w", err), "")
		}
	}

	secretEnv, secretErr := buildSecretEnv(m)
	if secretErr == nil {
		secretErr = writeInlineDockerfile(m, buildInlineDockerfileDir)
	}
	if secretErr != nil {
		if restoreRailpackConfig != nil {
			_ = restoreRailpackConfig()
		}
		return finish(secretErr, "")
	}

	// 3. Pick the build command.
	argv := buildArgv(m)

	// 3. Run with a wall-clock timeout (we already get OOM protection from
	//    cgroup v2 memory.max on the Firecracker config — see spec §11).
	timeoutSec := m.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = api.BuildTimeoutSeconds
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()

	cmd := exec.Command(argv[0], argv[1:]...)
	// Railpack/buildctl can leave descendants holding stdout/stderr or FUSE
	// mounts after the context deadline. Kill the whole build process group and
	// bound the wait so writeAndPoweroff always runs even if a descendant is
	// stuck in an uninterruptible FUSE wait.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Dir = m.Workdir
	// Railpack is a BuildKit frontend too; both it and buildctl need the
	// daemon address in their environment. Keeping this unconditional avoids
	// the misleading success path where Railpack detects the app and only
	// fails once it starts its install step.
	// BuildKit v0.31.x tears down a session after a single 15-second health
	// check timeout. A slow bare-metal guest can legitimately spend several
	// minutes importing a remote layer, so use the upstream custom-header
	// contract through the patched buildctl client. Five minutes is still a
	// bounded liveness check and the build wall-clock timeout remains the outer
	// safety limit.
	cmd.Env = append(builderEnv(
		"USER=root",
		"HOME=/root",
		"TMPDIR=/tmp",
		"BUILDKIT_HOST=unix:///run/buildkit/buildkitd.sock",
		"BUILDKIT_SESSION_HEALTH_TIMEOUT_MS=300000",
	), secretEnv...)
	var buf bytes.Buffer
	stdoutConsole, stderrConsole := newBuildOutputFilter(os.Stdout), newBuildOutputFilter(os.Stderr)
	cmd.Stdout = io.MultiWriter(stdoutConsole, &buf)
	cmd.Stderr = io.MultiWriter(stderrConsole, &buf)
	clock.stage("build-command")
	buildStarted := time.Now()
	if err := cmd.Start(); err != nil {
		if restoreRailpackConfig != nil {
			_ = restoreRailpackConfig()
		}
		return finish(fmt.Errorf("start build command: %w", err), "")
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	var err error
	select {
	case err = <-waitCh:
	case <-ctx.Done():
		killProcessGroup(cmd)
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
		}
		// Use exit 124 for the durable build marker even when the stuck
		// descendant prevents exec.Cmd.Wait from returning.
		err = context.DeadlineExceeded
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		// A stuck descendant may still be writing after a timeout; only a
		// finished command's last partial line is flushed.
		stdoutConsole.Flush()
		stderrConsole.Flush()
	}
	clock.finishBuild(time.Since(buildStarted), buf.Bytes())
	// A failure to reach the registry for a platform-owned image is the
	// platform's, not the customer's (H105).
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && platformPullFailure(buf.Bytes(), m.RuntimeBaseRef) {
		err = builderNetworkError{fmt.Errorf("pull platform image: %w", err)}
	}
	if err == nil && compilerCacheBuild(m) && !deferCacheExport(m) {
		saveCompilerCache(m, func(args []string) ([]byte, error) {
			saveCtx, saveCancel := context.WithTimeout(ctx, api.BuildCompilerCacheSaveTimeout)
			defer saveCancel()
			save := exec.CommandContext(saveCtx, buildctlPath, args...)
			save.Env = cmd.Env
			return save.CombinedOutput()
		})
	}
	// A deferred stop runs after writeAndPoweroff, which never returns on a
	// successful halt. Quiesce the daemon before reading its log and syncing
	// the writable drive so export cannot observe partially written metadata.
	stopBuildkit()
	if seedMounted {
		if seedErr := unmountBuildKitSeed(); seedErr != nil {
			if m.BuildKitSeedOnly && err == nil {
				err = fmt.Errorf("unmount buildkit seed drive: %w", seedErr)
			}
			fmt.Fprintf(os.Stderr, "guest-init: unmount buildkit seed drive: %v\n", seedErr)
		}
	}
	if m.DependencyCache && !deferCacheExport(m) {
		cachePath := filepath.Join(m.OutDir, "cache")
		removed, cacheErr := removeOversizedDependencyCache(cachePath, api.MaxExportedLayerBytes)
		switch {
		case cacheErr != nil:
			fmt.Fprintf(os.Stderr, "guest-init: dependency cache discarded: %v\n", cacheErr)
			_ = os.RemoveAll(cachePath)
		case removed:
			fmt.Fprintf(os.Stderr, "guest-init: dependency cache exceeded %d bytes and was discarded\n", api.MaxExportedLayerBytes)
		}
		finishDependencyCacheInputs(m.OutDir)
	}
	fmt.Printf("guest-init: build command finished, err=%v, output bytes=%d\n", err, buf.Len())
	if buf.Len() > 0 {
		fmt.Printf("--- build output ---\n%s\n--- end build output ---\n", buf.String())
	}
	var combined bytes.Buffer
	if buf.Len() > 0 {
		combined.WriteString("[build]\n")
		combined.WriteString(tailOf(withoutPlatformBuildNoise(buf.Bytes()), m.LogTailBytes/2))
	}
	if err != nil && buildkitLog.Len() > 0 {
		combined.WriteString("\n[buildkitd]\n")
		combined.WriteString(tailOf(buildkitLog.Bytes(), m.LogTailBytes/2))
	}
	if restoreRailpackConfig != nil {
		if restoreErr := restoreRailpackConfig(); restoreErr != nil {
			if err == nil {
				err = fmt.Errorf("restore Railpack config: %w", restoreErr)
			} else {
				err = errors.Join(err, fmt.Errorf("restore Railpack config: %w", restoreErr))
			}
		}
	}
	if err == nil && !m.CacheExportOnly {
		err = exportBuildIssueSourceMaps(m)
	}
	if err == nil && m.KeepWarm {
		// The direct ext4 mount is needed while BuildKit runs, but it must
		// be released before vmmd pauses the guest and exports the drive.
		// A subsequent restored build mounts the same guest device again.
		if unmountErr := syscall.Unmount(builderDriveMount, 0); unmountErr != nil {
			return finish(fmt.Errorf("unmount builder scratch: %w", unmountErr), combined.String())
		}
		writeBuildDone(m, nil, combined.String(), clock.timings())
		guestStage("build-ready")
		return nil
	}
	return finish(err, combined.String())
}

// resetWarmBuilderWorkspace removes only the per-build source/output trees.
// The BuildKit root and /build/cache stay in place so a restored builder keeps
// its dependency state. Paths are constrained below /build because this is a
// guest-side manifest boundary and RemoveAll must never accept an arbitrary
// path.
func resetWarmBuilderWorkspace(buildContext, outDir string) error {
	for _, path := range []string{buildContext, outDir} {
		clean := filepath.Clean(path)
		if clean == "/build" || !strings.HasPrefix(clean, "/build/") {
			return fmt.Errorf("warm builder workspace %q is outside /build", path)
		}
		if err := os.RemoveAll(clean); err != nil {
			return fmt.Errorf("reset warm builder workspace %s: %w", clean, err)
		}
	}
	if err := os.Remove(api.BuildDonePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale build result: %w", err)
	}
	return nil
}

func removeOversizedDependencyCache(root string, maxBytes int64) (bool, error) {
	var total int64
	oversized := false
	err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return fs.SkipAll
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			if maxBytes > 0 && info.Size() > maxBytes-total {
				oversized = true
				return fs.SkipAll
			}
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if oversized {
		return true, os.RemoveAll(root)
	}
	return false, nil
}

// buildkitSocketPath is where the builder's buildkitd listens.
const buildkitSocketPath = "/run/buildkit/buildkitd.sock"

// removeStaleSocket removes a socket file a previous boot left behind. A cache
// export run boots on the drive its build left (ADR-20261029171525), and that
// build's buildkitd was killed without unlinking its socket. The readiness
// wait takes the socket's existence as the daemon's first sign of life, so a
// stale one let buildctl dial before the new daemon listened.
func removeStaleSocket(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale socket %s: %w", path, err)
	}
	return nil
}

// stopBuildDaemon stops writers before syncing the export drive. Bound the wait
// because a broken FUSE mount can leave a worker in an uninterruptible syscall.
func stopBuildDaemon(cmd *exec.Cmd, done <-chan error) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		fmt.Fprintln(os.Stderr, "guest-init: buildkitd did not reap within shutdown budget")
	}
}

// probeBuilderWorkspace verifies the exact user/mount namespace boundary used
// by BuildKit before starting the daemon. The builder root is deliberately on
// the writable VM drive; a namespace-specific EACCES here otherwise gets
// reduced to BuildKit's generic "mkdir ... permission denied" message.
func probeBuilderWorkspace(buildkitRoot string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	probe := exec.Command(
		"/usr/bin/unshare",
		rootlessBuildkitUnshareArgs(
			"/bin/sh",
			"-c",
			`id; stat -c '%n mode=%a uid=%u gid=%g' /build "$1"; mkdir -p "$1/.probe"; touch "$1/.probe/write"; rm -rf "$1/.probe"`,
			"faas-builder-workspace",
			buildkitRoot,
		)...,
	)
	probe.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	probe.Env = builderEnv()
	var out bytes.Buffer
	probe.Stdout = &out
	probe.Stderr = &out
	if err := probe.Start(); err != nil {
		return out.String(), err
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- probe.Wait() }()
	select {
	case err := <-waitCh:
		if err != nil {
			return out.String(), err
		}
		return out.String(), nil
	case <-ctx.Done():
		_ = syscall.Kill(-probe.Process.Pid, syscall.SIGKILL)
		select {
		case <-waitCh:
		case <-time.After(time.Second):
		}
		return out.String(), ctx.Err()
	}
}

// rootlessBuildkitUnshareArgs creates the user and mount namespaces used by
// the real builder. Mapping only the invoking UID/GID to namespace root
// (the portable `-U -r -m -f` form) leaves image-owned IDs such as GID 42
// unmapped. BuildKit then fails while unpacking otherwise valid layers with
// `lchown ... invalid argument`. The builder image deliberately ships
// util-linux plus newuidmap/newgidmap and a bounded subordinate-ID range, so
// ask unshare to map that range as well as the current root identity.
func rootlessBuildkitUnshareArgs(command ...string) []string {
	args := []string{
		"--user",
		"--map-auto",
		"--map-root-user",
		"--mount",
		"--fork",
	}
	return append(args, command...)
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		_ = cmd.Process.Kill()
	}
}

// ensureFuseDevice creates the standard FUSE character device when devtmpfs
// did not populate it. Firecracker does not emulate a PCI device for FUSE;
// the guest kernel provides the driver directly, so this node is sufficient
// when CONFIG_FUSE_FS is enabled. If the kernel lacks FUSE, return the exact
// device error and let the build marker classify it instead of hiding the
// rootless snapshotter failure.
func ensureFuseDevice() error {
	const fusePath = "/dev/fuse"
	if _, err := os.Stat(fusePath); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syscall.Mknod(fusePath, syscall.S_IFCHR|0o600, int(unix.Mkdev(10, 229))); err != nil {
		return err
	}
	return nil
}

// flattenSingleSourceDir normalizes the common archive shape produced by the
// CLI, where every source entry is under one directory (for example
// hello-node/package.json). The host detector accepts that shape as the
// project root, so the guest must expose the same view to Railpack after
// extraction. Archives that already contain root files are left unchanged.
func flattenSingleSourceDir(workdir string) error {
	entries, err := os.ReadDir(workdir)
	if err != nil {
		return err
	}
	if len(entries) != 1 || !entries[0].IsDir() {
		return nil
	}
	root := filepath.Join(workdir, entries[0].Name())
	children, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, child := range children {
		if err := os.Rename(filepath.Join(root, child.Name()), filepath.Join(workdir, child.Name())); err != nil {
			return fmt.Errorf("move %s: %w", child.Name(), err)
		}
	}
	if err := os.Remove(root); err != nil {
		return fmt.Errorf("remove archive root: %w", err)
	}
	return nil
}

// prepareRailpackConfig injects the platform-selected runtime base into the
// source project for the duration of `railpack prepare`. Railpack's prepare
// command only reads railpack.json from the project root; without this small
// transactional overlay it silently generates a plan FROM railpack-runtime,
// while imaged later expects the pinned Gregale runner base.
//
// Customer configuration is preserved byte-for-byte and restored before the
// BuildKit solve starts, so the generated platform-only setting cannot leak
// into the OCI context or alter a later retry. A symlink at this path is
// rejected to keep the generated write inside the extracted source tree.
func prepareRailpackConfig(m api.BuildManifest) (func() error, error) {
	path := filepath.Join(m.Workdir, "railpack.json")
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s must not be a symlink", path)
	}

	existed := err == nil
	originalMode := os.FileMode(0o644)
	var original []byte
	if existed {
		originalMode = info.Mode().Perm()
		original, err = os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
	}

	config := map[string]any{}
	generatedFunctionStart := false
	if existed && len(strings.TrimSpace(string(original))) > 0 {
		if err := json.Unmarshal(original, &config); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
	}
	deploy, err := nestedObject(config, "deploy")
	if err != nil {
		return nil, fmt.Errorf("parse %s deploy: %w", path, err)
	}
	base, err := nestedObject(deploy, "base")
	if err != nil {
		return nil, fmt.Errorf("parse %s deploy.base: %w", path, err)
	}
	base["image"] = m.RuntimeBaseRef
	if packageName, version := railpackRuntimePackage(m.Runtime); packageName != "" {
		packages, objectErr := nestedObject(config, "packages")
		if objectErr != nil {
			return nil, fmt.Errorf("parse %s packages: %w", path, objectErr)
		}
		packages[packageName] = version
	}
	if m.Function && functionSourceNeedsCopyOnlyPlan(m) {
		// Railpack's language providers intentionally require a package/dependency
		// manifest, while Gregale functions also support a single handler file.
		// Give that source shape an explicit plan: start from the pinned runtime
		// base and copy the source into /app. imaged replaces the placeholder
		// start command with the function runner contract.
		if _, configured := config["provider"]; !configured {
			config["provider"] = "shell"
			startPath := filepath.Join(m.Workdir, "start.sh")
			if _, statErr := os.Lstat(startPath); errors.Is(statErr, os.ErrNotExist) {
				if writeErr := os.WriteFile(startPath, []byte("#!/bin/sh\nexec /bin/true\n"), 0o755); writeErr != nil {
					return nil, fmt.Errorf("write function build start script: %w", writeErr)
				}
				generatedFunctionStart = true
			} else if statErr != nil {
				return nil, fmt.Errorf("stat function build start script: %w", statErr)
			}
			steps, objectErr := nestedObject(config, "steps")
			if objectErr != nil {
				return nil, fmt.Errorf("parse %s steps: %w", path, objectErr)
			}
			build, objectErr := nestedObject(steps, "build")
			if objectErr != nil {
				return nil, fmt.Errorf("parse %s steps.build: %w", path, objectErr)
			}
			build["inputs"] = []any{
				map[string]any{"image": m.RuntimeBaseRef},
				map[string]any{"local": true, "include": []any{"."}},
			}
			deploy["startCommand"] = api.FunctionBuildStartCommand
		}
	}
	// imaged starts every function through its runner, never the image's
	// start command. Without one Railpack printed its "No start command"
	// advice, with Railway docs and RAILPACK_* variables, into every function
	// deploy (prod hunt r38). This covers functions with a package manifest
	// too, which the copy-only branch above does not. Railpack puts the
	// placeholder in the image config in place of its Go provider's ./out,
	// so imaged reads it back as /app/out for Go functions
	// (pkg/imaged goFunctionExecutable).
	if m.Function {
		if _, configured := deploy["startCommand"]; !configured {
			deploy["startCommand"] = api.FunctionBuildStartCommand
		}
	}
	if err := functionImageRailpackConfig(config, m); err != nil {
		return nil, err
	}
	if err := devWatchRailpackConfig(config, m); err != nil {
		return nil, err
	}
	// Alpine runner bases and base-minimal cannot execute Railpack's default
	// apt install phase. Preserve an explicit customer list, but make the
	// platform default empty for musl runtimes and minimal scratch bases.
	// A shared runner base ships the libraries Railpack's default apt step
	// installs (libatomic1), and system packages outside /app keep an app
	// off the /app-only layer (H10-140). A Python app's platform default stays
	// what it was on its own minimal base, and Wolfi's runner-python313 has no
	// apt (ADR-1500 amendment 2).
	if isAlpineRuntime(m.Runtime) || m.Runtime == "" || m.SharedRuntime || strings.Contains(m.RuntimeBaseRef, "base-minimal") {
		if _, ok := deploy["aptPackages"]; !ok {
			deploy["aptPackages"] = []any{}
		}
	}

	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", path, err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, originalMode); err != nil {
		return nil, fmt.Errorf("write %s: %w", path, err)
	}
	if existed {
		if err := os.Chmod(path, originalMode); err != nil {
			return nil, fmt.Errorf("restore mode %s: %w", path, err)
		}
	}

	return func() error {
		var restoreErr error
		if generatedFunctionStart {
			restoreErr = os.Remove(filepath.Join(m.Workdir, "start.sh"))
			if errors.Is(restoreErr, os.ErrNotExist) {
				restoreErr = nil
			}
		}
		if existed {
			if err := os.WriteFile(path, original, originalMode); err != nil {
				return errors.Join(restoreErr, err)
			}
			return errors.Join(restoreErr, os.Chmod(path, originalMode))
		}
		return errors.Join(restoreErr, os.Remove(path))
	}, nil
}

// functionSourceNeedsCopyOnlyPlan reports whether Railpack 0.38 lacks the
// marker it needs to select the runtime provider. Function runtime selection
// is already explicit in the API, so these markerless source shapes need only
// be copied over the corresponding pinned runtime base.
func functionSourceNeedsCopyOnlyPlan(m api.BuildManifest) bool {
	var markers []string
	switch m.Framework {
	case api.FrameworkRailpackNode:
		markers = []string{"package.json"}
	case api.FrameworkRailpackPython:
		markers = []string{
			"main.py", "app.py", "start.py", "bot.py", "hello.py", "server.py",
			"requirements.txt", "pyproject.toml", "Pipfile",
		}
	default:
		return false
	}
	for _, marker := range markers {
		if info, err := os.Stat(filepath.Join(m.Workdir, marker)); err == nil && !info.IsDir() {
			return false
		}
	}
	return true
}

func railpackRuntimePackage(runtime string) (string, string) {
	switch runtime {
	case "node22":
		return "node", "22"
	case "node24":
		return "node", "24"
	case "python312":
		return "python", "3.12"
	case "python313":
		return "python", "3.13"
	case "go124", "go124-alpine":
		return "go", api.GoBuildToolchain
	default:
		return "", ""
	}
}

func nestedObject(parent map[string]any, key string) (map[string]any, error) {
	if value, ok := parent[key]; ok {
		object, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s must be an object", key)
		}
		return object, nil
	}
	object := map[string]any{}
	parent[key] = object
	return object, nil
}

func isAlpineRuntime(runtime string) bool {
	return runtime == "node22" || runtime == "go124-alpine"
}

// seedBuildEntropy injects a fresh seed staged by builderd into the guest
// kernel's entropy pool before BuildKit starts. BuildKit generates an RSA
// proxy CA during startup; without this step a cold Firecracker guest can
// block indefinitely in crypto/rand/getrandom despite having virtio-rng
// attached.
func seedBuildEntropy() error {
	seed, err := os.ReadFile(api.BuildEntropyPath)
	if err != nil {
		return fmt.Errorf("read build entropy seed: %w", err)
	}
	if err := addHostEntropy(seed); err != nil {
		return fmt.Errorf("seed build entropy: %w", err)
	}
	if err := os.Remove(api.BuildEntropyPath); err != nil {
		return fmt.Errorf("remove build entropy seed: %w", err)
	}
	return nil
}

// railpackFrontendRef must match RAILPACK_VERSION in
// images/builder-base.Dockerfile. Pin the multi-architecture index so the
// builder's plan generator and BuildKit frontend cannot drift independently
// when upstream moves the latest tag.
const railpackFrontendRef = "ghcr.io/railwayapp/railpack-frontend:v0.46.1@sha256:b496b103f716c43992c61bb525411f505942136811c336b30329421a038a59ef"

// buildArgv constructs the build-engine argv for one BuildManifest. The
// Dockerfile framework uses buildctl directly. Railpack first prepares its
// BuildKit plan, then the Railpack frontend is invoked with buildctl and an
// OCI exporter. Keeping the exporter in BuildKit avoids Railpack's local
// filesystem exporter, which copies a complete runtime tree into a directory
// before builderd can consume it.
//
// Extracted from runBuild so the table-driven TestBuildArgv can pin the wire
// shape without spinning up a builder VM.
func buildArgv(m api.BuildManifest) []string {
	contextDir := manifestBuildContext(m)
	switch m.Framework {
	case api.FrameworkDockerfile:
		argv := []string{
			"/usr/local/bin/buildctl", "--addr", "unix:///run/buildkit/buildkitd.sock", "build",
			"--frontend", "dockerfile.v0",
			"--local", "context=" + contextDir,
			"--local", "dockerfile=" + buildDockerfileDir(m),
		}
		if m.BuildDependencyDigest != "" {
			argv = append(argv, "--no-cache")
		}
		if m.DockerfilePath != "" && m.DockerfileBuild.InlineDockerfile() == "" {
			argv = append(argv, "--opt", "filename="+m.DockerfilePath)
		}
		if m.DockerfileBuild != nil && m.DockerfileBuild.Target != "" {
			argv = append(argv, "--opt", "target="+m.DockerfileBuild.Target)
		}
		// Compose build arguments (ADR-20261019142544); a reviewed public
		// build URL of the same name replaces the argument.
		for _, key := range m.DockerfileBuild.ArgNames() {
			if _, reviewed := m.PublicBuildURLs[key]; !reviewed {
				argv = append(argv, "--opt", "build-arg:"+key+"="+m.DockerfileBuild.Args[key])
			}
		}
		// Build secrets (ADR-20261022185329): buildctl reads each value from
		// its own environment, set by runBuildOnce; argv carries names only.
		if m.DockerfileBuild != nil {
			for i, secret := range m.DockerfileBuild.Secrets {
				argv = append(argv, "--secret", "id="+secret.ID+",env="+buildSecretEnvName(i))
			}
			// build.ssh (ADR-20261207173000): buildctl loads each key file
			// into the agent it forwards for that id.
			for i, key := range m.DockerfileBuild.SSH {
				argv = append(argv, "--ssh", key.ID+"="+buildSSHKeyPath(i))
			}
			// build.cache_from, network, extra_hosts, shm_size, ulimits and
			// labels (ADR-20261208130000).
			argv = append(argv, m.DockerfileBuild.BuildKitArgs()...)
			// build.additional_contexts (ADR-20261209090000).
			argv = append(argv, buildContextArgs(m)...)
		}
		for _, key := range publicBuildURLKeys(m.PublicBuildURLs) {
			argv = append(argv, "--opt", "build-arg:"+key+"="+m.PublicBuildURLs[key])
		}
		if m.DependencyCacheImport {
			argv = append(argv, "--import-cache", "type=local,src=/build/cache")
		}
		if m.DependencyCache && !deferCacheExport(m) {
			argv = append(argv, "--export-cache", dependencyCacheExport(m))
		}
		if m.CacheExportOnly {
			return argv
		}
		return append(argv, "--output", "type=oci,dest="+m.OutDir+"/image.tar"+layerCompressionAttrs(m))
	}
	// Railpack plans local COPY paths relative to the directory passed to
	// prepare. A repository-wide context would copy a different package.json
	// (and sources) when building a selected workspace. Dockerfiles above keep
	// their explicit repository context for cross-directory COPY instructions.
	contextDir = m.Workdir
	planDir := filepath.Dir(m.OutDir)
	planPath := filepath.Join(planDir, "railpack-plan.json")
	infoPath := filepath.Join(planDir, "railpack-info.json")
	prepare := strings.Join([]string{
		"/usr/local/bin/railpack", "prepare", shellQuote(m.Workdir),
		"--plan-out", shellQuote(planPath),
		"--info-out", shellQuote(infoPath),
	}, " ")
	goCommand, goCommandEnv := railpackGoCommand(m)
	prepare += goCommand
	if compilerCacheBuild(m) {
		// First, while the plan is Railpack's own. Never fails the build.
		prepare += " && { " + dependencyInputsHelperEnv + "=" + compilerCacheHelperValue + " /proc/1/exe " +
			shellQuote(planPath) + " /build/cache || true; }"
	}
	if nextStandaloneBuild(m) {
		// Never fails the build; see runNextStandalone.
		prepare += " && { " + dependencyInputsHelperEnv + "=" + nextStandaloneHelperValue + " /proc/1/exe " +
			shellQuote(planPath) + " " + shellQuote(m.Workdir) + " " + strconv.Itoa(m.AppLayerMaxMB) + " || true; }"
	}
	if nextDeploymentBuild(m) {
		// Never fails the build; see runNextDeploymentID.
		prepare += " && { " + dependencyInputsHelperEnv + "=" + nextDeploymentHelperValue + " /proc/1/exe " +
			shellQuote(planPath) + " " + shellQuote(m.Workdir) + " " + shellQuote(m.NextDeploymentID) + " || true; }"
	}
	if nodeTraceBuild(m) {
		// After the Next.js stamp, which the trace leaves to Next; never
		// fails the build (runNodeTrace).
		if script, err := writeNodeTraceScript(planPath, m.NodeTraceScript); err != nil {
			fmt.Fprintf(os.Stderr, "Node dependency trace not applied: %v\n", err)
		} else {
			prepare += " && { " + dependencyInputsHelperEnv + "=" + nodeTraceHelperValue + " /proc/1/exe " +
				shellQuote(planPath) + " " + shellQuote(m.Workdir) + " " + shellQuote(script) + " " +
				shellQuote(m.StartCommand) + " " + shellQuote(m.ReleaseCommand) + " || true; }"
		}
	}
	if len(m.PublicBuildURLs) > 0 || m.BuildDependencyDigest != "" {
		prepare += " && " + dependencyInputsHelperEnv + "=" + publicBuildURLsHelperValue + " /proc/1/exe " + shellQuote(planPath)
	}
	// Keep mise out of the app image (ADR-20261213190000). Never fails the
	// build: an unrewritten plan only keeps the binary.
	prepare += " && { " + dependencyInputsHelperEnv + "=" + miseRuntimeHelperValue + " /proc/1/exe " + shellQuote(planPath) + " " +
		shellQuote(m.StartCommand) + " " + shellQuote(m.ReleaseCommand) + " || true; }"
	if m.CacheExportOnly {
		// Solve the plan the deferred run built, not a fresh one, so every
		// step hits the BuildKit state it left on this drive.
		prepare = "test -f " + shellQuote(planPath)
	}
	build := strings.Join([]string{
		"/usr/local/bin/buildctl", "--addr", "unix:///run/buildkit/buildkitd.sock", "build",
		"--frontend", "gateway.v0",
		"--opt", "source=" + railpackFrontendRef,
		"--opt", "filename=railpack-plan.json",
		"--local", "context=" + shellQuote(contextDir),
		"--local", "dockerfile=" + shellQuote(planDir),
	}, " ")
	if goCommandEnv != "" {
		// Railpack lists each --env value as a plan secret its steps mount,
		// and BuildKit refuses a build whose secret is missing.
		build += " --secret id=" + railpackGoBinEnv + ",env=" + railpackGoBinEnv
		prepare = goCommandEnv + prepare
	}
	if m.DependencyCacheImport {
		build += " --import-cache " + shellQuote("type=local,src=/build/cache")
	}
	// The compression attributes are shell-safe literals; appended unquoted
	// they join the quoted destination into one buildctl argument.
	output := " --output type=oci,dest=" + shellQuote(filepath.Join(m.OutDir, "image.tar")) + layerCompressionAttrs(m) + " --progress plain"
	if m.IssueSourceMaps != nil {
		// Both exporters consume the same final LLB result; source directories
		// and intermediate stages cannot describe the deployed bundle bytes.
		output += " --output " + shellQuote("type=local,dest="+buildIssueSourceMapRootfs)
	}
	if m.CacheExportOnly {
		output = " --progress plain"
	}
	if !m.DependencyCache {
		return []string{"/bin/sh", "-c", "set -x; " + prepare + " && exec " + build + output}
	}
	if m.CacheExportOnly {
		return []string{"/bin/sh", "-c", "set -x; " + prepare + " && exec " + build + " --export-cache " + shellQuote(dependencyCacheExport(m)) + output}
	}
	// "$@" carries --export-cache. Once the plan exists, a re-executed
	// guest-init (runDependencyCacheInputs) answers "keep" when the imported
	// cache came from the same plan and install inputs; anything else exports.
	check := dependencyInputsHelperEnv + "=" + dependencyInputsHelperValue + " /proc/1/exe " + strings.Join([]string{
		shellQuote(planPath), shellQuote(m.Workdir), shellQuote("/build/cache"), shellQuote(m.OutDir),
	}, " ")
	if deferCacheExport(m) {
		// The check still runs: it leaves either the keep marker or the
		// digest of the inputs the owed export covers.
		return []string{"/bin/sh", "-c", "set -x; " + prepare + " && { " + check + " >/dev/null || true; } && exec " + build + output}
	}
	choose := `case "$(` + check + `)" in keep) set -- ;; *) set -- --export-cache ` + shellQuote(dependencyCacheExport(m)) + " ;; esac"
	return []string{"/bin/sh", "-c", "set -x; " + prepare + " && " + choose + " && exec " + build + ` "$@"` + output}
}

// buildkitSnapshotter returns BuildKit's worker snapshotter: fuse-overlayfs
// when the manifest names none. With BuildKitSnapshotterAuto, which builderd
// sends by default (ADR-20261029105325), rootless
// BuildKit prefers kernel overlayfs, whose layer diffs read only the overlay
// upper directory, and falls back to fuse-overlayfs, then native, when the
// kernel refuses an unprivileged overlay mount. A FUSE snapshotter sends every
// file operation of a dependency install through a userspace daemon and diffs
// each layer by walking both trees. The builder VM is the sandbox (ADR-003),
// so a kernel overlay mount inside it adds no reach beyond the VM.
func buildkitSnapshotter(m api.BuildManifest) string {
	if m.BuildKitSnapshotter == api.BuildKitSnapshotterAuto {
		return "auto"
	}
	return "fuse-overlayfs"
}

// layerCompressionAttrs returns the BuildKit exporter attributes that switch
// a build's layers from gzip to zstd (builderd's FAAS_BUILD_LAYER_ZSTD), or ""
// to keep gzip.
// force-compression stays off, so layers inherited from a gzip base image are
// reused as they are rather than recompressed.
func layerCompressionAttrs(m api.BuildManifest) string {
	if m.LayerCompression != api.BuildLayerCompressionZstd {
		return ""
	}
	return ",compression=zstd"
}

// deferCacheExport reports whether this build leaves its dependency-cache
// export to a CacheExportOnly run (ADR-20261029171525). A warm builder keeps
// its drive for its own snapshot. A Dockerfile build with selected
// dependencies runs with --no-cache, so a second solve would rebuild every
// step; both export inline.
func deferCacheExport(m api.BuildManifest) bool {
	return m.DependencyCache && m.DeferCacheExport && !m.CacheExportOnly && !m.KeepWarm &&
		(m.Framework != api.FrameworkDockerfile || m.BuildDependencyDigest == "")
}

// dependencyCacheExport is the app-scoped BuildKit cache exporter. mode=max
// writes every layer, so its compression decides most of the export time.
func dependencyCacheExport(m api.BuildManifest) string {
	return "type=local,dest=/build/out/cache,mode=max" + layerCompressionAttrs(m)
}

func manifestBuildContext(m api.BuildManifest) string {
	if m.BuildContext != "" {
		return m.BuildContext
	}
	return m.Workdir
}

// shellQuote quotes a path embedded in the small prepare/build command above.
// The paths are platform-generated today, but keeping this boundary explicit
// prevents a future manifest field from becoming shell syntax accidentally.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func builderEnv(extra ...string) []string {
	env := make([]string, 0, len(os.Environ())+len(extra)+1)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "PATH=") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "PATH="+builderPATH)
	return append(env, extra...)
}

// packageRailpackOCI converts Railpack's local rootfs exporter into the OCI
// image-layout tarball consumed by builderd/imaged. Railpack intentionally
// exports a directory, while the rest of the platform contract is an OCI
// layout archive at /build/out/image.tar.
//
//nolint:unused // retained as a fallback for older Railpack exporters.
func packageRailpackOCI(rootfsDir, imagePath string) error {
	layerFile, err := os.CreateTemp(filepath.Dir(imagePath), ".railpack-layer-*.tar")
	if err != nil {
		return fmt.Errorf("create railpack layer: %w", err)
	}
	layerPath := layerFile.Name()
	defer func() {
		_ = layerFile.Close()
		_ = os.Remove(layerPath)
	}()

	hash := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(layerFile, hash))
	if err := filepath.Walk(rootfsDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == rootfsDir {
			return nil
		}
		rel, err := filepath.Rel(rootfsDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		var linkName string
		if info.Mode()&os.ModeSymlink != 0 {
			linkName, err = os.Readlink(path)
			if err != nil {
				return err
			}
		}
		header, err := tar.FileInfoHeader(info, linkName)
		if err != nil {
			return err
		}
		header.Name = rel
		header.ModTime = time.Unix(0, 0)
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		in, err := os.Open(path) //nolint:forbidigo // path is inside the guest build workspace.
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(tw, in)
		closeErr := in.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}); err != nil {
		_ = tw.Close()
		return fmt.Errorf("walk railpack rootfs: %w", err)
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("close railpack layer: %w", err)
	}
	if err := layerFile.Sync(); err != nil {
		return fmt.Errorf("sync railpack layer: %w", err)
	}
	if err := layerFile.Close(); err != nil {
		return fmt.Errorf("close railpack layer file: %w", err)
	}
	layerInfo, err := os.Stat(layerPath)
	if err != nil {
		return fmt.Errorf("stat railpack layer: %w", err)
	}
	layerDigest := "sha256:" + hex.EncodeToString(hash.Sum(nil))

	config := struct {
		Architecture string   `json:"architecture"`
		OS           string   `json:"os"`
		Config       struct{} `json:"config"`
		RootFS       struct {
			Type    string   `json:"type"`
			DiffIDs []string `json:"diff_ids"`
		} `json:"rootfs"`
	}{Architecture: "amd64", OS: "linux"}
	config.RootFS.Type = "layers"
	config.RootFS.DiffIDs = []string{layerDigest}
	configBytes, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("marshal railpack config: %w", err)
	}
	configDigest := digestBytes(configBytes)
	configName := "blobs/sha256/" + strings.TrimPrefix(configDigest, "sha256:")

	manifest := struct {
		SchemaVersion int    `json:"schemaVersion"`
		MediaType     string `json:"mediaType"`
		Config        struct {
			MediaType string `json:"mediaType"`
			Digest    string `json:"digest"`
			Size      int64  `json:"size"`
		} `json:"config"`
		Layers []struct {
			MediaType string `json:"mediaType"`
			Digest    string `json:"digest"`
			Size      int64  `json:"size"`
		} `json:"layers"`
	}{SchemaVersion: 2, MediaType: "application/vnd.oci.image.manifest.v1+json"}
	manifest.Config.MediaType = "application/vnd.oci.image.config.v1+json"
	manifest.Config.Digest = configDigest
	manifest.Config.Size = int64(len(configBytes))
	manifest.Layers = append(manifest.Layers, struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	}{MediaType: "application/vnd.oci.image.layer.v1.tar", Digest: layerDigest, Size: layerInfo.Size()})
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("marshal railpack manifest: %w", err)
	}
	manifestDigest := digestBytes(manifestBytes)
	manifestName := "blobs/sha256/" + strings.TrimPrefix(manifestDigest, "sha256:")
	indexBytes, err := json.Marshal(struct {
		SchemaVersion int `json:"schemaVersion"`
		Manifests     []struct {
			MediaType string `json:"mediaType"`
			Digest    string `json:"digest"`
			Size      int64  `json:"size"`
		} `json:"manifests"`
	}{SchemaVersion: 2, Manifests: []struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	}{{MediaType: "application/vnd.oci.image.manifest.v1+json", Digest: manifestDigest, Size: int64(len(manifestBytes))}}})
	if err != nil {
		return fmt.Errorf("marshal railpack index: %w", err)
	}

	imageFile, err := os.Create(imagePath)
	if err != nil {
		return fmt.Errorf("create OCI image: %w", err)
	}
	closeImage := func() error { return imageFile.Close() }
	imageTar := tar.NewWriter(imageFile)
	writeBytes := func(name string, data []byte) error {
		if err := imageTar.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
			return err
		}
		_, err := imageTar.Write(data)
		return err
	}
	if err := writeBytes("oci-layout", []byte(`{"imageLayoutVersion":"1.0.0"}`)); err != nil {
		_ = closeImage()
		return fmt.Errorf("write OCI layout: %w", err)
	}
	if err := writeBytes("index.json", indexBytes); err != nil {
		_ = closeImage()
		return fmt.Errorf("write OCI index: %w", err)
	}
	if err := writeBytes(configName, configBytes); err != nil {
		_ = closeImage()
		return fmt.Errorf("write OCI config: %w", err)
	}
	if err := writeBytes(manifestName, manifestBytes); err != nil {
		_ = closeImage()
		return fmt.Errorf("write OCI manifest: %w", err)
	}
	if err := imageTar.WriteHeader(&tar.Header{Name: "blobs/sha256/" + strings.TrimPrefix(layerDigest, "sha256:"), Mode: 0o644, Size: layerInfo.Size()}); err != nil {
		_ = closeImage()
		return fmt.Errorf("write OCI layer header: %w", err)
	}
	layerReader, err := os.Open(layerPath) //nolint:forbidigo // layerPath is a guest-local temporary artifact.
	if err != nil {
		_ = closeImage()
		return fmt.Errorf("open OCI layer: %w", err)
	}
	_, copyErr := io.Copy(imageTar, layerReader)
	closeLayerErr := layerReader.Close()
	if copyErr != nil {
		_ = closeImage()
		return fmt.Errorf("copy OCI layer: %w", copyErr)
	}
	if closeLayerErr != nil {
		_ = closeImage()
		return fmt.Errorf("close OCI layer: %w", closeLayerErr)
	}
	if err := imageTar.Close(); err != nil {
		_ = closeImage()
		return fmt.Errorf("close OCI image tar: %w", err)
	}
	if err := closeImage(); err != nil {
		return fmt.Errorf("close OCI image: %w", err)
	}
	return nil
}

//nolint:unused // used by the retained Railpack OCI fallback above.
func digestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// tailOf returns the last n bytes of data (or all of it if shorter). Used to
// truncate the build log so build-done.json stays small.
func tailOf(data []byte, n int) string {
	if n <= 0 || len(data) <= n {
		return string(data)
	}
	return string(data[len(data)-n:])
}

// dockerfileBuildAcknowledgement is the digest of the Compose build arguments
// and target this guest applied (ADR-20261019142544). Only buildArgv's
// Dockerfile branch applies them, so other builds acknowledge none and
// builderd refuses an artifact built without options it sent.
func dockerfileBuildAcknowledgement(m api.BuildManifest) string {
	if m.Framework != api.FrameworkDockerfile {
		return ""
	}
	return m.DockerfileBuild.SHA256()
}

// railpackGoBinEnv is Railpack's selector for the `cmd/<name>` main package
// of a Go module (ADR-20261025134512).
const railpackGoBinEnv = "RAILPACK_GO_BIN"

// railpackGoCommand returns the `railpack prepare` flag that selects the
// manifest's Go command and the shell export that hands BuildKit the same
// value, or two empty strings. checkGoCommand has already refused a command
// this build cannot honour.
func railpackGoCommand(m api.BuildManifest) (prepareFlag, export string) {
	if m.GoCommand == "" || m.Framework == api.FrameworkDockerfile {
		return "", ""
	}
	return " --env " + shellQuote(railpackGoBinEnv+"="+m.GoCommand), "export " + railpackGoBinEnv + "=" + shellQuote(m.GoCommand) + "; "
}

// checkGoCommand refuses a Go command the build cannot honour, rather than
// building the module's default command under the selected service's name.
func checkGoCommand(m api.BuildManifest) error {
	if m.GoCommand == "" {
		return nil
	}
	if m.Framework == api.FrameworkDockerfile || m.DevWatchCommand != "" || !api.ValidGoCommand(m.GoCommand) {
		return fmt.Errorf("go command %q cannot be built by this %s build", m.GoCommand, m.Framework)
	}
	return nil
}

// goCommandAcknowledgement is the Go command a successful build compiled.
func goCommandAcknowledgement(m api.BuildManifest) string {
	if checkGoCommand(m) != nil {
		return ""
	}
	return m.GoCommand
}

// writeBuildDone writes /etc/faas/build-done.json (vmmd's Destroy loopback-
// mounts the chroot drive1 to copy it out). Warm builders call this while the
// guest remains alive; ordinary builders call it immediately before poweroff.
// timings, when set, are reported whether the build succeeded or not.
func writeBuildDone(m api.BuildManifest, runErr error, logTail string, timings *api.BuildTimings) {
	exitCode, fc := buildExitStatus(runErr)
	if logTail == "" && runErr != nil {
		logTail = runErr.Error()
	}
	buildkitVersion, railpackVersion := builderToolchainVersions()
	done := api.BuildDone{
		SchemaVersion:   1,
		BuildID:         m.BuildID,
		ExitCode:        exitCode,
		OCIImagePath:    m.OutDir + "/image.tar",
		LogTail:         logTail,
		FailureClass:    fc,
		BuildkitVersion: buildkitVersion,
		RailpackVersion: railpackVersion,
		Timings:         timings,
		BuildKitSeeded:  buildKitSeedUsed(),
	}
	if runErr == nil && !m.CacheExportOnly {
		done.PublicBuildURLsSHA256 = api.PublicBuildURLsSHA256(m.PublicBuildURLs)
		done.DockerfileBuildSHA256 = dockerfileBuildAcknowledgement(m)
		done.GoCommand = goCommandAcknowledgement(m)
		done.FunctionImageSHA256 = m.FunctionImage.SHA256()
		done.BuildDependencyDigest = m.BuildDependencyDigest
		done.DependencyCacheUnchanged = m.DependencyCache && dependencyCacheKept(m.OutDir)
		done.DependencyCacheDeferred = deferCacheExport(m) && !done.DependencyCacheUnchanged
		sourceMap, watchErr := devWatchSourceMap(m, buildDevPatchSourceMap(m, readBuildPlan))
		done.DevPatch = sourceMap
		done.SharedRuntime = buildSharedRuntimeVerdict(m, readBuildPlan)
		if watchErr != nil {
			done.ExitCode, done.FailureClass = buildExitStatus(watchErr)
			done.LogTail = tailOf([]byte(logTail+"\n"+watchErr.Error()+"\n"), m.LogTailBytes)
		}
	}
	if data, mErr := json.Marshal(done); mErr == nil {
		if f, openErr := os.OpenFile(api.BuildDonePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644); openErr != nil {
			fmt.Fprintf(os.Stderr, "guest-init: open build-done: %v\n", openErr)
		} else {
			if _, writeErr := f.Write(data); writeErr != nil {
				fmt.Fprintf(os.Stderr, "guest-init: write build-done: %v\n", writeErr)
			}
			if syncErr := f.Sync(); syncErr != nil {
				fmt.Fprintf(os.Stderr, "guest-init: sync build-done: %v\n", syncErr)
			}
			if closeErr := f.Close(); closeErr != nil {
				fmt.Fprintf(os.Stderr, "guest-init: close build-done: %v\n", closeErr)
			}
		}
	} else {
		fmt.Fprintf(os.Stderr, "guest-init: marshal build-done: %v\n", mErr)
	}
	if runErr != nil {
		fmt.Fprintf(os.Stderr, "guest-init: build failed: %v\n", runErr)
	}
	_ = exec.Command("/bin/sync").Run()
}

// writeAndPoweroff writes the durable build result and powers off the VM.
// Any write failure is logged but doesn't prevent the poweroff — vmmd will
// surface a fallback exit-code classification via the watchdog capture.
func writeAndPoweroff(m api.BuildManifest, runErr error, logTail string) error {
	return writeAndPoweroffTimed(m, runErr, logTail, nil)
}

// writeAndPoweroffTimed is writeAndPoweroff with the build's timings.
func writeAndPoweroffTimed(m api.BuildManifest, runErr error, logTail string, timings *api.BuildTimings) error {
	writeBuildDone(m, runErr, logTail, timings)
	// Flush all overlay upper metadata/data before the forced poweroff. The
	// host exports the ext4 immediately after Firecracker exits; without an
	// explicit sync, the manifest and image can still be only in guest page
	// cache when the image is loop-mounted on the host.
	// poweroff -f so vmmd's Destroy sees the exit code via firecracker's
	// natural exit. exec.CommandContext's timeout doesn't trigger poweroff —
	// we always get here.
	if err := exec.Command("/sbin/poweroff", "-f").Run(); err != nil {
		fmt.Fprintf(os.Stderr, "guest-init: poweroff: %v\n", err)
	}
	// Surface as a guest-init error so the cmd survives long enough for
	// firecracker to capture the exit (poweroff schedules immediate halt).
	if runErr != nil {
		return runErr
	}
	return nil
}

func builderToolchainVersions() (string, string) {
	return toolVersion("/usr/local/bin/buildctl"), toolVersion("/usr/local/bin/railpack")
}

func toolVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil {
		return ""
	}
	return normalizeToolVersion(string(out))
}

var semverPattern = regexp.MustCompile(`(?:^|[^0-9])v?([0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?)`)

func normalizeToolVersion(output string) string {
	match := semverPattern.FindStringSubmatch(output)
	if len(match) == 2 {
		return match[1]
	}
	return strings.TrimSpace(output)
}

// classifyTail is a debug-only helper used to shorten long log tails in
// writeBuildDone. Kept as a package-private function so tests can import it
// via an internal-test file (not used elsewhere; would be dead code on darwin).
var _ = strings.HasPrefix

// mountBasics mounts the pseudo-filesystems every app expects.
func mountBasics() error {
	type m struct{ src, dst, fs string }
	for _, mnt := range []m{
		{"proc", "/proc", "proc"},
		{"sysfs", "/sys", "sysfs"},
		{"tmpfs", "/tmp", "tmpfs"},
		{"devtmpfs", "/dev", "devtmpfs"},
	} {
		_ = os.MkdirAll(mnt.dst, 0o755)
		if err := syscall.Mount(mnt.src, mnt.dst, mnt.fs, 0, ""); err != nil {
			// /dev may already be a devtmpfs from the kernel; tolerate EBUSY.
			if mnt.dst != "/dev" {
				return fmt.Errorf("mount %s: %w", mnt.dst, err)
			}
		}
	}
	return nil
}

// assembleOverlay mounts the app layer and stacks it over the read-only base.
//
// PR-B / issue #463 / ADR-069: N+1 drive topology. drive0 (vda) is the
// shared read-only base and drive1 (vdb) is the per-app rw upper. Sidecar
// drives are mounted as independent roots after pivot so they never share
// this writable upper (ADR-069 §"no shared writable layer").
//
// The legacy 2-drive path (no sidecars) is preserved as the default
// branch: assembleOverlay does NOT touch /proc/partitions or the
// roster file unless a /etc/faas/workloads.json on drive1 lists
// sidecars. Pre-PR-B VMs never had a roster file, so this keeps the
// legacy shape working unchanged.
func assembleOverlay() (string, error) {
	if err := os.MkdirAll(layerMount, 0o755); err != nil {
		return "", err
	}
	if err := syscall.Mount(layerDevice(), layerMount, "ext4", 0, ""); err != nil {
		return "", fmt.Errorf("mount layer %s: %w", layerDevice(), err)
	}
	// Full-rootfs artifacts contain all OCI layers and a marker written by
	// pkg/rootfs.BuildFullRootfs. They use the existing layer device slot for
	// wire compatibility, but must become the pivot root directly; stacking
	// them as an overlay upper would leave the shared base visible underneath.
	if fullRootfs, err := fullRootfsMarkerPresent(layerMount); err != nil {
		return "", fmt.Errorf("inspect full-rootfs marker: %w", err)
	} else if fullRootfs {
		return layerMount, nil
	}
	for _, d := range []string{"upper", "work", "merged"} {
		if err := os.MkdirAll(layerMount+"/"+d, 0o755); err != nil {
			return "", err
		}
	}
	lower, err := overlaymetadata.GuestLowerDirectory(layerMount+"/upper", "/", layerMount+"/empty-lower")
	if err != nil {
		return "", fmt.Errorf("inspect app root opacity: %w", err)
	}
	if lower != "/" {
		if err := overlaymetadata.EnsureEmptyLowerDirectory(lower); err != nil {
			return "", fmt.Errorf("prepare opaque root lower: %w", err)
		}
	}
	opts := "lowerdir=" + lower +
		",upperdir=" + layerMount + "/upper" +
		",workdir=" + layerMount + "/work"
	if err := syscall.Mount("overlay", newRoot, "overlay", 0, opts); err != nil {
		return "", fmt.Errorf("mount overlay: %w", err)
	}
	return newRoot, nil
}

// sidecarDevice (issue #463 / ADR-069 / PR-B) is one entry on the
// sidecar drive list mountSidecarRoots mounts. name is the stable
// mountpoint suffix; device is the kernel device path
// (e.g. /dev/vdc). The PR-B plan keeps the device naming simple —
// sidecar-N lives on /dev/vd<c+1> where c is the sidecar index —
// so the helper doesn't need to walk /proc/partitions or decode
// virtio-blk names. If a future caller needs a different layout,
// the device field is the only thing to override.
type sidecarDevice struct {
	name         string // "sidecar-0", "sidecar-1", ...
	device       string // "/dev/vdc", "/dev/vdd", ...
	workloadName string // validated deployment name, e.g. "metrics"
	tmpfsSizeMB  int    // bounded writable /tmp capacity for this sidecar
}

// sidecarTmpfsSizeMB resolves the writable scratch ceiling for one sidecar
// when no customer override was supplied.
// A malformed or inherited profile gets the conservative platform default;
// API validation normally guarantees the explicit 32..512 MiB range, but the
// guest must remain safe when handed a stale or hand-written roster.
func sidecarTmpfsSizeMB(ramMB int) int {
	if ramMB >= minSidecarProfileMB && ramMB <= maxSidecarProfileMB {
		return ramMB
	}
	return defaultSidecarTmpfsSizeMB
}

// sidecarScratchSizeMB gives an explicit customer scratch quota precedence
// over the RAM-derived default. The guest repeats the bounds check so a stale
// or hand-written roster cannot mount an unbounded tmpfs.
func sidecarScratchSizeMB(scratchMB, ramMB int) int {
	if scratchMB >= api.SidecarScratchMBMin && scratchMB <= api.SidecarScratchMBMax {
		return scratchMB
	}
	return sidecarTmpfsSizeMB(ramMB)
}

func sidecarTmpfsMountData(sizeMB int) string {
	if sizeMB < api.SidecarScratchMBMin || sizeMB > api.SidecarScratchMBMax {
		sizeMB = defaultSidecarTmpfsSizeMB
	}
	return fmt.Sprintf("mode=1777,size=%dM", sizeMB)
}

// discoverSidecarDevices reads the roster file from drive1 (the
// main workload's drive, mounted at mountRoot by the caller) and
// returns one entry per sidecar workload. The roster is the
// authoritative source for the sidecar count because the FC
// config's drive list and the wake-time wire agree on it — schedd
// is the single writer, vmmd mirrors it into BuildColdBootConfig,
// and guest-init learns it by reading the same file the
// orchestrator consumes. Without the roster file (legacy path),
// the function returns nil and boot keeps the legacy 2-drive layout.
//
// A missing roster file is the legacy path and returns nil. A malformed
// roster, invalid sidecar name, or sidecar count above the hard cap fails the
// boot rather than silently starting a partial deployment. Device availability
// is checked by the mount syscall in the caller; this helper never touches
// devices.
func discoverSidecarDevices(mountRoot string) ([]sidecarDevice, error) {
	rosterRel := strings.TrimPrefix(workloadRosterPath, "/")
	rosterPaths := []string{
		filepath.Join(mountRoot, rosterRel),
		filepath.Join(mountRoot, "upper", rosterRel),
	}
	var (
		data       []byte
		rosterPath string
		err        error
	)
	for _, candidate := range rosterPaths {
		data, err = os.ReadFile(candidate)
		if err == nil {
			rosterPath = candidate
			break
		}
		if !isNotExist(err) {
			return nil, fmt.Errorf("read roster %s: %w", candidate, err)
		}
	}
	if rosterPath == "" {
		return nil, nil // legacy 2-drive path
	}
	var roster workloadRoster
	if err := json.Unmarshal(data, &roster); err != nil {
		return nil, fmt.Errorf("parse roster %s: %w", rosterPath, err)
	}
	if len(roster.Sidecars) == 0 {
		return nil, nil // present but empty — legacy supervisor shape
	}
	if err := validateWorkloadCardinality(roster); err != nil {
		return nil, err
	}
	out := make([]sidecarDevice, 0, len(roster.Sidecars))
	seenNames := make(map[string]struct{}, len(roster.Sidecars))
	for i := range roster.Sidecars {
		workloadName := roster.Sidecars[i].Name
		if !validSidecarWorkloadName(workloadName) {
			return nil, fmt.Errorf("sidecar %d has invalid workload name %q", i, roster.Sidecars[i].Name)
		}
		if _, exists := seenNames[workloadName]; exists {
			return nil, fmt.Errorf("sidecar workload name %q appears more than once", workloadName)
		}
		seenNames[workloadName] = struct{}{}
		// Device naming: /dev/vda = drive0 (base), /dev/vdb =
		// drive1 (main, the per-app rw upper). Sidecar 0 starts
		// at /dev/vdc (drive2) and increments; a pmem base moves
		// each one letter down (drive_devices.go). SidecarCapMax
		// bounds this to five helper drives per deployment.
		out = append(out, sidecarDevice{
			name:         fmt.Sprintf("sidecar-%d", i),
			device:       blkDriveDevice(2+i, bootRootOnPmem()),
			workloadName: workloadName,
			tmpfsSizeMB:  sidecarScratchSizeMB(roster.Sidecars[i].ScratchMB, roster.Sidecars[i].RamMB),
		})
	}
	return out, nil
}

// mountSidecarRoots attaches each sidecar artifact below the main image.
// Sidecar artifacts built by pkg/rootfs keep their complete image tree under
// /upper; runSidecar chroots into that tree for both optimized and full-rootfs
// main deployments.
func mountSidecarRoots(mainRoot string) error {
	devices, err := discoverSidecarDevices(mainRoot)
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		return nil
	}
	// A fresh mount namespace normally copies the guest's mount tree, but
	// shared propagation would still let a privileged sidecar alter mounts
	// visible to the main workload. Make the PID-1 tree private before adding
	// any sidecar mounts; each child then gets an isolated copy via CLONE_NEWNS.
	if err := syscall.Mount("", "/", "", syscall.MS_PRIVATE|syscall.MS_REC, ""); err != nil {
		return fmt.Errorf("make guest mount tree private: %w", err)
	}
	mountRoot := filepath.Join(mainRoot, strings.TrimPrefix(api.FullRootfsSidecarMountPath, "/"))
	if err := ensureMountDirectory(mountRoot); err != nil {
		return fmt.Errorf("sidecar mount root: %w", err)
	}
	for _, dev := range devices {
		if !validSidecarWorkloadName(dev.workloadName) {
			return fmt.Errorf("sidecar %q has invalid workload name", dev.workloadName)
		}
		mountpoint := filepath.Join(mountRoot, dev.workloadName)
		if err := ensureMountDirectory(mountpoint); err != nil {
			return fmt.Errorf("sidecar %q mountpoint: %w", dev.workloadName, err)
		}
		if err := syscall.Mount(dev.device, mountpoint, "ext4", syscall.MS_RDONLY|syscall.MS_NOSUID|syscall.MS_NODEV, ""); err != nil {
			return fmt.Errorf("mount %s at %s: %w", dev.device, mountpoint, err)
		}
		sidecarRoot := filepath.Join(mountpoint, "upper")
		info, statErr := os.Lstat(sidecarRoot)
		if statErr != nil {
			return fmt.Errorf("sidecar %q root %s: %w", dev.workloadName, sidecarRoot, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("sidecar %q root %s is a symlink", dev.workloadName, sidecarRoot)
		}
		if !info.IsDir() {
			return fmt.Errorf("sidecar %q root %s is not a directory", dev.workloadName, sidecarRoot)
		}
		if err := mountSidecarRuntimeFilesystems(sidecarRoot, dev.tmpfsSizeMB); err != nil {
			return fmt.Errorf("sidecar %q runtime mounts: %w", dev.workloadName, err)
		}
	}
	if err := mountCompanionSharedDirectories(mainRoot, mountRoot, devices); err != nil {
		return err
	}
	if err := writeSidecarMountMarker(mainRoot); err != nil {
		return fmt.Errorf("write sidecar mount marker: %w", err)
	}
	return nil
}

// mountCompanionSharedDirectories creates one bounded tmpfs per companion and
// bind-mounts every directory into every workload root. The main workload sees
// the source paths directly. This provides named, in-memory task storage
// without exposing a general host-path or persistent-volume primitive.
func mountCompanionSharedDirectories(mainRoot, sidecarMountRoot string, devices []sidecarDevice) error {
	for _, shared := range devices {
		path := companionSharedDirectory(shared.workloadName)
		source := filepath.Join(mainRoot, strings.TrimPrefix(path, "/"))
		if err := ensureMountDirectoryTree(mainRoot, path); err != nil {
			return fmt.Errorf("companion %q shared directory: %w", shared.workloadName, err)
		}
		if err := syscall.Mount("tmpfs", source, "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, sidecarTmpfsMountData(shared.tmpfsSizeMB)); err != nil {
			return fmt.Errorf("companion %q shared tmpfs: %w", shared.workloadName, err)
		}
		for _, consumer := range devices {
			sidecarRoot := filepath.Join(sidecarMountRoot, consumer.workloadName, "upper")
			target := filepath.Join(sidecarRoot, strings.TrimPrefix(path, "/"))
			if err := ensureMountDirectoryTree(sidecarRoot, path); err != nil {
				return fmt.Errorf("companion %q shared target in %q: %w", shared.workloadName, consumer.workloadName, err)
			}
			if err := syscall.Mount(source, target, "", syscall.MS_BIND|syscall.MS_REC, ""); err != nil {
				return fmt.Errorf("bind companion %q shared directory into %q: %w", shared.workloadName, consumer.workloadName, err)
			}
		}
	}
	return nil
}

// ensureMountDirectoryTree creates an absolute in-workload path without
// following image-provided symlinks in any component. This is stricter than
// ensureMountDirectory because the shared directory is rooted beneath the
// main image's /tmp, whose pre-existing contents are customer-controlled.
func ensureMountDirectoryTree(root, absolutePath string) error {
	if !filepath.IsAbs(absolutePath) {
		return fmt.Errorf("mount path %q is not absolute", absolutePath)
	}
	current := filepath.Clean(root)
	for _, component := range strings.Split(strings.TrimPrefix(filepath.Clean(absolutePath), "/"), "/") {
		if component == "" || component == "." {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("mount path component %s is a symlink", current)
			}
			if !info.IsDir() {
				return fmt.Errorf("mount path component %s is not a directory", current)
			}
			continue
		}
		if !isNotExist(err) {
			return err
		}
		if err := os.Mkdir(current, 0o755); err != nil && !os.IsExist(err) {
			return err
		}
	}
	return nil
}

// ensureMountDirectory creates a platform-owned mount target and rejects a
// pre-existing symlink or non-directory at the final component. The main
// full-rootfs builder reserves the parent path, while the workload name has
// already passed the strict sidecar-name validator.
func ensureMountDirectory(path string) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("mount target is a symlink")
		}
		if !info.IsDir() {
			return fmt.Errorf("mount target is not a directory")
		}
		return nil
	} else if !isNotExist(err) {
		return err
	}
	return os.MkdirAll(path, 0o755)
}

// mountSidecarRuntimeFilesystems supplies the pseudo-filesystems expected by
// ordinary OCI processes after runSidecar chroots into its image root. The
// mounts are inherited by the workload's private mount namespace; /tmp is a
// per-sidecar tmpfs, while /proc, /sys, and /dev are the guest's already-
// mounted views. /run remains image-provided so common /run -> /var/run
// symlinks keep their OCI semantics.
func mountSidecarRuntimeFilesystems(root string, tmpfsSizeMB int) error {
	for _, name := range []string{"proc", "sys", "dev"} {
		target := filepath.Join(root, name)
		if err := ensureMountDirectory(target); err != nil {
			return fmt.Errorf("%s target: %w", name, err)
		}
		if err := syscall.Mount("/"+name, target, "", syscall.MS_BIND|syscall.MS_REC, ""); err != nil {
			return fmt.Errorf("bind %s: %w", name, err)
		}
	}
	return mountSidecarScratch(root, tmpfsSizeMB)
}

// mountSidecarScratch is shared with the Linux capacity acceptance test so
// the test exercises the mount options and target checks used during boot.
func mountSidecarScratch(root string, tmpfsSizeMB int) error {
	target := filepath.Join(root, "tmp")
	if err := ensureMountDirectory(target); err != nil {
		return fmt.Errorf("tmp target: %w", err)
	}
	if err := syscall.Mount("tmpfs", target, "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV, sidecarTmpfsMountData(tmpfsSizeMB)); err != nil {
		return fmt.Errorf("tmpfs tmp: %w", err)
	}
	return nil
}

// pivotInto makes root the new root filesystem.
func pivotInto(root string) error {
	if err := os.MkdirAll(root+"/oldroot", 0o755); err != nil {
		return err
	}
	// The image is not obliged to ship /dev, /proc or /sys (scratch-based
	// images do not); the mounts below need the directories to exist.
	if err := ensureMountpoints(root, "/dev", "/proc", "/sys"); err != nil {
		return fmt.Errorf("pivot: %w", err)
	}
	if err := syscall.PivotRoot(root, root+"/oldroot"); err != nil {
		return err
	}
	if err := syscall.Chdir("/"); err != nil {
		return err
	}
	// Sandbox sessions share the original executable with their CLI.
	// Bind it while the runtime base is still mounted under oldroot.
	if _, err := os.Stat("/" + sandboxManifestRelativePath); err == nil {
		if err := installSandboxCLI(); err != nil {
			slog.Default().Warn("sandbox: install Gregale CLI", "err", err)
		}
	}
	// Detach the old root lazily.
	_ = syscall.Unmount("/oldroot", syscall.MNT_DETACH)

	// Re-attach devtmpfs at the new root's /dev. The earlier mountBasics
	// devtmpfs was on the OLD root and is gone after pivot; the merged
	// overlay's /dev is whatever the base layer shipped (null/console/tty
	// only) — without a fresh devtmpfs the guest has no /dev/hwrng,
	// /dev/urandom, /dev/zero, etc. and the resume hook's reseed step
	// fails on ENOENT.
	if err := syscall.Mount("devtmpfs", "/dev", "devtmpfs", 0, ""); err != nil {
		// Only tolerable if the image brought its own device nodes; a guest
		// without /dev/null cannot exec anything and used to crash-loop into
		// a kernel panic three restarts later, with this line as the sole
		// warning. Fail the stage here, with the reason, instead.
		if _, statErr := os.Stat("/dev/null"); statErr != nil {
			return fmt.Errorf("post-pivot devtmpfs mount: %w (and no /dev/null in the image)", err)
		}
		slog.Default().Warn("post-pivot devtmpfs mount failed; using the image's own /dev", "err", err)
	}
	// Same story for /proc, /sys, /tmp — mountBasics attached them to the
	// OLD root, so they're gone after pivot. Without /proc the resume hook
	// can't read /proc/sys/kernel/random/uuid to record its freshly-rekeyed
	// value (spec §11 V6).
	for _, mnt := range []struct{ src, dst, fs string }{
		{"proc", "/proc", "proc"},
		{"sysfs", "/sys", "sysfs"},
	} {
		_ = os.MkdirAll(mnt.dst, 0o755)
		if err := syscall.Mount(mnt.src, mnt.dst, mnt.fs, 0, ""); err != nil {
			slog.Default().Warn("post-pivot mount failed", "dst", mnt.dst, "err", err)
		}
	}
	if err := mountGuestTmp(); err != nil {
		slog.Default().Warn("post-pivot mount failed", "dst", guestTmpDir, "err", err)
	}
	// A fresh devtmpfs lacks the /dev/fd and /dev/std{in,out,err} links
	// images expect from a container runtime (nginx logs to /dev/stderr).
	if err := ensureStandardDevLinks("/dev"); err != nil {
		slog.Default().Warn("post-pivot standard /dev links", "err", err)
	}
	return nil
}

// lookupUID resolves the app user name to a uid. The runner images create the
// app user at DefaultAppUID; unknown users fall back to that.
//
// M-3 commit 8: when the full-rootfs path is active, the
// builder writes the merged /etc/passwd entries into
// /etc/faas/app_passwd (binary table, see pkg/rootfs/writePasswdTable).
// This function reads that table when present. Missing file /
// missing entry → fall back to DefaultAppUID (1000) so the
// two-drive legacy path is unaffected.
//
// ADR-142 §Decision 3 (binary-search reader).
func legacyLookupUID(user string) int {
	user, _, _ = strings.Cut(user, ":")
	if user == api.DefaultAppUser {
		return api.DefaultAppUID
	}
	if uid, ok := numericUID(user); ok {
		return uid
	}
	if uid, ok := readPasswdTable(user); ok {
		return uid
	}
	return api.DefaultAppUID
}

// runCharacterizationForSup is the boot-side glue between the
// characterize_linux.go probe and the supervisor. It owns the
// "what PID is the customer app" lifecycle and the "what was the
// last exit status" visibility that runCharacterization needs:
//
//   - `AppPID()` is polled by waitForBind every 50 ms until the
//     supervisor's lastCmd pointer is non-nil. If the supervisor
//     finishes without ever forking (e.g. a test-only stub Start),
//     AppPID returns -1 forever and the probe times out at the
//     bind deadline; the terminal status then determines job, worker, or
//     startup failure.
//   - `ExitStatus()` distinguishes "still running" from exit code 0.
//     runCharacterization polls it alongside the socket observation, so a
//     short job or startup crash stops the characterization window early.
//
// Returns when runCharacterization returns (duration: ~10s
// deadline or earlier on bind+probe). Errors are warn-logged;
// the platform contract is "no signal" not "won't boot".
func runCharacterizationForSup(sup *Supervisor, manifest api.AppManifest) {
	log := slog.Default()
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	args := RunArgs{
		Manifest:       manifest,
		ProvenWorker:   bootProvenWorker(),
		FunctionRunner: bootFunctionRunner(),
		RawTCPListener: bootRawTCPListener(),
		AppPID:         func() int { return sup.LastAppPID() },
		ExitStatus:     func() (int, bool) { return sup.LastExitStatus() },
		RingBufferTail: func() string {
			// Populated from the supervisor's ring buffer (Slice A
			// PR-B). The buffer is allocated lazily on the first
			// LogBuffer() call (cmd.Stdout wiring in runAppWithEnv),
			// so a sup without a forked app returns "" — same
			// shape as the pre-PR-B empty string. The wire-side
			// truncateLog at characterize_linux.go:198 clamps the
			// returned bytes to the wire body's 128 KiB ceiling, so the
			// 64 KiB buffer cannot overflow the JSON body on its own.
			if sup == nil {
				return ""
			}
			return sup.LogTail()
		},
		Log: log,
	}
	runCharacterization(context.Background(), args)
}
