package fcvm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/extension"
	"github.com/onebox-faas/faas/pkg/fcvm/logbuf"
	"github.com/onebox-faas/faas/pkg/guestdisk"
	"github.com/onebox-faas/faas/pkg/guestmemproto"
	"github.com/onebox-faas/faas/pkg/jailsetup"
	"github.com/onebox-faas/faas/pkg/resumetimingproto"
	"github.com/onebox-faas/faas/pkg/runtimeadmission"
	"github.com/onebox-faas/faas/pkg/runtimepolicyproto"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/startupprobe"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/wire"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// JailerVMM is the production VMM. It provisions a jail chroot, launches
// firecracker under the jailer, and drives park/wake via the Firecracker API over
// the jail's unix socket. It is validated on metal (`make test-metal`); the
// orchestration around it (Manager) is proven cross-platform with fakes.
//
// Chroot model (Appendix B): jailer builds the chroot at
// <base>/firecracker/<id>/root and execs firecracker inside it, so every path the
// VM references must live within that root. We hardlink the shared read-only
// kernel/base rootfs in (cheap) and link the per-app layer / snapshot files, then
// reference them by their in-chroot basenames.
type JailerVMM struct {
	// sealedPlain keeps decrypted sealed snapshots on this node (slice
	// 3d-5); nil decrypts each wake into the instance's staging.
	sealedPlain                   *SealedPlainCache
	nativeRecovery                *nativeProcessRecoveryRuntime // opt-in, configured before admission
	nativeImageStagingRoot        string                        // opt-in persistent disk claims; configure before native recovery
	nativeSnapshotPublicationRoot string                        // opt-in immutable capture intent; configure before native recovery
	// environmentQualificationCapture opens qualification capture (ADR
	// 20261023093000); it also needs native recovery and both roots above.
	environmentQualificationCapture bool
	nativeRuntimeCapture            bool                         // ADR 20261022184951: native park/warm capture; requires native recovery
	nativeRuntimeSnapshots          *storage.LocalStorageBackend // ADR 20261022184951 amendment 1: the tree only vmmd writes
	nativeLaunchOwners              bool                         // ADR-2026101710 amendment 1: version-three launch records name this vmmd
	chrootBase                      string                       // /srv/fc/jail
	fcName                          string                       // chroot dir name jailer derives from the exec-file basename
	readyTimeout                    time.Duration                // WAKING/cold-boot readiness budget (spec §6)
	// tcpReadinessDial substitutes a deterministic probe in pure-Go tests.
	// nil uses net.DialTimeout; configure only before the VMM is used.
	tcpReadinessDial func(string, string, time.Duration) (net.Conn, error)
	destroyWait      time.Duration // cap for DestroyWithExport's wait-for-exit; 0 => 10m
	exportMaxBytes   int64         // cap for build-artifact copy-out; 0 => api.MaxExportedLayerBytes
	// sandboxMinFreeDisk is sandbox_node_min_free_disk_gb in bytes: staging
	// refuses to extend a sandbox drive1 on a filesystem with less free.
	sandboxMinFreeDisk sandboxDiskFloor
	// restoreSlots bounds the expensive Firecracker snapshot-load window. A
	// small gate prevents admitted wake bursts from making every restore miss
	// its latency SLO through CPU and mount contention. nil preserves the
	// unbounded legacy behavior for direct test constructors.
	restoreSlots chan struct{}
	// restorePrefetch remembers each snapshot family's restore working set
	// and warms it ahead of the next wake (ADR-225). nil disables both the
	// recording and the prefetch.
	restorePrefetch *restorePrefetchStore
	// freePageReporting attaches a free-page-reporting balloon to every cold
	// boot (ADR-907).
	freePageReporting bool
	// sandboxBalloonSqueeze boots sandbox session balloons with statistics
	// so an idle freeze can squeeze them (ADR-20261205174347 §5).
	sandboxBalloonSqueeze bool
	// sandboxMCPRelay: see WithSandboxMCPRelay.
	sandboxMCPRelay bool
	// sandboxCores: see WithSandboxCoreScheduling.
	sandboxCores sandboxCoreGroups
	// cpuTemplate is the Firecracker CPU template every boot uses
	// (ADR-20261024225612). Empty boots with the host's CPUID.
	cpuTemplate string
	// pmemBase holds the per-account base copies attached as pmem (ADR-908);
	// nil keeps drive0 on virtio-blk.
	pmemBase *pmemBaseStore
	// clockRealtime advances the guest's kvm-clock by the time a capture
	// spent parked (ADR-20261109120000).
	clockRealtime restoreClockRealtime
	// sandboxDiff takes persistent sandbox sessions' captures as merged
	// diffs (ADR-20261122132055).
	sandboxDiff sandboxDiffSnapshots
	// captureDeltas is the sandbox_capture_deltas switch (sandbox_capture_delta.go).
	captureDeltas sandboxCaptureDeltas
	// restoreReseedThread boots app VMs with the thread-mode reseed barrier
	// client (ADR-20261024105607).
	restoreReseedThread bool
	// preBoot tracks which pre-boot files each instance's drive and each
	// captured drive already hold, so an unchanged restore skips the loop
	// mount (see preboot_skip.go).
	preBoot *preBootLedger
	// Public CA bundle for the opt-in guest service HTTPS endpoint. Never a
	// private key and never the daemon-to-daemon mTLS root.
	serviceProxyCAPEM []byte
	// Public, operator-configured PostgreSQL CA used only for trusted Data API
	// inspection requests; it is delivered over the host-to-guest channel.
	dataAPIInspectionCAPEM []byte
	// storage is the artifact backend where snapshot blobs live per
	// #96 / ADR-025 axis 2. Restore resolves StorageKey → local tmp;
	// Snapshot Streams the produced mem blob back through Storage.Put.
	// Optional — when nil, Restore/Snapshot fall back to the legacy
	// MemPath/VMStatePath branch unchanged.
	storage storage.StorageBackend
	// mountHelperPath is a process-versioned copy of the jail helper on tmpfs.
	// Every VM hardlinks this shared inode into its chroot instead of copying
	// the executable across filesystems on every wake. Older bundles use vmmd.
	mountHelperMu   sync.Mutex
	mountHelperPath string
	// mountHelperLocal is one copy, beside the chroots, of a mountHelperPath
	// that lives on another filesystem (the metal tests point it at the test
	// vmmd in /tmp). Launches hard-link it, as they do the production helper,
	// instead of copying the executable each time. mountHelperLocalFrom is the
	// path it was copied from.
	mountHelperLocal     string
	mountHelperLocalFrom string
	// resident holds verified copies of the jailer and firecracker executables
	// on the jail tmpfs (ADR-20261105100000), launched in place of the
	// installed ones so a wake after an idle spell reads nothing from disk.
	resident residentExecs
	// guestDisk is the sandboxed editor every drive read and write goes
	// through (ADR-20261025090100).
	guestDisk guestDiskState

	// fences records the cgroup fence written for each live VM so
	// RepairCgroupFences can restore it (cgroup_fence.go). fenceMu is never
	// held while acquiring mu.
	fenceMu sync.Mutex
	fences  map[string]*cgroupFence

	// coldByGen is whether idle ladder compression can use the multi-gen
	// LRU's debugfs interface, probed once (lru_gen.go).
	coldByGenOnce sync.Once
	coldByGen     bool

	mu              sync.Mutex
	resourceJournal *ResourceJournal
	ownedJails      map[string][]resourceAsset // live owner only; never reconstructed from storage
	proc            map[string]*exec.Cmd       // instance -> running jailer process
	clients         map[string]*http.Client
	// cpuBoostTails owns the post-readiness quota-restoration timers. They live
	// in vmmd rather than schedd so the wake RPC can return as soon as the app
	// is ready; Kill cancels the timer before a cgroup can be reused.
	cpuBoostTails map[string]*startupCPUBoostTail
	// guestVsockListeners are bound before a VM is allowed to boot. Firecracker
	// forwards guest-initiated AF_VSOCK streams to <uds_path>_<port>; keeping the
	// listeners here closes the race where a fast guest sends its characterization
	// or job-exit frame before the corresponding wait RPC starts.
	guestVsockListeners map[guestVsockListenerKey]*net.UnixListener
	// jobExits are the receivers on job-exit listeners, kept after the
	// payload arrives so WaitJobExit can be called again.
	jobExits    map[string]*jobExitReceiver
	jobExitSink func(instance string, payload JobExitPayload)
	// fdStoreMu orders the listener store's messages with storedJobExits:
	// the job-exit listeners currently in the store, by instance.
	fdStoreMu      sync.Mutex
	listenerStore  ListenerStore
	storedJobExits map[string]*net.UnixListener
	// Private restored channels have their own callbacks and live producer
	// authority. They never borrow daemon serving handlers or the CID index.
	nativeRestoreChannels map[string]*nativeQualificationRestoreChannels
	// Native qualification restore callbacks are a separate capability from
	// ordinary guest receivers. They receive the frozen execution frame and
	// must not resolve tenant identity through Manager.live.
	nativeQualificationRestoreStreamHandlers map[uint32]nativeQualificationRestoreStreamHandler
	// guestVsockStreamHandlers receive Firecracker guest-initiated streams on
	// the per-instance <uds_path>_<port> endpoints. The outer compute VM cannot
	// bind VMADDR_CID_HOST, so daemon-wide AF_VSOCK listeners are not a valid
	// transport on the supported nested-virtualization topology.
	guestVsockStreamHandlers map[uint32]GuestVsockStreamHandler
	guestVsockLeaseHandlers  map[uint32]guestVsockLeaseReceiver
	functionPauseBarrier     func(string) error
	guestVsockObserver       GuestVsockTransportObserver
	// characterizationReceipts coordinate the receiver started during boot
	// with Manager.Wake's later WaitCharacterizationReport call. A single
	// accept loop owns each listener; every waiter observes the cached result.
	characterizationReceipts map[string]*characterizationReceipt
	// hcClient (issue #460 / ADR-053, ADR-057 / PR-D) is the
	// per-VMM *http.Client the waitReady HTTP probe reuses across
	// its 200ms-cadence loop. Lazily created by healthcheckClient
	// under mu; nil = first probe. 2s per-probe timeout bounds
	// the probe within the readyTimeout deadline. Its transport never
	// keeps a connection open into a guest (newHealthcheckClient).
	hcClient *http.Client
	recs     map[string]*instanceRecord // instance -> per-process bookkeeping (M6 builder VMs)
	// consoleOpens are console files Restore and boot start creating before
	// startJailer takes them (console_file.go). consoleLogDir overrides
	// /var/log/faas in tests.
	consoleOpens  map[string]*consoleFileOpen
	consoleLogDir string
	// consoleDrainWait overrides consoleTailDrainWait in tests.
	consoleDrainWait time.Duration
	// rings is the per-instance log ring buffer (issue #254 / Move 4).
	// Created in Boot/Restore before startJailer so cmd.Stdout can be wired
	// to the ring's writer; closed in Kill/DestroyWithExport so the byte
	// budget is released when the instance is gone (invariant §6.2-4).
	rings map[string]*logbuf.Ring
	// logBudget bounds the bytes every ring holds together (bug hunt H47).
	logBudget *logbuf.Budget
	// slowSubscriber (issue #309 / tier-2 DX) is the per-VMM
	// callback installed at every ring that registerRing
	// creates. Nil = no callback wired; registerRing skips the
	// SetSlowSubscriberCallback call entirely. Production
	// wires it from cmd/vmmd/main.go to a closure that calls
	// (*wire.OpsMetrics).IncLogDropped("slow_subscriber") via
	// WithSlowSubscriberCallback. The field is read under
	// v.mu inside registerRing so a swap is safe at runtime.
	slowSubscriber func()
	// evictedLine receives lines that cross the per-instance ring byte
	// budget. Production supplies a bounded async archive sink; the callback
	// must not perform disk or network I/O while the ring mutex is held.
	evictedLine           func(instance string, line logbuf.Line)
	committedLine         func(appID string, line logbuf.Line)
	instancePauseObserver func(string, bool)
	instanceLogObserver   func(appID, deploymentID, instance string) (func(logbuf.Line), func())
	instanceLogStops      map[string]func()
	// retiredLines receives the lines a ring still holds when its VM is
	// torn down. Without it a log volume under the ring budget never
	// reaches the archive, so a parked instance had no retained logs.
	retiredLines func(instance string, lines []logbuf.Line)
	// processExitSink receives the fact that a tracked Firecracker
	// process has exited. Manager owns the lifecycle decision; the
	// VMM only reports the reaped child. Kept outside the VMM
	// interface so injected VMMs remain source-compatible.
	processExitSink        func(instance string, exitCode int)
	processExitAttemptSink func(instance string, generation uint64, exitCode int)
	// materialisedTmp tracks tmp files materializeFromStorage created for
	// each instance so Kill/DestroyWithExport can Remove them on teardown.
	// Without this, the tmp files (in /tmp) outlive the chroot and leak
	// across thousands of wakes on a busy box.
	materialisedTmp        map[string][]string
	verifiedRuntimeSources *runtimeSourceCache
	runtimeSourceRoot      string
	runtimeDriveHandoffs   map[string]*runtimeDriveHandoff
	materialisedIdentity   map[string]resourceFileIdentity
	// bindMounts tracks image bind mounts used when a source and the jail
	// chroot are on different filesystems (the production jail is tmpfs).
	// The source mode is restored after the VM exits.
	bindMounts map[string][]ephemeralBind
	// buildkitSeedSources is each builder's host BuildKit seed drive, handed
	// back to builderd once the VM is gone (buildkit_seed_handback.go).
	// Guarded by mu.
	buildkitSeedSources map[string]string
	// driveBaseKeys is the storage key of the app layer each instance's
	// private drive started from, recorded at boot and restore. A park
	// uploads the drive as a delta against it (ADR-20261115213230). Guarded
	// by mu; an adopted instance has none and uploads its whole drive.
	driveBaseKeys map[string]string
	// bindSourceModes reference-counts temporary source permission widening
	// when multiple VMs bind the same shared base image concurrently. It is
	// keyed by path and inode: the artifact cache can rename a refreshed file
	// over a path while a running VM still holds the old inode, and the next
	// boot must bind the new file rather than fail.
	bindSourceModes map[bindSourceKey]bindSourceMode
	// fileConsole launches guests with their console file as stdout and
	// stderr (console_file.go). Guarded by mu.
	fileConsole bool
	// bootFailedConsoles holds instances whose cold boot never became
	// ready; Kill keeps their console (console_file.go) instead of deleting
	// it, so the guest's own account of the slow boot survives cleanup.
	bootFailedConsoles sync.Map
	// wakePhaseMetrics is the vmmd wake registry (ADR-098 C11), shared with
	// the Manager. Optional; every observation site is nil-safe.
	wakePhaseMetrics *WakePhaseMetrics
	// events is the wake-timeline fan-out (issue #517 / PR-C /
	// ADR-064). vmmd is the source for the corroborating wake.boot_observed
	// event and the canonical emit site for
	// wake.readiness_200 (the first 2xx probe). nil opts out
	// (pre-PR-C test fixtures).
	events *events.Platform
}

// StartupCPUBoostTailDuration is the bounded post-readiness window modeled on
// Cloud Run's startup CPU boost. The temporary quota remains capped by the
// startup profile (at most one host CPU) and is restored by vmmd after this
// duration without extending wake latency.
const StartupCPUBoostTailDuration = 10 * time.Second

// restoredCPUBoostTail is how long a restored VM keeps its boost once ready.
func restoredCPUBoostTail(l Lease) time.Duration {
	if l.executionCPUBoost {
		return api.ExecutionStartupCPUBoost
	}
	return StartupCPUBoostTailDuration
}

type startupCPUBoostTail struct {
	timer     *time.Timer
	lease     Lease
	workloads []WorkloadSpec
	profile   startupCPUProfile
	ctx       context.Context
	wakeID    string
	appID     string
	readyAt   time.Time
}

type ephemeralBind struct {
	source     string
	mountpoint string
	mode       os.FileMode
	file       resourceFileIdentity
	mount      *resourceMountIdentity
	target     *resourceFileIdentity // Placeholder behind the bind, before mounting.
	tracked    bool                  // Image bind intent; TUN in the child namespace is separate.
	released   bool                  // Permission reference released; journal retirement may still fail.
	// adopted marks a bind a previous vmmd made (adoption ADR §2): it lives
	// only in that vmmd's mount namespace, invisible here.
	adopted bool
}

// bindSourceKey names one bound source file: its path and the inode that was
// at the path when it was bound.
type bindSourceKey struct {
	path string
	file resourceFileIdentity
}

type bindSourceMode struct {
	mode os.FileMode
	refs int
	file resourceFileIdentity
	// handle pins the original inode so teardown can restore its mode even
	// when a snapshot writer atomically replaces the source pathname.
	handle *os.File
	// viaGuest: an adopted guest's source the cache had already re-staged or
	// evicted, so the handle came through the guest's own read-only bind
	// mount (adoptGuestBinds). It cannot change the mode, and the source path
	// no longer names this inode, so a failed restoration does not hold the
	// guest's teardown.
	viaGuest bool
}

// restoreTimingBreakdown is the vmmd-side breakdown of one successful
// snapshot restore. The timestamps are converted to integer milliseconds
// only when the wake-timeline event is emitted; keeping the struct in
// durations avoids making the restore path depend on the event wire shape.
type restoreTimingBreakdown struct {
	// Prepare carries the Manager.Wake phases that ran BEFORE this
	// JailerVMM.Restore window (ADR-192). They are outside TotalMs; the
	// timeline previously had no way to attribute that gap.
	Prepare              WakePrepareTimings
	RestoreGateWaitMs    int64
	ChrootMs             int64
	MaterializeMemMs     int64
	MaterializeVMStateMs int64
	ResolveImagesMs      int64
	StageDrivesMs        int64
	// TunJournalChecksMs .. CgroupFenceMs split the bind_tun window so an
	// optimisation targets the right thing; see bindTunTimings. Operator-
	// facing only: they ride the Debug record and the tun_* / cgroup_fence
	// vmmd_restore_phase_duration_seconds phases, and are deliberately NOT on
	// the wake.restore_breakdown event, which is a customer contract.
	TunJournalChecksMs int64
	TunWaitMntnsMs     int64
	TunWaitChrootMs    int64
	TunSetupJailMs     int64
	// TunSetupJailWorkUs is the legacy helper's self-reported duration.
	// The native path logs its parent-side breakdown separately.
	TunSetupJailWorkUs int64
	CgroupFenceMs      int64
	// StagePreBootFilesMs is the single drive session that writes
	// secrets.env / env.json / resolver / workload files onto drive1
	// (ADR-192). It was folded into StageSnapshotMs before, which made the
	// two-syscall mem/vmstate bind look expensive.
	StagePreBootFilesMs int64
	// PreBootJoinWaitMs is how long the restore waited for the concurrent
	// pre-boot write after the rest of the jail was staged. Operator-only.
	PreBootJoinWaitMs int64
	// StageWritableMs is the per-instance drive clone inside StageDrivesMs,
	// and PreBootSkipped reports whether the pre-boot write was skipped
	// because the captured drive already held it. Operator-only.
	StageWritableMs int64
	PreBootSkipped  bool
	StageSnapshotMs int64
	HelperMs        int64
	StartJailerMs   int64
	// NetworkWaitMs is how long the restore blocked on the overlapped wake
	// network before startJailer (wake_network.go). Operator-only, like the
	// TUN subphases: it is not on the customer wake.restore_breakdown event.
	NetworkWaitMs    int64
	BindTunMs        int64
	LoadSnapshotMs   int64
	ResumeHookMs     int64
	WaitReadyMs      int64
	TotalMs          int64
	ResolveArtifacts []restoreArtifactTiming
	// JournalSyncMs and JournalLockWaitMs are this wake's ADR-473 resource
	// journal cost across all phases, from the lease intent to readiness:
	// the fsyncs of its JournalCommits record commits, and the time those
	// commits waited behind other wakes' commits. They overlap the staging
	// phases above. Operator-only, like the TUN subphases.
	JournalSyncMs     int64
	JournalLockWaitMs int64
	JournalCommits    int
}

// restoreArtifactTiming attributes one restore input to where its bytes came
// from. Source is the discriminator that matters for placement: a local hit
// is a stat plus a bind, while "materialized" is a full streamed copy of the
// object out of the configured backend.
//
// Bytes mirrors coldBootArtifactTiming.Bytes. Without it a remote fetch and a
// local hit are only distinguishable by duration, which conflates "the object
// is large" with "the network was slow" — the two questions cross-node
// placement actually has to separate.
type restoreArtifactTiming struct {
	Artifact   string `json:"artifact"`
	Source     string `json:"source"`
	DurationMs int64  `json:"duration_ms"`
	Bytes      int64  `json:"bytes"`
}

type restoreArtifactSpec struct {
	artifact     string
	key          string
	errorContext string
}

type restoreArtifactResolution struct {
	restoreArtifactTiming
	path string
}

// coldBootTimingBreakdown accounts for the complete JailerVMM cold-boot
// window. Artifact resolution happens before boot(), so keeping the two sets
// of timings in one value prevents pre-guest storage work from disappearing
// behind Manager's aggregate bring_up phase.
type coldBootTimingBreakdown struct {
	// Backing (ADR-510) ran before this boot window and is outside TotalMs.
	Backing          BackingCheckTimings
	ResolveImagesMs  int64
	ChrootMs         int64
	ProvisionMs      int64
	StageRuntimeMs   int64
	PrepareConfigMs  int64
	HelperMs         int64
	StartJailerMs    int64
	BindTunMs        int64
	CgroupMs         int64
	WriteConfigMs    int64
	WaitReadyMs      int64
	QuotaRestoreMs   int64
	TotalMs          int64
	ResolveArtifacts []coldBootArtifactTiming
}

type coldBootArtifactTiming struct {
	Artifact   string `json:"artifact"`
	Source     string `json:"source"`
	DurationMs int64  `json:"duration_ms"`
	Bytes      int64  `json:"bytes"`
}

// instanceRecord tracks one firecracker child + build-specific options so
// DestroyWithExport can wait for exit, capture the code, and copy artifacts.
// The exited/exitCode fields are written exactly once by the watchdog goroutine
// started in startJailer; reads in DestroyWithExport block until the watchdog
// signals done via the cond.
type instanceRecord struct {
	waitErr     error // guarded by JailerVMM.mu; done alone cannot prove a failed Wait
	cmd         *exec.Cmd
	consolePath string        // serial console file used to detect a guest halt
	isBuilder   bool          // builderd owns the expected process exit/export path
	stopping    bool          // explicit stop owns the exit; guarded by JailerVMM.mu
	exited      bool          // set by the watchdog when cmd.Wait completes
	exitCode    int           // captured from cmd.Wait's ProcessState.ExitCode()
	done        chan struct{} // closed by the watchdog; readers <-done to wake
	// fileConsole marks a guest whose stdout and stderr are its console
	// file, not a pipe into vmmd (console_file.go).
	fileConsole bool
	// tailDone closes once the file-console tailer has drained the exited
	// guest's last output into the ring; nil without a tailer. Guarded by
	// JailerVMM.mu (console_file.go startConsoleTail).
	tailDone chan struct{}
	// oomKilled records the guest's ADR-121 workload OOM report so a startup
	// that then fails is explained as app_runtime_oom; guarded by JailerVMM.mu.
	oomKilled bool
	oomPeakMB int
	oomPlanMB int
}

// ringWriter is a thin io.Writer that forwards every Write call to the
// per-instance logbuf.Ring as a Line tagged with the configured stream
// ("stdout" or "stderr"). The ring buffers partial lines until '\n' and
// assigns the monotonic Seq, so this adapter is allocation-free per Write
// beyond a 1-field closure copy in the io.Writer interface.
type ringWriter struct {
	ring   *logbuf.Ring
	stream string
}

func (w *ringWriter) Write(p []byte) (int, error) {
	return w.ring.Write(w.stream, p)
}

// customerConsoleWriter separates the guest serial console from Firecracker's
// own stdout. Firecracker multiplexes both onto the child stdout pipe, while
// the customer log API promises only guest application/runtime output. The
// unfiltered stream is still copied to the root-owned console file by
// startJailer for operator diagnostics.
type customerConsoleWriter struct {
	mu      sync.Mutex
	ring    *logbuf.Ring
	pending []byte
	// initPanic is set while the kernel prints its "Attempted to kill init"
	// panic dump, which ends with "Rebooting in N seconds..".
	initPanic bool
}

func (w *customerConsoleWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending = append(w.pending, p...)
	for {
		newline := bytes.IndexByte(w.pending, '\n')
		if newline < 0 {
			break
		}
		line := append([]byte(nil), w.pending[:newline+1]...)
		w.pending = w.pending[newline+1:]
		if err := w.commitLocked(line); err != nil {
			return len(p), err
		}
	}
	// A guest that never writes '\n' must not grow vmmd's memory: drop an
	// over-long partial line, as the ring itself does past the same cap.
	if len(w.pending) > logbuf.MaxPartialLineBytes {
		w.pending = nil
	}
	return len(p), nil
}

// Flush commits a final line that has no trailing newline, such as a
// command's last `printf` before it exits. startJailer calls it once
// Firecracker has exited so the line reaches the ring before the job's
// output is captured or archived.
func (w *customerConsoleWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending) == 0 {
		return nil
	}
	line := append(w.pending, '\n')
	w.pending = nil
	return w.commitLocked(line)
}

// commitLocked filters one complete line and writes it to the ring.
func (w *customerConsoleWriter) commitLocked(line []byte) error {
	if w.dropInitPanicLocked(line) || firecrackerControlLine(line) || guestInitStageLine(line) || guestInitPlatformLine(line) || benignGuestKernelLine(line) || functionRunnerStartupLine(line) {
		return nil
	}
	// The guest serial console's tty turns every '\n' into "\r\n"
	// (ONLCR); the '\r' is the console's, not the app's, and reached the
	// logs API, drains and log search on every line (production-us
	// hunt #9, H9-108). An app's own trailing '\r' survives.
	if n := len(line); n >= 2 && line[n-2] == '\r' {
		line = append(line[:n-2], '\n')
	}
	_, err := w.ring.Write("stdout", line)
	return err
}

// functionRunnerStartupLine matches the function runner shim's two startup
// lines, e.g. "2026/10/25 02:29:10 go124 runner: serving on :8080 (handler=
// /app/handler, ...)" and "... h2c-listener: listening on :8080 (H2C-capable)".
// They opened every function cold boot's customer log on production-us rc.294
// (Hunt 14 H14-28). The runner's handler errors stay customer-visible.
func functionRunnerStartupLine(line []byte) bool {
	text := strings.TrimSpace(string(line))
	const stamp = len("2006/01/02 15:04:05 ")
	if len(text) <= stamp || text[4] != '/' || text[7] != '/' || text[10] != ' ' || text[13] != ':' || text[16] != ':' || text[19] != ' ' {
		return false
	}
	msg := text[stamp:]
	if strings.HasPrefix(msg, "h2c-listener: listening on ") {
		return true
	}
	runtime, rest, ok := strings.Cut(msg, " runner: serving on ")
	return ok && rest != "" && runtime != "" && !strings.ContainsAny(runtime, " \t")
}

// dropInitPanicLocked drops the kernel's panic dump after guest-init (PID 1)
// exits: "Kernel panic - not syncing: Attempted to kill init!", a register
// and call-trace dump, then "Rebooting in 1 seconds..". On production-us
// rc.294 a crash-looping app put 25 such lines in its customer log (Hunt 14
// H14-26). guest-init's own reason line, e.g. "guest-init: app crash-looped
// after 3 restart(s)", comes first and stays; the unfiltered console file
// keeps the dump for operators.
func (w *customerConsoleWriter) dropInitPanicLocked(line []byte) bool {
	message, ok := kernelConsoleMessage(line)
	if !ok {
		return false
	}
	if strings.HasPrefix(message, "Kernel panic - not syncing: Attempted to kill init!") {
		w.initPanic = true
		return true
	}
	if !w.initPanic {
		return false
	}
	if strings.HasPrefix(message, "Rebooting in ") {
		w.initPanic = false
	}
	return true
}

// kernelConsoleMessage returns the message of a dmesg-formatted console line
// such as "[ 6744.209731] Kernel panic - not syncing: ...".
func kernelConsoleMessage(line []byte) (string, bool) {
	text := strings.TrimSpace(string(line))
	if !strings.HasPrefix(text, "[") {
		return "", false
	}
	end := strings.IndexByte(text, ']')
	if end < 0 {
		return "", false
	}
	stamp := strings.TrimSpace(text[1:end])
	if stamp == "" {
		return "", false
	}
	for _, r := range stamp {
		if (r < '0' || r > '9') && r != '.' {
			return "", false
		}
	}
	return strings.TrimSpace(text[end+1:]), true
}

// guestInitStageLine matches guest-init's internal boot-progress markers
// ("guest-init: stage pivot"). They are kept in the unfiltered console file for
// operators; customers saw them at the top of every job task log (hunt #8).
// guest-init's app restart and crash lines stay customer-visible.
func guestInitStageLine(line []byte) bool {
	return bytes.HasPrefix(bytes.TrimSpace(line), []byte("guest-init: stage "))
}

// guestInitPlatformMessages are the leading words of guest-init's own log
// messages about platform plumbing. guest-init logs through Go's default slog
// handler onto the console, so they reached every customer's logs and drains
// as app stdout - three "WARN stateless advisory fanotify_mark failed" lines
// on every boot (hunt #10, H10-15). The console file keeps them for operators.
var guestInitPlatformMessages = []string{
	"workload identity proxy ", "event publish proxy ", "outbound relay ",
	"stateless advisory", "trace bridge ", "tail_events proxy ", "vsock ",
	"sidecar ", "healthcheck: ", "WatchOOM",
	// Every boot also logged these four; the tail_events prefix above was
	// spelled with a space and never matched (hunt #10, after rc.261).
	"framework_ready ", "secrets loaded", "api_env loaded",
	// Boot characterization and port normalization (H10-56).
	"characterization ", "portnorm ",
	// Job exit/cancel delivery over vsock: "INFO job-exit shipped ... attempt=1"
	// ended every job task log, its attempt being the vsock retry rather than
	// the task attempt the log header names (hunt #10).
	"job-exit ", "job cancel ",
	// App-task exec listener: "INFO fork exec listener started
	// vsock_port=1034" opened every cold boot's customer log on
	// production-us rc.294 (Hunt 14 H14-27).
	"fork exec listener ",
}

// guestInitPlatformLine matches a default-slog line ("2006/01/02 15:04:05
// LEVEL msg ...") whose message is one of guestInitPlatformMessages. The
// message match keeps customer apps that also log in this format visible.
func guestInitPlatformLine(line []byte) bool {
	text := strings.TrimSpace(string(line))
	const stamp = len("2006/01/02 15:04:05 ")
	if len(text) <= stamp || text[4] != '/' || text[7] != '/' || text[10] != ' ' || text[13] != ':' || text[16] != ':' || text[19] != ' ' {
		return false
	}
	level, msg, ok := strings.Cut(text[stamp:], " ")
	if !ok {
		return false
	}
	switch level {
	case "DEBUG", "INFO", "WARN", "ERROR":
	default:
		return false
	}
	for _, prefix := range guestInitPlatformMessages {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return false
}

// benignGuestKernelLine matches kernel messages every guest prints that only
// describe Gregale's VM shape. The guest kernel needs CONFIG_PCI to parse
// Firecracker's ACPI tables, but Firecracker runs without its PCI transport,
// so pci_arch_init reports the missing config space at KERN_ERR on every boot
// (ADR-983). The unfiltered console file keeps it for operators.
func benignGuestKernelLine(line []byte) bool {
	text := strings.TrimSpace(string(line))
	if strings.HasPrefix(text, "[") {
		if end := strings.IndexByte(text, ']'); end >= 0 {
			text = strings.TrimSpace(text[end+1:])
		}
	}
	switch text {
	case "PCI: Fatal: No config space access function found",
		// Every job task and stopped VM halts without ACPI power-off.
		"reboot: Power off not available: System halted instead":
		return true
	}
	return false
}

// stripFirecrackerTimestamp drops the wall-clock token Firecracker's logger
// prints before its "[instance:origin]" header, for example
// "2026-09-22T18:27:44.308421861 [id:main] Running Firecracker v1.7.0".
// Without this every production control line bypassed the filter, which only
// recognised lines that start with "[" (issue #3362). A leading token that
// is not timestamp-shaped is left alone.
func stripFirecrackerTimestamp(line string) string {
	token, rest, ok := strings.Cut(line, " ")
	if !ok || len(token) < len("2006-01-02T15:04:05") || !strings.HasPrefix(strings.TrimSpace(rest), "[") {
		return line
	}
	for _, r := range token {
		if (r < '0' || r > '9') && r != '-' && r != ':' && r != '.' && r != 'T' && r != 'Z' && r != '+' {
			return line
		}
	}
	return strings.TrimSpace(rest)
}

func firecrackerControlLine(line []byte) bool {
	trimmed := stripFirecrackerTimestamp(strings.TrimSpace(string(line)))
	if !strings.HasPrefix(trimmed, "[") {
		return false
	}
	headerEnd := strings.IndexByte(trimmed, ']')
	if headerEnd < 0 {
		return false
	}
	header := trimmed[:headerEnd+1]
	body := strings.ToLower(strings.TrimSpace(trimmed[headerEnd+1:]))
	// Firecracker's structured logger uses these origin names for control
	// plane output. The guest serial stream is also multiplexed onto stdout,
	// so filtering at this boundary keeps snapshot/API details out of the
	// customer log ring while the unfiltered copy still lands in consolePath.
	for _, origin := range []string{":fc_api]", ":api_server]", ":vmm]", ":snapshot]"} {
		if strings.Contains(header, origin) {
			return true
		}
	}
	// vCPU threads log as "[instance:fc_vcpu N]": resume bookkeeping and the
	// guest port I/O Firecracker does not emulate, such as the PCI probes a
	// Firecracker 1.17 guest makes at boot.
	if strings.Contains(header, ":fc_vcpu ") {
		return true
	}
	// The :main origin carries both Firecracker startup/restore diagnostics and
	// guest serial output. Keep the latter unless the message contains a
	// known Firecracker control marker; customer applications are free to use
	// bracketed prefixes such as `[my-app:main]`.
	if !strings.Contains(header, ":main]") {
		return false
	}
	for _, marker := range []string{
		"running firecracker",
		"listening on api socket",
		"vmm is stopping",
		"killing vcpu threads",
		"successfully started microvm",
		"firecracker exiting",
		"host cpu vendor",
		"snapshot cpu vendor",
		"device kick",
		"kick devices",
		"kick net ",
		"kick entropy ",
		"kick block ",
		"kick vsock",
		"kick pmem ",
		// Restore's per-device kicks: "[Vsock:vsock] notifying tx queue",
		// "[Balloon:balloon] notifying queues", "[Vsock:vsock] signaling
		// event queue" (hunt #10, every wake of an rc.257 app).
		"] notifying ",
		"] signaling ",
		"development preview",
		"vmm action took",
		"api server",
		"request was executed successfully",
		"api request took",
		"snapshot/load",
		"snapshot load",
		// Firecracker 1.17 net device before the guest driver binds it:
		// "Net: The device is not yet activated. Spurious event received: 3".
		// It reached every job task's customer log on production-us
		// (Hunt 12).
		"spurious event received",
		// Firecracker's API thread waking the VMM loop with nothing queued:
		// "Got a spurious notification from api thread". It reached a
		// queue worker's customer log on production-us rc.294 (Hunt 14
		// H14-5).
		"spurious notification from api thread",
		// Firecracker's vsock device losing a host-side stream, e.g. "vsock:
		// error writing to local stream (lp=1027, pp=…): GuestMemoryMmap(
		// IOError(Os { code: 32, kind: BrokenPipe … }))". It reached a
		// function's customer log on production-us rc.336 (Hunt 32 H32-69).
		"vsock: error ",
		// Firecracker's logger rate limiter summarising lines it dropped:
		// "3 messages were suppressed due to rate limiting". It reached a
		// Node app's followed log on production rc.369 (prod hunt r25).
		"messages were suppressed due to rate limiting",
	} {
		if strings.Contains(body, marker) {
			return true
		}
	}
	return false
}

// ringFor returns the per-instance ring registered for instance, or nil
// when the instance never had one (legacy Boot callers, test seams).
// Caller may be holding v.mu; the function takes and releases it.
func (v *JailerVMM) ringFor(instance string) *logbuf.Ring {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.rings[instance]
}

// LogRing returns the per-instance log ring, or nil if instance is not
// alive on this vmmd. Used by vmmdgrpc.Server.Logs to fan frames out to
// subscribers. nil-safe so the gRPC handler can treat "no ring" as a
// NotFound without a separate liveness check.
func (v *JailerVMM) LogRing(instance string) *logbuf.Ring {
	return v.ringFor(instance)
}

// registerRing creates a fresh ring for the instance, replacing any prior
// ring (which is closed and discarded). Called from Boot/Restore before
// startJailer so cmd.Stdout can be wired to the writer.
//
// Returns the ring pointer for callers that want to pre-publish a line
// (e.g. M6 builder VMs writing the build-done marker).
func (v *JailerVMM) registerRing(instance string) *logbuf.Ring {
	return v.registerAppRing(instance, "")
}

func (v *JailerVMM) registerAppRing(instance, appID string) *logbuf.Ring {
	return v.registerDeploymentRing(instance, appID, "", "")
}

// registerLeaseRing registers the lease's ring with the app and deployment
// identity the wake carried in its correlation fields. Builder VMs get an
// anonymous ring, so build output never counts as the app's log lines
// (ADR-746) or reaches app log observers.
func (v *JailerVMM) registerLeaseRing(ctx context.Context, l Lease) *logbuf.Ring {
	if l.IsBuilder {
		return v.registerRing(l.Instance)
	}
	fields, _ := wire.FromContext(ctx)
	return v.registerDeploymentRing(l.Instance, fields.AppID, fields.DeploymentID, l.Plan)
}

// plan sets the ring's hourly log byte allowance (ADR-20261104085150); an
// empty plan leaves it unbounded.
func (v *JailerVMM) registerDeploymentRing(instance, appID, deploymentID string, plan api.Plan) *logbuf.Ring {
	v.mu.Lock()
	defer v.mu.Unlock()
	if stop := v.instanceLogStops[instance]; stop != nil {
		stop()
		delete(v.instanceLogStops, instance)
	}
	if old, ok := v.rings[instance]; ok {
		_ = old.Close()
	}
	r := logbuf.New(0) // 0 -> logbuf.DefaultMaxBytes (10 MiB)
	r.SetBudget(v.logBudget)
	if appID != "" {
		r.SetHourlyByteAllowance(plan.LogBytesPerInstanceHour())
	}
	// Install the per-VMM slow-subscriber callback (issue
	// #309 / tier-2 DX). The callback fires once per Write
	// that hit at least one full subscriber channel — the
	// counter semantics that map to the
	// apid_logs_dropped_total{reason="slow_subscriber"}
	// increment the dashboard queries. nil-safe: tests that
	// construct a JailerVMM without WithSlowSubscriberCallback
	// see the original behaviour (no callback wired, no
	// metric increment).
	if v.slowSubscriber != nil {
		r.SetSlowSubscriberCallback(v.slowSubscriber)
	}
	if v.evictedLine != nil {
		evictedLine := v.evictedLine
		r.SetEvictCallback(func(line logbuf.Line) {
			evictedLine(instance, line)
		})
	}
	var observe func(logbuf.Line)
	if v.instanceLogObserver != nil && appID != "" {
		var stop func()
		observe, stop = v.instanceLogObserver(appID, deploymentID, instance)
		if v.instanceLogStops == nil {
			v.instanceLogStops = map[string]func(){}
		}
		v.instanceLogStops[instance] = stop
	}
	if (v.committedLine != nil || observe != nil) && appID != "" {
		cb := v.committedLine
		r.SetCommitCallback(func(line logbuf.Line) {
			if cb != nil {
				cb(appID, line)
			}
			if observe != nil {
				observe(line)
			}
		})
	}
	v.rings[instance] = r
	return r
}

// WithSlowSubscriberCallback installs (or replaces, when cb is
// non-nil) the per-ring slow-subscriber callback every future
// registerRing call will wire (issue #309 / tier-2 DX). The
// callback fires once per ring Write whose Publish loop hit a
// full subscriber channel. Returns the receiver so the
// constructor call site reads as a fluent chain, matching the
// WithStorage precedent.
//
// The callback is captured by closure at install time; the
// typical wiring is:
//
//	jailer := fcvm.NewJailerVMM(...).WithStorage(...).
//	    WithSlowSubscriberCallback(func() {
//	        ops.IncLogDropped("slow_subscriber")
//	    })
//
// Passing nil uninstalls (subsequent rings get no callback) —
// useful for tests that swap the metric sink.
func (v *JailerVMM) WithSlowSubscriberCallback(cb func()) *JailerVMM {
	v.mu.Lock()
	v.slowSubscriber = cb
	v.mu.Unlock()
	return v
}

// WithLogCommitCallback adds an observer of newly received app log lines;
// observers run in the order they were added, so independent consumers (MCP
// protocol metrics, ADR-746 line counts) never displace each other. App
// identity comes from the scheduler's correlation envelope captured before
// guest startup.
func (v *JailerVMM) WithLogCommitCallback(cb func(appID string, line logbuf.Line)) *JailerVMM {
	if cb == nil {
		return v
	}
	v.mu.Lock()
	if prev := v.committedLine; prev != nil {
		next := cb
		cb = func(appID string, line logbuf.Line) {
			prev(appID, line)
			next(appID, line)
		}
	}
	v.committedLine = cb
	v.mu.Unlock()
	return v
}

// WithInstanceLogObserver adds bounded, non-blocking lifecycle and log
// callbacks; observers run in the order they were added. Identities come from
// host context. Stop must be idempotent.
func (v *JailerVMM) WithInstanceLogObserver(cb func(string, string, string) (func(logbuf.Line), func())) *JailerVMM {
	if cb == nil {
		return v
	}
	v.mu.Lock()
	if prev := v.instanceLogObserver; prev != nil {
		cb = chainInstanceLogObservers(prev, cb)
	}
	v.instanceLogObserver = cb
	v.mu.Unlock()
	return v
}

func chainInstanceLogObservers(first, second func(string, string, string) (func(logbuf.Line), func())) func(string, string, string) (func(logbuf.Line), func()) {
	return func(appID, deploymentID, instance string) (func(logbuf.Line), func()) {
		observeFirst, stopFirst := first(appID, deploymentID, instance)
		observeSecond, stopSecond := second(appID, deploymentID, instance)
		observe := func(line logbuf.Line) {
			if observeFirst != nil {
				observeFirst(line)
			}
			if observeSecond != nil {
				observeSecond(line)
			}
		}
		stop := func() {
			if stopFirst != nil {
				stopFirst()
			}
			if stopSecond != nil {
				stopSecond()
			}
		}
		return observe, stop
	}
}

// WithInstancePauseObserver reports successful host pause/resume transitions.
func (v *JailerVMM) WithInstancePauseObserver(cb func(string, bool)) *JailerVMM {
	v.mu.Lock()
	v.instancePauseObserver = cb
	v.mu.Unlock()
	return v
}
func (v *JailerVMM) observeInstancePause(instance string, paused bool) {
	v.mu.Lock()
	cb := v.instancePauseObserver
	v.mu.Unlock()
	if cb != nil {
		cb(instance, paused)
	}
}

// WithLogEvictionCallback installs the per-line callback every future ring
// invokes when a line leaves the in-memory byte budget. The callback runs
// under the ring mutex, so callers should enqueue to a bounded async sink.
func (v *JailerVMM) WithLogEvictionCallback(cb func(instance string, line logbuf.Line)) *JailerVMM {
	v.mu.Lock()
	v.evictedLine = cb
	v.mu.Unlock()
	return v
}

// WithLogRetireCallback installs the callback that receives every line a
// ring still holds when an app VM's ring is retired (park, destroy, failed
// boot). The callback runs outside the ring lock.
func (v *JailerVMM) WithLogRetireCallback(cb func(instance string, lines []logbuf.Line)) *JailerVMM {
	v.mu.Lock()
	v.retiredLines = cb
	v.mu.Unlock()
	return v
}

// WithProcessExitSink installs the callback for an unexpected Firecracker
// process exit. Passing nil disables the callback.
func (v *JailerVMM) WithProcessExitSink(cb func(instance string, exitCode int)) *JailerVMM {
	v.mu.Lock()
	v.processExitSink = cb
	v.processExitAttemptSink = nil
	v.mu.Unlock()
	return v
}

// WithProcessExitAttemptSink includes the process attempt in each notification,
// so a late exit cannot terminate a replacement VM with the same instance ID.
func (v *JailerVMM) WithProcessExitAttemptSink(cb func(string, uint64, int)) *JailerVMM {
	v.mu.Lock()
	v.processExitAttemptSink = cb
	v.processExitSink = nil
	v.mu.Unlock()
	return v
}

// unregisterRing closes the ring and removes it from the map. Idempotent
// — Kill/DestroyWithExport always call this so a park/unpark cycle frees
// the byte budget (invariant §6.2-4: parked app = zero RAM).
func (v *JailerVMM) unregisterRing(instance string) {
	v.retireRing(instance, false)
}

// retireRing is unregisterRing that, when archive is set, hands the ring's
// retained lines to the archive callback. Closing first freezes the ring, so
// the snapshot is exactly what the VM wrote; evicted lines already went
// through evictedLine and are not repeated.
func (v *JailerVMM) retireRing(instance string, archive bool) {
	v.mu.Lock()
	r, ok := v.rings[instance]
	if stop := v.instanceLogStops[instance]; stop != nil {
		stop()
		delete(v.instanceLogStops, instance)
	}
	if ok {
		delete(v.rings, instance)
	}
	retired := v.retiredLines
	v.mu.Unlock()
	if !ok {
		return
	}
	_ = r.Close()
	if archive && retired != nil {
		if lines := r.Snapshot(1); len(lines) > 0 { // Seq starts at 1; <=0 means "tail from now"
			retired(instance, lines)
		}
	}
}

// NewJailerVMM constructs a JailerVMM. readyTimeout of 0 defaults to 30s (the
// COLD_BOOTING ceiling, spec §6.1).
func NewJailerVMM(chrootBase string, readyTimeout time.Duration) *JailerVMM {
	if readyTimeout <= 0 {
		readyTimeout = 30 * time.Second
	}
	return &JailerVMM{
		chrootBase:               chrootBase,
		fcName:                   resolveFCChrootName(),
		readyTimeout:             readyTimeout,
		destroyWait:              10 * time.Minute, // builder timeout (spec §1 BuildTimeoutSeconds) + headroom
		exportMaxBytes:           0,                // resolved to api.MaxExportedLayerBytes at first export
		proc:                     make(map[string]*exec.Cmd),
		clients:                  make(map[string]*http.Client),
		cpuBoostTails:            make(map[string]*startupCPUBoostTail),
		guestVsockListeners:      make(map[guestVsockListenerKey]*net.UnixListener),
		guestVsockStreamHandlers: make(map[uint32]GuestVsockStreamHandler),
		characterizationReceipts: make(map[string]*characterizationReceipt),
		recs:                     make(map[string]*instanceRecord),
		rings:                    make(map[string]*logbuf.Ring),
		logBudget:                logbuf.NewBudget(api.VmmdLogRingBudgetBytes, api.VmmdLogRingFloorBytes),
		materialisedTmp:          make(map[string][]string),
		bindMounts:               make(map[string][]ephemeralBind),
		bindSourceModes:          make(map[bindSourceKey]bindSourceMode),
		restorePrefetch:          newRestorePrefetchStore(),
		preBoot:                  newPreBootLedger(),
	}
}

// WithServiceProxyCA installs a public CA bundle for guest service clients.
// vmmd validates the bundle before constructing the VMM; the copy is stable
// for this process and participates in the pre-boot restore digest.
func (v *JailerVMM) WithServiceProxyCA(pem []byte) *JailerVMM {
	v.serviceProxyCAPEM = append([]byte(nil), pem...)
	return v
}

// WithDataAPIInspectionCA configures only the task-inspection trust anchor.
func (v *JailerVMM) WithDataAPIInspectionCA(pem []byte) *JailerVMM {
	v.dataAPIInspectionCAPEM = append([]byte(nil), pem...)
	return v
}

// DataAPIInspectionCA supplies a private copy to the app-task dispatcher.
func (v *JailerVMM) DataAPIInspectionCA() []byte {
	return append([]byte(nil), v.dataAPIInspectionCAPEM...)
}

// PrepareJailHelper stages the release-matched helper in the chroot base before
// vmmd starts serving wake requests. Keeping this work on the daemon startup
// path prevents the first Boot or Restore after a restart from paying for the
// helper copy. It also surfaces a missing or unusable helper before vmmd
// advertises capacity.
func (v *JailerVMM) PrepareJailHelper() error {
	_, err := v.ensureMountHelper()
	return err
}

// WithStorage wires the artifact backend the VMM uses for snapshot blob
// (de)serialization. Issue #96 / ADR-025 axis 2 — when Restore carries a
// StorageKey, the VMM streams the bytes through Storage.Get into a tmp
// file and uses the absolute path for the chroot staging step. On
// Snapshot, the produced mem blob is Put under the configured StorageKey
// after the move-out. Calling WithStorage(nil) clears the override and
// restores the legacy MemPath-only contract (one-release deprecation
// window).
func (v *JailerVMM) WithStorage(s storage.StorageBackend) *JailerVMM {
	v.storage = s
	return v
}

// WithRestoreConcurrency bounds concurrent snapshot restores in this vmmd.
// Waiting for a slot remains inside Restore's measured interval, so the gate
// cannot hide queueing from the platform wake SLI. Values below one disable
// the gate for backwards-compatible test seams; production config rejects
// them before constructing the VMM.
func (v *JailerVMM) WithRestoreConcurrency(limit int) *JailerVMM {
	if limit < 1 {
		v.restoreSlots = nil
		return v
	}
	v.restoreSlots = make(chan struct{}, limit)
	return v
}

func (v *JailerVMM) acquireRestoreSlot(ctx context.Context) (func(), error) {
	if v == nil || v.restoreSlots == nil {
		return func() {}, nil
	}
	select {
	case v.restoreSlots <- struct{}{}:
		return func() { <-v.restoreSlots }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("vmm: wait for snapshot restore slot: %w", ctx.Err())
	}
}

// WithEvents stamps the wake-timeline fan-out (issue #517 / PR-C /
// ADR-064) on the VMM. vmmd is the source for the corroborating wake.boot_observed event at the
// gRPC server and the
// canonical emit site for wake.readiness_200 (the first 2xx probe).
// Sibling of WithStorage — nil opts out (pre-PR-C fixtures).
func (v *JailerVMM) WithEvents(p *events.Platform) VMM {
	v.events = p
	return v
}

// WithWakePhaseMetrics stamps the vmmd wake registry on the VMM so restore
// can report per-artifact materialization alongside the per-wake event.
//
// The same *WakePhaseMetrics the Manager holds: restore input resolution
// happens down here in the VMM while the Manager owns the wake-phase
// histogram, and the two belong on one registry so an operator reads the
// whole wake from a single scrape. Sibling of WithEvents — nil opts out, and
// every observation site is nil-safe, so fixtures that skip this keep
// working.
func (v *JailerVMM) WithWakePhaseMetrics(m *WakePhaseMetrics) *JailerVMM {
	v.wakePhaseMetrics = m
	return v
}

// observeRestoreArtifacts mirrors the restore breakdown's artifact list into
// the wake registry. The event carries the per-wake detail for forensics; the
// histogram is what a dashboard or an alert can actually read, which is the
// difference between being able to reconstruct one slow wake and being able
// to see cross-node fetch cost as a trend.
func (v *JailerVMM) observeRestoreArtifacts(timings []restoreArtifactTiming) {
	if v == nil || v.wakePhaseMetrics == nil {
		return
	}
	for _, t := range timings {
		v.wakePhaseMetrics.ObserveMaterialize(t.Artifact, t.Source, t.DurationMs, t.Bytes)
	}
}

// resolveFCChrootName returns the directory name jailer will use for the chroot:
// jailer resolves the --exec-file symlink and uses the REAL binary's basename, so
// a `firecracker -> firecracker-v1.7.0` symlink (both the ansible role and the
// Lima loop ship one) makes jailer build .../firecracker-v1.7.0/<id>/root. The
// Manager must place the config/drives in that same dir, so it tracks the same
// resolved basename here. Falls back to the plain name off the metal path.
func resolveFCChrootName() string {
	p, err := exec.LookPath(FirecrackerBin)
	if err != nil {
		return FirecrackerBin
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Base(real)
	}
	return filepath.Base(p)
}

// DetectFirecrackerVersion runs `firecracker --version` and returns the version
// string (e.g. "1.7.0"). Snapshots are pinned to this value (ADR-005); on a
// change every snapshot goes stale and apps re-snapshot via cold boot.
func DetectFirecrackerVersion(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, FirecrackerBin, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("vmm: firecracker --version: %w", err)
	}
	// First line looks like "Firecracker v1.7.0".
	line := out
	if i := bytes.IndexByte(out, '\n'); i >= 0 {
		line = out[:i]
	}
	fields := bytes.Fields(line)
	if len(fields) == 0 {
		return "", fmt.Errorf("vmm: unexpected version output %q", out)
	}
	return string(bytes.TrimPrefix(fields[len(fields)-1], []byte("v"))), nil
}

func (v *JailerVMM) chrootRoot(instance string) string {
	return filepath.Join(v.chrootBase, v.fcName, instance, "root")
}

// JailRoot is the version-scoped directory whose immediate children are
// the per-instance chroots — the parent of every chrootRoot. Exported
// for the startup orphan sweep (ReapOrphanedJails), which has to
// enumerate instances that this process never created and therefore
// cannot ask the live map about.
//
// The fcName segment is the jailer's own naming (it derives the
// directory from the exec-file basename), so the path is only correct
// for the Firecracker binary this VMM was resolved against — which is
// exactly the set of chroots a restarted vmmd can still act on.
func (v *JailerVMM) JailRoot() string {
	return filepath.Join(v.chrootBase, v.fcName)
}

// writableDriveImageName is the jail name of a writable drive: the scratch
// or app layer is layer.ext4, and a builder's BuildKit seed copy has its own
// name so the two never overwrite each other.
func writableDriveImageName(d Drive) string {
	if d.DriveID == DriveBuildKitSeed {
		return buildkitSeedImageName
	}
	return layerImageName
}

// resolveDriveImage finds the writable drive inside Jailer’s chroot. The
// canonical layer name is used when present; builderd and older callers may
// preserve the source basename, so accept a single ext4 fallback as well.
func (v *JailerVMM) resolveDriveImage(instance string) (string, error) {
	root := v.chrootRoot(instance)
	canonical := filepath.Join(root, layerImageName)
	if _, err := os.Stat(canonical); err == nil {
		return canonical, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("resolve drive1: read chroot root: %w", err)
	}
	var found string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".ext4") || entry.Name() == buildkitSeedImageName || entry.Name() == sandboxVolumeImageName ||
			isNamedVolumeDrive(entry.Name()) {
			continue
		}
		if found != "" {
			return "", fmt.Errorf("resolve drive1: multiple ext4 images in %s", root)
		}
		found = entry.Name()
	}
	if found == "" {
		return "", fmt.Errorf("resolve drive1: no ext4 image in %s", root)
	}
	return filepath.Join(root, found), nil
}

func (v *JailerVMM) socketPath(instance string) string {
	return filepath.Join(v.chrootRoot(instance), APISockName)
}

// BootColdBoot is the cold-boot leg of Wake (spec §4.4 / cold boot must
// always work, ADR-005). It materializes the kernel/base/layer StorageBackend
// keys through the configured StorageBackend, builds the VMConfig from
// the resolved tmp paths, then delegates to Boot for chroot staging +
// jailer start + readiness wait.
//
// #96 / ADR-025 axis 2 (PR #116): BootColdBoot is the seam where keys
// become host paths the FC daemon can read. Same pattern as the
// mem-blob materialize in Restore (line ~209 above): keys go in,
// tmp paths come out, trackMaterialised handles cleanup so the
// deferred Kill sweeps the tmp files alongside the chroot (which is
// already on tmpfs, per spec §11).
func (v *JailerVMM) BootColdBoot(ctx context.Context, l Lease, spec ColdBootSpec) (err error) {
	if err := v.prepareJournalLaunch(l); err != nil {
		return err
	}
	t0 := time.Now()
	if err := spec.Validate(); err != nil {
		return fmt.Errorf("vmm: cold boot: %w", err)
	}
	breakdown := coldBootTimingBreakdown{Backing: spec.Backing}
	kernelSrc, timing, err := v.resolveColdBootArtifact(ctx, l.Instance, "kernel", spec.KernelKey)
	if err != nil {
		return fmt.Errorf("vmm: stage kernel: %w", err)
	}
	breakdown.ResolveArtifacts = append(breakdown.ResolveArtifacts, timing)
	baseSrc, timing, err := v.resolveColdBootArtifact(ctx, l.Instance, "base", spec.BaseKey)
	if err != nil {
		return fmt.Errorf("vmm: stage base: %w", err)
	}
	breakdown.ResolveArtifacts = append(breakdown.ResolveArtifacts, timing)
	// Issue #463 / ADR-069 / PR-B: when Workloads is empty, the
	// legacy single-workload path resolves spec.LayerKey once.
	// When Workloads is non-empty, we resolve each workload's
	// StorageBackend key in turn and overwrite the StorageKey
	// field with the staged tmp path so BuildColdBootConfig's
	// PathOnHost reads point at the chroot-basename tmp files.
	if len(spec.Workloads) == 0 {
		v.setDriveBaseKey(l.Instance, spec.LayerKey)
		layerSrc, layerTiming, mErr := v.resolveColdBootArtifact(ctx, l.Instance, "main", spec.LayerKey)
		if mErr != nil {
			return fmt.Errorf("vmm: stage layer: %w", mErr)
		}
		breakdown.ResolveArtifacts = append(breakdown.ResolveArtifacts, layerTiming)
		spec.LayerKey = layerSrc
	} else {
		v.setDriveBaseKey(l.Instance, spec.Workloads[0].StorageKey)
		for i := range spec.Workloads {
			artifact := "main"
			if i > 0 {
				artifact = fmt.Sprintf("sidecar:%s", spec.Workloads[i].Name)
			}
			resolved, workloadTiming, mErr := v.resolveColdBootArtifact(ctx, l.Instance, artifact, spec.Workloads[i].StorageKey)
			if mErr != nil {
				return fmt.Errorf("vmm: stage workload %d (%s): %w", i, spec.Workloads[i].Name, mErr)
			}
			breakdown.ResolveArtifacts = append(breakdown.ResolveArtifacts, workloadTiming)
			spec.Workloads[i].StorageKey = resolved
		}
	}
	if spec.AgentInput && spec.InputKey != "" {
		inputSrc, inputTiming, iErr := v.resolveColdBootArtifact(ctx, l.Instance, "input", spec.InputKey)
		if iErr != nil {
			return fmt.Errorf("vmm: stage input: %w", iErr)
		}
		breakdown.ResolveArtifacts = append(breakdown.ResolveArtifacts, inputTiming)
		spec.InputKey = inputSrc
	}
	for _, c := range []struct {
		artifact string
		key      *string
	}{{"context-src", &spec.ContextSrcKey}, {"context-deps", &spec.ContextDepsKey}, {"context-pkg", &spec.ContextPkgKey}} {
		if *c.key == "" {
			continue
		}
		resolved, timing, cErr := v.resolveColdBootArtifact(ctx, l.Instance, c.artifact, *c.key)
		if cErr != nil {
			return fmt.Errorf("vmm: stage %s: %w", c.artifact, cErr)
		}
		breakdown.ResolveArtifacts = append(breakdown.ResolveArtifacts, timing)
		*c.key = resolved
	}
	breakdown.ResolveImagesMs = time.Since(t0).Milliseconds()
	// Build VMConfig from the resolved paths. Drive paths become the
	// tmp paths so provision (line ~941) stages them as basenames.
	// spec.Tap isn't used in the config — the Veth is plumbed by the
	// caller (Manager) before Boot runs.
	spec.KernelKey = kernelSrc
	spec.BaseKey = baseSrc
	// Issue #460 / ADR-053, ADR-057 / PR-D: per-deployment readiness
	// override. Empty path + disabled gRPC keeps legacy TCP readiness;
	// otherwise waitReady uses the selected HTTP or gRPC probe on :8080.
	if spec.SkipReady {
		if err = v.bootNoWait(ctx, l, BuildColdBootConfig(spec, l.Slot), spec.Workloads, spec.SecretsEnvJSON, spec.APIEnvJSON, spec.ServiceDiscoveryIP, spec.AppTask, nil, &breakdown); err != nil {
			return err
		}
		// Builder, execution and agent run boots skip readiness. They are
		// logged, not emitted: the breakdown event and its metrics are the
		// app cold-boot SLO's.
		breakdown.TotalMs = time.Since(t0).Milliseconds()
		v.logColdBootBreakdown(ctx, l, breakdown)
		return nil
	}
	if err = v.boot(withProbeHost(ctx, spec.ProbeHost), l, BuildColdBootConfig(spec, l.Slot), false, spec.HealthcheckPath, spec.HealthcheckGRPC, spec.HealthcheckGRPCService, spec.ImageHealthcheckRequired, spec.StartupDeadlineS, spec.ExecutionMode, spec.WorkerPushDelivery, spec.Workloads, spec.SecretsEnvJSON, spec.APIEnvJSON, spec.ServiceDiscoveryIP, spec.AppTask, nil, &breakdown); err != nil {
		return err
	}
	breakdown.TotalMs = time.Since(t0).Milliseconds()
	v.emitColdBootBreakdown(ctx, l, time.Now(), breakdown)
	v.logColdBootBreakdown(ctx, l, breakdown)
	return nil
}

func (v *JailerVMM) bootNoWait(ctx context.Context, l Lease, cfg VMConfig, workloads []WorkloadSpec, secretsEnvJSON, apiEnvJSON []byte, serviceDiscoveryIP string, appTask bool, jobManifest *JobManifest, breakdown *coldBootTimingBreakdown) error {
	return v.boot(ctx, l, cfg, true, "", false, "", false, 0, "", false, workloads, secretsEnvJSON, apiEnvJSON, serviceDiscoveryIP, appTask, jobManifest, breakdown)
}

// Boot provisions the chroot, starts the jailed firecracker with a full config,
// and blocks until the guest is ready. On error it kills whatever it started.
//
// Prefer BootColdBoot for cold boots — it materializes the StorageBackend
// keys in ColdBootSpec into host paths first, then delegates here. Boot
// is kept for tests that already have resolved paths in hand.
//
// healthcheckPath (issue #460 / ADR-053, ADR-057 / PR-D) is the
// per-deployment override readiness probe path. Empty keeps the legacy
// TCP-accept on :8080 (pre-PR-D default). Non-empty → waitReady does
// HTTP GET <healthcheckPath> against <HostIP>:8080 and accepts 2xx as
// ready. startupDeadlineS is the plan-resolved per-app readiness budget;
// zero preserves the vmmd default for legacy callers. The BootColdBoot
// wrapper threads both fields from ColdBootSpec; tests that already have
// resolved paths in hand can pass "" to keep the legacy probe.
//
// Move 4 (issue #254): registerRing is called BEFORE startJailer so
// cmd.Stdout can be wired to the ring's writer in startJailer.
func (v *JailerVMM) Boot(ctx context.Context, l Lease, cfg VMConfig, healthcheckPath string) (err error) {
	if err := v.prepareJournalLaunch(l); err != nil {
		return err
	}
	return v.boot(ctx, l, cfg, false, healthcheckPath, false, "", false, 0, "", false, nil, nil, nil, "", false, nil, nil)
}

func (v *JailerVMM) boot(ctx context.Context, l Lease, cfg VMConfig, skipReady bool, healthcheckPath string, healthcheckGRPC bool, healthcheckGRPCService string, imageHealthcheckRequired bool, startupDeadlineS int, executionMode string, workerPushDelivery bool, workloads []WorkloadSpec, secretsEnvJSON, apiEnvJSON []byte, serviceDiscoveryIP string, appTask bool, jobManifest *JobManifest, breakdown *coldBootTimingBreakdown) (err error) {
	if err := v.ensureNativeLaunch(ctx, l); err != nil {
		return err
	}
	stagingOwner, err := v.nativeDriveStagingOwner(ctx, l.Instance)
	if err != nil {
		return err
	}
	v.cancelStartupCPUBoostTail(l.Instance)
	discardConsole := v.preopenConsoleFile(l.Instance)
	defer discardConsole()
	bootStartedAt := time.Now()
	root, err := v.mkChrootForOwner(ctx, stagingOwner, l.Instance)
	if err != nil {
		return err
	}
	chrootReadyAt := time.Now()
	defer func() {
		if err != nil {
			_ = v.Kill(context.WithoutCancel(ctx), l)
		}
	}()
	_ = v.registerLeaseRing(ctx, l)

	cfg = v.withBalloon(cfg)
	cfg = v.withSandboxBalloonStats(l, cfg)
	cfg = v.withCPUTemplate(cfg)
	cfg = v.withPmemBase(l, cfg)
	cfg = v.withRestoreReseedMode(l, cfg)
	cfg = withEventPublishVerdict(l, cfg)
	cfg = withBlockRateLimit(l, cfg)
	jailed, err := v.provisionForOwner(ctx, stagingOwner, root, cfg, l.UID, l.GID, l.Instance)
	if err != nil {
		return fmt.Errorf("vmm: provision chroot: %w", err)
	}
	provisionedAt := time.Now()
	if err := v.pinApprovedRuntimeDrives(ctx, l, root, jailed); err != nil {
		return fmt.Errorf("vmm: verify staged runtime drives: %w", err)
	}
	if err := v.stagePreBootFilesForOwner(ctx, stagingOwner, l.Instance, workloads, secretsEnvJSON, apiEnvJSON, serviceDiscoveryIP, appTask); err != nil {
		return fmt.Errorf("vmm: stage pre-boot workload state: %w", err)
	}
	if jobManifest != nil {
		if err := v.stageJobManifestForOwner(ctx, stagingOwner, l.Instance, *jobManifest); err != nil {
			return fmt.Errorf("vmm: stage job manifest: %w", err)
		}
	}
	if len(l.SandboxManifest) > 0 {
		if err := v.stageImageMarkerForOwner(ctx, stagingOwner, l.Instance, sandboxManifestPath, []byte(l.SandboxManifest)); err != nil {
			return fmt.Errorf("vmm: stage sandbox manifest: %w", err)
		}
	}
	if l.AgentRunManifest != "" {
		if err := v.stageImageMarkerForOwner(ctx, stagingOwner, l.Instance, agentRunManifestPath, []byte(l.AgentRunManifest)); err != nil {
			return fmt.Errorf("vmm: stage agent run manifest: %w", err)
		}
	}
	if len(l.SandboxEgressTrustBoot) > 0 {
		if err := v.stageSandboxEgressTrustBootForOwner(ctx, stagingOwner, l.Instance, []byte(l.SandboxEgressTrustBoot)); err != nil {
			return fmt.Errorf("vmm: stage sandbox egress trust: %w", err)
		}
	}
	if len(l.SandboxDockerBoot) > 0 {
		if err := v.stageSandboxDockerBootForOwner(ctx, stagingOwner, l.Instance, []byte(l.SandboxDockerBoot)); err != nil {
			return fmt.Errorf("vmm: stage sandbox docker boot: %w", err)
		}
	}
	if len(l.SandboxPrivateBoot) > 0 {
		if err := v.stageSandboxPrivateBootForOwner(ctx, stagingOwner, l.Instance, []byte(l.SandboxPrivateBoot)); err != nil {
			return fmt.Errorf("vmm: stage sandbox private access: %w", err)
		}
	}
	if len(l.SandboxBucketsBoot) > 0 {
		if err := v.stageSandboxBucketsBootForOwner(ctx, stagingOwner, l.Instance, []byte(l.SandboxBucketsBoot)); err != nil {
			return fmt.Errorf("vmm: stage sandbox bucket folders: %w", err)
		}
	}
	if len(l.cacheExportManifest) > 0 {
		if err := v.stageCacheExportRunForOwner(ctx, stagingOwner, l.Instance, []byte(l.cacheExportManifest)); err != nil {
			return fmt.Errorf("vmm: stage cache export run: %w", err)
		}
	}
	stagedRuntimeAt := time.Now()
	cfgBytes, err := json.Marshal(jailed)
	if err != nil {
		return fmt.Errorf("vmm: marshal config: %w", err)
	}
	cfgPath := filepath.Join(root, VMConfigName)
	if err = prepareConfigFIFO(cfgPath, l.UID, l.GID); err != nil {
		return fmt.Errorf("vmm: prepare config: %w", err)
	}
	preparedConfigAt := time.Now()
	if err = v.ownChrootRoot(root, l); err != nil {
		return err
	}
	if !l.IsBuilder && cfg.VsockDevice != nil {
		if err = v.prepareRegisteredGuestVsockListenersForWake(ctx, l); err != nil {
			return fmt.Errorf("vmm: prepare platform guest receivers: %w", err)
		}
	}
	// ADR-20261110210000 slice 3j-3: a builder's private registries are
	// served on vsock, through secretd.
	if l.IsBuilder && cfg.VsockDevice != nil && len(l.buildMirrors.list()) > 0 {
		if err = v.serveBuildMirrors(l); err != nil {
			return fmt.Errorf("vmm: %w", err)
		}
	}
	if jobManifest != nil {
		if err = v.prepareJobExitListener(l); err != nil {
			return fmt.Errorf("vmm: prepare job-exit listener: %w", err)
		}
	} else if !l.IsBuilder && !l.Networkless && l.sandboxCLI == nil && cfg.VsockDevice != nil {
		// A sandbox session sends no startup report, so it gets no channel.
		if err = v.prepareCharacterizationListener(l); err != nil {
			return fmt.Errorf("vmm: prepare characterization listener: %w", err)
		}
	}
	if err = v.stageMountHelper(root); err != nil {
		return err
	}
	if len(cfg.NetworkInterfaces) > 0 {
		if err = v.bindTunSourceForOwner(ctx, stagingOwner, root, l.Instance); err != nil {
			return err
		}
	}
	helperReadyAt := time.Now()
	if _, _, err = awaitWakeNetwork(ctx); err != nil {
		return err
	}
	if err = v.startJailer(ctx, l, "--config-file", VMConfigName); err != nil {
		return err
	}
	startedJailerAt := time.Now()
	if len(cfg.NetworkInterfaces) > 0 {
		if _, err = v.bindTunDeviceInJailerForOwner(ctx, stagingOwner, root, l.Instance, l.UID, l.GID); err != nil {
			return err
		}
	} else if l.Networkless {
		if _, err = v.prepareNetworklessJailDevices(ctx, root, l.Instance, l.UID, l.GID); err != nil {
			return err
		}
	}
	boundTunAt := time.Now()
	var coldBootCPU startupCPUProfile
	trackColdBootCPU := shouldApplyStartupCPUBoost(l, !skipReady || l.executionCPUBoost)
	if l.IsBuilder || l.Plan.Valid() {
		fenceLease := l
		if trackColdBootCPU {
			coldBootCPU, err = resolveStartupCPUProfile(l.Plan, l.CPUMillicores)
			if err != nil {
				return fmt.Errorf("vmm: resolve cold-boot CPU profile: %w", err)
			}
			fenceLease.CPUMillicores = coldBootCPU.StartupMillicores
		}
		if err = v.applyPreBootCgroupFence(fenceLease, workloads); err != nil {
			return fmt.Errorf("vmm: apply pre-boot cgroup fence: %w", err)
		}
	}
	cgroupReadyAt := time.Now()
	if err := v.measureFinalRuntimeDrives(ctx, l, root, cfgBytes); err != nil {
		return fmt.Errorf("vmm: measure runtime drive handoff: %w", err)
	}
	if err = writeConfigFIFO(ctx, cfgPath, cfgBytes, v.instanceExited(l.Instance)); err != nil {
		return fmt.Errorf("vmm: write config: %w", err)
	}
	configWrittenAt := time.Now()
	// Vsock is configured via the config-file (top-level `vsock:` field,
	// see VMConfig). Firecracker attaches it pre-start; the UDS at
	// vsockUDSSock is created by the time startJailer returns. No
	// post-start PUT needed.
	var readyAt, quotaRestoredAt time.Time
	if !skipReady {
		var characterization *characterizationReceipt
		v.mu.Lock()
		preparedCharacterization := v.characterizationReceipts[l.Instance] != nil
		v.mu.Unlock()
		if !preparedCharacterization && executionModeRequiresCharacterization(executionMode) {
			return fmt.Errorf("execution mode %q requires characterization, but no listener was prepared", executionMode)
		}
		if preparedCharacterization {
			var startErr error
			characterization, startErr = v.startCharacterizationReceiver(l, api.CharacterizationHostDeadline, executionMode)
			if startErr != nil {
				if executionModeRequiresCharacterization(executionMode) {
					return fmt.Errorf("execution mode %q requires characterization: %w", executionMode, startErr)
				}
				slog.Default().Warn("vmm: start characterization receiver; falling back to readiness probe",
					"instance", l.Instance, "err", startErr)
				characterization = nil
			}
		}
		readinessStartedAt := time.Now()
		err = v.waitApplicationReady(ctx, l, healthcheckPath, healthcheckGRPC, healthcheckGRPCService, startupDeadlineS, executionMode, workerPushDelivery, imageHealthcheckRequired, characterization)
		if err != nil {
			// The wake's own phase log reports one opaque bring_up span,
			// and cleanup deleted the console: concurrent Bank of Anthos
			// cold boots failed at ~30 s with nothing left to say where
			// the time went (2026-11-21). Split host setup from the wait
			// for the app, and keep this guest's console.
			slog.Default().Warn("vmm: cold boot never became ready; boot breakdown",
				"instance", l.Instance, "err", err,
				"chroot_ms", chrootReadyAt.Sub(bootStartedAt).Milliseconds(),
				"provision_ms", provisionedAt.Sub(chrootReadyAt).Milliseconds(),
				"stage_runtime_ms", stagedRuntimeAt.Sub(provisionedAt).Milliseconds(),
				"prepare_config_ms", preparedConfigAt.Sub(stagedRuntimeAt).Milliseconds(),
				"helper_ms", helperReadyAt.Sub(preparedConfigAt).Milliseconds(),
				"start_jailer_ms", startedJailerAt.Sub(helperReadyAt).Milliseconds(),
				"bind_tun_ms", boundTunAt.Sub(startedJailerAt).Milliseconds(),
				"cgroup_ms", cgroupReadyAt.Sub(boundTunAt).Milliseconds(),
				"write_config_ms", configWrittenAt.Sub(cgroupReadyAt).Milliseconds(),
				"pre_ready_ms", readinessStartedAt.Sub(bootStartedAt).Milliseconds(),
				"wait_ready_ms", time.Since(readinessStartedAt).Milliseconds())
			if v.fileConsoleEnabled() {
				v.bootFailedConsoles.Store(l.Instance, struct{}{})
			}
			return fmt.Errorf("vmm: readiness: %w", err)
		}
		readyAt = time.Now()
		if trackColdBootCPU {
			if coldBootCPU.StartupMillicores > coldBootCPU.ConfiguredMillicores {
				v.emitColdBootCPU(ctx, l, readyAt, events.ColdBootCPU{
					StartupCPUMillicores:    coldBootCPU.StartupMillicores,
					ConfiguredCPUMillicores: coldBootCPU.ConfiguredMillicores,
					PreReadyMs:              readyAt.Sub(bootStartedAt).Milliseconds(),
					WaitReadyMs:             readyAt.Sub(readinessStartedAt).Milliseconds(),
					TotalMs:                 readyAt.Sub(bootStartedAt).Milliseconds(),
				})
				v.scheduleStartupCPUBoostTail(ctx, l, workloads, coldBootCPU, readyAt, StartupCPUBoostTailDuration)
			} else {
				quotaRestoreStartedAt := time.Now()
				if err = v.restoreConfiguredCPUFence(l, workloads, coldBootCPU.ConfiguredMillicores); err != nil {
					return fmt.Errorf("vmm: restore configured CPU fence: %w", err)
				}
				quotaRestoredAt = time.Now()
				v.emitColdBootCPU(ctx, l, quotaRestoredAt, events.ColdBootCPU{
					StartupCPUMillicores:    coldBootCPU.StartupMillicores,
					ConfiguredCPUMillicores: coldBootCPU.ConfiguredMillicores,
					PreReadyMs:              readyAt.Sub(bootStartedAt).Milliseconds(),
					WaitReadyMs:             readyAt.Sub(readinessStartedAt).Milliseconds(),
					QuotaRestoreMs:          quotaRestoredAt.Sub(quotaRestoreStartedAt).Milliseconds(),
					TotalMs:                 quotaRestoredAt.Sub(bootStartedAt).Milliseconds(),
				})
			}
		}
	}
	if skipReady && trackColdBootCPU {
		// No readiness wait ends a Run's boost, so it counts from the VM's
		// start and covers the guest's boot.
		v.scheduleStartupCPUBoostTail(ctx, l, workloads, coldBootCPU, configWrittenAt, api.ExecutionStartupCPUBoost)
	}
	if breakdown != nil {
		breakdown.ChrootMs = chrootReadyAt.Sub(bootStartedAt).Milliseconds()
		breakdown.ProvisionMs = provisionedAt.Sub(chrootReadyAt).Milliseconds()
		breakdown.StageRuntimeMs = stagedRuntimeAt.Sub(provisionedAt).Milliseconds()
		breakdown.PrepareConfigMs = preparedConfigAt.Sub(stagedRuntimeAt).Milliseconds()
		breakdown.HelperMs = helperReadyAt.Sub(preparedConfigAt).Milliseconds()
		breakdown.StartJailerMs = startedJailerAt.Sub(helperReadyAt).Milliseconds()
		breakdown.BindTunMs = boundTunAt.Sub(startedJailerAt).Milliseconds()
		breakdown.CgroupMs = cgroupReadyAt.Sub(boundTunAt).Milliseconds()
		breakdown.WriteConfigMs = configWrittenAt.Sub(cgroupReadyAt).Milliseconds()
		if !readyAt.IsZero() {
			breakdown.WaitReadyMs = readyAt.Sub(configWrittenAt).Milliseconds()
		}
		if !quotaRestoredAt.IsZero() {
			breakdown.QuotaRestoreMs = quotaRestoredAt.Sub(readyAt).Milliseconds()
		}
	}
	if err := v.observeApprovedRuntimeDrives(ctx, l); err != nil {
		return fmt.Errorf("vmm: observe native runtime drive handles: %w", err)
	}
	return nil
}

// preparesWakeStateBeforeBoot is an internal marker used by Manager.Wake.
// JailerVMM stages all runtime files while the Firecracker config FIFO is
// still closed, so Manager must not repeat the writes after readiness. Test
// VMMs do not implement this marker and retain the older observable staging
// hooks.
func (v *JailerVMM) preparesWakeStateBeforeBoot() bool { return true }

// stagePreBootFiles writes every file guest-init needs before the VM can run.
// The main drive is available after provision; the Firecracker process has not
// received its config yet, so this is the last safe point for secrets, API env,
// per-sidecar env overrides, and the sidecar roster.
// stagePreBootFiles writes every per-instance file the guest expects on
// drive1 in ONE drive session (ADR-192): secrets.env, env.json, the service
// resolver, each sidecar env override, the main manifest and the roster.
// The session edits the drive in the vmmd-guestdisk sandbox; the host
// kernel never mounts it (ADR-20261025090100). The public Stage* methods
// keep one session per file for the legacy Manager path and for tests.
func (v *JailerVMM) stagePreBootFiles(instance string, workloads []WorkloadSpec, secretsEnvJSON, apiEnvJSON []byte, serviceDiscoveryIP string, appTask bool) error {
	_, err := v.stagePreBootFilesUnless(instance, "", workloads, secretsEnvJSON, apiEnvJSON, serviceDiscoveryIP, appTask)
	return err
}

// stagePreBootFilesUnless writes the pre-boot files, or skips the drive
// session when captureKey's drive is known to already hold identical files
// (restore only; cold boot passes ""). It reports whether it skipped.
func (v *JailerVMM) stagePreBootFilesUnless(instance, captureKey string, workloads []WorkloadSpec, secretsEnvJSON, apiEnvJSON []byte, serviceDiscoveryIP string, appTask bool, measured ...*preBootStageTimings) (bool, error) {
	if len(measured) > 0 && measured[0] != nil {
		*measured[0] = preBootStageTimings{}
	}
	ctx, cancel := v.driveStagingContext()
	defer cancel()
	owner, err := v.nativeDriveStagingOwner(ctx, instance)
	if err != nil {
		return false, err
	}
	return v.stagePreBootFilesUnlessForOwner(ctx, owner, instance, captureKey, workloads, secretsEnvJSON, apiEnvJSON, serviceDiscoveryIP, appTask, measured...)
}

func (v *JailerVMM) stagePreBootFilesForOwner(ctx context.Context, owner nativeLaunchRecord, instance string, workloads []WorkloadSpec, secretsEnvJSON, apiEnvJSON []byte, serviceDiscoveryIP string, appTask bool) error {
	_, err := v.stagePreBootFilesUnlessForOwner(ctx, owner, instance, "", workloads, secretsEnvJSON, apiEnvJSON, serviceDiscoveryIP, appTask)
	return err
}

func (v *JailerVMM) stagePreBootFilesUnlessForOwner(ctx context.Context, owner nativeLaunchRecord, instance, captureKey string, workloads []WorkloadSpec, secretsEnvJSON, apiEnvJSON []byte, serviceDiscoveryIP string, appTask bool, measured ...*preBootStageTimings) (bool, error) {
	timings := &preBootStageTimings{}
	if len(measured) > 0 && measured[0] != nil {
		timings = measured[0]
		*timings = preBootStageTimings{}
	}
	started := time.Now()

	writers, digest, err := preBootFileWriters(workloads, secretsEnvJSON, apiEnvJSON, serviceDiscoveryIP, appTask, v.serviceProxyCAPEM)
	timings.Prepare = time.Since(started)
	timings.FilesTotal = len(writers)
	if err != nil {
		return false, err
	}
	if len(writers) == 0 {
		return false, nil
	}
	if v.nativeRecovery == nil && v.preBoot.captureHas(captureKey, digest) {
		v.preBoot.instanceHas(instance, digest)
		return true, nil
	}
	drive1, err := v.resolveDriveImage(instance)
	if err != nil {
		return false, err
	}
	learn, present := v.nativeRecovery == nil && v.preBoot.learnable(captureKey), false
	err = v.editDrive(ctx, owner, instance, drive1, func(img driveImage) error {
		started := time.Now()
		paths := make([]string, len(writers))
		for i, w := range writers {
			paths[i] = w.path
		}
		var reads map[string]int64
		if learn {
			reads = presentReads(writers)
		}
		layout, err := inspectDrive(ctx, img, paths, reads)
		timings.Check = time.Since(started)
		if err != nil {
			return fmt.Errorf("inspect drive: %w", err)
		}
		if learn && driveFilesPresent(layout, writers) {
			present = true
			return nil
		}
		started = time.Now()
		defer func() { timings.Write = time.Since(started) }()
		if err := stageDriveFiles(ctx, img, layout, writers); err != nil {
			return err
		}
		timings.FilesWritten = len(writers)
		return nil
	}, &timings.Replay)
	if err != nil {
		return false, err
	}
	if v.nativeRecovery == nil {
		if present {
			v.preBoot.learned(captureKey, digest)
		}
		v.preBoot.instanceHas(instance, digest)
	}
	return false, nil
}

// preBootFileWriters validates inputs and projects byte caps BEFORE any
// drive session, so a rejected payload never costs one — the same posture
// the individual Stage* methods always had. Order is preserved from the
// previous implementation: secrets, API env, resolver, app-task marker,
// sidecar env overrides, main manifest, roster.
func preBootFileWriters(workloads []WorkloadSpec, secretsEnvJSON, apiEnvJSON []byte, serviceDiscoveryIP string, appTask bool, serviceCAPEM ...[]byte) ([]driveFile, string, error) {
	var writers []driveFile
	digest := newPreBootDigest()
	if len(secretsEnvJSON) > 0 {
		digest.add("secrets.env", secretsEnvJSON)
		writers = append(writers, secretsEnvFile(secretsEnvJSON))
	}
	if len(apiEnvJSON) > 0 {
		writer := apiEnvFile(apiEnvJSON)
		if stable, err := placementStableAPIEnv(apiEnvJSON); err == nil {
			digest.add("env.json", stable)
			writer.same = func(got []byte) bool {
				onDrive, err := placementStableAPIEnv(got)
				return err == nil && bytes.Equal(onDrive, stable)
			}
		} else {
			digest.add("env.json", apiEnvJSON)
		}
		writers = append(writers, writer)
	}
	if strings.TrimSpace(serviceDiscoveryIP) != "" {
		ip, err := parseServiceDiscoveryIP(serviceDiscoveryIP)
		if err != nil {
			return nil, "", fmt.Errorf("stage service resolver: %w", err)
		}
		digest.add("resolv.conf", []byte(ip.String()))
		writers = append(writers, driveFile{what: "stage service resolver", path: serviceDiscoveryResolverPath, want: serviceDiscoveryResolverContents(ip), mode: serviceDiscoveryResolverMode})
		if len(serviceCAPEM) > 0 && len(serviceCAPEM[0]) > 0 {
			ca := serviceCAPEM[0]
			if len(ca) > 64*1024 {
				return nil, "", errors.New("service proxy CA bundle exceeds 64 KiB")
			}
			digest.add("service-proxy-ca.crt", ca)
			writers = append(writers, driveFile{what: "stage service proxy CA", path: serviceProxyCAPath, want: ca, mode: 0o444})
		}
	}
	if appTask {
		digest.add("app-task.json", nil)
		marker := []byte(`{"kind":"app_task","version":1}`)
		writers = append(writers, driveFile{what: "stage app task marker", path: appTaskMarkerPath, want: marker, mode: 0o400, keepAttrs: true})
	}
	if len(workloads) > 1 {
		// Sidecar drives are deliberately read-only. Image defaults and the
		// effective command are baked into their immutable manifests, while
		// deployment-specific env overrides are written to the instance's
		// writable main upper before guest-init can execute them.
		for _, workload := range workloads[1:] {
			if len(workload.preparedEnvJSON) == 0 {
				continue
			}
			if !validWorkloadName(workload.Name) {
				return nil, "", fmt.Errorf("stage workload %s env: invalid workload name %q", workload.Name, workload.Name)
			}
			name, blob := workload.Name, workload.preparedEnvJSON
			digest.add("workload-env:"+name, blob)
			writers = append(writers, workloadEnvFile(name, blob))
		}
		manifest, err := marshalWorkloadManifest(workloads[0])
		if err != nil {
			return nil, "", fmt.Errorf("stage main workload manifest: %w", err)
		}
		digest.add("workload.json", manifest)
		writers = append(writers, driveFile{what: "stage main workload manifest", path: workloadManifestPath, want: manifest, mode: 0o400, keepAttrs: true})
		roster, err := marshalWorkloadRoster(workloads[0], workloads[1:])
		if err != nil {
			return nil, "", fmt.Errorf("stage workload roster: %w", err)
		}
		digest.add("workloads.json", roster)
		writers = append(writers, driveFile{what: "stage workload roster", path: workloadRosterPath, want: roster, mode: 0o400, keepAttrs: true})
	}
	return writers, digest.sum(), nil
}

// secretsEnvFile, apiEnvFile and workloadEnvFile rewrite an existing
// regular file in place, keeping its owner and mode as the mounted-drive
// writers' O_TRUNC rewrite did; anything else at the path is replaced.
func secretsEnvFile(blob []byte) driveFile {
	return driveFile{what: "stage secrets.env", path: secretsEnvPath, want: blob, mode: 0o400, keepAttrs: true}
}

func apiEnvFile(blob []byte) driveFile {
	return driveFile{what: "stage env.json", path: apiEnvPath, want: blob, mode: 0o400, keepAttrs: true}
}

func workloadEnvFile(name string, blob []byte) driveFile {
	return driveFile{what: "stage workload " + name + " env", path: filepath.Join(workloadEnvPath, name, "env.json"), want: blob, mode: 0o400, keepAttrs: true}
}

const serviceDiscoveryResolverPath = "upper/etc/resolv.conf"

const serviceProxyCAPath = "upper/etc/faas/service-proxy-ca.crt"

const appTaskMarkerPath = "upper/etc/faas/app-task.json"

func parseServiceDiscoveryIP(bridgeIP string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(bridgeIP))
	if err != nil || !ip.Is4() || !ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() {
		return netip.Addr{}, fmt.Errorf("invalid private bridge address %q", bridgeIP)
	}
	return ip, nil
}

const serviceDiscoveryResolverMode os.FileMode = 0o644

// serviceDiscoveryResolverContents searches svc.gregale, so a Compose
// service's bare name (`http://orders:8080`, ORDERS_HOST=orders, or a host
// hard-coded in application.yml) resolves as orders.svc.gregale; with
// private service addresses (ADR-576) its declared ports answer too
// (retail-store feedback A2, 2026-11-17). Names with a dot are tried as
// written first (ndots:1), so external hosts are unaffected.
func serviceDiscoveryResolverContents(ip netip.Addr) []byte {
	return fmt.Appendf(nil, "# Gregale tenant service resolver\nnameserver %s\nsearch svc.gregale\noptions ndots:1 timeout:2 attempts:2\n", ip)
}

// applyPreBootCgroupFence installs the host-side memory/CPU fence after
// jailer has created the instance scope but before the config FIFO releases
// Firecracker. A missing or unwritable fence is fatal: allowing an uncapped
// VM to continue would turn a provisioning error into a resource-isolation
// bypass.
func (v *JailerVMM) applyPreBootCgroupFence(l Lease, workloads []WorkloadSpec) error {
	if l.IsBuilder {
		if err := writeBuildCgroup(builderCgroupParent(l), l.Instance, l.MemoryMaxMiB); err != nil {
			return err
		}
		return v.trackCgroupFence(l)
	}
	if err := writeLeaseCgroup(l, l.MemoryMaxMiB); err != nil {
		return err
	}
	// Disk writes through the host page cache must throttle, not OOM-kill
	// the VM (setVMMemoryHigh). A native producer's capture allowance
	// widens only memory.max, so native nodes keep memory.high unset.
	if v.nativeRecovery == nil {
		if err := setVMMemoryHigh(l); err != nil {
			return err
		}
	}
	if err := v.trackCgroupFence(l); err != nil {
		return err
	}
	// Firecracker is the only host process for every workload in the guest.
	// Keep it in the per-instance leaf and enforce the aggregate VM ceiling
	// there. A cgroup that contains Firecracker cannot delegate cpu/memory
	// controllers to child leaves (the cgroup v2 no-internal-process rule),
	// so attempting to create host-side workload leaves makes every sidecar
	// boot fail before the config FIFO is released. guest-init creates the
	// real per-workload leaves inside the microVM, where the workload PIDs can
	// actually be placed and isolated from one another.
	_ = workloads
	return nil
}

// restoreConfiguredCPUFence lowers the temporary startup allowance after a
// cold boot or snapshot restore reaches readiness. The parent scope contains
// Firecracker and is the enforcement boundary. The optional main-workload
// child is kept in sync for accurate cgroup inspection even though guest
// processes do not join that host-side leaf.
func (v *JailerVMM) restoreConfiguredCPUFence(l Lease, workloads []WorkloadSpec, configuredMillicores int) error {
	parentScope := filepath.Join(cgroupRoot, tenantCgroupParent(l), PerInstanceScope(l.Instance))
	value, err := appCPUMax(l.Plan, configuredMillicores)
	if err != nil {
		return err
	}
	revert := v.trackFenceValue(l.Instance, fenceCPUMax, value)
	if err := writeAppCPUMaxTo(parentScope, l.Plan, configuredMillicores); err != nil {
		revert()
		return err
	}
	_ = workloads
	return nil
}

// UpdateCPULimit changes the aggregate Firecracker cgroup ceiling for a live
// app VM. The VMM lock serializes this write with Kill and the startup-boost
// tail; canceling that tail prevents its captured boot-time quota from
// overwriting a newer runtime policy after this method returns.
func (v *JailerVMM) UpdateCPULimit(ctx context.Context, l Lease, cpuMillicores int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.Instance == "" {
		return fmt.Errorf("vmm: update CPU limit: empty instance")
	}
	if l.IsBuilder || !l.Plan.Valid() {
		return fmt.Errorf("vmm: update CPU limit: invalid app lease for instance %s", l.Instance)
	}
	if !api.ValidAppCPUCeilingMillicores(l.Plan, cpuMillicores) {
		return fmt.Errorf("vmm: update CPU limit: invalid cpu_millicores %d", cpuMillicores)
	}

	value, err := liveAppCPUMax(l, cpuMillicores)
	if err != nil {
		return fmt.Errorf("vmm: update CPU limit for %s: %w", l.Instance, err)
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	scope := filepath.Join(cgroupRoot, tenantCgroupParent(l), PerInstanceScope(l.Instance))
	revert := v.trackFenceValue(l.Instance, fenceCPUMax, value)
	if err := writeCPUMaxValueTo(scope, value); err != nil {
		revert()
		return fmt.Errorf("vmm: update CPU limit for %s: %w", l.Instance, err)
	}
	// Only disarm the startup tail after the live write succeeds. If the
	// cgroup write fails, leave its callback armed so it can still restore
	// the previous configured quota instead of leaving the temporary startup
	// allowance in place indefinitely.
	if tail := v.cpuBoostTails[l.Instance]; tail != nil {
		if tail.timer != nil {
			tail.timer.Stop()
		}
		delete(v.cpuBoostTails, l.Instance)
	}
	return nil
}

// scheduleStartupCPUBoostTail keeps the bounded startup allowance in place
// after readiness and restores the configured quota asynchronously. The
// callback is owned by this vmmd process and canceled by Kill, so wake
// completion does not wait for the Cloud Run-style 10-second tail.
func (v *JailerVMM) scheduleStartupCPUBoostTail(
	ctx context.Context,
	l Lease,
	workloads []WorkloadSpec,
	profile startupCPUProfile,
	readyAt time.Time,
	tailDuration time.Duration,
) {
	if tailDuration <= 0 {
		return
	}
	fields, _ := wire.FromContext(ctx)
	tail := &startupCPUBoostTail{
		lease:     l,
		workloads: append([]WorkloadSpec(nil), workloads...),
		profile:   profile,
		ctx:       context.WithoutCancel(ctx),
		wakeID:    fields.WakeID,
		appID:     fields.AppID,
		readyAt:   readyAt,
	}

	v.mu.Lock()
	if v.cpuBoostTails == nil {
		v.cpuBoostTails = make(map[string]*startupCPUBoostTail)
	}
	if previous := v.cpuBoostTails[l.Instance]; previous != nil && previous.timer != nil {
		previous.timer.Stop()
	}
	v.cpuBoostTails[l.Instance] = tail
	tail.timer = time.AfterFunc(tailDuration, func() {
		v.finishStartupCPUBoostTail(tail.ctx, tail)
	})
	v.mu.Unlock()
}

// finishStartupCPUBoostTail serializes quota restoration with Kill and a
// replacement VM using the same instance id. A stale callback is ignored.
func (v *JailerVMM) finishStartupCPUBoostTail(ctx context.Context, tail *startupCPUBoostTail) {
	v.mu.Lock()
	if v.cpuBoostTails[tail.lease.Instance] != tail {
		v.mu.Unlock()
		return
	}
	delete(v.cpuBoostTails, tail.lease.Instance)
	restoreStartedAt := time.Now()
	err := v.restoreConfiguredCPUFence(tail.lease, tail.workloads, tail.profile.ConfiguredMillicores)
	quotaRestoredAt := time.Now()
	v.mu.Unlock()

	tailMs := quotaRestoredAt.Sub(tail.readyAt).Milliseconds()
	additionalCPUQuotaMillicoreMs := int64(tail.profile.StartupMillicores-tail.profile.ConfiguredMillicores) * tailMs
	restoreError := ""
	if err != nil {
		restoreError = err.Error()
		slog.Error("vmm: restore configured CPU quota after startup boost tail",
			"instance", tail.lease.Instance, "configured_millicores", tail.profile.ConfiguredMillicores, "err", err)
		// Do not leave a live tenant VM with an allowance that could not be
		// returned to its configured ceiling. Teardown is the fail-closed path.
		if killErr := v.Kill(context.WithoutCancel(ctx), tail.lease); killErr != nil {
			slog.Error("vmm: kill instance after startup CPU quota restore failure",
				"instance", tail.lease.Instance, "err", killErr)
		}
	}
	if tail.wakeID != "" && v.events != nil && !tail.lease.executionCPUBoost {
		v.events.EmitAsync(ctx, events.CPUBoostTail{
			EmitAt:                        quotaRestoredAt.UTC(),
			WakeID:                        tail.wakeID,
			AppID:                         tail.appID,
			InstanceID:                    tail.lease.Instance,
			StartupCPUMillicores:          tail.profile.StartupMillicores,
			ConfiguredCPUMillicores:       tail.profile.ConfiguredMillicores,
			TailMs:                        tailMs,
			AdditionalCPUQuotaMillicoreMs: additionalCPUQuotaMillicoreMs,
			RestoreError:                  restoreError,
		})
	}
	slog.Info("vmm: startup CPU boost tail complete",
		"instance", tail.lease.Instance,
		"startup_millicores", tail.profile.StartupMillicores,
		"configured_millicores", tail.profile.ConfiguredMillicores,
		"tail_ms", tailMs,
		"quota_restore_ms", quotaRestoredAt.Sub(restoreStartedAt).Milliseconds(),
		"additional_cpu_quota_millicore_ms", additionalCPUQuotaMillicoreMs,
		"restore_error", restoreError)
}

func (v *JailerVMM) cancelStartupCPUBoostTail(instance string) {
	v.mu.Lock()
	if tail := v.cpuBoostTails[instance]; tail != nil {
		delete(v.cpuBoostTails, instance)
		if tail.timer != nil {
			tail.timer.Stop()
		}
	}
	v.mu.Unlock()
}

// Restore starts a bare jailed firecracker and loads a snapshot into it, resuming
// the guest (spec §4.4, mem_backend File). The netns/tap already exist (the
// Manager set them up); the restored net device references tap0 by name.
//
// spec.HealthcheckPath (issue #460 / ADR-053, ADR-057 / PR-D) is the
// per-deployment override readiness probe path. Empty keeps the legacy
// TCP-accept on :8080 (pre-PR-D default). Non-empty → waitReady does
// HTTP GET <path> against <HostIP>:8080 and accepts 2xx as ready. The
// Manager threads WakeRequest.HealthcheckPath into this field at bringUp.
func (v *JailerVMM) Restore(ctx context.Context, l Lease, spec RestoreSpec) (err error) {
	if err := v.beginProtectedNativeRestore(ctx, l, spec); err != nil {
		return err
	}
	if err := v.prepareJournalLaunch(l); err != nil {
		return err
	}
	if err := v.ensureNativeLaunch(ctx, l); err != nil {
		return err
	}
	stagingOwner, err := v.nativeDriveStagingOwner(ctx, l.Instance)
	if err != nil {
		return err
	}
	v.cancelStartupCPUBoostTail(l.Instance)
	discardConsole := v.preopenConsoleFile(l.Instance)
	defer discardConsole()
	// Start the breakdown before any chroot or storage work. The manager's
	// RestoreMs already covers this full method; keeping the detailed log on
	// the same boundary makes its total_ms comparable to that field and keeps
	// remote memory/vmstate materialisation visible in the breakdown.
	t0 := time.Now()
	releaseRestoreSlot, err := v.acquireRestoreSlot(ctx)
	if err != nil {
		return err
	}
	defer releaseRestoreSlot()
	restoreAdmitted := time.Now()
	root, err := v.mkChrootForOwner(ctx, stagingOwner, l.Instance)
	if err != nil {
		return err
	}
	chrootReady := time.Now()
	defer func() {
		if err != nil && spec.verifiedSnapshot == nil {
			_ = v.Kill(context.WithoutCancel(ctx), l)
		}
	}()

	tMemStateResolveStart := time.Now()
	// ADR-733 sealed capture: decrypt memory, vmstate and the private drive
	// into this instance's tracked staging files (removed with the VM) and
	// restore from those, so plaintext never enters the shared store or the
	// node's read-through cache.
	memKey, stateKey, sealedDrive := spec.StorageKey, spec.VMStateStorageKey, ""
	if spec.Storage != nil {
		if memKey, stateKey, sealedDrive, err = v.openSealedCapture(ctx, l.Instance, spec); err != nil {
			return err
		}
	}
	// #96 / ADR-025 axis 2 — materialise the mem blob from the configured
	// StorageBackend into a vmmd-allocated tmp file. After slice 3 the
	// staging tmp path is purely internal: no caller-supplied MemPath is
	// honoured. The local driver on the production box maps "snap/" to
	// /srv/fc/snap and the resolution is essentially a stat; the OCI
	// driver streams the bytes over HTTP. Tmp cleanup happens via the
	// deferred Kill (chroot lives on tmpfs and disappears with it).
	memSrc, memTiming, err := v.resolveRestoreBlobForInputs(ctx, l, spec, "mem", memKey, spec.VMStatePath)
	if err != nil {
		return err
	}
	if memSrc == "" {
		return fmt.Errorf("vmm: restore spec missing mem source (storage_key=%q)", spec.StorageKey)
	}
	blobTimings := []restoreArtifactTiming{memTiming}
	memReady := time.Now()

	// #121 / ADR-025 axis 2 slice 4 — materialise the vmstate blob
	// independently of mem. The branch selector is the new VMStateStorageKey
	// field's emptiness, NOT v.storage != nil: production default-local
	// wires a non-nil LocalStorageBackend (cmd/vmmd/main.go) so a
	// storage-nil gate would route vmstate through the local backend
	// even on default-local and break the host-path branch the engine
	// relies on for single-box wakes (the documented "every wake pays
	// the dial cost" model only ships vmstate via storage on remote
	// nodes). When the key is non-empty the configured backend is the
	// authoritative carrier and spec.VMStatePath is logged-only metadata.
	// When the key is empty we fall back to spec.VMStatePath byte-for-bit
	// (the existing single-box behaviour).
	vmstateStart := time.Now()
	// resolveRestoreBlob preserves the branch above byte-for-bit: an empty
	// key or nil storage returns spec.VMStatePath unchanged, and a
	// nil-error/empty-result materialization falls back to it too (the
	// backend surfaced no file for this key). It adds only the source and
	// byte attribution that mem and vmstate previously lacked.
	stateSrc, stateTiming, gerr := v.resolveRestoreBlobForInputs(
		ctx, l, spec, "vmstate", stateKey, spec.VMStatePath)
	if gerr != nil {
		return gerr
	}
	blobTimings = append(blobTimings, stateTiming)
	if stateSrc == "" {
		return fmt.Errorf("vmm: restore spec missing vmstate source (vmstate_storage_key=%q vmstate_path=%q)",
			spec.VMStateStorageKey, spec.VMStatePath)
	}
	vmstateReady := time.Now()
	tMemStateResolve := time.Now()

	// Re-stage everything the snapshot's recorded VM state still references.
	// Park→Kill (vmm.Kill) wiped the prior chroot, so the chroot-relative
	// basenames in the snapshot (kernel + drive backings) must be restored
	// before /snapshot/load, otherwise Firecracker 400s when it tries to
	// open the backing file. Drive 0 (base) is shared RO — hardlink; drive 1
	// (per-app layer, RW overlay upper) is per-instance — copy + chown.
	//
	// #96 / ADR-025 axis 2 (PR #116): kernel/base/layer keys are
	// canonical StorageBackend keys; vmmd resolves them through the
	// configured backend into vmmd-allocated tmp paths via
	// materializeFromStorage (the same seam that handles the mem blob
	// above). For the local backend the tmp path is the same file the
	// legacy host-path helper returned (wasted I/O but functionally
	// identical); for the OCI backend it's the streamed bytes. Tmp
	// cleanup reuses trackMaterialised — already wired for the mem
	// blob — so the Kill deferred above sweeps all three.
	if spec.KernelKey == "" || spec.BaseKey == "" {
		return fmt.Errorf("vmm: restore spec missing kernel/base: %+v", spec)
	}
	if len(spec.Workloads) == 0 && spec.LayerKey == "" {
		return fmt.Errorf("vmm: restore spec missing layer: %+v", spec)
	}
	// Resolve hot local inputs together. LocalPath never fetches remote bytes,
	// so parallel probes collapse independent filesystem metadata stalls while
	// cache misses retain the existing sequential materialization behavior.
	artifacts := []restoreArtifactSpec{
		{artifact: "kernel", key: spec.KernelKey, errorContext: "vmm: stage kernel"},
		{artifact: "base", key: spec.BaseKey, errorContext: "vmm: stage base"},
	}
	snapshotDriveKey := state.SnapshotDriveKey(state.Snapshot{StorageKey: spec.StorageKey})
	// The drive restores from the snapshot's drive, but its base for the
	// next park's delta stays the app layer, so deltas never chain.
	if len(spec.Workloads) == 0 {
		v.setDriveBaseKey(l.Instance, spec.LayerKey)
	} else {
		v.setDriveBaseKey(l.Instance, spec.Workloads[0].StorageKey)
	}
	restoreDriveKey := snapshotDriveKey
	if sealedDrive != "" {
		restoreDriveKey = sealedDrive
	}
	if len(spec.Workloads) == 0 {
		mainKey := spec.LayerKey
		if snapshotDriveKey != "" {
			mainKey = restoreDriveKey
		}
		artifacts = append(artifacts, restoreArtifactSpec{
			artifact: "main", key: mainKey, errorContext: "vmm: stage layer",
		})
	} else {
		for i, workload := range spec.Workloads {
			artifact := "main"
			key := workload.StorageKey
			if i == 0 && snapshotDriveKey != "" {
				key = restoreDriveKey
			}
			if i > 0 {
				artifact = fmt.Sprintf("sidecar:%s", workload.Name)
			}
			artifacts = append(artifacts, restoreArtifactSpec{
				artifact: artifact,
				key:      key,
				errorContext: fmt.Sprintf("vmm: stage workload %d (%s)",
					i, workload.Name),
			})
		}
	}
	resolvedArtifacts, err := v.resolveRestoreArtifactsForInputs(ctx, l, spec, artifacts)
	if err != nil {
		return err
	}
	kernelSrc := resolvedArtifacts[0].path
	baseSrc := resolvedArtifacts[1].path
	layerSrc := resolvedArtifacts[2].path
	resolvedWorkloads := make([]string, 0, len(spec.Workloads))
	for i := range spec.Workloads {
		resolvedWorkloads = append(resolvedWorkloads, resolvedArtifacts[i+2].path)
	}
	tResolve := time.Now()
	if _, err := v.stageReadOnlyAsForOwner(ctx, stagingOwner, root, kernelSrc, stableReadOnlyName(kernelSrc, kernelImageName), l.Instance); err != nil {
		return fmt.Errorf("vmm: stage kernel: %w", err)
	}
	if _, err := v.stageReadOnlyAsForOwner(ctx, stagingOwner, root, baseSrc, stableReadOnlyName(baseSrc, baseImageName), l.Instance); err != nil {
		return fmt.Errorf("vmm: stage base: %w", err)
	}
	// A pmem snapshot refers to the account's copy (ADR-908). Without one
	// the snapshot cannot load and the wake falls back to a cold boot.
	if v.pmemEligible(l) {
		if copyPath, err := v.pmemBase.accountCopy(l.AccountID, baseSrc); err == nil {
			if _, err := v.stageReadOnlyAsForOwner(ctx, stagingOwner, root, copyPath, pmemBaseImageName, l.Instance); err != nil {
				return fmt.Errorf("vmm: stage pmem base: %w", err)
			}
		}
	}
	// layerSrc is empty when cold-booting without a layer (cold path, no snapshot yet).
	// stageWritable with an empty src would fail; skip it — Boot handles a missing drive1.
	tStageWritableStart := time.Now()
	if layerSrc != "" {
		if spec.EphemeralWritable && snapshotDriveKey == "" {
			if _, err := v.stageEphemeralWritableAsForOwner(ctx, stagingOwner, root, layerSrc, layerImageName, l.UID, l.GID, l.Instance); err != nil {
				return fmt.Errorf("vmm: stage ephemeral layer: %w", err)
			}
		} else if _, err := v.stageWritableAsForOwner(ctx, stagingOwner, root, layerSrc, layerImageName, l.UID, l.GID, l.Instance); err != nil {
			return fmt.Errorf("vmm: stage layer: %w", err)
		}
		// An ephemeral sandbox session's drive1 is its workspace: the restored
		// guest grows its filesystem once WakeSandbox has it rescan the drive.
		grown, err := growStagedDrive(root, layerImageName, spec.SandboxLayerBytes, v.sandboxMinFreeDisk.bytes())
		if err != nil {
			return fmt.Errorf("vmm: grow layer for %s: %w", l.Instance, err)
		}
		if spec.AgentInput || spec.bootGrownLayer {
			if err := checkRestoredRunDisk(root, grown, v.sandboxMinFreeDisk.bytes()); err != nil {
				return fmt.Errorf("vmm: run disk for %s: %w", l.Instance, err)
			}
		}
	}
	tStageWritable := time.Now()
	if spec.AgentInput {
		var inputSrc string
		if spec.InputKey != "" {
			resolved, _, iErr := v.resolveColdBootArtifact(ctx, l.Instance, "input", spec.InputKey)
			if iErr != nil {
				return fmt.Errorf("vmm: stage input: %w", iErr)
			}
			inputSrc = resolved
		}
		if _, err := v.stageAgentInputForOwner(ctx, stagingOwner, root, inputSrc, filepath.Dir(layerSrc), l.Instance); err != nil {
			return fmt.Errorf("vmm: stage input: %w", err)
		}
	}
	if spec.SandboxVolume != "" {
		// The capture refers to the volume by its jail name; the same file
		// is bound in again (ADR-20261122132055 §4).
		if _, err := v.stageEphemeralWritableAsForOwner(ctx, stagingOwner, root, spec.SandboxVolume, sandboxVolumeImageName, l.UID, l.GID, l.Instance); err != nil {
			return fmt.Errorf("vmm: stage sandbox volume: %w", err)
		}
	}
	// Named volumes, under the jail names the capture recorded
	// (ADR-20261209094558 §2.5): a reader's version shared read-only, a
	// resumed writer's file bound in as the workspace volume is.
	for i, nv := range spec.SandboxNamedVolumes {
		name := namedVolumeImageName(namedVolumeDriveID(i))
		var err error
		if nv.ReadOnly {
			_, err = v.stageReadOnlyAsForOwner(ctx, stagingOwner, root, nv.Path, name, l.Instance)
		} else {
			_, err = v.stageEphemeralWritableAsForOwner(ctx, stagingOwner, root, nv.Path, name, l.UID, l.GID, l.Instance)
		}
		if err != nil {
			return fmt.Errorf("vmm: stage named volume %d: %w", i, err)
		}
	}
	// PR-B: stage each sidecar drive as read-only (the upper/writable
	// overlay is shared with main; sidecars never get their own rw
	// path, which is the load-bearing invariant — a runaway sidecar
	// cannot escape quota accounting by writing past its read-only
	// boundary).
	for i := 1; i < len(resolvedWorkloads); i++ {
		if _, err := v.stageReadOnlyAsForOwner(ctx, stagingOwner, root, resolvedWorkloads[i], restoreSidecarDriveName(i), l.Instance); err != nil {
			return fmt.Errorf("vmm: stage sidecar %d: %w", i-1, err)
		}
	}
	tStageDrives := time.Now()
	if err := v.pinVerifiedSnapshotDrives(ctx, l, root, spec); err != nil {
		return fmt.Errorf("vmm: pin protected restore drives: %w", err)
	}
	// The pre-boot write edits drive1 (a clone already bound into the jail)
	// in the vmmd-guestdisk sandbox; nothing staged next — the snapshot
	// binds, chroot ownership, vsock listeners, mount helper, TUN source —
	// touches drive1, so the write runs alongside them. It is joined before
	// startJailer: the VM must not boot on a drive still being edited. Native
	// recovery journals every staging step in order, so it keeps the serial
	// path.
	var preBootTimings preBootStageTimings
	var preBootSkipped bool
	var preBootErr error
	var tPreBootFiles time.Time
	preBootDone := make(chan struct{})
	runPreBoot := func() {
		defer close(preBootDone)
		preBootSkipped, preBootErr = v.stagePreBootFilesUnlessForOwner(ctx, stagingOwner, l.Instance, spec.StorageKey, spec.Workloads, spec.SecretsEnvJSON, spec.APIEnvJSON, spec.ServiceDiscoveryIP, false, &preBootTimings)
		tPreBootFiles = time.Now()
	}
	joinPreBoot := func() error {
		<-preBootDone
		if preBootErr != nil {
			return fmt.Errorf("vmm: stage pre-boot workload state: %w", preBootErr)
		}
		return nil
	}
	if v.nativeRecovery == nil {
		go runPreBoot()
		// Every return below (including errors) waits for the write, so the
		// deferred Kill never removes drive1 under an active edit session.
		defer func() { <-preBootDone }()
	} else {
		runPreBoot()
		if err = joinPreBoot(); err != nil {
			return err
		}
	}

	tSnapshotStart := time.Now()
	// Snapshot files are read-only inputs shared across the N instances a single
	// snapshot may restore (invariant §6.2-5): hardlink them in and widen for read
	// rather than chown, which would rewrite the shared inode owner.
	memName, err := v.stageReadOnlyAsForOwner(ctx, stagingOwner, root, memSrc, memSnapshotName, l.Instance)
	if err != nil {
		return fmt.Errorf("vmm: stage mem file: %w", err)
	}
	stateName, err := v.stageReadOnlyAsForOwner(ctx, stagingOwner, root, stateSrc, vmstateSnapshotName, l.Instance)
	if err != nil {
		return fmt.Errorf("vmm: stage vmstate: %w", err)
	}
	if err := v.pinVerifiedSnapshotBlobs(ctx, l, root, spec, memName, stateName); err != nil {
		return fmt.Errorf("vmm: pin protected snapshot blobs: %w", err)
	}
	tMemState := time.Now()
	// firecracker (as the jailer uid) writes the API socket and, later, snapshot
	// output into the chroot root — it must own that directory.
	if err = v.ownChrootRoot(root, l); err != nil {
		return err
	}
	if !l.IsBuilder {
		if err = v.prepareRegisteredGuestVsockListenersForWake(ctx, l); err != nil {
			return fmt.Errorf("vmm: prepare platform guest receivers: %w", err)
		}
	}
	if err = v.stageMountHelper(root); err != nil {
		return err
	}
	if !spec.Networkless {
		if err = v.bindTunSourceForOwner(ctx, stagingOwner, root, l.Instance); err != nil {
			return err
		}
	}
	tHelper := time.Now()
	if v.nativeRecovery == nil {
		if err = joinPreBoot(); err != nil {
			return err
		}
	}
	tPreBootJoined := time.Now()
	if l.Quarantine {
		// ADR-732: the capture's drive still holds the secrets files the
		// original boot wrote. Remove them from this fork's private copy
		// before resume so a later process start cannot reload them. It edits
		// drive1, so it runs only after the pre-boot write joined and, like it,
		// before startJailer.
		if err := v.scrubForkSecrets(ctx, stagingOwner, l.Instance); err != nil {
			return fmt.Errorf("vmm: scrub fork secrets: %w", err)
		}
	}

	// Start firecracker with only the API socket, then load + resume.
	// Move 4 (issue #254): register the per-instance ring BEFORE
	// startJailer so cmd.Stdout captures every byte the resumed FC
	// writes, including the boot echo and the resume hook's ack.
	_ = v.registerLeaseRing(ctx, l)
	networkWait, networkSetup, err := awaitWakeNetwork(ctx)
	if err != nil {
		return err
	}
	tNetworkReady := time.Now()
	if err = v.startJailer(ctx, l); err != nil {
		return err
	}
	tStartJailer := time.Now()
	tunTimings, err := v.prepareRestoreJailDevices(ctx, stagingOwner, root, l, spec.Networkless)
	if err != nil {
		return err
	}
	tTunReady := time.Now()
	var restoreCPU startupCPUProfile
	trackRestoreCPU := shouldApplyStartupCPUBoost(l, !spec.KeepPaused && (!spec.SkipReady || l.executionCPUBoost))
	if l.IsBuilder || l.Plan.Valid() {
		fenceLease := l
		if trackRestoreCPU {
			restoreCPU, err = resolveStartupCPUProfile(l.Plan, l.CPUMillicores)
			if err != nil {
				return fmt.Errorf("vmm: resolve restore CPU profile: %w", err)
			}
			fenceLease.CPUMillicores = restoreCPU.StartupMillicores
		}
		if err = v.applyPreBootCgroupFence(fenceLease, spec.Workloads); err != nil {
			return fmt.Errorf("vmm: apply pre-boot cgroup fence: %w", err)
		}
	}
	tBindTun := time.Now()
	body := v.snapshotLoadBody(stateName, memName, !spec.KeepPaused)
	dirtyTracking := v.sandboxDiff.loadKeyFor(spec, v.nativeRecovery != nil)
	if dirtyTracking != "" {
		body[dirtyTracking] = true
	}
	if err = v.loadRestoredSnapshot(ctx, l, root, spec, body); err != nil {
		v.noteSnapshotLoadError(err)
		return fmt.Errorf("vmm: load snapshot: %w", err)
	}
	if dirtyTracking != "" {
		v.sandboxDiff.loaded(l.Instance)
	}
	if err = v.checkRestoredVCPUs(l, spec.VCPUs); err != nil {
		return fmt.Errorf("vmm: %w", err)
	}
	v.observeInstancePause(l.Instance, spec.KeepPaused)
	tLoad := time.Now()
	// A warm-pool restore deliberately remains paused. The guest resume hook
	// and readiness probe belong to the later in-place resume, after the
	// scheduler has promoted the reservation to serving concurrency.
	if !spec.KeepPaused {
		// Vsock is in the config-file (set at config-write time before
		// startJailer), so the UDS is live by the time /snapshot/load
		// completes. Trigger the resume hook now to re-seed entropy and step
		// the clock before the app can bind :8080 (spec §11 V6).
		if spec.verifiedSnapshot != nil && spec.verifiedSnapshot.request.FunctionMigration != nil {
			err = v.triggerResumeHookOnce(ctx, l, time.Now().UnixNano(), nil)
		} else {
			err = v.TriggerResumeHook(ctx, l, time.Now().UnixNano())
		}
		if err != nil {
			return fmt.Errorf("vmm: resume hook: %w", err)
		}
	}
	tResume := time.Now()
	if !spec.KeepPaused && !spec.SkipReady {
		if err = v.waitApplicationReady(withProbeHost(ctx, spec.ProbeHost), l, spec.HealthcheckPath, spec.HealthcheckGRPC, spec.HealthcheckGRPCService, spec.StartupDeadlineS, "", false, spec.ImageHealthcheckRequired, nil); err != nil {
			return fmt.Errorf("vmm: readiness after restore: %w", err)
		}
	}
	tReady := time.Now()
	if err := v.observeVerifiedSnapshotDrives(ctx, l, spec); err != nil {
		return fmt.Errorf("vmm: observe protected restore drives: %w", err)
	}
	v.applyBlockRateLimitAfterRestore(ctx, l, spec.Workloads)
	// Snapshot load, lazy memory faults, and the mandatory guest resume hook
	// are startup work. Applying a customer's sustained CPU shape before those
	// phases can exhaust a 250 mCPU cgroup period and hold the resume ACK until
	// the next period, adding up to 750 ms to an otherwise sub-200 ms SSD wake.
	// Keep the same bounded one-core allowance used for cold boot until the
	// guest is ready, then restore the configured quota before publishing it.
	if trackRestoreCPU && restoreCPU.StartupMillicores > restoreCPU.ConfiguredMillicores {
		v.scheduleStartupCPUBoostTail(ctx, l, spec.Workloads, restoreCPU, tReady, restoredCPUBoostTail(l))
	} else if trackRestoreCPU {
		if err = v.restoreConfiguredCPUFence(l, spec.Workloads, restoreCPU.ConfiguredMillicores); err != nil {
			return fmt.Errorf("vmm: restore configured CPU fence after snapshot restore: %w", err)
		}
	}
	tDone := time.Now()
	if !spec.KeepPaused {
		// ADR-225: remember what this restore faulted so the family's next
		// wake can prefetch it. Runs in the background after readiness.
		v.recordRestoreWorkingSet(l.Instance, spec.StorageKey, memSrc)
	}
	breakdown := restoreTimingBreakdown{
		Prepare:              spec.Prepare,
		RestoreGateWaitMs:    restoreAdmitted.Sub(t0).Milliseconds(),
		ChrootMs:             chrootReady.Sub(restoreAdmitted).Milliseconds(),
		MaterializeMemMs:     memReady.Sub(chrootReady).Milliseconds(),
		MaterializeVMStateMs: vmstateReady.Sub(vmstateStart).Milliseconds(),
		ResolveImagesMs:      tResolve.Sub(vmstateReady).Milliseconds(),
		StageDrivesMs:        tStageDrives.Sub(tResolve).Milliseconds(),
		TunJournalChecksMs:   tunTimings.JournalChecks.Milliseconds(),
		TunWaitMntnsMs:       tunTimings.WaitMntnsMs,
		TunWaitChrootMs:      tunTimings.WaitChrootMs,
		TunSetupJailMs:       tunTimings.SetupJailMs,
		TunSetupJailWorkUs:   tunTimings.SetupJailWorkUs,
		CgroupFenceMs:        tBindTun.Sub(tTunReady).Milliseconds(),
		StagePreBootFilesMs:  tPreBootFiles.Sub(tStageDrives).Milliseconds(),
		StageSnapshotMs:      tMemState.Sub(tSnapshotStart).Milliseconds(),
		PreBootJoinWaitMs:    tPreBootJoined.Sub(tHelper).Milliseconds(),
		StageWritableMs:      tStageWritable.Sub(tStageWritableStart).Milliseconds(),
		PreBootSkipped:       preBootSkipped,
		HelperMs:             tHelper.Sub(tMemState).Milliseconds(),
		StartJailerMs:        tStartJailer.Sub(tNetworkReady).Milliseconds(),
		NetworkWaitMs:        networkWait.Milliseconds(),
		BindTunMs:            tBindTun.Sub(tStartJailer).Milliseconds(),
		LoadSnapshotMs:       tLoad.Sub(tBindTun).Milliseconds(),
		ResumeHookMs:         tResume.Sub(tLoad).Milliseconds(),
		WaitReadyMs:          tReady.Sub(tResume).Milliseconds(),
		TotalMs:              tDone.Sub(t0).Milliseconds(),
		// Blob timings first: mem and vmstate are the largest inputs and the
		// ones whose source decides whether a cross-node wake can hold the
		// budget, so an operator reading the timeline sees them before the
		// kernel/base/layer drives.
		ResolveArtifacts: append(blobTimings, restoreArtifactTimings(resolvedArtifacts)...),
	}
	if networkSetup > 0 {
		// Overlapped wake: report the namespace build's real duration, not
		// the near-zero gap Manager marked when it started it.
		breakdown.Prepare.SetupNetworkMs = networkSetup.Milliseconds()
	}
	journalTiming := v.resourceJournal.takeTiming(l.Instance)
	breakdown.JournalSyncMs = journalTiming.Sync.Milliseconds()
	breakdown.JournalLockWaitMs = journalTiming.LockWait.Milliseconds()
	breakdown.JournalCommits = journalTiming.Commits
	v.observeRestoreArtifacts(breakdown.ResolveArtifacts)
	v.wakePhaseMetrics.ObserveRestorePhases(breakdown)
	v.emitRestoreBreakdown(ctx, l, tDone, breakdown)
	// The durable wake event above is the operator-facing record. Keep the
	// duplicate structured log at Debug so a slow journald sink cannot delay
	// the vmmd RPC after readiness and therefore postpone schedd's RUNNING
	// transition.
	slog.Default().Debug("restore timing breakdown",
		"instance", l.Instance,
		"restore_gate_wait_ms", breakdown.RestoreGateWaitMs,
		"chroot_ms", breakdown.ChrootMs,
		"materialize_mem_ms", breakdown.MaterializeMemMs,
		"materialize_vmstate_ms", breakdown.MaterializeVMStateMs,
		"resolve_images_ms", breakdown.ResolveImagesMs,
		"resolve_artifacts", breakdown.ResolveArtifacts,
		"mem_state_resolve_ms", tMemStateResolve.Sub(tMemStateResolveStart).Milliseconds(),
		"stage_drives_ms", breakdown.StageDrivesMs,
		"stage_writable_ms", tStageWritable.Sub(tStageWritableStart).Milliseconds(),
		"stage_pre_boot_files_ms", breakdown.StagePreBootFilesMs,
		"stage_pre_boot_files_skipped", preBootSkipped,
		"pre_boot_prepare_us", preBootTimings.Prepare.Microseconds(),
		"pre_boot_replay_ms", preBootTimings.Replay.Milliseconds(),
		"pre_boot_check_us", preBootTimings.Check.Microseconds(),
		"pre_boot_write_us", preBootTimings.Write.Microseconds(),
		"pre_boot_files_total", preBootTimings.FilesTotal,
		"pre_boot_files_written", preBootTimings.FilesWritten,
		"stage_snapshot_ms", breakdown.StageSnapshotMs,
		"pre_boot_join_wait_ms", breakdown.PreBootJoinWaitMs,
		"helper_ms", breakdown.HelperMs,
		"start_jailer_ms", breakdown.StartJailerMs,
		"network_wait_ms", breakdown.NetworkWaitMs,
		"bind_tun_ms", breakdown.BindTunMs,
		"jail_device_native", tunTimings.Native,
		"jail_device_networkless", spec.Networkless,
		"tun_journal_checks_ms", breakdown.TunJournalChecksMs,
		"tun_journal_checks_us", tunTimings.JournalChecks.Microseconds(),
		"tun_wait_mntns_ms", breakdown.TunWaitMntnsMs,
		"tun_wait_chroot_ms", breakdown.TunWaitChrootMs,
		"tun_setup_jail_ms", breakdown.TunSetupJailMs,
		"tun_setup_jail_work_us", breakdown.TunSetupJailWorkUs,
		"tun_native_prepare_us", tunTimings.NativeSetup.Prepare.Microseconds(),
		"tun_native_start_us", tunTimings.NativeSetup.Start.Microseconds(),
		"tun_native_gate_us", tunTimings.NativeSetup.Gate.Microseconds(),
		"tun_native_wait_us", tunTimings.NativeSetup.Wait.Microseconds(),
		"tun_native_retire_us", tunTimings.NativeSetup.Retire.Microseconds(),
		"tun_native_receipt_us", tunTimings.NativeSetup.Receipt.Microseconds(),
		"cgroup_fence_ms", breakdown.CgroupFenceMs,
		"load_snapshot_ms", breakdown.LoadSnapshotMs,
		"resume_hook_ms", breakdown.ResumeHookMs,
		"wait_ready_ms", breakdown.WaitReadyMs,
		"journal_sync_ms", breakdown.JournalSyncMs,
		"journal_lock_wait_ms", breakdown.JournalLockWaitMs,
		"journal_commits", breakdown.JournalCommits,
		"total_ms", breakdown.TotalMs,
	)
	return nil
}

// vsockUDSSock is the host-side path the TriggerResumeHook dialer reaches.
// It's the chroot-local UDS the jailer creates; vmmd dials it from the
// chroot root because the firecracker process is unprivileged and only its
// jailer uid can read the socket file.
func (v *JailerVMM) vsockUDSSock(instance string) string {
	return filepath.Join(v.chrootRoot(instance), VsockUDSSocketName)
}

type guestVsockListenerKey struct {
	instance string
	port     uint32
}

// Guest-initiated platform channels use Firecracker's per-VM Unix bridge.
// These ports mirror guest-init and cmd/vmmd. They live here because JailerVMM
// is the component that owns the instance-specific UDS path and must bind it
// before Firecracker starts or resumes.
const (
	VsockGuestEventHostPort       uint32 = 1027
	VsockWorkloadIdentityHostPort uint32 = 1030
	// VsockRuntimeConfigHostPort carries read-only, live app configuration
	// requests from the guest metadata endpoint. The listener is bound per
	// instance, so the stream itself supplies the app/account identity.
	VsockRuntimeConfigHostPort uint32 = 1031
	// VsockOutboundRelayHostPort carries an app's HTTP bytes for managed
	// outbound integrations (ADR-989). vmmd splices them to outboundd after a
	// relay assertion for the instance bound to this listener.
	VsockOutboundRelayHostPort uint32 = 1032
)

// GuestVsockStreamHandler handles one guest-initiated stream. The instance is
// established by the listener that accepted the connection, so it is a
// stronger credential than a caller-supplied frame field. failureKind must be
// from the bounded transport set consumed by vmmd metrics.
type GuestVsockStreamHandler func(instance string, conn net.Conn) (failureKind string, err error)

type guestVsockLeaseReceiver struct {
	handle      func(Lease, net.Conn) (string, error)
	workerSlots chan struct{}
}

type guestVsockStreamReceiver struct {
	handle      GuestVsockStreamHandler
	workerSlots chan struct{}
}

// GuestVsockTransportObserver receives capability and I/O state changes. An
// empty failureKind and nil err means the receiver is available. vmmd uses the
// closed failure kinds to update readiness and bounded Prometheus labels.
type GuestVsockTransportObserver func(port uint32, failureKind string, err error)

// WithGuestVsockTransportObserver installs the daemon health callback.
func (v *JailerVMM) WithGuestVsockTransportObserver(observer GuestVsockTransportObserver) *JailerVMM {
	if v == nil {
		return v
	}
	v.mu.Lock()
	v.guestVsockObserver = observer
	v.mu.Unlock()
	return v
}

// RegisterGuestVsockStreamHandler registers a required platform receiver.
// Registration is daemon-scoped; boot and restore prepare one UDS listener per
// instance before Firecracker can deliver guest traffic.
func (v *JailerVMM) RegisterGuestVsockStreamHandler(port uint32, handler GuestVsockStreamHandler) error {
	if v == nil || port == 0 || handler == nil {
		return fmt.Errorf("invalid VMM, vsock port, or handler")
	}
	v.mu.Lock()
	if v.guestVsockStreamHandlers == nil {
		v.guestVsockStreamHandlers = make(map[uint32]GuestVsockStreamHandler)
	}
	if _, exists := v.guestVsockStreamHandlers[port]; exists || v.guestVsockLeaseHandlers[port].handle != nil {
		v.mu.Unlock()
		return fmt.Errorf("guest vsock handler already registered on port %d", port)
	}
	v.guestVsockStreamHandlers[port] = handler
	observer := v.guestVsockObserver
	v.mu.Unlock()
	if observer != nil {
		observer(port, "", nil)
	}
	return nil
}

// Lease-scoped receivers capture the boot/restore process generation before
// accepting traffic. A delayed connection cannot bind to a later VM with the
// same allocator slot and instance ID. A positive workerLimit bounds the port
// across all VM listeners in addition to the per-listener limit.
func (v *JailerVMM) registerGuestVsockLeaseHandler(port uint32, workerLimit int, handler func(Lease, net.Conn) (string, error)) error {
	if v == nil || port == 0 || workerLimit < 0 || handler == nil {
		return errors.New("invalid lease-scoped guest receiver")
	}
	v.mu.Lock()
	if v.guestVsockStreamHandlers[port] != nil || v.guestVsockLeaseHandlers[port].handle != nil {
		v.mu.Unlock()
		return errors.New("guest receiver port already registered")
	}
	if v.guestVsockLeaseHandlers == nil {
		v.guestVsockLeaseHandlers = make(map[uint32]guestVsockLeaseReceiver)
	}
	receiver := guestVsockLeaseReceiver{handle: handler}
	if workerLimit > 0 {
		receiver.workerSlots = make(chan struct{}, workerLimit)
	}
	v.guestVsockLeaseHandlers[port] = receiver
	observer := v.guestVsockObserver
	v.mu.Unlock()
	if observer != nil {
		observer(port, "", nil)
	}
	return nil
}

func (v *JailerVMM) notifyGuestVsockTransport(port uint32, failureKind string, err error) {
	v.mu.Lock()
	observer := v.guestVsockObserver
	v.mu.Unlock()
	if observer != nil {
		observer(port, failureKind, err)
	}
}

// prepareRegisteredGuestVsockListeners binds every daemon receiver for one
// instance. A preparation failure aborts boot/restore and marks the daemon
// unhealthy; serving a VM without its platform channels would make lifecycle
// and identity behavior silently incomplete.
// GuestVsockStreamOrigin is fixed when a VM listener is prepared. It is never
// read from a guest frame or looked up through a replacement Manager entry.
type GuestVsockStreamOrigin struct{ AppID, WakeID, NodeID string }
type guestVsockOriginConn struct {
	net.Conn
	origin GuestVsockStreamOrigin
}

func GuestVsockOrigin(conn net.Conn) (GuestVsockStreamOrigin, bool) {
	identified, ok := conn.(*guestVsockOriginConn)
	if !ok {
		return GuestVsockStreamOrigin{}, false
	}
	return identified.origin, true
}

// GuestVsockOriginConnForTest binds origin to conn as a prepared listener
// does, for receivers tested without a VM.
func GuestVsockOriginConnForTest(conn net.Conn, origin GuestVsockStreamOrigin) net.Conn {
	return &guestVsockOriginConn{Conn: conn, origin: origin}
}

func (v *JailerVMM) prepareRegisteredGuestVsockListenersForWake(ctx context.Context, l Lease) error {
	fields, _ := wire.FromContext(ctx)
	return v.prepareRegisteredGuestVsockListeners(l, GuestVsockStreamOrigin{AppID: fields.AppID, WakeID: fields.WakeID, NodeID: fields.NodeID})
}

// WithSandboxMCPRelay opens the outbound relay's host port to sandbox
// sessions started from now on, whose MCP gateway answers there
// (ADR-20261231093237). vmmd names the session on each connection, and
// outboundd gives it that gateway alone.
func (v *JailerVMM) WithSandboxMCPRelay(enabled bool) *JailerVMM {
	v.sandboxMCPRelay = enabled
	return v
}

// opensHostPort is Lease.opensHostPort plus the ports this node opens by
// switch.
func (v *JailerVMM) opensHostPort(l Lease, port uint32) bool {
	return l.opensHostPort(port) || v.sandboxMCPRelay && l.sandboxCLI != nil && port == VsockOutboundRelayHostPort
}

// opensHostPort reports whether a registered host port is opened to this VM.
// A sandbox session is untrusted code as root and guest-init dials only its
// own ports there, so it gets those and nothing else: a receiver added for
// apps stays closed to sessions until it is named here (ADR-20261027090013
// §10).
func (l Lease) opensHostPort(port uint32) bool {
	switch port {
	case sandboxproto.CLIHostPort, sandboxproto.BucketHostPort:
		return l.sandboxCLI != nil
	case sandboxproto.PrivateHostPort:
		return l.sandboxCLI != nil || l.agentRun
	case sandboxproto.DockerMirrorHostPort:
		return l.sandboxDocker
	default:
		return l.sandboxCLI == nil
	}
}

func (v *JailerVMM) prepareRegisteredGuestVsockListeners(l Lease, origins ...GuestVsockStreamOrigin) error {
	if v.nativeRecovery != nil {
		path, err := v.nativeRecovery.journal.qualifications("").restores().path(l.Instance)
		if err == nil {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return errors.Join(err, errors.New("private native restore requires original scoped channels"))
			}
		}
	}
	v.mu.Lock()
	receivers := make(map[uint32]guestVsockStreamReceiver, len(v.guestVsockStreamHandlers)+len(v.guestVsockLeaseHandlers))
	for port, handler := range v.guestVsockStreamHandlers {
		if v.opensHostPort(l, port) {
			receivers[port] = guestVsockStreamReceiver{handle: handler}
		}
	}
	for port, receiver := range v.guestVsockLeaseHandlers {
		if !v.opensHostPort(l, port) {
			continue
		}
		receivers[port] = guestVsockStreamReceiver{
			handle:      func(_ string, conn net.Conn) (string, error) { return receiver.handle(l, conn) },
			workerSlots: receiver.workerSlots,
		}
	}
	v.mu.Unlock()
	for port, receiver := range receivers {
		if err := v.prepareGuestVsockListener(l, port); err != nil {
			v.notifyGuestVsockTransport(port, "prepare", err)
			return fmt.Errorf("prepare guest vsock receiver port %d: %w", port, err)
		}
		ln := v.guestVsockListener(l.Instance, port)
		if ln == nil {
			err := fmt.Errorf("prepared listener is missing")
			v.notifyGuestVsockTransport(port, "prepare", err)
			return fmt.Errorf("prepare guest vsock receiver port %d: %w", port, err)
		}
		v.notifyGuestVsockTransport(port, "", nil)
		if len(origins) > 0 {
			origin, original := origins[0], receiver.handle
			receiver.handle = func(instance string, conn net.Conn) (string, error) {
				return original(instance, &guestVsockOriginConn{Conn: conn, origin: origin})
			}
		}
		go v.serveGuestVsockStreams(l.Instance, port, ln, receiver)
	}
	return nil
}

func (v *JailerVMM) serveGuestVsockStreams(instance string, port uint32, ln *net.UnixListener, receiver guestVsockStreamReceiver) {
	const maxConcurrentStreams = 64
	sem := make(chan struct{}, maxConcurrentStreams)
	for {
		conn, err := ln.AcceptUnix()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				v.notifyGuestVsockTransport(port, "accept", err)
			}
			return
		}
		select {
		case sem <- struct{}{}:
		default:
			_ = conn.Close()
			v.notifyGuestVsockTransport(port, "overload", fmt.Errorf("more than %d concurrent streams", maxConcurrentStreams))
			continue
		}
		if receiver.workerSlots != nil {
			select {
			case receiver.workerSlots <- struct{}{}:
			default:
				_ = conn.Close()
				<-sem
				v.notifyGuestVsockTransport(port, "overload", fmt.Errorf("worker has %d concurrent streams on this port", cap(receiver.workerSlots)))
				continue
			}
		}
		go func() {
			defer func() {
				_ = conn.Close()
				if receiver.workerSlots != nil {
					<-receiver.workerSlots
				}
				<-sem
			}()
			failureKind, handleErr := receiver.handle(instance, conn)
			if handleErr == nil {
				failureKind = ""
			}
			v.notifyGuestVsockTransport(port, failureKind, handleErr)
		}()
	}
}

type characterizationReceipt struct {
	once   sync.Once
	done   chan struct{}
	report api.CharacterizationReport
	err    error
}

// guestVsockUDSSock is Firecracker's documented host endpoint for a
// guest-initiated connection: <configured uds_path>_<destination port>.
func (v *JailerVMM) guestVsockUDSSock(instance string, port uint32) string {
	return fmt.Sprintf("%s_%d", v.vsockUDSSock(instance), port)
}

// prepareGuestVsockListener binds a guest-initiated endpoint before Firecracker
// starts. The socket belongs to the jailer identity because the unprivileged
// Firecracker process is the connecting peer.
func (v *JailerVMM) prepareGuestVsockListener(l Lease, port uint32) error {
	if v == nil || l.Instance == "" || port == 0 {
		return fmt.Errorf("invalid VMM, instance, or vsock port")
	}
	v.closeGuestVsockListener(l.Instance, port)
	path := v.guestVsockUDSSock(l.Instance, port)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale socket %s: %w", path, err)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fmt.Errorf("listen %s: %w", path, err)
	}
	ln.SetUnlinkOnClose(true)
	cleanup := func() {
		_ = ln.Close()
		_ = os.Remove(path)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		cleanup()
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	if err := chownJail(path, l.UID, l.GID); err != nil {
		cleanup()
		return err
	}
	key := guestVsockListenerKey{instance: l.Instance, port: port}
	v.mu.Lock()
	if v.guestVsockListeners == nil {
		v.guestVsockListeners = make(map[guestVsockListenerKey]*net.UnixListener)
	}
	v.guestVsockListeners[key] = ln
	v.mu.Unlock()
	return nil
}

func (v *JailerVMM) guestVsockListener(instance string, port uint32) *net.UnixListener {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.guestVsockListeners[guestVsockListenerKey{instance: instance, port: port}]
}

func (v *JailerVMM) closeGuestVsockListener(instance string, port uint32) {
	if v == nil || instance == "" || port == 0 {
		return
	}
	key := guestVsockListenerKey{instance: instance, port: port}
	v.mu.Lock()
	ln := v.guestVsockListeners[key]
	v.mu.Unlock()
	if ln == nil {
		_ = os.Remove(v.guestVsockUDSSock(instance, port))
		return
	}
	v.releaseGuestVsockListener(instance, port, ln)
}

// releaseGuestVsockListener only removes the map entry and socket path when
// they still belong to the completed accept loop. This prevents a late defer
// from an old instance generation from tearing down a newly prepared listener.
func (v *JailerVMM) releaseGuestVsockListener(instance string, port uint32, ln *net.UnixListener) {
	if v == nil || ln == nil {
		return
	}
	key := guestVsockListenerKey{instance: instance, port: port}
	v.mu.Lock()
	current := v.guestVsockListeners[key]
	if current == ln {
		delete(v.guestVsockListeners, key)
	}
	v.mu.Unlock()
	_ = ln.Close()
	if current == ln {
		_ = os.Remove(v.guestVsockUDSSock(instance, port))
	}
}

func (v *JailerVMM) closeGuestVsockListeners(instance string) {
	if v == nil || instance == "" {
		return
	}
	v.closeNativeQualificationRestoreChannels(instance)
	v.mu.Lock()
	listeners := make(map[uint32]*net.UnixListener)
	for key, ln := range v.guestVsockListeners {
		if key.instance == instance {
			listeners[key.port] = ln
			delete(v.guestVsockListeners, key)
		}
	}
	delete(v.characterizationReceipts, instance)
	delete(v.jobExits, instance)
	v.mu.Unlock()
	for port, ln := range listeners {
		if ln != nil {
			_ = ln.Close()
		}
		_ = os.Remove(v.guestVsockUDSSock(instance, port))
	}
}

// VsockUDSSocketPath returns the host-side Firecracker vsock proxy path for
// an instance. Firecracker exposes guest AF_VSOCK listeners through this Unix
// socket; callers must use the CONNECT <guest-port> handshake rather than
// dialing the guest CID directly. The method is intentionally read-only and
// exposes no mutable VMM state so vmmd's liveness monitor can share the same
// path convention as the resume and characterization protocols.
func (v *JailerVMM) VsockUDSSocketPath(instance string) string {
	if v == nil {
		return ""
	}
	return v.vsockUDSSock(instance)
}

// resumeHookDialDeadline bounds the TriggerResumeHook wait. The jailer
// creates the vsock UDS a few ms after firecracker accepts the /vsock PUT; on
// a slow nested-KVM guest this can take ~50 ms. Five seconds is well above
// the realistic ceiling and well below the spec §6.1 readyTimeout (30 s).
const resumeHookDialDeadline = 5 * time.Second

// resumeHookDialStep is the per-attempt backoff between dial retries.
const resumeHookDialStep = 20 * time.Millisecond

// resumeHookMsgResume is the wire-format discriminator for a resume request.
// Wire: 4-byte BE msg type + 4-byte BE body length + JSON body (ADR-022).
// The length prefix lets the guest read exactly N bytes instead of waiting
// for EOF — some AF_VSOCK proxies don't propagate CloseWrite promptly, so
// depending on it produced EOF-mid-ack in the V6 metal test.
const resumeHookMsgResume uint32 = 1

// Keep in sync with guest/init/listen_resume_linux.go. This NACK indicates
// application recovery failed after the platform resume work succeeded.
const resumeHookAckAfterRestore byte = 13

// resumeHookAckUserspaceReseed: a registered Node or Python process did not
// confirm its userspace RNG reseed (ADR-687). Keep in sync with
// guest/init/listen_resume_linux.go.
const resumeHookAckUserspaceReseed byte = 15

// resumeCapUserspaceReseed is the capability bit a guest-init running the
// ADR-687 userspace reseed barrier sends right after its OK ack.
const (
	resumeCapUserspaceReseed = byte(0x01)
	resumeCapabilityWait     = 100 * time.Millisecond
)

// ErrGuestLacksRestoreReseed means the restored guest-init did not advertise
// the userspace reseed barrier (ADR-687): it predates the barrier, or its
// barrier never started. Its Node and Python processes may replay the
// snapshot's random state, so the restore is refused. The manager cold-boots
// and schedd marks the snapshot stale, so the next park captures a snapshot
// from the current guest-init. It deliberately does not wrap io.EOF: an old
// guest closes right after its ack, and a transport retry would resend the
// resume request.
var ErrGuestLacksRestoreReseed = errors.New("vmm: restored guest-init lacks the userspace RNG reseed barrier (ADR-687)")

// A single reader owns the replies for one resume attempt, from Firecracker's
// CONNECT line through the guest ACK. Guest-init writes the ACK, capability,
// length and timing body together. Preserve read-ahead within that frame.
func newResumeReplyReader(r io.Reader) *bufio.Reader {
	return bufio.NewReaderSize(r, 2+4+resumetimingproto.MaxBodyBytes)
}

var errPrematureResumeReply = errors.New("vmm: unexpected data after CONNECT before resume request")

func readResumeConnectAck(replies *bufio.Reader) error {
	ack, err := readConnectAck(replies)
	if err != nil {
		return err
	}
	if ack != "OK" {
		return errors.New("vmm: resume CONNECT rejected")
	}
	// Only Firecracker can reply at this point. Bytes already read cannot
	// acknowledge the fresh entropy we have yet to send.
	if replies.Buffered() != 0 {
		return errPrematureResumeReply
	}
	return nil
}

// readResumeCapabilities reads the capability byte after an OK ack and, when
// the guest announces it, the guest-side timing frame (ADR-022 amendment).
// The timings are advisory: a malformed frame costs the diagnostics, never
// the restore, so it returns nil timings rather than an error.
func readResumeCapabilities(replies io.Reader) (*resumetimingproto.Timings, error) {
	caps := make([]byte, 1)
	if _, err := io.ReadFull(replies, caps); err != nil || caps[0]&resumeCapUserspaceReseed == 0 {
		return nil, ErrGuestLacksRestoreReseed
	}
	if caps[0]&resumetimingproto.CapTimings == 0 {
		return nil, nil
	}
	timings, err := resumetimingproto.ReadFrame(replies)
	if err != nil {
		slog.Default().Debug("resume hook: guest timing frame unreadable", "err", err)
		return nil, nil
	}
	return &timings, nil
}

// extensionHookMsgEvent is the host-initiated lifecycle notification type.
// It shares the resume listener's CONNECT handshake and is consumed by the
// guest extension bridge (guest/init/listen_resume_linux.go).
const extensionHookMsgEvent uint32 = 3

// extensionHookAckUnavailable is the guest's answer when no extension
// endpoint accepted the event (guest/init VsockExtensionAckUnavailable,
// ADR-20261025150000). TriggerExtensionHook reports it as
// extension.ErrUnavailable so callers can stop sending per-request events.
const extensionHookAckUnavailable byte = 16

const beforeCheckpointHookMsg uint32 = 5
const beforeCheckpointHookAckFailed byte = 14

// ErrBeforeCheckpointFailed means the guest rejected the required callback
// before a terminal init snapshot. The guest logs retain the specific cause.
var ErrBeforeCheckpointFailed = errors.New("before_checkpoint application callback failed")

const extensionHookDialDeadline = extension.DefaultTimeout

const extensionHookMaxBodyBytes = extension.MaxEventBytes

const appCPULimitHookMsgType = runtimepolicyproto.AppCPULimitMessageType
const appCPULimitHookMaxBodyBytes = runtimepolicyproto.AppCPULimitMaxBodyBytes

// resumeHookGuestPort is the AF_VSOCK port the guest-init resume
// listener binds. Must match guest/init/listen_resume_linux.go's
// VsockResumePort.
const resumeHookGuestPort = 1024

// resumeHookEntropyBytes is the count of host-supplied CSPRNG bytes sent
// in every resume payload. The guest injects them into /dev/urandom via
// ioctl(RNDADDENTROPY) BEFORE reading /proc/sys/kernel/random/uuid, so
// each restore's draw is unique even when virtio-rng state is identical
// (it is snapshotted, so /dev/hwrng returns the same bytes per restore).
// 256 bits of entropy is enough to fully re-key the pool for UUID
// generation. ADR-022 §"Why the host ships entropy".
const resumeHookEntropyBytes = 256

// resumeHookMaxBodyBytes is the upper bound on the JSON-marshaled body of
// the resume-hook payload. The body is constructed from exactly
// resumeHookEntropyBytes of CSPRNG output (base64 → 4/3 expansion) plus
// the JSON envelope; 8 KiB is comfortably above the current ~400 B
// observed size and well under int32/2, so a future bump to
// resumeHookEntropyBytes can never push 8+len(body) into overflow
// territory. The guest's VsockResumeMaxEntropyBytes is the matching cap
// on the receiving side. CodeQL go/allocation-size-overflow guards.
const resumeHookMaxBodyBytes = 8 * 1024

// readConnectAck consumes the "OK <hostside_port>\n" reply from
// Firecracker. Returns the first whitespace-delimited token. Reads
// until newline so the byte count doesn't matter (FC's host-assigned
// port is a 32-bit integer — variable digit count).
func readConnectAck(conn io.Reader) (string, error) {
	const max = 64
	buf := make([]byte, 0, max)
	one := [1]byte{}
	for len(buf) < max {
		if _, err := conn.Read(one[:]); err != nil {
			return "", fmt.Errorf("read CONNECT reply: %w", err)
		}
		value := one[0]
		if value == '\n' || value == '\r' {
			break
		}
		buf = append(buf, value)
	}
	if len(buf) == 0 {
		return "", fmt.Errorf("empty CONNECT reply")
	}
	// Return the first whitespace-delimited token.
	for i := 0; i < len(buf); i++ {
		if buf[i] == ' ' {
			return string(buf[:i]), nil
		}
	}
	return string(buf), nil
}

// TriggerResumeHook dials the guest's vsock UDS and asks it to run its
// post-restore side effects (re-seed entropy + step clock). Must be called
// from Restore after /snapshot/load and before waitReady. Spec §11 V6 is the
// acceptance gate: two instances from one snapshot must produce distinct
// /proc/sys/kernel/random/uuid immediately post-resume.
//
// Wire format (Firecracker vsock host-initiated, FC docs/vsock.md):
//
//  1. Host connects to <chroot>/vsock.sock.
//  2. Host writes ASCII "CONNECT <port>\n" (e.g. "CONNECT 1024\n").
//  3. Firecracker replies with "OK <assigned_hostside_port>\n".
//  4. Bidirectional byte stream — host writes the resume-hook payload,
//     guest writes back a 1-byte ack.
//
// Payload format (ADR-022): 4-byte big-endian msg type (= 1 =
// MSG_RESUME) + JSON body {"hostTimeUnixNano": N, "entropy": "<base64>"}
// where entropy is 256 bytes of fresh CSPRNG output from the host.
// The guest's listenResumeHook (guest/init/listen_resume_linux.go) reads
// the same shape and writes back ack=0 (ok) or ack=1 (nack).
//
// We fail closed: any error (dial timeout, CONNECT failure, payload
// write failure, nack) returns wrapped. A restored VM with snapshot-
// shared entropy is exactly the failure mode V6 rejects, so we refuse
// to declare it ready.
func (v *JailerVMM) TriggerResumeHook(ctx context.Context, l Lease, hostTimeUnixNano int64) error {
	_, err := v.triggerResumeHookObserved(ctx, l, hostTimeUnixNano)
	return err
}

func (v *JailerVMM) triggerResumeHookOnce(ctx context.Context, l Lease, hostTimeUnixNano int64, observed *runtimeResumeHookAcknowledgment) error {
	return v.triggerResumeHookObservedWithPeer(ctx, l, hostTimeUnixNano, qualificationRestoreReceiptControl{}, nil, observed)
}

func (v *JailerVMM) triggerResumeHookOnceWithPeer(ctx context.Context, l Lease, hostTimeUnixNano int64, receipt qualificationRestoreReceiptControl, validatePeer func(net.Conn) error) error {
	return v.triggerResumeHookObservedWithPeer(ctx, l, hostTimeUnixNano, receipt, validatePeer, nil)
}

// resumeHookQualificationReceipt asks a restored qualification guest to
// re-attest the configuration it loaded at boot under a fresh token. Only the
// native qualification restore sends it, over its peer-checked connection.
type resumeHookQualificationReceipt struct {
	Token  string `json:"token"`
	MACKey string `json:"macKey"` // hex; never logged
}

func (v *JailerVMM) triggerResumeHookObservedWithPeer(ctx context.Context, l Lease, hostTimeUnixNano int64, receipt qualificationRestoreReceiptControl, validatePeer func(net.Conn) error, observed *runtimeResumeHookAcknowledgment) error {
	// Defense-in-depth: refuse to dial with a half-built VMM or empty instance.
	// Without this guard, a refactor that passes an uninitialised JailerVMM
	// (test seam, future caller) would dial a malformed UDS path and return a
	// cryptic ENOENT — fails closed, but the operator gets no clue. With the
	// guard, the failure mode is a clear "this VM was never set up right".
	if v == nil {
		return fmt.Errorf("vmm: TriggerResumeHook: nil receiver")
	}
	if l.Instance == "" {
		return fmt.Errorf("vmm: TriggerResumeHook: empty instance")
	}
	if v.chrootBase == "" {
		return fmt.Errorf("vmm: TriggerResumeHook: chrootBase not configured")
	}
	// Issue #555 PR-4: extract W3C traceparent from the boot context so
	// the guest's resume hook can stamp TRACEPARENT onto the runner env.
	// When the boot context has no span (e.g. legacy single-box without
	// OTel config), the empty string is shipped and the guest no-ops.
	traceparent := traceparentFromContext(ctx)
	started := time.Now()
	attempts := 0
	sock := v.vsockUDSSock(l.Instance)
	deadline := time.Now().Add(resumeHookBudget(ctx))
	var conn net.Conn
	var replies *bufio.Reader
	var connectSent time.Time
	var lastErr error
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return fmt.Errorf("vmm: dial vsock uds %s: %w", sock, ctx.Err())
		}
		var c net.Conn
		var err error
		attempts++
		c, err = net.DialTimeout("unix", sock, 20*time.Millisecond)
		if err == nil {
			if validatePeer != nil {
				if err := validatePeer(c); err != nil {
					_ = c.Close()
					return err
				}
			}
			_ = c.SetDeadline(time.Now().Add(500 * time.Millisecond))
			// Step 1: FC CONNECT-port handshake. "CONNECT <port>\n" — ASCII,
			// newline-terminated. Guest listens on port VsockResumePort (1024).
			connectCmd := fmt.Sprintf("CONNECT %d\n", resumeHookGuestPort)
			if err = writeResumeHookFrame(c, []byte(connectCmd)); err == nil {
				// Step 2: read "OK <hostside_port>\n". FC prefixes the host-assigned
				// ephemeral port with "OK ". We don't care about the value (it's
				// for connection-multiplexing bookkeeping on the FC side), only
				// that the response starts with "OK ".
				connectSent = time.Now()
				replies = newResumeReplyReader(c)
				err = readResumeConnectAck(replies)
				if err == nil {
					conn = c
					break
				}
				if errors.Is(err, errPrematureResumeReply) {
					_ = c.Close()
					return err
				}
			}
			_ = c.Close()
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("vmm: dial vsock uds %s: %w", sock, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if conn == nil {
		return fmt.Errorf("vmm: dial vsock uds %s: %w", sock, lastErr)
	}
	connected := time.Now()
	defer func() { _ = conn.Close() }()

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(resumeHookBudget(ctx))
	}
	_ = conn.SetDeadline(deadline)

	// Step 3: write the resume-hook payload. 4-byte BE msg type + 4-byte BE
	// body length + JSON body. The length prefix lets the guest read exactly
	// N bytes; we deliberately do NOT close our write half — the connection
	// stays open for the ack roundtrip (some AF_VSOCK proxies don't propagate
	// CloseWrite promptly, so depending on it produced EOF-mid-ack in the
	// V6 metal test).
	//
	// The body carries fresh entropy bytes from the host's CSPRNG. The guest
	// injects them into /dev/urandom via ioctl(RNDADDENTROPY) BEFORE reading
	// /proc/sys/kernel/random/uuid. Without this, both restores from one
	// snapshot read the SAME 256 bytes from /dev/hwrng (virtio-rng state is
	// captured in the snapshot), inject the same input into the pool, and
	// draw the same UUID — spec §11 V6 fails on every concurrent restore.
	// See ADR-022 §"Why the host ships entropy".
	entropy := make([]byte, resumeHookEntropyBytes)
	if _, err := rand.Read(entropy); err != nil {
		return fmt.Errorf("vmm: read host entropy: %w", err)
	}
	var qualificationReceipt *resumeHookQualificationReceipt
	if receipt != (qualificationRestoreReceiptControl{}) {
		qualificationReceipt = &resumeHookQualificationReceipt{Token: receipt.token, MACKey: receipt.macKey}
	}
	body, err := json.Marshal(struct {
		HostTimeUnixNano int64  `json:"hostTimeUnixNano"`
		Entropy          string `json:"entropy"`     // base64; guest decodes + ioctl(RNDADDENTROPY)
		Traceparent      string `json:"traceparent"` // W3C; empty is tolerated (guest no-ops)
		// ADR-20261031102000: this vmmd answers in-guest event publishes. A
		// restored guest follows the vmmd restoring it, not the one its
		// snapshot booted under; an older vmmd omits the field.
		EventPublishVerdict  bool                            `json:"eventPublishVerdict,omitempty"`
		QualificationReceipt *resumeHookQualificationReceipt `json:"qualificationReceipt,omitempty"`
		// ADR-20261107160000: the serving instance's identity, which a
		// restored process's environment cannot reflect.
		Identity *resumeIdentityWire `json:"identity,omitempty"`
		// ADR-20261031193635: reload the environment branch's identity
		// through after_restore and echo its digest in the timing frame.
		IdentityReload bool `json:"identityReload,omitempty"`
		// ADR-20261213134629 §8: whether the namespace carries IPv6; the
		// guest matches eth0 to it and answers in the timing frame.
		IPv6 *bool `json:"ipv6,omitempty"`
	}{IPv6: resumeNetworkIPv6(ctx), HostTimeUnixNano: hostTimeUnixNano, Entropy: base64.StdEncoding.EncodeToString(entropy), Traceparent: traceparent, EventPublishVerdict: true,
		QualificationReceipt: qualificationReceipt, Identity: resumeIdentityWireFromContext(ctx), IdentityReload: l.restoreIdentity.pending()})
	if err != nil {
		return fmt.Errorf("vmm: marshal resume body: %w", err)
	}
	// Bound the marshal output defensively. The body is constructed from
	// exactly resumeHookEntropyBytes bytes of CSPRNG + a JSON envelope, so
	// in practice it stays under ~400 B — but a future bump of the entropy
	// constant or a hostile build tag could push len(body) into overflow
	// territory, and `make([]byte, 8+len(body))` would panic with
	// "makeslice: len out of range". CodeQL go/allocation-size-overflow
	// flags this; the cap is the actual defense.
	if len(body) > resumeHookMaxBodyBytes {
		return fmt.Errorf("vmm: resume body %d bytes exceeds %d cap", len(body), resumeHookMaxBodyBytes)
	}
	msg := make([]byte, 8+len(body))
	binary.BigEndian.PutUint32(msg[:4], resumeHookMsgResume)
	binary.BigEndian.PutUint32(msg[4:8], uint32(len(body)))
	copy(msg[8:], body)
	if validatePeer != nil {
		if err := validatePeer(conn); err != nil {
			return err
		}
	}
	if err := writeResumeHookFrame(conn, msg); err != nil {
		return fmt.Errorf("vmm: write resume request: %w", err)
	}

	sent := time.Now()

	// Step 4: read the 1-byte ack from the guest.
	ackValue, err := replies.ReadByte()
	if err != nil {
		return fmt.Errorf("vmm: read resume ack: %w", err)
	}
	acked := time.Now()
	if ackValue != 0 {
		if ackValue == resumeHookAckAfterRestore {
			return fmt.Errorf("vmm: %w (ack=%d)", ErrAfterRestoreHook, ackValue)
		}
		if ackValue == resumeHookAckUserspaceReseed {
			return fmt.Errorf("vmm: resume hook failed: a Node or Python process did not confirm its userspace RNG reseed (ack=%d)", ackValue)
		}
		return fmt.Errorf("vmm: resume hook failed (ack=%d)", ackValue)
	}
	_ = conn.SetReadDeadline(time.Now().Add(resumeCapabilityWait))
	guest, err := readResumeCapabilities(replies)
	if err != nil {
		return err
	}
	guestIdentity := ""
	if guest != nil {
		guestIdentity = guest.IdentityDigest
	}
	if rn := resumeNetworkFromContext(ctx); rn != nil {
		rn.guest.Store(guest != nil && guest.IPv6)
	}
	if err := checkRestoreIdentityAck(l.restoreIdentity, guestIdentity); err != nil {
		return err
	}
	if validatePeer != nil {
		if err := validatePeer(conn); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if observed != nil {
		*observed = runtimeResumeHookAcknowledgment{Version: 1,
			PayloadHash:      runtimeResumePayloadHash("gregale.runtime-resume.hook.v1\x00", msg),
			HostTimeUnixNano: hostTimeUnixNano, CompletedAtUnixNano: time.Now().UnixNano()}
	}
	// Keep host transport setup separate from waiting for the guest hook.
	// Durations and the lease ID are sufficient; never log the entropy payload.
	ackWait := acked.Sub(sent)
	attrs := []any{"instance", l.Instance,
		"connect_ms", connected.Sub(started).Milliseconds(),
		"write_ms", sent.Sub(connected).Milliseconds(),
		"ack_ms", ackWait.Milliseconds(), "attempts", attempts,
		"connect_wait_us", connected.Sub(connectSent).Microseconds(),
		"post_ack_us", time.Since(acked).Microseconds()}
	if guest != nil {
		attrs = append(attrs, resumeGuestTimingAttrs(*guest, ackWait)...)
		v.wakePhaseMetrics.ObserveResumeGuestStages(*guest, ackWait)
		v.wakePhaseMetrics.ObserveReseedUnregistered(*guest)
		if guest.ReseedUnregistered > 0 {
			slog.Default().Warn("restore: guest processes not covered by the userspace RNG reseed",
				"instance", l.Instance, "processes", guest.ReseedUnregistered,
				"runtimes", guest.ReseedUnregisteredRuntimes, "adr", "ADR-20261109140000")
		}
	}
	slog.Default().Info("resume hook timing", attrs...)
	return nil
}

// resumeGuestOutside is the part of the host's ack wait the guest did not
// account for: vsock transport both ways and the time before guest-init's
// handler ran at all (vCPU resume, guest scheduling, faulting guest-init back
// in). Host and guest durations come from separate monotonic clocks, so a
// small negative difference is clamped to zero.
func resumeGuestOutside(t resumetimingproto.Timings, ackWait time.Duration) time.Duration {
	return max(ackWait-time.Duration(t.TotalUs)*time.Microsecond, 0)
}

// resumeGuestTimingAttrs renders the guest's resume stages for the
// "resume hook timing" record.
func resumeGuestTimingAttrs(t resumetimingproto.Timings, ackWait time.Duration) []any {
	return []any{
		"guest_total_us", t.TotalUs,
		"guest_outside_us", resumeGuestOutside(t, ackWait).Microseconds(),
		"guest_read_us", t.ReadUs,
		"guest_entropy_us", t.EntropyUs,
		"guest_hwrng_us", t.HWRNGUs,
		"guest_clock_us", t.ClockUs,
		"guest_uuid_marker_us", t.UUIDMarkerUs,
		"guest_userspace_reseed_us", t.UserspaceReseedUs,
		"guest_reseed_clients", t.ReseedClients,
		"guest_reseed_slowest_us", t.ReseedSlowestUs,
		"guest_reseed_slowest_runtime", t.ReseedSlowestRuntime,
		"guest_reseed_unregistered", t.ReseedUnregistered,
		"guest_profiles_us", t.ProfilesUs,
		"guest_after_restore_us", t.AfterRestoreUs,
	}
}

// TriggerBeforeCheckpoint is a fail-closed barrier before a terminal init
// snapshot. The guest sends one ACK after its bounded loopback callback.
// Transport errors are not retried after CONNECT because the callback may
// already have run and its effects need not be idempotent.
func (v *JailerVMM) TriggerBeforeCheckpoint(ctx context.Context, l Lease) error {
	if v == nil || v.chrootBase == "" || l.Instance == "" {
		return fmt.Errorf("vmm: before_checkpoint: invalid VMM or instance")
	}
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(callCtx, "unix", v.vsockUDSSock(l.Instance))
	if err != nil {
		return fmt.Errorf("vmm: before_checkpoint dial: %w", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(callCtx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := callCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if _, err := fmt.Fprintf(conn, "CONNECT %d\n", resumeHookGuestPort); err != nil {
		return fmt.Errorf("vmm: before_checkpoint CONNECT: %w", err)
	}
	ack, err := readConnectAck(conn)
	if err != nil {
		return fmt.Errorf("vmm: before_checkpoint CONNECT reply: %w", err)
	}
	if ack != "OK" {
		return fmt.Errorf("vmm: before_checkpoint CONNECT rejected: %q", ack)
	}
	var msg [8]byte
	binary.BigEndian.PutUint32(msg[:4], beforeCheckpointHookMsg)
	if _, err := conn.Write(msg[:]); err != nil {
		return fmt.Errorf("vmm: before_checkpoint send: %w", err)
	}
	var result [1]byte
	if _, err := io.ReadFull(conn, result[:]); err != nil {
		return fmt.Errorf("vmm: before_checkpoint ACK: %w", err)
	}
	resultValue := result[0]
	if resultValue == beforeCheckpointHookAckFailed {
		return fmt.Errorf("vmm: %w", ErrBeforeCheckpointFailed)
	}
	if resultValue != 0 {
		return fmt.Errorf("vmm: before_checkpoint rejected (ack=%d)", resultValue)
	}
	return nil
}

// guestMemoryStats asks guest-init for its /proc/meminfo summary just before
// a capture, so the capture log can say what the snapshot's non-zero content
// is made of. It is diagnostic: callers log the error and capture anyway, and
// a guest that predates guestmemproto answers with a single non-zero byte.
func (v *JailerVMM) guestMemoryStats(ctx context.Context, l Lease) (guestmemproto.Stats, error) {
	var stats guestmemproto.Stats
	if v == nil || v.chrootBase == "" || l.Instance == "" {
		return stats, fmt.Errorf("vmm: memory stats: invalid VMM or instance")
	}
	callCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(callCtx, "unix", v.vsockUDSSock(l.Instance))
	if err != nil {
		return stats, fmt.Errorf("vmm: memory stats dial: %w", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(callCtx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := callCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if _, err := fmt.Fprintf(conn, "CONNECT %d\n", resumeHookGuestPort); err != nil {
		return stats, fmt.Errorf("vmm: memory stats CONNECT: %w", err)
	}
	if ack, err := readConnectAck(conn); err != nil || ack != "OK" {
		return stats, fmt.Errorf("vmm: memory stats CONNECT reply %q: %w", ack, err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint32(msg[:4], guestmemproto.MessageType)
	if _, err := conn.Write(msg[:]); err != nil {
		return stats, fmt.Errorf("vmm: memory stats send: %w", err)
	}
	var hdr [5]byte
	if _, err := io.ReadFull(conn, hdr[:1]); err != nil {
		return stats, fmt.Errorf("vmm: memory stats ack: %w", err)
	}
	if hdr[0] != 0 {
		return stats, fmt.Errorf("vmm: memory stats unsupported by guest (ack=%d)", hdr[0])
	}
	if _, err := io.ReadFull(conn, hdr[1:]); err != nil {
		return stats, fmt.Errorf("vmm: memory stats length: %w", err)
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n == 0 || n > guestmemproto.MaxBodyBytes {
		return stats, fmt.Errorf("vmm: memory stats body length %d out of range", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(conn, body); err != nil {
		return stats, fmt.Errorf("vmm: memory stats body: %w", err)
	}
	if err := json.Unmarshal(body, &stats); err != nil {
		return stats, fmt.Errorf("vmm: memory stats decode: %w", err)
	}
	return stats, nil
}

// TriggerExtensionHook delivers one bounded lifecycle notification to the
// guest extension endpoint. Unlike TriggerResumeHook this is best-effort at
// its call sites: the method reports transport/protocol errors so callers can
// observe them, but an absent extension must not change VM behavior.
func (v *JailerVMM) TriggerExtensionHook(ctx context.Context, l Lease, phase string, metadata map[string]string) error {
	if v == nil {
		return fmt.Errorf("vmm: TriggerExtensionHook: nil receiver")
	}
	p := extension.Phase(phase)
	if !p.Valid() {
		return fmt.Errorf("vmm: TriggerExtensionHook: invalid phase %q", phase)
	}
	if l.Instance == "" {
		return fmt.Errorf("vmm: TriggerExtensionHook: empty instance")
	}
	if v.chrootBase == "" {
		return fmt.Errorf("vmm: TriggerExtensionHook: chrootBase not configured")
	}
	for key, value := range metadata {
		if strings.TrimSpace(key) == "" || len(key) > 128 || len(value) > 1024 {
			return fmt.Errorf("vmm: TriggerExtensionHook: metadata %q out of range", key)
		}
	}
	body, err := json.Marshal(struct {
		Phase    extension.Phase   `json:"phase"`
		Metadata map[string]string `json:"metadata,omitempty"`
	}{Phase: p, Metadata: metadata})
	if err != nil {
		return fmt.Errorf("vmm: marshal extension hook body: %w", err)
	}
	if len(body) == 0 || len(body) > extensionHookMaxBodyBytes {
		return fmt.Errorf("vmm: extension hook body %d bytes exceeds %d cap", len(body), extensionHookMaxBodyBytes)
	}
	callCtx, cancel := context.WithTimeout(ctx, extensionHookDialDeadline)
	defer cancel()
	sock := v.vsockUDSSock(l.Instance)
	var lastErr error
	for {
		if err := callCtx.Err(); err != nil {
			if lastErr != nil {
				return fmt.Errorf("vmm: extension hook dial vsock uds %s: %w", sock, lastErr)
			}
			return fmt.Errorf("vmm: extension hook dial vsock uds %s: %w", sock, err)
		}
		conn, dialErr := net.DialTimeout("unix", sock, 20*time.Millisecond)
		if dialErr != nil {
			lastErr = dialErr
		} else {
			_ = conn.SetDeadline(time.Now().Add(extensionHookDialDeadline))
			connectCmd := fmt.Sprintf("CONNECT %d\n", resumeHookGuestPort)
			if _, err = conn.Write([]byte(connectCmd)); err == nil {
				var connectAck string
				connectAck, err = readConnectAck(conn)
				if err == nil && connectAck == "OK" {
					msg := make([]byte, 8+len(body))
					binary.BigEndian.PutUint32(msg[:4], extensionHookMsgEvent)
					binary.BigEndian.PutUint32(msg[4:8], uint32(len(body)))
					copy(msg[8:], body)
					if _, err = conn.Write(msg); err == nil {
						ack := []byte{0}
						if _, err = io.ReadFull(conn, ack); err == nil {
							_ = conn.Close()
							switch ack[0] {
							case 0:
								return nil
							case extensionHookAckUnavailable:
								return fmt.Errorf("vmm: guest has no extension endpoint: %w", extension.ErrUnavailable)
							}
							return fmt.Errorf("vmm: extension hook rejected (ack=%d)", ack[0])
						}
					}
				}
			}
			lastErr = err
			_ = conn.Close()
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-callCtx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

// UpdateAppWorkloadCPULimit updates the main workload's guest cgroup for a
// multi-workload app. The host parent cgroup remains the aggregate app ceiling;
// this guest leaf update removes the old boot-time duplicate as a limiting
// factor when the app ceiling is raised.
func (v *JailerVMM) UpdateAppWorkloadCPULimit(ctx context.Context, l Lease, cpuMillicores int) error {
	if v == nil || l.Instance == "" || v.chrootBase == "" {
		return fmt.Errorf("vmm: update guest app CPU limit: invalid VMM or instance")
	}
	if !api.ValidAppCPUCeilingMillicores(l.Plan, cpuMillicores) {
		return fmt.Errorf("vmm: update guest app CPU limit: invalid cpu_millicores %d", cpuMillicores)
	}
	body, err := json.Marshal(runtimepolicyproto.AppCPULimitUpdate{CPUMillicores: cpuMillicores})
	if err != nil {
		return fmt.Errorf("vmm: marshal app CPU policy: %w", err)
	}
	if len(body) == 0 || len(body) > appCPULimitHookMaxBodyBytes {
		return fmt.Errorf("vmm: app CPU policy body %d bytes exceeds %d", len(body), appCPULimitHookMaxBodyBytes)
	}
	callCtx, cancel := context.WithTimeout(ctx, resumeHookDialDeadline)
	defer cancel()
	sock := v.vsockUDSSock(l.Instance)
	var lastErr error
	for {
		if err := callCtx.Err(); err != nil {
			if lastErr != nil {
				return fmt.Errorf("vmm: app CPU policy dial vsock uds %s: %w", sock, lastErr)
			}
			return fmt.Errorf("vmm: app CPU policy dial vsock uds %s: %w", sock, err)
		}
		conn, dialErr := net.DialTimeout("unix", sock, 20*time.Millisecond)
		if dialErr != nil {
			lastErr = dialErr
		} else {
			stopClose := context.AfterFunc(callCtx, func() { _ = conn.Close() })
			_ = conn.SetDeadline(time.Now().Add(resumeHookDialDeadline))
			connectCmd := fmt.Sprintf("CONNECT %d\n", resumeHookGuestPort)
			if _, err = conn.Write([]byte(connectCmd)); err == nil {
				var connectAck string
				connectAck, err = readConnectAck(conn)
				if err == nil && connectAck == "OK" {
					msg := make([]byte, 8+len(body))
					binary.BigEndian.PutUint32(msg[:4], appCPULimitHookMsgType)
					binary.BigEndian.PutUint32(msg[4:8], uint32(len(body)))
					copy(msg[8:], body)
					err = writeVMMControlFrame(conn, msg)
					if err == nil {
						ack := []byte{0}
						_, err = io.ReadFull(conn, ack)
						if err == nil {
							stopClose()
							_ = conn.Close()
							if ack[0] == 0 {
								return nil
							}
							return fmt.Errorf("vmm: guest rejected app CPU policy (ack=%d)", ack[0])
						}
					}
				}
			}
			lastErr = err
			stopClose()
			_ = conn.Close()
		}
		timer := time.NewTimer(resumeHookDialStep)
		select {
		case <-callCtx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func writeVMMControlFrame(w io.Writer, payload []byte) error {
	for len(payload) > 0 {
		n, err := w.Write(payload)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrUnexpectedEOF
		}
		payload = payload[n:]
	}
	return nil
}

// SendStatelessAdvisory is the host-side receiver for one batch
// guest-init stateless_advisory_linux.go shipped over AF_VSOCK
// DGRAM (port 1025, msg_type 2). The wire receiver goroutine in
// cmd/vmmd (issue #301 follow-up, ADR-047) dials this seam after
// parsing the framed DGRAM payload.
//
// ADR-035: best-effort. The wire shape is parsed in-memory; on
// parse failure we log Warn and return nil (the advisory is
// observation, not source of truth). On forward failure the
// Manager's AdvisoryForwarder (pkg/vmmdgrpc.AdvisoryClient) handles
// the drop per its own retry policy.
//
// Wave 0 PR-C scope: this method is a thin pass-through — the
// vsock DGRAM listener and the apid.sock gRPC client are
// independent seams. Wave 1 follow-up if telemetry shows the
// vsock→gRPC path benefits from batching: lift the listener into
// the VMM so the call from cmd/vmmd becomes a single in-process
// channel read.
func (v *JailerVMM) SendStatelessAdvisory(ctx context.Context, l Lease, appID string, batch []AdvisoryEvent) error {
	if v == nil {
		return fmt.Errorf("vmm: SendStatelessAdvisory: nil receiver")
	}
	if l.Instance == "" {
		return fmt.Errorf("vmm: SendStatelessAdvisory: empty instance")
	}
	if appID == "" {
		// Defensive: the wire receiver should have validated this
		// before calling, but a missing app_id is a programming
		// error rather than an advisory to ship.
		return fmt.Errorf("vmm: SendStatelessAdvisory: empty app_id")
	}
	if len(batch) == 0 {
		// No-op; matches Manager.ForwardStatelessAdvisory. A fanotify
		// storm that drains to zero events within the dedupe window
		// should not pollute the audit table.
		return nil
	}
	// The actual forward to apid lives on the Manager (which owns
	// the AdvisoryForwarder seam). Wire receivers call
	// Manager.ForwardStatelessAdvisory directly; this VMM-level
	// method exists only to satisfy the VMM interface so a future
	// call from inside Boot/Restore can hand a batch straight to
	// the audit row without going through Manager — see ADR-047
	// "Wave 1 follow-up" for the planned lift.
	_ = ctx // future: pass to the manager forwarder
	return nil
}

// Snapshot pauses the running VM, writes a full snapshot to
// spec's durable paths, and destroys the VM (spec §4.4).
//
// #96 / ADR-025 axis 2 — when spec.StorageKey is set, the produced mem
// blob is Put under it via the configured StorageBackend AFTER the
// successful moveOut. The local driver maps "snap/<depID>/mem" to the
// canonical /srv/fc/snap path so the Put is effectively a no-op bytewise
// move; a remote driver streams the bytes to the shared registry. A
// storage-key publication is authoritative for multi-box deployments, so a
// remote Put failure fails the snapshot instead of allowing imaged to record
// an unusable snapshot row.
//
// Issue #470 / PR #470-FU-A: Snapshot is now a thin wrapper around
// SnapshotKeepAlive + v.Kill. The pause + /snapshot/create + mem/vmstate
// publish logic lives in SnapshotKeepAlive so the warm-tier capture
// (Manager.WarmSnapshot → vmm.WarmSnapshot → vmmdgrpc.WarmSnapshot)
// can reuse it without a Kill at the end. The engine's
// captureWarmSnapshotLocked fires the warm path FIRST (RUNNING instance,
// runner is alive), then Snapshot fires the init-tier capture with
// the trailing Kill (the legacy park step).
func (v *JailerVMM) Snapshot(ctx context.Context, l Lease, spec SnapshotSpec) (SnapshotInfo, error) {
	info, err := v.SnapshotKeepAlive(ctx, l, spec)
	if err != nil {
		return SnapshotInfo{}, err
	}
	// Snapshot semantics: the VM is destroyed after a successful snapshot.
	_ = v.Kill(ctx, l)
	return info, nil
}

// SnapshotKeepAlive (issue #470 / PR #470-FU-A) is the warm-tier
// twin of Snapshot. Pauses the VM, hits /snapshot/create, streams the
// mem and vmstate blobs through the configured StorageBackend, and
// returns WITHOUT the trailing Kill. Caller is responsible for the
// subsequent Resume (VMM.ResumeVM) and for keeping the live Instance
// entry intact.
//
// The pause / create / publish sequence is lifted from the pre-PR-A
// Snapshot so the legacy wire shape and local storage behaviour stay
// identical. The shared-storage branch now fails closed when a keyed
// publication cannot complete, which prevents a multi-box database row
// from pointing at a missing restore blob. The split keeps both init-tier
// and warm-tier captures on one implementation.
//
// Error mapping mirrors Snapshot: pause / create / moveOut / open /
// put failures are wrapped with the firecracker-side status so the
// gRPC handler can lift them into a stable *api.Problem (Internal
// for the vmmd side, distinct from the engine's Destroy-the-VM
// failure handler in pkg/sched.engine.captureWarmSnapshotLocked).
func (v *JailerVMM) SnapshotKeepAlive(ctx context.Context, l Lease, spec SnapshotSpec) (info SnapshotInfo, retErr error) {
	if v.nativeRecovery != nil {
		// This legacy path creates memory/state files before drive export.
		// Native capture requires its original output/publication session;
		// refuse before hooks, pause, file creation or failed-capture deletion.
		// Ordinary protocol-1 park and warm captures may instead run the
		// native producer (ADR 20261022184951); migration and admitted
		// protocol-2 captures keep this refusal.
		if v.nativeRuntimeCaptureEnabled() && spec.nativeRuntime != nil && spec.admittedParent.Binding.ProtocolVersion == 0 &&
			spec.admittedGrant == nil && spec.functionMigration == nil && spec.functionMigrationGrant == nil && spec.Storage == nil {
			return v.captureNativeRuntimeSnapshot(ctx, l, spec)
		}
		return SnapshotInfo{}, fmt.Errorf("native recovery: snapshot publication producer is unavailable: %w", state.ErrConflict)
	}
	capture, err := v.beginNativeSnapshot(ctx, l, spec)
	if err != nil {
		return SnapshotInfo{}, err
	}
	if capture != nil {
		ctx = capture.ctx //nolint:contextcheck // beginNativeSnapshot derives this cancellable flight context from the incoming ctx.
		defer capture.finish()
	}
	defer func() {
		if retErr != nil {
			info = SnapshotInfo{}
			v.cleanupFailedSnapshotCapture(ctx, spec)
			return
		}
		// The captured drive holds this instance's pre-boot files.
		v.preBoot.captured(l.Instance, spec.StorageKey)
	}()
	// Notify an optional in-guest extension before Firecracker is paused so it
	// can flush state that belongs in the snapshot. Hook delivery is strictly
	// best-effort: snapshot correctness and error semantics do not depend on
	// an extension being installed or reachable.
	timer := newCaptureTimer(nil)
	if err := v.TriggerExtensionHook(ctx, l, string(extension.PhasePreSnapshot), nil); err != nil {
		slog.Default().Debug("vmm: pre-snapshot extension hook unavailable", "instance", l.Instance, "err", err)
	}
	if spec.BeforeCheckpoint {
		if spec.ResumeBeforePublish {
			return SnapshotInfo{}, fmt.Errorf("vmm: before_checkpoint cannot run on a resumed snapshot")
		}
		if err := v.TriggerBeforeCheckpoint(ctx, l); err != nil {
			return SnapshotInfo{}, err
		}
	}
	// Read after the app's before_checkpoint hook, which may free memory.
	guestMem, guestMemErr := v.guestMemoryStats(ctx, l)
	timer.mark("hooks")
	root := v.chrootRoot(l.Instance)
	if err := v.apiPatch(ctx, l.Instance, "/vm", map[string]any{"state": "Paused"}); err != nil {
		return SnapshotInfo{}, fmt.Errorf("vmm: pause: %w", err)
	}
	timer.mark("pause")
	if spec.diskOnly {
		return v.captureDrive(ctx, l, spec, root, timer)
	}
	restoreSnapshotLimit, snapshotErr := v.widenSnapshotFence(l)
	if snapshotErr != nil {
		return SnapshotInfo{}, snapshotErr
	}
	timer.mark("fence")
	defer func() {
		if restoreErr := restoreSnapshotLimit(); restoreErr != nil {
			restoreErr = fmt.Errorf("vmm: snapshot memory fence cleanup: %w", restoreErr)
			if retErr == nil {
				retErr = restoreErr
			} else {
				retErr = errors.Join(retErr, restoreErr)
			}
		}
	}()
	const memName, stateName = "mem", "vmstate"
	if capture != nil {
		// Release Firecracker's tmpfs outputs before restoring the ordinary
		// memory fence, including partial snapshot/create and upload failures.
		defer func() {
			if err := removeNativeSnapshotOutputs(root); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("vmm: remove native snapshot outputs: %w", err))
			}
		}()
	}
	// A sandbox session loaded with dirty tracking captures a Diff merged
	// over its parent image (ADR-20261122132055). Any capture resets the
	// dirty bitmap, so the image this one produces becomes the next parent;
	// a capture that fails after /snapshot/create leaves no valid parent.
	diffParent, parentErr := v.sandboxDiffParent(l.Instance, root, capture != nil)
	if parentErr != nil {
		slog.Default().Warn("vmm: diff capture parent unavailable; taking a full capture", "instance", l.Instance, "err", parentErr)
	}
	parentRecorded := false
	defer func() {
		if diffParent != nil {
			_ = diffParent.Close()
		}
		if !parentRecorded {
			v.sandboxDiff.captured(l.Instance, nil)
		}
	}()
	memSrc := filepath.Join(root, memName)
	// diffBytes is a merged Diff capture's dirty bytes, -1 for a Full one.
	diffBytes := int64(-1)
	snapshotType := "Full"
	if diffParent != nil {
		snapshotType = "Diff"
	}
	create := map[string]any{
		"snapshot_type": snapshotType,
		"snapshot_path": stateName,
		"mem_file_path": memName,
	}
	if err := v.apiPut(ctx, l.Instance, "/snapshot/create", create); err != nil {
		// Keep the Firecracker response in the vmmd journal. The gRPC
		// boundary intentionally reduces this to an Internal problem, but
		// the response body is the only useful explanation for a snapshot
		// rejection on a bare-metal node.
		slog.Default().Error("vmm: create snapshot failed", "instance", l.Instance, "snapshot_type", snapshotType, "err", err)
		return SnapshotInfo{}, fmt.Errorf("vmm: create snapshot: %w", err)
	}
	timer.mark("create")
	if diffParent != nil {
		merged, mergedDiff, mergeErr := v.mergeDiffCapture(ctx, l, diffParent, memSrc)
		if mergeErr != nil {
			// The guest is still paused: a Full capture of it matches the
			// drive frozen below exactly, whatever the bitmap holds.
			slog.Default().Warn("vmm: diff capture merge failed; taking a full capture", "instance", l.Instance, "err", mergeErr)
			create["snapshot_type"] = "Full"
			_ = os.Remove(memSrc)
			_ = os.Remove(filepath.Join(root, stateName))
			if err := v.apiPut(ctx, l.Instance, "/snapshot/create", create); err != nil {
				slog.Default().Error("vmm: create snapshot failed", "instance", l.Instance, "snapshot_type", "Full", "err", err)
				return SnapshotInfo{}, fmt.Errorf("vmm: create snapshot after failed diff merge: %w", err)
			}
		} else {
			memSrc = merged
			diffBytes = mergedDiff
			defer func() { _ = os.Remove(merged) }()
		}
		timer.mark("merge_diff")
	}
	// Firecracker memory and vmstate reference the exact block contents of
	// drive1 at this pause boundary. Freeze that private writable ext4 before
	// the guest resumes; restoring against the deployment's pristine layer can
	// otherwise surface filesystem corruption (for example EBADMSG while
	// reading a CA bundle) after the first scaled/restored instance.
	// spec.Storage (ADR-733 sealed captures) replaces the shared backend
	// for this capture's objects and disables every local-path shortcut,
	// so nothing is published or measured outside it.
	store := v.storage
	if spec.Storage != nil {
		store = spec.Storage
	}
	publishedPath := func(key, fallback string) string {
		if spec.Storage != nil {
			return fallback
		}
		return v.publishedLocalPath(key, fallback)
	}
	driveKey := state.SnapshotDriveKey(state.Snapshot{StorageKey: spec.StorageKey})
	var frozenDrivePath string
	var driveBytes, driveWritten int64
	if driveKey != "" {
		if store == nil {
			return SnapshotInfo{}, errors.New("vmm: snapshot private drive requires storage backend")
		}
		var freezeErr error
		frozenDrivePath, driveBytes, driveWritten, freezeErr = v.freezeSnapshotDrive(root, l.Instance)
		if freezeErr != nil {
			return SnapshotInfo{}, fmt.Errorf("vmm: freeze snapshot private drive: %w", freezeErr)
		}
		defer func() {
			if err := os.Remove(frozenDrivePath); capture != nil && err != nil && !os.IsNotExist(err) {
				retErr = errors.Join(retErr, fmt.Errorf("vmm: remove frozen snapshot drive: %w", err))
			}
		}()
	}
	if capture != nil {
		return v.publishNativeSnapshot(l, spec, root, frozenDrivePath, capture)
	}
	timer.mark("freeze_drive")
	if spec.whilePaused != nil {
		// The guest is still paused: what the hook copies matches the
		// snapshot's memory exactly (a fork's volume, ADR-20261122132055 §3).
		if err := spec.whilePaused(); err != nil {
			return SnapshotInfo{}, fmt.Errorf("vmm: while paused: %w", err)
		}
	}
	if spec.ResumeBeforePublish {
		// The snapshot files are complete once Firecracker returns from
		// /snapshot/create. Shared OCI publication may take seconds and
		// does not require the guest to remain paused.
		if err := v.ResumeVM(ctx, l); err != nil {
			return SnapshotInfo{}, fmt.Errorf("vmm: resume before snapshot publish: %w", err)
		}
		timer.mark("resume")
	}

	// #96 / ADR-025 axis 2 — after slice 3 the mem destination is
	// vmmd-allocated. Firecracker dumps the paused mem at <chroot>/mem;
	// moveOut copies it into a tmp and we stream that into the
	// configured StorageBackend at the StorageKey.
	//
	// #121 / ADR-025 axis 2 slice 4 — vmstate parallels mem. When
	// VMStateStorageKey is non-empty the configured StorageBackend is
	// authoritative and we stream the vmstate bytes straight from the
	// chroot-resident file (no moveOut, no host-path allocation).
	// When the key is empty we keep the legacy moveOut(spec.VMStatePath)
	// behaviour byte-for-bit so single-box / default-local is unaffected. A
	// keyed publication is required to succeed; otherwise a subsequent
	// cross-box wake could observe a database row whose restore blob is absent
	// from the shared backend.
	// A local backend already owns the canonical destination on the same
	// filesystem as the jail. Publish the Firecracker-produced mem file by
	// rename instead of copying it through a private /tmp and then copying it
	// back into storage. This matters for 1 GiB+ snapshots and also avoids a
	// systemd PrivateTmp namespace making the intermediate file invisible to
	// operators. Remote backends keep the streaming temp-file path below.
	var memTmpPath string
	var memPublishedPath string
	var memBytes int64
	memContent := int64(-1)
	memPublishedLocally := false
	// In OCI mode, never rename into a cache path returned by LocalPath:
	// the cache is only a read-through copy and must not become the sole
	// publication of a new snapshot. Force the StorageBackend.Put path so
	// the shared registry receives the blob. Explicit local-prefix routing
	// still remains functional because Put dispatches the key normally.
	if spec.StorageKey != "" && spec.Storage == nil && v.storage != nil && !storage.IsRemoteBackendKind(os.Getenv("FAAS_STORAGE_BACKEND")) {
		if resolver, ok := v.storage.(storage.LocalPathResolver); ok {
			if localPath, pathOK, pathErr := resolver.LocalPath(spec.StorageKey); pathErr != nil {
				return SnapshotInfo{}, fmt.Errorf("vmm: resolve snapshot mem path: %w", pathErr)
			} else if pathOK {
				if prepErr := prepareLocalSnapshotPath(spec.StorageKey, localPath); prepErr != nil {
					return SnapshotInfo{}, fmt.Errorf("vmm: prepare local snapshot path: %w", prepErr)
				}
				var moveErr error
				memBytes, memContent, moveErr = publishLocalSnapshotMemory(ctx, memSrc, localPath, syncLocalSnapshotMemory)
				if moveErr != nil {
					return SnapshotInfo{}, fmt.Errorf("vmm: publish local snapshot mem: %w", moveErr)
				}
				memPublishedLocally = true
				memPublishedPath = localPath
			}
		}
	}

	if !memPublishedLocally {
		memTmp, tmpErr := os.CreateTemp("", snapshotTempPattern(l.Instance, ".mem"))
		if tmpErr != nil {
			return SnapshotInfo{}, fmt.Errorf("vmm: alloc snapshot mem tmp: %w", tmpErr)
		}
		memTmpPath = memTmp.Name()
		_ = memTmp.Close()
		defer func() { _ = os.Remove(memTmpPath) }()

		memBytes, memContent, err = moveOutSparse(ctx, memSrc, memTmpPath)
		if err != nil {
			return SnapshotInfo{}, fmt.Errorf("vmm: export mem: %w", err)
		}
	}
	timer.mark("export_mem")
	if v.sandboxDiff.tracking(l.Instance) {
		exported := memTmpPath
		if memPublishedLocally {
			exported = memPublishedPath
		}
		v.sandboxDiff.captured(l.Instance, openDiffParent(exported))
		parentRecorded = true
	}
	// Vmstate publication branches on VMStateStorageKey exactly like mem
	// does on StorageKey. Same predicate shape (key + non-nil storage);
	// the value selector is the new field's emptiness, not storage nil,
	// so default-local still wires a LocalStorageBackend and routes
	// vmstate through the legacy path because the key is empty.
	var stateBytes int64
	vmstateSrcInChroot := filepath.Join(root, stateName)
	if spec.VMStateStorageKey != "" && store != nil {
		// nolint:forbidigo // vmstateSrcInChroot is the chroot-resident
		// tmp Firecracker just wrote; not a customer-supplied location,
		// so the openCustomerFile guard does not apply.
		f, oerr := os.Open(vmstateSrcInChroot)
		if oerr != nil {
			return SnapshotInfo{}, fmt.Errorf("vmm: open snapshot vmstate for publish: %w", oerr)
		} else {
			if perr := store.Put(ctx, spec.VMStateStorageKey, f); perr != nil {
				_ = f.Close()
				return SnapshotInfo{}, fmt.Errorf("vmm: publish snapshot vmstate: %w", perr)
			}
			_ = f.Close()
		}
		// stateBytes still needs the chroot file size for telemetry;
		// the bytes were published via storage rather than copied to a
		// host path, so we stat the chroot-resident original.
		if fi, serr := os.Stat(vmstateSrcInChroot); serr == nil {
			stateBytes = fi.Size()
		}
	} else {
		// Legacy host-path branch (default-local / single-box):
		// moveOut from chroot to the caller-supplied VMStatePath.
		stateBytes, err = moveOut(vmstateSrcInChroot, spec.VMStatePath)
		if err != nil {
			return SnapshotInfo{}, fmt.Errorf("vmm: export vmstate: %w", err)
		}
	}
	timer.mark("publish_vmstate")

	if spec.StorageKey != "" && store != nil && !memPublishedLocally {
		// nolint:forbidigo // memTmpPath is a vmmd-allocated tmp under
		// os.TempDir(); not a customer-supplied location, so the
		// openCustomerFile guard does not apply.
		f, oerr := os.Open(memTmpPath)
		if oerr != nil {
			return SnapshotInfo{}, fmt.Errorf("vmm: open snapshot mem for publish: %w", oerr)
		} else {
			var mem io.Reader = f
			if base := v.memDeltaBaseFor(spec, diffBytes, memBytes); base != "" {
				mem = storage.WithMemoryDeltaBase(f, base)
				if spec.memDeltaUsed != nil {
					*spec.memDeltaUsed = base
				}
			}
			if perr := store.Put(ctx, spec.StorageKey, mem); perr != nil {
				_ = f.Close()
				return SnapshotInfo{}, fmt.Errorf("vmm: publish snapshot mem: %w", perr)
			}
			_ = f.Close()
		}
	}
	timer.mark("publish_mem")

	if driveKey != "" {
		if err := v.publishFrozenDrive(ctx, store, l.Instance, driveKey, frozenDrivePath); err != nil {
			return SnapshotInfo{}, err
		}
	}
	timer.mark("publish_drive")

	// Logical snapshot lengths are required for Firecracker compatibility,
	// but they are not the disk footprint of a sparse memory image. Resolve
	// the just-published local/cache files and record their allocated blocks.
	// A backend without a local representation falls back to logical bytes,
	// which is conservative and keeps mixed-version rollouts truthful.
	if memPublishedPath == "" {
		memPublishedPath = publishedPath(spec.StorageKey, memTmpPath)
	}
	statePublishedPath := spec.VMStatePath
	if spec.VMStateStorageKey != "" {
		statePublishedPath = publishedPath(spec.VMStateStorageKey, vmstateSrcInChroot)
	}
	storedBytes := allocatedBytesOrLogical(memPublishedPath, memBytes) +
		allocatedBytesOrLogical(statePublishedPath, stateBytes)
	if driveKey != "" {
		storedBytes += snapshotDriveStoredBytes(driveWritten, publishedPath(driveKey, frozenDrivePath), driveBytes)
	}
	timer.mark("measure")
	logSnapshotMemory(l.Instance, memBytes, memContent, storedBytes, guestMem, guestMemErr)
	logSnapshotCaptureTiming(l.Instance, spec.StorageKey, spec.ResumeBeforePublish, memBytes, driveWritten, timer)

	// SnapshotKeepAlive purposely does NOT Kill the VM — the
	// warm-tier capture keeps the VM paused until the engine's
	// pre-existing snapshotAndPark (init-tier capture) finishes
	// and the legacy Snapshot() wrapper releases the chroot. The
	// responsible caller (Manager.WarmSnapshot → vmm.WarmSnapshot
	// → vmmdgrpc.WarmSnapshot) MUST fire ResumeVM on success.
	return SnapshotInfo{MemBytes: memBytes, VMStateBytes: stateBytes, StoredBytes: storedBytes}, nil
}

// publishFrozenDrive stores a drive freezeSnapshotDrive cloned under key.
func (v *JailerVMM) publishFrozenDrive(ctx context.Context, store storage.StorageBackend, instance, key, path string) error {
	// nolint:forbidigo // path is a vmmd-created immutable clone.
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("vmm: open snapshot private drive for publish: %w", err)
	}
	if err := store.Put(ctx, key, storage.WithDriveDeltaBase(f, v.driveBaseKey(instance))); err != nil {
		_ = f.Close()
		return fmt.Errorf("vmm: publish snapshot private drive: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("vmm: close snapshot private drive: %w", err)
	}
	return nil
}

// captureDrive publishes the paused VM's private drive alone
// (ADR-20261224185300): Firecracker writes no snapshot, so the capture costs
// the drive's reflink and upload, whatever the guest's memory size. The
// caller synced the guest first; writes after that are lost, as in a power
// cut, and ext4 replays its journal at the next boot.
func (v *JailerVMM) captureDrive(ctx context.Context, l Lease, spec SnapshotSpec, root string, timer *captureTimer) (SnapshotInfo, error) {
	store := v.storage
	if spec.Storage != nil {
		store = spec.Storage
	}
	key := state.SnapshotDriveKey(state.Snapshot{StorageKey: spec.StorageKey})
	if key == "" || store == nil {
		return SnapshotInfo{}, errors.New("vmm: a disk-only capture needs a v2 capture key and a storage backend")
	}
	path, size, written, err := v.freezeSnapshotDrive(root, l.Instance)
	if err != nil {
		return SnapshotInfo{}, fmt.Errorf("vmm: freeze snapshot private drive: %w", err)
	}
	defer func() { _ = os.Remove(path) }()
	timer.mark("freeze_drive")
	if err := v.publishFrozenDrive(ctx, store, l.Instance, key, path); err != nil {
		return SnapshotInfo{}, err
	}
	timer.mark("publish_drive")
	logSnapshotCaptureTiming(l.Instance, spec.StorageKey, false, 0, written, timer)
	return SnapshotInfo{StoredBytes: snapshotDriveStoredBytes(written, path, size)}, nil
}

// freezeSnapshotDrive creates an immutable copy of the private drive backing
// the paused VM. Production stages writable drives as reflink clones and bind
// mounts them into the tmpfs jail; cloning the backing source is therefore an
// O(1) snapshot on XFS/Btrfs. The portable copy fallback is used only when the
// host filesystem lacks reflink support.
//
// written is the bytes of the drive that do not share blocks with any other
// file, measured before the clone: for a drive cloned from its app layer, the
// blocks the guest wrote. It is -1 when the filesystem cannot tell (ADR-633).
func (v *JailerVMM) freezeSnapshotDrive(root, instance string) (path string, size, written int64, err error) {
	if v.nativeRecovery != nil {
		return "", 0, -1, errors.New("native recovery: snapshot drive export has no durable producer authority")
	}
	mountpoint := filepath.Join(root, layerImageName)
	source := mountpoint
	v.mu.Lock()
	for i := len(v.bindMounts[instance]) - 1; i >= 0; i-- {
		mount := v.bindMounts[instance][i]
		if mount.mountpoint == mountpoint {
			source = mount.source
			break
		}
	}
	v.mu.Unlock()

	// Firecracker has stopped issuing writes at this point. Flush the host's
	// dirty pages before reflinking so the clone is also durable if the node
	// fails while the snapshot is being published.
	start := time.Now()
	var syncMS, exclusiveMS int64
	var reflinked bool
	defer func() {
		if err == nil {
			slog.Default().Info("vmm: freeze drive timing", "instance", instance, "sync_ms", syncMS,
				"exclusive_ms", exclusiveMS, "clone_ms", time.Since(start).Milliseconds()-syncMS-exclusiveMS, "reflink", reflinked)
		}
	}()
	sourceFile, err := os.Open(source)
	if err != nil {
		return "", 0, -1, err
	}
	if err := sourceFile.Sync(); err != nil {
		_ = sourceFile.Close()
		return "", 0, -1, err
	}
	if err := sourceFile.Close(); err != nil {
		return "", 0, -1, err
	}
	syncMS = time.Since(start).Milliseconds()

	written = -1
	if exclusive, ok := storage.ExclusiveBytes(source); ok {
		written = exclusive
	}
	exclusiveMS = time.Since(start).Milliseconds() - syncMS
	clone, cloned, err := reflinkCloneTemp(source, instance)
	if err != nil {
		return "", 0, -1, err
	}
	reflinked = cloned
	if cloned {
		path = clone
	} else {
		out, createErr := os.CreateTemp(filepath.Dir(source), ".faas-snapshot-drive-*.ext4")
		if createErr != nil {
			return "", 0, -1, createErr
		}
		path = out.Name()
		if closeErr := out.Close(); closeErr != nil {
			_ = os.Remove(path)
			return "", 0, -1, closeErr
		}
		if copyErr := copyFile(source, path); copyErr != nil {
			_ = os.Remove(path)
			return "", 0, -1, copyErr
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		_ = os.Remove(path)
		return "", 0, -1, err
	}
	return path, info.Size(), written, nil
}

// publishedLocalPath returns the backend's local representation of key after a
// successful Put. OCI production wraps the remote backend in LocalCacheBackend,
// so this resolves the sparse cache file; pure remote backends use fallback.
func (v *JailerVMM) publishedLocalPath(key, fallback string) string {
	if key == "" || v.storage == nil {
		return fallback
	}
	resolver, ok := v.storage.(storage.LocalPathResolver)
	if !ok {
		return fallback
	}
	path, local, err := resolver.LocalPath(key)
	if err != nil || !local {
		return fallback
	}
	return path
}

// snapshotDriveStoredBytes is a published private drive's share of a
// snapshot's footprint. The drive shares its unchanged blocks with the app
// layer, which is accounted under the layer, so the snapshot adds only what
// the guest wrote (ADR-633). Without that measurement (written < 0) it falls
// back to the published copy's allocated blocks.
func snapshotDriveStoredBytes(written int64, publishedPath string, logical int64) int64 {
	if written >= 0 {
		return written
	}
	return allocatedBytesOrLogical(publishedPath, logical)
}

// allocatedBytesOrLogical reads POSIX st_blocks (512-byte units). It falls
// back to the logical length when the path cannot be inspected so telemetry
// never understates an unknown backend during a rolling deployment.
func allocatedBytesOrLogical(path string, logical int64) int64 {
	if path == "" {
		return logical
	}
	fi, err := os.Stat(path)
	if err != nil {
		return logical
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Blocks < 0 {
		return logical
	}
	return st.Blocks * 512
}

// prepareLocalSnapshotPath gives the unprivileged imaged GC group ownership
// and write permission on directories created by root-owned vmmd. The snapshot
// root's group is the deployment-defined shared group (faas in production), so
// this avoids hard-coding a host GID and remains hermetic in tests. Every
// directory is chowned here, so none needs setgid, which vmmd's unit refuses
// (RestrictSUIDSGID).
func prepareLocalSnapshotPath(storageKey, localPath string) error {
	parts := strings.Split(storageKey, "/")
	if len(parts) < 3 || parts[0] != "snap" {
		return nil
	}
	root := filepath.Clean(localPath)
	for range parts[1:] {
		root = filepath.Dir(root)
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return err
	}
	stat, ok := rootInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("snapshot root %q has unsupported stat metadata", root)
	}
	dir := root
	for _, part := range parts[1 : len(parts)-1] {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0o770); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := os.Chown(dir, -1, int(stat.Gid)); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o770); err != nil {
			return err
		}
	}
	return nil
}

// ResumeVM (issue #470 / PR #470-FU-A) is the host-side resume
// half of the warm snapshot. PATCH /vm {"state":"Resumed"} on the
// live Firecracker socket so the paused VM continues executing.
//
// Firecracker returns 409 Conflict if the VM is already Running
// (we treat this as a soft pass-through so a redundant resume after
// the runner's framework_ready DGRAM raced a kill is observable
// but not fatal). Any other 4xx/5xx is wrapped as a hard error and
// bubbled up to the engine's failure path: vmm.Destroy + skip the
// init-tier capture. The CID-to-lease join and the live Instance
// entry are NOT touched here — that contract lives on
// Manager.WarmSnapshot / Manager.Park, not on the host VMM.
//
// The 409 status is matched via the typed fcAPIError surfaced by
// apiCallWithClient (NOT a substring on err.Error()) so a future
// Firecracker "Conflict: chassis is locked" 409 with similar
// wording doesn't get silently swallowed as success.
func (v *JailerVMM) ResumeVM(ctx context.Context, l Lease) error {
	if v == nil {
		return fmt.Errorf("vmm: ResumeVM: nil receiver")
	}
	if l.Instance == "" {
		return fmt.Errorf("vmm: ResumeVM: empty instance")
	}
	// PATCH /vm {"state":"Resumed"} — the Firecracker API mirror of
	// /vm {"state":"Paused"} that SnapshotKeepAlive fired moments
	// ago. The retry loop in apiCallWithClient swallows transient
	// socket races (the FC API socket is created by firecracker
	// itself a few ms after startJailer returns; the same race
	// applies on a long-paused VM that just got hit by /snapshot/
	// create — the socket is fine, but defensive retries are
	// cheap).
	_, err := v.resumeVMObserved(ctx, l)
	if err == nil {
		return nil
	}
	// 409 Conflict on a no-op state transition (VM already Running)
	// is observable but not fatal — treat as success so a redundant
	// WarmSnapshot (engine retried after a transient vmmd restart)
	// doesn't surface as a hard error. Any other status / fault is
	// a real failure and bubbles up.
	var apiErr *fcAPIError
	if errors.As(err, &apiErr) && apiErr.statusCode == http.StatusConflict {
		v.observeInstancePause(l.Instance, false)
		return nil
	}
	return fmt.Errorf("vmm: resume: %w", err)
}

// Kill stops the jailer process (if any) and removes the chroot. Idempotent.
// SIGKILL'd instances don't get an artifact export — that's Builderd's path
// (use DestroyWithExport).
func (v *JailerVMM) Kill(ctx context.Context, l Lease) (err error) {
	if err := v.cancelSnapshotRestoreLoad(l); err != nil {
		return err
	}
	// Failed retirement retains sealed sources alongside all other ownership.
	defer func() {
		if err == nil {
			err = v.releaseRuntimeSources(l.Instance)
		}
		if err == nil {
			v.removeConsoleFile(l.Instance)
		}
	}()
	if v.nativeRecovery != nil {
		return v.killNative(ctx, l)
	}
	v.cancelNativeSnapshot(l.Instance)
	v.cancelStartupCPUBoostTail(l.Instance)
	v.mu.Lock()
	cmd := v.proc[l.Instance]
	rec := v.recs[l.Instance]
	if rec != nil {
		rec.stopping = true
	}
	v.mu.Unlock()
	if rec != nil {
		if cmd == nil {
			cmd = rec.cmd
		}
		l.IsBuilder = l.IsBuilder || rec.isBuilder
	}
	if err := killAndConfirmExit(cmd, recordDone(rec), v.destroyWait); err != nil {
		// Keep the record and every resource until the watchdog proves exit.
		return fmt.Errorf("vmm: kill %s: %w", l.Instance, err)
	}
	if rec != nil {
		v.mu.Lock()
		waitErr := rec.waitErr
		v.mu.Unlock()
		if waitErr != nil {
			return fmt.Errorf("vmm: process exit unconfirmed for %s: %w", l.Instance, waitErr)
		}
	}
	// The guest has exited; let a file console's tailer copy its last
	// output into the ring before the ring closes (audit 2026-10-31 A7).
	v.awaitConsoleDrain(l.Instance, rec)
	// Builder output is build-log evidence owned by builderd, not app logs.
	v.retireRing(l.Instance, !l.IsBuilder)
	v.closeGuestVsockListeners(l.Instance)
	v.preBoot.forget(l.Instance)
	v.sandboxDiff.forget(l.Instance)
	v.closeClient(l.Instance)
	if err := v.checkOwnedJail(l.Instance); err != nil {
		return err
	}
	// The drive handoff pins each drive through the jail root, so its handles
	// sit on the image binds and keep them busy. The process has exited; close
	// them before unmounting, or every bind is "target is busy" until this
	// vmmd exits (2026-11-03).
	if err := v.releaseRuntimeDriveHandoff(l.Instance); err != nil {
		return fmt.Errorf("vmm: release runtime drive handoff: %w", err)
	}
	if err := v.unmountBindMounts(l.Instance); err != nil {
		return err
	}
	v.setDriveBaseKey(l.Instance, "")
	v.handBackBuildKitSeed(l.Instance)
	if err := v.removeOwnedJail(l.Instance); err != nil {
		return fmt.Errorf("vmm: remove chroot: %w", err)
	}
	if err := v.sweepMaterialised(l.Instance); err != nil {
		return err
	}
	parent := vmCgroupParent(l)
	scope := filepath.Join(cgroupRoot, parent, PerInstanceScope(l.Instance))
	if err := os.RemoveAll(scope); err != nil {
		return fmt.Errorf("vmm: remove cgroup scope %s: %w", l.Instance, err)
	}
	v.untrackCgroupFence(l.Instance)
	v.mu.Lock()
	delete(v.proc, l.Instance)
	delete(v.recs, l.Instance)
	v.mu.Unlock()
	return nil
}

func recordDone(rec *instanceRecord) <-chan struct{} {
	if rec == nil {
		return nil
	}
	return rec.done
}

// A successful signal syscall is not an exit receipt. Only the single process
// watchdog can confirm exit; a missing watchdog or timeout must retain ownership.
func killAndConfirmExit(cmd *exec.Cmd, done <-chan struct{}, wait time.Duration) error {
	if cmd != nil && cmd.Process != nil {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("signal kill: %w", err)
		}
		if done == nil {
			return fmt.Errorf("process exit cannot be confirmed: missing watchdog")
		}
	}
	if done != nil {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			return fmt.Errorf("process exit not confirmed within %s", wait)
		}
	}
	return nil
}

// SignalAndKill (M-2 / ADR-138 §Decision 1) is the graceful stop
// sequence used by Engine.StopInstance for worker / job mode
// instances: send `signal` to the guest's PID 1 (via vsock; today
// the signal lands at guest-init's installSignalHandlers — commit
// 7), wait up to `grace` for the workload to exit cleanly, and on
// deadline fall through to a hard SIGKILL via cmd.Process.Kill().
//
// The cleanup half (chroot wipe, cgroup scope removal, ring
// unregister, etc.) is identical to Kill's — reused via a tail call
// to keep the destruction path in one place. killSignalSent is true
// iff the deadline fired and SIGKILL was the actual exit cause; the
// schedd records this on the audit row.
//
// Signal=0 with grace=0 is the legacy Destroy shape (immediate
// SIGKILL, no graceful wait); in that case the function delegates
// to Kill verbatim and reports killSignalSent=true.
//
// Reuses the process-wait watchdog pattern from Kill at lines
// 1270-1284 (cmd.Wait() observed by the runtime even on signal-
// induced exit). destroyWait bounds the watchdog; an additional
// grace timer races against the watchdog to fire SIGKILL on the
// customer-configured deadline.
func (v *JailerVMM) SignalAndKill(ctx context.Context, l Lease, signal syscall.Signal, grace time.Duration) (killSignalSent bool, exitCode int32, err error) {
	if v.nativeRecovery != nil {
		v.mu.Lock()
		rec := v.recs[l.Instance]
		v.mu.Unlock()
		if rec == nil {
			return false, -1, v.Kill(ctx, l)
		}
	}
	// Legacy Destroy shape: signal=0, grace=0. Delegate to Kill and
	// report killSignalSent=true (the SIGKILL is what killed it).
	if signal == 0 && grace == 0 {
		if kerr := v.Kill(ctx, l); kerr != nil {
			return true, 0, kerr
		}
		return true, 0, nil
	}

	v.mu.Lock()
	cmd := v.proc[l.Instance]
	rec, hasRec := v.recs[l.Instance]
	if rec != nil {
		rec.stopping = true
	}
	v.mu.Unlock()

	// Default signal: SIGTERM. The schedd's Engine.StopInstance (commit 6)
	// passes the manifest's StopSignal translated to syscall.Signal; an
	// empty/zero value here means "use SIGTERM" — the same default
	// Docker's `docker stop` ships.
	if signal == 0 {
		signal = syscall.SIGTERM
	}

	// Send the signal + race grace timer against the watchdog.
	// Extracted to a free function so the portable test
	// (pkg/fcvm/vmm_signal_kill_test.go) can exercise the
	// signal-grace-SIGKILL sequence without booting firecracker.
	var doneCh <-chan struct{}
	if hasRec && rec != nil {
		doneCh = rec.done
	}
	killSignalSent, exitCode, err = signalAndKillRace(cmd, doneCh, signal, grace, v.destroyWait)
	if err != nil {
		return killSignalSent, exitCode, err
	}
	if kerr := v.Kill(ctx, l); kerr != nil {
		return killSignalSent, exitCode, kerr
	}
	return killSignalSent, exitCode, nil
}

// signalAndKillRace is the inner signal-grace-SIGKILL sequence
// shared by JailerVMM.SignalAndKill and the portable test.
// cmd is the running jailer/firecracker child (or any *exec.Cmd
// the test wants to race against); doneCh is the watchdog
// channel that closes when the child has exited; signal is the
// POSIX signal number to send (0 = default SIGTERM); grace is
// the upper bound on clean-shutdown wait; destroyWait is the
// cap on the post-SIGKILL watchdog (so a wedged child can't
// pin the caller forever). Returns (killSignalSent, exitCode,
// err): killSignalSent=true iff the grace timer fired and we
// escalated to SIGKILL.
//
// Lives in production code (not in the test file) so the test
// exercises the EXACT shape production ships — no risk of
// drift between the test fixture and the production path.
func signalAndKillRace(cmd *exec.Cmd, doneCh <-chan struct{}, signal syscall.Signal, grace time.Duration, destroyWait time.Duration) (bool, int32, error) {
	if cmd != nil && cmd.Process != nil {
		if serr := cmd.Process.Signal(signal); serr != nil {
			// ESRCH (Linux) / os.ErrProcessDone (macOS,
			// Windows) — both mean "process already gone".
			// Treated as benign: the workload exited
			// before we got here. The race-watchdog
			// below races against the watchdog channel
			// which the spawn goroutine already closed.
			if !errors.Is(serr, syscall.ESRCH) && !errors.Is(serr, os.ErrProcessDone) {
				return false, 0, fmt.Errorf("vmm: signal %d: %w", signal, serr)
			}
		}
	}

	// Wait for clean exit up to grace. We race a timer against
	// the watchdog. If grace fires first, escalate.
	if grace > 0 && doneCh != nil {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-doneCh:
			// Clean exit within grace.
			exitCode := int32(0)
			if cmd != nil && cmd.ProcessState != nil {
				if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok {
					exitCode = int32(ws.ExitStatus())
				}
			}
			return false, exitCode, nil
		case <-timer.C:
			return true, 0, killAndConfirmExit(cmd, doneCh, destroyWait)
		}
	}
	return true, 0, killAndConfirmExit(cmd, doneCh, destroyWait)
}

// DestroyWithExport is the build-VM teardown path (M6 / spec §4.5). It blocks
// until the firecracker child exits (capped by v.destroyWait — default 10m,
// comfortable above spec §1 BuildTimeoutSeconds), captures the exit code, and
// only if exportDir != "" reads /etc/faas/build-done.json and /build/out/*
// off the chroot-local drive1 (sandboxed, never mounted) before removing the
// chroot.
//
// Ordinary app VMs with exportDir="" are killed immediately, matching
// Manager.Destroy's contract. Builder records wait for completion even when
// a caller suppresses export; cancellation interrupts them via InterruptBuild.
func (v *JailerVMM) DestroyWithExport(ctx context.Context, l Lease, exportDir string) (int, error) {
	v.mu.Lock()
	rec, ok := v.recs[l.Instance]
	v.mu.Unlock()
	if !ok {
		if v.nativeRecovery != nil {
			if exportDir != "" {
				_, retireErr := v.nativeRetirementRecord(ctx, l)
				return -1, errors.Join(retireErr, errors.New("native recovery: recovered builder has no artifact export provenance"))
			}
			return -1, v.Kill(ctx, l)
		}
		return 0, v.Kill(ctx, l)
	}

	// App VMs run until explicitly stopped; waiting for natural exit here
	// holds their network and lease for the builder timeout. Only builders
	// need to finish and flush artifacts before teardown.
	if exportDir == "" && !rec.isBuilder {
		return 0, v.Kill(ctx, l)
	}

	// 1. Wait for the firecracker child to exit. The watchdog goroutine started
	//    by startJailer is the single point that calls cmd.Process.Wait;
	//    DestroyWithExport just blocks on rec.done and reads rec.exitCode.
	destroyWait := v.destroyWaitFor(exportDir, l.BuildTimeoutSec)
	deadline := time.NewTimer(destroyWait)
	defer deadline.Stop()
	// A Linux guest can reach "System halted" while the Firecracker process
	// remains alive. Builder guest-init has already synced build-done.json and
	// the OCI output before requesting poweroff, so this is a safe terminal
	// state in which to stop the VMM and proceed with export. Polling the
	// per-instance serial file keeps this recovery scoped to builder teardown;
	// ordinary app VMs retain the existing wait/kill behavior.
	var haltPoll <-chan time.Time
	if exportDir != "" && rec.consolePath != "" {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		haltPoll = ticker.C
	}
	for {
		select {
		case <-rec.done:
			goto exited
		case <-ctx.Done():
			v.killProcess(l.Instance)
			select {
			case <-rec.done:
			case <-time.After(5 * time.Second):
				return -1, fmt.Errorf("vmm: %s did not exit after cancellation", l.Instance)
			}
			goto exited
		case <-deadline.C:
			// Force-kill and re-wait with a shorter budget. A builder that ignores
			// the spec's BuildTimeoutSeconds is misbehaving; refuse to hold vmmd
			// forever, but don't tear down the chroot before the export either.
			v.killProcess(l.Instance)
			select {
			case <-rec.done:
			case <-time.After(5 * time.Second):
				return -1, fmt.Errorf("vmm: %s did not exit within %s", l.Instance, destroyWait)
			}
			goto exited
		case <-haltPoll:
			if !consoleShowsGuestHalted(rec.consolePath) {
				continue
			}
			v.killProcess(l.Instance)
			select {
			case <-rec.done:
			case <-time.After(5 * time.Second):
				return -1, fmt.Errorf("vmm: %s did not exit after guest halt", l.Instance)
			}
			goto exited
		}
	}

exited:

	v.mu.Lock()
	exitCode := rec.exitCode
	waitErr := rec.waitErr
	v.mu.Unlock()
	if waitErr != nil {
		return exitCode, fmt.Errorf("vmm: process exit unconfirmed for %s: %w", l.Instance, waitErr)
	}

	// 2. Artifact export (build VMs only). Read /etc/faas/build-done.json and
	//    /build/out/* off the chroot-local drive1 in the vmmd-guestdisk
	//    sandbox; the drive is never mounted (ADR-20261025090100).
	var exportErr error
	if exportDir != "" {
		if err := v.exportBuildArtifacts(ctx, l.Instance, exportDir); err != nil {
			// Retain the export error, but release the dead VM's resources
			// before returning it.
			exportErr = fmt.Errorf("vmm: export build artifacts: %w", err)
		}
	}

	// Keep the record until cleanup is confirmed, even if the RPC expired.
	return exitCode, errors.Join(exportErr, v.Kill(context.WithoutCancel(ctx), l))
}

// InterruptBuild stops the child without releasing its drives, chroot or
// process record. DestroyWithExport owns those resources until export finishes.
func (v *JailerVMM) InterruptBuild(ctx context.Context, instance string) (int32, error) {
	v.mu.Lock()
	rec := v.recs[instance]
	v.mu.Unlock()
	if rec == nil {
		if v.nativeRecovery != nil {
			return -1, v.Kill(ctx, Lease{Instance: instance})
		}
		return 0, nil
	}
	v.killProcess(instance)
	select {
	case <-rec.done:
		v.mu.Lock()
		code := rec.exitCode
		v.mu.Unlock()
		return int32(code), nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (v *JailerVMM) killProcess(instance string) {
	v.mu.Lock()
	proc := v.proc[instance]
	v.mu.Unlock()
	if proc != nil && proc.Process != nil {
		_ = proc.Process.Kill()
	}
}

// consoleShowsGuestHalted reads only the tail of the serial console. The
// kernel emits "System halted" after guest-init has synced its build marker;
// limiting the read bounds teardown overhead even for a noisy build log.
func consoleShowsGuestHalted(path string) bool {
	return consoleContains(path, "System halted")
}

// watchBuilderGuestHalt independently reaps a Firecracker process after the
// builder guest has flushed its result and halted. DestroyWithExport has the
// same check while an RPC is waiting, but keeping the watcher with the process
// closes the failure mode where teardown is delayed or never reaches that RPC.
func watchBuilderGuestHalt(consolePath string, done <-chan struct{}, pollEvery time.Duration, kill func()) {
	if consolePath == "" || done == nil || kill == nil {
		return
	}
	if pollEvery <= 0 {
		pollEvery = 250 * time.Millisecond
	}
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if consoleShowsGuestHalted(consolePath) {
				kill()
				return
			}
		}
	}
}

// consoleShowsBuilderReady reads the bounded tail of the serial console for
// the stable guest-init stage emitted after a successful KeepWarm build. The
// check belongs in vmmd, which owns the console file even when builderd and
// vmmd are separate processes.
func consoleShowsBuilderReady(path string) bool {
	return consoleContains(path, "guest-init: stage build-ready")
}

func consoleContains(path, marker string) bool {
	return bytes.Contains(consoleTail(path), []byte(marker))
}

// consoleTail returns the last 16 KiB of a serial console file, or nil when it
// cannot be read.
func consoleTail(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	const tailBytes int64 = 16 * 1024
	offset := info.Size() - tailBytes
	if offset < 0 {
		offset = 0
	}
	buf := make([]byte, info.Size()-offset)
	if _, err := f.ReadAt(buf, offset); err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	return buf
}

// WaitBuilderReady waits for a KeepWarm builder to finish a successful build
// while retaining its VM. A failed build powers the guest off instead, so the
// false result lets builderd use the ordinary Destroy export path. The
// console is the vmmd-owned readiness source, which keeps this contract valid
// on split-box deployments.
func (v *JailerVMM) WaitBuilderReady(ctx context.Context, instance string, deadline time.Duration) (bool, int32, error) {
	if v == nil {
		return false, 0, fmt.Errorf("vmm: wait builder ready: nil receiver")
	}
	if instance == "" {
		return false, 0, fmt.Errorf("vmm: wait builder ready: empty instance")
	}
	v.mu.Lock()
	rec := v.recs[instance]
	v.mu.Unlock()
	if rec == nil {
		return false, 0, fmt.Errorf("vmm: wait builder ready: instance %s not found", instance)
	}
	if !rec.isBuilder {
		return false, 0, fmt.Errorf("vmm: wait builder ready: instance %s is not a builder", instance)
	}
	if consoleShowsBuilderReady(rec.consolePath) {
		return true, 0, nil
	}

	if deadline <= 0 {
		deadline = v.destroyWait
		if deadline <= 0 {
			deadline = 10 * time.Minute
		}
	}
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false, 0, ctx.Err()
		case <-timer.C:
			return false, 0, context.DeadlineExceeded
		case <-rec.done:
			// A guest can write the marker immediately before the watchdog
			// observes its exit. Check once more so a successful handoff is
			// not misclassified as a failed build.
			if consoleShowsBuilderReady(rec.consolePath) {
				return true, 0, nil
			}
			v.mu.Lock()
			code := rec.exitCode
			v.mu.Unlock()
			return false, int32(code), nil
		case <-ticker.C:
			if consoleShowsBuilderReady(rec.consolePath) {
				return true, 0, nil
			}
		}
	}
}

// DeleteWarmSnapshot removes the memory and vmstate objects for a builder
// warm capture. Deletion is idempotent because expiry and restore failure can
// race a daemon restart or a previous cleanup attempt.
//
// A delete the backend refuses for good (GitHub Packages keeps versions past
// its download threshold; some registries cannot delete at all) is final, as
// imaged's snapshot GC treats it: the object stays for manual retention and
// builderd does not retry it every sweep (issue #2673).
func (v *JailerVMM) DeleteWarmSnapshot(ctx context.Context, storageKey, vmstateStorageKey string) error {
	if v == nil || v.storage == nil {
		return fmt.Errorf("vmm: delete warm snapshot: storage backend unavailable")
	}
	var errs []error
	capture := state.Snapshot{StorageKey: storageKey}
	for _, key := range []string{storageKey, vmstateStorageKey, state.SnapshotDriveKey(capture), state.SnapshotBackingKey(capture)} {
		if key == "" {
			continue
		}
		err := v.storage.Delete(ctx, key)
		switch {
		case err == nil || storage.IsNotFound(err):
		case errors.Is(err, storage.ErrDeleteQuarantined) || errors.Is(err, storage.ErrDeleteUnsupported):
			slog.Warn("vmm: warm snapshot object kept; the backend refuses to delete it",
				"key", key, "disposition", "remote_quarantine_manual_retention", "err", err)
		default:
			errs = append(errs, fmt.Errorf("delete %q: %w", key, err))
		}
	}
	return errors.Join(errs...)
}

// InstancePID returns the host PID of the running jailer child for
// instance, or (0, false) if the instance is not currently alive on
// this vmmd. M8 §11: the SeccompStatus gRPC handler reads
// /proc/<pid>/status to verify the jailer default seccomp filter is
// in place. The bool is the load-bearing distinction — Kill runs
// delete on v.proc, so a torn-down instance returns (0, false) and
// the handler maps that to NotFound. The 0-case for a "live but
// somehow PId-less" cmd is treated as (0, false) too: even though
// JailerVMM.Boot only registers a cmd after exec.Start succeeds, a
// future refactor that elides the exec for any reason would surface
// here as a missing filter — the defensive choice.
func (v *JailerVMM) InstancePID(instance string) (int, bool) {
	v.mu.Lock()
	cmd, ok := v.proc[instance]
	rec := v.recs[instance]
	v.mu.Unlock()
	if !ok || rec == nil || rec.exited || cmd == nil || cmd.Process == nil || cmd.ProcessState != nil {
		return 0, false
	}
	return cmd.Process.Pid, true
}

// exportBuildArtifacts copies /etc/faas/build-done.json and /build/out/*
// from the builder's drive1 into exportDir. Untrusted build code ran as root
// and wrote that drive, so it is read in the vmmd-guestdisk sandbox and never
// mounted on the host (ADR-20261025090100). Files larger than exportMaxBytes
// are skipped (best-effort — never blocks the caller).
func (v *JailerVMM) exportBuildArtifacts(ctx context.Context, instance, exportDir string) (retErr error) {
	if v.nativeRecovery != nil {
		return errors.New("native recovery: artifact export producer provenance is not implemented")
	}
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		return fmt.Errorf("mkdir export: %w", err)
	}
	// vmmd is root while builderd and imaged share the export through the
	// parent directory's owner/group. Always hand ownership back, including
	// partial/failed exports, so builderd's terminal cleanup can traverse and
	// unlink vmmd-created children after a daemon restart.
	defer func() {
		if err := handoffBuildExportOwnership(exportDir); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("handoff export ownership: %w", err))
		}
	}()
	drive1, err := v.resolveDriveImage(instance)
	if err != nil {
		return err
	}
	// The export outlives a cancelled caller: builderd waits for the files.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), buildExportTimeout)
	defer cancel()
	return v.editDrive(ctx, nativeLaunchRecord{}, instance, drive1, func(img driveImage) error {
		return exportBuildDrive(ctx, img, exportDir, v.exportMax())
	}, nil)
}

// buildExportTimeout bounds reading a builder drive's outputs.
const buildExportTimeout = 10 * time.Minute

// maxBuildDoneBytes bounds the guest-written build-done.json manifest (exit
// code, failure class, and a log tail).
const maxBuildDoneBytes = 1 << 20

// Builder drives use the optimized layout: their files live below /upper.
const (
	buildDoneImagePath = "/upper/etc/faas/build-done.json"
	buildOutImagePath  = "/upper/build/out"
)

// exportBuildDrive is the drive half of exportBuildArtifacts.
func exportBuildDrive(ctx context.Context, img driveImage, exportDir string, maxBytes int64) error {
	probe := append(imageComponents(buildDoneImagePath), imageComponents(buildOutImagePath)...)
	entries, err := img.Inspect(ctx, probe, map[string]guestdisk.Read{buildDoneImagePath: {Max: maxBuildDoneBytes}})
	if err != nil {
		return fmt.Errorf("inspect builder drive: %w", err)
	}
	// build-done.json is the canonical manifest builderd reads. Without it
	// (the VM died before guest-init wrote it, or it is not a bounded regular
	// file) the caller falls back to the exit-code class.
	if realDirs(entries, buildDoneImagePath) {
		if e := entries[buildDoneImagePath]; e.Kind == guestdisk.Regular && e.Data != nil {
			if err := os.WriteFile(filepath.Join(exportDir, "build-done.json"), e.Data, 0o644); err != nil {
				return fmt.Errorf("write build-done.json: %w", err)
			}
		}
	}
	// /build/out holds the produced OCI tarball. A symlinked component would
	// start the export inside another directory, so every component must be
	// a real directory.
	if !realDirs(entries, buildOutImagePath) || entries[buildOutImagePath].Kind != guestdisk.Directory {
		return nil
	}
	// Dump next to the export, on its filesystem: an output can be several
	// GiB, too large for the tmpfs session scratch. The dump is planned from
	// a listing and held to the export budgets before anything is written:
	// sparse files and hard links take no room on the drive the build wrote
	// but would be written at full size.
	staging := filepath.Join(exportDir, ".guestdisk-dump")
	if err := os.Mkdir(staging, 0o700); err != nil {
		return fmt.Errorf("mkdir export staging: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	src, err := img.DumpFiles(ctx, buildOutImagePath, staging, guestdisk.DumpBudget{FileBytes: maxBytes, TotalBytes: api.MaxExportedTreeBytes, Entries: api.MaxExportedTreeEntries})
	if errors.Is(err, guestdisk.ErrDumpBudget) {
		return fmt.Errorf("%w: %w", errExportBudget, err)
	}
	if err != nil {
		return fmt.Errorf("dump build output: %w", err)
	}
	dstOut := filepath.Join(exportDir, "build", "out")
	if err := os.MkdirAll(dstOut, 0o755); err != nil {
		return fmt.Errorf("mkdir out: %w", err)
	}
	return moveTree(src, dstOut, maxBytes)
}

// realDirs reports whether every parent of p is a real directory.
func realDirs(entries map[string]guestdisk.Entry, p string) bool {
	comps := imageComponents(p)
	for _, dir := range comps[:len(comps)-1] {
		if entries[dir].Kind != guestdisk.Directory {
			return false
		}
	}
	return true
}

func handoffBuildExportOwnership(exportDir string) error {
	parent, err := os.Stat(filepath.Dir(filepath.Clean(exportDir)))
	if err != nil {
		return err
	}
	stat, ok := parent.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("export parent %q has unsupported stat metadata", filepath.Dir(exportDir))
	}
	return filepath.WalkDir(exportDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := os.Lchown(path, int(stat.Uid), int(stat.Gid)); err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		mode := info.Mode().Perm()
		if entry.IsDir() {
			mode |= 0o750 // owner cleanup + group traversal
		} else {
			mode |= 0o640 // builderd read + imaged group read
		}
		return os.Chmod(path, mode)
	})
}

// layerImageName is the in-chroot basename vmmd provisions for drive1 (see
// provision / stageWritable — copy preserves basename, so the chroot always
// sees "layer.ext4").
const layerImageName = "layer.ext4"

// buildkitSeedImageName is a builder's BuildKit seed copy inside its chroot
// (ADR-20261030122204), beside its scratch layer.
const buildkitSeedImageName = "buildkit-seed.ext4"

// Firecracker records chroot-relative backing-file names in vmstate. Keep
// temporary storage materializations out of that snapshot contract.
const (
	kernelImageName     = "vmlinux"
	baseImageName       = "base.ext4"
	memSnapshotName     = runtimeadmission.SnapshotMemoryName
	vmstateSnapshotName = runtimeadmission.SnapshotVMStateName
)

func stableReadOnlyName(src, fallback string) string {
	name := filepath.Base(src)
	if strings.HasPrefix(name, "faas-snap-") || isCacheObjectPath(src) {
		return fallback
	}
	return name
}

// isCacheObjectPath recognizes LocalCacheBackend's SHA-256 fan-out layout:
// <root>/<first two hex chars>/<remaining 62 hex chars>. Those basenames are
// an implementation detail, not part of a Firecracker snapshot. A cold boot
// may materialize an OCI object as faas-snap-* while a later restore hits this
// cache path; both must be staged under the same in-jail name or Firecracker
// cannot find the backing file recorded in vmstate.
func isCacheObjectPath(path string) bool {
	name := filepath.Base(path)
	bucket := filepath.Base(filepath.Dir(path))
	if len(bucket) != 2 || len(name) != 62 {
		return false
	}
	return isLowerHex(bucket) && isLowerHex(name)
}

func isLowerHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return s != ""
}

// sidecarDriveImageName returns the in-chroot basename for a sidecar
// drive at the given index (issue #463 / ADR-069 / PR-B). Index 0
// is the first sidecar; the per-workload drive slot the boot
// config PUTs to FC uses the same name, so the per-workload file
// inside the chroot can be looked up without a side-channel
// registry. The drive slot that BuildColdBootConfig emits is
// fmt.Sprintf("%s%d", DriveSidecarPrefix, i-1) for the i-th
// workload (i==0 is main); we drop the "layer-" prefix here so
// the in-chroot file reads naturally as "sidecar-0.ext4" while
// the FC drive ID is "layer-sidecar-0".
func sidecarDriveImageName(idx int) string {
	return fmt.Sprintf("sidecar-%d.ext4", idx)
}

// coldBootReadOnlyDriveName is the jail name provisionForOwner stages
// read-only config drive i under. i counts virtio-blk drives with the base
// as drive 0, also when a pmem base takes its place, so a sidecar's name
// does not depend on the base device.
func coldBootReadOnlyDriveName(i int, d Drive) string {
	if i == 0 {
		return stableReadOnlyName(d.PathOnHost, baseImageName)
	}
	if strings.HasPrefix(d.DriveID, DriveSidecarPrefix) {
		return sidecarDriveImageName(i - 1)
	}
	return filepath.Base(d.PathOnHost)
}

// restoreSidecarDriveName is the jail name a restore stages workload i's
// drive under. A Firecracker snapshot records each drive by the name cold
// boot gave it, and workload i is config drive i+1, so this must match
// coldBootReadOnlyDriveName(i+1, …): staging under any other name makes
// every restore of an app with a companion fail and fall back to cold boot.
func restoreSidecarDriveName(i int) string {
	return sidecarDriveImageName(i)
}

// workloadManifestPath is the in-guest location guest-init reads to
// discover a workload's runtime shape (issue #463 / ADR-069 / PR-B).
// Each sidecar drive carries /etc/faas/workload.json (the manifest
// the guest-init supervisor uses to fork/exec the workload). The
// main workload's drive carries the same file at the same path so
// guest-init can read all workloads uniformly; the main workload
// invariant makes the manifest's type="main" / name="main" entries
// redundant but stable. Main secrets/API env continue to live at the
// older /etc/faas/secrets.env and /etc/faas/env.json paths on drive1.
// Sidecar image defaults and command metadata are baked into each
// immutable sidecar layer; deployment-specific overrides are staged by
// vmmd under /etc/faas/workloads/<name>/env.json in the writable main upper.
const workloadManifestPath = "upper/etc/faas/workload.json"

// secretsEnvPath is the in-guest location guest-init reads after pivot_root
// (spec §11/G2). JSON-encoded envelope shape is documented on secretbox.Open.
// The same file is written once per wake — overwriting any prior content —
// so a secret rotation propagates without re-provisioning the layer.
const secretsEnvPath = "upper/etc/faas/secrets.env"

// apiEnvPath is the plaintext api-env file written by StageAPIEnv
// (issue #395 / ADR-045). Sibling to secretsEnvPath — same drive1
// location, different file. Guest-init reads BOTH files at boot and
// merges into the process env with precedence "secrets > api_env >
// manifest_env > os.environ".
const apiEnvPath = "upper/etc/faas/env.json"

// StageSecretsEnv writes /etc/faas/secrets.env with mode 0400 onto drive1
// (the per-app layer, the only fs the VM can write at runtime) in one
// sandboxed drive session (ADR-20261025090100). The plaintext passes through
// the session's private scratch directory only for the duration of this
// call. The function is a no-op when jsonBlob is empty: no file is written
// and no session opened, so an app with zero secrets pays nothing.
func (v *JailerVMM) StageSecretsEnv(instance string, jsonBlob []byte) error {
	ctx, cancel := v.driveStagingContext()
	defer cancel()
	owner, err := v.nativeDriveStagingOwner(ctx, instance)
	if err != nil {
		return err
	}
	if len(jsonBlob) == 0 {
		return nil
	}
	drive1, err := v.resolveDriveImage(instance)
	if err != nil {
		return err
	}
	return v.stageDriveFile(ctx, owner, instance, drive1, secretsEnvFile(jsonBlob))
}

// StageAPIEnv is the plaintext sibling of StageSecretsEnv (issue #395 /
// ADR-045). Writes /etc/faas/env.json on drive1 (a JSON map of key→value)
// for guest-init to merge into the process env at boot, in the same kind of
// drive session as StageSecretsEnv, but the payload is plaintext by
// contract — no host key needed, no unseal step. Empty jsonBlob
// short-circuits to a no-op so apps without API env rows skip the session.
//
// File mode 0o400 mirrors StageSecretsEnv's read-only posture even
// though the contents are non-sensitive — the guest-init process is the
// only consumer and there's no reason to give the customer code write
// access to its own env file.
func (v *JailerVMM) StageAPIEnv(instance string, jsonBlob []byte) error {
	ctx, cancel := v.driveStagingContext()
	defer cancel()
	owner, err := v.nativeDriveStagingOwner(ctx, instance)
	if err != nil {
		return err
	}
	if len(jsonBlob) == 0 {
		return nil
	}
	drive1, err := v.resolveDriveImage(instance)
	if err != nil {
		return err
	}
	return v.stageDriveFile(ctx, owner, instance, drive1, apiEnvFile(jsonBlob))
}

// workloadEnvPath is the per-sidecar override file written to the main
// workload's writable upper. The sidecar image's immutable workload.json
// remains in its own read-only lower and supplies the image defaults.
const workloadEnvPath = "upper/etc/faas/workloads"

// StageWorkloadEnv writes one sidecar's already-unsealed env overrides to the
// main workload's writable layer. The file is instance-scoped and is staged
// before Firecracker receives its config, so plaintext never lands in the
// shared sidecar image or reaches guest-init through the wake wire.
func (v *JailerVMM) StageWorkloadEnv(instance, workloadName string, jsonBlob []byte) error {
	ctx, cancel := v.driveStagingContext()
	defer cancel()
	owner, err := v.nativeDriveStagingOwner(ctx, instance)
	if err != nil {
		return err
	}
	if len(jsonBlob) == 0 {
		return nil
	}
	if !validWorkloadName(workloadName) {
		return fmt.Errorf("invalid workload name %q", workloadName)
	}
	drive1, err := v.resolveDriveImage(instance)
	if err != nil {
		return err
	}
	return v.stageDriveFile(ctx, owner, instance, drive1, workloadEnvFile(workloadName, jsonBlob))
}

func validWorkloadName(name string) bool {
	if name == "" || len(name) > 63 || filepath.Base(name) != name {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
		if i == 0 && ((c < 'a' || c > 'z') && (c < '0' || c > '9')) {
			return false
		}
	}
	return true
}

// StageWorkloadManifest (issue #463 / ADR-069 / PR-B) is the
// compatibility helper for writing /etc/faas/workload.json on a
// workload drive. New sidecar layers carry their effective runtime
// contract at /etc/faas/workloads/<name>/workload.json during the
// image build; the wake-time helper remains for the main workload
// and older sidecar layers.
//
// driveIdx is the 0-based sidecar index (0 for the first sidecar,
// 1 for the second, etc.) — the same index BuildColdBootConfig
// uses to derive the FC drive ID. For the main workload, pass
// driveIdx = -1 and we'll point at drive1 (the legacy
// single-workload path) instead of the sidecarLeaf naming convention.
//
// The file is written with mode 0o400 (read-only for the in-guest
// workloads) in a sandboxed drive session. Sidecar drives are shared
// read-only artifacts, so only the main workload's drive1 (driveIdx -1) can
// be stamped. The compatibility manifest captures command and port
// from the WorkloadSpec that schedd sent on the wake wire; vmmd
// trusts the wire as it trusts every other wake-field (the gRPC
// server runs on a unix socket reachable only by the faas group;
// ADR-014 / ADR-015).
func (v *JailerVMM) StageWorkloadManifest(instance string, driveIdx int, w WorkloadSpec) error {
	ctx, cancel := v.driveStagingContext()
	defer cancel()
	owner, err := v.nativeDriveStagingOwner(ctx, instance)
	if err != nil {
		return err
	}
	if driveIdx >= 0 {
		return errors.New("vmm: cannot write a shared read-only sidecar image")
	}
	drive1, err := v.resolveDriveImage(instance)
	if err != nil {
		return err
	}
	return v.writeWorkloadManifestForOwner(ctx, owner, instance, drive1, w)
}

func (v *JailerVMM) writeWorkloadManifestForOwner(ctx context.Context, owner nativeLaunchRecord, instance, drive string, w WorkloadSpec) error {
	if _, err := os.Stat(drive); err != nil {
		return fmt.Errorf("stat workload drive: %w", err)
	}
	blob, err := marshalWorkloadManifest(w)
	if err != nil {
		return err
	}
	return v.stageDriveFile(ctx, owner, instance, drive, driveFile{what: "write workload.json", path: workloadManifestPath, want: blob, mode: 0o400, keepAttrs: true})
}

// marshalWorkloadManifest projects the byte cap and marshals the
// compatibility manifest. It runs BEFORE any drive session so an oversized
// payload never costs one.
func marshalWorkloadManifest(w WorkloadSpec) ([]byte, error) {
	// Pre-marshal byte cap projection (PR-B review finding #7).
	// Marshalling an unbounded Name field before checking size
	// would let a malicious or buggy wire payload allocate
	// without bound; the cap here MUST run before json.Marshal
	// (which calls AppendQuote on every byte of the string).
	// The projection is conservative — the workloadManifest
	// struct shape is fixed, and only Name can vary.
	if projected := projectedWorkloadManifestBytes(w); projected > api.MaxExportedLayerBytes {
		return nil, fmt.Errorf("workload manifest projected %d bytes exceeds cap %d (name=%q)", projected, api.MaxExportedLayerBytes, w.Name)
	}
	// Marshal the manifest. encoding/json sorts map keys
	// alphabetically so re-reads produce the same bytes; we don't
	// need that contract here (guest-init parses each file once
	// at boot) but the determinism is free.
	manifest := workloadManifest{
		Name:            w.Name,
		Type:            w.Type,
		RamMB:           w.RamMB,
		CPUMillicores:   w.CPUMillicores,
		ScratchMB:       w.ScratchMB,
		DiskIOProfile:   w.DiskIOProfile,
		Port:            w.Port,
		Essential:       w.Essential,
		LivenessProbe:   w.LivenessProbe,
		StartupProbe:    w.StartupProbe,
		Cmd:             w.Cmd,
		Entrypoint:      w.Entrypoint,
		DependsOn:       w.DependsOn,
		GrantedEnvNames: w.GrantedEnvNames,
		// StorageKey is omitted: the guest doesn't need to know
		// the host-side path; it just reads the workload spec
		// from the manifest and ignores the storage key. ADR-069
		// §"Downstream" wording.
	}
	blob, err := json.Marshal(manifest)
	if err != nil {
		return nil, fmt.Errorf("marshal workload manifest: %w", err)
	}
	return blob, nil
}

// projectedWorkloadManifestBytes (issue #463 / ADR-069 / PR-B
// review finding #7; PR-C §6 extends for cmd/entrypoint) returns
// a conservative upper bound on the marshalled workloadManifest
// byte size for the given input. The struct shape is fixed; only
// Name + Cmd + Entrypoint can vary, and JSON's AppendQuote escapes
// 6 characters (`\`, `"`, and control chars) on top of the raw
// byte count. The estimate is deliberately generous —
// overestimating just rejects a payload that wouldn't have hit
// the cap anyway, so the false-positive rate is zero. The
// projection runs BEFORE json.Marshal so an unbounded Name can't
// allocate without bound during marshalling.
//
// Layout:
//
//	{"cpu_millicores":INT,"essential":BOOL,"name":"...","port":INT,"ram_mb":INT,"type":"...",
//	 "cmd":[...],"entrypoint":[...],"depends_on":[...]}
//
// Braces, colons, commas, and quoted keys/values dominate the
// fixed overhead; Name + Cmd + Entrypoint contribute variable bytes.
func projectedWorkloadManifestBytes(w WorkloadSpec) int64 {
	// Per JSON spec, the 6 chars that get escaped (\ " \b \t
	// \n \f \r plus U+0000-U+001F) take 2 bytes each after
	// quoting. The defensive escape multiplier handles
	// worst-case ASCII control characters (most Names are
	// safe DNS-1123 labels with no escapes — the multiplier
	// is just safety margin).
	nameBytes := int64(len(w.Name)) * 2
	// Cmd/Entrypoint (PR-C §6): each entry contributes its
	// quoted length + 2 bytes for the comma + 2 bytes for the
	// brackets. The 2× escape multiplier is the same conservative
	// bound as Name — images with shell-style command lines
	// (e.g. `["/bin/sh","-c","echo $HOME"]`) are mostly safe
	// ASCII, but the multiplier guards against a deploy that
	// ships a control-character-laden argument.
	cmdBytes := int64(0)
	for _, c := range w.Cmd {
		cmdBytes += int64(len(c)) * 2
	}
	entrypointBytes := int64(0)
	for _, e := range w.Entrypoint {
		entrypointBytes += int64(len(e)) * 2
	}
	dependencyBytes := int64(0)
	for _, dep := range w.DependsOn {
		dependencyBytes += int64(len(dep.Name)+len(dep.Condition)) * 2
	}
	secretKeyBytes := int64(0)
	for _, key := range w.GrantedEnvNames {
		secretKeyBytes += int64(len(key)) * 2
	}
	probeBytes := projectedSidecarProbeBytes(w.StartupProbe) + projectedSidecarProbeBytes(w.LivenessProbe) + projectedSidecarProbeBytes(w.ReadinessProbe)
	// Three int fields (port, ram_mb, cpu_millicores) and a bool + 2 array
	// fields. 11 bytes per int is the worst case for a 32-bit
	// value; 5 bytes for "false". The 5 quoted keys + 2 numeric
	// values + 1 bool + 2 array brackets contribute a fixed
	// overhead; we over-estimate at 128 to absorb the new
	// cmd/entrypoint keys.
	const fixedOverhead = 128
	return nameBytes + cmdBytes + entrypointBytes + dependencyBytes + secretKeyBytes + probeBytes + fixedOverhead
}

func projectedSidecarProbeBytes(probe *api.SidecarProbe) int64 {
	if probe == nil {
		return 0
	}
	bytes := int64(128)
	for _, value := range probe.Test {
		bytes += int64(len(value)) * 2
	}
	if probe.Exec != nil {
		for _, value := range probe.Exec.Command {
			bytes += int64(len(value))*2 + 4
		}
	}
	if probe.HTTPGet != nil {
		bytes += int64(len(probe.HTTPGet.Path)) * 2
	}
	if probe.GRPC != nil {
		bytes += int64(len(probe.GRPC.Service)) * 2
	}
	return bytes
}

// projectedWorkloadRosterBytes (issue #463 / ADR-069 / PR-B
// review finding #7) is the roster-shape twin of
// projectedWorkloadManifestBytes. The roster is 1 main +
// len(sidecars) manifests wrapped in
//
//	{"main":{...},"sidecars":[{...},...]}
//
// so the projection is the sum of per-workload projections
// plus a small wrapper overhead. SidecarCapMax bounds
// len(sidecars) so the projection is bounded — a future PR
// that lifts the cap doesn't change the formula here, only
// the constant.
func projectedWorkloadRosterBytes(main WorkloadSpec, sidecars []WorkloadSpec) int64 {
	total := projectedWorkloadManifestBytes(main)
	for _, sc := range sidecars {
		total += projectedWorkloadManifestBytes(sc)
	}
	// Wrapper: {"main":{...},"sidecars":[]} — 32 bytes of
	// braces/commas/colons plus a "main" key and a "sidecars"
	// key. 64 is the conservative ceiling.
	const wrapperOverhead = 64
	return total + wrapperOverhead
}

// workloadManifest is the on-disk shape of /etc/faas/workload.json
// (issue #463 / ADR-069 / PR-B; issue #463 / PR-C §6 adds cmd/entrypoint).
// The field set is the minimum guest-init needs to fork/exec a workload:
// Name + Type for the supervisor's map key, RamMB for the in-guest cgroup
// partition (PR-B's primary OOM isolation), Port for the port-normalization
// wiring (ADR-053), and Essential for the restart policy. Cmd/Entrypoint
// override the per-workload image's baked entrypoint (the sidecar
// image's /usr/local/bin/start.sh, the main workload's app.json), and
// DependsOn for dependency-aware startup. ScratchMB selects the sidecar
// /tmp ceiling; DiskIOProfile selects its guest io.weight policy.
//
// Both fields are omitempty so the legacy PR-B path (no customer
// override) writes the same byte shape as before — dashboards
// and pre-§6 guest-init binaries that don't recognize cmd still
// parse the manifest byte-for-byte.
//
// JSON field-order pinning: the field declarations are kept in
// alphabetical order so the marshalled byte shape is stable and
// the projected-byte budget (projectedWorkloadManifestBytes) is
// predictable. The companion guest/init/workloadSpec struct in
// guest/init/workload_linux.go mirrors the same order — the
// two structs are a wire pair, and a reorder on one side MUST
// land on the other in the same commit. The round-trip test
// (TestWorkloadManifest_RoundTripsCmdEntry) does NOT pin
// the byte order, only the parsed-equivalence; if a future
// refactor needs the manifest emitted in a different order it
// must be a single PR that updates both sides + the projection
// helper.
type workloadManifest struct {
	Cmd             []string                 `json:"cmd,omitempty"`
	CPUMillicores   int                      `json:"cpu_millicores,omitempty"`
	DiskIOProfile   string                   `json:"disk_io_profile,omitempty"`
	DependsOn       []api.WorkloadDependency `json:"depends_on,omitempty"`
	Entrypoint      []string                 `json:"entrypoint,omitempty"`
	Essential       bool                     `json:"essential"`
	LivenessProbe   *api.SidecarProbe        `json:"liveness_probe,omitempty"`
	Name            string                   `json:"name"`
	Port            int                      `json:"port"`
	RamMB           int                      `json:"ram_mb"`
	ScratchMB       int                      `json:"scratch_mb,omitempty"`
	GrantedEnvNames []string                 `json:"secret_keys,omitempty"`
	StartupProbe    *api.SidecarProbe        `json:"startup_probe,omitempty"`
	ReadinessProbe  *api.SidecarProbe        `json:"readiness_probe,omitempty"`
	Type            string                   `json:"type"`
}

// workloadRosterPath is the in-guest location guest-init reads
// to discover the deployment-level roster (issue #463 / ADR-069 /
// PR-B). vmmd writes this file once on drive1 at wake time;
// guest-init reads it after assembleOverlay + pivot_root. Lives at
// a sibling path of workloadManifestPath (which is per-drive).
// The orchestrator (guest/init/workload_linux.go) reads the roster,
// not the per-drive manifest; the per-drive stamp remains as a
// reverse-compat / operator-visibility affordance.
const workloadRosterPath = "upper/etc/faas/workloads.json"

// workloadRoster is the on-disk shape of /etc/faas/workloads.json
// (issue #463 / ADR-069 / PR-B). The Main field carries the main
// workload's spec; Sidecars carries the per-sidecar array. Mirrors
// guest/init/workload_linux.go::workloadRoster exactly (a rename
// here requires a parallel rename in the guest-init shape).
type workloadRoster struct {
	Main     workloadManifest   `json:"main"`
	Sidecars []workloadManifest `json:"sidecars"`
}

// StageWorkloadRoster (issue #463 / ADR-069 / PR-B) writes the
// deployment-level roster at /etc/faas/workloads.json on drive1
// (the main workload's drive). The orchestrator reads this file
// after pivot_root to discover the main workload's spec + the
// per-sidecar array, so the file MUST land on drive1 before
// guest-init can route through runWorkloads. The legacy
// single-workload path (no roster) is a guest-init fallback — boot
// routes to runAppWithEnv unchanged.
//
// StageWorkloadManifest stamps drive1 with the main spec too; that is the
// operator-visibility affordance for debugging tools, the orchestrator
// ignores it.
//
// sidecars may be nil/empty — boot runs the legacy path. Caller
// filters out the main workload before passing.
func (v *JailerVMM) StageWorkloadRoster(instance string, main WorkloadSpec, sidecars []WorkloadSpec) error {
	ctx, cancel := v.driveStagingContext()
	defer cancel()
	owner, err := v.nativeDriveStagingOwner(ctx, instance)
	if err != nil {
		return err
	}
	drive1, err := v.resolveDriveImage(instance)
	if err != nil {
		return err
	}
	blob, err := marshalWorkloadRoster(main, sidecars)
	if err != nil {
		return err
	}
	return v.stageDriveFile(ctx, owner, instance, drive1, driveFile{what: "write workloads.json", path: workloadRosterPath, want: blob, mode: 0o400, keepAttrs: true})
}

// marshalWorkloadRoster projects the byte cap and marshals the deployment
// roster before any drive session opens.
func marshalWorkloadRoster(main WorkloadSpec, sidecars []WorkloadSpec) ([]byte, error) {
	// Pre-marshal byte cap projection (PR-B review finding #7).
	// Cap runs BEFORE json.Marshal — matches the posture
	// writeWorkloadManifest adopts. The roster is at most 1
	// main + SidecarCapMax helpers, so the projection multiplies
	// per-workload projections by len(sidecars)+1.
	if len(sidecars) > api.SidecarCapMax {
		return nil, fmt.Errorf("workload roster has %d helpers; cap is %d", len(sidecars), api.SidecarCapMax)
	}
	initCount, sidecarCount := 0, 0
	for _, sc := range sidecars {
		switch sc.Type {
		case string(api.SidecarTypeInit):
			initCount++
		case string(api.SidecarTypeSidecar):
			sidecarCount++
		default:
			return nil, fmt.Errorf("workload roster helper %q has invalid type %q", sc.Name, sc.Type)
		}
	}
	if initCount > 1 {
		return nil, fmt.Errorf("workload roster has %d init helpers; cap is 1", initCount)
	}
	if sidecarCount > api.SidecarLongRunningCapMax {
		return nil, fmt.Errorf("workload roster has %d long-running helpers; cap is %d", sidecarCount, api.SidecarLongRunningCapMax)
	}
	if projected := projectedWorkloadRosterBytes(main, sidecars); projected > api.MaxExportedLayerBytes {
		return nil, fmt.Errorf("workload roster projected %d bytes exceeds cap %d (sidecars=%d)", projected, api.MaxExportedLayerBytes, len(sidecars))
	}

	roster := workloadRoster{
		Main: workloadManifest{
			Name:          main.Name,
			Type:          main.Type,
			RamMB:         main.RamMB,
			CPUMillicores: main.CPUMillicores,
			ScratchMB:     main.ScratchMB,
			DiskIOProfile: main.DiskIOProfile,
			Port:          main.Port,
			Essential:     main.Essential,
			LivenessProbe: main.LivenessProbe,
			StartupProbe:  main.StartupProbe,
			DependsOn:     main.DependsOn,
		},
	}
	for _, sc := range sidecars {
		roster.Sidecars = append(roster.Sidecars, workloadManifest{
			Name:            sc.Name,
			Type:            sc.Type,
			RamMB:           sc.RamMB,
			CPUMillicores:   sc.CPUMillicores,
			ScratchMB:       sc.ScratchMB,
			DiskIOProfile:   sc.DiskIOProfile,
			Port:            sc.Port,
			Essential:       sc.Essential,
			LivenessProbe:   sc.LivenessProbe,
			ReadinessProbe:  sc.ReadinessProbe,
			StartupProbe:    sc.StartupProbe,
			Cmd:             sc.Cmd,
			Entrypoint:      sc.Entrypoint,
			DependsOn:       sc.DependsOn,
			GrantedEnvNames: sc.GrantedEnvNames,
		})
	}
	blob, err := json.Marshal(roster)
	if err != nil {
		return nil, fmt.Errorf("marshal workload roster: %w", err)
	}
	return blob, nil
}

// exportMax resolves the per-export byte cap. Zero means "unset" — fall back
// to api.MaxExportedLayerBytes. We read via a tiny helper so tests can
// inject a tighter cap.
func (v *JailerVMM) exportMax() int64 {
	if v.exportMaxBytes > 0 {
		return v.exportMaxBytes
	}
	return api.MaxExportedLayerBytes
}

func (v *JailerVMM) destroyWaitFor(exportDir string, buildTimeoutSec int) time.Duration {
	wait := v.destroyWait
	if exportDir != "" {
		// Builder guest-init starts its own configured build timeout clock after
		// boot, source extraction, entropy seeding, and BuildKit readiness.
		// Keep enough host-side headroom for that clock plus artifact export.
		// The guest build timeout is intentionally distinct from this host
		// budget. Export mounts the large scratch ext4 read-only after the
		// guest powers off, and loopback setup can spend minutes flushing
		// dirty backing-file pages before it can read build-done.json.
		if buildTimeoutSec <= 0 {
			buildTimeoutSec = api.BuildTimeoutSeconds
		}
		builderMinimum := time.Duration(buildTimeoutSec+600) * time.Second
		if wait < builderMinimum {
			wait = builderMinimum
		}
	}
	return wait
}

// errExportBudget stops an export whose tree passes the total budget.
var errExportBudget = errors.New("vmm: build output exceeds the export budget")

// moveTree moves an untrusted dump's directories and regular files into dst.
// Builder output is an OCI tarball plus BuildKit's local cache: directories
// and regular files only. Symlinks, device nodes, FIFOs and sockets the
// untrusted build created are dropped (recreating a link hands builderd a
// path into the host), as is any file over maxBytes. The whole tree is also
// held to api.MaxExportedTreeBytes and api.MaxExportedTreeEntries: the build
// wrote the drive, so sparse files and hard links can each pass the per-file
// cap while together they would fill the host. The dump already enforced the
// same budgets before writing; this is the second check. Nothing writes the
// dump any more: the sandboxed tool has exited, and so has the builder VM
// that shares its uid.
func moveTree(src, dst string, maxBytes int64) error {
	return moveTreeWithin(src, dst, maxBytes, api.MaxExportedTreeBytes, api.MaxExportedTreeEntries)
}

func moveTreeWithin(src, dst string, maxBytes, maxTotalBytes int64, maxEntries int) error {
	var totalBytes int64
	entries := 0
	return filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entries++; entries > maxEntries {
			return fmt.Errorf("%w: more than %d entries", errExportBudget, maxEntries)
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			return os.Chmod(target, info.Mode().Perm())
		case d.Type().IsRegular():
			if maxBytes > 0 && info.Size() > maxBytes {
				return nil // skip the oversize file
			}
			// Apparent size: a sparse or linked file counts at full size.
			if totalBytes += info.Size(); totalBytes > maxTotalBytes {
				return fmt.Errorf("%w: more than %d bytes", errExportBudget, maxTotalBytes)
			}
			if err := os.Rename(path, target); err != nil {
				return err
			}
			return os.Chmod(target, info.Mode().Perm())
		default:
			return nil
		}
	})
}

// --- helpers ---------------------------------------------------------------

func (v *JailerVMM) mkChroot(instance string) (string, error) {
	if v.nativeRecovery != nil {
		ctx, cancel := v.driveStagingContext()
		defer cancel()
		owner, err := v.nativeDriveStagingOwner(ctx, instance)
		if err != nil {
			return "", err
		}
		return v.mkChrootForOwner(ctx, owner, instance)
	}
	return v.mkChrootLegacy(instance)
}

func (v *JailerVMM) mkChrootLegacy(instance string) (string, error) {
	if v.resourceJournal != nil {
		return v.makeOwnedJail(instance)
	}
	root := v.chrootRoot(instance)
	// Wipe any leftover state from a prior failed Boot/Restore — jailer's
	// chroot-creation step (mknod /dev/net/tun, mkdir -p /dev/net, etc.)
	// is NOT idempotent and panics with EEXIST on a half-built chroot.
	// RemoveAll on a non-existent path is a no-op, so this is safe for
	// the common case too.
	//
	// Concurrency contract: caller must hold the per-instance Lease (and
	// therefore the unique-while-live invariant on `instance`) for the
	// duration of Boot/Restore. The only race surface is a retry-after-
	// failure that fires before the prior call's defer-cleanup ran; in
	// that window the second RemoveAll nukes the first's freshly-built
	// chroot mid-boot. Boot/Restore's deferred Kill on failure makes
	// this self-correcting on the next retry. If we ever call Boot/
	// Restore from a path that does NOT go through Lease uniqueness,
	// gate this with v.mu (held for the whole Boot/Restore).
	if err := os.RemoveAll(root); err != nil {
		return "", fmt.Errorf("vmm: wipe stale chroot: %w", err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("vmm: mkdir chroot: %w", err)
	}
	for dir := root; dir != v.chrootBase && dir != "/" && dir != "."; dir = filepath.Dir(dir) {
		_ = os.Chmod(dir, 0o755)
	}
	return root, nil
}

// startJailer launches jailer→firecracker for the instance with any extra
// firecracker args appended, and records the process.
//
// Issue #254 / Move 4: the previously-discarded cmd.Stdout (which carries
// firecracker's own stdout, including kernel printk and any userland
// process writing to /dev/console) is now wired into a per-instance
// logbuf.Ring. The ring is registered in v.rings by Boot/Restore BEFORE
// this call so the lookup here is always non-nil. Firecracker writes its
// own stderr only on configuration errors; that stream remains discarded
// to avoid mixing error noise into the customer's log tail.

func (v *JailerVMM) startJailer(ctx context.Context, l Lease, extraFCArgs ...string) error {
	if err := v.prepareJournalLaunch(l); err != nil {
		return err
	}
	// Pass the resolved real binary so jailer's chroot basename matches v.fcName
	// (jailer follows the symlink); see resolveFCChrootName. The resident copy
	// keeps that basename.
	execFile, err := resolveExecutable(FirecrackerBin)
	if err != nil {
		return fmt.Errorf("vmm: locate firecracker binary: %w", err)
	}
	execFile = v.residentExecutable(FirecrackerBin, execFile)
	argv := append(JailerCommand(JailerSpec{
		Instance: l.Instance, UID: l.UID, GID: l.GID, Netns: l.Netns, ExecFile: execFile,
		// The jailer builds the chroot where this VMM looks for it.
		ChrootBase:   v.chrootBase,
		Plan:         l.Plan,
		ParentCgroup: l.cgroupParent,
		Networkless:  l.Networkless,
		IsBuilder:    l.IsBuilder,
		CPUWeight:    l.CPUWeight,
		MemoryMaxBytes: func() int64 {
			if l.MemoryMaxMiB < 1 {
				return 0
			}
			memoryMB := api.AppVMMemoryMaxMB(l.MemoryMaxMiB)
			if l.IsBuilder {
				memoryMB = api.BuilderMemoryMaxMB(l.MemoryMaxMiB)
			}
			return int64(memoryMB) << 20
		}(),
	}), extraFCArgs...)
	if jailerPath, err := resolveExecutable(argv[0]); err == nil {
		argv[0] = v.residentExecutable("jailer", jailerPath)
	}
	// The caller's gRPC context often ends as soon as the boot RPC returns.
	// Jailer/firecracker must remain alive until the explicit Destroy/Kill path
	// tears it down, otherwise a successful builder boot is killed immediately.
	cmd := exec.Command(argv[0], argv[1:]...)
	if r := v.nativeRecovery; r != nil {
		jailerPath, err := exec.LookPath(argv[0])
		if err != nil {
			return fmt.Errorf("vmm: locate jailer: %w", err)
		}
		if real, err := filepath.EvalSymlinks(jailerPath); err == nil {
			jailerPath = real
		}
		argv[0] = jailerPath
		for i, arg := range argv {
			if arg == "--chroot-base-dir" {
				argv[i+1] = v.chrootBase
			}
		}
		helper := r.helper
		if helper == "" {
			helper, err = v.ensureMountHelper()
			if err != nil {
				return err
			}
		}
		cmd, err = newNativeLaunchCommand(helper, argv)
		if err != nil {
			return err
		}
	}
	isolateLifecycleChild(cmd)
	ring := v.ringFor(l.Instance)
	consolePath := v.consoleLogPath(l.Instance)
	consoleFile := v.takeConsoleFile(l.Instance)
	// Adoption ADR §2: a file console is Firecracker's own stdout, so the
	// guest's console does not depend on this vmmd staying alive.
	fileConsole := v.fileConsoleEnabled() && consoleFile != nil
	stdout := io.Discard
	var consoleWriter *customerConsoleWriter
	if ring != nil {
		// Stream FC's stdout (kernel printk + guest /dev/console writers)
		// into the per-instance ring. stderr stays discarded — FC only
		// writes there on configuration errors and operators inspect those
		// via systemctl logs, not the per-app tail.
		consoleWriter = &customerConsoleWriter{ring: ring}
		stdout = consoleWriter
	}
	if fileConsole {
		// Firecracker writes the file itself; tailConsole feeds the ring.
		stdout = consoleFile
	} else if consoleFile != nil {
		stdout = io.MultiWriter(stdout, &cappedConsoleFile{f: consoleFile})
	}
	cmd.Stdout = stdout
	if consoleFile != nil {
		cmd.Stderr = consoleFile
	} else {
		cmd.Stderr = io.Discard
	}
	var startErr error
	started := false
	if r := v.nativeRecovery; r != nil {
		started, startErr = r.journal.launch(ctx, l, cmd, r.startTime)
	} else {
		startErr = cmd.Start()
		started = startErr == nil
	}
	if !started {
		if consoleFile != nil {
			_ = consoleFile.Close()
		}
		return fmt.Errorf("vmm: start jailer: %w", startErr)
	}
	if l.BorrowedBuilder() {
		// ADR-20261118154632: if the host still runs out of memory, the
		// kernel kills a borrowed build before any tenant VM or daemon. The
		// jailer keeps the value across its exec of Firecracker. builderd's
		// and vmmd's give-backs still protect tenants if the write fails.
		if err := writeOOMScoreAdj("/proc", cmd.Process.Pid, api.BorrowedBuilderOOMScoreAdj); err != nil {
			slog.Default().Warn("vmm: borrowed builder keeps the default OOM priority", "instance", l.Instance, "err", err)
		}
	}
	// Before Wait too: the PID still names this child.
	leaveCoreGroup := v.isolateSandboxCores(l, cmd.Process.Pid)
	// Capture before starting Wait: even an immediately exiting child retains
	// its PID until reaped, so a reused PID cannot enter this checkpoint.
	v.mu.Lock()
	journal := v.resourceJournal
	v.mu.Unlock()
	var process resourceProcessIdentity
	var checkpointErr error
	if journal != nil {
		process, checkpointErr = readResourceProcessIdentity("/proc", cmd.Process.Pid)
	}
	v.mu.Lock()
	v.proc[l.Instance] = cmd
	rec := &instanceRecord{cmd: cmd, consolePath: consolePath, isBuilder: l.IsBuilder, done: make(chan struct{}), fileConsole: fileConsole}
	v.recs[l.Instance] = rec
	v.mu.Unlock()
	if fileConsole {
		// The child holds its own descriptor; vmmd's copy is not needed.
		_ = consoleFile.Close()
		consoleFile = nil
		if consoleWriter != nil {
			v.startConsoleTail(rec, 0, consoleWriter)
			consoleWriter = nil // the tail flushes it once the process exits
		}
	}
	if rec.isBuilder {
		go watchBuilderGuestHalt(rec.consolePath, rec.done, 250*time.Millisecond, func() {
			v.killProcess(l.Instance)
		})
	}
	// Watchdog: cmd.Wait must be called exactly once per process (stdlib
	// contract). Run it here so DestroyWithExport can later read the captured
	// exit code without racing the actual process termination.
	go func() {
		var state *os.ProcessState
		var waitErr error
		if v.nativeRecovery != nil {
			waitErr = cmd.Wait()
			state = cmd.ProcessState
			if state != nil {
				waitErr = nil
			} // Process exit is confirmed, including signal exits.
		} else {
			state, waitErr = cmd.Process.Wait()
		}
		leaveCoreGroup()
		if consoleWriter != nil {
			// cmd.Wait has drained stdout; after Process.Wait a late write
			// still arrives, just as its own line.
			_ = consoleWriter.Flush()
		}
		if consoleFile != nil {
			_ = consoleFile.Close()
		}
		exitCode := 0
		if state != nil {
			exitCode = state.ExitCode()
		}
		var sink func(string, int)
		var attemptSink func(string, uint64, int)
		v.mu.Lock()
		rec.exitCode = exitCode
		rec.waitErr = waitErr
		// Remove the process from the liveness source of truth as
		// soon as Wait completes. Destroy/Kill remain responsible
		// for record/chroot cleanup.
		if current, ok := v.proc[l.Instance]; ok && current == cmd && waitErr == nil {
			delete(v.proc, l.Instance)
			if !rec.isBuilder && !rec.stopping {
				sink = v.processExitSink
				attemptSink = v.processExitAttemptSink
			}
		}
		rec.exited = waitErr == nil
		close(rec.done)
		v.mu.Unlock()
		if attemptSink != nil {
			attemptSink(l.Instance, l.processGeneration, exitCode)
		} else if sink != nil {
			sink(l.Instance, exitCode)
		}
	}()
	if checkpointErr != nil {
		return fmt.Errorf("vmm: process checkpoint identity: %w", checkpointErr)
	}
	if journal != nil {
		if err := journal.recordProcess(l, process); err != nil {
			return fmt.Errorf("vmm: commit process checkpoint: %w", err)
		}
	}
	return startErr
}

// isolateLifecycleChild prevents jailer/firecracker from inheriting vmmd's
// private systemd notification channel. Firecracker stays alive after the
// boot RPC and is part of the vmmd cgroup, but it is not allowed to publish
// READY/STOPPING/WATCHDOG state for the daemon's main process.
func isolateLifecycleChild(cmd *exec.Cmd) {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, value := range env {
		key, _, _ := strings.Cut(value, "=")
		switch key {
		case "NOTIFY_SOCKET", "WATCHDOG_PID", "WATCHDOG_USEC":
			continue
		default:
			out = append(out, value)
		}
	}
	cmd.Env = out
}

// provision stages the kernel and rootfs images into the chroot for the jailer
// uid and returns a copy of cfg with paths rewritten to the chroot-relative
// basenames. Read-only images (kernel, drive0 base) are hard-linked in and widened
// for read; the writable drive (drive1, the overlay upper) is copied to a private
// per-instance file owned by the uid — see stageReadOnly / stageWritable.
func (v *JailerVMM) provision(root string, cfg VMConfig, uid, gid int, instance ...string) (VMConfig, error) {
	instanceID := ""
	if len(instance) > 0 {
		instanceID = instance[0]
	}
	ctx, cancel := v.driveStagingContext()
	defer cancel()
	owner, err := v.nativeDriveStagingOwner(ctx, instanceID)
	if err != nil {
		return cfg, err
	}
	return v.provisionForOwner(ctx, owner, root, cfg, uid, gid, instanceID)
}

func (v *JailerVMM) provisionForOwner(ctx context.Context, owner nativeLaunchRecord, root string, cfg VMConfig, uid, gid int, instanceID string) (VMConfig, error) {
	out := cfg
	kname, err := v.stageReadOnlyAsForOwner(ctx, owner, root, cfg.BootSource.KernelImagePath,
		stableReadOnlyName(cfg.BootSource.KernelImagePath, kernelImageName), instanceID)
	if err != nil {
		return out, err
	}
	out.BootSource.KernelImagePath = kname
	// A pmem base takes drive0's place; the remaining drives keep the jail
	// names they have on virtio-blk, which restores stage by.
	driveOffset := 0
	if len(cfg.Pmem) > 0 {
		driveOffset = 1
		out.Pmem = make([]Pmem, len(cfg.Pmem))
		for i, p := range cfg.Pmem {
			name, err := v.stageReadOnlyAsForOwner(ctx, owner, root, p.PathOnHost, pmemBaseImageName, instanceID)
			if err != nil {
				return out, fmt.Errorf("stage pmem base: %w", err)
			}
			p.PathOnHost = name
			out.Pmem[i] = p
		}
	}
	out.Drives = make([]Drive, len(cfg.Drives))
	for j, d := range cfg.Drives {
		i := j + driveOffset
		var name string
		var err error
		if d.DriveID == DriveAgentInput {
			name, err = v.stageAgentInputForOwner(ctx, owner, root, d.PathOnHost, agentInputStagingDir(cfg.Drives), instanceID)
		} else if d.DriveID == DriveContextSrc || d.DriveID == DriveContextDeps || d.DriveID == DriveContextPkg {
			// A context image is shared by every run of its version on the
			// node: read-only, under a fixed jail name (ADR-20261027090019 §3).
			name, err = v.stageReadOnlyAsForOwner(ctx, owner, root, d.PathOnHost, d.DriveID+".img", instanceID)
		} else if d.DriveID == DriveSandboxVolume {
			// A session's volume is its own and outlives the VM: bound in,
			// never copied (ADR-20261122132055 §4).
			name, err = v.stageEphemeralWritableAsForOwner(ctx, owner, root, d.PathOnHost, sandboxVolumeImageName, uid, gid, instanceID)
		} else if isNamedVolumeDrive(d.DriveID) && !d.IsReadOnly {
			// A writer's named volume is bound in as the workspace volume is
			// (ADR-20261209094558 §2.4).
			name, err = v.stageEphemeralWritableAsForOwner(ctx, owner, root, d.PathOnHost, namedVolumeImageName(d.DriveID), uid, gid, instanceID)
		} else if isNamedVolumeDrive(d.DriveID) {
			// A reader's version is shared by every reader on the node:
			// read-only, under its own jail name.
			name, err = v.stageReadOnlyAsForOwner(ctx, owner, root, d.PathOnHost, namedVolumeImageName(d.DriveID), instanceID)
		} else if d.IsReadOnly {
			name, err = v.stageReadOnlyAsForOwner(ctx, owner, root, d.PathOnHost, coldBootReadOnlyDriveName(i, d), instanceID)
		} else if cfg.EphemeralWritable {
			if d.DriveID == DriveBuildKitSeed {
				v.noteBuildKitSeedSource(instanceID, d.PathOnHost)
			}
			name, err = v.stageEphemeralWritableAsForOwner(ctx, owner, root, d.PathOnHost, writableDriveImageName(d), uid, gid, instanceID)
		} else {
			name, err = v.stageWritableAsForOwner(ctx, owner, root, d.PathOnHost, writableDriveImageName(d), uid, gid, instanceID)
		}
		if err != nil {
			return out, err
		}
		if !d.IsReadOnly && d.DriveID != DriveSandboxVolume && !isNamedVolumeDrive(d.DriveID) {
			if _, err := growStagedDrive(root, name, d.GrowToBytes, v.sandboxMinFreeDisk.bytes()); err != nil {
				return out, fmt.Errorf("vmm: grow drive %s for %s: %w", d.DriveID, instanceID, err)
			}
		}
		d.PathOnHost = name
		out.Drives[j] = d
	}
	return out, nil
}

// stageEphemeralWritableAsForOwner prefers a hardlink for a builder scratch image.
// Production keeps the jail chroot on tmpfs and the builder drive on the
// builder filesystem, so EXDEV is expected there. Copying a 28 GiB sparse
// image into tmpfs would charge the bytes to vmmd's supervisor cgroup and
// either exhaust RAM or hit MemoryMax; bind-mounting preserves the disk-backed
// sparse image and the per-build isolation contract.
func (v *JailerVMM) stageEphemeralWritableAsForOwner(ctx context.Context, owner nativeLaunchRecord, root, src, name string, uid, gid int, instance string) (string, error) {
	if v.nativeRecovery != nil {
		if uid != owner.Lease.UID || gid != owner.Lease.GID {
			return "", errors.New("native image source: writable access differs from original jail UID")
		}
		return v.stageNativeImageForOwner(ctx, owner, root, src, name, false, true)
	}
	dst := filepath.Join(root, name)
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stage ephemeral writable %s: %w", src, err)
	}
	if err := os.Link(src, dst); err == nil {
		if err := os.Chmod(dst, 0o600); err != nil {
			_ = os.Remove(dst)
			return "", fmt.Errorf("chmod ephemeral writable %s: %w", src, err)
		}
		if err := chownJail(dst, uid, gid); err != nil {
			_ = os.Remove(dst)
			return "", err
		}
		return name, nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return "", fmt.Errorf("link ephemeral writable %s: %w", src, err)
	}
	// The jail is tmpfs and builderd's scratch is on disk, so the image is
	// bound, and a bind keeps the source's owner. The guest-disk sandbox
	// edits a drive only as its jail uid (ADR-20261025090100), so hand this
	// build's own scratch image to that uid, as the link above hands over the
	// shared inode. builderd only removes it afterwards.
	if err := os.Chmod(src, 0o600); err != nil {
		return "", fmt.Errorf("chmod ephemeral writable %s: %w", src, err)
	}
	if err := chownJail(src, uid, gid); err != nil {
		return "", err
	}
	return v.bindImageForOwner(ctx, owner, root, src, name, instance, 0, false)
}

// stageReadOnlyAs hardlinks a shared read-only image when possible and
// bind-mounts it when the source lives on a different filesystem. The latter
// is the normal OCI/cache path on compute nodes: the jail is tmpfs, while
// runner/base/kernel images live on disk. Copying those images into tmpfs
// would consume vmmd's small supervisor cgroup.
func (v *JailerVMM) stageReadOnlyAs(root, src, name, instance string) (string, error) {
	ctx, cancel := v.driveStagingContext()
	defer cancel()
	owner, err := v.nativeDriveStagingOwner(ctx, instance)
	if err != nil {
		return "", err
	}
	return v.stageReadOnlyAsForOwner(ctx, owner, root, src, name, instance)
}

func (v *JailerVMM) stageReadOnlyAsForOwner(ctx context.Context, owner nativeLaunchRecord, root, src, name, instance string) (string, error) {
	if v.nativeRecovery != nil {
		return v.stageNativeImageForOwner(ctx, owner, root, src, name, true, true)
	}
	dst := filepath.Join(root, name)
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stage read-only %s: %w", src, err)
	}
	started := time.Now()
	if err := os.Link(src, dst); err == nil {
		if err := ensureOtherReadable(dst); err != nil {
			return "", err
		}
		slog.Default().Debug("stage read-only", "instance", instance, "name", name, "via", "link", "ms", time.Since(started).Milliseconds())
		return name, nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return "", fmt.Errorf("link read-only %s: %w", src, err)
	}
	staged, err := v.bindImageForOwner(ctx, owner, root, src, name, instance, 0o044, true)
	slog.Default().Debug("stage read-only", "instance", instance, "name", name, "via", "bind", "src", src, "ms", time.Since(started).Milliseconds(), "err", err)
	return staged, err
}

// bindImageForOwner exposes a source image without copying it into tmpfs.
// Any temporary source permission is restored after its last owner retires.
func (v *JailerVMM) bindImageForOwner(ctx context.Context, owner nativeLaunchRecord, root, src, name, instance string, addPerms os.FileMode, readOnly bool) (string, error) {
	if v.nativeRecovery != nil {
		return v.stageNativeImageForOwner(ctx, owner, root, src, name, readOnly, false)
	}
	if instance == "" {
		return "", errors.New("bind image: empty instance")
	}
	var err error
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return "", err
	}
	src, err = filepath.Abs(src)
	if err != nil {
		return "", err
	}
	// mountinfo reports the resolved target path, including parent symlinks.
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	dst, err := filepath.Abs(filepath.Join(root, name))
	if err != nil {
		return "", err
	}
	namespace, err := resourceMountNamespace()
	if err != nil {
		return "", err
	}
	// The mount below resolves src again and must find the file opened here.
	defer storage.HoldSwaps()()
	sourceFile, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	fi, err := sourceFile.Stat()
	if err != nil {
		_ = sourceFile.Close()
		return "", err
	}
	identity, err := resourceFileID(fi)
	if err != nil {
		_ = sourceFile.Close()
		return "", err
	}
	keepSourceFile := false
	defer func() {
		if !keepSourceFile {
			_ = sourceFile.Close()
		}
	}()
	v.mu.Lock()
	mode := fi.Mode().Perm()
	for _, state := range v.bindSourceModes {
		if state.file == identity {
			mode = state.mode
			break
		}
	}
	journal := v.resourceJournal
	if journal != nil {
		err = journal.addAsset(instance, resourceAsset{Kind: "bind", Path: dst, Source: src, SourceFile: &identity, OriginalMode: uint32(mode), ReadOnly: readOnly, Namespace: &namespace})
		if err != nil {
			v.mu.Unlock()
			return "", err
		}
	}
	handle, err := v.retainBindSourceLocked(bindSourceKey{path: src, file: identity}, mode, sourceFile)
	if err != nil {
		v.mu.Unlock()
		return "", err
	}
	if handle != sourceFile {
		_ = sourceFile.Close()
		sourceFile = handle
	}
	keepSourceFile = true
	v.bindMounts[instance] = append(v.bindMounts[instance], ephemeralBind{source: src, mountpoint: dst, mode: mode, file: identity, tracked: true})
	err = chmodResourceFile(sourceFile, identity, fi.Mode().Perm()|addPerms)
	v.mu.Unlock()
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return "", fmt.Errorf("create bind target: %w", err)
	}
	// Keep even an unknown placeholder identity if fstat/checkpoint fails.
	v.mu.Lock()
	binds := v.bindMounts[instance]
	binds[len(binds)-1].target = &resourceFileIdentity{}
	v.mu.Unlock()
	info, statErr := f.Stat()
	var target resourceFileIdentity
	if statErr == nil {
		target, statErr = resourceFileID(info)
	}
	if statErr == nil {
		v.mu.Lock()
		binds[len(binds)-1].target = &target
		v.mu.Unlock()
	}
	if err := errors.Join(statErr, f.Close()); err != nil {
		return "", err
	}
	if journal != nil {
		if err := journal.checkpointBindTarget(instance, dst, target); err != nil {
			return "", err
		}
	}
	if output, err := bindFileMount(src, dst); err != nil {
		return "", fmt.Errorf("bind image: %w (%s)", err, output)
	}
	mount, err := resourceMountAt(dst)
	if err != nil || mount == nil {
		return "", fmt.Errorf("checkpoint bind mount: %w", errors.Join(err, errors.New("mount identity required")))
	}
	v.mu.Lock()
	binds = v.bindMounts[instance]
	binds[len(binds)-1].mount = mount
	v.mu.Unlock()
	bound, err := os.Stat(dst)
	if err != nil {
		return "", err
	}
	boundIdentity, err := resourceFileID(bound)
	if err != nil || boundIdentity != identity {
		return "", errors.New("bind target does not match source identity")
	}
	if readOnly {
		if output, err := makeFileMountReadOnly(dst); err != nil {
			return "", fmt.Errorf("remount image read-only: %w (%s)", err, output)
		}
	}
	if journal != nil {
		if err := journal.checkpointAsset(instance, dst, identity, mount); err != nil {
			return "", err
		}
	}
	return name, nil
}

// retainBindSourceLocked takes a reference on the bound source file and
// returns the handle that pins its inode: the existing one when this path and
// inode are already bound, otherwise opened (which the entry now owns).
// Register before chmod: a failed metadata fsync still needs cleanup. A file
// the cache renamed over a path another VM still binds is a different key,
// so the next boot binds the refreshed file instead of failing with "bind
// source replaced while referenced" (production rc.236: a cold boot of a
// second instance failed after its layer was refreshed). v.mu must be held.
func (v *JailerVMM) retainBindSourceLocked(key bindSourceKey, mode os.FileMode, opened *os.File) (*os.File, error) {
	if state, ok := v.bindSourceModes[key]; ok {
		if state.handle == nil {
			return nil, errors.New("bind source handle unavailable")
		}
		state.refs++
		v.bindSourceModes[key] = state
		return state.handle, nil
	}
	v.bindSourceModes[key] = bindSourceMode{mode: mode, refs: 1, file: key.file, handle: opened}
	return opened, nil
}

// Keep the final reference until mode restoration and its fsync succeed.
// Serialize restoration with a new bind, including aliases of the same inode.
func (v *JailerVMM) releaseBindSource(src string, file resourceFileIdentity) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	key := bindSourceKey{path: src, file: file}
	state, ok := v.bindSourceModes[key]
	if !ok {
		return nil
	}
	if state.refs > 1 {
		state.refs--
		v.bindSourceModes[key] = state
		return nil
	}
	shared := false
	for other, otherState := range v.bindSourceModes {
		if other != key && otherState.file == state.file && otherState.refs > 0 {
			shared = true
			break
		}
	}
	if !shared {
		if v.resourceJournal != nil {
			owned := make(map[string]bool)
			for _, binds := range v.bindMounts {
				for _, b := range binds {
					if b.tracked {
						owned[b.mountpoint] = true
					}
				}
			}
			foreign, err := v.resourceJournal.foreignBindReference(state.file, owned)
			if err != nil {
				return err
			}
			if foreign {
				if state.handle == nil {
					return errors.New("bind source handle unavailable")
				}
				info, err := state.handle.Stat()
				if err != nil {
					return err
				}
				identity, err := resourceFileID(info)
				if err != nil || identity != state.file || info.Mode().Perm() != state.mode {
					return errors.New("bind source mode restoration waits for unknown owner")
				}
				// No permission change is needed; leave the foreign owner's mode intact.
				delete(v.bindSourceModes, key)
				return state.handle.Close()
			}
		}
		if err := chmodResourceFile(state.handle, state.file, state.mode); err != nil && !state.viaGuest {
			return fmt.Errorf("restore bind source mode: %w", err)
		}
	}
	delete(v.bindSourceModes, key)
	if state.handle != nil {
		return state.handle.Close()
	}
	return nil
}

// prepareConfigFIFO creates the one-shot config handoff used during a cold
// boot. Firecracker blocks opening the FIFO until vmmd has entered jailer's
// private mount namespace and repaired /dev/net/tun.
func (v *JailerVMM) stageMountHelper(root string) error {
	shared, err := v.ensureMountHelper()
	if err != nil {
		return err
	}
	dst := filepath.Join(root, "faas-mount-helper")
	_ = os.Remove(dst)
	linkErr := os.Link(shared, dst)
	if linkErr == nil {
		return nil
	}
	if errors.Is(linkErr, syscall.EXDEV) {
		// The helper is on another filesystem than the chroots. Copy it once
		// beside them and link that copy from now on.
		if local, err := v.localMountHelper(shared); err == nil && os.Link(local, dst) == nil {
			return nil
		}
	}
	// Defensive fallback for configurations where even the chroot base and
	// the instance root do not share a filesystem.
	if err := writeExecutable(func() error { return copyFile(shared, dst) }); err != nil {
		return fmt.Errorf("vmm: stage mount helper: %w", err)
	}
	if err := os.Chmod(dst, 0o755); err != nil {
		return fmt.Errorf("vmm: chmod mount helper: %w", err)
	}
	return nil
}

func (v *JailerVMM) ensureMountHelper() (string, error) {
	v.mountHelperMu.Lock()
	defer v.mountHelperMu.Unlock()
	if v.mountHelperPath != "" {
		if info, err := os.Stat(v.mountHelperPath); err == nil && info.Mode().IsRegular() {
			return v.mountHelperPath, nil
		}
		v.mountHelperPath = ""
	}

	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("vmm: locate mount helper: %w", err)
	}
	exe, err = resolveMountHelper(exe)
	if err != nil {
		return "", err
	}
	shared := filepath.Join(v.chrootBase, ".faas-mount-helper")
	if err := publishMountHelper(v.chrootBase, exe, shared); err != nil {
		return "", err
	}
	v.mountHelperPath = shared
	return shared, nil
}

// localMountHelper returns a copy of helper in the chroot base, making it the
// first time: helper is on another filesystem than the chroots, so they cannot
// hard-link it.
func (v *JailerVMM) localMountHelper(helper string) (string, error) {
	v.mountHelperMu.Lock()
	defer v.mountHelperMu.Unlock()
	if v.mountHelperLocal != "" && v.mountHelperLocalFrom == helper {
		if info, err := os.Stat(v.mountHelperLocal); err == nil && info.Mode().IsRegular() {
			return v.mountHelperLocal, nil
		}
	}
	local := filepath.Join(v.chrootBase, ".faas-mount-helper-local")
	if err := publishMountHelper(v.chrootBase, helper, local); err != nil {
		return "", err
	}
	v.mountHelperLocal, v.mountHelperLocalFrom = local, helper
	return local, nil
}

// publishMountHelper copies src to dst in dir: written to a temporary name
// under writeExecutable, so no child holds it open for writing, then renamed
// into place, so no launch ever execs a partial copy.
func publishMountHelper(dir, src, dst string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("vmm: create mount helper root: %w", err)
	}
	var tmpPath string
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := writeExecutable(func() error {
		tmp, err := os.CreateTemp(dir, filepath.Base(dst)+"-*")
		if err != nil {
			return fmt.Errorf("vmm: create shared mount helper: %w", err)
		}
		tmpPath = tmp.Name()
		if err := tmp.Close(); err != nil {
			return fmt.Errorf("vmm: close shared mount helper: %w", err)
		}
		if err := copyFile(src, tmpPath); err != nil {
			return fmt.Errorf("vmm: copy shared mount helper: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return fmt.Errorf("vmm: chmod shared mount helper: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return fmt.Errorf("vmm: publish shared mount helper: %w", err)
	}
	return nil
}

// bindTunSourceForOwner carries the real host TUN device into the jail before
// jailer pivots its root. The non-special path avoids jailer's unconditional
// mknod(/dev/net/tun), while the later helper can bind this source over that
// synthetic node from inside the private mount namespace.
func (v *JailerVMM) bindTunSourceForOwner(ctx context.Context, owner nativeLaunchRecord, root, instance string) error {
	if v.nativeRecovery != nil {
		r := v.nativeRecovery
		if owner.Lease.Instance != instance || owner.Generation != r.generation(instance) || root != v.chrootRoot(instance) {
			return errors.New("native TUN bind: staging lacks original local jail authority")
		}
		journal := nativeTunBindJournal{owner: r.journal, backend: r.tunBinds, helperGroups: r.helperGroups}
		return journal.stage(ctx, owner, root)
	}
	const source = "/dev/net/tun"
	target := filepath.Join(root, "faas-host-tun")
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("vmm: create TUN source target: %w", err)
	}
	_ = f.Close()
	if output, err := bindFileMount(source, target); err != nil {
		_ = os.Remove(target)
		return fmt.Errorf("vmm: bind TUN source: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	v.mu.Lock()
	v.bindMounts[instance] = append(v.bindMounts[instance], ephemeralBind{source: source, mountpoint: target})
	v.mu.Unlock()
	return nil
}

func prepareConfigFIFO(path string, uid, gid int) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale config: %w", err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		return fmt.Errorf("mkfifo: %w", err)
	}
	if err := chownJail(path, uid, gid); err != nil {
		return fmt.Errorf("chown config FIFO: %w", err)
	}
	return nil
}

const configFIFOReaderFallbackTimeout = 30 * time.Second

// writeConfigFIFO releases a Firecracker cold boot after the mount namespace
// has been repaired. O_NONBLOCK avoids wedging vmmd if jailer exits early.
// The caller's boot deadline owns the handoff budget: under an admitted burst,
// CPU and disk contention can delay Firecracker's FIFO open beyond five
// seconds even though the boot remains healthy. Background callers still get
// a bounded fallback so a dead jailer cannot wedge vmmd indefinitely.
// exited closes when the jailer or Firecracker process is gone: nothing will
// open the FIFO then, so the boot fails at once instead of using up its
// deadline.
func writeConfigFIFO(ctx context.Context, path string, body []byte, exited <-chan struct{}) error {
	return writeConfigFIFOWithFallback(ctx, path, body, exited, configFIFOReaderFallbackTimeout)
}

func writeConfigFIFOWithFallback(ctx context.Context, path string, body []byte, exited <-chan struct{}, fallback time.Duration) error {
	if fallback <= 0 {
		return fmt.Errorf("config reader fallback timeout must be positive")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, fallback)
		defer cancel()
	}
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			_, writeErr := f.Write(body)
			_ = f.Close()
			return writeErr
		}
		if !errors.Is(err, syscall.ENXIO) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("config reader did not open FIFO: %w", ctx.Err())
		case <-exited:
			return errVMProcessExitedEarly
		case <-poll.C:
		}
	}
}

// bindTunDeviceInJailer repairs jailer's private /dev tree and makes the host
// TUN device visible inside it. The chroot lives on a nodev filesystem, so
// Jailer-created device nodes look correct in stat(2) but return EACCES from
// open(2). A private device-capable tmpfs fixes KVM; the real host TUN remains
// a bind mount because this kernel rejects a synthetic TUN node. The config
// FIFO keeps Firecracker paused until both repairs are complete.
// bindTunTimings attributes the jail device-setup window. bind_tun measured
// 32 ms mean on an idle SSD acceptance node — a third of a 96 ms restore, and
// unlike the page-fault phases it does not shrink relative to a larger guest.
// The window is four different things with four different fixes (waiting on
// the jailer twice, one nsenter process spawn, then the cgroup fence), so it
// is split before anything is optimised.
type bindTunTimings struct {
	// Native records which implementation ran, even for sub-microsecond samples.
	Native bool
	// JournalChecks is the native path's ownership and journal checks before
	// it starts waiting for the jailer; zero on the legacy path.
	JournalChecks time.Duration
	// WaitMntnsMs waits for jailer to unshare its mount namespace.
	WaitMntnsMs int64
	// WaitChrootMs waits for the jailer to finish the chroot and its device
	// nodes and exec Firecracker inside it.
	WaitChrootMs int64
	// SetupJailMs covers the legacy nsenter invocation or the journaled
	// native device handoff, excluding the namespace and chroot waits.
	SetupJailMs     int64
	SetupJailWorkUs int64            // legacy helper's own in-namespace time
	NativeSetup     nativeSetupTimes // native path only, operator debug log
}

// parseSetupJailWorkUs reads the helper's self-reported duration. A helper
// that predates the marker simply yields 0, which reads as "unknown" rather
// than "instant" — the caller only ever reports it alongside the total.
func parseSetupJailWorkUs(out []byte) int64 {
	for _, line := range strings.Split(string(out), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), jailsetup.SetupJailTimingPrefix)
		if !ok {
			continue
		}
		if us, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64); err == nil {
			return us
		}
	}
	return 0
}

func (v *JailerVMM) prepareRestoreJailDevices(ctx context.Context, owner nativeLaunchRecord, root string, l Lease, networkless bool) (bindTunTimings, error) {
	if networkless {
		return v.prepareNetworklessJailDevices(ctx, root, l.Instance, l.UID, l.GID)
	}
	return v.bindTunDeviceInJailerForOwner(ctx, owner, root, l.Instance, l.UID, l.GID)
}

func (v *JailerVMM) bindTunDeviceInJailerForOwner(ctx context.Context, owner nativeLaunchRecord, root, instance string, uid, gid int) (bindTunTimings, error) {
	if v.nativeRecovery != nil {
		return v.bindNativeJailDevices(ctx, owner, root, instance, uid, gid)
	}
	return v.bindTunDeviceInJailerLegacy(ctx, root, instance, uid, gid)
}

// errVMProcessExitedEarly reports a jailer or Firecracker process that ended
// before the VM was configured. The instance's console holds its last words.
var errVMProcessExitedEarly = errors.New("vm process exited before it was configured")

// instanceExited returns the channel that closes when the instance's process
// has exited, or a closed one if vmmd holds no record of it.
func (v *JailerVMM) instanceExited(instance string) <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	if rec := v.recs[instance]; rec != nil && rec.done != nil {
		return rec.done
	}
	gone := make(chan struct{})
	close(gone)
	return gone
}

// jailedFirecrackerRunning reports whether the process at procDir
// (/proc/<pid>) now runs the Firecracker binary inside the jail at root,
// <base>/<firecracker>/<instance>/root. The jailer execs it last, after its
// own mknod calls, so this is the first moment vmmd may replace the jail's
// /dev. Replacing it sooner makes the jailer's mknod fail with EEXIST, and
// the jailer exits.
func jailedFirecrackerRunning(procDir, root string) bool {
	running, err := os.Stat(filepath.Join(procDir, "exe"))
	if err != nil {
		return false
	}
	jailed, err := os.Stat(filepath.Join(root, filepath.Base(filepath.Dir(filepath.Dir(root)))))
	return err == nil && os.SameFile(running, jailed)
}

// waitForJailedFirecracker polls until the jailer has become Firecracker.
func waitForJailedFirecracker(ctx context.Context, procDir, root string, exited <-chan struct{}, deadline <-chan time.Time) error {
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for !jailedFirecrackerRunning(procDir, root) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-exited:
			return errVMProcessExitedEarly
		case <-deadline:
			return errors.New("jailer did not start firecracker in its chroot")
		case <-poll.C:
		}
	}
	return nil
}

// waitForJailerChroot waits until the jailer has unshared its mount
// namespace, built the chroot at root and exec'd Firecracker there, then
// returns its pid. Firecracker then waits for its config or its API socket
// and opens no device before that. The jailer joins its cgroup before all of
// this, so the pre-boot fence may follow.
func (v *JailerVMM) waitForJailerChroot(ctx context.Context, root, instance string) (int, bindTunTimings, error) {
	var timings bindTunTimings
	pid, ok := v.InstancePID(instance)
	if !ok {
		return 0, timings, fmt.Errorf("vmm: jailer process is not alive")
	}
	selfNS, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		return 0, timings, fmt.Errorf("vmm: read vmmd mount namespace: %w", err)
	}
	exited := v.instanceExited(instance)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tWaitMntnsStart := time.Now()
	for {
		childNS, readErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/mnt", pid))
		if readErr == nil && childNS != selfNS {
			break
		}
		select {
		case <-ctx.Done():
			return 0, timings, ctx.Err()
		case <-exited:
			return 0, timings, fmt.Errorf("vmm: wait for jailer mount namespace: %w", errVMProcessExitedEarly)
		case <-deadline.C:
			return 0, timings, fmt.Errorf("vmm: jailer did not create a private mount namespace")
		case <-time.After(1 * time.Millisecond):
		}
	}
	timings.WaitMntnsMs = time.Since(tWaitMntnsStart).Milliseconds()
	tWaitChrootStart := time.Now()
	// The jailer unshares its mount namespace before it builds the chroot, and
	// creates /dev before the device nodes in it. Only its exec of Firecracker
	// proves it is done with both.
	if err := waitForJailedFirecracker(ctx, fmt.Sprintf("/proc/%d", pid), root, exited, deadline.C); err != nil {
		return 0, timings, fmt.Errorf("vmm: wait for jailed firecracker: %w", err)
	}
	timings.WaitChrootMs = time.Since(tWaitChrootStart).Milliseconds()
	return pid, timings, nil
}

// prepareNetworklessJailDevices gives a networkless guest's jail what a
// networked boot gets from bindTunDeviceInJailerLegacy, minus the TUN device:
// a fresh /dev and /dev/kvm for the jailed uid. Executions and agent runs
// have no network, so their Firecracker must never be able to open
// /dev/net/tun. Under native process recovery the journaled helper owns jail
// devices through a KVM-only receipt, without inheriting or creating TUN.
func (v *JailerVMM) prepareNetworklessJailDevices(ctx context.Context, root, instance string, uid, gid int) (bindTunTimings, error) {
	if v.nativeRecovery != nil {
		if !v.nativeRecovery.journal.owners {
			return bindTunTimings{}, errors.New("native jail device setup: networkless guests require native launch owner records")
		}
		checkStart := time.Now()
		owner, err := v.nativeRecovery.journal.read(instance)
		if err != nil {
			return bindTunTimings{}, err
		}
		if !owner.Lease.Networkless {
			return bindTunTimings{}, errors.New("native jail device setup: networkless owner required")
		}
		ownerCheck := time.Since(checkStart)
		timings, err := v.bindNativeJailDevices(ctx, owner, root, instance, uid, gid)
		timings.JournalChecks += ownerCheck
		return timings, err
	}
	pid, timings, err := v.waitForJailerChroot(ctx, root, instance)
	if err != nil {
		return timings, err
	}
	started := time.Now()
	nsenter := []string{"nsenter", "-t", strconv.Itoa(pid), "-m", "-r", "--", "/faas-mount-helper"}
	if out, err := v.runHostHelper(ctx, instance, append(nsenter, "--mount-dev", "/dev")); err != nil {
		return timings, fmt.Errorf("vmm: prepare networkless jail device tree: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if out, err := v.runHostHelper(ctx, instance, append(nsenter, "--mknod-kvm", "/dev/kvm", strconv.Itoa(uid), strconv.Itoa(gid))); err != nil {
		return timings, fmt.Errorf("vmm: provision networkless KVM device: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	timings.SetupJailMs = time.Since(started).Milliseconds()
	_ = os.Remove(filepath.Join(root, "faas-mount-helper"))
	return timings, nil
}

func (v *JailerVMM) bindTunDeviceInJailerLegacy(ctx context.Context, root, instance string, uid, gid int) (bindTunTimings, error) {
	var timings bindTunTimings
	if instance == "" {
		return timings, fmt.Errorf("vmm: bind TUN device: empty instance")
	}
	const source = "/dev/net/tun"
	fi, err := os.Stat(source)
	if err != nil {
		return timings, fmt.Errorf("vmm: stat TUN device: %w", err)
	}
	if fi.Mode()&os.ModeCharDevice == 0 {
		return timings, fmt.Errorf("vmm: TUN path %s is not a character device", source)
	}
	if fi.Mode().Perm()&0o006 != 0o006 {
		return timings, fmt.Errorf("vmm: TUN device %s must be accessible to jailer users (mode %04o)", source, fi.Mode().Perm())
	}
	pid, waits, err := v.waitForJailerChroot(ctx, root, instance)
	if err != nil {
		return timings, fmt.Errorf("vmm: bind TUN device: %w", err)
	}
	timings.WaitMntnsMs, timings.WaitChrootMs = waits.WaitMntnsMs, waits.WaitChrootMs
	tSetupJailStart := time.Now()
	// Single-pass setup: prepare /dev tmpfs, bind TUN, and mknod KVM in one nsenter invocation.
	if setupOut, err := v.runHostHelper(ctx, instance, []string{"nsenter", "-t", strconv.Itoa(pid), "-m", "-r", "--", "/faas-mount-helper", "--setup-jail", "/dev", "/faas-host-tun", "/dev/net/tun", "/dev/kvm", strconv.Itoa(uid), strconv.Itoa(gid)}); err != nil {
		if v.nativeRecovery != nil {
			// A failed or uncertain helper cannot authorize another attempt.
			return timings, fmt.Errorf("vmm: prepare native jail device tree: %w (%s)", err, strings.TrimSpace(string(setupOut)))
		}
		// Fallback to legacy 3-step sequence if the mounted helper doesn't support --setup-jail yet
		if outDev, errDev := v.runHostHelper(ctx, instance, []string{"nsenter", "-t", strconv.Itoa(pid), "-m", "-r", "--", "/faas-mount-helper", "--mount-dev", "/dev"}); errDev != nil {
			return timings, fmt.Errorf("vmm: prepare jail device tree: %w (%s)", errDev, strings.TrimSpace(string(outDev)))
		}
		if outTun, errTun := v.runHostHelper(ctx, instance, []string{"nsenter", "-t", strconv.Itoa(pid), "-m", "-r", "--", "/faas-mount-helper", "--mount-bind", "/faas-host-tun", source}); errTun != nil {
			return timings, fmt.Errorf("vmm: bind TUN device: %w (%s)", errTun, strings.TrimSpace(string(outTun)))
		}
		if outKvm, errKvm := v.runHostHelper(ctx, instance, []string{"nsenter", "-t", strconv.Itoa(pid), "-m", "-r", "--", "/faas-mount-helper", "--mknod-kvm", "/dev/kvm", strconv.Itoa(uid), strconv.Itoa(gid)}); errKvm != nil {
			return timings, fmt.Errorf("vmm: provision KVM device: %w (%s)", errKvm, strings.TrimSpace(string(outKvm)))
		}
	} else {
		timings.SetupJailWorkUs = parseSetupJailWorkUs(setupOut)
	}
	timings.SetupJailMs = time.Since(tSetupJailStart).Milliseconds()
	_ = os.Remove(filepath.Join(root, "faas-mount-helper"))
	v.mu.Lock()
	v.bindMounts[instance] = append(v.bindMounts[instance], ephemeralBind{source: source, mountpoint: filepath.Join(root, "dev", "net", "tun")})
	v.mu.Unlock()
	return timings, nil
}

// unmountBindMounts releases image bind mounts before the jail chroot is
// removed and restores source modes for the owning storage/build daemon.
func (v *JailerVMM) unmountBindMounts(instance string) error {
	v.mu.Lock()
	binds := v.bindMounts[instance]
	v.mu.Unlock()
	for i := len(binds) - 1; i >= 0; i-- {
		b := binds[i]
		if b.adopted && b.mount != nil {
			// The mount lives on in any process still in the namespace that
			// made it; the source keeps its widened mode until none remains.
			held, err := mountNamespaceHeld("/proc", b.mount.Namespace)
			if err != nil {
				return err
			}
			if held {
				return errors.New("adopted bind is still mounted in the previous vmmd's namespace; retaining ownership")
			}
		}
		if b.tracked {
			current, err := resourceMountAt(b.mountpoint)
			if err != nil {
				return err
			}
			if current != nil {
				if b.mount == nil || *current != *b.mount {
					return errors.New("bind mount identity changed; retaining ownership")
				}
				if err := umountRetryBusy(b.mountpoint); err != nil {
					return fmt.Errorf("unmount owned image: %w", err)
				}
				remaining, err := resourceMountAt(b.mountpoint)
				if err != nil || remaining != nil {
					return errors.New("bind mount removal unconfirmed")
				}
			}
		} else if err := exec.Command("umount", b.mountpoint).Run(); err != nil {
			mounted, checkErr := hostMountPresent(b.mountpoint)
			if checkErr != nil || mounted {
				return fmt.Errorf("vmm: unmount %s: %w", b.mountpoint, errors.Join(err, checkErr))
			}
		}
		// Remove the empty target before dropping the source permission reference.
		var removeErr error
		if !b.tracked {
			removeErr = removeResourcePath(b.mountpoint)
		} else if b.target != nil {
			removeErr = removeResourceFile(b.mountpoint, *b.target)
		}
		if removeErr != nil {
			return fmt.Errorf("remove bind target: %w", removeErr)
		}
		if !b.released {
			if err := v.releaseBindSource(b.source, b.file); err != nil {
				return err
			}
			v.mu.Lock()
			binds[i].released = true
			v.mu.Unlock()
		}
		if b.tracked {
			if err := v.retireResourceAsset(instance, b.mountpoint); err != nil {
				return err
			}
		}
		v.mu.Lock()
		v.bindMounts[instance] = binds[:i]
		v.mu.Unlock()
	}
	v.mu.Lock()
	delete(v.bindMounts, instance)
	// The drive's layer key is not a bind: cold boot records it before the
	// jail is made, and making the jail unmounts stale binds. Kill clears it.
	v.mu.Unlock()
	return nil
}

// setDriveBaseKey records the layer key instance's private drive started
// from; an empty key clears it.
func (v *JailerVMM) setDriveBaseKey(instance, key string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if key == "" {
		delete(v.driveBaseKeys, instance)
		return
	}
	if v.driveBaseKeys == nil {
		v.driveBaseKeys = make(map[string]string)
	}
	v.driveBaseKeys[instance] = key
}

func (v *JailerVMM) driveBaseKey(instance string) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.driveBaseKeys[instance]
}

func hostMountPresent(path string) (bool, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false, fmt.Errorf("read host mountinfo: %w", err)
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 5 && unescape.Replace(fields[4]) == path {
			return true, nil
		}
	}
	return false, nil
}

// ownChrootRoot hands the chroot root directory to the jailer uid so the jailed
// firecracker — which chroots into it and then runs unprivileged — can create the
// API socket there and, on Snapshot, write the mem/vmstate files it later exports.
func (v *JailerVMM) ownChrootRoot(root string, l Lease) error {
	parent := filepath.Dir(root)
	_ = os.Chmod(parent, 0o755)
	if err := chownJail(root, l.UID, l.GID); err != nil {
		return fmt.Errorf("vmm: chown chroot root: %w", err)
	}
	return nil
}

// waitReady probes the guest's routable identity for readiness.
//
// Legacy path (healthcheckPath == ""): bare TCP accept on :8080 — the
// pre-PR-D contract. The accept proves the customer app bound *something*
// on the inner port the portnorm ladder re-exposes on :8080 (ADR-009).
//
// PR-D path (healthcheckPath != "", issue #460 / ADR-053 / ADR-057):
// HTTP GET <healthcheckPath> against <HostIP>:8080; 2xx = ready, non-2xx
// or err = retry until readyTimeout (default 30s). The host probe target
// is always :8080 — ADR-009 + portnorm re-expose the customer bind on
// :8080 inside the guest, so the path is the customer's choice and the
// port is the host's choice. Wake must always work (ADR-005): a
// transient customer-app 500 must not wedge a wake, so we retry instead
// of fast-failing. The retry delay is 10ms, like the TCP and gRPC paths.
//
// The HTTP client is a per-VMM cached instance with a 2s per-probe
// timeout (bounded by the readyTimeout deadline). On a successful 2xx
// the body is discarded immediately — the probe is "alive enough to
// answer", not "shape-conformant".
//
// Error-explanations cluster (spec §6.4 amendment 1): when the
// deadline expires, the returned error is a typed *api.Problem
// carrying CodeAppNotListening (or CodeAppStartupTimeout for the
// HTTP-probe case) so schedd's engine can pass it through to
// gatewayd-internal unchanged and the CLI renderer pulls hint/why/
// fix from pkg/whycopy without re-classifying. The TCP probe that
// consistently hits ECONNREFUSED (the kernel-side "no listener")
// is the canonical app_not_listening detection; the HTTP probe that
// never returns 2xx is app_startup_timeout (the app may be up but
// the healthcheck is wrong — distinct failure).
func readyTimeoutFor(defaultTimeout time.Duration, startupDeadlineS ...int) time.Duration {
	if len(startupDeadlineS) > 0 && startupDeadlineS[0] > 0 {
		return time.Duration(startupDeadlineS[0]) * time.Second
	}
	return defaultTimeout
}

func (v *JailerVMM) waitReady(ctx context.Context, l Lease, healthcheckPath string, startupDeadlineS ...int) error {
	return v.waitReadyWithProbe(ctx, l, healthcheckPath, false, "", startupDeadlineS...)
}

func (v *JailerVMM) waitReadyWithProbe(ctx context.Context, l Lease, healthcheckPath string, healthcheckGRPC bool, healthcheckGRPCService string, startupDeadlineS ...int) (err error) {
	readyTimeout := readyTimeoutFor(v.readyTimeout, startupDeadlineS...)
	deadline := time.Now().Add(readyTimeout)
	// The readiness window starts after the guest booted, so the caller's own
	// deadline (the scheduler's cold-boot budget) can end first. Finish just
	// before it, so the caller receives why the app was not ready instead of
	// timing out itself (#5709).
	if callerDeadline, ok := ctx.Deadline(); ok && time.Until(callerDeadline) > 2*readinessAnswerMargin {
		if early := callerDeadline.Add(-readinessAnswerMargin); early.Before(deadline) {
			deadline = early
		}
	}
	addr := net.JoinHostPort(l.HostIP.String(), "8080")
	ctx, readinessSpan := pkgtrace.StartSpan(ctx, "guest.readiness",
		attribute.String("instance_id", l.Instance),
		attribute.Bool("healthcheck_configured", healthcheckPath != "" || healthcheckGRPC),
		attribute.Bool("healthcheck_grpc", healthcheckGRPC),
	)
	probeCount := 0
	defer func() {
		readinessSpan.SetAttributes(attribute.Int("probe_count", probeCount))
		if err != nil {
			readinessSpan.SetAttributes(attribute.String("outcome", "error"))
			readinessSpan.RecordError(err)
		} else {
			readinessSpan.SetAttributes(attribute.String("outcome", "ready"))
		}
		readinessSpan.End()
	}()
	// issue #517 / PR-C / ADR-064 — stamp the readiness probe start
	// so the wake.readiness_200 emit can carry the elapsed_ms
	// field. Keep it local: one JailerVMM serves many concurrent instances.
	readinessStartedAt := time.Now()
	// A guest that stops during startup (crash-looped workload, guest-init
	// exit) can never become ready: stop probing at once and report what the
	// workload printed instead of waiting out the whole startup deadline.
	ctx, stopGuestWatch := v.cancelOnGuestStop(ctx, l.Instance)
	defer stopGuestWatch()
	defer func() {
		if err != nil && errors.Is(context.Cause(ctx), errGuestStopped) && !v.guestStopRequested(l.Instance) {
			err = v.guestStoppedDuringStartup(l)
		}
	}()

	if healthcheckGRPC {
		conn, connErr := grpc.NewClient("passthrough:///"+addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if connErr != nil {
			return fmt.Errorf("vmm: create gRPC readiness client: %w", connErr)
		}
		defer func() { _ = conn.Close() }()
		responseCount := 0
		for {
			if ctxErr := ctx.Err(); ctxErr != nil {
				if errors.Is(ctxErr, context.DeadlineExceeded) {
					return grpcHealthcheckNotReadyProblem(l, healthcheckGRPCService, responseCount, readyTimeout)
				}
				return ctxErr
			}
			if time.Now().After(deadline) {
				return grpcHealthcheckNotReadyProblem(l, healthcheckGRPCService, responseCount, readyTimeout)
			}
			probeCount++
			probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			serving, probeErr := grpcHealthcheckProbe(probeCtx, conn, healthcheckGRPCService)
			cancel()
			if probeErr == nil {
				responseCount++
				if serving {
					v.emitReadiness200(ctx, l, "", probeCount, readinessStartedAt)
					return nil
				}
			}
			select {
			case <-ctx.Done():
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return grpcHealthcheckNotReadyProblem(l, healthcheckGRPCService, responseCount, readyTimeout)
				}
				return ctx.Err()
			case <-time.After(10 * time.Millisecond):
			}
		}
	}

	// Legacy TCP-accept readiness contract.
	if healthcheckPath == "" {
		dial := v.tcpReadinessDial
		if dial == nil {
			dial = net.DialTimeout
		}
		// Track ECONNREFUSED specifically across the loop — a
		// sustained ECONNREFUSED is the kernel's "no listener"
		// shibboleth for app_not_listening. Other transient
		// errors (timeout, EHOSTUNREACH) collapse to the generic
		// "not ready" message so we don't misclassify a slow
		// boot as a misconfigured listener.
		connRefusedCount := 0
		for {
			if ctxErr := ctx.Err(); ctxErr != nil {
				if errors.Is(ctxErr, context.DeadlineExceeded) {
					return v.notReadyProblem(l, healthcheckPath, connRefusedCount, readyTimeout)
				}
				return ctxErr
			}
			probeCount++
			conn, err := dial("tcp", addr, 200*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				v.emitReadiness200(ctx, l, healthcheckPath, probeCount, readinessStartedAt)
				return nil
			}
			// ECONNREFUSED on TCP dial = nothing is listening on
			// the port. Counts as the canonical
			// app_not_listening signal. Any other error (timeout,
			// host unreachable) means the network stack itself is
			// the problem — not the absence of a listener.
			if isConnRefusedErr(err) {
				connRefusedCount++
			}
			if time.Now().After(deadline) {
				return v.notReadyProblem(l, healthcheckPath, connRefusedCount, readyTimeout)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// PR-D HTTP GET probe. Reuse the cached client across probes —
	// the 10ms retry cadence would otherwise allocate a Transport on
	// every iteration. The host loop is bounded by ctx.Done() and
	// the deadline.
	client := v.healthcheckClient()
	var seen readinessObservation
	for {
		if ctx.Err() != nil {
			return v.readinessCutShort(ctx, l, healthcheckPath, seen, readyTimeout, readinessStartedAt)
		}
		if time.Now().After(deadline) {
			return v.healthcheckNotReadyProblem(l, healthcheckPath, seen, readyTimeout)
		}
		probeCount++
		if status, initialStatus, transportErr, probeErr := healthcheckProbeHTTPResult(ctx, client, addr, healthcheckPath); probeErr == nil {
			switch {
			case status/100 == 2:
				v.emitReadiness200(ctx, l, healthcheckPath, probeCount, readinessStartedAt)
				return nil
			case initialStatus > 0:
				seen.responses++
				seen.lastStatus = status
				seen.initialStatus = initialStatus
			case isConnRefusedErr(transportErr):
				seen.connRefused++
			case isNonHTTPReply(transportErr):
				seen.nonHTTP++
			}
		}
		select {
		case <-ctx.Done():
			return v.readinessCutShort(ctx, l, healthcheckPath, seen, readyTimeout, readinessStartedAt)
		case <-time.After(seen.nextProbeDelay()):
		}
	}
}

// Readiness probe cadence. While nothing listens a probe costs the guest a
// kernel RST, so it repeats every readinessProbeMinDelay to catch a fast boot.
// Once the app answers without being ready, every probe runs the app's own
// healthcheck on the guest's vCPU: production saw 1.3k-2.5k probes in a 30 s
// boot (~80/s), slowing the startup they wait for and, for a healthcheck that
// queries its database, issuing thousands of queries per cold boot
// (deploy-path review P8). The delay then doubles up to readinessProbeMaxDelay.
const (
	readinessProbeMinDelay = 10 * time.Millisecond
	readinessProbeMaxDelay = 100 * time.Millisecond
)

// nextProbeDelay is the wait before the next HTTP readiness probe.
func (o *readinessObservation) nextProbeDelay() time.Duration {
	if o.responses+o.nonHTTP == 0 {
		o.delay = readinessProbeMinDelay
		return o.delay
	}
	o.delay = min(max(o.delay*2, readinessProbeMinDelay), readinessProbeMaxDelay)
	return o.delay
}

// readinessAnswerMargin is how long before the caller's deadline a readiness
// wait gives up, leaving time for its answer to reach the caller.
const readinessAnswerMargin = time.Second

// readinessCutShort is the HTTP readiness result when the wait ends before its
// own deadline: the caller stopped the guest (the watchdog's cold-boot budget)
// or gave up. An app that already answered the healthcheck without a 2xx, or
// without HTTP, was not ready for that reason; say so instead of "context
// canceled". A release whose /healthz answered 503 was refused as
// cold_boot_timeout (#5709).
func (v *JailerVMM) readinessCutShort(ctx context.Context, l Lease, healthcheckPath string, seen readinessObservation, readyTimeout time.Duration, startedAt time.Time) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return v.healthcheckNotReadyProblem(l, healthcheckPath, seen, readyTimeout)
	}
	if seen.responses > 0 || seen.nonHTTP > 0 {
		return v.healthcheckNotReadyProblem(l, healthcheckPath, seen, time.Since(startedAt).Round(time.Second))
	}
	return ctx.Err()
}

func grpcHealthcheckProbe(ctx context.Context, conn *grpc.ClientConn, service string) (bool, error) {
	response, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{Service: service})
	if err != nil {
		return false, err
	}
	return response.GetStatus() == healthpb.HealthCheckResponse_SERVING, nil
}

func grpcHealthcheckNotReadyProblem(l Lease, service string, responseCount int, readyTimeout time.Duration) *api.Problem {
	serviceLabel := "overall server health"
	if service != "" {
		serviceLabel = fmt.Sprintf("service %q", service)
	}
	if responseCount > 0 {
		return api.NewProblem(422, api.CodeAppStartupTimeout,
			"app gRPC healthcheck did not become ready in time",
			fmt.Sprintf("startup_phase=handler_healthcheck: guest %s answered %d gRPC health probes for %s without SERVING before %s",
				l.Instance, responseCount, serviceLabel, readyTimeout))
	}
	return api.NewProblem(422, api.CodeAppStartupTimeout,
		"app did not become ready in time",
		fmt.Sprintf("startup_phase=guest_startup: guest %s never returned a SERVING status for gRPC health probe %s before %s",
			l.Instance, serviceLabel, readyTimeout))
}

// waitReadyOrCharacterized races the configured :8080 readiness probe with the
// guest's observed workload outcome. Bound server classes still have to pass
// the host probe. Declared jobs and workers may use a matching no-bind report
// as readiness; request and service modes may not. A terminal startup exit
// fails fast with the captured log tail instead of waiting for a misleading
// TCP timeout.
func (v *JailerVMM) waitReadyOrCharacterized(ctx context.Context, l Lease, healthcheckPath string, healthcheckGRPC bool, healthcheckGRPCService string, startupDeadlineS int, executionMode string, workerPushDelivery bool, receipt *characterizationReceipt) error {
	readyCtx, cancelReady := context.WithCancel(ctx)
	defer cancelReady()
	readyCh := make(chan error, 1)
	go func() {
		readyCh <- v.waitReadyWithProbe(readyCtx, l, healthcheckPath, healthcheckGRPC, healthcheckGRPCService, startupDeadlineS)
	}()

	receiptDone := receipt.done
	receiptReceived := false
	requiresCharacterization := executionModeRequiresCharacterization(executionMode)
	var characterizationDeadline <-chan time.Time
	if requiresCharacterization {
		timer := time.NewTimer(readyTimeoutFor(v.readyTimeout, startupDeadlineS))
		defer timer.Stop()
		characterizationDeadline = timer.C
	}
	for {
		select {
		case err := <-readyCh:
			if requiresCharacterization && err == nil {
				// A listening socket is neither success nor failure for an
				// explicitly declared no-bind workload. Its characterization
				// report is the authoritative readiness result.
				readyCh = nil
				continue
			}
			if err == nil {
				return nil
			}
			// Respect the configured startup deadline. If the report became
			// available at the same instant, prefer its terminal job/worker or
			// startup-failure outcome; otherwise the readiness timeout wins.
			if receiptDone != nil {
				select {
				case <-receiptDone:
					receiptReceived = true
				default:
				}
			}
			if receiptReceived && receipt.err == nil {
				if terminal, outcomeErr := characterizationBootOutcome(receipt.report, executionMode, workerPushDelivery); terminal {
					return outcomeErr
				}
				if mismatchErr := characterizationReadinessMismatch(receipt.report, executionMode, err); mismatchErr != nil {
					return mismatchErr
				}
				if loopbackErr := loopbackBindProblem(receipt.report, err); loopbackErr != nil {
					return loopbackErr
				}
				if portErr := portMismatchProblem(receipt.report, l.AppPort, err); portErr != nil {
					return portErr
				}
			}
			return err
		case <-receiptDone:
			receiptDone = nil
			receiptReceived = true
			if receipt.err != nil {
				if requiresCharacterization {
					if v.guestExitedWithin(l.Instance, guestExitReportGrace) {
						return v.guestStoppedDuringStartup(l)
					}
					return fmt.Errorf("execution mode %q requires a valid characterization report: %w", executionMode, receipt.err)
				}
				continue
			}
			if terminal, outcomeErr := characterizationBootOutcome(receipt.report, executionMode, workerPushDelivery); terminal {
				return outcomeErr
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-characterizationDeadline:
			if v.guestExitedWithin(l.Instance, 0) {
				return v.guestStoppedDuringStartup(l)
			}
			return fmt.Errorf("execution mode %q did not produce a valid characterization report before the startup deadline", executionMode)
		}
	}
}

func characterizationBootOutcome(report api.CharacterizationReport, executionMode string, workerPushDelivery bool) (bool, error) {
	if report.ObservedPort == 0 && report.ExitCode > 0 {
		tail := []rune(strings.TrimSpace(report.LogTail))
		if len(tail) > 4096 {
			tail = tail[len(tail)-4096:]
		}
		detail := fmt.Sprintf("workload exited with code %d during startup", report.ExitCode)
		if len(tail) > 0 {
			detail += ": " + string(tail)
		}
		return true, startupCrashProblem(report.LogTail, detail)
	}

	switch executionMode {
	case "":
		// Rolling-upgrade compatibility: older callers did not declare a mode,
		// so retain the authoritative host inference introduced by ADR-051.
		return report.ObservedClass == "job" || report.ObservedClass == "worker", nil
	case api.ExecutionModeRequest, api.ExecutionModeService:
		// Only the server probe can make these modes ready. A no-bind report
		// enriches a later readiness failure but does not shorten the caller's
		// configured startup window.
	case api.ExecutionModeWorker:
		switch report.ObservedClass {
		case "worker":
			return true, nil
		case "http":
			// Push deliveries are private HTTP POSTs to the worker's port,
			// so a push-bound worker's listener is its delivery contract.
			if workerPushDelivery {
				return true, nil
			}
			return true, executionModeConflict(executionMode, report)
		case "job", "graphql", "grpc":
			return true, executionModeConflict(executionMode, report)
		}
	case api.ExecutionModeJob:
		switch report.ObservedClass {
		case "job":
			return true, nil
		case "worker", "http", "graphql", "grpc":
			return true, executionModeConflict(executionMode, report)
		}
	default:
		return true, fmt.Errorf("unsupported execution mode %q", executionMode)
	}
	return false, nil
}

// executionModeConflict is the customer's declared mode disagreeing with what
// the workload did at startup: a worker that bound a port or exited, a job
// that served. production-us hunt #10 (H10-135): the plain error surfaced as
// "internal", so the status page counted it as a platform failure and the
// owner got no stable code.
func executionModeConflict(executionMode string, report api.CharacterizationReport) error {
	return api.NewProblem(422, api.CodeExecutionModeConflict, "execution mode conflicts with the app's behavior",
		api.ExecutionModeConflict{Mode: executionMode, Class: report.ObservedClass, Port: report.ObservedPort, ExitCode: report.ExitCode}.Detail())
}

// loopbackBindProblem names a readiness failure whose only observed listener
// is bound to loopback: the gateway reaches the guest at 10.0.0.2 (ADR-009),
// so the app can never answer. Spec §6.4 amendment 1 promises
// app_loopback_bound from the characterization's listening_addrs, but the
// refused probes surfaced as app_not_listening (production-us hunt #9: a Node
// app on 127.0.0.1 waited out the 2 min deadline). Only a readiness failure is
// reclassified; the report names the first listener only, so a loopback
// socket alone never fails a boot.
func loopbackBindProblem(report api.CharacterizationReport, readinessErr error) error {
	if p := api.AsProblem(readinessErr); p == nil || p.Code != api.CodeAppNotListening || report.ObservedPort <= 0 || len(report.ListeningAddrs) == 0 {
		return nil
	}
	for _, addr := range report.ListeningAddrs {
		if !loopbackListenAddr(addr) {
			return nil
		}
	}
	return api.NewProblem(422, api.CodeAppLoopbackBound, "app bound to loopback",
		fmt.Sprintf("startup_phase=handler_boot: the app listens on %s, which the gateway cannot reach; bind 0.0.0.0 (or ::) instead (%s)",
			strings.Join(report.ListeningAddrs, ", "), readinessErr))
}

// portMismatchProblem names the port an app listens on when readiness found
// nothing on the port the host routes to. Production apps listen on $PORT
// (ADR-1170); since ADR-051's 2026-10-25 amendment no guest rescues another
// port, and "the app never listened" alone sent customers looking for a
// crash. Characterization reports the routed port whenever the app listens
// on it, so a different observed port means the app does not. The detail
// leaves out the probe's "on :N got ECONNREFUSED (... deadline=...)" text:
// the CLI reads that as an app that started too slowly and rewrites the hint.
func portMismatchProblem(report api.CharacterizationReport, appPort int, readinessErr error) error {
	if appPort <= 0 {
		appPort = api.DefaultAppPort
	}
	if p := api.AsProblem(readinessErr); p == nil || p.Code != api.CodeAppNotListening || report.ObservedPort <= 0 || report.ObservedPort == appPort {
		return nil
	}
	return api.NewProblem(422, api.CodeAppNotListening, "app listens on a different port",
		fmt.Sprintf("startup_phase=handler_boot: the app listens on port %d, but this deployment routes to port %d ($PORT). Listen on $PORT, or declare port %d: hosting.port in gregale.yaml, or overrides.port for an image deployment",
			report.ObservedPort, appPort, report.ObservedPort))
}

// loopbackListenAddr reports a host:port bound to a loopback address. An
// unparsable address is not evidence of a loopback bind.
func loopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func characterizationReadinessMismatch(report api.CharacterizationReport, executionMode string, readinessErr error) error {
	switch executionMode {
	case api.ExecutionModeRequest, api.ExecutionModeService:
		if report.ObservedClass == "job" || report.ObservedClass == "worker" {
			return fmt.Errorf("execution mode %q requires a listening server; characterization observed %q (port=%d, exit_code=%d): %w", executionMode, report.ObservedClass, report.ObservedPort, report.ExitCode, readinessErr)
		}
	}
	return nil
}

// errGuestStopped is the readiness context's cancel cause when the
// Firecracker process of the instance exits before the guest became ready.
var errGuestStopped = errors.New("guest stopped during startup")

// cancelOnGuestStop derives a context that is cancelled with errGuestStopped
// when the instance's Firecracker process exits. production-us hunt #8: a
// public nginx image crash-looped and guest-init exited (kernel panic) 1.5 s
// after boot, yet readiness probed the dead guest for its full 2-minute
// deadline and then reported "app_not_listening" with no app output.
func (v *JailerVMM) cancelOnGuestStop(ctx context.Context, instance string) (context.Context, func()) {
	v.mu.Lock()
	rec := v.recs[instance]
	v.mu.Unlock()
	if rec == nil || rec.done == nil {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancelCause(ctx)
	stop := make(chan struct{})
	go func() {
		select {
		case <-rec.done:
			cancel(errGuestStopped)
		case <-stop:
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		close(stop)
		cancel(nil)
	}
}

// guestExitReportGrace bounds how long a failed characterization receipt
// waits for the Firecracker exit that usually follows a guest-init exit
// (kernel panic, then VMM stop, ~1 s later).
const guestExitReportGrace = 2 * time.Second

// NoteWorkloadOOM records a guest's workload OOM report (ADR-121) for the
// instance's startup classification. Reports for unknown instances are ignored.
func (v *JailerVMM) NoteWorkloadOOM(instance string, peakMB, planMB int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if rec := v.recs[instance]; rec != nil {
		rec.oomKilled, rec.oomPeakMB, rec.oomPlanMB = true, peakMB, planMB
	}
}

// StartupOOMKilled reports whether the guest has reported a workload OOM kill
// (ADR-121) for instance. Read when a wake completes: a kill reported before
// the wake returns means the app's own memory exhaustion is part of the wake
// latency, so the gateway keeps that wake out of the platform wake SLO.
func (v *JailerVMM) StartupOOMKilled(instance string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	rec := v.recs[instance]
	return rec != nil && rec.oomKilled
}

// startupOOMProblem explains a failed startup as app_runtime_oom when the
// guest reported that the kernel killed a workload process for memory before
// readiness (ADR-121 amendment). It returns nil when no OOM was reported.
func (v *JailerVMM) startupOOMProblem(l Lease) *api.Problem {
	v.mu.Lock()
	rec := v.recs[l.Instance]
	killed := rec != nil && rec.oomKilled
	var peakMB, planMB int
	if killed {
		peakMB, planMB = rec.oomPeakMB, rec.oomPlanMB
	}
	v.mu.Unlock()
	if !killed {
		return nil
	}
	detail := "the kernel killed the app for running out of memory before it became ready"
	switch {
	case peakMB > 0 && planMB > 0:
		detail += fmt.Sprintf(" (peak %d MB, plan %d MB)", peakMB, planMB)
	case peakMB > 0:
		detail += fmt.Sprintf(" (peak %d MB)", peakMB)
	}
	var lines []string
	if ring := v.LogRing(l.Instance); ring != nil {
		for _, line := range ring.Snapshot(1) {
			lines = append(lines, line.Line)
		}
	}
	if tail := workloadOutputTail(lines, 20); tail != "" {
		detail += ": " + tail
	}
	return api.NewProblem(422, api.CodeAppRuntimeOOM, "app ran out of memory during startup", detail)
}

// guestExitedWithin reports whether the instance's Firecracker process exited
// on its own, waiting at most grace. production-us hunt #8: a worker whose
// command crash-looped surfaced only "requires a valid characterization
// report: context deadline exceeded" because the receipt failed first; the
// workload's own error was in the console tail (H8-20).
func (v *JailerVMM) guestExitedWithin(instance string, grace time.Duration) bool {
	v.mu.Lock()
	rec := v.recs[instance]
	v.mu.Unlock()
	if rec == nil || rec.done == nil {
		return false
	}
	if grace <= 0 {
		select {
		case <-rec.done:
			return !v.guestStopRequested(instance)
		default:
			return false
		}
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-rec.done:
		return !v.guestStopRequested(instance)
	case <-timer.C:
		return false
	}
}

// guestStopRequested reports whether vmmd itself stopped the instance (an
// explicit destroy owns that exit and its error).
func (v *JailerVMM) guestStopRequested(instance string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	rec := v.recs[instance]
	return rec != nil && rec.stopping
}

// guestStoppedDuringStartup reports a guest that stopped before readiness,
// with the workload's own last output lines, in the same form as a
// characterization report of a workload that exited during startup.
func (v *JailerVMM) guestStoppedDuringStartup(l Lease) error {
	return v.guestStopped(l, fmt.Sprintf("workload stopped during startup (guest %s exited before becoming ready)", l.Instance))
}

// ExplainGuestStop reports a guest that passed readiness and then stopped
// before its wake finished, from the workload's own output, the way
// guestStoppedDuringStartup reports one that stopped before readiness. Hunt
// 34 H34-35: a crash-looping essential companion ended guest-init just after
// the main workload answered its readiness probe, and the deploy failed with
// "apply current app CPU policy: … connection refused" and none of the
// companion's output.
func (v *JailerVMM) ExplainGuestStop(l Lease) error {
	v.mu.Lock()
	rec := v.recs[l.Instance]
	v.mu.Unlock()
	if rec != nil && rec.done != nil {
		select {
		case <-rec.done:
			// The tailer copies the guest's last lines into the ring once
			// the process has exited.
			v.awaitConsoleDrain(l.Instance, rec)
		default:
		}
	}
	err := v.guestStopped(l, fmt.Sprintf("workload stopped during startup (guest %s exited after becoming ready)", l.Instance))
	if api.AsProblem(err) != nil {
		return err
	}
	// The guest passed readiness, so its init, overlay and the app all ran;
	// guest-init then exited cleanly, which it does when the supervisor
	// returns. A workload that exits with status 0 is not restarted and
	// prints no restart marker, so this read as an internal platform failure
	// and the customer got no app code or logs hint (deploy-path review P4,
	// production h35-comp 2026-11-13: the app exited 0 without listening).
	return startupCrashProblem("", err.Error()+"; the app's process exited after it became ready (a clean exit is not restarted). Keep the server process running in the foreground")
}

func (v *JailerVMM) guestStopped(l Lease, detail string) error {
	var lines []string
	if ring := v.LogRing(l.Instance); ring != nil {
		// Seq starts at 1; Snapshot(0) means "tail from now" and returned
		// nothing, so the crash output never reached the customer
		// (production-us hunt #9, H9-91).
		for _, line := range ring.Snapshot(1) {
			lines = append(lines, line.Line)
		}
	}
	if tail := workloadOutputTail(lines, 20); tail != "" {
		detail += ": " + tail
	}
	// Only guest-init's supervisor output proves the customer's workload ran
	// and exited. Without it the guest itself failed (overlay, pivot, init),
	// which stays a platform failure (production-us hunt #9, H9-106).
	if supervisedWorkloadExited(lines) {
		return startupCrashProblem(strings.Join(lines, "\n"), detail+cleanExitHint(lines))
	}
	// guest-init exits with status 0 only when its supervisor returned nil:
	// the workload exited 0 and was not restarted. A guest failure (overlay,
	// pivot, init) exits 1, and a stop vmmd asked for never reaches here.
	// guest-init's own clean-exit line can still be missing: until guest-init
	// drained the console before every exit, the kernel's panic dump cut it to
	// "guest-init: app " (coding-agent eval 2026-11-17, a FastAPI source build
	// whose start command was `python main.py`).
	if v.guestInitExitedCleanly(l.Instance) {
		return startupCrashProblem(strings.Join(lines, "\n"), detail+cleanExitDetail)
	}
	return errors.New(detail)
}

// guestInitExitedCleanly reports whether the instance's unfiltered console
// shows guest-init (PID 1) exiting with status 0. The customer log ring drops
// the kernel's panic lines, so this reads the console file.
func (v *JailerVMM) guestInitExitedCleanly(instance string) bool {
	v.mu.Lock()
	rec := v.recs[instance]
	v.mu.Unlock()
	if rec == nil || rec.consolePath == "" {
		return false
	}
	status, ok := guestInitWaitStatus(consoleTail(rec.consolePath))
	return ok && status == 0
}

// startupCrashProblem names a workload that exited during startup. A
// function whose init hook failed says so in its output, and gets its own
// code (ADR-20261110190000).
func startupCrashProblem(output, detail string) *api.Problem {
	if strings.Contains(output, api.FunctionInitFailedMarker) {
		return api.NewProblem(422, api.CodeFunctionInitFailed, "function init failed", detail)
	}
	return api.NewProblem(422, api.CodeAppStartupCrash, "app exited during startup", detail)
}

// supervisedWorkloadMarkers are guest-init's own console lines for a
// supervised workload that exited: each restart, and the final crash-loop or
// exhausted restart budget (guest/init/supervise.go, main_linux.go,
// workload_linux.go).
var supervisedWorkloadMarkers = []string{
	"guest-init: app restart (",
	"guest-init: main restart (",
	"app crash-looped after ",
	"app restart budget exhausted",
	// A companion's restarts: "guest-init: sidecar echo crashed (restart 1/3): …".
	" crashed (restart ",
	// A workload that exited 0 and was not restarted (deploy-path review P4;
	// prod test 2026-11-15: an app that exits without listening failed its
	// deploy as internal). guest/init main_linux.go, workload_linux.go.
	guestCleanExitMarker,
}

// guestCleanExitMarker is the shared tail of guest-init's clean-exit lines
// ("guest-init: app exited cleanly (status 0, policy=on-failure); …").
const guestCleanExitMarker = " exited cleanly (status 0, policy="

// cleanExitDetail explains a workload that ended on its own with status 0.
const cleanExitDetail = "; " + api.StartupCleanExitMarker + ". Keep the server process running in the foreground and listening on $PORT"

// cleanExitHint is cleanExitDetail when guest-init's clean-exit line is among
// lines.
func cleanExitHint(lines []string) string {
	for _, line := range lines {
		if strings.Contains(line, guestCleanExitMarker) {
			return cleanExitDetail
		}
	}
	return ""
}

func supervisedWorkloadExited(lines []string) bool {
	for _, line := range lines {
		for _, marker := range supervisedWorkloadMarkers {
			if strings.Contains(line, marker) {
				return true
			}
		}
	}
	return false
}

// kernelLogLine matches guest kernel messages ("[    1.445781] ...") that the
// serial console interleaves with workload output.
var kernelLogLine = regexp.MustCompile(`^\[\s*\d+\.\d+\]`)

// workloadOutputTail keeps the last max non-empty lines that are not guest
// kernel messages (a guest-init exit ends in a kernel panic trace that would
// otherwise push the workload's own error out of the tail).
func workloadOutputTail(lines []string, max int) string {
	kept := make([]string, 0, max)
	for i := len(lines) - 1; i >= 0 && len(kept) < max; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || kernelLogLine.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	tail := []rune(strings.Join(kept, "\n"))
	if len(tail) > 4096 {
		tail = tail[len(tail)-4096:]
	}
	return string(tail)
}

// guestAppPort is the port the host routes the app's traffic and readiness
// probe to: the deployment's port, or api.DefaultAppPort.
func (l Lease) guestAppPort() int {
	if l.AppPort < 1 || l.AppPort > 65535 {
		return api.DefaultAppPort
	}
	return l.AppPort
}

// notReadyProblem shapes the deadline-expired error from the TCP
// probe path. When every probe hit ECONNREFUSED, the kernel is
// telling us nothing is listening — the canonical
// app_not_listening. When a mix of errors occurred (or no probes
// landed), we fall through to app_startup_timeout (the app may be
// booting, but we waited the full window).
//
// The detail names the routed port in the "on :N got ECONNREFUSED"
// form the CLI reads to explain a startup deadline. It used to say
// ":8080" whatever port the deployment routed to.
func (v *JailerVMM) notReadyProblem(l Lease, healthcheckPath string, connRefusedCount int, timeout ...time.Duration) *api.Problem {
	readyTimeout := v.readyTimeout
	if len(timeout) > 0 && timeout[0] > 0 {
		readyTimeout = timeout[0]
	}
	if connRefusedCount > 0 {
		return api.NewProblem(422, api.CodeAppNotListening,
			"no process listening on $PORT",
			fmt.Sprintf("startup_phase=handler_boot: readiness probe on :%d got ECONNREFUSED (refused_count=%d, deadline=%s, instance=%s)",
				l.guestAppPort(), connRefusedCount, readyTimeout, l.Instance))
	}
	return api.NewProblem(422, api.CodeAppStartupTimeout,
		"app did not become ready in time",
		fmt.Sprintf("guest %s not ready after %s: startup_phase=guest_startup; no readiness connection was accepted", l.Instance, readyTimeout))
}

// readinessObservation summarizes the HTTP readiness probes of one wake.
// responses counts real HTTP answers; connRefused counts probes nothing
// accepted; nonHTTP counts connections the app accepted and answered with
// bytes that are not HTTP. A transport failure is never an answer (H4-21: a
// crashed app was reported as "answered 348 readiness probes without a 2xx").
type readinessObservation struct {
	responses, lastStatus, initialStatus, connRefused, nonHTTP int
	// delay is the current wait between probes (nextProbeDelay).
	delay time.Duration
}

// isNonHTTPReply reports a probe the app accepted and answered with something
// other than an HTTP response, such as a raw TCP service's own protocol.
// net/http reports these as "malformed HTTP response", "... status code" or
// "... version".
func isNonHTTPReply(err error) bool {
	return err != nil && strings.Contains(err.Error(), "malformed HTTP ")
}

// healthcheckNotReadyProblem distinguishes a reachable handler returning an
// unhealthy status from an app that never listened and from a guest/network
// path that never answered at all.
func (v *JailerVMM) healthcheckNotReadyProblem(l Lease, healthcheckPath string, seen readinessObservation, readyTimeout time.Duration) *api.Problem {
	healthcheckPath = startupprobe.DiagnosticPath(healthcheckPath)
	if healthcheckPath == "" {
		healthcheckPath = "<unavailable>"
	}
	if seen.responses > 0 {
		outcome := fmt.Sprintf("last status %d", seen.lastStatus)
		if seen.lastStatus == 0 {
			outcome = "no final HTTP response"
		}
		detail := fmt.Sprintf("startup_phase=handler_healthcheck: guest %s answered %d readiness probes at %s without a 2xx response (%s) before %s",
			l.Instance, seen.responses, healthcheckPath, outcome, readyTimeout)
		if seen.initialStatus != 0 {
			detail += fmt.Sprintf("; initial probe status %d", seen.initialStatus)
		}
		return api.NewProblem(422, api.CodeAppStartupTimeout, "app healthcheck did not become ready in time", detail)
	}
	// Checked before connRefused: the refusals came before the app bound
	// its port, so "never listened" would be false.
	if seen.nonHTTP > 0 {
		return api.NewProblem(422, api.CodeAppStartupTimeout,
			"app did not answer its HTTP healthcheck",
			fmt.Sprintf("startup_phase=handler_healthcheck: guest %s accepted %d readiness probes GET %s on :%d but answered without HTTP before %s; a raw TCP service declares that port as a TCP listener and sets no health path",
				l.Instance, seen.nonHTTP, healthcheckPath, l.guestAppPort(), readyTimeout))
	}
	if seen.connRefused > 0 {
		return api.NewProblem(422, api.CodeAppNotListening,
			"no process listening on $PORT",
			fmt.Sprintf("startup_phase=handler_boot: readiness probe GET %s on :%d got ECONNREFUSED (refused_count=%d, deadline=%s, instance=%s); the app never listened or exited during startup",
				healthcheckPath, l.guestAppPort(), seen.connRefused, readyTimeout, l.Instance))
	}
	return api.NewProblem(422, api.CodeAppStartupTimeout,
		"app did not become ready in time",
		fmt.Sprintf("startup_phase=guest_startup: guest %s never answered readiness probe %s before %s",
			l.Instance, healthcheckPath, readyTimeout))
}

// isConnRefusedErr returns true when the dial error is the kernel's
// ECONNREFUSED. The stdlib wraps the underlying syscall errno so we
// match on the literal string — portable across Linux/macOS, no
// platform-specific syscall import needed. Other errors (timeout,
// host unreachable, network unreachable) are deliberately excluded:
// they don't mean "no listener", they mean "the network path is
// broken", and classifying them as app_not_listening would mislead
// the customer into debugging their bind address when the real
// problem is a broken netns.
func isConnRefusedErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "connection refused")
}

// emitReadiness200 (issue #517 / PR-C / ADR-064) is the canonical
// wake.readiness_200 emit. Called once per waitReady on the first
// 2xx probe (or the first successful TCP-accept on the legacy
// path). The wake_id is recovered from the wire envelope on the
// supplied ctx (the schedd engine stamped it on bootCtx before
// calling vmmd, per issue #517 PR-A). The vmmd emit is the
// canonical source of truth for the readiness moment — the
// timeline endpoint joins this row to wake.boot_started (schedd)
// and wake.boot_completed (schedd) under the same wake_id.
func (v *JailerVMM) emitReadiness200(ctx context.Context, l Lease, healthcheckPath string, probeCount int, startedAt time.Time) {
	if v.events == nil {
		return
	}
	var wakeID, appID, nodeID string
	if fields, ok := wire.FromContext(ctx); ok {
		wakeID = fields.WakeID
		appID = fields.AppID
		// The scheduler's canonical wake envelope carries placement identity
		// through every vmmd route, including restore and recreated instances.
		nodeID = fields.NodeID
	}
	now := time.Now()
	elapsed := now.Sub(startedAt)
	v.events.EmitAsync(ctx, events.Readiness200{
		EmitAt:          now.UTC(),
		WakeID:          wakeID,
		AppID:           appID,
		InstanceID:      l.Instance,
		NodeID:          nodeID,
		HealthcheckPath: healthcheckPath,
		ProbeCount:      probeCount,
		ElapsedMs:       elapsed.Milliseconds(),
	})
}

// emitRestoreBreakdown writes the vmmd-side restore phases to the same
// wake-timeline stream as readiness_200. Restore is also used by focused
// tests and a few operator paths without a wake envelope, so those calls
// deliberately remain log-only rather than creating an unjoinable event.
func (v *JailerVMM) emitRestoreBreakdown(ctx context.Context, l Lease, at time.Time, b restoreTimingBreakdown) {
	if v.events == nil {
		return
	}
	fields, ok := wire.FromContext(ctx)
	if !ok || fields.WakeID == "" {
		return
	}
	v.events.EmitAsync(ctx, events.RestoreBreakdown{
		EmitAt:               at.UTC(),
		WakeID:               fields.WakeID,
		AppID:                fields.AppID,
		InstanceID:           l.Instance,
		LeaseAcquireMs:       b.Prepare.LeaseAcquireMs,
		EnvPrepareMs:         b.Prepare.EnvPrepareMs,
		PreNetworkMs:         b.Prepare.PreNetworkMs,
		SetupNetworkMs:       b.Prepare.SetupNetworkMs,
		BackingCheckMs:       b.Prepare.Backing.TotalMs,
		BackingSidecarMs:     b.Prepare.Backing.SidecarMs,
		BackingFetchMs:       b.Prepare.Backing.FetchMs,
		BackingHashMs:        b.Prepare.Backing.HashMs,
		RestoreGateWaitMs:    b.RestoreGateWaitMs,
		ChrootMs:             b.ChrootMs,
		MaterializeMemMs:     b.MaterializeMemMs,
		MaterializeVMStateMs: b.MaterializeVMStateMs,
		ResolveImagesMs:      b.ResolveImagesMs,
		StageDrivesMs:        b.StageDrivesMs,
		StagePreBootFilesMs:  b.StagePreBootFilesMs,
		StageSnapshotMs:      b.StageSnapshotMs,
		HelperMs:             b.HelperMs,
		StartJailerMs:        b.StartJailerMs,
		BindTunMs:            b.BindTunMs,
		LoadSnapshotMs:       b.LoadSnapshotMs,
		ResumeHookMs:         b.ResumeHookMs,
		WaitReadyMs:          b.WaitReadyMs,
		TotalMs:              b.TotalMs,
		ResolveArtifacts:     eventRestoreArtifactTimings(b.ResolveArtifacts),
	})
}

// emitColdBootCPU records the temporary startup allowance at readiness, or
// immediately after quota restoration when no tail is needed. Operator calls
// without a wake envelope remain log-only so the timeline has no unjoinable row.
func (v *JailerVMM) emitColdBootCPU(ctx context.Context, l Lease, at time.Time, event events.ColdBootCPU) {
	if v.events == nil {
		return
	}
	fields, ok := wire.FromContext(ctx)
	if !ok || fields.WakeID == "" {
		return
	}
	event.EmitAt = at.UTC()
	event.WakeID = fields.WakeID
	event.AppID = fields.AppID
	event.InstanceID = l.Instance
	v.events.EmitAsync(ctx, event)
}

// emitColdBootBreakdown writes the complete vmmd-side cold-boot phases to the
// wake timeline. Calls without a wake envelope remain log-only so the event
// store never receives a row that cannot be correlated to a customer wake.
func (v *JailerVMM) emitColdBootBreakdown(ctx context.Context, l Lease, at time.Time, b coldBootTimingBreakdown) {
	if v.events == nil {
		return
	}
	fields, ok := wire.FromContext(ctx)
	if !ok || fields.WakeID == "" {
		return
	}
	v.events.EmitAsync(ctx, events.ColdBootBreakdown{
		EmitAt:           at.UTC(),
		WakeID:           fields.WakeID,
		AppID:            fields.AppID,
		InstanceID:       l.Instance,
		BackingCheckMs:   b.Backing.TotalMs,
		BackingSidecarMs: b.Backing.SidecarMs,
		BackingFetchMs:   b.Backing.FetchMs,
		BackingHashMs:    b.Backing.HashMs,
		ResolveImagesMs:  b.ResolveImagesMs,
		ChrootMs:         b.ChrootMs,
		ProvisionMs:      b.ProvisionMs,
		StageRuntimeMs:   b.StageRuntimeMs,
		PrepareConfigMs:  b.PrepareConfigMs,
		HelperMs:         b.HelperMs,
		StartJailerMs:    b.StartJailerMs,
		BindTunMs:        b.BindTunMs,
		CgroupMs:         b.CgroupMs,
		WriteConfigMs:    b.WriteConfigMs,
		WaitReadyMs:      b.WaitReadyMs,
		QuotaRestoreMs:   b.QuotaRestoreMs,
		TotalMs:          b.TotalMs,
		ResolveArtifacts: eventColdBootArtifactTimings(b.ResolveArtifacts),
	})
}

const slowColdBootBreakdownThreshold = 5 * time.Second

func (v *JailerVMM) logColdBootBreakdown(ctx context.Context, l Lease, b coldBootTimingBreakdown) {
	var wakeID string
	if fields, ok := wire.FromContext(ctx); ok {
		wakeID = fields.WakeID
	}
	attrs := []any{
		"wake_id", wakeID,
		"instance", l.Instance,
		"resolve_images_ms", b.ResolveImagesMs,
		"resolve_artifacts", b.ResolveArtifacts,
		"chroot_ms", b.ChrootMs,
		"provision_ms", b.ProvisionMs,
		"stage_runtime_ms", b.StageRuntimeMs,
		"prepare_config_ms", b.PrepareConfigMs,
		"helper_ms", b.HelperMs,
		"start_jailer_ms", b.StartJailerMs,
		"bind_tun_ms", b.BindTunMs,
		"cgroup_ms", b.CgroupMs,
		"write_config_ms", b.WriteConfigMs,
		"wait_ready_ms", b.WaitReadyMs,
		"quota_restore_ms", b.QuotaRestoreMs,
		"total_ms", b.TotalMs,
	}
	attrs = append(attrs, b.Backing.attrs()...)
	if time.Duration(b.TotalMs)*time.Millisecond >= slowColdBootBreakdownThreshold {
		slog.Default().Warn("slow cold boot timing breakdown", attrs...)
		return
	}
	slog.Default().Debug("cold boot timing breakdown", attrs...)
}

func eventRestoreArtifactTimings(timings []restoreArtifactTiming) []events.RestoreArtifactResolution {
	resolved := make([]events.RestoreArtifactResolution, len(timings))
	for i := range timings {
		resolved[i] = events.RestoreArtifactResolution{
			Artifact:   timings[i].Artifact,
			Source:     timings[i].Source,
			DurationMs: timings[i].DurationMs,
			Bytes:      timings[i].Bytes,
		}
	}
	return resolved
}

func eventColdBootArtifactTimings(timings []coldBootArtifactTiming) []events.ColdBootArtifactResolution {
	resolved := make([]events.ColdBootArtifactResolution, len(timings))
	for i := range timings {
		resolved[i] = events.ColdBootArtifactResolution{
			Artifact:   timings[i].Artifact,
			Source:     timings[i].Source,
			DurationMs: timings[i].DurationMs,
			Bytes:      timings[i].Bytes,
		}
	}
	return resolved
}

// healthcheckProbe issues a single GET against
// `http://<addr><healthcheckPath>` via client. Returns (true, nil)
// on a 2xx response, (false, nil) on any non-2xx, transport error,
// or context cancel — the caller decides what to do with a
// "not-yet-2xx" answer (the waitReady loop treats it as a retry
// trigger). Extracted so unit tests can drive the probe against a
// httptest.Server on an ephemeral port instead of contending for
// the literal `:8080` the production loop pins.
//
// addr must be the output of net.JoinHostPort (host:port, no
// scheme); healthcheckPath must start with `/` (DTO validator
// guarantees this in production).
func healthcheckProbe(ctx context.Context, client *http.Client, addr, healthcheckPath string) (bool, error) {
	status, _, err := healthcheckProbeResult(ctx, client, addr, healthcheckPath)
	return status/100 == 2, err
}

// healthcheckProbeResult is one readiness GET. status is 0 when no HTTP
// response arrived, and transportErr then says why; err aborts the loop.
func healthcheckProbeResult(ctx context.Context, client *http.Client, addr, healthcheckPath string) (status int, transportErr, err error) {
	status, _, transportErr, err = healthcheckProbeHTTPResult(ctx, client, addr, healthcheckPath)
	return
}

// healthcheckProbeHTTPResult keeps the final response for the existing readiness
// decision, and the response to the original request for path/status evidence.
// A redirect's status must not be attributed to its destination or vice versa.
func healthcheckProbeHTTPResult(ctx context.Context, client *http.Client, addr, healthcheckPath string) (status, initialStatus int, transportErr, err error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+healthcheckPath, nil)
	if err != nil {
		return 0, 0, nil, err
	}
	applyProbeHost(req)
	// Capture the first response before net/http follows a redirect. The call
	// can later fail without a response, even though the original URL replied.
	// Copy the client per call; its transport, timeout and redirect policy remain
	// the same and concurrent readiness probes never share captured state.
	probeClient := *client
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	recorder := startupProbeTransport{next: transport}
	probeClient.Transport = &recorder
	resp, err := probeClient.Do(req)
	if err != nil {
		// Transport error (connection refused, dial timeout,
		// EOF) — the waitReady loop treats (false, nil) as
		// "retry until deadline". Surfacing err here would
		// abort the loop on the first transient transport
		// hiccup, contradicting ADR-005's "wake must always
		// work" stance (a guest that hasn't bound its port
		// yet looks identical to a guest whose netns blew
		// away mid-probe — both must be retried).
		return 0, recorder.initialStatus, err, nil
	}
	// Drain the body (capped) before close so the app finishes its
	// response and closes the connection itself (the readiness
	// client sends Connection: close), rather than seeing vmmd
	// reset it mid-write. The 64 KiB cap is a safety net —
	// production customers' healthcheck responses are status-only
	// — but bounded drain is required so a misbehaving runner that
	// streams a 1 GB body can't OOM the host.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	return resp.StatusCode, recorder.initialStatus, nil, nil
}

type startupProbeTransport struct {
	next          http.RoundTripper
	initialStatus int
}

func (p *startupProbeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := p.next.RoundTrip(req)
	if p.initialStatus == 0 && err == nil && resp != nil {
		p.initialStatus = resp.StatusCode
	}
	return resp, err
}

// healthcheckClient returns the per-VMM *http.Client used by the
// PR-D waitReady HTTP probe. A single client with a 2s per-probe
// timeout is reused across probes (the 200ms loop cadence would
// otherwise allocate a Transport on every iteration). Nil-safe:
// returns a fresh client when the receiver or the cache is nil.
func (v *JailerVMM) healthcheckClient() *http.Client {
	if v == nil {
		return newHealthcheckClient()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.hcClient == nil {
		v.hcClient = newHealthcheckClient()
	}
	return v.hcClient
}

// newHealthcheckClient builds the readiness probe client. Keep-alive is off:
// each probe asks the app to close its connection after the response, so
// readiness never leaves a connection of vmmd's open in the guest.
//
// With http.DefaultTransport the last successful probe stayed idle in the
// pool for up to 90 s against any app that honours keep-alive (gunicorn
// gthread, uvicorn, Node, Go). Restore runs readiness inside bringUp, and
// releaseInheritedConnections right after it took that fresh probe socket for
// one inherited from the snapshot and destroyed it; the release before a
// capture or destroy did the same to the cold-boot probe's socket.
// SOCK_DESTROY fails the app's socket with ECONNABORTED, which gunicorn logs
// as "Socket error processing request" with a traceback on every deploy and
// wake (agent eval rc.357, Django task; vmmd "released inherited guest
// connections after restore" reset=1 on gregale-compute-2).
func newHealthcheckClient() *http.Client {
	return &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			Proxy:             nil, // probes dial the guest's host IP directly
			DialContext:       (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
			DisableKeepAlives: true,
		},
	}
}

// VsockCharacterizationHostPort is the AF_VSOCK port the host's
// characterization listener accepts on. Must match
// guest/init/characterize_linux.go::VsockCharacterizationPort (1026).
// Distinct from VsockResumePort (1024) and VsockStatelessAdvisoryPort
// (1025) so a host-side prefix collision is impossible.
const VsockCharacterizationHostPort = 1026

// VsockCharacterizationMsgType is the wire-format discriminator for
// a guest→host characterization report. Matches
// guest/init/characterize_linux.go::VsockCharacterizationMsgType (=3).
const VsockCharacterizationMsgType uint32 = 3

// VsockCharacterizationMaxBody caps the JSON body at 128 KiB.
// The typical report is <2 KiB; 128 KiB accommodates a long log_tail
// plus listening_addrs for a polyglot app AND an OpenAPI doc capture
// (ADR-122 §D2). Real-world OpenAPI docs typically run 8-30 KiB;
// complex apps (Stripe-scale: ~700 operations, deep
// components.schemas) exceed the previous 32 KiB cap. 128 KiB leaves
// 4× headroom for path-count inflation. The guest hard-truncates
// BEFORE json.Marshal so the receiver never sees a malformed body,
// and the OpenAPIDocTruncated field on the report surfaces the
// truncation to the customer. Matches the guest's
// VsockCharacterizationMaxBody.
const VsockCharacterizationMaxBody = 128 * 1024

func (v *JailerVMM) characterizationUDSSock(instance string) string {
	return v.guestVsockUDSSock(instance, VsockCharacterizationHostPort)
}

func (v *JailerVMM) prepareCharacterizationListener(l Lease) error {
	if err := v.prepareGuestVsockListener(l, VsockCharacterizationHostPort); err != nil {
		return err
	}
	v.mu.Lock()
	if v.characterizationReceipts == nil {
		v.characterizationReceipts = make(map[string]*characterizationReceipt)
	}
	v.characterizationReceipts[l.Instance] = &characterizationReceipt{done: make(chan struct{})}
	v.mu.Unlock()
	return nil
}

func (v *JailerVMM) closeCharacterizationListener(instance string) {
	v.closeGuestVsockListener(instance, VsockCharacterizationHostPort)
}

func (v *JailerVMM) WaitCharacterizationReport(ctx context.Context, l Lease, deadline time.Duration) (api.CharacterizationReport, error) {
	var zero api.CharacterizationReport
	if v == nil {
		return zero, fmt.Errorf("vmm: WaitCharacterizationReport: nil receiver")
	}
	if l.Instance == "" {
		return zero, fmt.Errorf("vmm: WaitCharacterizationReport: empty instance")
	}
	if v.chrootBase == "" {
		return zero, fmt.Errorf("vmm: WaitCharacterizationReport: chrootBase not configured")
	}
	if deadline <= 0 {
		return zero, fmt.Errorf("vmm: WaitCharacterizationReport: deadline must be positive")
	}
	receipt, err := v.startCharacterizationReceiver(l, deadline, "")
	if err != nil {
		return zero, err
	}
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case <-receipt.done:
		return receipt.report, receipt.err
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-timer.C:
		return zero, context.DeadlineExceeded
	}
}

// startCharacterizationReceiver gives boot and Manager.Wake one shared receipt.
// The first caller owns the accept loop; later callers wait for its cached
// result instead of racing a second Accept against the same Unix listener.
func (v *JailerVMM) startCharacterizationReceiver(l Lease, deadline time.Duration, executionMode string) (*characterizationReceipt, error) {
	v.mu.Lock()
	receipt := v.characterizationReceipts[l.Instance]
	v.mu.Unlock()
	if receipt == nil {
		return nil, fmt.Errorf("vmm: WaitCharacterizationReport: listener for %s was not prepared", l.Instance)
	}
	receipt.once.Do(func() {
		go func() {
			receipt.report, receipt.err = v.receiveCharacterizationReport(l, deadline, executionMode)
			close(receipt.done)
		}()
	})
	return receipt, nil
}

// receiveCharacterizationReport accepts a guest-initiated AF_VSOCK STREAM on
// the listener prepared before cold boot. Firecracker forwards that stream to
// <uds_path>_1026. Invalid frames receive a non-zero ack and consume a bounded
// retry slot so the guest can reconnect without creating an unbounded loop.
func (v *JailerVMM) receiveCharacterizationReport(l Lease, deadline time.Duration, executionMode string) (api.CharacterizationReport, error) {
	var zero api.CharacterizationReport
	ln := v.guestVsockListener(l.Instance, VsockCharacterizationHostPort)
	if ln == nil {
		return zero, fmt.Errorf("vmm: receive characterization: listener for %s was not prepared", l.Instance)
	}
	defer v.releaseGuestVsockListener(l.Instance, VsockCharacterizationHostPort, ln)

	end := time.Now().Add(deadline)
	const maxInvalidFrames = 8
	var lastErr error
	for invalid := 0; invalid < maxInvalidFrames; {
		now := time.Now()
		if !now.Before(end) {
			if lastErr != nil {
				return zero, fmt.Errorf("vmm: WaitCharacterizationReport: deadline after invalid frame: %w", lastErr)
			}
			return zero, context.DeadlineExceeded
		}
		pollDeadline := now.Add(200 * time.Millisecond)
		if end.Before(pollDeadline) {
			pollDeadline = end
		}
		if err := ln.SetDeadline(pollDeadline); err != nil {
			return zero, fmt.Errorf("vmm: WaitCharacterizationReport: set accept deadline: %w", err)
		}
		conn, err := ln.AcceptUnix()
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			return zero, fmt.Errorf("vmm: WaitCharacterizationReport: accept: %w", err)
		}
		_ = conn.SetDeadline(end)
		report, readErr := readCharacterizationEnvelope(conn)
		if readErr == nil {
			readErr = normalizeCharacterizationReport(&report, executionMode)
		}
		if readErr != nil {
			lastErr = readErr
			invalid++
			_, _ = conn.Write([]byte{1})
			_ = conn.Close()
			continue
		}
		_, ackErr := conn.Write([]byte{0})
		_ = conn.Close()
		if ackErr != nil {
			return report, fmt.Errorf("vmm: write characterization ack: %w", ackErr)
		}
		return report, nil
	}
	return zero, fmt.Errorf("vmm: WaitCharacterizationReport: too many invalid frames: %w", lastErr)
}

func readCharacterizationEnvelope(r io.Reader) (api.CharacterizationReport, error) {
	var zero api.CharacterizationReport
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return zero, fmt.Errorf("read frame header: %w", err)
	}
	msgType := binary.BigEndian.Uint32(hdr[:4])
	bodyLen := binary.BigEndian.Uint32(hdr[4:])
	if msgType != VsockCharacterizationMsgType {
		return zero, fmt.Errorf("msg_type=%d, want %d", msgType, VsockCharacterizationMsgType)
	}
	if bodyLen == 0 || bodyLen > VsockCharacterizationMaxBody {
		return zero, fmt.Errorf("body_len=%d out of range (0, %d]", bodyLen, VsockCharacterizationMaxBody)
	}
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return zero, fmt.Errorf("read body (%d bytes): %w", bodyLen, err)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return zero, fmt.Errorf("characterization body must be a JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return zero, fmt.Errorf("parse JSON: %w", err)
	}
	for _, name := range []string{"observed_class", "observed_port", "exit_code"} {
		raw, ok := fields[name]
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return zero, fmt.Errorf("characterization body missing required field %q", name)
		}
	}
	var report api.CharacterizationReport
	decoder := json.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&report); err != nil {
		return zero, fmt.Errorf("parse JSON: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return zero, fmt.Errorf("parse JSON: trailing content")
	}
	return report, nil
}

// normalizeCharacterizationReport validates the untrusted guest boundary and
// replaces the guest's class proposal with the host-derived authoritative
// value required by ADR-051. The L7 hint can refine a bound server to GraphQL
// or gRPC; it can never turn a bound workload into a job/worker or a no-bind
// workload into a server.
func normalizeCharacterizationReport(report *api.CharacterizationReport, executionMode string) error {
	if report == nil {
		return fmt.Errorf("nil characterization report")
	}
	if !validCharacterizationExecutionMode(executionMode) {
		return fmt.Errorf("unsupported execution mode %q", executionMode)
	}
	if report.ObservedPort < 0 || report.ObservedPort > 65535 {
		return fmt.Errorf("observed_port=%d out of range", report.ObservedPort)
	}
	if report.ExitCode < -1 || report.ExitCode > 255 {
		return fmt.Errorf("exit_code=%d out of range", report.ExitCode)
	}
	if report.OutboundCount < 0 || report.OutboundCount > 1_000_000 {
		return fmt.Errorf("outbound_count=%d out of range", report.OutboundCount)
	}
	if len(report.ListeningAddrs) > 128 {
		return fmt.Errorf("listening_addrs has %d entries (max 128)", len(report.ListeningAddrs))
	}
	for i, addr := range report.ListeningAddrs {
		if len(addr) > 256 {
			return fmt.Errorf("listening_addrs[%d] is %d bytes (max 256)", i, len(addr))
		}
	}
	// The frame limit already bounds LogTail together with every other field.
	// Do not independently reject it at the guest ring capacity: replacing
	// invalid UTF-8 before JSON encoding can legitimately expand the byte count.
	switch report.PortNormalizationMode {
	case "", "none", "dnat", "forward":
	default:
		return fmt.Errorf("unsupported port_norm_mode %q", report.PortNormalizationMode)
	}

	if report.ObservedPort > 0 {
		switch report.ObservedClass {
		case "graphql", "grpc":
			// A successful in-guest L7 probe may refine a bound server.
		default:
			report.ObservedClass = "http"
		}
		return nil
	}
	switch report.ExitCode {
	case 0:
		report.ObservedClass = "job"
	case -1:
		if executionMode == api.ExecutionModeJob {
			// A job may still be running when the bounded observation window
			// closes. The declared mode resolves the no-bind ambiguity.
			report.ObservedClass = "job"
		} else {
			report.ObservedClass = "worker"
		}
	default:
		// A non-zero startup exit is a boot failure, not a workload class.
		report.ObservedClass = ""
	}
	return nil
}

// fcClient returns an HTTP client bound to the instance's Firecracker API socket,
// cached per instance.
//
// Keep-alives are off: every request dials the unix socket afresh (a few
// microseconds). apiCallWithClient resends only a request whose dial failed
// (fcDialFailed), because Firecracker may have run any request it received. A
// pooled connection Firecracker had closed would fail a request mid-write with
// a reset or EOF that is not a dial error, and so fail the call outright; with
// no pool every failure to reach Firecracker is a dial failure.
func (v *JailerVMM) fcClient(instance string) *http.Client {
	v.mu.Lock()
	defer v.mu.Unlock()
	if c, ok := v.clients[instance]; ok {
		return c
	}
	sock := v.socketPath(instance)
	c := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			},
			DisableKeepAlives: true,
		},
	}
	v.clients[instance] = c
	return c
}

// closeClient drops any cached http.Client for instance. Called by Kill so a
// subsequent Boot of the same instance name gets a fresh client (and thus a
// fresh transport pool pointed at the new socket).
func (v *JailerVMM) closeClient(instance string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.clients, instance)
}

func (v *JailerVMM) apiPut(ctx context.Context, instance, path string, body any) error {
	return v.apiCall(ctx, http.MethodPut, instance, path, body)
}

func (v *JailerVMM) apiPatch(ctx context.Context, instance, path string, body any) error {
	err := v.apiCall(ctx, http.MethodPatch, instance, path, body)
	if err == nil && path == "/vm" {
		if payload, ok := body.(map[string]any); ok {
			if state, ok := payload["state"].(string); ok && (state == "Paused" || state == "Resumed") {
				v.observeInstancePause(instance, state == "Paused")
			}
		}
	}
	return err
}

// fcAPIError (issue #470 / PR #470-FU-A) is the typed error
// apiCallWithClient surfaces on a 3xx/4xx/5xx Firecracker API
// response. Carries the HTTP status code (not the body) so callers
// like ResumeVM can branch on status without string-matching
// "409"/"Conflict" substrings that could catch unrelated faults.
// Falls back to apiCall's old formatting when status is 0 (a
// transport-level error before a response was received).
type fcAPIError struct {
	method     string
	path       string
	statusCode int
	statusText string
	body       string
}

func (e *fcAPIError) Error() string {
	if e.statusCode == 0 {
		return fmt.Sprintf("firecracker %s %s: transport error: %s", e.method, e.path, e.body)
	}
	return fmt.Sprintf("firecracker %s %s: %s: %s", e.method, e.path, e.statusText, e.body)
}

func (v *JailerVMM) apiCall(ctx context.Context, method, instance, path string, body any) error {
	if method == http.MethodPatch && path == "/vm" && v.functionPauseBarrier != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		var change struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal(data, &change); err != nil {
			return err
		}
		if change.State == "Paused" {
			if err := v.functionPauseBarrier(instance); err != nil {
				return err
			}
		}
	}
	return v.apiCallWithClient(ctx, v.fcClientFor(instance, path), method, path, body)
}

// fcSnapshotAPITimeout bounds /snapshot/create and /snapshot/load.
// Firecracker answers them only once the whole guest memory is written or
// mapped: a 2 GB guest on a 125 MB/s volume takes about 16 s, past the 10 s
// every other call gets.
const fcSnapshotAPITimeout = 10 * time.Minute

// fcClientFor is fcClient with the snapshot calls' longer timeout. The copy
// shares the cached client's transport.
func (v *JailerVMM) fcClientFor(instance, path string) *http.Client {
	client := v.fcClient(instance)
	if path != "/snapshot/create" && path != "/snapshot/load" {
		return client
	}
	slow := *client
	slow.Timeout = fcSnapshotAPITimeout
	return &slow
}

// fcDialFailed reports a request that never reached Firecracker: its socket
// was not there yet or refused the connection. Only those are retried; a
// request Firecracker received may have run, and its API serves one request
// at a time, so sending it again would run it again (a snapshot rewrites the
// whole memory file each time).
func fcDialFailed(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// apiCallWithClient is the seam that drives a single Firecracker API request.
// Split out from apiCall so tests can inject a client backed by an httptest
// server without needing the unix-socket machinery.
func (v *JailerVMM) apiCallWithClient(ctx context.Context, client *http.Client, method, path string, body any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// startJailer returns as soon as the jailer process is forked — the
	// Firecracker API socket is created by firecracker itself a few ms
	// later. On a slow nested-KVM guest (Lima arm64) the first POST
	// races the socket creation; retry briefly before giving up so the
	// snapshot-restore path isn't held hostage to the boot timing. Only a
	// failed dial is retried (fcDialFailed).
	const maxAttempts = 100
	var lastErr error
	for i := 0; i < maxAttempts; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Each attempt needs a fresh body reader because http.Client.Do
		// consumes the body on send.
		req.Body = io.NopCloser(bytes.NewReader(buf))
		req.ContentLength = int64(len(buf))
		resp, err := client.Do(req)
		if err == nil {
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode >= 300 {
				msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				return &fcAPIError{
					method:     method,
					path:       path,
					statusCode: resp.StatusCode,
					statusText: resp.Status,
					body:       string(bytes.TrimSpace(msg)),
				}
			}
			return nil
		}
		if !fcDialFailed(err) {
			return err
		}
		lastErr = err
		// Short backoff: 5ms × 20 = 100ms total. The socket appears in
		// single-digit ms on bare metal; nested KVM needs ~50ms.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	return lastErr
}

// stageReadOnly hardlinks a shared read-only source (kernel, drive0 base, or a
// snapshot file) into the chroot and widens its mode so the unprivileged jailer
// uid can read it. These files are shared across instances via hardlink (cheap —
// Appendix B), so we must NOT chown them: that would rewrite the shared inode's
// owner and break every other instance holding the same link. They are non-secret,
// read-only, and visible only inside this instance's chroot, so o+r is safe.
func stageReadOnly(root, src string) (string, error) {
	return stageReadOnlyAs(root, src, filepath.Base(src))
}

func stageReadOnlyAs(root, src, name string) (string, error) {
	name, err := linkIntoAs(root, src, name)
	if err != nil {
		return "", err
	}
	if err := ensureOtherReadable(filepath.Join(root, name)); err != nil {
		return "", err
	}
	return name, nil
}

// stageWritable copies a source image into the chroot as a private, per-instance
// file owned by the jailer uid. drive1 (the overlay upper — guest/init) is opened
// read-write by firecracker, and two instances must never share it (invariant
// §6.2-5), so it is copied — never hard-linked — and chowned to the uid. A hardlink
// would alias the shared source inode and corrupt it under concurrent writers.
func stageWritable(root, src string, uid, gid int) (string, error) {
	return stageWritableAs(root, src, layerImageName, uid, gid)
}

func stageWritableAs(root, src, name string, uid, gid int) (string, error) {
	dst := filepath.Join(root, name)
	// A read-only sibling drive may already have hard-linked this basename in (the
	// M0 fixture points drive0 and drive1 at the same image); drop that link first
	// so the copy below can't truncate the shared source through it.
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stage writable %s: %w", src, err)
	}
	if err := copyFile(src, dst); err != nil {
		return "", fmt.Errorf("copy writable %s: %w", src, err)
	}
	if err := os.Chmod(dst, 0o600); err != nil {
		return "", fmt.Errorf("chmod writable %s: %w", dst, err)
	}
	if err := chownJail(dst, uid, gid); err != nil {
		return "", err
	}
	return name, nil
}

// stageWritableAs takes a private CoW clone beside a disk-backed source and
// bind-mounts that clone into the tmpfs jail. On XFS reflink=1 this avoids
// copying the complete application layer into RAM on every restore while
// preserving the non-aliasing invariant for writable drives. Unsupported
// filesystems retain the established copy path.
func (v *JailerVMM) stageWritableAs(root, src, name string, uid, gid int, instance string) (string, error) {
	ctx, cancel := v.driveStagingContext()
	defer cancel()
	owner, err := v.nativeDriveStagingOwner(ctx, instance)
	if err != nil {
		return "", err
	}
	return v.stageWritableAsForOwner(ctx, owner, root, src, name, uid, gid, instance)
}

func (v *JailerVMM) stageWritableAsForOwner(ctx context.Context, owner nativeLaunchRecord, root, src, name string, uid, gid int, instance string) (string, error) {
	if v.nativeRecovery != nil {
		return v.stageNativeWritableImageForOwner(ctx, owner, root, src, name, uid, gid, instance)
	}
	if instance == "" {
		return stageWritableAs(root, src, name, uid, gid)
	}
	clone, cloned, err := v.reflinkWritableClone(src, instance)
	if err != nil {
		return "", fmt.Errorf("reflink writable %s: %w", src, err)
	}
	if !cloned {
		return stageWritableAs(root, src, name, uid, gid)
	}
	if err := os.Chmod(clone, 0o600); err != nil {
		err = errors.Join(err, v.removeMaterialisedFile(clone))
		return "", fmt.Errorf("chmod writable clone %s: %w", clone, err)
	}
	if err := chownJail(clone, uid, gid); err != nil {
		err = errors.Join(err, v.removeMaterialisedFile(clone))
		return "", err
	}
	staged, err := v.bindImageForOwner(ctx, owner, root, clone, name, instance, 0, false)
	if err != nil {
		// A partial bind retains its source permission reference. Kill must
		// unmount and restore that source before sweeping the owned clone.
		return "", err
	}
	return staged, nil
}

// stageEphemeralWritableAs links a builder scratch image into the jail. The
// source is unique to one build and is removed by builderd after
// DestroyWithExport, so aliasing it is safe and avoids copying the full 24 GiB
// scratch file. This helper is intentionally separate from stageWritableAs:
// app VM layers are persistent/shared storage and must never alias their
// writable source inode.
func stageEphemeralWritableAs(root, src, name string, uid, gid int) (string, error) {
	dst := filepath.Join(root, name)
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stage ephemeral writable %s: %w", src, err)
	}
	if err := os.Link(src, dst); err != nil {
		// Remote storage or a different filesystem cannot be hard-linked;
		// preserve functionality with the normal isolated copy path.
		return stageWritableAs(root, src, name, uid, gid)
	}
	if err := os.Chmod(dst, 0o600); err != nil {
		_ = os.Remove(dst)
		return "", fmt.Errorf("chmod ephemeral writable %s: %w", src, err)
	}
	if err := chownJail(dst, uid, gid); err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	return name, nil
}

// ensureOtherReadable widens path's mode to add group+other read if it isn't there
// already. Used for shared read-only chroot files that the unprivileged jailer uid
// (never the owner, never in a matching group) must be able to open.
func ensureOtherReadable(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if perm := fi.Mode().Perm(); perm&0o004 == 0 {
		if err := os.Chmod(path, perm|0o044); err != nil {
			return fmt.Errorf("widen readable %s: %w", path, err)
		}
	}
	return nil
}

// chownJail gives path to the jailer uid/gid. Chowning to an arbitrary uid needs
// CAP_CHOWN, i.e. root; vmmd is the only root component (spec §11) and owns all
// jail staging. Off the box the unit suite runs unprivileged, where chowning to a
// 20000+ uid would EPERM, so we skip when not root: those tests never launch a
// real jailed firecracker, and the metal suite runs as root (test-metal /
// metal-lima are sudo).
func chownJail(path string, uid, gid int) error {
	if os.Geteuid() != 0 {
		return nil
	}
	if err := os.Chown(path, uid, gid); err != nil {
		return fmt.Errorf("chown jail %s -> %d:%d: %w", path, uid, gid, err)
	}
	return nil
}

// linkInto hardlinks src into dir (falling back to copy on cross-device) and
// returns its basename for chroot-relative reference.
func linkInto(dir, src string) (string, error) {
	name := filepath.Base(src)
	return linkIntoAs(dir, src, name)
}

func linkIntoAs(dir, src, name string) (string, error) {
	dst := filepath.Join(dir, name)
	_ = os.Remove(dst)
	if err := os.Link(src, dst); err != nil {
		if cErr := copyFile(src, dst); cErr != nil {
			return "", fmt.Errorf("link/copy %s: %w", src, cErr)
		}
	}
	return name, nil
}

// moveOut moves src to dst (across filesystems if needed) and returns the size.
func moveOut(src, dst string) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return 0, err
	}
	if err := os.Rename(src, dst); err != nil {
		if cErr := copyFile(src, dst); cErr != nil {
			return 0, cErr
		}
		_ = os.Remove(src)
	}
	fi, err := os.Stat(dst)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// materializeFromStorage pulls the bytes for key via the configured
// StorageBackend and retains its immutable file or copies the stream into a
// fresh tmp file. Returns the
// absolute path the caller should substitute into MemPath. The tmp
// path is registered against instanceID so Kill / DestroyWithExport
// Remove it during teardown; without the registration the file
// would outlive the chroot (which lives on tmpfs) and leak across
// thousands of wakes on a busy box. When storage is nil or key is
// empty, the helper is a no-op and reports the keys were unused —
// Restore proceeds on MemPath unchanged.
//
// #96 / ADR-025 axis 2 — single seam that lets the local driver satisfy
// the call from /srv/fc/snap and a future remote driver from a registry.
// The chroot staging layer never has to learn about storage.
func (v *JailerVMM) materializeFromStorage(ctx context.Context, instanceID, key string) (string, error) {
	if key == "" {
		return "", nil // nil layer key: cold boot without layer, skip staging
	}
	// Absolute paths (builderd's layer at /var/lib/faas/build-drive/…,
	// or any direct host path) bypass storage. validateKey rejects
	// keys starting with '/', so we detect them here and return as-is.
	// The caller treats the returned path as a host file to stage.
	if filepath.IsAbs(key) {
		return key, nil
	}
	if v.storage == nil {
		return key, nil // nil storage: key IS the direct host path (builderd path-through mode)
	}
	// A wake reads what it fetched from the page cache; the node cache
	// makes the fill durable and installs it after the wake has it. A native
	// runtime capture is read from the tree only vmmd writes.
	rc, err := v.snapshotStore(key).Get(storage.WithDeferredCacheDurability(ctx), key)
	if err != nil {
		return "", fmt.Errorf("vmm: storage get %q: %w", key, err)
	}
	defer func() { _ = rc.Close() }()
	if linker, ok := rc.(storage.LocalFileLinker); ok {
		if path, linked, err := v.retainStorageFile(instanceID, linker); err != nil {
			return "", fmt.Errorf("vmm: retain %q: %w", key, err)
		} else if linked {
			return path, nil
		}
	}
	tmp, err := v.newMaterialisedFile(instanceID, "", snapshotTempPattern(instanceID, ".bin"), "materialised")
	if err != nil {
		return "", fmt.Errorf("vmm: create tmp for %q: %w", key, err)
	}
	tmpPath := tmp.Name()
	if _, err := io.Copy(tmp, rc); err != nil {
		_ = tmp.Close()
		err = errors.Join(err, v.removeMaterialisedFile(tmpPath))
		return "", fmt.Errorf("vmm: copy %q: %w", key, err)
	}
	if err := tmp.Close(); err != nil {
		err = errors.Join(err, v.removeMaterialisedFile(tmpPath))
		return "", fmt.Errorf("vmm: close tmp for %q: %w", key, err)
	}
	return tmpPath, nil
}

// openSealedCapture decrypts a sealed capture's memory, vmstate and private
// drive through spec.Storage into tracked staging files and returns their
// absolute paths, which restore resolution passes through unchanged. The
// drive is optional: a capture taken without one has no twin.
func (v *JailerVMM) openSealedCapture(ctx context.Context, instanceID string, spec RestoreSpec) (mem, vmstate, drive string, err error) {
	if mem, err = v.materializeSealed(ctx, instanceID, spec.Storage, spec.StorageKey); err != nil {
		return "", "", "", err
	}
	if vmstate, err = v.materializeSealed(ctx, instanceID, spec.Storage, spec.VMStateStorageKey); err != nil {
		return "", "", "", err
	}
	if key := state.SnapshotDriveKey(state.Snapshot{StorageKey: spec.StorageKey}); key != "" {
		drive, err = v.materializeSealed(ctx, instanceID, spec.Storage, key)
		if storage.IsNotFound(err) {
			return mem, vmstate, "", nil
		}
		if err != nil {
			return "", "", "", err
		}
	}
	return mem, vmstate, drive, nil
}

// materializeSealed copies key's plaintext from store into a staging file
// tracked for instanceID and removed when it is killed. With a sealed
// plaintext cache (slice 3d-5) the capture's plaintext is decrypted once per
// node and linked into staging like an unsealed snapshot's cache file.
func (v *JailerVMM) materializeSealed(ctx context.Context, instanceID string, store storage.StorageBackend, key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("vmm: sealed capture is missing a storage key")
	}
	if backend, ok := store.(crashcrypt.Backend); ok && backend.Identity != nil {
		v.mu.Lock()
		cache := v.sealedPlain
		v.mu.Unlock()
		if cache != nil {
			started, filled := time.Now(), false
			entry, err := cache.Ensure(ctx, backend.Identity.Recipient().String(), key, func(ctx context.Context, f *os.File) error {
				filled = true
				_, err := backend.MaterializeTo(ctx, key, f)
				return err
			})
			if err != nil {
				return "", fmt.Errorf("vmm: open sealed %q: %w", key, err)
			}
			// The entry is the restore source itself, as an unsealed node-cache
			// file is: staging bind-mounts it read-only into the chroot. It is
			// not tracked as a staging file, so Kill never removes it, and it
			// was synced when filled, so staging's chmod+fsync finds no dirty
			// pages (a fresh 512 MiB decrypt cost ~175 ms there per wake).
			slog.Default().Debug("sealed plaintext cache", "instance", instanceID, "key", key,
				"filled", filled, "ensure_ms", time.Since(started).Milliseconds())
			return entry, nil
		}
		return v.materializeSealedParallel(ctx, instanceID, backend, key)
	}
	rc, err := store.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("vmm: open sealed %q: %w", key, err)
	}
	defer func() { _ = rc.Close() }()
	tmp, err := v.newMaterialisedFile(instanceID, "", "faas-sealed-*.bin", "materialised")
	if err != nil {
		return "", fmt.Errorf("vmm: create tmp for sealed %q: %w", key, err)
	}
	tmpPath := tmp.Name()
	// Sparse: memory and the private drive are mostly zero pages.
	if _, err := crashcrypt.CopySparse(tmp, rc); err != nil {
		_ = tmp.Close()
		return "", errors.Join(fmt.Errorf("vmm: decrypt %q: %w", key, err), v.removeMaterialisedFile(tmpPath))
	}
	if err := tmp.Close(); err != nil {
		return "", errors.Join(fmt.Errorf("vmm: close tmp for sealed %q: %w", key, err), v.removeMaterialisedFile(tmpPath))
	}
	return tmpPath, nil
}

// materializeSealedParallel decrypts key into a staging file on several
// cores (crashcrypt v2; a v1 object streams).
func (v *JailerVMM) materializeSealedParallel(ctx context.Context, instanceID string, backend crashcrypt.Backend, key string) (string, error) {
	tmp, err := v.newMaterialisedFile(instanceID, "", "faas-sealed-*.bin", "materialised")
	if err != nil {
		return "", fmt.Errorf("vmm: create tmp for sealed %q: %w", key, err)
	}
	tmpPath := tmp.Name()
	if _, err := backend.MaterializeTo(ctx, key, tmp); err != nil {
		_ = tmp.Close()
		return "", errors.Join(fmt.Errorf("vmm: decrypt %q: %w", key, err), v.removeMaterialisedFile(tmpPath))
	}
	if err := tmp.Close(); err != nil {
		return "", errors.Join(fmt.Errorf("vmm: close tmp for sealed %q: %w", key, err), v.removeMaterialisedFile(tmpPath))
	}
	return tmpPath, nil
}

// WithSealedPlainCache keeps decrypted sealed snapshots on this node
// (slice 3d-5); nil turns it off.
func (v *JailerVMM) WithSealedPlainCache(c *SealedPlainCache) {
	v.mu.Lock()
	v.sealedPlain = c
	v.mu.Unlock()
}

// restoreSourceFromStorage resolves a restore input without copying when the
// configured backend already has a local path. Snapshot restore is latency
// sensitive and local snapshots can be gigabytes; routing them through Get
// would turn a hardlink into a full disk-to-disk copy. Remote/OCI backends do
// not implement LocalPathResolver and retain the streaming materialization
// path.
func (v *JailerVMM) restoreSourceFromStorage(ctx context.Context, instanceID, key string) (string, error) {
	path, _, local, err := v.probeRestoreLocalPath(key)
	if err != nil {
		return "", err
	}
	if local {
		return path, nil
	}
	return v.materializeFromStorage(ctx, instanceID, key)
}

// resolveColdBootArtifact is the cold-boot sibling of the restore resolver. It
// preserves the exact local-path/materialization behavior while recording a
// bounded source value and the resolved file size. A failed stat does not turn
// an otherwise usable artifact into a boot failure; Bytes remains zero and the
// actual staging operation retains authority over usability.
func (v *JailerVMM) resolveColdBootArtifact(ctx context.Context, instanceID, artifact, key string) (string, coldBootArtifactTiming, error) {
	startedAt := time.Now()
	timing := coldBootArtifactTiming{Artifact: artifact, Source: "materialized"}

	path, source, local, err := v.probeRestoreLocalPath(key)
	if err != nil {
		timing.DurationMs = time.Since(startedAt).Milliseconds()
		return "", timing, err
	}
	if local {
		timing.Source = string(source)
		if timing.Source == "" {
			timing.Source = string(storage.LocalPathSourceBackend)
		}
	} else {
		if key == "" || filepath.IsAbs(key) || v.storage == nil {
			timing.Source = "direct"
		}
		path, err = v.materializeFromStorage(ctx, instanceID, key)
		if err != nil {
			timing.DurationMs = time.Since(startedAt).Milliseconds()
			return "", timing, err
		}
	}
	if path != "" {
		if info, statErr := os.Stat(path); statErr == nil {
			timing.Bytes = info.Size()
		}
	}
	timing.DurationMs = time.Since(startedAt).Milliseconds()
	return path, timing, nil
}

// probeRestoreLocalPath is a metadata-only check. It never invokes Get, so a
// false result is safe to run concurrently for every restore artifact before
// cache misses are materialized in their original sequential order.
func (v *JailerVMM) probeRestoreLocalPath(key string) (string, string, bool, error) {
	if key == "" || filepath.IsAbs(key) || v.storage == nil {
		return "", "", false, nil
	}
	store := v.snapshotStore(key)
	if resolver, ok := store.(storage.LocalPathSourceResolver); ok {
		path, source, local, err := resolver.LocalPathWithSource(key)
		return path, string(source), local, err
	}
	if resolver, ok := store.(storage.LocalPathResolver); ok {
		path, local, err := resolver.LocalPath(key)
		if err != nil || !local {
			return path, "", local, err
		}
		return path, string(storage.LocalPathSourceBackend), true, nil
	}
	return "", "", false, nil
}

// resolveRestoreArtifacts resolves the hot local path in parallel and retains
// sequential Get/materialization on misses. This removes serial metadata and
// logging stalls from snapshot readiness without increasing remote fetch
// concurrency. Results preserve input order so drive staging remains stable.
func (v *JailerVMM) resolveRestoreArtifacts(ctx context.Context, instanceID string, specs []restoreArtifactSpec) ([]restoreArtifactResolution, error) {
	results := make([]restoreArtifactResolution, len(specs))
	errs := make([]error, len(specs))
	local := make([]bool, len(specs))

	var probes sync.WaitGroup
	probes.Add(len(specs))
	for i := range specs {
		go func(i int) {
			defer probes.Done()
			started := time.Now()
			path, source, hit, err := v.probeRestoreLocalPath(specs[i].key)
			results[i] = restoreArtifactResolution{
				restoreArtifactTiming: restoreArtifactTiming{
					Artifact:   specs[i].artifact,
					Source:     source,
					DurationMs: time.Since(started).Milliseconds(),
				},
				path: path,
			}
			if hit {
				results[i].Bytes = artifactBytes(path)
			}
			local[i] = hit
			errs[i] = err
		}(i)
	}
	probes.Wait()

	for i := range specs {
		if errs[i] != nil {
			return nil, fmt.Errorf("%s: %w", specs[i].errorContext, errs[i])
		}
		if local[i] {
			continue
		}
		started := time.Now()
		path, err := v.materializeFromStorage(ctx, instanceID, specs[i].key)
		results[i].DurationMs += time.Since(started).Milliseconds()
		results[i].Source = "materialized"
		results[i].path = path
		if err != nil {
			return nil, fmt.Errorf("%s: %w", specs[i].errorContext, err)
		}
		results[i].Bytes = artifactBytes(path)
	}
	return results, nil
}

func restoreArtifactTimings(resolutions []restoreArtifactResolution) []restoreArtifactTiming {
	timings := make([]restoreArtifactTiming, len(resolutions))
	for i := range resolutions {
		timings[i] = resolutions[i].restoreArtifactTiming
	}
	return timings
}

// artifactBytes stats a resolved artifact path. A failed stat leaves Bytes at
// zero rather than failing the restore: this value is attribution, and the
// staging operation that follows retains authority over whether the file is
// usable. Mirrors resolveColdBootArtifact's handling.
func artifactBytes(path string) int64 {
	if path == "" {
		return 0
	}
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// resolveRestoreBlob resolves the mem or vmstate snapshot blob and reports
// where its bytes came from.
//
// These two are the largest inputs a restore touches — the fleet target is
// 130 MB of mem per snapshot and production parks write up to 1 GiB — and
// until now they were the only restore inputs with no source attribution.
// materialize_mem_ms timed a local bind and a full remote copy identically,
// so a wake placed on a node without a local replica was indistinguishable in
// the timeline from one placed on a warm node. That is precisely the term
// that decides whether cross-node placement can stay inside the wake budget.
//
// fallback is the legacy host-path locator (spec.VMStatePath); it is used
// unchanged when no storage key is set, which is the single-box path.
func (v *JailerVMM) resolveRestoreBlob(
	ctx context.Context,
	instanceID, artifact, key, fallback string,
) (string, restoreArtifactTiming, error) {
	timing := restoreArtifactTiming{Artifact: artifact, Source: "host_path"}
	if key == "" || v.storage == nil {
		timing.Bytes = artifactBytes(fallback)
		return fallback, timing, nil
	}

	started := time.Now()
	path, source, local, err := v.probeRestoreLocalPath(key)
	if err != nil {
		return "", timing, err
	}
	if local {
		timing.Source = source
		timing.DurationMs = time.Since(started).Milliseconds()
		timing.Bytes = artifactBytes(path)
		return path, timing, nil
	}

	path, err = v.materializeFromStorage(ctx, instanceID, key)
	timing.Source = "materialized"
	timing.DurationMs = time.Since(started).Milliseconds()
	if err != nil {
		return "", timing, err
	}
	timing.Bytes = artifactBytes(path)
	if path == "" {
		// The backend surfaced no file for this key. Keep the legacy
		// fallback behaviour and report what actually carried the bytes.
		timing.Source = "host_path"
		timing.Bytes = artifactBytes(fallback)
		return fallback, timing, nil
	}
	return path, timing, nil
}

// trackMaterialised records tmpPath against instanceID so Kill /
// DestroyWithExport can Remove it during teardown. Per-instance
// lifecycle: registered on materialize, cleared on the next Kill.
func (v *JailerVMM) trackMaterialised(instanceID, tmpPath string) {
	if instanceID == "" || tmpPath == "" {
		return
	}
	v.mu.Lock()
	v.materialisedTmp[instanceID] = append(v.materialisedTmp[instanceID], tmpPath)
	v.mu.Unlock()
}

// reflinkWritableClone takes the journaled CoW clone of src for instance, or
// reports false when the filesystem cannot reflink. The probe file is then
// released in full, asset included: a record that names a file which is
// gone makes a restarted vmmd refuse the guest at adoption.
func (v *JailerVMM) reflinkWritableClone(src, instance string) (string, bool, error) {
	return reflinkCloneTempWithCreator(src, instance, func(dir, pattern string) (*os.File, error) {
		return v.newMaterialisedFile(instance, dir, pattern, "clone")
	}, func(path string) error { return v.releaseMaterialisedFile(instance, path) })
}

// releaseMaterialisedFile removes one owned staged file now, as teardown's
// sweep would: the file, its journal asset and its tracking.
func (v *JailerVMM) releaseMaterialisedFile(instanceID, path string) error {
	if err := v.removeMaterialisedFile(path); err != nil {
		return err
	}
	if err := v.retireResourceAsset(instanceID, path); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.materialisedIdentity, path)
	kept := v.materialisedTmp[instanceID][:0]
	for _, p := range v.materialisedTmp[instanceID] {
		if p != path {
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		delete(v.materialisedTmp, instanceID)
	} else {
		v.materialisedTmp[instanceID] = kept
	}
	return nil
}

// sweepMaterialised retains paths that could not be removed for teardown retry.
func (v *JailerVMM) sweepMaterialised(instanceID string) error {
	v.mu.Lock()
	paths := v.materialisedTmp[instanceID]
	v.mu.Unlock()
	for i, p := range paths {
		if err := v.removeMaterialisedFile(p); err != nil {
			return fmt.Errorf("remove owned materialised file: %w", err)
		}
		if err := v.retireResourceAsset(instanceID, p); err != nil {
			return err
		}
		v.mu.Lock()
		delete(v.materialisedIdentity, p)
		v.materialisedTmp[instanceID] = paths[i+1:]
		v.mu.Unlock()
	}
	v.mu.Lock()
	delete(v.materialisedTmp, instanceID)
	v.mu.Unlock()
	return nil
}

const ficloneIoctl = 0x40049409

// reflinkCloneTemp creates a private CoW clone in src's directory. The bool is
// false when the filesystem does not support FICLONE; callers then use their
// portable copy path. Keeping the clone beside src is what guarantees both
// files are on the same reflink-capable filesystem.
func reflinkCloneTemp(src, instance string) (path string, cloned bool, err error) {
	return reflinkCloneTempWithCreator(src, instance, os.CreateTemp, os.Remove)
}

func reflinkCloneTempWithCreator(src, instance string, create func(string, string) (*os.File, error), remove func(string) error) (path string, cloned bool, err error) {
	in, err := os.Open(src)
	if err != nil {
		return "", false, err
	}
	defer func() {
		if closeErr := in.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	out, err := create(filepath.Dir(src), layerCloneTempPattern(instance))
	if err != nil {
		return "", false, err
	}
	tmpPath := out.Name()
	path = tmpPath
	defer func() {
		if closeErr := out.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
		if !cloned || err != nil {
			if removeErr := remove(tmpPath); removeErr != nil {
				err = errors.Join(err, removeErr)
			}
		}
	}()
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, out.Fd(), ficloneIoctl, in.Fd()); errno != 0 {
		return "", false, nil
	}
	return path, true, nil
}

func layerCloneTempPattern(instance string) string {
	if !looksLikeInstanceID(instance) {
		return ".faas-layer-*"
	}
	// Include the durable instance id so a replacement vmmd can safely
	// recover clones whose in-memory materialisedTmp ownership was lost
	// across a daemon restart. ReapOrphanedLayerClones applies the same
	// durable liveness gate as the jail sweep before removing one.
	return ".faas-layer-" + instance + "-*"
}

// snapshotTempPattern names a snapshot memory or materialised-artifact temp
// file in vmmd's TMPDIR. Like layerCloneTempPattern it carries the instance id,
// so a file stranded by a vmmd crash is reclaimed by ReapOrphanedLayerClones
// behind the same durable liveness gate instead of lingering for good
// (production compute-1 held 12 unnamed ones, 2026-10-01..06).
func snapshotTempPattern(instance, ext string) string {
	if !looksLikeInstanceID(instance) {
		return "faas-snap-*" + ext
	}
	return "faas-snap-" + instance + "-*" + ext
}

//nolint:forbidigo // src/dst are vetted slot/instance-id paths under /srv/fc — vmmd is the sole writer of this directory; the tmpfs jail root means symlink-attack would require root (which vmmd already has, by spec §11). Copy is an internal migration helper, not a customer-path surface.
func copyFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		if cErr := in.Close(); cErr != nil && err == nil {
			err = cErr
		}
	}()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	defer func() {
		if cErr := out.Close(); cErr != nil && err == nil {
			err = cErr
		}
	}()
	// Fast path: attempt copy-on-write clone (FICLONE ioctl, ~0.05ms on XFS/Btrfs/reflink-ext4).
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, out.Fd(), ficloneIoctl, in.Fd()); errno == 0 {
		return nil
	}
	_, err = io.Copy(out, in)
	return err
}

// traceparentFromContext renders the W3C traceparent header (issue #555
// PR-4) from the active SpanContext on ctx. Returns an empty string
// when no span is active (legacy single-box without OTel, or pre-Open
// Telemetry tests). The empty string is shipped over vsock and the
// guest-resume hook no-ops on it (the runner's TRACEPARENT env is
// simply unset).
//
// Format: 00-<32-hex trace_id>-<16-hex span_id>-<2-hex flags>.
// The version field is required by the W3C Trace Context format; omitting it
// leaves the runner with a value that SDK propagators cannot parse.
// The flags byte is "01" (sampled) — the guest-side OTel SDK inherits
// the sampling decision from the parent trace.
func traceparentFromContext(ctx context.Context) string {
	sc := oteltrace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return ""
	}
	return fmt.Sprintf("00-%s-%s-%02x",
		sc.TraceID().String(),
		sc.SpanID().String(),
		uint8(sc.TraceFlags()),
	)
}
