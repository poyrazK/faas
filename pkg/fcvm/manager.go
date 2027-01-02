package fcvm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/fcvm/activity"
	"github.com/onebox-faas/faas/pkg/fcvm/logbuf"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/frameworkready"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/privatenetwork"
	"github.com/onebox-faas/faas/pkg/rehearsalrecorder"
	"github.com/onebox-faas/faas/pkg/runtimeadmission"
	"github.com/onebox-faas/faas/pkg/sealsig"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/vmmdmount"
	"github.com/onebox-faas/faas/pkg/wire"
	"go.opentelemetry.io/otel/attribute"
)

// Manager is vmmd's core: it owns the whole per-instance resource lifecycle —
// lease → network → jailed firecracker → teardown. Its central guarantee is that
// failure paths unwind or retain an uncertain process and lease for recovery,
// so the box never leaks netns/TAPs/uids/cgroups (invariant §6.2-4/5,
// `make leakcheck`). The side effects are injected so this guarantee is proven by
// unit tests without KVM; the metal implementations live behind //go:build metal.

// Runner executes one host command (ip/nft/sysctl) to completion.
type Runner interface {
	Run(ctx context.Context, argv []string) error
}

// InputRunner is the optional production fast path for tools that accept an
// atomic stdin batch. Test runners and legacy embedders need only implement
// Runner; setupNetwork falls back to one command per rule for them.
type InputRunner interface {
	RunInput(ctx context.Context, argv []string, input []byte) error
}

// VMM starts, snapshots, restores, and stops the jailed firecracker process for
// an instance.
type VMM interface {
	// Boot spawns jailer→firecracker with cfg and returns once the guest passes
	// readiness. It must clean up its own chroot/process if it returns an error.
	// healthcheckPath (issue #460 / ADR-053, ADR-057 / PR-D) is the
	// per-deployment override readiness probe path. Empty keeps the legacy
	// TCP-accept on :8080 (pre-PR-D default). Non-empty → waitReady does
	// HTTP GET <path> against <HostIP>:8080 and accepts 2xx as ready.
	Boot(ctx context.Context, l Lease, cfg VMConfig, healthcheckPath string) error
	// BootColdBoot is the cold-boot entry point (issue #96 / ADR-025 axis 2
	// / PR #116): it materializes the StorageBackend keys in spec through
	// the configured backend into vmmd-allocated tmp paths, then delegates
	// to Boot. Manager.Wake prefers BootColdBoot over Boot; tests that
	// already have resolved paths in hand can keep using Boot directly.
	BootColdBoot(ctx context.Context, l Lease, spec ColdBootSpec) error
	// BootColdBootForJob (issue #1184 Workstream A / ADR-099) is the
	// sibling entry point for job-task cold boot. Mirrors BootColdBoot's
	// shape: materializes JobColdBootSpec.KernelKey/BaseKey/ImageRef
	// through StorageBackend, writes /etc/faas/job.json on drive1, and
	// delegates to bootNoWait (SkipReady=true — jobs don't bind :8080).
	// Tests with resolved paths can still call Boot directly; the public
	// schedd→vmmd seam is Manager.BootJob (engine.go::WakeJob).
	BootColdBootForJob(ctx context.Context, l Lease, spec JobColdBootSpec) error
	// WaitJobExit (issue #1184 Workstream A / ADR-099) is the host-side
	// mirror of WaitCharacterizationReport for the job-exit envelope.
	// Accepts the guest-initiated stream on Firecracker's documented
	// <uds_path>_<port> endpoint, reads [4B msg_type][4B body_len][N JSON],
	// validates msg_type =
	// VsockJobExitMsgType (=4), and returns the parsed JobExitPayload.
	// Deadline is measured from entry; pass EffectiveDestroyWait(task_timeout_s)
	// so the per-task wall-clock cap fits the listener window. On
	// timeout the caller (Engine.HandleJobExit) treats the task as
	// crashed and the reaper takes over after JobReaperTTL.
	WaitJobExit(ctx context.Context, l Lease, deadline time.Duration) (JobExitPayload, error)
	// Restore loads a snapshot into a fresh jailed firecracker and resumes it,
	// returning once the guest is ready. On error it cleans up its own process.
	// spec.HealthcheckPath (issue #460 / ADR-053, ADR-057 / PR-D) is the
	// per-deployment override readiness probe path. Empty keeps the legacy
	// TCP-accept on :8080; non-empty → waitReady does HTTP GET <path>.
	Restore(ctx context.Context, l Lease, spec RestoreSpec) error
	// TriggerResumeHook dials the guest's vsock UDS and asks it to run its
	// post-restore side effects (re-seed entropy + step clock, guest/init/resume.go).
	// Must be called from Restore after /snapshot/load and before waitReady so
	// the app cannot accept on :8080 with a stale RNG stream (spec §11 V6).
	// ADR-022 records the wire format (4-byte msg type + JSON body, port 1024
	// on the fixed host CID 3).
	TriggerResumeHook(ctx context.Context, l Lease, hostTimeUnixNano int64) error
	// WaitCharacterizationReport returns the cold boot's guest-initiated
	// AF_VSOCK STREAM report. Implementations may start the receiver during
	// boot and cache the result so readiness and this caller share one accept
	// loop. On deadline it returns (zero, err), allowing Manager.Wake to retain
	// the scan-hint class.
	WaitCharacterizationReport(ctx context.Context, l Lease, deadline time.Duration) (api.CharacterizationReport, error)
	// Snapshot pauses the running VM, writes a full snapshot to spec's paths, and
	// destroys the VM (spec §4.4). The instance is gone when this returns.
	Snapshot(ctx context.Context, l Lease, spec SnapshotSpec) (SnapshotInfo, error)
	// SnapshotKeepAlive (issue #470 / PR #470-FU-A) is the warm-tier
	// twin of Snapshot: pause + /snapshot/create + publish mem + vmstate
	// through the configured StorageBackend, then return WITHOUT the
	// trailing Kill. The VM stays paused until the caller fires Resume
	// (see ResumeVM below). Returns (SnapshotInfo, error) in the same
	// shape as Snapshot so the wire envelope and DB row write are
	// identical. The warm path is gated entirely by the engine's
	// captureWarmSnapshotLocked (pkg/sched/engine.go) — production
	// vmmd callers use PauseAndSnapshot for the legacy init-tier
	// capture and the new WarmSnapshot RPC for the warm-tier capture.
	SnapshotKeepAlive(ctx context.Context, l Lease, spec SnapshotSpec) (SnapshotInfo, error)
	// ResumeVM (issue #470 / PR #470-FU-A) is the host-side resume
	// half of the warm snapshot. PATCH /vm {"state":"Resumed"} on
	// the live Firecracker socket so the paused VM continues
	// executing. The Manager.live[instance] + cidToID entries
	// stay intact — Manager.WarmSnapshot is the only caller and
	// it never releases the lease. Idempotent on an already-running
	// VM (the Firecracker API returns 409 Conflict, which we treat
	// as a soft pass-through so a redundant WarmSnapshot retried by
	// an upstream blip doesn't surface as a hard error).
	ResumeVM(ctx context.Context, l Lease) error
	// Kill stops the firecracker process and removes the jail chroot. It is
	// best-effort and idempotent — safe to call on an instance that never fully
	// booted.
	Kill(ctx context.Context, l Lease) error
	// SignalAndKill (M-2 / ADR-138 §Decision 1) is the
	// graceful signal-then-grace-then-SIGKILL stop sequence.
	// Sends `signal` (a POSIX signal number; 0 = use the
	// manifest StopSignal, defaulting to SIGTERM) and waits
	// up to `grace` for the workload to exit cleanly; on
	// deadline expires, falls through to Kill (the SIGKILL
	// escalation). Returns (killSignalSent, exitCode, err);
	// killSignalSent=true means the grace window expired
	// and SIGKILL was the actual exit cause. signal=0 +
	// grace=0 is the legacy Destroy shape (immediate
	// SIGKILL); in that case the implementation delegates
	// to Kill and reports killSignalSent=true.
	SignalAndKill(ctx context.Context, l Lease, signal syscall.Signal, grace time.Duration) (killSignalSent bool, exitCode int32, err error)
	// DestroyWithExport is the build-aware teardown: it waits for the firecracker
	// child to exit, captures the exit code, and (if exportDir != "") loopback-
	// mounts the chroot-local drive1 to copy out the produced artifacts before
	// removing the chroot. App VMs pass exportDir=""; builder VMs (M6) pass the
	// host directory builderd wants files under. Returns the captured exit code
	// (0 for app VMs, the build's own exit code for builder VMs).
	DestroyWithExport(ctx context.Context, l Lease, exportDir string) (int, error)
	// StageSecretsEnv is the G2 write-side counterpart to DestroyWithExport's
	// read-side artifact pull: loopback-mounts drive1 in the chroot, writes
	// /etc/faas/secrets.env (already-unsealed JSON), and umounts. jsonBlob may
	// be empty — implementations MUST treat that as a no-op so apps without
	// secrets skip the mount/umount cycle entirely.
	StageSecretsEnv(instance string, jsonBlob []byte) error
	// StageAPIEnv is the plaintext env channel (issue #395 / ADR-045).
	// Loopback-mounts drive1 in the chroot, writes /etc/faas/env.json
	// (plaintext map of key→value), and umounts. jsonBlob may be
	// empty — implementations MUST treat that as a no-op so apps
	// without API env rows skip the mount/umount cycle entirely.
	// Distinct from StageSecretsEnv because the file lives at a
	// different path and the payload is plaintext-by-contract (no
	// unseal step).
	StageAPIEnv(instance string, jsonBlob []byte) error
	// StageWorkloadEnv writes the already-unsealed env overrides for one
	// sidecar under /etc/faas/workloads/<name>/env.json on the main workload's
	// writable layer. Implementations MUST treat an empty jsonBlob as a no-op.
	// The caller has already validated the name and opened the sealed values;
	// this method must run before guest-init can execute the workload.
	StageWorkloadEnv(instance, workloadName string, jsonBlob []byte) error
	// StageWorkloadManifest (issue #463 / ADR-069 / PR-B) writes
	// /etc/faas/workload.json on a workload's drive so guest-init
	// can fork/exec the workload under the right supervisor. Pass
	// driveIdx = -1 for the main workload (drive1); pass 0..N-1
	// for sidecar drives in the order schedd sent them on the
	// wake wire. The call MUST be before the VM is exposed to
	// the customer (the manifest is read by guest-init during
	// its first boot phase); implementations MUST treat a
	// missing drive file as a contract violation and error
	// out (the VM cannot boot without the manifest).
	StageWorkloadManifest(instance string, driveIdx int, w WorkloadSpec) error
	// StageWorkloadRoster (issue #463 / ADR-069 / PR-B) writes the
	// deployment-level roster at /etc/faas/workloads.json on drive1.
	// guest-init's runWorkloads orchestrator reads this file at boot
	// to discover the main workload's spec + the per-sidecar array;
	// without it, the orchestrator sees a "legacy single-workload"
	// shape and routes through runAppWithEnv unchanged. Pass the
	// main workload's spec as the first arg and the sidecar specs
	// (already filtered to type!="main") as the second. Implementations
	// MUST treat a missing drive1 file as a contract violation
	// and error out (the VM cannot boot into the orchestrator without
	// the roster).
	StageWorkloadRoster(instance string, main WorkloadSpec, sidecars []WorkloadSpec) error
	// LogRing returns the per-instance ring buffer of the running VM's
	// stdout/stderr stream (issue #254, Move 4), or nil if instance is
	// not alive on this vmmd. The vmmd gRPC Logs(req) handler dials this
	// to fan frames out to subscribers. nil-safe so the handler can treat
	// "no ring" as NotFound without a separate liveness check.
	LogRing(instance string) *logbuf.Ring
	// InstancePID returns the host PID of the running jailer child for
	// instance, or (0, false) if the instance is not currently alive on
	// this vmmd. M8 §11: the SeccompStatus gRPC handler reads
	// /proc/<pid>/status to verify the jailer default seccomp filter is
	// in place. The bool distinguishes "instance never woke" (caller
	// should return NotFound) from "instance woke but Pid is 0"
	// (defensive — never expected in production because jailer always
	// children firecracker; the bool trips the test before the handler
	// does).
	InstancePID(instance string) (int, bool)
	// SendStatelessAdvisory is the host-side receiver for one
	// batch guest-init stateless_advisory_linux.go sent over vsock.
	// The host-side vsock parser (cmd/vmmd's wire receiver) verifies
	// the wire format and dispatches here. Implementations may
	// forward to apid over the AdvisoryClient seam (Wave 0 PR-C) or
	// return nil on a default-local build that has no apid.sock to
	// dial. ADR-035: best-effort, never blocks the vsock reader; on
	// forward failure we drop the batch + log Warn.
	SendStatelessAdvisory(ctx context.Context, l Lease, appID string, batch []AdvisoryEvent) error
	// WithEvents (issue #517 / PR-C / ADR-064) wires the wake-timeline
	// fan-out (pkg/events.Platform) on the VMM. vmmd is the canonical
	// emit site for wake.readiness_200 (the first 2xx probe) and a
	// corroborating wake.boot_observed event at the gRPC server
	// boundary. nil opts out (pre-PR-C fixtures).
	// Mirrors WithStorage's nil-tolerance / one-shot wiring posture.
	WithEvents(p *events.Platform) VMM
}

// LiveAppCPULimitUpdater is an optional VMM capability for changing an
// already-running app VM's host-side CPU quota. It stays optional so older
// embedders and VMM test doubles can continue to implement the lifecycle
// interface while production JailerVMM exposes the in-place cgroup operation.
type LiveAppCPULimitUpdater interface {
	UpdateCPULimit(context.Context, Lease, int) error
}

// LiveAppWorkloadCPULimitUpdater updates the nested main-workload cgroup used
// by multi-workload guests. Single-workload guests inherit the host VM cap and
// do not need this second control-plane write.
type LiveAppWorkloadCPULimitUpdater interface {
	UpdateAppWorkloadCPULimit(context.Context, Lease, int) error
}

// Paths locates the kernel and base images on disk (spec §8). Injected so tests
// don't touch the filesystem.
type Paths struct {
	Kernel string // /srv/fc/base/vmlinux-6.1.x
}

// AdvisoryEvent is one write guest-init's stateless advisory observed and
// shipped over a guest-initiated vsock stream (DecodeStatelessAdvisoryFrame).
// Wire-shaped at guest/init/stateless_advisory_linux.go::advisoryEvent
// and forwarded to apid via pkg/vmmdgrpc/advisory_client.go. ADR-047
// records the chain end-to-end; spec §17 G13 names the closed path
// set this event belongs to.
type AdvisoryEvent struct {
	Path   string   // path written
	Masks  []string // canonical verbs: "create" | "modify" | "move" | "other"
	PID    int      // writer pid; 0 since the guest watches with inotify (ADR-047 amendment 2026-11-12)
	TsUnix int64    // ms since unix epoch (guest clock)
}

// AdvisoryForwarder is the seam the Manager uses to ship a guest-init
// advisory batch to apid. pkg/vmmdgrpc.AdvisoryClient satisfies it
// (Wave 0 PR-C); tests inject a stub. Defined here (not in
// pkg/vmmdgrpc) to avoid an import cycle: pkg/vmmdgrpc already
// imports pkg/fcvm for Lease + LogRing types.
type AdvisoryForwarder interface {
	Forward(ctx context.Context, instance, appID string, events []AdvisoryEvent) error
}

// StaticEgressIPEntry (ADR-119 redesign) is the canonical
// (accountID, appID, customerIP, perVMHostIP) tuple consumed by
// Manager.SetStaticEgressIPAliases.
//
// AccountID is the apps.account_id the entry is provisioned for
// (the Postgres bundle gate is keyed on (account_id, customer_ip));
// AppID is the apps.id of the pinned app; IP is the customer-
// supplied IP aliased on br-tenants; PerVMHostIP is the per-VM
// reservation address allocated from the dedicated static-egress pool
// (10.200.x.y/16, see alloc.go::AcquireStaticEgressIP). Runtime SNAT
// source matches come from live VM leases instead.
//
// Defined in pkg/fcvm so cmd/vmmd/egress_static_ip_bundle.go
// can type-alias it without a circular dependency. Both sides
// agree on the shape; the TOML loader in cmd/vmmd owns the wire
// format (last-wins on appID is enforced at the loader layer).
type StaticEgressIPEntry struct {
	AccountID   string
	AppID       string
	IP          netip.Addr
	PerVMHostIP netip.Addr
}

// Instance is a live (or booting) microVM tracked by the Manager.
// bringUpTimings (ADR-098 C11) is the wake-phase scratchpad the
// Manager.Wake caller allocates on the stack and threads through
// to Manager.bringUp. Restored onto Instance immediately after
// bringUp returns so the vmmd WakeResponse can carry the typed
// scalars. Stays on the stack — never crosses a goroutine boundary.
type bringUpTimings struct {
	restoreMs    int64
	netnsTapMs   int64
	scanCheckMs  int64
	coldBootMs   int64
	restoreError string
	// restoreFallbackReason is customer-safe only for the application
	// after_restore failure. RestoreFallbackNodeLocal tells schedd to keep the
	// snapshot; other restore diagnostics stay operator-only.
	restoreFallbackReason string
	// baseScanGrace: the base scan gate admitted a fixable CRITICAL inside
	// api.BaseScanCriticalBootGrace.
	baseScanGrace bool
	// prepare is filled by Wake from wakePhases just before bringUp so the
	// RestoreSpec can carry the pre-restore phases onto the timeline
	// (ADR-192). bringUp adds the ADR-510 backing check to it.
	prepare WakePrepareTimings
}

// SlowWakeLogThreshold is the elapsed time above which a SUCCESSFUL wake
// still emits its phase breakdown. Failures always emit it regardless.
//
// 20s is deliberately below sched.ColdBootTimeout (35s): a wake that is
// merely slow should show up in the journal before it starts failing, so
// a creeping regression is visible while it is still succeeding.
const SlowWakeLogThreshold = 20 * time.Second

// wakePhases accumulates per-phase durations across Manager.Wake so a
// slow or failed boot can say WHERE the time went.
//
// This existed only for the success path before: bringUpTimings carried
// restore / netns+TAP / guest-ready onto the Instance for the vmmd
// WakeResponse (ADR-098 C11), and an error return discarded all of it.
// Everything BEFORE setupNetwork — lease acquire, runtime env prep,
// sidecar env prep — was never measured at all.
//
// The gap was not academic. On 2026-09-03 a prime cold boot ran 51s
// against a 35s budget and the journal held exactly two lines for the
// whole window: an unrelated "events: emit" and the final failure. The
// error surfaced at `ip addr add` inside setupNetwork with "context
// canceled", which says only that the deadline had already passed by
// then — not which phase consumed it. Raising the timeout on that
// evidence would have been a guess.
type wakePhases struct {
	start  time.Time
	last   time.Time
	phases []wakePhase
}

type wakePhase struct {
	name string
	ms   int64
}

func newWakePhases() *wakePhases {
	now := time.Now()
	return &wakePhases{start: now, last: now}
}

// mark closes the phase that ended now and names it. Cheap enough for
// the hot path: one time.Now plus an append per boundary.
func (w *wakePhases) mark(name string) {
	if w == nil {
		return
	}
	now := time.Now()
	w.phases = append(w.phases, wakePhase{name: name, ms: now.Sub(w.last).Milliseconds()})
	w.last = now
}

// overlapped records a step that ran beside the phases above, so its time is
// not part of their sum.
func (w *wakePhases) overlapped(name string, d time.Duration) {
	if w == nil {
		return
	}
	w.phases = append(w.phases, wakePhase{name: name, ms: d.Milliseconds()})
}

// prepareTimings projects the phases that run before bringUp into the typed
// shape the restore breakdown event carries (ADR-192). Unknown or later
// phases (bring_up) are ignored; a repeated mark accumulates.
func (w *wakePhases) prepareTimings() WakePrepareTimings {
	var out WakePrepareTimings
	if w == nil {
		return out
	}
	for _, p := range w.phases {
		switch p.name {
		case "lease_acquire":
			out.LeaseAcquireMs += p.ms
		case "env_prepare":
			out.EnvPrepareMs += p.ms
		case "pre_network":
			out.PreNetworkMs += p.ms
		case "setup_network":
			out.SetupNetworkMs += p.ms
		}
	}
	return out
}

// attrs flattens the phases into slog key/values: total_ms plus one
// <phase>_ms per boundary, so the line is greppable per phase rather
// than needing a JSON array reader.
func (w *wakePhases) attrs() []any {
	if w == nil {
		return nil
	}
	out := make([]any, 0, 2+len(w.phases)*2)
	out = append(out, "total_ms", time.Since(w.start).Milliseconds())
	for _, p := range w.phases {
		out = append(out, p.name+"_ms", p.ms)
	}
	return out
}

type Instance struct {
	resolvedEgressGeneration string // immutable once captured, guarded by Manager.mu
	// memoryPressure is the guest's latest memory-pressure report, guarded
	// by Manager.mu. The guest reports once per episode, so a starved guest
	// stays starved after its only report (see MemoryStarvedSince).
	memoryPressure memoryPressureObservation
	// booting marks a network owner registered before publication
	// (booting_egress.go); it is never in live.
	booting bool
	// awaitingExit: teardown has recorded its cleanup intent but is waiting
	// for the guest to exit by itself (a builder finishing its build), so
	// its DNS answers are still granted. Guarded by Manager.mu.
	awaitingExit bool
	// Cached contents do not establish convergence after an uncertain nft write.
	egressAllowlistUncertain bool // guarded by Manager.mu
	egressPortsUncertain     bool // guarded by Manager.mu
	publicForwardTarget      *netns.PublicForwardTarget
	// Immutable launch identity; late network work cannot acquire a replacement VM.
	nativeGeneration          string
	operatorRestartGeneration string
	wakeID                    string                        // original scheduler wake; source migration authority
	functionMigration         *functionMigrationSource      // guarded by Manager.mu
	functionDestination       *functionMigrationDestination // guarded by Manager.mu
	Lease                     Lease
	Net                       netns.Config
	Method                    WakeMethod // how it came up; a restore that fell back reads WakeColdBoot
	// guestIPv6 is whether the guest holds its IPv6 link: booted with it,
	// or confirmed by the resume hook (ADR-20261213134629 §8). Net.IPv6 is
	// the namespace's side. Guarded by Manager.mu.
	guestIPv6 bool
	// ipv6Revoked: the VM lost IPv6 while running (revokeTenantIPv6); later
	// resume hooks ask the guest to keep it off. Guarded by Manager.mu.
	ipv6Revoked bool

	runtimeAdmissionReceipt runtimeadmission.Receipt
	// admissionHeldFrom is the incarnation that issued runtimeAdmissionReceipt
	// when this process adopted the guest carrying it (ADR-595 extension):
	// grants naming that receipt as parent are then this process's to serve.
	admissionHeldFrom      string
	runtimeAdmissionEgress WakeRequest
	// ExecutionOnly marks a VM created by the dedicated disposable-execution
	// restore/cold-boot path. ExecuteExecution refuses ordinary app instances;
	// this prevents a caller from turning a networked long-lived app VM into a
	// one-shot guest by guessing its instance id.
	ExecutionOnly         bool
	executionTemplateOnly bool
	DataRepairOnly        bool
	// AgentRunOnly marks a VM WakeAgentRun booted for one agent run. It is
	// also ExecutionOnly; ExecuteExecution refuses it and RunAgent requires it.
	AgentRunOnly bool
	// agentRunTrust is the CA and placeholders the run's request carries to
	// the guest; nil for a run without secrets.
	agentRunTrust *agentrunproto.EgressTrust
	// agentRunSecrets are the values the run's process gets, by variable.
	// They are kept in memory only, and masked in what the run writes.
	agentRunSecrets map[string]string
	// SandboxID is the sandbox session a VM was booted for
	// (ADR-20261027090013); empty for every other VM. Only a VM that carries
	// it serves sandbox calls, and only for that session. WakeSandbox sets
	// it.
	SandboxID string
	// vmEnded closes when the VM's process exits unexpectedly; exited says
	// it did. SandboxVMEnded makes the channel on demand. Both are guarded by
	// Manager.mu (sandbox_exit.go).
	vmEnded chan struct{}
	exited  bool
	// sandboxSession is the session owner's state while the session may be
	// adopted across a vmmd restart, nil otherwise (sandbox_adoption.go).
	// Guarded by Manager.mu.
	sandboxSession json.RawMessage
	// agentEgressIP is the VM's address in this node's agent tunnel slice
	// (ADR-20261117185346 §2); invalid for a VM on the tenant path.
	agentEgressIP netip.Addr
	// agentEgressSecretHeld is set before the gateway is given a credential
	// broker for this VM, so its adoption record stops saying adoptable
	// before the gateway holds a secret the journal must not
	// (agentEgressAdoptableLocked). Guarded by Manager.mu.
	agentEgressSecretHeld bool
	// AgentRunRelay is the run principal of the VM's relay; host-only.
	AgentRunRelay *AgentRunRelay `json:"-"`
	// privateDials limits the run's new private connections
	// (ADR-20261230130000 §2), made at the first. Guarded by Manager.mu.
	privateDials *rate.Limiter
	// ExecutionID is the Runs execution principal (the one-shot instance ID).
	// The lease and grant list are host-only broker inputs and must never be
	// serialized into guest-visible state.
	ExecutionID                     string   `json:"-"`
	ExecutionLeaseToken             string   `json:"-"`
	ExecutionOutboundIntegrationIDs []string `json:"-"`
	// AppTaskOnly marks a fresh deployment-attached VM that waits for exactly
	// one command. It retains normal app networking but cannot be used as an
	// ordinary routed app instance or by the source-execution API.
	AppTaskOnly bool
	// QualificationOnly marks an isolated GitOps candidate execution. Its
	// node-local service-proxy route is the only guest egress path; live app
	// network reconciles must not widen that private assessment policy.
	QualificationOnly bool
	// Paused marks a resident warm-pool restore. Paused instances are kept in
	// vmmd's live map but do not start liveness/framework monitors until the
	// scheduler explicitly resumes them.
	Paused bool
	// QuietPauseAfter is the ADR-1151 quiet pause delay; zero means the
	// instance keeps running between requests (quiet_pause.go).
	QuietPauseAfter time.Duration
	// IdleLadderEligible marks a request-serving instance the idle ladder's
	// observe mode measures (ADR-20261107122928; idle_ladder.go).
	IdleLadderEligible bool
	// IdleLadderGuardedPause marks an app the idle ladder may quiet-pause
	// behind its activity guard (idle_ladder_apps.go).
	IdleLadderGuardedPause bool
	// AgentWaitPauseAfter is an agent run's model-wait pause delay
	// (ADR-20261027090012; agent_wait_pause.go); zero means the run VM keeps
	// running while it waits on the model.
	AgentWaitPauseAfter time.Duration
	// AgentRunDeadline is an agent run's seller deadline when it is below
	// the request's timeout, the guest ceiling (ADR-20261027090016
	// amendment 3; agent_run_deadline.go). Zero: the request's timeout.
	// Guarded by Manager.mu.
	AgentRunDeadline time.Duration
	// Frozen (ADR-1151; freeze.go) marks an instance Freeze paused in place
	// for the frozen tier, until Thaw resumes it or teardown kills it.
	// FrozenSince is when that pause took effect. Both are guarded by
	// Manager.mu. Not to be confused with Paused, a warm-pool restore.
	Frozen      bool
	FrozenSince time.Time
	// FrozenTotal sums this instance's completed freezes, for the sandbox
	// session meter (sandbox_usage.go). Guarded by Manager.mu.
	FrozenTotal time.Duration
	// freezing is non-nil while a Freeze decides and pauses, and closes once
	// that freeze has settled either way. Guarded by Manager.mu.
	freezing chan struct{}
	// parking is non-nil while a terminal Park runs and closes once it ends;
	// parkHeld counts the forwards waiting on it (park_hold.go). Both are
	// guarded by Manager.mu.
	parking  chan struct{}
	parkHeld int64
	// IsJob marks run-to-completion VMs whose expected Firecracker exit is
	// settled by the lease-fenced job receipt, not the app liveness relay.
	IsJob bool
	// JobStartGateEnabled marks a held Job whose command can only begin after
	// the scheduler publishes runtime identity and calls ReleaseJobStart.
	JobStartGateEnabled bool
	// JobInteractive marks a Job whose guest holds its command for one
	// attached session (ADR-1330).
	JobInteractive bool
	// jobExit is the job's exit once its guest reported it (RecordJobExit).
	jobExit *JobExitPayload
	// ADR-098 C11: phase-decomposed wake timings stamped at the
	// three boundary sites inside Wake / bringUp so the vmmd
	// WakeResponse can carry the typed scalars (restore_ms /
	// netns_tap_ms / guest_ready_ms). 0 means "not measured"
	// (the gate from the previous version is non-additive).
	// RestoreMs is non-zero only on Method == WakeRestore.
	// NetnsTapMs is non-zero for both methods; the netns + TAP
	// setup runs in every wake. GuestReadyMs is the round-trip
	// from wake RPC return to the guest-init framework-ready
	// DGRAM (issue #470 / PR #543) — it carries the cost the
	// aggregate wake latency has been hiding.
	RestoreMs    int64
	NetnsTapMs   int64
	GuestReadyMs int64
	// StartupOOM: the guest reported a workload OOM kill (ADR-121) before
	// this wake returned, yet the instance became ready. The wake's latency
	// includes the app's memory exhaustion, which is the app's fault, not
	// the platform's.
	StartupOOM bool
	// RestoreError is populated when a requested snapshot restore falls
	// back to a successful cold boot. It is diagnostic-only: the fallback
	// remains a successful wake, but vmmd must retain the reason so an
	// operator can distinguish a stale snapshot from a guest resume-hook
	// failure (including its ACK code).
	RestoreError string
	// RestoreFallbackReason is the closed reason for a successful cold-boot
	// fallback: WakeReasonAfterRestoreFailed (customer-facing) after an
	// application restore hook failure, RestoreFallbackNodeLocal (operator
	// only) when the failure was this node's. Empty for other failures,
	// planned cold boots, and successful restores.
	RestoreFallbackReason string
	// BaseScanGrace reports that the base scan gate admitted this boot only
	// inside api.BaseScanCriticalBootGrace (a fixable CRITICAL on its base).
	BaseScanGrace bool
	// AppID is the apps.id UUID the instance was woken for.
	// UpdateEgressAllowlist (PR-B, ADR-031+033) uses it to walk
	// the live map keyed by app instead of by instance, so a
	// single PATCH on apps.egress_allowlist patches every live
	// instance of the app without the caller enumerating them.
	// Stored on the instance (not the Lease) so the Lease
	// stays allocator-owned and the Instance carries the
	// schedd-owned app identity.
	AppID string
	// WakeID and NodeID bind traffic-readiness observations to this live VM.
	WakeID, NodeID string
	appResources   appResourceSample

	// AccountID is the apps.account_id the instance was woken
	// for (mirrors AppID). Captured from WakeRequest.AccountID
	// so the host renderer (ADR-119 redesign) can mint an
	// `account=` comment in the SNAT rule for audit + nag
	// dashboards. The Lease intentionally does NOT carry the
	// account ID — it's allocator-owned and instance-id-keyed;
	// the Instance carries the schedd-owned app identity.
	AccountID string

	// DeploymentID (issue #463 / ADR-069 / PR-B AC #1) is the
	// deployments.id UUID the instance was woken for. Captured at
	// Wake time from WakeRequest.DeploymentID so the vsock DGRAM
	// sidecar-init-failed dispatch path can flip the deployments
	// row to status='failed' with the literal CodeInitSidecarFailed
	// via state.Store.SetDeploymentFailed — no pg_notify bridge,
	// no apid round-trip. Empty on legacy single-workload wakes
	// (pre-PR-B callers don't carry a deployment_id on the wire);
	// the dispatch path is tolerant of "" and skips the flip.
	DeploymentID         string
	StaticEgressExcluded bool // non-production deployments never use the app pin
	// PrivateNetworkExcluded keeps an environment branch instance off its
	// app's private networks: replays of the app's attachment skip it
	// (ADR-20261031193635 section 6).
	PrivateNetworkExcluded bool

	// LivenessProbe preserves the per-deployment probe override across a
	// migration pause/resume cycle. It is copied from WakeRequest so ResumeVM
	// can restart the monitor with the same configuration.
	LivenessProbe json.RawMessage
	// ReadinessProbe preserves the continuous primary-app traffic policy across
	// migration pause/resume so the replacement monitor uses the same config.
	ReadinessProbe json.RawMessage

	// AllowlistHandleV4 / V6 are the nft handles of the
	// per-netns allowlist accept rules captured at Wake time (or
	// at the previous successful UpdateEgressAllowlist). Used by
	// UpdateEgressAllowlist to delete the prior rule by handle
	// before inserting the new one — the in-place patch that
	// keeps the live netns in sync without a cold-wake. Zero
	// when the family half is empty (no rule was emitted at
	// Wake / patch time). The handle is captured by re-listing
	// the chain with `nft -a list chain` after the rule is
	// inserted; the metal test exercises this code path; the
	// unit suite stubs it out.
	AllowlistHandleV4 uint64
	AllowlistHandleV6 uint64
	// PrivateNetworkHandleV4 / V6 identify the explicit private-network
	// accept rules. They are maintained separately from the public-egress
	// allowlist because a VPC attachment is additive.
	PrivateNetworkHandleV4 uint64
	PrivateNetworkHandleV6 uint64

	// Plan is the apps row's owning plan tier (issue #301, ADR-044).
	// Stored on the Instance so Destroy (pkg/fcvm/vmm.go) can compute
	// the per-plan cgroup scope path (ParentCgroupFor) without
	// needing to thread the plan through the vmm-side Lease type.
	// The Lease stays allocator-owned and instance-id-keyed; the Plan
	// is schedd-owned and recorded at Wake time.
	Plan api.Plan
	// RequestConcurrency is the HTTP admission limit schedd sent with the
	// wake (ADR-20261101215228); 0 keeps the plan's concurrency_per_vm. It
	// is not journaled: an instance adopted after a vmmd restart keeps the
	// plan bound until its next wake.
	RequestConcurrency    int
	httpForwardGeneration string

	// Port (issue #460 / ADR-053, PR-C) is the per-deployment
	// override port copied from WakeRequest.Port. The vmmdgrpc
	// forwarder reads this to resolve the per-instance guest dial
	// port (server-side default to netns.AppPort when 0). 0 on
	// instances that pre-date PR-C and on legacy callers that
	// never set the wire field; the wire-level default at the
	// buildBridgeScript boundary keeps those legacy instances
	// dial-able on 8080.
	Port int

	// HealthcheckPath is the optional HTTP readiness path copied from
	// WakeRequest. It remains empty for either gRPC readiness or legacy
	// TCP readiness. Stamped on Instance for readers that resolve it
	// without a second request lookup (PR-C mirror).
	HealthcheckPath string
	// ProbeHost is WakeRequest.ProbeHost, kept for the prime burst.
	ProbeHost       string
	HealthcheckGRPC bool
	// HealthcheckGRPCService is the health.v1 service gRPC readiness checked;
	// plan-default liveness checks the same service.
	HealthcheckGRPCService string
	// RoutedPortRawTCP is WakeRequest.RoutedPortRawTCP: a raw TCP server
	// gets no plan-default HTTP liveness probe.
	RoutedPortRawTCP         bool
	ImageHealthcheckRequired bool
	// StartupDeadlineS is the per-app readiness budget from the lifecycle
	// contract. 0 preserves the vmmd default for legacy callers.
	StartupDeadlineS int
	// ExecutionMode is the declared ADR-137 lifecycle mode from WakeRequest.
	// Worker and job instances have no HTTP contract, so the plan-default
	// /healthz liveness probe does not apply to them.
	ExecutionMode string

	// WorkloadNames (issue #463 / ADR-069 / PR-B) is the set of
	// workload names whose cgroup child scopes vmmd wrote under
	// the per-instance scope at Wake time. Nil/empty = legacy
	// single-workload path (no child scopes exist). The set
	// starts with "main" and appends each sidecar name in
	// stability order (the order schedd sent in WakeRequest.
	// Sidecars). Captured so cleanup() can remove the child
	// scopes BEFORE the parent scope (which vmm.Kill does via
	// os.RemoveAll). The kernel cascade-removes children when
	// the parent goes away, but on a slow controller the parent
	// removal can race with leakcheck; the explicit pre-remove
	// shortens the leak window.
	WorkloadNames []string

	// Characterization (ADR-051 Phase 4 / PR-D) is the
	// CharacterizationReport the host received via
	// WaitCharacterizationReport during this cold boot. Empty on
	// restore (warm wake inherits the class from the apps row) and
	// empty on cold-boot timeouts (the caller falls back to the
	// scan-hint class). The field is settable here so Manager.Wake
	// can populate it post-bringUp; vmmdgrpc then ships it on the
	// wire as WakeResponse.characterization so schedd can persist
	// it via SetAppWorkloadClass.
	Characterization api.CharacterizationReport

	// Runtime (issue #470 / PR #470-FU-B) is the runtime id
	// ("node22", "python312", …) the app was woken for. Stored on
	// the Instance so the framework-ready receipt handler can
	// stamp the per-instance `framework_ready_at` time and observe
	// it under the `runner` label that the engine and the
	// telemetry layer need. Comes from app.Runtime at Wake time
	// (engine.go line 934 etc) — the source of truth is the app
	// row, not the wire.
	Runtime string

	// FrameworkReadyAt records the wall-clock moment the guest's
	// runner emitted its first non-5xx response (issue #470 /
	// PR #470-FU-B). nil until the FrameworkReady RPC fires;
	// vmmd stamps it from the cmd/vmmd DGRAM recv loop on port
	// 1027 (msg=4). The engine's captureWarmSnapshot (PR
	// #470-FU-A) waits on this timestamp before issuing the
	// warm-tier PauseAndSnapshot. Held on the Instance (not the
	// Lease) because the engine reads it via DB Set/Clear
	// (migrations/00112) and the vmmd side wants the same
	// ephemeral truth for the duration of the wake so the
	// histogram observation has the right `app`/`runner` labels.
	//
	// Aligned with state.Instance.FrameworkReadyAt (*time.Time)
	// so the value can round-trip across the vmmd ↔ schedd
	// boundary without a nil-vs-zero-value ambiguity. The
	// pointer is the right knob here: "no signal yet" and
	// "signal landed at unix-time-zero" are observably
	// distinct, and the latter never happens.
	FrameworkReadyAt *time.Time
	// Disk telemetry is sampled inside the guest from the merged writable
	// application filesystem. It is intentionally live-only: no persistent
	// volume or billing state is implied by these fields.
	DiskUsedBytes     int64
	DiskCapacityBytes int64
	DiskPressure      DiskPressure
	DiskSampledAt     time.Time
	// EgressNewDstPerMin is the distinct destinations this instance first
	// contacted in the last minute (ADR-361 decision 6), set by vmmd's
	// per-namespace counter poll. EgressFanoutValid is false until the
	// first window has been observed.
	EgressNewDstPerMin int64
	EgressFanoutValid  bool
	// InternalTxBytes is the cumulative bytes this instance sent to
	// Gregale-internal destinations (billing review R8-2), accumulated from
	// the per-namespace faas_internal_tx counter deltas so a counter reset
	// does not lower it. InternalTxValid is false until the first poll.
	InternalTxBytes uint64
	InternalTxValid bool
	// EgressFloodDropsPerMin is the new flows dropped in the last minute for
	// exceeding the per-destination rate (ADR-361 decision 9). It is
	// recorded in the same poll tick as the fan-out sample.
	EgressFloodDropsPerMin int64
	// resolvedEgress is when each address vmmd added to this instance's
	// egress_resolved set expires (ADR-373), so repeated lookups of the
	// same name skip the nft call until half the TTL has passed.
	networkPolicyMu *sync.Mutex // initialized under Manager.mu; snapshots must not copy a mutex
	resolvedEgress  map[netip.Addr]time.Time
	// databaseEgress is when each address . port pair in this instance's
	// egress_db set expires (ADR 20261026150000), on the same rule.
	databaseEgress map[databaseEgressKey]time.Time
	// environmentBranch names the branch databases a contained branch
	// instance may reach; branchDatabaseEgress is when each pair in its
	// branch_db set expires (ADR-20261031193635).
	environmentBranch    *environmentBranchContainment
	branchDatabaseEgress map[databaseEgressKey]time.Time
	// webDomains are the registrable domains a web-mode sandbox session
	// was granted, which SandboxWebDistinctDomains bounds
	// (ADR-20261112121456 §4).
	webDomains map[string]struct{}
	// webAllow and webDeny are the session's domain policy
	// (ADR-20261117091026 §3); both empty is none.
	webAllow, webDeny []string
	// webLog holds the domains granted or refused since vmmd last drained
	// them (ADR-20261117091026 §4); webRefusedLogged bounds the refused
	// ones a session reports.
	webLog           []SandboxWebDomain
	webRefusedLogged map[string]bool
	// traffic is the session's traffic log since it was last collected; nil
	// without one, or until the owner of an adopted session asks
	// (ADR-20261228185458 §3).
	traffic *sandboxTrafficLog
	// sandboxGrantNames are the names each granted address of a sandbox
	// session's VM was resolved for, so a live policy change revokes only
	// addresses no allowed name holds (ADR-20261210094342 §4).
	sandboxGrantNames map[netip.Addr]map[string]struct{}
	// sandboxRulePairs is when each address . port pair in a web-mode
	// session's egress_rule_pairs set expires (ADR-20261211105334 §3).
	sandboxRulePairs map[databaseEgressKey]time.Time
	// sandboxNetworkBroken: a live network update failed part way, so the
	// VM's policy is between two revisions and no later update may build on
	// it (ADR-20261210094342 §4); the session ends.
	sandboxNetworkBroken bool
	// sandboxNetworkMu serialises live network updates to the VM;
	// sandboxNetworkRevision is the last one applied, so a revision sent
	// again (after a stream reattach) is answered without redoing it.
	sandboxNetworkMu       *sync.Mutex
	sandboxNetworkRevision int64
	// sandboxGrantNamesUnknown: the session was adopted across a vmmd
	// restart, so the addresses granted before it have no recorded names;
	// the next policy change revokes them (ADR-20261122132055 amendment
	// "adoption across a vmmd restart").
	sandboxGrantNamesUnknown bool
	// TailCount (issue #667 / ADR-078) is the in-memory
	// mirror of the per-instance `tail_count` SQL column.
	// Incremented by the runner's WaitGroup each time a
	// waitUntil(promise) is registered (PR 3 does NOT wire
	// the increment — that lives in PR 3's runner-side tail
	// host on the guest; the host only sees decrements via
	// the 0x04 DGRAM receipt path). The schedd reaper (PR
	// 4) reads Instance.TailCount via state.GetInstance to
	// gate the park path: a wake with tail_count > 0 is
	// NOT idle-eligible. Mirrors state.Instance.TailCount
	// so the Manager is the single owner of the in-memory
	// copy.
	TailCount int
	// functionExecutions is incarnation-scoped ownership, guarded by Manager.mu.
	// It is independent of legacy terminal-only tail counters and database rows.
	functionExecutions *functionExecutionState
	// tailSecondsAccum (issue #667 / ADR-078) is the in-memory
	// accumulator of wall-clock seconds spent draining waitUntil
	// tasks since the previous Sampler tick. Each call to
	// MarkInstanceTailTerminal adds `ceil(elapsedMs / 1000)` to
	// this field; the meterd Sampler reads + atomically resets
	// it via ReadAndResetTailSeconds once per minute so the
	// per-instance tail_seconds is written to usage_minutes
	// (informational only — does NOT enter billing; pinned by
	// pkg/meter/pusher_shadow_test.go::TestPushHour_ExcludesTailSeconds).
	// Reset to 0 on every Wake. Mirrors pkg/state/types.go
	// where it lives on DailyUsage after the meterd rollup.
	tailSecondsAccum int64
	// adoptionVCPUs and adoptionMemSizeMiB are the machine configuration the
	// guest was launched with, recorded in its adoption block (ADR §1).
	adoptionVCPUs      int
	adoptionMemSizeMiB int
	// adoptionOp is the operation intent in flight, recorded in the
	// adoption block. Guarded by Manager.mu.
	adoptionOp *resourceAdoptionOp
	// devPatched marks a guest served a developer live patch (ADR-740),
	// recorded in its adoption block so a successor keeps refusing its
	// snapshots. Guarded by Manager.mu.
	devPatched bool
	// bridge is the instance bridge unit run recorded in the adoption block
	// (instance_bridge.go). Guarded by Manager.mu.
	bridge *resourceAdoptionBridge
	// migrationPaused marks a live-migration source SnapshotKeepAlive left
	// paused for the migration lease owner, who alone may resume or destroy
	// it. Recorded in the adoption block, so a successor keeps it paused.
	// Guarded by Manager.mu.
	migrationPaused bool
	// warmSpare marks a warm-pool restore not yet claimed: it stays paused
	// until ResumeWarmInstance. Paused alone cannot say so, because it stays
	// set on a claimed warm instance. Recorded in the adoption block.
	// Guarded by Manager.mu.
	warmSpare bool
	// resumeIdentity is the identity schedd assigned this instance at wake.
	// Every later resume hook carries it (ADR-20261107160000): a warm-pool
	// restore sends no hook until it is promoted.
	resumeIdentity ResumeIdentity
}

// LiveEgressInstance is the minimal live-instance view needed by vmmd's
// per-namespace egress counter poller. Keeping this separate from Instance
// prevents the telemetry loop from depending on mutable runtime state.
type LiveEgressInstance struct {
	AppID     string
	AccountID string
	Netns     string
	// StaticEgressIP is the static egress address the instance's flows
	// leave from (ADR-20261128090000); zero is the node's shared egress
	// address. It follows the same rule as the host SNAT render.
	StaticEgressIP netip.Addr
	// UDP: a sandbox session whose policy lists UDP addresses
	// (ADR-20261226104500).
	UDP bool
}

// SnapshotLiveEgress returns a point-in-time instance → app/netns map. The
// copy lets callers perform namespace I/O without holding Manager.mu.
func (m *Manager) SnapshotLiveEgress() map[string]LiveEgressInstance {
	// Same lock order as the host policy render: the pin map, then m.mu.
	m.perAppStaticIPMu.RLock()
	pins := make(map[string]netip.Addr, len(m.perAppStaticIP))
	for appID, ip := range m.perAppStaticIP {
		if ip != nil && !m.perAppStaticBlocked[appID] {
			pins[appID] = *ip
		}
	}
	m.perAppStaticIPMu.RUnlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]LiveEgressInstance, len(m.live))
	for instance, live := range m.live {
		if live.QualificationOnly {
			continue
		}
		entry := LiveEgressInstance{AppID: live.AppID, AccountID: live.AccountID, Netns: live.Net.Netns,
			UDP: netns.SandboxRulesOpenUDP(live.Net.SandboxRuleRanges)}
		if ip, pinned := pins[live.AppID]; pinned && !live.StaticEgressExcluded && !live.Net.Quarantine &&
			live.Lease.HostIP.IsValid() && live.Lease.HostIP.Is4() {
			entry.StaticEgressIP = ip
		}
		out[instance] = entry
	}
	return out
}

// DiskPressure is the bounded operator signal derived from one guest disk
// sample. The thresholds are deliberately coarse so transient filesystem
// fluctuations do not create a high-cardinality event stream.
type DiskPressure uint8

const (
	DiskPressureUnknown DiskPressure = iota
	DiskPressureNormal
	DiskPressureNearFull
	DiskPressureFull
)

func (p DiskPressure) String() string {
	switch p {
	case DiskPressureNormal:
		return "normal"
	case DiskPressureNearFull:
		return "near_full"
	case DiskPressureFull:
		return "full"
	default:
		return "unknown"
	}
}

// DiskUsage is the latest validated guest filesystem sample for one live VM.
type DiskUsage struct {
	UsedBytes     int64
	CapacityBytes int64
	Pressure      DiskPressure
	SampledAt     time.Time
}

func diskPressure(used, capacity int64) DiskPressure {
	if capacity <= 0 || used < 0 || used > capacity {
		return DiskPressureUnknown
	}
	ratio := float64(used) / float64(capacity)
	switch {
	case ratio >= 0.95:
		return DiskPressureFull
	case ratio >= 0.80:
		return DiskPressureNearFull
	default:
		return DiskPressureNormal
	}
}

// ClassifyDiskPressure converts a guest writable-filesystem sample into the
// bounded pressure signal used by vmmd and schedd. Keeping the threshold
// calculation here gives every consumer the same 80% near-full and 95% full
// semantics while preserving Unknown for malformed samples.
func ClassifyDiskPressure(used, capacity int64) DiskPressure {
	return diskPressure(used, capacity)
}

// Manager tracks live instances and serialises nothing on the hot path beyond a
// short-held map lock. Safe for concurrent Wake/Destroy.
type Manager struct {
	executionTemplateCaptureActive  atomic.Int32
	runDisks                        runDiskReservations
	financialEgressRead             func(string) (uint64, error)
	computeAuthority                FinancialComputeAuthority
	computeNode, computeIncarnation string
	computeLeases                   map[string]*localComputeLease
	computeRecoveryMu               sync.Mutex // serializes reconstruction of missing local receipts
	computeBypassGuard              func(context.Context, string) error
	dataRepair                      *dataRepairRuntime
	rehearsalNetworkPolicies        RehearsalNetworkPolicyStore
	// environmentBranchEgress is the durable contained-branch authority
	// (ADR-20261031193635); environmentBranchPolicies caches deployments
	// read as uncontained.
	environmentBranchEgress   EnvironmentBranchEgressAuthority
	environmentBranchPolicies environmentBranchPolicyCache
	rehearsalRecorders        map[string]*rehearsalrecorder.Session
	// outboundRelayEnabled advertises vmmd's streaming relay to
	// outbound-enabled Runs (ADR-990).
	outboundRelayEnabled      atomic.Bool
	scanRefresh               scanRefreshCoalescer // O36: one canonical scan re-read per refusal burst
	alloc                     *Allocator
	nativeRecoveryReady       bool // guarded by mu; precedes all native admission
	nativeRecoveryFlight      *nativeRecoveryInitFlight
	nativeRecovered           map[string][]Lease
	nativeQualificationNodeID string // startup-only local identity; empty disables attempt-aware admission
	preparedNetworks          *preparedNetworkPool
	// preparedSandboxNetworks admits sandbox sessions to that pool
	// (ADR-149 amendment 2026-12-21).
	preparedSandboxNetworks bool
	run                     Runner
	// captureRunner (tier-2 PR-B) is the optional stdout-aware
	// handle used by captureAllowlistHandles to read `nft -a list
	// chain` output and resolve the freshly-added allowlist
	// rule's kernel-assigned handle. nil means "no capture
	// available"; the wake path then leaves AllowlistHandle{V4,V6}
	// at 0, and UpdateEgressAllowlist will add the new rule
	// alongside the prior one (still correct, just leaves an
	// orphan until the next patch picks it up via the chain
	// list). Production wires the metal runner that wraps
	// exec.CommandContext with CombinedOutput; unit tests can
	// stub via WithCaptureRunner.
	captureRunner      CaptureRunner
	publicForwardProbe publicForwardHostProbe // startup-only; zero uses native host observations
	vmm                VMM
	paths              Paths
	fcVersion          string // the running Firecracker version; snapshots load only on a match
	log                *slog.Logger
	// sandboxIdentitySigner is set once at startup, after the vsock
	// receivers are registered.
	sandboxIdentitySigner atomic.Pointer[SandboxIdentitySigner]
	// sandboxRequestSigner is set the same way (ADR-20261226130000).
	sandboxRequestSigner atomic.Pointer[SandboxRequestSigner]

	mu   sync.Mutex
	live map[string]*Instance
	// Forwarding permits belong to the live instance generation, not a gateway
	// process. Cleanup drains them before recycling its network or lease.
	httpForwards map[string]*httpForwardGeneration
	// httpAdmissionDisabled is the FAAS_HTTP_ADMISSION=off kill switch.
	httpAdmissionDisabled bool
	// qualificationInstances owns isolated qualification targets without
	// making them discoverable through serving lookups, CID routing, health
	// loops, or app policy fan-out. Guarded by mu.
	qualificationInstances map[string]*Instance
	// qualificationConfigReceiptWaiters binds the guest-init environment
	// acknowledgement to one private qualification boot attempt. The key is
	// the reserved instance ID; the random token and per-instance vsock channel
	// fence stale acknowledgements from other boots.
	qualificationConfigReceiptWaiters map[string]*qualificationConfigReceiptWaiter
	// appResolved is each app's recently resolved addresses on this node
	// with their expiry (ADR-373), used to seed a new instance's
	// egress_resolved set: a restored snapshot may reconnect to addresses
	// its guest resolved before the snapshot.
	appResolved map[string]map[netip.Addr]time.Time
	// appDatabaseResolved is the same per app for bound managed databases'
	// address . port pairs (ADR 20261026150000).
	appDatabaseResolved map[string]map[databaseEgressKey]time.Time
	// ADR-570: serialize circuit updates and pending-network registration so
	// a wake cannot miss a policy change before it enters the live map.
	egressCircuitMu           sync.Mutex
	egressCircuitEnabled      bool
	appEgressCircuits         map[string][]netns.EgressCircuitTarget
	appEgressCircuitRevisions map[string]int64
	egressCircuitSource       func(context.Context, string) (netns.EgressCircuitSnapshot, error)
	egressCircuitNetworks     map[string]egressCircuitNetwork
	// dnsGatingOff is the operator's emergency switch for ADR-373 DNS-gated
	// egress on this node (FAAS_EGRESS_DNS_GATING=off). Gating is on by
	// default; turning it off keeps every other egress control.
	dnsGatingOff bool
	// sandboxWebNodeEgress lets web-mode sandbox sessions boot on a node
	// without the ADR-372 tenant egress gateway (FAAS_SANDBOX_WEB_NODE_EGRESS,
	// development and test fleets only; ADR-20261112121456 §3).
	sandboxWebNodeEgress bool
	// tenantIPv6 gives VMs created from now on IPv6 egress when
	// tenantIPv6For allows it (ADR-20261213134629 §6).
	tenantIPv6 bool
	// tenantIPv6BridgeAddr is br-tenants' IPv6 address, set by
	// PrepareTenantIPv6Bridge; ensureTenantIPv6Bridge re-asserts it.
	tenantIPv6BridgeMu   sync.Mutex
	tenantIPv6BridgeAddr netip.Prefix
	tenantIPv6BridgeSeen time.Time
	// releaseConnectionsOnDestroy resets an app guest's TCP connections
	// before teardown destroys it (ADR-20261109130000).
	releaseConnectionsOnDestroy bool
	// appCPUPolicyUpdates serializes concurrent desired-policy changes so an
	// older request cannot finish after a newer one and leave existing VMs at
	// the stale quota. appCPUPolicies is guarded by mu and also fences a Wake
	// that began with an older app config but has not yet published as live.
	appCPUPolicyUpdates  sync.Mutex
	appCPUPolicies       map[string]appCPUPolicy
	appEgressPolicyLocks sync.Map                   // app ID -> cancellable read/write gate
	appEgressPolicies    map[string]appEgressPolicy // guarded by mu
	// Boot grants belong to this native process, not the gRPC adapter. mu
	// protects replay consumption, process identity and cancellation flights.
	runtimeAdmissionNodeID      string
	runtimeAdmissionIncarnation string
	runtimeAdmissionTokens      map[string]time.Time
	runtimeAdmissionInstances   map[string]time.Time
	runtimeAdmissionFlights     map[string]*runtimeAdmissionFlight
	// instanceFlights covers boots and live operations that can resume a guest.
	// Destroy/Stop cancel and join them before looking up the VM for teardown.
	instanceFlights   map[string]*instanceFlight
	instanceStops     map[string]*instanceStop
	pendingCleanup    map[string]*instanceCleanup
	appAdmissionGuard func(context.Context, string) error // configured before serving
	observedDrain     *hostAbsence                        // nil: only the native journal retires drain members
	// pendingProcessExits closes the small hand-off race between
	// JailerVMM reporting a child exit and Wake publishing the
	// instance into live. A process can pass readiness and exit
	// before the final live-map insert; retaining the exit under the
	// same mutex lets Wake fail closed instead of registering a dead
	// instance. Entries are consumed by Wake or cleared by cleanup.
	pendingProcessExits map[string]int
	// ADR-472: observed restart survivors have no reconstructed lifecycle
	// owner. Their slots and IDs stay quarantined; they are never live-map
	// entries, cleanup identities or permission to replay a failure report.
	restartQuarantine    map[string]struct{}
	restartInventoryDone bool
	resourceJournal      *ResourceJournal
	// anchorNetns re-creates an adopted guest's netns binding; tests replace
	// it. nil uses anchorAdoptedNetns.
	anchorNetns func(name string, pid int, want resourceFileIdentity) (*resourceAsset, error)
	// killRefused ends a proven guest that adoption refused
	// (killRefusedSurvivor); nil uses killProvenGuest. Tests replace it.
	killRefused func(resourceProcessIdentity) error
	// adoption writes version-7 adoption blocks once EnableAdoptionRecords
	// is called; nil writes none. Atomic so state changes can mark an
	// instance whether or not they hold mu.
	adoption atomic.Pointer[adoptionWriter]
	// adoptAdmittedRuntimes: see WithAdoptAdmittedRuntimes.
	adoptAdmittedRuntimes bool
	// adoptionDriveBase: see WithAdoptionDriveBase.
	adoptionDriveBase bool
	// adoptSandboxSessions: see WithSandboxAdoption.
	adoptSandboxSessions bool
	// sandboxSlice holds faas-tenant-sandbox.slice's startup weight while
	// sessions start (sandbox_slice.go).
	sandboxSlice sandboxSliceCPU
	// sandboxCPUSlice: see WithSandboxCPUSlice.
	sandboxCPUSlice bool
	// flatTenantCgroups: see WithFlatTenantCgroups.
	flatTenantCgroups          bool
	resourceLinks              map[string]ownedResourceLink
	linkProbe                  func(string, int) (*resourceLinkIdentity, error)
	linkContext                func() (*resourceMountIdentity, error)
	linkDelete                 func(int) error
	resourceNetworks           map[string]resourceAsset             // observed by this running owner only
	namespaceProbe             func(string) (*resourceAsset, error) // tests inject kernel observations
	namespaceContext           func() (*resourceMountIdentity, error)
	processGenerations         map[string]uint64
	processStartedAt           map[string]time.Time
	nextProcessGeneration      uint64
	managedPostgresDrainNodeID string // configured local compute identity, before serving
	// waking marks leases between acquisition and live-map publication.
	// ProcessExited records a pending marker only for this narrow phase;
	// an exit observed after explicit Destroy has removed live must not
	// be mistaken for a future Wake of the same id. A Wake records the
	// request's runtime identity so a booting guest can register its
	// secret execution before exec (ADR-508), ahead of publication.
	waking map[string]wakingInstance
	// bootingEgress is the network owner of each booting guest whose
	// namespace exists, until publication or teardown (booting_egress.go).
	// Guarded by mu.
	bootingEgress map[string]*Instance
	// provenWorkers holds the deployments whose declared worker passed the
	// full characterization window on this node; their later cold boots
	// use the short window (ADR-20261018101500). Guarded by mu. Losing it on restart
	// costs one full window per deployment.
	provenWorkers map[string]struct{}
	exportDirs    map[string]string // instance -> host export dir (builder VMs only, M6)
	// cidToID (issue #470 / PR #470-FU-B) is the reverse
	// Firecracker-vsock-CID → instance id index the framework_ready
	// DGRAM receipt path uses to resolve the peer CID to a live
	// Instance in O(1). Populated on BringUp and removed on
	// Destroy / Park along with the live-map entry. The CID is
	// derived from Lease.Slot via GuestVsockCID(slot) and is
	// globally unique per live instance (slot is allocated
	// linearly by the allocator). Guarded by mu.
	cidToID map[uint32]string
	// cooldownByDeployment (issue #554 closure / ADR-078, code
	// review #725 finding F1) is the per-deployment liveness
	// cooldown stamp map. Keyed on deployments.id (the
	// deploymentID that survives across cold boots: schedd
	// threads it into the new Instance row at CreateInstance and
	// Wake stamps it onto the live record at BringUp, so the
	// cold-boot replacement can read the stamp the dying instance
	// wrote). The previous design stamped the dying Instance and
	// Park deleted the entry — the replacement saw zero and the
	// gate was structurally a no-op in production. Stamps are
	// written by ReportLivenessFailed; reads are by the
	// per-instance liveness loop via
	// LastLivenessDestroyAtForDeployment. Guarded by mu.
	cooldownByDeployment map[string]time.Time
	// metrics is the cold-boot fallback counter (vmmd_cold_boot_fallback_total).
	// nil-safe: bringUp calls m.metrics.ObserveFallback() which no-ops when nil,
	// so unit tests that construct a Manager without metrics don't need a stub.
	metrics *ColdBootMetrics
	// frameworkReadyMetrics (issue #470 / PR #470-FU-B) is the
	// optional `vmmd_guest_framework_warmup_seconds` histogram the
	// vmmd cmd wires via WithFrameworkReady. nil-safe:
	// MarkInstanceFrameworkReady calls ObserveWarmup on a nil-safe
	// receiver so unit tests that drive Manager directly without
	// metrics don't need a stub.
	frameworkReadyMetrics *FrameworkReadyMetrics
	diskMetrics           *DiskMetrics
	// wakePhaseMetrics (ADR-098 C11) is the optional
	// `vmmd_wake_phase_duration_seconds` histogram the vmmd cmd
	// wires via SetWakePhaseMetrics. nil-safe: Wake calls
	// ObserveWakePhase on a nil-safe receiver so unit tests that
	// drive Manager directly without metrics don't need a stub.
	wakePhaseMetrics *WakePhaseMetrics
	// frameworkReadyStamper (issue #470 / PR #470-FU-B) is the
	// optional SQL persistence seam the vmmd cmd wires via
	// WithFrameworkReadyStamper. nil-safe:
	// MarkInstanceFrameworkReady calls SetFrameworkReadyAt on
	// a nil-safe receiver so unit tests that drive Manager
	// directly without a stamper don't need a stub. The
	// engine's captureWarmSnapshot (PR #470-FU-A) reads back
	// the column via pgstore.InstanceByID (state.Instance.
	// FrameworkReadyAt is the row-side pointer).
	frameworkReadyStamper FrameworkReadyStamper
	// tailTerminalStamper (issue #667 / ADR-078) is the
	// optional SQL persistence seam the vmmd cmd wires via
	// WithTailTerminalStamper. nil-safe:
	// MarkInstanceTailTerminal calls DecrementInstanceTailCount
	// on a nil-safe receiver so unit tests that drive Manager
	// directly without a stamper don't need a stub. The
	// schedd reaper (PR 4) reads back the `tail_count` column
	// to gate the park path on tail_count == 0.
	tailTerminalStamper TailTerminalStamper
	// livenessMetrics (issue #554 / ADR-078) is the optional
	// Prometheus collector pair the vmmd cmd wires via
	// WithLivenessMetrics. nil-safe:
	// livenessRecorder.ObserveProbe / SetConsecutiveFailures
	// guard on nil so unit tests that construct a Manager
	// without metrics don't need a stub. The two collectors
	// (vmmd_guest_liveness_probe_seconds histogram,
	// vmmd_guest_liveness_consecutive_failures per-instance
	// gauge) are the load-bearing observability surface: the
	// dashboard's "liveness probe: success / failure" panel
	// queries the histogram, the "live consecutive-failure
	// distribution" panel queries the gauge.
	livenessMetrics *LivenessMetrics
	// livenessRelay (issue #554 / ADR-078) is the optional
	// function the vmmd cmd wires via WithLivenessSink. The
	// poll goroutine calls it whenever the consecutive-failure
	// counter reaches the per-plan N (default 3). The relay is
	// how vmmd plumbs the failure to schedd's
	// Engine.DestroyForLivenessFailure — schedd is the only
	// writer to instances (spec §6), so the destroy path
	// MUST live on the schedd side. nil-safe: the poll
	// goroutine guards on nil so a missing wire (a unit
	// test that doesn't construct a relay) is a no-op.
	//
	// The relay is invoked from a per-instance poll goroutine
	// whose lifecycle is owned by livenessRegistry (see below)
	// and started by Manager.bringUp / cancelled by Manager.Park
	// — same shape as the framework_ready DGRAM listener.
	livenessRelay LivenessFailedSink
	// workloadOOMRelay (Cluster C / ADR-121) is the optional
	// function the vmmd cmd wires via WithWorkloadOOMSink. The
	// framework_ready_recv dispatcher calls it whenever the
	// guest-init emits a DGRAM type 0x05 on port 1027
	// (guest-init's cgroup.events "oom_kill" listener observed
	// a kill on the per-VM workload cgroup v2 leaf). The relay
	// is how vmmd plumbs the observed (peakMB, planMB) payload
	// to schedd's Engine.DestroyForWorkloadOOMFailure — schedd
	// is the only writer to instances (spec §6), AND the only
	// component that holds the deployment lock needed to
	// stamp CodeAppRuntimeOOM via SetDeploymentFailedEx. nil-safe:
	// the dispatcher guards on nil so a missing wire (a unit
	// test that doesn't construct a relay) is a no-op.
	//
	// The relay is invoked from the framework_ready_recv DGRAM
	// loop whose lifecycle is owned by the per-instance
	// manager bringUp — same shape as the liveness poll
	// goroutine. Best-effort: a failed relay is logged + dropped
	// because the workload is already dead and the VM is about
	// to be torn down by the manager's destroy path.
	workloadOOMRelay WorkloadOOMSink
	// memoryPressureRelay forwards guest memory-pressure reports to schedd,
	// which queues an automatic heap capture (ADR-1155). nil drops them.
	memoryPressureRelay MemoryPressureSink
	// livenessRegistry (issue #554 / ADR-078 / PR review fix)
	// is the per-instance poll goroutine registry the cmd/vmmd
	// main loop wires via WithLivenessProbes. The Manager owns
	// the lifecycle (start on BringUp success, cancel on Park
	// or Destroy) so the per-VM goroutine count tracks the live
	// instance count. nil-safe: a Manager constructed without
	// the registry (a unit test, or a default-local vmmd run)
	// skips the start/cancel calls entirely.
	livenessRegistry *LivenessRegistry
	// livenessDefaultCfg is the per-plan Hobby/Pro/Scale default
	// (api.Plan.LivenessPeriodSeconds / LivenessConsecutiveFailures /
	// LivenessCooldownSeconds) the cmd/vmmd main loop resolves at
	// construction and hands to WithLivenessProbes. Consumed by
	// startLivenessLoop as the fallback when the WakeRequest omits
	// a per-deployment override.
	livenessDefaultCfg LivenessProbeConfig
	// livenessStarter is the cmd-level helper the cmd/vmmd main
	// loop attaches via WithLivenessProbeStarter. Builds the
	// per-instance goroutine (vsock dial + JSON envelope) and
	// returns its cancel func; the Manager calls it from
	// startLivenessLoop and registers the cancel via
	// livenessRegistry. nil = loop body not wired (cmd default-
	// local vmmd run, or a unit test); startLivenessLoop logs
	// Warn and returns.
	livenessStarter LivenessProbeStarter
	// readinessStarter launches the reversible per-instance traffic probe.
	readinessStarter ReadinessProbeStarter
	// readinessLoopCancels is guarded by mu and owns each app probe's lifecycle.
	readinessLoopCancels map[string]context.CancelFunc
	// lifecycleCtx is vmmd's daemon context. Per-instance liveness loops
	// must be children of this context, not of the short-lived Wake RPC
	// context; the latter is normally canceled as soon as Wake returns.
	lifecycleCtx         context.Context
	frameworkReadyReader func(context.Context, string) (frameworkready.Status, error)
	frameworkReadyRuns   map[string]*frameworkReadyRun
	// qualificationFrameworkReadyRecorder stores a restored qualification
	// target's framework-ready receipt (ADR 20261023093000).
	qualificationFrameworkReadyRecorder func(context.Context, state.EnvironmentQualificationExecution, string, int64) error
	// hostIdentities is the slice of X25519 secret keys used to
	// unseal per-app sealed env blobs at wake time (spec §11/G2).
	// Holds the current identity alone in the normal pre-rotation
	// state and [current, previous] during the 30-day overlap
	// window (issue #316 / ADR-057). nil means "no host age
	// configured" — a Wake call with SealedEnvEntries set is
	// rejected with ErrNoHostKey rather than silently dropping
	// plaintext. vmmd owns the on-disk files.
	hostIdentities []*agekey.Identity
	// registryIdentities open the registry passwords a builder VM pulls its
	// base images with (ADR-20261026091500): the build seal domain, then
	// the fleet and host identities. nil leaves builders anonymous.
	registryIdentities []*agekey.Identity
	// buildRegistryMirror, when set, serves builders their private
	// registries through secretd instead (ADR-20261110210000 slice 3j-3).
	buildRegistryMirror BuildRegistryMirror
	// sandboxDockerMirror is set once RegisterSandboxDockerMirror serves
	// the node's Docker Hub cache to Docker sessions.
	sandboxDockerMirror bool
	// requireSecretBinding refuses runtime envelopes that carry no account
	// binding (ADR-20261023173624, contract step). Off until every stored
	// envelope is bound.
	requireSecretBinding bool
	// runtimeSignatures verifies apid's writer signature on runtime
	// envelopes before any is opened (ADR 20261028161502, amendment 1).
	// nil checks nothing.
	runtimeSignatures *sealsig.RuntimeChecker
	// runtimeOpener, when set, opens app-secret entries in place of
	// hostIdentities: the control plane's secretd (ADR-20261110210000 §3).
	// nil opens them on this node.
	runtimeOpener RuntimeSecretOpener
	// captureRecipient, when set, is what crash-capture keys are sealed to
	// in place of the first host identity's recipient (slice 3e).
	captureRecipient *agekey.Recipient
	// sealChunked makes sealed captures use crashcrypt's v2 format (slice
	// 3d-5).
	sealChunked bool
	// captureKeys caches sealed snapshot keys opened through secretd
	// (ADR-20261110210000 slice 3d-3) so a sealed wake pays the round trip
	// once per capture, not on every restore.
	captureKeys captureKeyCache
	// conntrackCap is the effective per-instance conntrack cap. Probed once
	// at construction from api.ConntrackCapProbe(): DefaultConntrackCap when
	// the kernel supports ct expressions in netns (CONFIG_NF_CONNTRACK_NET_NS),
	// 0 when it doesn't (the ct cap rule is omitted, egress tc cap unaffected).
	conntrackCap int64
	// characterizationWait bounds retrieval of the shared cold-boot receipt.
	// It outlives the guest's observation window so a no-bind worker can use
	// the full window before reporting, including on nested KVM.
	characterizationWait time.Duration
	// storage is the artifact backend vmmd reads scan sidecars from at
	// boot time (issue #299). Wired via WithStorage, mirroring the VMM's
	// own WithStorage setter at pkg/fcvm/vmm.go. nil means "no scan
	// check" — bringUpScanCheck returns nil and bringUp proceeds; the
	// unit tests that don't wire a storage backend (most of
	// pkg/fcvm/manager_test.go) take this path today and continue to
	// pass after the change.
	storage storage.StorageBackend
	// volumeReads holds the volume versions apps read (app_volume.go); nil
	// keeps none.
	volumeReads *VolumeReadCache
	// jobVolumes holds the volume copies jobs write (job_volume.go).
	jobVolumes *jobVolumes
	// ADR-510 snapshot backing identity: file digests memoized per immutable
	// file version, and the identity each live instance booted with.
	backingMu       sync.Mutex
	backingDigests  map[fileIdentityKey]string
	instanceBacking map[string]BackingIdentity
	// backingHashing is each file version being hashed now, and
	// backingPending each instance whose identity is still being computed
	// (rememberInstanceBacking): its channel closes when the identity, or
	// its absence, is recorded.
	backingHashing map[fileIdentityKey]*backingDigestCall
	backingPending map[string]chan struct{}
	// beforeBackingHash, when set, runs before a file version is hashed.
	// Tests use it to hold a hash in flight.
	beforeBackingHash func(path string)
	// backingRecorder keeps digests with the files across vmmd restarts
	// (ADR-510 amendment 2); nil uses the platform's (a trusted xattr on
	// Linux). backingKeys are the base keys this vmmd attached, which the
	// digest primer follows. Both guarded by backingMu where mutable.
	backingRecorder backingDigestRecorder
	backingKeys     map[string]struct{}
	// baseGenerations binds each logical runtime base key to the immutable
	// OCI reference configured for this node. The separate mutex serializes
	// the rare cross-node cache adoption path without holding Manager.mu
	// across registry I/O.
	baseGenerations  map[string]string
	baseGenerationMu sync.Mutex
	// imageScanMetrics is the per-daemon OpsMetrics the scan sidecar
	// findings get fed into (issue #299). Wired via SetImageScanMetrics,
	// mirroring SetHostIdentity above (nil-safe). The counter is
	// vmmd_trivy_image_vulns_total{image, severity}; the vmmd
	// OpsMetrics is the only caller in production, but every daemon
	// registers the counter (single-registry pattern, see
	// pkg/wire/metrics.go: imageScanVulns on commonCollectors).
	imageScanMetrics *wire.OpsMetrics
	// wakeFailureMetrics (issue #1059 / ADR-127) holds the
	// OpsMetrics handle that backs the *_wake_failure_total{box,
	// reason} counter and the *_wake_latency_seconds{box, phase}
	// histogram — the operator-facing wake-failure surface. Like
	// imageScanMetrics this is the per-daemon handle (vmmd
	// producers; schedd / builderd consumers), pre-instantiated at
	// the closed (box × reason) and (box × phase) sets in
	// pkg/wire/metrics.go. nil-safe: the Wake hook sites guard
	// the increment behind a method-receiver check so a unit
	// test that doesn't wire ops keeps working. The
	// single-registry pattern means this field is unique to
	// vmmd's OpsMetrics and builderd's / schedd's handles hold
	// their own (no cross-daemon sharing).
	wakeFailureMetrics *wire.OpsMetrics
	// advisoryClient is the vmmd-side forwarder that ships
	// guest-init fanotify batches to apid (Wave 0 PR-C /
	// ADR-047). nil means "no apid.sock to dial" —
	// Manager.ForwardStatelessAdvisory then short-circuits
	// without sending, which is the default-local vmmd posture
	// and the unit-test seam (cmd/e2e harness,
	// pkg/fcvm/manager_test.go). Wired via SetAdvisoryClient at
	// daemon startup; mirror of SetImageScanMetrics /
	// SetHostIdentity.
	//
	// Held as the AdvisoryForwarder interface (not the concrete
	// *vmmdgrpc.AdvisoryClient) to avoid an import cycle:
	// pkg/vmmdgrpc already imports pkg/fcvm for Lease +
	// LogRing types.
	advisoryClient AdvisoryForwarder
	// parentMounts (ADR-053) tracks every active parent-base
	// loopback mount vmmd has issued. vmmd is the only root
	// component (spec §11); imaged (User=faas-imaged +
	// NoNewPrivileges=yes) cannot mount on its own, so the
	// storage path for each node/python runtime base passes
	// through this registry. nil-safe: MountParentExt4 returns
	// vmmdmount.ErrNotFound when storage isn't wired (the legacy
	// / unit-test path). Wired via SetParentMountRegistry at
	// daemon startup; the registry owns the 5-minute orphan
	// sweep + SIGTERM sync-sweep.
	parentMounts *vmmdmount.Registry
	// operatorBundle (issue #679 / PR-A) is the operator-managed
	// egress CIDR set every tenant's allowlist is merged with.
	// Sorted + dedup'd at SIGHUP-reload time. operatorBundleMu
	// guards the field; the lock is held briefly for the
	// read-then-merge path at Wake and at live-patch, so the
	// hot path (per-Wake / per-PATCH) does not contend on the
	// bundle's contents. nil/empty slice is the default — the
	// merge is a no-op, matching today's behaviour.
	operatorBundle   []netip.Prefix
	operatorBundleMu sync.RWMutex
	// perAppAllowlist (issue #679 / PR-A) is the per-app
	// POST/PATCH-written egress slice, keyed by appID. The Wake
	// and UpdateEgressAllowlist paths write here BEFORE the
	// operator-bundle merge so SetEgressOperatorBundle can read
	// the authoritative per-app slice on a subsequent bundle
	// reload (otherwise reading inst.Net.EgressAllowlist would
	// re-merge the previous operator bundle on top of the new
	// one, breaking operator subtraction). The map is purely
	// an authoritative-read cache; the rendered / live netns
	// state still lives in inst.Net.EgressAllowlist.
	perAppAllowlist map[string][]netip.Prefix
	// perAppAllowlistMu guards perAppAllowlist. Held briefly
	// for read-then-set; the Wake path is the only writer in
	// the steady-state (UpdateEgressAllowlist also writes).
	perAppAllowlistMu sync.RWMutex
	// staticEgressAliases (ADR-119) is the authoritative alias
	// set on br-tenants, keyed by appID. The SIGHUP-driven
	// reload path (cmd/vmmd/egress_static_ip_bundle.go) writes
	// here through SetStaticEgressIPAliases; the field is read
	// by tests + diagnostic endpoints to confirm the bridge
	// alias set matches the operator TOML. The actual `ip addr
	// add/del` happens inside SetStaticEgressIPAliases so the
	// in-memory cache and the kernel state stay in lock-step.
	staticEgressAliases       map[string]netip.Addr
	staticEgressAliasAccounts map[string]string
	// staticEgressAliasesMu guards staticEgressAliases. Held
	// briefly for the read-then-diff path inside
	// SetStaticEgressIPAliases. SIGHUP redelivery lands here;
	// without the lock the redelivered entries could race with
	// an in-flight Wake that just aliased a fresh IP.
	staticEgressAliasesMu sync.Mutex
	// perAppStaticIP (ADR-119 redesign) is the per-app POST/PATCH-
	// written static egress IP, keyed by appID. The Wake
	// and UpdateStaticEgressIP paths write here BEFORE the
	// host renderer is rebuilt, so a subsequent host renderer
	// reload (SIGHUP) can re-emit the SNAT rule from the
	// authoritative source. The map is purely an authoritative-
	// read cache; the rendered / live netns state is now
	// driven by the per-VM host IP map (perVMHostIP) instead
	// of per-VM netns patches. nil pointer = no static pin for
	// that app.
	perAppStaticIP map[string]*netip.Addr
	// perAppStaticIPMu guards perAppStaticIP. Held briefly
	// for read-then-set; the Wake path is the only writer
	// in the steady-state (UpdateStaticEgressIP also
	// writes).
	perAppStaticIPMu sync.RWMutex

	// privateNetworkFabric tracks the node-local Gregale network bridges
	// reconciled through the vmmd control surface. The map is only a cache for
	// idempotent command planning; the kernel remains the source of truth and
	// the capture runner probes it after a vmmd restart.
	privateNetworkFabric          map[string]netip.Prefix
	privateNetworkPeeringPolicies map[string][]privatenetwork.PeeringRoute // guarded by privateNetworkFabricMu
	privateNetworkFabricMu        sync.Mutex
	// privateNetworkTransport records the node-local VXLAN links that have
	// been reconciled for each account/network. It is only an idempotency
	// cache; ReconcilePrivateNetworkFabric probes the kernel after restart.
	privateNetworkTransport map[string]bool
	// privateNetworkTransportPeers records the last peer roster applied to
	// each transport link. It avoids flushing/reinstalling unchanged FDBs on
	// every attachment sweep while still forcing one sync after vmmd restart.
	privateNetworkTransportPeers map[string]string
	privateNetworkTransportCfg   PrivateNetworkTransportConfig
	// hostRenderer is the seam for vmmd's egress watcher to
	// push fresh StaticEgressRules into the host renderer.
	// Set by NewManager via the wire-up path in cmd/vmmd/main.go;
	// nil for unit tests that don't drive the host renderer.
	// The watcher path is fire-and-forget — failures log a
	// Warn and continue (the next cache event will re-trigger
	// the reload).
	hostRenderer HostRenderer
	// hostPolicyMu serializes read-copy-swap updates to the shared active
	// host policy so concurrent static-egress and SMTP allowlist changes
	// cannot overwrite each other's fields.
	hostPolicyMu sync.Mutex
	// hostRenders shares one ruleset load between the updates waiting for it
	// (host_policy_batch.go).
	hostRenders hostRenderBatches
	// agentEgress is the agent tunnel (ADR-20261117185346, agent_egress.go);
	// its maps are guarded by mu. Zero keeps sandboxes on the tenant path.
	agentEgress agentEgressState

	// sandboxPorts reads sessions' traffic counters
	// (sandbox_traffic_ports.go); tests replace it.
	sandboxPorts sandboxPortLists
	// sandboxUploadRead replaces reading a namespace's upload count in tests.
	sandboxUploadRead func(context.Context, string) (netns.SandboxUpload, bool, error)

	// Quiet pause (ADR-1151; quiet_pause.go). quietActivity is nil unless
	// vmmd.toml enables quiet pause. quietMu guards quietStates and is a
	// leaf lock: it is never held while m.mu or a quietState lock is taken.
	quietActivity QuietActivity
	quietMetrics  *QuietPauseMetrics
	quietObserve  bool
	quietTick     time.Duration
	quietMu       sync.Mutex
	quietStates   map[string]*quietState
	// quietBridgeGate, when set, has the instance bridges' gates quiesced
	// before a pause and reopened after a resume (quiet_bridge_gate.go).
	quietBridgeGate quietBridgeGateRef

	// Idle ladder (ADR-20261107122928; idle_ladder.go). idleActivity is nil
	// unless vmmd.toml sets idle_ladder; idleLadderOn applies levels L1 and
	// L2. idleMu guards idleStates and idleLast and is a leaf lock: it is
	// never held while m.mu is taken.
	idleActivity QuietActivity
	idleLadderOn bool
	idleAppsOn   bool
	idleCPU      IdleLadderCPU
	idleNet      IdleLadderNet
	idleMetrics  *IdleLadderMetrics
	idleTick     time.Duration
	idleMu       sync.Mutex
	idleStates   map[string]*idleLadderState
	idleLast     time.Time
	// idleCompressOn applies L3/L4 (idle_compress.go). idleColdMu guards
	// idleColdCeilings, each app's compression ceiling, and is a leaf lock.
	idleCompressOn      bool
	idleCompressMetrics *IdleCompressMetrics
	idleColdMu          sync.Mutex
	idleColdCeilings    map[string]coldCeiling

	// Model-wait pause of agent runs (ADR-20261027090012;
	// agent_wait_pause.go). agentWaitCPU is nil unless vmmd.toml enables it.
	// agentWaitMu guards agentWaits and is a leaf lock, like quietMu.
	agentWaitCPU     AgentWaitCPU
	agentWaitMetrics *AgentWaitMetrics
	agentWaitMu      sync.Mutex
	agentWaits       map[string]*agentWaitState
	// agentDeadlineMu guards agentDeadlines, a leaf lock like agentWaitMu.
	agentDeadlineMu sync.Mutex
	agentDeadlines  map[string]*agentDeadline
	// agentUsageTick is the agent run usage sample interval
	// (agent_run_usage.go); zero is api.AgentRunUsageSampleMillis.
	agentUsageTick time.Duration

	// Frozen tier (ADR-1151; freeze.go). freezeActivity is vmmd's forward
	// activity tracker; without it Freeze cannot see forwards in flight.
	freezeActivity                  QuietActivity
	freezeMetrics                   *FreezeMetrics
	functionActivity                *activity.ActivityTracker
	functionMigrationSources        map[string]*functionMigrationSource
	functionMigrationDestinations   map[string]*functionMigrationDestination
	functionStarting                map[string]*Instance
	perAppStaticAccounts            map[string]string
	perAppStaticBlocked             map[string]bool
	privateNetworkAddressOwners     map[string]string
	privateNetworkMemberRelease     func(context.Context, string, string, string, string, bool) error
	privateNetworkMemberSource      func(context.Context, PrivateNetworkMemberRequest) (PrivateNetworkMemberIdentity, error)
	privateNetworkRouters           map[string]bool
	privateNetworkTransportIdentity map[string]privatenetwork.FabricTransportSpec
	privateNetworkVNISource         func(context.Context, string, string, string) (uint32, error)
	staticEgressAliasIPs            map[netip.Addr]bool
	staticEgressAliasesManaged      bool
	staticEgressPolicySource        func(context.Context, string, string) (*netip.Addr, error)
	staticEgressStarting            map[string]netns.StaticEgressRule
	staticEgressWakeSequence        atomic.Uint64
	staticEgressWakeStates          sync.Map
}

type appCPUPolicy struct {
	revision      int64
	cpuMillicores int
}

// HostRenderer is the narrow seam the vmmd Manager uses to push
// a fresh static-egress rule list into the host renderer
// (cmd/vmmd/egress_watcher.go::liveHostPolicy). The interface
// is the only way the Manager touches the renderer — the actual
// nftables write is gated through the existing watcher's
// staging-dir + atomic-replace pipeline.
type HostRenderer interface {
	// Render writes the current HostPolicy (including freshly-pushed
	// StaticEgressRules and SMTPAllowlistRules) to the staging file,
	// validates via nft -c -f, atomic-replaces /etc/nftables.conf,
	// and reloads the kernel ruleset. Returns nil on a clean
	// reload; non-nil on any step (caller logs + continues).
	Render(ctx context.Context) error
	// SetStaticEgressRules replaces the renderer's
	// StaticEgressRules slice. Cheap (single pointer swap
	// under a lock); the next Render() picks up the new
	// rules.
	SetStaticEgressRules(rules []netns.StaticEgressRule)
}

// JailLeases is the host's jail-identity allocator. Database VMs (ADR-1027)
// take their jail uid from it so they never share one with an app VM.
func (m *Manager) JailLeases() *Allocator { return m.alloc }

// NewManager wires a Manager. fcVersion is the running Firecracker version (used
// to decide snapshot usability, ADR-005). log may be nil (a discard logger).
// metrics may be nil (e.g. unit tests that don't care about Prometheus); the
// fallback counter is then a no-op (ColdBootMetrics.ObserveFallback is nil-safe).
func NewManager(run Runner, vmm VMM, paths Paths, fcVersion string, log *slog.Logger, metrics *ColdBootMetrics) *Manager {
	if log == nil {
		log = slog.New(slog.NewTextHandler(discard{}, nil))
	}
	m := &Manager{
		alloc:                             NewAllocator(),
		run:                               run,
		vmm:                               vmm,
		paths:                             paths,
		fcVersion:                         fcVersion,
		log:                               log,
		live:                              make(map[string]*Instance),
		qualificationInstances:            make(map[string]*Instance),
		qualificationConfigReceiptWaiters: make(map[string]*qualificationConfigReceiptWaiter),
		readinessLoopCancels:              make(map[string]context.CancelFunc),
		appCPUPolicies:                    make(map[string]appCPUPolicy),
		instanceFlights:                   make(map[string]*instanceFlight),
		pendingProcessExits:               make(map[string]int),
		processGenerations:                make(map[string]uint64),
		processStartedAt:                  make(map[string]time.Time),
		waking:                            make(map[string]wakingInstance),
		exportDirs:                        make(map[string]string),
		// Issue #470 / PR #470-FU-B: O(1) CID→instance lookup
		// for the framework_ready DGRAM receipt path. See the
		// cidToID field comment for the lifecycle.
		cidToID:              make(map[uint32]string),
		cooldownByDeployment: make(map[string]time.Time),
		lifecycleCtx:         context.Background(),
		// ADR-119 redesign: per-app static-egress caches. The
		// perAppStaticIP map (per-app pin) stays; perVMHostIP
		// (per-VM host IP) is the new map that drives the host
		// renderer.
		perAppStaticIP:               make(map[string]*netip.Addr),
		privateNetworkFabric:         make(map[string]netip.Prefix),
		privateNetworkTransport:      make(map[string]bool),
		privateNetworkTransportPeers: make(map[string]string),
		metrics:                      metrics,
		conntrackCap:                 api.ConntrackCapProbe(),
		characterizationWait:         api.CharacterizationHostDeadline,
	}
	if jailer, ok := vmm.(*JailerVMM); ok {
		jailer.countRunDisk(m.reservedRunDisk)
	}
	return m
}

// SetHostRenderer attaches the host renderer seam. The vmmd main
// wiring calls this once at boot, after NewManager, before
// serving traffic. The Manager calls Render() on every cache
// mutation (Wake, Teardown, drift, SIGHUP) so the live
// /etc/nftables.conf reflects the active static-egress pin set.
func (m *Manager) SetHostRenderer(r HostRenderer) {
	m.hostRenderer = r
}

// rebuildHostStaticEgressRules refreshes both host projections from the live
// leases. The namespace masquerades to Lease.HostIP, not the app reservation.
func (m *Manager) rebuildHostStaticEgressRules(ctx context.Context) error {
	return m.renderHostSMTPAllowlistRules(ctx, false)
}

// rebuildHostSMTPAllowlistRules projects the authoritative per-app CIDR
// allowlists onto the host firewall. The host layer needs the VM's host-side
// lease address to scope the exception; the per-netns rules remain the primary
// enforcement point. Rules are rebuilt on every live-map or allowlist mutation
// so a PATCH takes effect without a cold wake.
func (m *Manager) rebuildHostSMTPAllowlistRules(ctx context.Context) {
	_ = m.renderHostSMTPAllowlistRules(ctx, false)
}

// Wake can avoid reapplying an unchanged host policy. All other mutation and
// repair paths retain forced Render semantics; renderers without this optional
// capability also retain their existing behavior.
func (m *Manager) renderHostSMTPAllowlistRules(ctx context.Context, ifChanged bool) error {
	if m.hostRenderer == nil {
		return nil
	}
	return m.hostRenders.run(ctx, !ifChanged, func(ctx context.Context, force bool) error {
		return m.loadHostPolicy(ctx, !force)
	})
}

// loadHostPolicy projects the live and booting instances onto the host policy
// and loads it. Only renderHostSMTPAllowlistRules calls it.
func (m *Manager) loadHostPolicy(ctx context.Context, ifChanged bool) error {
	m.hostPolicyMu.Lock()
	defer m.hostPolicyMu.Unlock()
	m.perAppAllowlistMu.RLock()
	perApp := make(map[string][]netip.Prefix, len(m.perAppAllowlist))
	for appID, prefixes := range m.perAppAllowlist {
		cp := make([]netip.Prefix, len(prefixes))
		copy(cp, prefixes)
		perApp[appID] = cp
	}
	m.perAppAllowlistMu.RUnlock()

	m.privateNetworkFabricMu.Lock()
	var privateBridges []string
	for key := range m.privateNetworkFabric {
		parts := strings.SplitN(key, "\x00", 2)
		if len(parts) == 2 {
			privateBridges = append(privateBridges, privatenetwork.BridgeName(parts[0], parts[1]))
		}
	}
	m.privateNetworkFabricMu.Unlock()
	slices.Sort(privateBridges)
	m.perAppStaticIPMu.RLock()
	pins := make(map[string]netip.Addr, len(m.perAppStaticIP))
	for appID, ip := range m.perAppStaticIP {
		if ip != nil {
			pins[appID] = *ip
		}
	}
	blockedApps := make(map[string]bool, len(m.perAppStaticBlocked))
	for app, blocked := range m.perAppStaticBlocked {
		blockedApps[app] = blocked
	}
	m.perAppStaticIPMu.RUnlock()
	var staticRules []netns.StaticEgressRule
	var blockedSources []netip.Addr
	var rules []netns.SMTPAllowlistRule
	m.mu.Lock()
	for _, inst := range m.live {
		if inst.QualificationOnly || inst.AppID == "" || !inst.Lease.HostIP.IsValid() || !inst.Lease.HostIP.Is4() {
			continue
		}
		if blockedApps[inst.AppID] && !inst.StaticEgressExcluded && !inst.Net.Quarantine {
			blockedSources = append(blockedSources, inst.Lease.HostIP)
		} else if ip, pinned := pins[inst.AppID]; pinned && !inst.StaticEgressExcluded && !inst.Net.Quarantine {
			staticRules = append(staticRules, netns.StaticEgressRule{PerVMHostIP: inst.Lease.HostIP, CustomerIP: ip, AccountID: inst.AccountID, AppID: inst.AppID})
		}
		allowlist, ok := perApp[inst.AppID]
		if !ok {
			continue
		}
		effective := m.mergeOperatorBundle(allowlist)
		var v4 []netip.Prefix
		for _, p := range effective {
			if p.IsValid() && p.Addr().Is4() && p.Bits() > 0 {
				v4 = append(v4, p)
			}
		}
		if len(v4) == 0 {
			continue
		}
		rules = append(rules, netns.SMTPAllowlistRule{
			SourceIP:     inst.Lease.HostIP,
			Destinations: v4,
			AccountID:    inst.AccountID,
			AppID:        inst.AppID,
		})
	}
	agentRules := m.agentEgressRulesLocked()
	dedicatedAddrs := m.agentDedicatedAddrsLocked()
	for id, starting := range m.staticEgressStarting {
		if m.live[id] != nil {
			continue
		}
		if blockedApps[starting.AppID] {
			blockedSources = append(blockedSources, starting.PerVMHostIP)
			continue
		}
		if ip, pinned := pins[starting.AppID]; pinned {
			starting.CustomerIP = ip
			staticRules = append(staticRules, starting)
		}
	}
	m.mu.Unlock()

	slices.SortFunc(staticRules, func(a, b netns.StaticEgressRule) int { return a.PerVMHostIP.Compare(b.PerVMHostIP) })
	slices.SortFunc(rules, func(a, b netns.SMTPAllowlistRule) int { return a.SourceIP.Compare(b.SourceIP) })
	cur := netns.ActiveHostPolicyForRender()
	if cur == nil {
		m.log.Warn("fcvm: rebuildHostSMTPAllowlistRules: ActiveHostPolicy pointer is nil; rules not installed")
		return errors.New("host egress policy unavailable")
	}
	next := *cur
	next.SMTPAllowlistRules = rules
	next.StaticEgressRules = staticRules
	if cfg := m.agentEgress.cfg; cfg != nil {
		next.AgentEgressIface, next.AgentEgressRules = cfg.Iface, agentRules
		next.AgentGatewayDedicated = dedicatedAddrs
	}
	next.StaticEgressBlockedSources = blockedSources
	next.PrivateNetworkBridges = privateBridges
	if next.TenantEgressIface != "" && len(staticRules) > 0 {
		if err := m.ensureStaticEgressRouting(ctx, next.BridgeName); err != nil {
			return err
		}
	}
	netns.SwapActiveHostPolicy(next)
	render := m.hostRenderer.Render
	if conditional, ok := m.hostRenderer.(interface {
		RenderIfChanged(context.Context) error
	}); ifChanged && ok {
		render = conditional.RenderIfChanged
	}
	if err := render(ctx); err != nil {
		m.log.Warn("fcvm: rebuildHostSMTPAllowlistRules reload failed; live ruleset unchanged",
			"err", err, "rules", len(rules))
		return err
	}
	if cfg := m.agentEgress.cfg; cfg != nil && cfg.Dedicated != nil {
		// A released session's dedicated address leaves the gateway with
		// it (ADR-20261220090000 §5); a boot installs its own before it
		// registers.
		if err := m.syncAgentDedicatedEgress(ctx); err != nil {
			m.log.Warn("fcvm: dedicated egress sync failed", "err", err)
		}
	}
	return nil
}

// SetHostIdentity attaches the unseal key. Only vmmd calls this — the
// Manager holds the private half for the duration of the process. NOT
// safe to call concurrently with Wake; production wires it before
// serving traffic.
//
// This is a 1-element convenience wrapper around SetHostIdentities
// retained for backward compatibility with the existing call sites
// (cmd/vmmd main.go + unit tests). New callers should call
// SetHostIdentities directly with the slice returned by
// secretbox.LoadHostKeys(dir) so the multi-recipient fallback across
// the rotation overlap window is wired in.
func (m *Manager) SetHostIdentity(id *agekey.Identity) {
	m.hostIdentities = []*agekey.Identity{id}
}

// SetHostIdentities attaches the multi-identity unseal key set.
// This is the rotation-aware entry point (issue #316 / ADR-057):
// the caller passes the slice returned by secretbox.LoadHostKeys(dir)
// — current first, previous second during the 30-day overlap window.
// age.Decrypt's native multi-recipient fallback tries every
// supplied identity, so envelopes sealed under EITHER the current
// or the previous key unseal without operator intervention.
//
// NOT safe to call concurrently with Wake; production wires it
// before serving traffic. A nil or empty slice leaves the Manager
// in the same "no host age configured" posture as SetHostIdentity(nil).
func (m *Manager) SetHostIdentities(ids []*agekey.Identity) {
	if len(ids) == 0 {
		m.hostIdentities = nil
		return
	}
	m.hostIdentities = ids
}

// RequireSecretBinding makes every path that opens runtime secrets refuse
// an envelope with no account binding (ADR-20261023173624, contract step).
// Turn it on only once the binding pass bound every stored envelope and
// every writer binds new ones. NOT safe to call concurrently with Wake;
// production wires it before serving traffic.
func (m *Manager) RequireSecretBinding(required bool) {
	m.requireSecretBinding = required
}

// RuntimeSecretOpener opens an app's selected app-secret entries somewhere
// other than this node (ADR-20261110210000 §3: the control plane's secretd).
// It returns one value per entry, keyed by entry.Key, and refuses any entry
// whose envelope is not bound to the app's account or does not hold exactly
// its selected source key.
type RuntimeSecretOpener interface {
	OpenAppSecrets(ctx context.Context, appID string, entries []SealedEnvEntry) (map[string]string, error)
}

// BuildSecretOpener is a RuntimeSecretOpener that also opens the secrets a
// running build declares. A build belongs to no app instance, so the opener
// authorizes the node by the build it runs.
type BuildSecretOpener interface {
	OpenBuildSecrets(ctx context.Context, buildID string, entries []SealedEnvEntry) (map[string]string, error)
}

// SetRuntimeSecretOpener routes every app-secret open (wake env, sidecar app
// secrets, live secret reload) through o instead of this node's runtime
// identities. Writer signatures are still checked here first. nil restores
// local opening. NOT safe to call concurrently with Wake.
func (m *Manager) SetRuntimeSecretOpener(o RuntimeSecretOpener) {
	m.runtimeOpener = o
}

// WithRuntimeSecretSignatures makes every path that opens runtime secrets
// verify their writer signatures first (ADR 20261028161502, amendment 1).
// NOT safe to call concurrently with Wake; production wires it before
// serving traffic.
func (m *Manager) WithRuntimeSecretSignatures(checker *sealsig.RuntimeChecker) *Manager {
	m.runtimeSignatures = checker
	return m
}

// checkRuntimeSignatures refuses the entries if any envelope's signature
// does not verify, naming the entry.
func (m *Manager) checkRuntimeSignatures(ctx context.Context, entries []SealedEnvEntry) error {
	if m.runtimeSignatures == nil {
		return nil
	}
	blobs := make([][]byte, len(entries))
	for i, entry := range entries {
		blobs[i] = entry.Ciphertext
	}
	err := m.runtimeSignatures.Check(ctx, blobs)
	var refused *sealsig.BlobError
	if errors.As(err, &refused) {
		return fmt.Errorf("sealed env[%s]: %w", logsanitize.Field(entries[refused.Index].Key), refused.Err)
	}
	return err
}

// WithStorage wires the artifact backend the Manager uses to read
// Grype scan sidecars at boot time (issue #299). Mirrors the VMM's
// own WithStorage setter at pkg/fcvm/vmm.go (the VMM uses it to
// materialize snapshot blobs; the Manager uses it to fetch the
// per-runtime scan sidecar). NOT safe to call concurrently with
// Wake; production wires it before serving traffic. Calling
// WithStorage(nil) clears the override and disables the scan
// check (bringUpScanCheck returns nil immediately).
func (m *Manager) WithStorage(s storage.StorageBackend) {
	m.storage = s
}

// WithBaseGenerations configures the immutable OCI reference expected for
// each runtime base key. Production calls this before serving traffic.
func (m *Manager) WithBaseGenerations(generations map[string]string) {
	if len(generations) == 0 {
		m.baseGenerations = nil
		return
	}
	m.baseGenerations = make(map[string]string, len(generations))
	for key, generation := range generations {
		if key != "" && generation != "" {
			m.baseGenerations[key] = generation
		}
	}
}

// VMM returns the underlying VMM (the one wired at NewManager). The
// caller is allowed to attach side-channels (e.g. WithEvents) AFTER
// Manager construction. The pointer is shared; mutations are
// visible to every existing caller. Used by cmd/vmmd to wire the
// wake-timeline fan-out (issue #517 / PR-C / ADR-064) without
// forcing the Manager constructor to know about events.
func (m *Manager) VMM() VMM {
	return m.vmm
}

// SetImageScanMetrics wires the OpsMetrics handle the scan sidecar
// findings get fed into (issue #299). nil-safe (the helper no-ops
// when nil), mirroring SetHostIdentity's nil-tolerance posture.
// NOT safe to call concurrently with Wake; production wires it
// before serving traffic. The counter is registered on every
// daemon's OpsMetrics (single-registry pattern), so vmmd is the
// only producer in production but every daemon can hold the field.
func (m *Manager) SetImageScanMetrics(ops *wire.OpsMetrics) {
	m.imageScanMetrics = ops
}

// SetWakeFailureMetrics wires the OpsMetrics handle the wake-failure
// hook sites feed into (issue #1059 / ADR-127). The shape mirrors
// SetImageScanMetrics verbatim — nil-safe, single-registry, and
// required-at-startup-but-deferred on the wire so unit tests that
// don't wire ops keep passing. The handle registers the
// *_wake_failure_total{box, reason} counter and the
// *_wake_latency_seconds{box, phase} histogram at NewOpsMetrics time
// (pre-instantiation loop, pkg/wire/metrics.go); the Manager
// invocation is the only producer for `box = "local"` in production —
// schedd uses its own. NOT safe to call concurrently with Wake;
// cmd/vmmd wires it once at startup before serving traffic.
func (m *Manager) SetWakeFailureMetrics(ops *wire.OpsMetrics) {
	m.wakeFailureMetrics = ops
}

// SetAdvisoryClient wires the vmmd-side forwarder that ships
// guest-init fanotify batches to apid (Wave 0 PR-C / ADR-047).
// nil-safe — the default-local vmmd has no apid.sock to dial and
// Manager.ForwardStatelessAdvisory short-circuits without sending.
// NOT safe to call concurrently with Wake; production wires it at
// daemon startup. The forwarder is held as AdvisoryForwarder
// (interface) so pkg/fcvm does not need to import pkg/vmmdgrpc.
func (m *Manager) SetAdvisoryClient(c AdvisoryForwarder) {
	m.advisoryClient = c
}

// SetParentMountRegistry wires the parent-base loopback mount
// registry (ADR-053). Production cmd/vmmd constructs a registry
// with cap=16 and calls this once at startup; the registry owns
// the 5-minute orphan sweep + SIGTERM sync-sweep. nil-safe:
// MountParentExt4 returns vmmdmount.ErrNotFound when the
// registry (or the storage backend) is unwired, so unit tests
// that don't care about parent-mounts keep working without a
// stub.
func (m *Manager) SetParentMountRegistry(r *vmmdmount.Registry) {
	m.parentMounts = r
}

// WithFrameworkReady (issue #470 / PR #470-FU-B) attaches the
// vmmd_guest_framework_warmup_seconds histogram so the
// MarkInstanceFrameworkReady receipt path can observe per-runner
// warmup durations. Mirrors SetImageScanMetrics /
// SetParentMountRegistry in spirit: optional, nil-safe, no-ops if
// the cmd binary doesn't wire it. The returned *Manager is the
// receiver so callers can chain (`m, ok := NewManager(...).WithMux(...)`).
// WithDNSGatedEgress turns ADR-373 DNS-gated egress on (the default) or off
// for tenant VMs created from now on.
func (m *Manager) WithDNSGatedEgress(enabled bool) *Manager {
	m.dnsGatingOff = !enabled
	return m
}

// WithSandboxWebNodeEgress lets web-mode sandbox sessions leave from the
// node's own address when the host has no tenant egress gateway
// (ADR-20261112121456 §3). Only development and test fleets set it.
func (m *Manager) WithSandboxWebNodeEgress(allowed bool) *Manager {
	m.sandboxWebNodeEgress = allowed
	return m
}

func (m *Manager) WithFrameworkReady(fm *FrameworkReadyMetrics) *Manager {
	m.frameworkReadyMetrics = fm
	return m
}

// SetWakePhaseMetrics (ADR-098 C11) wires the optional
// vmmd_wake_phase_duration_seconds histogram. nil-safe — Wake
// observes on a nil-check. The vmmd cmd constructs a fresh
// registry via NewWakePhaseMetrics and passes it here.
// Returns m for fluent chain continuation.
func (m *Manager) SetWakePhaseMetrics(wpm *WakePhaseMetrics) *Manager {
	m.wakePhaseMetrics = wpm
	return m
}

// WithFrameworkReadyStamper (issue #470 / PR #470-FU-B) attaches
// the SQL-persistence seam so the receipt path can stamp the
// `instances.framework_ready_at` column. Same wiring pattern as
// WithFrameworkReady: optional, nil-safe, no-ops when the cmd
// binary doesn't wire it. The interface is local to pkg/fcvm to
// avoid an import cycle on pkg/state (the Manager doesn't need
// the full Store surface — only the two column writers).
// Production wires *pgstore.PgStore satisfying both methods.
// Returns the *Manager so callers can chain.
func (m *Manager) WithFrameworkReadyStamper(s FrameworkReadyStamper) *Manager {
	m.frameworkReadyStamper = s
	return m
}

// FrameworkReadyStamper (issue #470 / PR #470-FU-B) is the
// minimal SQL write surface the Manager needs to persist the
// framework_ready clock. Local-to-pkg/fcvm so adding the column
// doesn't drag a full pkg/state import into the hot path; the
// cmd/vmmd wiring adapts the pgstore directly. Errors from
// SetFrameworkReadyAt are observable but non-fatal — the in-memory
// stamp on the live Instance is the load-bearing signal for the
// receipt path; the SQL column is the durable record the engine
// (PR #470-FU-A) reads back to trigger warm capture.
type FrameworkReadyStamper interface {
	// SetFrameworkReadyAt stamps the per-instance
	// `framework_ready_at` column. Errors propagate to the
	// caller via the Manager's Warn log; the receipt is still
	// considered successful (the in-memory stamp is the
	// authoritative signal).
	SetFrameworkReadyAt(ctx context.Context, instance string, readyAt time.Time) error
}

// TailOutcome (issue #667 / ADR-078) is the closed set of
// terminal states a runner-side waitUntil(promise) task can
// reach. Mirrors the wire-byte encoding guest-init ships on
// DGRAM port 1027 (the second byte after the 0x04 type
// discriminator — see ADR-078 §"Wire format" + the encoding
// helpers in guest/init/sidecar_events_proxy_linux.go). The
// closed set keeps the metric labels bounded (PR 5 adds the
// histogram with `outcome ∈ {completed, failed, timeout}`).
type TailOutcome byte

const (
	// TailOutcomeCompleted — the customer's promise resolved
	// successfully (no error).
	TailOutcomeCompleted TailOutcome = 0x01
	// TailOutcomeFailed — the customer's promise rejected
	// (handler error). Surfaced via the runner's stderr +
	// wake.tail_failed audit row but never the HTTP response.
	TailOutcomeFailed TailOutcome = 0x02
	// TailOutcomeTimeout — the runner-side context.WithTimeout
	// fired before the promise resolved. The customer process
	// is killed by the runner's normal cmd.Wait() shutdown
	// after the tail host drains.
	TailOutcomeTimeout TailOutcome = 0x03
)

// TailTerminalStamper (issue #667 / ADR-078) is the minimal
// write surface the Manager needs to record a tail task terminal
// event. Mirrors FrameworkReadyStamper in shape and intent:
// local-to-pkg/fcvm to avoid a full pkg/state import on the hot
// path; the cmd/vmmd wiring adapts the pgstore directly.
//
// Errors propagate to the receipt path's Warn log — the in-memory
// TailCount on the live Instance is the load-bearing signal for
// the runner's WaitGroup view; the SQL column is the durable
// mirror the schedd reaper reads (PR 4). A transient PG hiccup
// must not lose the receipt; the 5s watchdog in snapshotAndPark
// force-parks regardless.
type TailTerminalStamper interface {
	// DecrementInstanceTailCount atomically decrements the
	// per-instance `tail_count` column by 1 (floored at 0 by
	// the SQL GREATEST(…, 0) guard). Returns ErrNotFound when
	// the instance row is missing.
	DecrementInstanceTailCount(ctx context.Context, id string) error
}

// WithTailTerminalStamper (issue #667 / ADR-078) attaches the
// SQL-persistence seam so the receipt path can mirror the
// in-memory tail count to the `instances.tail_count` column.
// Same wiring pattern as WithFrameworkReadyStamper: optional,
// nil-safe, no-ops when the cmd binary doesn't wire it.
// Production wires *pgstore.PgStore satisfying the interface.
// Returns the *Manager so callers can chain.
func (m *Manager) WithTailTerminalStamper(s TailTerminalStamper) *Manager {
	m.tailTerminalStamper = s
	return m
}

// LivenessFailedSink is the function signature the vmmd poll goroutine
// invokes when the consecutive-failure counter reaches the per-plan N
// (issue #554 / ADR-078). The relay is the boundary between vmmd
// (host-side poll goroutine) and schedd (state machine owner). schedd
// constructs the closure at daemon startup and passes it via
// Manager.WithLivenessSink; the vmmd poll goroutine calls it directly.
//
// Reason is a stable short string from the probe set {timeout,
// conn_refused, conn_err, non_200, unauthorized}, or one of the
// source classifications {image_healthcheck_unhealthy, liveness_infrastructure,
// liveness_process_exited, liveness_memory_starved}. The probe set is the same closed set the
// vmmd_guest_liveness_probe_seconds histogram emits. Process-exit
// reconciliation also uses the process_exited classification. The schedd
// Engine.DestroyForLivenessFailure uses the reason to populate the
// audit event's data JSON.
type LivenessFailedSink func(ctx context.Context, instanceID, reason string)

// WorkloadOOMSink (Cluster C / ADR-121) is the function signature
// the vmmd framework_ready_recv dispatcher invokes when the
// guest-init emits a DGRAM type 0x05 on port 1027 (workload OOM
// detected on the per-VM cgroup v2 leaf). The relay is the
// boundary between vmmd (host-side DGRAM loop) and schedd (state
// machine owner). schedd constructs the closure at daemon startup
// and passes it via Manager.WithWorkloadOOMSink; the framework_ready
// recv dispatcher calls it directly.
//
// peakMB and planMB are the observed payload — the guest-init
// samples memory.events for the post-kill `current` (or `high`
// watermark) and converts to MiB before emission. The schedd
// Engine.DestroyForWorkloadOOMFailure uses these to populate the
// whycopy Observed closure (Why + Fix templated with the peak +
// plan cap). Unit-test-friendly: nil receiver is a no-op.
type WorkloadOOMSink func(ctx context.Context, instanceID string, peakMB, planMB int)

// LivenessProbeStarter (issue #554 / ADR-078) is the cmd-level
// goroutine-launcher the cmd/vmmd main loop attaches via
// WithLivenessProbeStarter. Manager.startLivenessLoop calls it with
// the resolved per-instance config + lease slot; the starter resolves
// the per-instance vsock proxy path and builds the loop body (vsock
// handshake, JSON envelope, classification) and
// returns the cancel func the Manager registers with the
// livenessRegistry. A nil return is treated as "loop not started"
// so a unit test that doesn't wire the starter is a no-op rather
// than a panic.
//
// The signature takes the parent ctx (cmd vmmd lifecycle), the
// instance id, the lease slot used for instance bookkeeping, the
// deployment id (for the cooldown gate stamp key — survives
// across cold boots), and the resolved cfg. Returns the cancel
// func (or nil). Empty deploymentID is allowed (legacy pre-PR-B
// callers that don't carry deployment_id on the wire); the gate
// falls back to the bypass branch in that case.
type LivenessProbeStarter func(ctx context.Context, instance string, slot int, deploymentID string, cfg LivenessProbeConfig) context.CancelFunc

// WithLivenessProbeStarter attaches the cmd-level loop launcher
// (issue #554 / ADR-078). Same nil-safe + chaining pattern as the
// other Manager wire options. cmd/vmmd main wires the closure
// that builds the liveness_recv.livenessProbeLoop and spawns its
// run goroutine; Manager.startLivenessLoop calls the closure and
// registers the returned cancel func with the livenessRegistry.
func (m *Manager) WithLivenessProbeStarter(starter LivenessProbeStarter) *Manager {
	m.livenessStarter = starter
	return m
}

// WithLifecycleContext attaches the vmmd daemon context used for background
// per-instance work. Wake callers have short RPC lifetimes; using those
// contexts for liveness monitoring stops the monitor immediately after a
// successful wake. The daemon context keeps the monitor alive until the
// instance is explicitly torn down or vmmd shuts down.
func (m *Manager) WithLifecycleContext(ctx context.Context) *Manager { //nolint:contextcheck // lifecycle context is intentionally retained by vmmd for background work beyond the RPC lifetime.
	if ctx == nil {
		ctx = context.Background()
	}
	m.lifecycleCtx = ctx
	return m
}

// ProcessExited reports an unexpected Firecracker process exit to schedd.
// The Manager keeps the live entry intact while the relay runs so schedd's
// normal Destroy path can perform the authoritative state transition and
// resource cleanup. If no relay is wired (development/test mode), it falls
// back to local cleanup so the allocator and network cannot leak.
func (m *Manager) ProcessExited(instance string, exitCode int) {
	m.processExited(instance, exitCode, nil)
}

// ProcessExitedAttempt fences late notifications from a retired process. A
// failed restore and its cold-boot replacement share the instance ID.
func (m *Manager) ProcessExitedAttempt(instance string, generation uint64, exitCode int) {
	m.processExited(instance, exitCode, &generation)
}

func (m *Manager) processExited(instance string, exitCode int, generation *uint64) {
	if m == nil || instance == "" {
		return
	}
	m.mu.Lock()
	if generation != nil && m.processGenerations[instance] != *generation {
		m.mu.Unlock()
		return
	}
	inst, live := m.live[instance]
	relay := m.livenessRelay
	lifecycle := m.lifecycleCtx
	_, waking := m.waking[instance]
	stopping := m.instanceStops[instance] != nil || m.pendingCleanup[instance] != nil
	if flight := m.instanceFlights[instance]; flight != nil && flight.parking {
		stopping = true
	}
	if !live && waking {
		if m.pendingProcessExits == nil {
			m.pendingProcessExits = make(map[string]int)
		}
		m.pendingProcessExits[instance] = exitCode
	}
	m.mu.Unlock()
	if stopping || !live {
		// An exit during the Wake hand-off is consumed by Wake. An
		// exit after explicit Park/Destroy removed live is expected
		// teardown and is deliberately ignored.
		return
	}
	if inst.Lease.IsBuilder {
		// Builderd owns the expected process-exit → artifact-export
		// sequence. The VMM filters normal builder exits too, but keep
		// this guard for alternate VMM implementations and tests.
		return
	}
	if inst.IsJob {
		// A job powers its VM off after vmmd acknowledges the terminal frame.
		// Relaying that expected process exit through the app liveness path can
		// race HandleJobExit and incorrectly recreate or fail the task. Missing
		// receipts remain owned by WaitJobExit and the stuck-task reaper.
		return
	}
	m.retireHTTPForwards(inst.Lease)

	m.failRehearsalRecorder(instance)
	// Stop the health loop before notifying schedd. Otherwise the
	// dead process can produce a second, slower liveness failure while
	// the first destroy is still in flight.
	m.DeleteLivenessConsecutiveFailures(instance)
	m.cancelLivenessLoop(instance)
	m.cancelReadinessLoop(instance)
	m.cancelFrameworkReadyLoop(instance)

	if m.sandboxExited(inst, instance, exitCode) && relay != nil {
		return
	}
	if lifecycle == nil {
		lifecycle = context.Background()
	}
	m.ReportLivenessFailed(context.WithoutCancel(lifecycle), instance, "process_exited")
	if relay != nil {
		return
	}

	flight, owner, err := m.beginLiveInstanceTeardown(context.WithoutCancel(lifecycle), instance, inst)
	if err != nil || !owner {
		return
	}
	var cleanupErr error
	defer func() { m.finishInstanceTeardown(instance, flight, exitCode, false, false, cleanupErr) }()
	// A live snapshot/resume can still return after process exit. Cancel and
	// join that producer before physical cleanup, preserving this incarnation.
	cleanupErr = m.joinForTeardown(context.WithoutCancel(lifecycle), instance)
	if cleanupErr != nil {
		m.log.Warn("process exit operation join uncertain", "instance", instance, "err", cleanupErr)
		return
	}
	m.mu.Lock()
	inst, ok := m.live[instance]
	if ok {
		delete(m.live, instance)
		delete(m.cidToID, GuestVsockCID(inst.Lease.Slot))
	}
	m.mu.Unlock()
	if ok {
		m.rebuildHostSMTPAllowlistRules(context.WithoutCancel(lifecycle))
	}
	if m.diskMetrics != nil {
		m.diskMetrics.Delete(instance)
	}
	if !ok {
		return
	}
	cleanupErr = m.cleanup(context.WithoutCancel(lifecycle), inst.Lease, inst.Net, inst.WorkloadNames)
	if cleanupErr != nil {
		m.retainUncertainInstance(inst)
		m.log.Warn("process exit cleanup uncertain", "instance", instance, "err", cleanupErr)
	}
	m.log.Warn("firecracker process exited without schedd relay",
		"instance", instance, "exit_code", exitCode)
}

// WithLivenessMetrics attaches the Prometheus collector pair
// (issue #554 / ADR-078). Same nil-safe + chaining pattern as
// WithFrameworkReady: optional, no-ops when the cmd binary doesn't
// wire it. Returns the *Manager so callers can chain.
func (m *Manager) WithLivenessMetrics(lm *LivenessMetrics) *Manager {
	m.livenessMetrics = lm
	return m
}

// WithLivenessSink attaches the relay the vmmd poll goroutine calls
// when a consecutive-failure counter reaches the per-plan N
// (issue #554 / ADR-078). nil-safe: the poll goroutine guards on nil
// so a missing wire (unit tests, default-local vmmd) is a no-op.
// Returns the *Manager so callers can chain.
func (m *Manager) WithLivenessSink(relay LivenessFailedSink) *Manager {
	m.livenessRelay = relay
	return m
}

// WithWorkloadOOMSink (Cluster C / ADR-121) attaches the relay the
// vmmd framework_ready_recv dispatcher calls when a guest-init
// DGRAM type 0x05 arrives on port 1027 (workload OOM-kill detected
// on the per-VM cgroup v2 leaf). nil-safe: the dispatcher guards
// on nil so a missing wire (unit tests, default-local vmmd) is a
// no-op. Returns the *Manager so callers can chain.
//
// Mirrors WithLivenessSink's signature shape (ctx + instance id +
// observed payload); the only difference is the payload shape
// (peakMB + planMB ints instead of a closed-set reason string).
// MemoryPressureSink receives a guest memory-pressure report in MiB.
type MemoryPressureSink func(ctx context.Context, instanceID string, availableMB, totalMB, anonMB int, profiling bool)

// WithMemoryPressureSink attaches the best-effort memory-pressure relay.
func (m *Manager) WithMemoryPressureSink(relay MemoryPressureSink) *Manager {
	m.memoryPressureRelay = relay
	return m
}

// memoryPressureObservation is one guest memory-pressure report as the
// Manager received it.
type memoryPressureObservation struct {
	at          time.Time
	availableMB int
	totalMB     int
}

// ReportMemoryPressure records one guest report for a live app instance and
// relays it. Reports for unknown, execution-only or job VMs are dropped. The
// record is kept even without a relay: the liveness loop reads it to tell a
// memory-starved guest from a busy host (MemoryStarvedSince).
func (m *Manager) ReportMemoryPressure(ctx context.Context, instanceID string, availableMB, totalMB, anonMB int, profiling bool) {
	m.mu.Lock()
	live := m.live[instanceID]
	ok := live != nil && !live.ExecutionOnly && !live.IsJob
	if ok {
		live.memoryPressure = memoryPressureObservation{at: time.Now(), availableMB: availableMB, totalMB: totalMB}
	}
	m.mu.Unlock()
	if !ok || m.memoryPressureRelay == nil {
		return
	}
	m.memoryPressureRelay(ctx, instanceID, availableMB, totalMB, anonMB, profiling)
}

// MemoryStarvedSince reports whether the live instance's guest reported
// memory pressure at or after since, with the free and total MiB of that
// report. Guest-init reports once when MemAvailable falls to
// api.ProfileMemoryPressureAvailablePercent of MemTotal and not again until
// it recovers above the re-arm share, so the latest report stands for the
// whole episode: the caller bounds how old it may be.
func (m *Manager) MemoryStarvedSince(instanceID string, since time.Time) (availableMB, totalMB int, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	live := m.live[instanceID]
	if live == nil || live.memoryPressure.at.IsZero() || live.memoryPressure.at.Before(since) {
		return 0, 0, false
	}
	return live.memoryPressure.availableMB, live.memoryPressure.totalMB, true
}

func (m *Manager) WithWorkloadOOMSink(relay WorkloadOOMSink) *Manager {
	m.workloadOOMRelay = relay
	return m
}

// ReportWorkloadOOM (Cluster C / ADR-121) is the vmmd-side
// invocation of the WorkloadOOMSink. Called by the framework_ready
// DGRAM dispatcher when the guest-init emits a workload OOM
// signal. Schedd is the consumer
// (Engine.DestroyForWorkloadOOMFailure); vmmd never touches the
// DB. Safe on a nil relay — the missing-wire path is a no-op so a
// unit test that doesn't construct a relay doesn't have to stub
// one.
//
// Production wiring persists this report in vmmd's failure outbox before
// returning, then retries delivery independently of the receiver context
// (ADR-471). A storage error is logged and retained for persistence retry.
func (m *Manager) ReportWorkloadOOM(ctx context.Context, instanceID string, peakMB, planMB int) {
	// A kill before readiness explains the failed startup (ADR-121
	// amendment); schedd ignores reports for instances not yet RUNNING.
	if noter, ok := m.vmm.(interface{ NoteWorkloadOOM(string, int, int) }); ok {
		noter.NoteWorkloadOOM(instanceID, peakMB, planMB)
	}
	if m.workloadOOMRelay == nil {
		return
	}
	m.workloadOOMRelay(ctx, instanceID, peakMB, planMB)
}

// ObserveLivenessProbe records one probe's wall-clock duration with
// the given outcome class. Safe on a nil receiver (the underlying
// livenessMetrics is nil-safe). Empty outcome is collapsed to
// "unknown" inside the metrics struct.
func (m *Manager) ObserveLivenessProbe(outcome string, seconds float64) {
	m.livenessMetrics.ObserveProbe(outcome, seconds)
}

// SetLivenessConsecutiveFailures records the current consecutive-failure
// count for an instance. Safe on a nil receiver.
func (m *Manager) SetLivenessConsecutiveFailures(instance string, count int) {
	m.livenessMetrics.SetConsecutiveFailures(instance, count)
}

// DeleteLivenessConsecutiveFailures drops the per-instance gauge entry.
// Called on instance teardown so the high-cardinality {instance} label
// set doesn't accumulate dead instances. Safe on a nil receiver.
func (m *Manager) DeleteLivenessConsecutiveFailures(instance string) {
	m.livenessMetrics.DeleteConsecutiveFailures(instance)
}

// ReportLivenessFailed (issue #554 / ADR-078) is the vmmd-side
// invocation of the LivenessFailedSink. Called by the per-instance
// poll goroutine once the consecutive-failure counter reaches the
// per-plan N. Schedd is the consumer (Engine.DestroyForLivenessFailure);
// vmmd never touches the DB. A nil relay skips the schedd notification,
// but the local cooldown stamp still records the failure for tests and
// default-local callers.
//
// Side effect (issue #554 closure / ADR-078 cooldown gate, code
// review #725 finding F1): stamps the Manager's
// cooldownByDeployment[deploymentID] = now so the next
// liveness-loop incarnation on the cold-boot replacement instance
// (which inherits deploymentID from schedd's CreateInstance) can
// short-circuit fires within the configured CooldownSeconds
// window. Stamping on the dying Instance was structurally broken:
// Park deletes the live-map entry and the replacement carries a
// fresh zero-valued Instance{}, so the gate was a no-op in
// production. See Manager.LastLivenessDestroyAtForDeployment +
// cmd/vmmd/liveness_recv.go's cooldown gate for the consumer.
//
// Legacy call sites that stamped Instance.LastLivenessDestroyAt
// were removed; the field itself is gone (the dying instance is
// about to be Parked anyway).
func (m *Manager) ReportLivenessFailed(ctx context.Context, instanceID, reason string) { //nolint:contextcheck // the relay must outlive the probe loop that it tears down.
	if m == nil || instanceID == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if m.livenessRelay != nil {
		// The relay may synchronously ask schedd to destroy the instance. That
		// destroy RPC cancels vmmd's liveness loop as part of teardown; passing
		// the loop context through would cancel the RPC itself midway through
		// the state transition and leave a stale RUNNING row. Preserve values
		// for tracing, but detach cancellation/deadlines from the monitor.
		m.livenessRelay(context.WithoutCancel(ctx), instanceID, reason)
	}
	// Stamp cooldownByDeployment even when no relay is wired so a
	// local/test manager preserves the same restart-cooldown semantics.
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instanceID]
	if !ok {
		// The instance has already been Parked between the
		// sink call and the stamp; the gate is moot for this
		// fire (no replacement will read it). Log + skip.
		m.log.Debug("liveness: stamp skipped (instance not live)",
			"instance", instanceID, "reason", reason)
		return
	}
	if inst.DeploymentID == "" {
		// Legacy wake path (pre-PR-B) carries no deployment_id
		// on the wire. The gate cannot key on "" (every legacy
		// wake would collide), so we skip the stamp and the
		// gate falls back to the AlwaysSample behaviour for
		// this instance. Logged Warn so operators can spot
		// legacy callers in the wild.
		m.log.Debug("liveness: stamp skipped (no deployment_id on instance)",
			"instance", instanceID, "reason", reason)
		return
	}
	m.cooldownByDeployment[inst.DeploymentID] = time.Now()
}

// LivenessProbeConfig is the per-instance configuration the schedd-side
// resolves from the deployment row's `override_liveness_probe` JSONB
// (cmd/apid/handlers_sidecars.go) merged with the parent app's plan
// defaults (issue #554 / ADR-078). The cmd/vmmd main loop constructs
// a copy of this struct per Wake and hands it to the LivenessRegistry
// alongside the per-VM CID + instance id.
//
// PeriodSeconds == 0 disables the probe for that instance (Free plan,
// or a per-deployment override that explicitly turns it off). The
// cmd/vmmd liveness_recv.run entry point short-circuits on
// cfg.PeriodSeconds <= 0.
//
// IdleResetOnDestroy is the user-confirmed choice (issue #554
// §Implementation notes): schedd's Engine.DestroyForLivenessFailure
// resets the per-instance idle timer on the destroyed row, so the
// reaper grace restarts on the cold-boot instance, not the wedged one.
// Surfaced as a boolean here so the schedd side encodes the policy
// without vmmd hard-coding it.
type LivenessProbeConfig struct {
	ImageHealthcheckRequired bool
	Path                     string
	GRPC                     bool
	GRPCService              string
	Port                     int
	// Host (ADR-20261119140000) is the Host header guest-init's HTTP probe
	// sends, with X-Forwarded-Proto: https; empty keeps 127.0.0.1:<port>.
	Host                string
	PeriodSeconds       int
	TimeoutSeconds      int
	ConsecutiveFailures int
	CooldownSeconds     int
	IdleResetOnDestroy  bool
	// UnpromisedPath marks an HTTP probe of the plan-default path on an app
	// whose startup contract never proved that path: its readiness was a
	// declared path such as /actuator/health, or its TCP listener (a direct
	// OCI image with no health path, H10-23). Any answer below 500 (404,
	// 401, 400, ...) then proves the server is alive; a timeout, a refused
	// connection or a 5xx still fails (ADR-079 amendment 1).
	UnpromisedPath bool
}

// LivenessRegistry owns the per-instance liveness-probe poll
// goroutines (issue #554 / ADR-078). One loop per instance, keyed
// by instance id; the Manager's bringUp / Park call sites own
// the lifecycle (start on Wake success, cancel on Park or Destroy).
// The registry itself is data-only — the cmd/vmmd main loop
// constructs one and passes it to Manager.WithLivenessProbes.
//
// The registry's design mirrors pkg/fcvm.cidToID's per-instance
// reverse index for the framework_ready DGRAM receipt path: the
// data structure is in pkg/fcvm because it's referenced from
// Manager methods, but the goroutine bodies live in cmd/vmmd
// because they bind cmd-level concerns (vsock dial, JSON wire
// envelope, metrics access via the Manager).
//
// goroutine-safe: mu guards the loops map. cancelLoop is idempotent
// — repeated calls on the same instance id are a no-op so a Park
// racing a Destroy can't panic.
type LivenessRegistry struct {
	mu     sync.Mutex
	loops  map[string]livenessLoopRegistration
	nextID uint64
}

type livenessLoopToken struct{ id uint64 }

// livenessLoopTokenContextKey keeps the registry generation private to the
// manager/cmd boundary. LivenessProbeConfig is part of the public Manager
// API, so lifecycle bookkeeping must not grow an unexported field that would
// break external unkeyed composite literals.
type livenessLoopTokenContextKey struct{}

type livenessLoopRegistration struct {
	token  *livenessLoopToken
	cancel context.CancelFunc
}

// NewLivenessRegistry constructs an empty registry. cmd/vmmd main
// calls this once at startup; tests can construct one ad-hoc.
func NewLivenessRegistry() *LivenessRegistry {
	return &LivenessRegistry{loops: make(map[string]livenessLoopRegistration)}
}

// prepareProbeLoop reserves the registry slot for a new loop and cancels
// any previous loop for the same instance. The token lets a loop that exits
// by itself remove only its own registration, not a replacement registered
// during a lifecycle race.
func (r *LivenessRegistry) prepareProbeLoop(instance string) *livenessLoopToken {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.loops == nil {
		r.loops = make(map[string]livenessLoopRegistration)
	}
	r.nextID++
	token := &livenessLoopToken{id: r.nextID}
	var previousCancel context.CancelFunc
	if prev, ok := r.loops[instance]; ok && prev.cancel != nil {
		previousCancel = prev.cancel
	}
	r.loops[instance] = livenessLoopRegistration{token: token}
	r.mu.Unlock()
	// Cancel outside the registry lock. A CancelFunc normally only closes a
	// context, but keeping user-provided cancellation callbacks out of the
	// critical section prevents a callback from deadlocking on this registry.
	if previousCancel != nil {
		previousCancel()
	}
	return token
}

// StartProbeLoop registers cancelFn for instance and returns. The
// cmd/vmmd liveness_recv.start helper calls this to record the
// cancel func the per-instance loop reads on shutdown. Returning the
// cancel func from StartProbeLoop keeps the registry as the single
// source of truth for the cancel path; the cmd helper builds the
// loop goroutine outside the registry.
//
// Defensive: a re-registration for the same instance (e.g. a BringUp
// racing a Park) cancels the prior loop before installing the new
// one. Schedd guarantees the instance id is unique per live tile, so
// the only way to see a duplicate is a wire race; cancelling the prior
// loop is the safe choice.
func (r *LivenessRegistry) StartProbeLoop(instance string, cancelFn context.CancelFunc) {
	if r == nil {
		return
	}
	token := r.prepareProbeLoop(instance)
	r.startProbeLoopWithToken(instance, token, cancelFn)
}

// startProbeLoopWithToken installs the cancel function for a slot reserved by
// prepareProbeLoop. If the loop already finished and removed its token, the
// late registration is rejected and the returned loop is cancelled.
func (r *LivenessRegistry) startProbeLoopWithToken(instance string, token *livenessLoopToken, cancelFn context.CancelFunc) {
	if r == nil || token == nil {
		if cancelFn != nil {
			cancelFn()
		}
		return
	}
	if cancelFn == nil {
		r.finishProbeLoop(instance, token)
		return
	}
	r.mu.Lock()
	current, ok := r.loops[instance]
	if !ok || current.token != token {
		r.mu.Unlock()
		cancelFn()
		return
	}
	current.cancel = cancelFn
	r.loops[instance] = current
	r.mu.Unlock()
}

// finishProbeLoop removes a completed loop only when its token is still the
// active registration. This prevents an old loop's deferred cleanup from
// deleting a newer loop for the same instance.
func (r *LivenessRegistry) finishProbeLoop(instance string, token *livenessLoopToken) {
	if r == nil || token == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if current, ok := r.loops[instance]; ok && current.token == token {
		delete(r.loops, instance)
	}
}

// CancelProbeLoop stops the loop for the instance. Idempotent.
// Manager.Park calls this right after DeleteLivenessConsecutiveFailures
// so the gauge deletion and the goroutine cancel happen in the same
// critical section.
func (r *LivenessRegistry) CancelProbeLoop(instance string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	registration, ok := r.loops[instance]
	if ok {
		delete(r.loops, instance)
	}
	r.mu.Unlock()
	if ok && registration.cancel != nil {
		// Invoke cancellation after removing the entry. A concurrent loop
		// completion cannot leave a stale registration behind, and a custom
		// cancel callback cannot re-enter the registry while it is locked.
		registration.cancel()
	}
}

// WithLivenessProbes attaches the per-instance poll goroutine
// registry (issue #554 / ADR-078 / PR review fix). cmd/vmmd main
// calls this at Manager construction:
//
//	mgr.WithLivenessProbes(fcvm.NewLivenessRegistry(), defaultCfg)
//
// where defaultCfg is the per-plan Hobby/Pro/Scale default (5 s period,
// 2 s timeout, 3 consecutive failures, 60 s cooldown) merged into a
// per-deployment override by Manager.startLivenessLoop. nil
// opts out (Manager constructed without a registry skips the
// per-instance start/cancel calls; the cmd default-local vmmd that
// doesn't wire the registry stays a no-op for AC #1 purposes).
//
// The defaultCfg argument is consumed by startLivenessLoop as the
// fallback when the WakeRequest omits LivenessProbe (the legacy /
// pre-PR-D deployments). cmd/vmmd resolves the actual Hobby/Pro/Scale
// defaults via api.Plan.LivenessPeriodSeconds() /
// LivenessConsecutiveFailures() at construction time so the Manager
// is plan-tier-agnostic.
//
// Returns the *Manager so callers can chain.
func (m *Manager) WithLivenessProbes(reg *LivenessRegistry, defaultCfg LivenessProbeConfig) *Manager {
	m.livenessRegistry = reg
	m.livenessDefaultCfg = defaultCfg
	return m
}

// startLivenessLoop launches the per-instance probe goroutine after
// a successful Wake (issue #554 / ADR-078). Called from the Wake
// success path with the live Instance's lease slot (for the vsock
// CID). No-op when:
//   - m.livenessRegistry is nil (unit tests, default-local vmmd)
//   - the resolved cfg.PeriodSeconds <= 0 (Free plan, or
//     override=off)
//
// The cmd/vmmd liveness_recv.start helper builds the loop body and
// returns its cancel func for the registry. We don't
// construct the loop here because the loop body binds cmd-level
// types (slog, vsock, wire envelope).
// stopSignalsGuest reports whether a graceful stop must reach the workload
// through guest-init's control port: every job, and a declared or
// characterized worker that is not frozen. Signalling the Firecracker host
// process never reaches the guest, so scaling a worker in killed its VM in
// ~140 ms without its stop signal while the drain audit said "completed"
// (Hunt 14 H14-59). A frozen guest cannot act on a signal.
func stopSignalsGuest(inst *Instance, frozen bool) bool {
	if inst.IsJob {
		return true
	}
	return !frozen && instanceHasNoHTTPContract(inst)
}

// instanceHasNoHTTPContract reports whether the instance is a declared
// worker/job (ADR-137), or a legacy undeclared app the guest characterized
// as a worker, so no port answers the plan-default HTTP liveness probe.
func instanceHasNoHTTPContract(inst *Instance) bool {
	switch inst.ExecutionMode {
	case api.ExecutionModeWorker, api.ExecutionModeJob:
		return true
	case "":
		return inst.Characterization.ObservedClass == api.ExecutionModeWorker
	}
	return false
}

// livenessReadiness is the startup probe an instance passed: an HTTP path,
// gRPC health, or (neither) its TCP listener, which rawTCP marks as a
// declared raw TCP listener rather than an HTTP image.
type livenessReadiness struct {
	path        string
	grpc        bool
	grpcService string
	rawTCP      bool
	plan        api.Plan
}

// planDefaultLivenessAction picks what the plan-default liveness probe checks
// when the deployment declares no liveness path or gRPC action (ADR-079
// amendment 1). Liveness asks whether the server still answers, never whether
// its dependencies are healthy, so a database outage cannot restart or park
// an app:
//   - gRPC readiness: the same health.v1 Check readiness proved. A gRPC
//     server cannot answer an HTTP/1.1 GET, so the HTTP default killed every
//     gRPC app ~10 s after boot (pulsewatch-grpc, liveness_conn_err). gRPC
//     liveness is a Pro/Scale capability (api.Plan.GRPCLivenessAllowed), so
//     on other plans the app gets no default probe; process exit still
//     reports through ProcessExited, as for a worker.
//   - TCP readiness on a declared raw TCP listener (a database, a game
//     server): no default probe. Such a server answers an HTTP GET in its
//     own protocol, or waits silently for a frame, so HTTP cannot judge it;
//     process exit still reports through ProcessExited.
//   - HTTP readiness on the plan-default path: strict, startup proved it.
//   - any other readiness (a declared path such as /actuator/health, or the
//     TCP listener of an HTTP image): the plan-default path is one the app
//     never promised. Spring answered /healthz with 404 and every retail-*
//     app was destroyed ~10 s after each boot, so every request paid a 12 s
//     cold boot.
func planDefaultLivenessAction(cfg LivenessProbeConfig, readiness livenessReadiness) LivenessProbeConfig {
	if cfg.GRPC {
		return cfg
	}
	if readiness.rawTCP && readiness.path == "" && !readiness.grpc {
		cfg.PeriodSeconds = 0
		return cfg
	}
	if readiness.grpc {
		if !readiness.plan.GRPCLivenessAllowed() {
			cfg.PeriodSeconds = 0
			return cfg
		}
		cfg.Path, cfg.GRPC, cfg.GRPCService = "", true, readiness.grpcService
		return cfg
	}
	cfg.UnpromisedPath = readiness.path != cfg.Path
	return cfg
}

func (m *Manager) startLivenessLoop(ctx context.Context, instance string, slot int, override json.RawMessage) {
	if m.livenessRegistry == nil {
		return
	}
	cfg := m.livenessDefaultCfg
	overrideAction := false
	// Per-deployment override (api.DeploymentLivenessProbe) merges
	// over the plan defaults. Same fail-soft shape as
	// healthcheckPathFromDep (engine.go:3360): a malformed override
	// is logged Warn and the loop proceeds with the plan defaults
	// — the apid validator already enforced the shape at INSERT
	// time, so a tampered column would need a direct DB write
	// behind the spec's role separation.
	if len(override) > 0 {
		var ov api.DeploymentLivenessProbe
		if err := json.Unmarshal(override, &ov); err != nil {
			m.log.Warn("liveness: malformed override, using plan defaults",
				"instance", instance, "err", err)
		} else {
			if ov.GRPC != nil {
				cfg.Path = ""
				cfg.GRPC = true
				cfg.GRPCService = ov.GRPC.Service
				overrideAction = true
			} else if ov.Path != "" {
				cfg.Path = ov.Path
				cfg.GRPC = false
				cfg.GRPCService = ""
				overrideAction = true
			}
			if ov.IntervalS > 0 {
				cfg.PeriodSeconds = ov.IntervalS
			}
			if ov.TimeoutS > 0 {
				cfg.TimeoutSeconds = ov.TimeoutS
			}
			if ov.ConsecutiveFailures > 0 {
				cfg.ConsecutiveFailures = ov.ConsecutiveFailures
			}
			// Issue #554 closure / ADR-078: CooldownS is the
			// per-deployment override of the cooldown gate.
			// Clamped to [MinLivenessCooldownSeconds=10,
			// MaxLivenessCooldownSeconds=600] by apid's
			// validator (cmd/apid/handlers_ext.go); here we
			// only need to absorb the value. The schedd-side
			// window (pkg/sched/liveness_window.go) is the
			// separate "N restarts in W seconds" gate; this
			// CooldownS is the per-instance "skip the next
			// fire if a destroy just ran within CooldownS
			// seconds" gate at the vmmd probe layer.
			if ov.CooldownS > 0 {
				cfg.CooldownSeconds = ov.CooldownS
			}
		}
	}
	noHTTPContract := false
	var readiness *livenessReadiness
	m.mu.Lock()
	if inst := m.live[instance]; inst != nil {
		cfg.ImageHealthcheckRequired = inst.ImageHealthcheckRequired
		noHTTPContract = instanceHasNoHTTPContract(inst)
		readiness = &livenessReadiness{path: inst.HealthcheckPath, grpc: inst.HealthcheckGRPC, grpcService: inst.HealthcheckGRPCService,
			rawTCP: inst.RoutedPortRawTCP, plan: inst.Plan}
	}
	m.mu.Unlock()
	if !overrideAction && readiness != nil {
		cfg = planDefaultLivenessAction(cfg, *readiness)
	}
	// A declared image command is its liveness contract. Do not invent the
	// plan-default /healthz endpoint for that image; explicit HTTP/gRPC
	// liveness overrides remain additional independent probes.
	if cfg.ImageHealthcheckRequired && len(override) == 0 {
		cfg.PeriodSeconds = 0
	}
	// A worker never listens, so the plan-default /healthz probe fails three
	// times and destroys a healthy worker ~10 s after every boot (H8-16).
	// Process exit still reports through ProcessExited, and an explicit
	// override or image HEALTHCHECK remains the worker's liveness contract.
	if noHTTPContract && len(override) == 0 {
		cfg.PeriodSeconds = 0
	}
	if cfg.PeriodSeconds <= 0 && !cfg.ImageHealthcheckRequired {
		return
	}
	m.log.Debug("liveness: starting probe loop",
		"instance", instance, "slot", slot,
		"period_s", cfg.PeriodSeconds,
		"consecutive", cfg.ConsecutiveFailures,
		"path", cfg.Path, "grpc", cfg.GRPC, "unpromised_path", cfg.UnpromisedPath)
	// The actual goroutine spawn + vsock dial logic lives in
	// cmd/vmmd/liveness_recv.go (cmd-level binding). We hand the
	// cmd helper a closure that knows how to launch the loop and
	// return its cancel func; the cmd wires that helper via
	// WithLivenessProbeStarter.
	//
	// Resolve deploymentID from the live map so the cooldown gate
	// can stamp on a key that survives across cold boots (code
	// review #725 finding F1). An empty deploymentID is fine —
	// legacy pre-PR-B callers carry "" on the wire; the gate
	// falls back to the bypass branch in that case.
	deploymentID := ""
	// The host publishes every guest through :8080, while DNAT can map that
	// to a source-inferred or explicitly configured port inside the guest.
	// Guest liveness runs inside the VM and must probe that actual port.
	cfg.Port = netns.AppPort
	m.mu.Lock()
	if inst, ok := m.live[instance]; ok {
		deploymentID = inst.DeploymentID
		if inst.Port > 0 && inst.Port <= 65535 {
			cfg.Port = inst.Port
		}
		cfg.Host = inst.ProbeHost
	}
	m.mu.Unlock()
	if m.livenessStarter == nil {
		m.log.Warn("liveness: registry wired but no starter; loop will not run",
			"instance", instance)
		return
	}
	token := m.livenessRegistry.prepareProbeLoop(instance)
	parent := m.lifecycleCtx //nolint:contextcheck // this is the daemon-owned lifecycle context, intentionally outliving the wake RPC.
	if parent == nil {
		// Managers constructed outside cmd/vmmd still get the safe
		// behavior: a request cancellation must not kill a monitor
		// for a successfully running VM.
		parent = context.WithoutCancel(ctx)
	}
	// Keep the generation token on the private lifecycle context rather than
	// exposing it through LivenessProbeConfig. The cmd-level starter derives
	// its loop context from parent, so the terminal defer can clean up only
	// the registration belonging to that exact loop generation.
	parent = context.WithValue(parent, livenessLoopTokenContextKey{}, token)
	cancelFn := m.livenessStarter(parent, instance, slot, deploymentID, cfg)
	if cancelFn != nil {
		m.livenessRegistry.startProbeLoopWithToken(instance, token, cancelFn)
	} else {
		m.livenessRegistry.finishProbeLoop(instance, token)
	}
}

// cancelLivenessLoop is the Park / Destroy teardown call (issue
// #554 / ADR-078). Manager.Park calls this right after
// DeleteLivenessConsecutiveFailures so the gauge deletion and the
// goroutine cancel happen in lock-step. No-op when the registry is
// nil (a Manager constructed without WithLivenessProbes).
func (m *Manager) cancelLivenessLoop(instance string) {
	if m.livenessRegistry == nil {
		return
	}
	m.livenessRegistry.CancelProbeLoop(instance)
}

// FinishLivenessLoop removes a loop that reached a terminal condition or
// stopped because vmmd is shutting down. The private token is carried on the
// loop context, so an old loop cannot remove a replacement loop that reused
// the same instance key during a lifecycle race.
func (m *Manager) FinishLivenessLoop(instance string, ctx context.Context) {
	if m == nil || m.livenessRegistry == nil {
		return
	}
	var token *livenessLoopToken
	if ctx != nil {
		token, _ = ctx.Value(livenessLoopTokenContextKey{}).(*livenessLoopToken)
	}
	m.livenessRegistry.finishProbeLoop(instance, token)
}

// MarkInstanceFrameworkReady stamps the per-instance
// `framework_ready_at` clock on the live Instance, observes the
// vmmd_guest_framework_warmup_seconds histogram (if wired), and
// returns the values the gRPC handler needs to publish back to
// schedd (instance id + app id + runtime — the latter two come
// from the live Instance struct, which is the source of truth for
// the wake side and avoids any second lookup).
//
// Returns (stamped=false, appID="", runtime="", nil) when the
// instance is unknown — the wire RPC translates that to a NotFound
// gRPC code so a stale DGRAM receipt from a guest that's already
// gone is a clean, observable error rather than a silent success.
//
// Concurrency: short-held m.mu lock around the live-map lookup +
// stamp. The histogram observe is unlocked (Prometheus is
// goroutine-safe). WarmupMs is ignored (zero) when the guest sent
// no payload — the handler doesn't synthesize a duration from
// wall-clock because the guest's from-boot measurement is the one
// the dashboard wants.
func (m *Manager) MarkInstanceFrameworkReady(ctx context.Context, instance string, warmupMs int64) (stamped bool, appID, runtime string, err error) {
	m.mu.Lock()
	inst, ok := m.live[instance]
	if !ok {
		m.mu.Unlock()
		return false, "", "", nil
	}
	stampTime := time.Now()
	inst.FrameworkReadyAt = &stampTime
	appID = inst.AppID
	runtime = inst.Runtime
	m.mu.Unlock()
	m.markAdoptionDirty(instance)
	ctx, readySpan := pkgtrace.StartSpan(ctx, "guest.framework_ready",
		attribute.String("instance_id", instance),
		attribute.String("app_id", appID),
		attribute.String("runtime", runtime),
		attribute.Int64("warmup_ms", warmupMs),
	)
	defer func() {
		if err != nil {
			readySpan.SetAttributes(attribute.String("outcome", "error"))
			readySpan.RecordError(err)
		} else {
			readySpan.SetAttributes(attribute.String("outcome", "ready"))
		}
		readySpan.End()
	}()
	// Publish through the scheduler-owned persistence seam. Surface errors so
	// the bounded observer can retry instead of losing warm eligibility.
	if m.frameworkReadyStamper != nil {
		if perr := m.frameworkReadyStamper.SetFrameworkReadyAt(ctx, instance, stampTime); perr != nil {
			return false, appID, runtime, perr
		}
	}

	if warmupMs > 0 {
		m.frameworkReadyMetrics.ObserveWarmup(runtime, appID, float64(warmupMs)/1000.0)
	}
	return true, appID, runtime, nil
}

// ReportDiskUsage records one validated guest filesystem sample. It returns
// the resulting pressure class and whether that class changed, allowing the
// vsock receiver to emit bounded transition logs instead of one warning per
// sampling tick.
func (m *Manager) ReportDiskUsage(instance string, usedBytes, capacityBytes int64) (DiskPressure, bool) {
	pressure := diskPressure(usedBytes, capacityBytes)
	if pressure == DiskPressureUnknown {
		return pressure, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok {
		return DiskPressureUnknown, false
	}
	changed := inst.DiskPressure != pressure
	// A normal first sample is baseline establishment, not a recovery
	// event. Near-full and full first samples remain visible immediately.
	if inst.DiskPressure == DiskPressureUnknown && pressure == DiskPressureNormal {
		changed = false
	}
	inst.DiskUsedBytes = usedBytes
	inst.DiskCapacityBytes = capacityBytes
	inst.DiskPressure = pressure
	inst.DiskSampledAt = time.Now()
	if m.diskMetrics != nil {
		m.diskMetrics.Observe(instance, usedBytes, capacityBytes, pressure)
	}
	return pressure, changed
}

// WithDiskMetrics attaches the bounded per-instance guest filesystem metrics.
func (m *Manager) WithDiskMetrics(metrics *DiskMetrics) *Manager {
	if m != nil {
		m.diskMetrics = metrics
	}
	return m
}

// DiskUsage returns the latest live-instance disk sample. A missing or
// pre-telemetry sample reports ok=false so consumers can preserve absent
// versus zero semantics on the wire.
func (m *Manager) DiskUsage(instance string) (DiskUsage, bool) {
	if m == nil {
		return DiskUsage{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok || inst.DiskPressure == DiskPressureUnknown {
		return DiskUsage{}, false
	}
	return DiskUsage{
		UsedBytes:     inst.DiskUsedBytes,
		CapacityBytes: inst.DiskCapacityBytes,
		Pressure:      inst.DiskPressure,
		SampledAt:     inst.DiskSampledAt,
	}, true
}

// EgressFanout is one instance's egress abuse signals and the plan ceilings
// schedd enforces: destination fan-out (ADR-361 decision 6) and
// per-destination flood drops (decision 9). A zero limit means no ceiling
// applies.
type EgressFanout struct {
	NewDestinationsPerMinute int64
	Limit                    int64
	FloodDropsPerMinute      int64
	FloodLimit               int64
}

// RecordEgressFlood stores the latest per-minute flood drops for a live
// instance. Unknown instances are ignored.
func (m *Manager) RecordEgressFlood(instance string, dropsPerMinute int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.live[instance]; ok {
		inst.EgressFloodDropsPerMin = dropsPerMinute
	}
}

// RecordEgressFanout stores the latest per-minute fan-out for a live
// instance. Unknown instances are ignored: the poll raced a teardown.
func (m *Manager) RecordEgressFanout(instance string, perMinute int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.live[instance]; ok {
		inst.EgressNewDstPerMin, inst.EgressFanoutValid = perMinute, true
	}
}

// RecordInternalEgress adds delta bytes the instance sent to internal
// destinations (billing review R8-2) and marks the total observed. Unknown
// instances are ignored: the poll raced a teardown.
func (m *Manager) RecordInternalEgress(instance string, delta uint64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.live[instance]; ok {
		inst.InternalTxBytes += delta
		inst.InternalTxValid = true
	}
}

// InternalEgressBytes returns the instance's cumulative internal egress
// bytes; ok is false until the first per-namespace poll observed it.
func (m *Manager) InternalEgressBytes(instance string) (uint64, bool) {
	if m == nil {
		return 0, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok || !inst.InternalTxValid {
		return 0, false
	}
	return inst.InternalTxBytes, true
}

// EgressFanout returns the instance's latest fan-out sample and its plan's
// ceiling. ok is false until a window has been observed.
func (m *Manager) EgressFanout(instance string) (EgressFanout, bool) {
	if m == nil {
		return EgressFanout{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok || !inst.EgressFanoutValid {
		return EgressFanout{}, false
	}
	out := EgressFanout{NewDestinationsPerMinute: inst.EgressNewDstPerMin, FloodDropsPerMinute: inst.EgressFloodDropsPerMin}
	if lim, known := api.LimitsFor(inst.Plan); known {
		out.Limit = int64(lim.EgressNewDestinationsPerMinute)
		out.FloodLimit = int64(lim.EgressFloodDropsPerMinute)
	}
	return out, true
}

// MarkInstanceTailTerminal (issue #667 / ADR-078) decrements the
// in-memory tail counter on the live Instance and mirrors the
// decrement to the SQL `tail_count` column via the optional
// TailTerminalStamper. The receipt path is the host-side
// counterpart to a runner's WaitGroup.Done() — each
// waitUntil(promise) task that reaches a terminal outcome
// (completed / failed / timeout) fires one 0x04 DGRAM with the
// outcome + elapsed_ms payload; the host's recv loop calls
// here for each.
//
// The in-memory TailCount is the runner's source of truth (the
// WaitGroup) mirrored into the Manager for two purposes: (a)
// the schedd reaper's `tail_count > 0` early-out (PR 4) and (b)
// the snapshotAndPark 5s watchdog (PR 4) deciding when to
// force-park. SQL is the durable record but the receipt is not
// gated on its success — a transient PG hiccup must not lose
// the receipt; the SQL write is best-effort and the in-memory
// state is the load-bearing signal.
//
// Returns (stamped=false, "", nil) when the instance is unknown
// — the wire RPC translates that to a Debug log + drop, same
// convention as MarkInstanceFrameworkReady. A stale receipt
// from a guest that just parked is a normal event during
// instance churn.
//
// Concurrency: short-held m.mu lock around the live-map lookup
// + decrement. The stamper call is unlocked (no Manager lock
// held across the SQL roundtrip — the column is independently
// atomic via the GREATEST(…, 0) SQL guard).
func (m *Manager) MarkInstanceTailTerminal(ctx context.Context, instance string, outcome TailOutcome, elapsedMs int64) (stamped bool, appID string, err error) {
	m.mu.Lock()
	inst, ok := m.live[instance]
	if !ok {
		m.mu.Unlock()
		return false, "", nil
	}
	if inst.TailCount > 0 {
		inst.TailCount--
	}
	// Accumulate wall-clock seconds into the per-instance
	// tailSecondsAccum. The Sampler reads + atomically resets
	// this once per minute (ReadAndResetTailSeconds). Ceiling
	// division so sub-second tasks are not silently dropped:
	// a 1 ms task is 1 second, a 1000 ms task is 1 second, a
	// 1001 ms task is 2 seconds. tail_seconds is informational
	// only; an over-count is safe (it does not enter billing).
	inst.tailSecondsAccum = addTailSeconds(inst.tailSecondsAccum, elapsedMs, inst.Plan)
	appID = inst.AppID
	m.mu.Unlock()
	// Mirror to SQL so schedd's reaper (PR 4) sees the same
	// post-decrement value as the in-memory stamp. Errors are
	// logged at Debug (the in-memory stamp is the authoritative
	// signal — see method doc above).
	if m.tailTerminalStamper != nil {
		if perr := m.tailTerminalStamper.DecrementInstanceTailCount(ctx, instance); perr != nil {
			// Same conservative-log pattern as
			// MarkInstanceFrameworkReady: surface as a
			// Debug so the receipt isn't gated on a
			// transient SQL failure.
			_ = perr
		}
	}
	_ = outcome
	return true, appID, nil
}

// maxTailSecondsPerTick caps one instance's tail seconds between two sampler
// reads. usage_daily sums usage_minutes.tail_seconds into a bigint in one
// statement for the whole fleet, so an unbounded value from one guest would
// fail every account's rollup.
const maxTailSecondsPerTick int64 = 1<<31 - 1

// addTailSeconds adds one waitUntil task's duration, rounded up to whole
// seconds, to accum. elapsedMs comes from the guest. The runner cancels a
// task at the plan's TailTimeoutSeconds, so a longer report is clamped to that
// ceiling plus one second of grace, and the sum saturates at
// maxTailSecondsPerTick.
func addTailSeconds(accum, elapsedMs int64, plan api.Plan) int64 {
	if elapsedMs <= 0 {
		return accum
	}
	ceilingMs := int64(plan.TailTimeoutSeconds()+1) * 1000
	seconds := (min(elapsedMs, ceilingMs) + 999) / 1000
	if accum >= maxTailSecondsPerTick-seconds {
		return maxTailSecondsPerTick
	}
	return accum + seconds
}

// ReadAndResetTailSeconds (issue #667 / ADR-078) atomically
// returns the per-instance accumulated wall-clock seconds spent
// draining waitUntil tasks since the previous Sampler tick, then
// resets the accumulator to 0 so the next tick observes only the
// deltas. The atomic swap-and-reset is the safety property: if a
// tail terminal lands between the Sampler's Read and Reset, the
// delta is rolled into the NEXT minute (the terminal will fire
// another MarkInstanceTailTerminal that adds to the reset field).
//
// Returns (0, false) when the instance is unknown — the caller
// (meterd Sampler) treats that as "no live instance, skip the
// row". A stale receipt after Park is a normal event during
// instance churn; the tailSecondsAccum on the dead instance is
// GC'd by the Manager when the entry is dropped from m.live.
//
// The mutex is held only across the swap-and-reset (the SQL
// AppendUsage call is unlocked to avoid blocking concurrent
// receipts on the same instance).
func (m *Manager) ReadAndResetTailSeconds(instance string) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok {
		return 0, false
	}
	v := inst.tailSecondsAccum
	inst.tailSecondsAccum = 0
	return v, true
}

// InstanceByCID (issue #470 / PR #470-FU-B) returns the instance
// id whose Firecracker guest has the given AF_VSOCK CID. The
// host's DGRAM recv loop (cmd/vmmd/framework_ready_recv.go)
// uses this to resolve the source of a framework-ready
// receipt back to the live Instance. The CID is derived from
// Lease.Slot via GuestVsockCID(slot) at BringUp time and is
// globally unique per live instance.
//
// Backed by the cidToID reverse index (populated on BringUp,
// dropped on Park/Destroy) so the lookup is O(1) instead of a
// linear scan over m.live — at the cold-wake hot path the
// framework_ready DGRAM is the first receipt of a parked app
// and the live map is already at MaxConcurrency worth of
// entries across the fleet (review feedback HIGH-3 on PR #543).
//
// Returns an error when no live instance owns the CID. The
// caller (cmd/vmmd's DGRAM loop) treats this as a normal
// Debug event — a DGRAM racing a wake-park cycle is expected
// during instance churn.
func (m *Manager) InstanceByCID(cid uint32) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.cidToID[cid]
	if !ok {
		return "", fmt.Errorf("fcvm: InstanceByCID %d: not live", cid)
	}
	return id, nil
}

// InstanceAppID (issue #463 / ADR-069 / ADR-071 / PR-C §3)
// returns the apps.id UUID that the given instance was woken
// for. The host's DGRAM recv loop uses this to stamp the sidecar
// event audit rows (init_failed, restart) with the (appID,
// sidecar) join key the events platform indexes on. The lookup
// is O(1) on the live map and shares the m.mu lock with
// MarkInstanceFrameworkReady / InstanceByCID so a Park/Destroy
// racing a DGRAM recv sees the same view.
//
// Returns an error when the instance is not live. The caller
// (cmd/vmmd's DGRAM loop) treats this as a normal Debug
// event — a DGRAM racing a wake-park cycle is expected
// during instance churn and the audit is best-effort.
func (m *Manager) InstanceAppID(instance string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok {
		return "", fmt.Errorf("fcvm: InstanceAppID %s: not live", instance)
	}
	return inst.AppID, nil
}

// InstanceIdentity returns the app and account principals attached to a live
// instance. The workload-identity vsock receiver uses the single lock-held
// lookup to avoid minting a token from a stale app/account pair while an
// instance is being parked or destroyed.
func (m *Manager) InstanceIdentity(instance string) (appID, accountID string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok {
		return "", "", fmt.Errorf("fcvm: InstanceIdentity %s: not live", instance)
	}
	return inst.AppID, inst.AccountID, nil
}

// wakingInstance is the identity a wake fixed for its lease before the
// instance is published live. Qualification restores leave it empty: their
// candidates get no workload identity. deploymentID lets a booting guest
// register its secret-reload process before exec (ADR-508).
type wakingInstance struct {
	deploymentID string
	appID        string
	accountID    string
	contained    bool // a rehearsal run contains it (ADR-20261017201005)
	// branchContained: a contained environment branch (ADR-20261031193635).
	branchContained bool
	// qualification marks a held GitOps qualification candidate (ADR-568):
	// it boots with its app's identity but takes no external action.
	qualification bool
	// restoreIdentity is set while an identity-reload restore runs
	// (ADR-20261031193635); the runtime-config receiver records the served
	// identity digest on it.
	restoreIdentity *RestoreIdentityExpectation
}

// WorkloadTokenIdentity resolves the identity a workload-identity token is
// minted for: a live instance, or one still booting. A guest's workload runs
// before readiness (a worker is characterized for the whole
// CharacterizationDeadline), and the identity is fixed when the wake starts,
// so a queue consumer can lease while it boots (ADR-1141 amendment
// 2026-10-17). It is the external-action rule, which the relay and event
// publishing follow too (amendment 2026-10-24); InstanceIdentity stays
// live-only.
func (m *Manager) WorkloadTokenIdentity(ctx context.Context, instance string) (string, string, error) {
	return m.InstanceExternalActionIdentity(ctx, instance)
}

// WorkloadTokenDeployment is the deployment a live or booting instance runs,
// whose scope names the environment in its workload-identity tokens. Empty
// when the instance is unknown or its wake carried no deployment.
func (m *Manager) WorkloadTokenDeployment(instance string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst := m.live[instance]; inst != nil {
		return inst.DeploymentID
	}
	return m.waking[instance].deploymentID
}

// workerProven reports whether a declared worker's deployment already
// passed the full characterization window on this node, so its next cold
// boot only has to show that the process started (ADR-20261018101500).
func (m *Manager) workerProven(req WakeRequest) bool {
	if req.ExecutionMode != api.ExecutionModeWorker || req.DeploymentID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.provenWorkers[req.DeploymentID]
	return ok
}

// recordProvenWorkerLocked remembers a declared worker's deployment once one
// of its cold boots characterized as a worker. The caller holds mu.
func (m *Manager) recordProvenWorkerLocked(inst *Instance) {
	if inst.Method != WakeColdBoot || inst.ExecutionMode != api.ExecutionModeWorker || inst.DeploymentID == "" ||
		inst.Characterization.ObservedClass != api.ExecutionModeWorker {
		return
	}
	if m.provenWorkers == nil {
		m.provenWorkers = make(map[string]struct{})
	}
	m.provenWorkers[inst.DeploymentID] = struct{}{}
}

// forgetProvenWorker sends a deployment's next cold boot back through the
// full window after one failed, so a regression surfaces as a startup
// failure rather than as a crash after readiness.
func (m *Manager) forgetProvenWorker(deploymentID string) {
	if deploymentID == "" {
		return
	}
	m.mu.Lock()
	delete(m.provenWorkers, deploymentID)
	m.mu.Unlock()
}

// HasInstanceOwnership gates recovered failure reports (ADR-471). An absent
// entry after vmmd restart is not evidence that Firecracker or its resources
// have gone. Include failed teardown ownership even when it is no longer live.
func (m *Manager) HasInstanceOwnership(instance string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, waking := m.waking[instance]
	// A stop reservation alone can exist for an unknown ID and does not
	// establish ownership of any process, lease or resource identity.
	return m.live[instance] != nil || m.qualificationInstances[instance] != nil || waking || m.pendingCleanup[instance] != nil
}

// ExecutionOutboundIdentity returns the current lease-fenced Runs principal
// only when the requested integration was included in the scheduler grant
// set. The single lock-held lookup prevents a destroy/reuse race from mixing
// identity fields from different live instances.
func (m *Manager) ExecutionOutboundIdentity(instance, integrationID string) (accountID, executionID, leaseToken string, err error) {
	ids, normalizeErr := api.NormalizeExecutionIntegrationIDs([]string{integrationID})
	if normalizeErr != nil {
		return "", "", "", fmt.Errorf("fcvm: execution outbound identity: invalid integration id")
	}
	if m == nil {
		return "", "", "", fmt.Errorf("fcvm: execution outbound identity %s: not authorized", instance)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok || !inst.ExecutionOnly || inst.ExecutionID == "" || inst.ExecutionLeaseToken == "" {
		return "", "", "", fmt.Errorf("fcvm: execution outbound identity %s: not authorized", instance)
	}
	for _, allowedID := range inst.ExecutionOutboundIntegrationIDs {
		if allowedID == ids[0] {
			return inst.AccountID, inst.ExecutionID, inst.ExecutionLeaseToken, nil
		}
	}
	return "", "", "", fmt.Errorf("fcvm: execution outbound identity %s: integration not granted", instance)
}

// SetOutboundRelayEnabled records whether vmmd serves the ADR-989 relay, so
// outbound-enabled Runs are told to stream through it (ADR-990).
func (m *Manager) SetOutboundRelayEnabled(enabled bool) {
	if m != nil {
		m.outboundRelayEnabled.Store(enabled)
	}
}

// ExecutionRelayIdentity returns the lease-fenced Runs principal and the
// Run's granted integrations for a relay connection (ADR-990). Unlike
// ExecutionOutboundIdentity the integration is not known yet, so the grant
// list travels with the connection and outboundd checks every request.
func (m *Manager) ExecutionRelayIdentity(instance string) (accountID, executionID, leaseToken string, integrationIDs []string, err error) {
	if m == nil {
		return "", "", "", nil, fmt.Errorf("fcvm: execution relay identity %s: not authorized", instance)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok || !inst.ExecutionOnly || inst.ExecutionID == "" || inst.ExecutionLeaseToken == "" || len(inst.ExecutionOutboundIntegrationIDs) == 0 {
		return "", "", "", nil, fmt.Errorf("fcvm: execution relay identity %s: not authorized", instance)
	}
	return inst.AccountID, inst.ExecutionID, inst.ExecutionLeaseToken, append([]string(nil), inst.ExecutionOutboundIntegrationIDs...), nil
}

// InstanceRuntimeSecretIdentity resolves the deployment, app, and account
// principal for a guest stream under one lock. Keeping the tuple atomic
// prevents a park/reuse race from mixing identities during runtime secret
// refresh. A guest that is still booting resolves to its Wake request's
// identity: guest-init registers each secret-reload process before exec
// (ADR-508), and readiness, hence publication, waits on that process.
func (m *Manager) InstanceRuntimeSecretIdentity(instance string) (deploymentID, appID, accountID string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.live[instance]; ok {
		return inst.DeploymentID, inst.AppID, inst.AccountID, nil
	}
	if w, ok := m.waking[instance]; ok && w.deploymentID != "" && w.appID != "" && w.accountID != "" {
		return w.deploymentID, w.appID, w.accountID, nil
	}
	return "", "", "", fmt.Errorf("fcvm: runtime secret identity %s: not live", instance)
}

// InstanceProcessStartedAt reports when the instance's current guest process
// attempt started; a restore that falls back to cold boot starts a new one.
// Zero when the instance has no attempt on this daemon.
func (m *Manager) InstanceProcessStartedAt(instance string) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.processStartedAt[instance]
}

// failedRestoreConsoleKeeper is the optional VMM capability that keeps a failed
// restore's console before the fallback cold boot truncates it.
type failedRestoreConsoleKeeper interface {
	PreserveFailedRestoreConsole(instance string) (string, error)
}

// InstanceIdentityByCID resolves the peer CID and its app/account principal
// under one lock. This is the host-vsock token boundary: a park/reuse racing a
// request can therefore only produce a complete old tuple or a not-live error,
// never a mixed identity.
func (m *Manager) InstanceIdentityByCID(cid uint32) (instance, appID, accountID string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	instance, ok := m.cidToID[cid]
	if !ok {
		return "", "", "", fmt.Errorf("fcvm: InstanceIdentityByCID %d: not live", cid)
	}
	inst, ok := m.live[instance]
	if !ok {
		return "", "", "", fmt.Errorf("fcvm: InstanceIdentityByCID %d: instance %s not live", cid, instance)
	}
	return instance, inst.AppID, inst.AccountID, nil
}

// InstanceDeploymentIDAndAppID (issue #463 / ADR-069 / PR-B AC #1)
// resolves both the deployment_id and app_id under a single
// lock-held read so a Park racing a vsock DGRAM recv returns a
// consistent pair (the alternative — two separate Lock/Unlock
// sequences — opens a window where Park has cleared the live map
// between reads and the second call returns "not live" while the
// first returned a stale id). Empty deployment_id is a legitimate
// outcome for legacy single-workload wakes (pre-PR-B callers don't
// carry it on the wire); the sidecar-init-failed dispatch skips
// the deploy-row flip on "" but still emits the audit row.
func (m *Manager) InstanceDeploymentIDAndAppID(instance string) (deploymentID, appID string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok {
		return "", "", fmt.Errorf("fcvm: InstanceDeploymentIDAndAppID %s: not live", instance)
	}
	return inst.DeploymentID, inst.AppID, nil
}

// ErrUndeclaredSidecar reports a guest sidecar event that names a workload the
// instance was not booted with.
var ErrUndeclaredSidecar = errors.New("fcvm: sidecar not declared for instance")

// InstanceSidecarOwner returns the deployment and app of a live instance that
// runs the named sidecar. Sidecar names in guest lifecycle frames are
// guest-controlled and become metric labels and event fields, so vmmd accepts
// only the sidecars the instance was booted with.
func (m *Manager) InstanceSidecarOwner(instance, sidecar string) (deploymentID, appID string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok {
		return "", "", fmt.Errorf("fcvm: InstanceSidecarOwner %s: not live", instance)
	}
	if sidecar == "" || sidecar == WorkloadNameMain || !hasWorkloadName(inst.WorkloadNames, sidecar) {
		return "", "", fmt.Errorf("%w: instance %s", ErrUndeclaredSidecar, instance)
	}
	return inst.DeploymentID, inst.AppID, nil
}

// ForwardStatelessAdvisory is the public Manager seam that turns
// one guest-init advisory batch into one apid audit row. vmmd's port-1025
// stream receiver (cmd/vmmd) calls this with the decoded batch.
//
// ADR-035 best-effort: returns nil on a nil client (default-local)
// and on a forward failure — the advisory is observation, not
// source of truth. Caller should not retry.
func (m *Manager) ForwardStatelessAdvisory(ctx context.Context, instance, appID string, batch []AdvisoryEvent) error {
	if len(batch) == 0 {
		return nil // no-op; matches cmd/apid/advisory_receiver.go
	}
	if m.advisoryClient == nil {
		// Default-local vmmd has no apid.sock; silent drop is correct.
		m.log.Debug("advisory forward: no apid client (default-local); dropping", "instance", instance, "events", len(batch))
		return nil
	}
	if err := m.advisoryClient.Forward(ctx, instance, appID, batch); err != nil {
		m.log.Warn("advisory forward: client returned error", "err", err, "instance", instance)
		return nil // ADR-035: silent on forward failure
	}
	return nil
}

// MountParentExt4 (ADR-053) loopback-mounts the parent base ext4
// identified by `storageKey` read-only and returns the absolute
// host path of the mountpoint. The flow:
//
//  1. Reserve capacity, then stage the StorageBackend bytes into
//     vmmdmount.MountRoot/faas-parent-src-* (currently
//     /srv/fc/parent/faas-parent-src-*) via a sibling-temp tmp file
//     so the Storage.Put pattern in pkg/rootfs (which mkdirs its
//     staging dir elsewhere) doesn't collide. The tmp file is the
//     loopback source. Lives under /srv/fc/parent, not /tmp, because
//     vmmd's unit whitelists /srv/fc via ReadWritePaths but leaves
//     /tmp read-only under ProtectSystem=strict (run 30848763268).
//  2. Create vmmdmount.MountRoot/faas-parent-mnt-* via
//     vmmdmount.MountExt4ReadOnly.
//  3. Attach the mount to its reservation, then hand off the legacy
//     mountpoint. Capacity exhaustion refuses before staging or mounting.
//  4. The src tmp is removed on UmountParentExt4 (it lives as long
//     as the mount).
//
// Returns vmmdmount.ErrNotFound when the StorageBackend reports the
// key missing, or the registry is nil (unwired). Returns the
// wrapped mount error otherwise. Idempotent for a second mount of
// the same storageKey: returns a fresh mountpoint — imaged's
// EnsureBaseExt4 calls once per child restage so two concurrent
// restages of different runtimes see distinct mountpoints.
func (m *Manager) MountParentExt4(ctx context.Context, storageKey string) (mountpoint string, err error) {
	if m.parentMounts == nil {
		return "", vmmdmount.ErrNotFound
	}
	lease, err := m.parentMounts.ReserveMount(ctx)
	if err != nil {
		return "", err
	}
	defer releaseParentMount(ctx, lease, &err)
	mountpoint, err = m.mountParentExt4(ctx, storageKey, nil, lease)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = lease.HandOff()
	}
	return mountpoint, err
}

func (m *Manager) mountParentExt4(ctx context.Context, storageKey string, expected *imagechain.BaseArtifact, lease *vmmdmount.MountLease) (string, error) {
	if m.storage == nil {
		return "", vmmdmount.ErrNotFound
	}
	if m.parentMounts == nil {
		return "", vmmdmount.ErrNotFound
	}
	if storageKey == "" {
		return "", vmmdmount.ErrNotFound
	}
	srcPath, err := m.stageParentSource(ctx, storageKey, expected)
	if err != nil {
		return "", err
	}

	mp, err := vmmdmount.MountExt4ReadOnly(ctx, srcPath)
	if err != nil {
		_ = os.Remove(srcPath)
		return "", err
	}
	if err := lease.Attach(mp, vmmdmount.MountKindParentExt4, storageKey, srcPath); err != nil {
		return "", errors.Join(err, cleanupUnregisteredParent(ctx, mp, srcPath))
	}
	m.log.Info("vmmd: parent mounted", "storage_key", storageKey, "mountpoint", mp)
	return mp, nil
}

// MaterializeParentExt4 mounts the parent artifact, copies its filesystem
// tree into the shared staging directory, and releases the temporary mount
// before returning. The explicit copy is required because imaged and vmmd
// run in separate service mount namespaces; returning a mountpoint alone does
// not make the mounted view visible to imaged.
func (m *Manager) MaterializeParentExt4(ctx context.Context, storageKey, targetDir string) (err error) {
	if m.parentMounts == nil {
		return vmmdmount.ErrNotFound
	}
	lease, err := m.parentMounts.ReserveMount(ctx)
	if err != nil {
		return err
	}
	defer releaseParentMount(ctx, lease, &err)
	mountpoint, err := m.mountParentExt4(ctx, storageKey, nil, lease)
	if err != nil {
		return err
	}
	return errors.Join(vmmdmount.MaterializeParentExt4(ctx, mountpoint, targetDir), ctx.Err())
}

// UmountParentExt4 (ADR-053) releases a parent mount MountParentExt4
// previously returned. Idempotent on unknown mountpoints — imaged's
// defer-after-error pattern is safe to call blindly. Returns the
// nil-equivalent (no error) on success AND on a never-issued
// mountpoint; surfaces a real umount error (e.g. EBUSY) verbatim.
func (m *Manager) UmountParentExt4(ctx context.Context, mountpoint string) error {
	if m.parentMounts == nil {
		return nil
	}
	_, err := m.parentMounts.Umount(ctx, mountpoint)
	return err
}

// MountOverlayParent (ADR-075 / DEPLOY-1) mounts an overlayfs
// with the loopback-mounted parent as lowerdir and the per-staging
// tmpfs dirs as upperdir+workdir. imaged's parent-ref stage
// (pkg/imaged/base_stage.go:mountOverlayFn) used to issue this
// syscall itself with AmbientCapabilities=cap_sys_admin — a
// silent violation of the CLAUDE.md "vmmd is the only root
// component" invariant. The syscall now lives here; imaged
// forwards via gRPC.
//
// The Mount call delegates to vmmdmount.MountOverlayParent
// which validates the path prefixes (lowerdir under /srv/fc/parent/,
// upper/work/merged under /dev/shm/faas-base-staging/). The
// Registry tracks the merged path so the 30-minute orphan sweep
// (SweepOrphans on the parentMounts registry) can clean up
// after imaged that crashed before its defer fired.
//
// On any error the function returns the underlying error so the
// gRPC handler can lift to a problem document; the staging dirs
// are NOT cleaned up here — imaged owns upper/work (it created
// them via MkdirBaseStaging + MkdirTemp) and a vmmd-side
// cleanup would race with imaged's own defer-after-error.
func (m *Manager) MountOverlayParent(ctx context.Context, lowerdir, upperdir, workdir, merged string) (err error) {
	if m.parentMounts == nil {
		return fmt.Errorf("vmmd: parent overlay mount: registry not wired")
	}
	lease, err := m.parentMounts.ReserveMount(ctx)
	if err != nil {
		return err
	}
	defer releaseParentMount(ctx, lease, &err)
	if err := vmmdmount.MountOverlayParent(ctx, lowerdir, upperdir, workdir, merged); err != nil {
		return err
	}
	if err := lease.Attach(merged, vmmdmount.MountKindOverlayParent, "", ""); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ApplicationStandardRuntimeCleanupTimeout)
		defer cancel()
		return errors.Join(err, vmmdmount.UmountOverlayParent(cleanupCtx, merged))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := lease.HandOff(); err != nil {
		return err
	}
	m.log.Info("vmmd: parent overlay mounted", "mountpoint", merged)
	return nil
}

// UmountOverlayParent (ADR-075 / DEPLOY-1) releases an overlay
// mount MountOverlayParent previously issued. Idempotent on
// unknown mountpoints so imaged's defer-after-error is safe.
// The merged dir is also rmdir'd by vmmdmount.UmountOverlayParent
// — the staging tree (upper+work) stays in place because imaged
// may want to reuse them on the next Mount attempt.
func (m *Manager) UmountOverlayParent(ctx context.Context, merged string) error {
	if m.parentMounts == nil {
		return nil
	}
	// Funnel through Registry.Umount (review B4). The Kind
	// dispatch in there issues UmountOverlayParent (not the
	// ext4 umount) so the overlay mount is torn down with the
	// right syscall. Lookup miss → Registry.Umount returns
	// (false, nil), which is the idempotent defer-after-error
	// shape imaged's caller depends on.
	if _, err := m.parentMounts.Umount(ctx, merged); err != nil {
		return err
	}
	m.log.Info("vmmd: parent overlay umounted", "mountpoint", merged)
	return nil
}

// parentSrcPrefix is the tempdir name pattern for the staged
// parent-ext4 bytes (StorageBackend.Get → tmp file → loopback
// source). Mirrored on vmmdmount.ParentMountPrefix by convention
// but kept distinct so the umount-sweep can find mounts and the
// rmdir-sweep can find src tmp's independently.
const parentSrcPrefix = "faas-parent-src-"

// streamToPath copies rc's bytes into the file at dstPath. Used by
// MountParentExt4 to materialise the staged parent ext4 from the
// StorageBackend reader into a tmp file the loopback mount can
// source. Caller is responsible for the dstPath lifetime.
func streamToPath(rc io.Reader, dstPath string) error {
	f, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open dst: %w", err)
	}
	defer func() { _ = f.Close() }()
	if _, err := io.Copy(f, rc); err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	return nil
}

// metricsImageScan forwards a per-severity finding count to the
// vmmd-side OpsMetrics (issue #299). Nil-safe so the boot-time scan
// check doesn't have to nil-check the metrics accessor on every
// (severity, count) iteration — same nil-safe shape as
// ColdBootMetrics.ObserveFallback at pkg/fcvm/metrics.go:136.
func (m *Manager) metricsImageScan(image, severity string, count int) {
	if m.imageScanMetrics == nil {
		return
	}
	m.imageScanMetrics.ObserveImageScanVuln(image, severity, count)
}

// HostIdentity returns the identity the Manager was constructed with
// (nil if SetHostIdentity was never called). Used by tests and by the
// daemon's start-up self-check.
func (m *Manager) HostIdentity() *agekey.Identity {
	if len(m.hostIdentities) == 0 {
		return nil
	}
	return m.hostIdentities[0]
}

// ErrNoHostKey is returned when a WakeRequest carries SealedEnvEntries
// but the Manager was not configured with a host identity. Surface this
// to schedd so the wake fails fast — never silently drop the ciphertext
// or accept-and-discard the plaintext.
var ErrNoHostKey = errors.New("fcvm: host identity not loaded")

// jsonMarshalEnvelope re-marshals the unsealed Envelope to canonical JSON.
// Lives in manager.go (not secretbox) because it's part of the staging
// step, not the seal/open API surface.
func jsonMarshalEnvelope(e secretbox.Envelope) ([]byte, error) {
	return json.Marshal(e)
}

// prepareWakeFiles resolves the two runtime environment files before the VMM
// starts. JailerVMM stages the returned bytes while Firecracker's config FIFO
// is still closed; keeping the preparation here preserves the Manager as the
// only secret-unseal boundary without allowing guest-init to race a late
// loopback write.
func (m *Manager) prepareWakeFiles(ctx context.Context, req WakeRequest) (secretsJSON, apiJSON []byte, err error) {
	var merged secretbox.Envelope
	if len(req.SealedEnvEntries) > 0 && req.ExportDir != "" && m.runtimeOpener != nil {
		if merged, err = m.openBuildSecrets(ctx, req.BuildID, req.SealedEnvEntries); err != nil {
			return nil, nil, err
		}
	} else if len(req.SealedEnvEntries) > 0 {
		merged, err = m.openSealedEnvEntries(ctx, req.AppID, req.SealedEnvEntries, req.AccountID)
		if err != nil {
			return nil, nil, err
		}
	}
	// ADR-20261026091500: a builder's Docker config rides in its
	// secrets.env, written after the build's own secrets.
	// ADR-20261110210000 slice 3j-3: with a build registry mirror the
	// builder gets only the mirror plan, and no password is opened here.
	if req.ExportDir != "" {
		if plan := m.buildMirrorPlan(req); len(plan) > 0 {
			config, err := buildMirrorConfig(plan)
			if err != nil {
				return nil, nil, err
			}
			if merged == nil {
				merged = secretbox.Envelope{}
			}
			merged[api.BuildRegistryMirrorsKey] = config
		} else if config, ok := m.buildRegistryAuth(req.BuildRegistryCredentials); ok {
			if merged == nil {
				merged = secretbox.Envelope{}
			}
			merged[api.BuildRegistryAuthKey] = config
		}
	}
	if merged != nil {
		secretsJSON, err = jsonMarshalEnvelope(merged)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal envelope: %w", err)
		}
	}

	if len(req.APIEnvEntries) > 0 {
		apiEnv := make(map[string]string, len(req.APIEnvEntries))
		for _, entry := range req.APIEnvEntries {
			apiEnv[entry.Key] = entry.Value
		}
		apiJSON, err = json.Marshal(apiEnv)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal api env: %w", err)
		}
	}
	return secretsJSON, apiJSON, nil
}

// openSealedEnvEntries opens a workload's selected ciphertext for accountID,
// the account the workload runs for. An envelope bound to another account
// (ADR-20261023173624) is refused before any of its values are used.
func (m *Manager) openSealedEnvEntries(ctx context.Context, appID string, entries []SealedEnvEntry, accountID string) (secretbox.Envelope, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	if m.runtimeOpener != nil {
		values, err := m.openRemote(ctx, appID, entries)
		if err != nil {
			return nil, fmt.Errorf("open sealed env: %w", err)
		}
		return secretbox.Envelope(values), nil
	}
	if len(m.hostIdentities) == 0 {
		return nil, ErrNoHostKey
	}
	if err := m.checkRuntimeSignatures(ctx, entries); err != nil {
		return nil, err
	}
	merged := secretbox.Envelope{}
	for _, entry := range entries {
		inner, err := m.openBoundEntry(entry, accountID)
		if err != nil {
			return nil, fmt.Errorf("open sealed env[%s]: %w", logsanitize.Field(entry.Key), err)
		}
		if entry.SourceKey != "" {
			value, valid := selectedSealedValue(entry, inner)
			if !valid {
				return nil, fmt.Errorf("sealed env[%s]: envelope does not match the selected source", logsanitize.Field(entry.Key))
			}
			merged[entry.Key] = value
			continue
		}
		for key, value := range inner {
			merged[key] = value
		}
	}
	return merged, nil
}

// UnsealRuntimeSecrets opens app-secret ciphertext for keys already selected
// by an authorization-aware caller. It does not perform authorization and
// requires each envelope to contain exactly its selected source key. Plaintext
// remains in caller memory only; callers must not log or persist it outside
// the guest's runtime projection. accountID is the account the workload runs
// for; an envelope bound to another account is refused. appID names the app
// the entries belong to, which a remote opener authorizes the node for.
func (m *Manager) UnsealRuntimeSecrets(ctx context.Context, appID string, entries []SealedEnvEntry, accountID string) (map[string]string, error) {
	if len(entries) == 0 {
		return map[string]string{}, nil
	}
	if m.runtimeOpener != nil {
		secrets, err := m.openRemote(ctx, appID, entries)
		if err != nil {
			return nil, fmt.Errorf("open runtime secrets: %w", err)
		}
		return secrets, nil
	}
	if len(m.hostIdentities) == 0 {
		return nil, ErrNoHostKey
	}
	if err := m.checkRuntimeSignatures(ctx, entries); err != nil {
		return nil, err
	}
	secrets := make(map[string]string, len(entries))
	for _, entry := range entries {
		inner, err := m.openBoundEntry(entry, accountID)
		if err != nil {
			return nil, fmt.Errorf("open runtime secret[%s]: %w", logsanitize.Field(entry.Key), err)
		}
		value, valid := selectedSealedValue(entry, inner)
		if !valid {
			return nil, fmt.Errorf("runtime secret[%s]: sealed value does not match its authorized key", logsanitize.Field(entry.Key))
		}
		if _, duplicate := secrets[entry.Key]; duplicate {
			return nil, fmt.Errorf("runtime secret[%s]: duplicate authorized key", logsanitize.Field(entry.Key))
		}
		secrets[entry.Key] = value
	}
	return secrets, nil
}

// openRemote checks the writer signatures here, then has the remote opener
// open the entries. Every entry must come back exactly once, under its key:
// a partial answer is refused rather than run with a missing secret.
func (m *Manager) openRemote(ctx context.Context, appID string, entries []SealedEnvEntry) (map[string]string, error) {
	if appID == "" {
		return nil, errors.New("remote secret open needs the app id")
	}
	return m.openRemoteWith(ctx, entries, func() (map[string]string, error) {
		return m.runtimeOpener.OpenAppSecrets(ctx, appID, entries)
	})
}

// openBuildSecrets opens a builder VM's build secrets through the remote
// opener, which authorizes this node by the build it runs.
func (m *Manager) openBuildSecrets(ctx context.Context, buildID string, entries []SealedEnvEntry) (secretbox.Envelope, error) {
	remote, ok := m.runtimeOpener.(BuildSecretOpener)
	if !ok {
		return nil, errors.New("open build secrets: the remote opener does not open build secrets")
	}
	if buildID == "" {
		return nil, errors.New("open build secrets: remote secret open needs the build id")
	}
	values, err := m.openRemoteWith(ctx, entries, func() (map[string]string, error) {
		return remote.OpenBuildSecrets(ctx, buildID, entries)
	})
	if err != nil {
		return nil, fmt.Errorf("open build secrets: %w", err)
	}
	return secretbox.Envelope(values), nil
}

func (m *Manager) openRemoteWith(ctx context.Context, entries []SealedEnvEntry, open func() (map[string]string, error)) (map[string]string, error) {
	if err := m.checkRuntimeSignatures(ctx, entries); err != nil {
		return nil, err
	}
	values, err := open()
	if err != nil {
		return nil, err
	}
	if got := len(values); got != len(entries) {
		clear(values)
		return nil, fmt.Errorf("remote opener returned %d values for %d entries", got, len(entries))
	}
	for _, entry := range entries {
		if _, ok := values[entry.Key]; !ok {
			clear(values)
			return nil, fmt.Errorf("remote opener returned no value for %s", logsanitize.Field(entry.Key))
		}
	}
	return values, nil
}

// openBoundEntry opens one entry and enforces its account binding. With
// RequireSecretBinding it also refuses an unbound envelope.
func (m *Manager) openBoundEntry(entry SealedEnvEntry, accountID string) (secretbox.Envelope, error) {
	inner, binding, err := secretbox.OpenMultiBound(m.hostIdentities, entry.Ciphertext)
	if err != nil {
		return nil, err
	}
	check := binding.Check
	if m.requireSecretBinding {
		check = binding.Require
	}
	if err := check(accountID); err != nil {
		clear(inner)
		return nil, err
	}
	return inner, nil
}

func selectedSealedValue(entry SealedEnvEntry, inner secretbox.Envelope) (string, bool) {
	source := entry.SourceKey
	if source == "" {
		source = entry.Key
	}
	value, exists := inner[source]
	return value, exists && len(inner) == 1 && api.ValidateEnvKey(source) == nil && api.ValidateEnvKey(entry.Key) == nil
}

// prepareSidecarEnvFiles opens direct-env and app-secret ciphertext persisted
// by apid and keeps plaintext only in the wake request until the concrete VMM
// writes it to that sidecar's workload-specific env file in the instance's
// writable main upper. It never modifies the shared sidecar image.
// SidecarEnvOpener opens one sidecar's direct env by reference
// (ADR-20261110210000 slice 3d): the remote opener reads the sealed values
// from the deployment itself. A RuntimeSecretOpener that also implements it
// opens sidecar env too.
type SidecarEnvOpener interface {
	OpenSidecarEnv(ctx context.Context, appID, deploymentID, sidecarName string) (map[string]string, error)
}

// openSidecarEnvRemote asks the remote opener for a sidecar's direct env and
// requires exactly the keys schedd delivered: a deployment that changed
// between them fails the wake instead of running with other values.
func (m *Manager) openSidecarEnvRemote(ctx context.Context, remote SidecarEnvOpener, req *WakeRequest, sidecar string, entries []SealedEnvEntry) (map[string]string, error) {
	if req.AppID == "" || req.DeploymentID == "" || sidecar == "" {
		return nil, errors.New("open sidecar env: remote open needs the app, deployment and sidecar")
	}
	values, err := remote.OpenSidecarEnv(ctx, req.AppID, req.DeploymentID, sidecar)
	if err != nil {
		return nil, fmt.Errorf("open sidecar env: %w", err)
	}
	if got := len(values); got != len(entries) {
		clear(values)
		return nil, fmt.Errorf("open sidecar env: remote opener returned %d values for %d entries", got, len(entries))
	}
	for _, entry := range entries {
		if _, ok := values[entry.Key]; !ok {
			clear(values)
			return nil, fmt.Errorf("open sidecar env: remote opener returned no value for %s", logsanitize.Field(entry.Key))
		}
	}
	return values, nil
}

func (m *Manager) prepareSidecarEnvFiles(ctx context.Context, req *WakeRequest) error {
	for i := range req.Sidecars {
		entries := req.Sidecars[i].SealedEnv
		secretEntries := req.Sidecars[i].SealedSecrets
		if len(entries) == 0 && len(secretEntries) == 0 && len(req.Sidecars[i].preparedEnvJSON) > 0 {
			// Qualification prepares these projections before registering its
			// guest receipt. Keep the exact prepared bytes and grants when Wake
			// reaches its ordinary preparation point.
			continue
		}
		req.Sidecars[i].GrantedEnvNames = req.Sidecars[i].GrantedEnvNames[:0]
		for _, entry := range secretEntries {
			req.Sidecars[i].GrantedEnvNames = append(req.Sidecars[i].GrantedEnvNames, entry.Key)
		}
		slices.Sort(req.Sidecars[i].GrantedEnvNames)
		if len(entries) == 0 && len(secretEntries) == 0 {
			continue
		}
		// With a runtime opener that opens sidecar env by reference, both the
		// direct env and the app secrets come from it; otherwise this node
		// opens them with its runtime identity.
		remote, byReference := m.runtimeOpener.(SidecarEnvOpener)
		byReference = byReference && m.runtimeOpener != nil
		if len(m.hostIdentities) == 0 && ((len(entries) > 0 && !byReference) || m.runtimeOpener == nil) {
			return ErrNoHostKey
		}
		merged := make(map[string]string)
		if len(entries) > 0 && byReference {
			values, err := m.openSidecarEnvRemote(ctx, remote, req, req.Sidecars[i].Name, entries)
			if err != nil {
				return err
			}
			merged = values
			entries = nil
		}
		for _, entry := range entries {
			namespace, plaintext, err := secretbox.OpenBytesMulti(m.hostIdentities, entry.Ciphertext)
			if err != nil {
				return fmt.Errorf("open sidecar env[%s]: %w", logsanitize.Field(entry.Key), err)
			}
			if namespace != "sidecar_env" {
				return fmt.Errorf("sidecar env[%s] has namespace %q, want sidecar_env", logsanitize.Field(entry.Key), namespace)
			}
			if _, duplicate := merged[entry.Key]; duplicate {
				return fmt.Errorf("sidecar env[%s]: duplicate authorized key", logsanitize.Field(entry.Key))
			}
			merged[entry.Key] = string(plaintext)
		}
		secrets, err := m.UnsealRuntimeSecrets(ctx, req.AppID, secretEntries, req.AccountID)
		if err != nil {
			return fmt.Errorf("open sidecar app secrets: %w", err)
		}
		for key, value := range secrets {
			if _, duplicate := merged[key]; duplicate {
				return fmt.Errorf("sidecar env[%s]: app secret duplicates a direct env key", logsanitize.Field(key))
			}
			merged[key] = value
		}
		blob, err := json.Marshal(merged)
		if err != nil {
			return fmt.Errorf("marshal sidecar env: %w", err)
		}
		req.Sidecars[i].preparedEnvJSON = blob
		// Do not carry ciphertext any farther than the Manager's unseal
		// boundary; the VMM only needs the per-instance plaintext bytes.
		req.Sidecars[i].SealedEnv = nil
		req.Sidecars[i].SealedSecrets = nil
	}
	return nil
}

// stageSecretsEnv delegates to the VMM's loopback-mount write. The Manager
// holds no mount logic of its own — the VMM owns the chroot root + instance
// layout (JailerVMM) or, in tests, a stub that writes the file directly.
func (m *Manager) stageSecretsEnv(instance string, jsonBlob []byte) error {
	return m.vmm.StageSecretsEnv(instance, jsonBlob)
}

// stageAPIEnv delegates to the VMM's loopback-mount write for the plaintext
// api_env channel (issue #395 / ADR-045). Same shape as stageSecretsEnv but
// writes /etc/faas/env.json instead of /etc/faas/secrets.env; guest-init
// reads both files and merges with precedence "secrets > api_env > manifest
// > os.environ". See VMM.StageAPIEnv for the file-write implementation.
func (m *Manager) stageAPIEnv(instance string, jsonBlob []byte) error {
	return m.vmm.StageAPIEnv(instance, jsonBlob)
}

func (m *Manager) preparesWakeStateBeforeBoot() bool {
	type preBootStatePreparer interface {
		preparesWakeStateBeforeBoot() bool
	}
	preparer, ok := m.vmm.(preBootStatePreparer)
	return ok && preparer.preparesWakeStateBeforeBoot()
}

// WakeRequest brings an app up for a request or cron (spec §6.1). If Snapshot is
// usable on the running Firecracker version it is restored (fast path); otherwise,
// or if restore fails, the instance cold boots from rootfs (ADR-005: cold boot
// always works). BaseKey/LayerKey are required for the cold path.
//
// Issue #96 / ADR-025 axis 2 (PR #116): BaseKey / LayerKey are the
// StorageBackend keys schedd sends on the wake wire (not host paths).
// vmmd resolves them via Storage.Get before staging the chroot. The
// local backend's Get maps the same keys to the same files the legacy
// *Path fields used, so single-box behaviour is preserved. Field
// names changed from *Path → *Key to match the new semantics.
type WakeRequest struct {
	// NodeID is supplied by the serving vmmd, never by a guest frame.
	NodeID         string
	dataRepairOnly bool
	// agentRunOnly is set only by WakeAgentRun (ADR-20261027090010 §6), on top of
	// ExecutionOnly; RunAgent accepts no other instance. agentRunRelay is
	// the run's relay principal, accepted only with agentRunOnly.
	agentRunOnly     bool
	agentRunRelay    *AgentRunRelay
	agentRunInputKey string
	// agentRunContextSrcKey and agentRunContextDepsKey are the run's context
	// images (ADR-20261027090019 §3), accepted only with agentRunOnly.
	agentRunContextSrcKey  string
	agentRunContextDepsKey string
	agentRunContextPkgKey  string
	// sandboxVolume is a persistent sandbox session's workspace volume
	// (ADR-20261122132055 §4), a host path WakeSandbox sets.
	sandboxVolume string
	// ReadVolumes are the volume versions an app reads
	// (ADR-20261228093500), in the order its first boot attached them: a
	// snapshot knows them by position.
	ReadVolumes []ReadVolume `json:",omitempty"`
	// sandboxNamedVolumes are a sandbox session's named volumes
	// (ADR-20261209094558 §2.4), which WakeSandbox sets, or an app's
	// ReadVolumes once they are on the node (acquireReadVolumes).
	sandboxNamedVolumes []SandboxNamedVolumeDrive
	// sandboxColdLayerKey is the drive1 a sandbox session's capture restore
	// cold boots on when the capture cannot restore (ADR-20261209094558
	// §1.4): the capture's own drive, so the disk outlives its memory.
	// WakeSandbox sets it for a session capture without a workspace volume.
	sandboxColdLayerKey string
	// sandboxLayerBytes is an ephemeral sandbox session's drive1 size, its
	// plan's workspace (WakeSandbox sets it), or an agent run's disk
	// (WakeAgentRun sets it), or a code run's (WakeExecution and
	// CaptureExecutionTemplate set it).
	sandboxLayerBytes int64
	// bootGrownLayer marks a code run, whose guest grows its filesystem only
	// at boot: a snapshot captured with a smaller drive1 cannot serve it.
	bootGrownLayer bool
	// sandboxTrackDirty marks a sandbox session restored from a snapshot,
	// its own capture or a warm one; its restore tracks dirty pages for
	// diff captures (ADR-20261122132055, ADR-20261124075005 amendment 6).
	sandboxTrackDirty bool
	// agentRunWaitPauseAfter is the run's model-wait pause delay, accepted
	// only with agentRunOnly (ADR-20261027090012).
	agentRunWaitPauseAfter time.Duration
	// sandboxID is set only by WakeSandbox (ADR-20261027090013), on top of
	// ExecutionOnly; it becomes Instance.SandboxID. sandboxNetwork gives
	// that VM a network: api.SandboxNetworkRegistries (§6: DNS-gated, TCP 443
	// only, through the registries-only resolver) or api.SandboxNetworkWeb
	// (ADR-20261112121456: DNS-gated, TCP 80 and 443, through the
	// public-names resolver). Empty is no network.
	sandboxID      string
	sandboxNetwork string
	// sandboxDocker marks a session running Docker: its lease gets the
	// Docker Hub cache's vsock port (ADR-20261207161113 §6).
	sandboxDocker bool
	// sandboxWarmCapture marks a warm snapshot capture's VM, which
	// launches in its plan's sub-slice, not the sandbox slice
	// (sandbox_slice.go).
	sandboxWarmCapture bool
	// sandboxEgressAllow and sandboxEgressDeny are a web-mode session's
	// domain policy (ADR-20261117091026 §3), set on the instance before it
	// boots so no name escapes it.
	sandboxEgressAllow []string
	sandboxEgressDeny  []string
	// sandboxTrafficLog starts the session's traffic log with the VM
	// (ADR-20261228185458 §2).
	sandboxTrafficLog bool
	// sandboxUpload is a web-mode session's upload count and limit, in its
	// namespace before it boots (ADR-20270101090000 §3).
	sandboxUpload *netns.SandboxUpload
	// sandboxEgressProxy is a web session's opened customer proxy URL,
	// registered with the agent egress gateway's proxy
	// (ADR-20261202083459 §1).
	sandboxEgressProxy string
	// sandboxBroker is a session's opened credential broker, registered
	// with the agent egress gateway's proxy (ADR-20261208174206 §6).
	sandboxBroker *agentproxy.BrokerSpec
	// sandboxDedicatedEgress is a session's dedicated egress address
	// (ADR-20261220090000 §5): it leaves from it through this node's agent
	// gateway, or does not boot.
	sandboxDedicatedEgress netip.Addr
	// sandboxManifest marks a session booted from an image: LayerKey is
	// a full-rootfs job image, and vmmd stages sandbox.json on its private
	// drive1 before boot (Lease.SandboxManifest). It holds that file.
	sandboxManifest string
	// agentRunManifest likewise marks an agent run that boots an image of its
	// own (Lease.AgentRunManifest).
	agentRunManifest string
	// sandboxDockerBoot is Lease.SandboxDockerBoot.
	sandboxDockerBoot string
	// sandboxEgressTrustBoot is Lease.SandboxEgressTrustBoot.
	sandboxEgressTrustBoot string
	// sandboxPrivateBoot is Lease.SandboxPrivateBoot.
	sandboxPrivateBoot string
	RehearsalRunID     string // exact durable containment run; ordinary legacy callers may omit it
	// EnvironmentBranchContained asks for the contained branch profile
	// (ADR-20261031193635). It can only add containment: vmmd reads the
	// deployment's policy either way, and refuses a mismatch.
	EnvironmentBranchContained bool
	// environmentBranch is set by applyEnvironmentBranchEgress for a
	// contained branch wake.
	environmentBranch *environmentBranchContainment
	// privateNetworkExcluded is set by applyEnvironmentBranchEgress for a
	// branch that stays off its app's private networks.
	privateNetworkExcluded bool
	Instance               string
	// Set only by WakeAdmitted after validating and consuming its grant.
	admission *runtimeadmission.Binding
	// Complete approved source identities; only WakeAdmitted accepts them.
	ArtifactSources              []runtimeadmission.ArtifactSource         `json:"artifact_sources,omitempty"`
	SnapshotRestore              *runtimeadmission.SnapshotRestoreEvidence `json:"snapshot_restore,omitempty"`
	functionMigrationDestination *runtimeadmission.FunctionMigrationDestinationGrant
	// executionCPUBoost is set only by WakeExecution; it becomes
	// Lease.executionCPUBoost.
	executionCPUBoost bool
	// ExecutionOnly is an internal vmmd/schedd fence for the disposable
	// one-shot path. Ordinary app wakes leave it false and can never be used by
	// ExecuteExecution. It is not accepted from the public app wake proto.
	ExecutionOnly         bool
	executionTemplateOnly bool
	// Runs broker metadata is host-only and is accepted only from
	// WakeExecution. Ordinary app wake paths leave these fields empty.
	ExecutionLeaseToken             string   `json:"-"`
	ExecutionOutboundIntegrationIDs []string `json:"-"`
	// AppTaskOnly is the internal lifecycle fence set only by WakeAppTask.
	// The guest receives scoped app runtime files and normal networking, but
	// skips HTTP readiness, characterization, and background app monitors.
	AppTaskOnly  bool
	AppID        string // apps.id UUID; PR-B UpdateEgressAllowlist walks live by AppID
	DeploymentID string // deployments.id UUID; PR-B AC #1 stamps onto Instance so the vsock DGRAM sidecar-init-failed path can flip the deploy row (issue #463 / ADR-069)
	// AccountID is the apps row's owning account id (issue #301,
	// ADR-044). Threads onto the wire so vmmd can label the
	// vmmd_cpu_throttle_seconds_total{account_id, app_id} counter
	// and the throttle top-N admission primitive (topAppSet, cap
	// 100). Empty = "anonymous" admission (matches the
	// requestTotal overflow policy where missing account_id maps
	// to "other" via pkg/wire/metrics.go's overflow label set).
	AccountID     string
	BaseKey       string // StorageBackend key for drive0 shared ro base rootfs for the app's runtime
	LayerKey      string // StorageBackend key for drive1 per-app layer
	VcpuCount     int
	MemSizeMiB    int
	CPUMillicores int
	EgressMbit    int       // per-plan tc cap (pkg/api/limits.EgressMbit); 0 = no cap
	Snapshot      *Snapshot // nil => cold boot
	// RequestConcurrency is the instance's HTTP admission limit
	// (ADR-20261101215228); 0 keeps the plan's concurrency_per_vm.
	RequestConcurrency int
	// KeepPaused restores a snapshot into the warm pool without resuming the
	// guest. It is intentionally valid only with Snapshot; cold boots cannot
	// produce a paused pool entry.
	KeepPaused bool
	// QuietPauseAfter (ADR-1151) pauses the instance's vCPUs after this long
	// without a forwarded request, stream or tail task in flight, and resumes
	// it on the next one. Zero keeps it running between requests. The
	// Manager ignores it for instances that cannot be paused safely; see
	// quietPauseAfterFor.
	QuietPauseAfter time.Duration
	// IdleLadderEligible (ADR-20261107122928) marks a request-serving
	// workload the pause tiers may pause, whatever its declared pause.
	// vmmd's idle_ladder observe mode measures it; see idleLadderEligibleFor.
	IdleLadderEligible bool
	// IdleLadderGuardedPause (ADR-20261107122928 §6) lets vmmd quiet-pause a
	// request-serving app that declared no pause, behind the idle ladder's
	// activity guard, when idle_ladder_apps is on; see
	// idleLadderGuardedPauseFor.
	IdleLadderGuardedPause bool
	// Plan is the apps row's owning plan tier (issue #301, ADR-044).
	// Drives the parent-cgroup path (ParentCgroupFor) and the
	// --cgroup cpu.weight=N jailer argv, plus the per-instance
	// cpu.max direct file write. Required — Manager.Wake validates
	// the row against api.Plan.Valid() and returns an error on
	// empty/unknown plans so a missing wire field doesn't
	// silently land a VM under the wrong slice.
	Plan api.Plan
	// ExportDir, if non-empty, marks this instance as a builder VM (M6).
	// vmmd's Manager.DestroyWithExport waits for exit, captures the exit code,
	// and copies build artifacts (build-done.json + /build/out/*) into this host
	// directory. App VMs leave it empty.
	ExportDir string
	// BuildTimeoutSec is the guest build wall-clock budget for a builder VM.
	// It must match the timeout written by builderd into the build manifest;
	// vmmd uses it to retain the corresponding export/teardown headroom.
	BuildTimeoutSec int
	// BorrowedBuilder runs a builder VM in faas-borrowed.slice on a
	// borrowed builder slot (ADR-20261118154632). Ignored for app VMs.
	BorrowedBuilder bool
	// BuildRegistryCredentials are the sealed registry credentials of the
	// app a builder VM builds (ADR-20261026091500). prepareWakeFiles opens
	// them into the builder's secrets.env as a Docker config. Ignored for
	// every VM that is not a builder.
	BuildRegistryCredentials []BuildRegistryCredential
	// BuildID is the build a builder VM runs (ADR-20261110210000 slice
	// 3j-3). With a build registry mirror set (SetBuildRegistryMirror), the
	// builder pulls BuildRegistryCredentials' registries through the mirror
	// by this id and is given no password. Empty from an older builderd.
	BuildID string
	// BuildKitSeedDrive is a builder VM's writable drive2: builderd's copy of
	// the node's BuildKit seed, beside drive1 (ADR-20261030122204). Empty for
	// a two-drive builder and for every VM that is not a builder.
	BuildKitSeedDrive string
	// CacheExportManifest is a deferred dependency cache export run's
	// build.json (ADR-20261029171525 amendment 2). The run boots on the
	// drive its build left; before boot vmmd stages this manifest and a
	// fresh entropy seed there and removes the build's build-done.json, in
	// the guest disk sandbox. Empty for every other VM.
	CacheExportManifest []byte
	// Port (issue #460 / ADR-053, PR-C) is the per-deployment runtime
	// port the customer's app binds inside the guest. 0 = legacy 8080
	// (netns.AppPort default). The host's published and readiness port
	// stays fixed on 8080; the per-netns DNAT maps it to this target and
	// vmmd's forwarder dials the same target. Stamped onto the
	// live Instance so vmmdgrpc forwarder callers can resolve
	// LiveFor(instance).Port without a second request lookup.
	Port int
	// HealthcheckPath is the HTTP readiness path. Empty path and
	// HealthcheckGRPC=false preserve legacy TCP readiness. Both HTTP and
	// gRPC probe targets stay on :8080 — ADR-009 + portnorm re-expose the
	// customer bind there. The path is stamped on Instance for readers
	// that resolve it without a second request lookup.
	HealthcheckPath string
	// ProbeHost (ADR-20261119140000) is the Host header readiness and prime
	// GETs send; empty sends the instance address (legacy).
	ProbeHost string
	// HealthcheckGRPC selects standard gRPC health.v1 Check readiness. An
	// empty service checks overall server health.
	HealthcheckGRPC        bool
	HealthcheckGRPCService string
	// ImageHealthcheckRequired requires a fresh guest command check before readiness (ADR-683).
	ImageHealthcheckRequired bool
	// RoutedPortRawTCP marks TCP readiness on a port the app declares as a
	// public raw TCP listener (ADR-20261027090000). It gets no plan-default
	// HTTP liveness probe (ADR-079 amendment 1).
	RoutedPortRawTCP bool
	// StartupDeadlineS is the per-app readiness budget. 0 preserves the
	// vmmd default for legacy callers.
	StartupDeadlineS int
	// DisableStartupCPUBoost opts out of the bounded startup CPU allowance.
	DisableStartupCPUBoost bool
	// CPUWeight is the instance's cgroup cpu.weight (ADR-20261109172421);
	// 0 gives an app instance its memory's weight (wakeLeaseCPU). The json
	// tag keeps the checkpoint wake commitment of a request without it
	// unchanged.
	CPUWeight int `json:",omitempty"`
	// CPUUncapped runs the instance with cpu.max = max and no startup boost
	// while CPUMillicores is the app default; an app's 250 or 500 millicore
	// choice stays a cap, also after a live CPU policy update
	// (ADR-20261109172421). vmmd runs every app instance this way whatever
	// the field says (wakeLeaseCPU, step 6.3); it stays on the wire for
	// schedd N-1.
	CPUUncapped bool `json:",omitempty"`
	// ExecutionMode is the declared lifecycle mode used to constrain the
	// cold-boot characterization result. Empty preserves legacy inference.
	ExecutionMode string
	// WorkerPushDelivery marks a worker-mode app with a push queue binding.
	// Push deliveries reach it over private HTTP, so a bound server at
	// startup is that delivery listener, not an execution-mode conflict.
	WorkerPushDelivery bool
	// LivenessProbe (issue #554 / ADR-078) is the per-deployment
	// override JSON (api.DeploymentLivenessProbe). The engine resolves
	// this from deployments.override_liveness_probe at Wake time and
	// threads it into vmmd via this field. Empty = "use plan defaults";
	// a malformed value is logged Warn by startLivenessLoop and the
	// plan defaults are used (fail-soft, matching the HealthcheckPath
	// pattern at engine.go:3360).
	LivenessProbe json.RawMessage
	// ReadinessProbe is the optional continuous primary-app traffic probe,
	// independent from the startup healthcheck and liveness restart policy.
	ReadinessProbe json.RawMessage
	// Runtime (issue #470 / PR #470-FU-B) is the runtime id
	// ("node22", "python312", etc.) the app was woken for. Stored
	// on the live Instance so the framework-ready receipt handler
	// can stamp the per-instance `framework_ready_at` time and
	// observe the vmmd_guest_framework_warmup_seconds histogram
	// under the right `runner` label. Comes from app.Runtime at
	// Wake time (the engine calls WakeWithRequest after resolving
	// the app). Empty = pre-PR-B legacy wake — the framework-ready
	// receipt path tolerates empty (label collapsed to "unknown" on
	// the histogram instead of returning an error).
	Runtime string
	// SealedEnvEntries are the per-key ciphertext rows from `app_secrets`
	// the caller wants loaded into the guest's env (spec §11/G2). Each entry is
	// sealed independently by apid via pkg/secretbox.SealOne against the host
	// X25519 recipient; vmmd unseals each, merges into an envelope, and writes
	// /etc/faas/secrets.env on drive1. Empty slice = no file written.
	//
	// Per-key (rather than one combined envelope) because that's how apid
	// already persists them — the wire stays narrow and unseal work scales with
	// the per-app quota (≤100 keys at Scale), not with arbitrary blob lengths.
	//
	// The plaintext is held ONLY in memory by the manager at this point — the
	// Manager is the unseal-and-forget boundary. It is never logged, never
	// persisted, never returned to any caller.
	SealedEnvEntries []SealedEnvEntry
	// APIEnvEntries are the per-key plaintext rows from `app_envs` the
	// caller wants loaded into the guest's env (issue #395 / ADR-045).
	// Unlike SealedEnvEntries, the values are NOT sealed — env vars are
	// non-sensitive runtime config by contract (the issue's plaintext
	// rationale + ADR-045 §Decision). vmmd merges the entries into a
	// single JSON map and writes /etc/faas/env.json on drive1; guest-init
	// reads it and merges into the process env with precedence
	// "secrets > api_env > manifest_env > os.environ". Empty slice = no
	// env.json file written (manifest env still flows in via
	// /etc/faas/app.json, the legacy path).
	APIEnvEntries []APIEnvEntry
	// preparedSecretsEnvJSON and preparedAPIEnvJSON are internal-only
	// handoff fields. Wake fills them before calling bringUp so a concrete
	// JailerVMM can stage both files before releasing Firecracker's config
	// FIFO. They are deliberately unexported and never cross the gRPC wire.
	preparedSecretsEnvJSON []byte
	preparedAPIEnvJSON     []byte
	// qualificationRestoreReceipt is a native qualification restore's fresh
	// guest receipt control. It is sent with the resume hook, never staged.
	// The restore consumes the waiter's receipt before its private guest
	// channels close.
	qualificationRestoreReceipt       qualificationRestoreReceiptControl
	qualificationRestoreReceiptWaiter *qualificationConfigReceiptWaiter
	// EgressAllowlist (ADR-031, tier-2 of the network roadmap): per-app
	// outbound IPv4/v6 allowlist. Each entry is a CIDR string (e.g.
	// "1.2.3.0/24"); empty slice = current behaviour (no allowlist rule
	// emitted, every non-deny destination is reachable). When non-empty,
	// the per-netns forward chain gains a destination accept rule after
	// lateral-movement denies. For IPv4 it excludes TCP port 25 so
	// allowlisted destinations can use submission ports 465/587 while
	// port 25 remains universally blocked. Plan-gated upstream — Free
	// never get here; Hobby ≤ 8; Pro ≤ 16; Scale ≤ 64. The
	// caller (apid) is responsible for size + per-plan gating.
	EgressAllowlist []string
	// EgressPorts (ADR-361) are the app's declared extra TCP egress ports
	// on top of api.TenantEgressBasePorts. Forbidden ports are dropped
	// again when the policy is applied.
	EgressPorts []uint16
	// EgressRevision is the apps.egress_allowlist_revision that
	// EgressAllowlist/EgressPorts were read at. wake uses the cached app
	// policy (UpdateAppEgressPolicy) unless this revision is newer than it;
	// 0 = unknown (older scheduler), the cache wins.
	EgressRevision int64
	// PrivateNetworkCIDRs contains provider-verified VPC destinations. Empty
	// means the attachment is pending/error (or not configured); vmmd keeps the
	// default RFC1918 deny in that case. Ready CIDRs are validated again here
	// before they reach the netns route and nft renderers.
	PrivateNetworkCIDRs []string
	// PrivateNetworkAllowedCIDRs is an optional fail-closed security-group
	// style policy. Empty preserves the legacy allow-all private network.
	PrivateNetworkAllowedCIDRs []string
	// PrivateNetworkFirewallRules is the optional network-level protocol/port
	// allowlist. Empty preserves CIDR-only behavior.
	PrivateNetworkFirewallRules []api.PrivateNetworkFirewallRule
	// PrivateNetworkID and PrivateNetworkAddress are present only for a
	// Gregale-owned, ready attachment. vmmd derives the stable gpn-* bridge
	// from account+network identity and programs the allocated member address
	// on the workload's private side-link.
	PrivateNetworkID      string
	PrivateNetworkAddress string
	// Quarantine (ADR-732) wakes a production fork: the netns renders the
	// quarantine base chains, and wake drops every connectivity input
	// (allowlist, private network, static egress IP, operator bundle) so
	// no other path can add reachability.
	Quarantine bool
	// IdentityReload (ADR-20261031193635) restores an environment branch
	// from its parent's credential-free capture: the resume hook asks the
	// guest to reload the branch's identity and requires the digest it was
	// served back. Meaningful only for a snapshot restore.
	IdentityReload bool
	// StaticEgressIP (ADR-119) is the customer-supplied IPv4
	// (BYOIP, Scale-only) the host MASQUERADE-sibling rule
	// rewrites tenant source traffic to. Empty string = no
	// static pin (default behaviour preserved). When
	// non-empty, the per-netns renderer emits a sibling
	// `oifname <VethPeer> ip saddr 10.0.0.2 snat to
	// <StaticEgressIP>` rule AFTER the default MASQUERADE so
	// the customer's IP wins the SNAT decision. v4-only in
	// v1; the DB family=4 CHECK
	// (apps_static_egress_ip_family_check) prevents IPv6
	// from reaching here. Plan-gated upstream
	// (Free/Hobby/Pro never get here; Scale only). The
	// caller (apid) is responsible for shape + per-plan
	// gating.
	StaticEgressIP string
	// Sidecars (issue #463 / ADR-069 / PR-B) is the per-workload
	// workloads slice carried on the wake wire. schedd resolves
	// the deployment's jsonb sidecars envelope into one
	// WorkloadSpec per sidecar (the main workload is implicit —
	// Workloads[0] in BringUp builds it from WakeRequest.LayerKey
	// + the plan's RAM). vmmd turns each entry into one FC Drive +
	// one nested cgroup scope. Empty slice = legacy single-
	// workload path (pre-PR-B callers). Additive per ADR-016.
	Sidecars []WorkloadSpec
	// MainDependsOn carries the deployment's primary workload startup gates.
	// It is copied into the main entry in the guest workload roster.
	MainDependsOn        []api.WorkloadDependency
	StaticEgressExcluded bool
}

// ExecutionWakeRequest is the payload-free machine envelope for a disposable
// one-shot execution. Source and input are intentionally absent: the
// scheduler sends them only after this fresh, networkless VM has crossed the
// restore/cold-boot fence.
type ExecutionWakeRequest struct {
	Instance      string
	AccountID     string
	Plan          api.Plan
	Runtime       string
	KernelKey     string
	BaseKey       string
	LayerKey      string
	Snapshot      *Snapshot
	VcpuCount     int
	MemSizeMiB    int
	CPUMillicores int
	// LeaseToken and OutboundIntegrationIDs are trusted host-side broker
	// metadata. They are never serialized into the guest request or manifest.
	LeaseToken             string   `json:"-"`
	OutboundIntegrationIDs []string `json:"-"`
	// EgressAllow holds the domain names an allowlist Run may reach
	// (ADR-20261224160000). Empty boots the guest without a network.
	EgressAllow []string
	// StartupCPUBoost gives a Run below one CPU one full CPU while it starts
	// and shortly after (ADR-171 amendment 14).
	StartupCPUBoost bool
	// EphemeralDiskMB is the Run's admitted writable disk (ADR-171 amendment
	// 15); 0 keeps the runtime layer's own size.
	EphemeralDiskMB int
}

// WakeExecution restores or cold-boots one dedicated execution guest,
// networkless unless the request names hosts it may reach. It shares the allocator, cgroup, vsock, and teardown machinery with
// ordinary wakes, but cannot reuse an app wake because ExecutionOnly is set at
// this boundary; without names the network setup phase is skipped entirely.
func (m *Manager) WakeExecution(ctx context.Context, req ExecutionWakeRequest) (*Instance, error) {
	if m == nil || m.vmm == nil {
		return nil, errors.New("fcvm: execution wake is not configured")
	}
	if req.Instance == "" || req.AccountID == "" || !req.Plan.Valid() || !api.ExecutionRuntime(req.Runtime).Valid() {
		return nil, errors.New("fcvm: invalid execution wake envelope")
	}
	if req.KernelKey == "" || req.BaseKey == "" || req.LayerKey == "" ||
		req.VcpuCount <= 0 || req.MemSizeMiB <= 0 || req.CPUMillicores <= 0 {
		return nil, errors.New("fcvm: incomplete execution wake machine shape")
	}
	// Firecracker cannot add or drop a network device on restore, and a Run
	// without names must never get a guest that has one.
	if req.Snapshot != nil && req.Snapshot.Networkless == (len(req.EgressAllow) > 0) {
		return nil, errors.New("fcvm: the execution snapshot's network device does not match the execution's network")
	}
	network := ""
	if len(req.EgressAllow) > 0 {
		if err := checkExecutionEgress(req); err != nil {
			return nil, err
		}
		network = api.SandboxNetworkWeb
	}
	defer m.runDisks.reserve(req.Instance, api.ExecutionDriveBytes(req.EphemeralDiskMB))()
	inst, err := m.Wake(ctx, WakeRequest{
		Instance: req.Instance, ExecutionOnly: true, AccountID: req.AccountID,
		sandboxNetwork: network, sandboxEgressAllow: req.EgressAllow,
		ExecutionLeaseToken: req.LeaseToken, ExecutionOutboundIntegrationIDs: req.OutboundIntegrationIDs,
		BaseKey: req.BaseKey, LayerKey: req.LayerKey, VcpuCount: req.VcpuCount,
		MemSizeMiB: req.MemSizeMiB, CPUMillicores: req.CPUMillicores,
		Snapshot: req.Snapshot, Plan: req.Plan, Runtime: req.Runtime,
		executionCPUBoost: req.StartupCPUBoost,
		sandboxLayerBytes: api.ExecutionDriveBytes(req.EphemeralDiskMB), bootGrownLayer: true,
	})
	if err != nil {
		return nil, err
	}
	return m.confirmExecutionNetwork(ctx, req, inst)
}

// AppTaskWakeRequest carries the ordinary app wake envelope resolved for the
// task's pinned deployment. Command data is deliberately absent; it crosses
// the guest boundary later through ExecuteAppTask, after the scheduler has
// committed its durable running fence.
type AppTaskWakeRequest struct {
	WakeRequest
}

// WakeAppTask cold-boots one deployment-attached, networked task guest. App
// snapshots cannot be repurposed for this mode because their captured PID 1
// has already selected the ordinary app branch; the platform-owned marker
// must be present before a fresh guest-init starts.
func (m *Manager) WakeAppTask(ctx context.Context, req AppTaskWakeRequest) (*Instance, error) {
	wake := req.WakeRequest
	if m == nil || m.vmm == nil {
		return nil, errors.New("fcvm: app task wake is not configured")
	}
	if wake.Instance == "" || wake.AccountID == "" || wake.AppID == "" || wake.DeploymentID == "" ||
		!wake.Plan.Valid() || wake.BaseKey == "" || wake.LayerKey == "" ||
		wake.VcpuCount <= 0 || wake.MemSizeMiB <= 0 || wake.CPUMillicores <= 0 {
		return nil, errors.New("fcvm: incomplete app task wake envelope")
	}
	if wake.ExecutionOnly || wake.AppTaskOnly || wake.Snapshot != nil || wake.KeepPaused || wake.ExportDir != "" {
		return nil, errors.New("fcvm: app task wake requires a fresh dedicated app VM")
	}
	wake.AppTaskOnly = true
	// Formation sidecars are long-lived app companions, not part of a one-off
	// command dyno. The task receives the pinned main image and its scoped
	// environment without starting or staging deployment sidecars.
	wake.Sidecars = nil
	wake.MainDependsOn = nil
	return m.Wake(ctx, wake)
}

// WakeNetworkReady describes the network namespace that has been prepared for
// a wake. The callback runs after network policy is installed and before
// Firecracker restore or cold boot begins, which lets host-side helpers start
// in parallel without weakening guest readiness or isolation gates.
type WakeNetworkReady struct {
	Instance     string
	Netns        string
	PublicTarget *netns.PublicForwardTarget
	// JailUID is the lease's jail uid. vmmd derives the instance bridge's
	// unprivileged uid from it before the instance is live.
	JailUID int
}

// WakeNetworkReadyHook must return promptly. Manager invokes it synchronously
// at the network/restore boundary so callers can publish asynchronous work in
// a deterministic order.
type WakeNetworkReadyHook func(WakeNetworkReady)

// SealedEnvEntry is one (key, ciphertext) pair as stored in app_secrets. The
// key is the env-var name; the ciphertext is sealed under the host age
// recipient by apid. vmmd merges all entries into the single envelope file.
//
// ADR-092 PR-A DELIBERATELY does NOT add a `Scope string` field
// here. Each wake call goes through schedd's loadSealedEnvFor,
// which scopes the read to dep.Scope at the seam
// (pkg/sched/engine.go::loadSealedEnvFor at engine.go:4046 calls
// ListAppSecretsInScope). The result is that this struct holds
// AT MOST ONE scope's rows on every wake — there is no merge
// demux logic at vmmd level. Adding Scope here speculatively
// would (a) be a vestigial field reviewers rightly flag and
// (b) push the per-scope demux into a layer that has no semantic
// access to scope semantics. A future ADR that introduces an
// "overlay" wire shape (analogous to the env.json overlay from
// ADR-090 D4 deferred) would revisit this decision and widen
// the struct + the vmmd merge loop together.
type SealedEnvEntry struct {
	Key        string
	Ciphertext []byte
	// SourceKey binds an alias to the single source in its sealed envelope.
	// Empty retains the legacy envelope merge contract.
	SourceKey string
	// Scope is the app_secrets scope of the row this value comes from
	// (ADR-20261110210000 slice 3d-4). Set, a remote opener opens the app's
	// own row (app, Scope, SourceKey) by reference and ignores Ciphertext.
	// Empty for values that are not the app's app_secrets rows.
	Scope string
}

// APIEnvEntry is one (key, value) plaintext pair as stored in app_envs
// (issue #395 / ADR-045). The value is sent over the wire as a UTF-8
// string — every layer of the pipeline (apid JSON decode, Postgres
// TEXT column, env.json encoding/json marshal) is UTF-8-bound, so a
// `bytes` field would have hidden silent Unicode replacement during
// the on-disk JSON marshal. vmmd merges all entries into a single
// JSON map written to /etc/faas/env.json on drive1; guest-init
// reads it and merges into the process env with precedence below
// sealed secrets.
type APIEnvEntry struct {
	Key   string
	Value string
}

// ColdBootRequest is the deploy-pipeline prime path: a first boot with no
// snapshot yet (spec §9.6).
//
// Issue #96 / ADR-025 axis 2 (PR #116): BaseKey / LayerKey are the
// StorageBackend keys schedd sends on the wake wire (not host paths).
// Same semantics as WakeRequest.
type ColdBootRequest struct {
	AppID          string
	RehearsalRunID string
	Instance       string
	// AccountID is the apps row's owning account id (issue #301,
	// ADR-044). Forwarded to WakeRequest.AccountID — see
	// WakeRequest for the contract.
	AccountID     string
	BaseKey       string
	LayerKey      string
	VcpuCount     int
	MemSizeMiB    int
	CPUMillicores int
	EgressMbit    int // per-plan tc cap; 0 = no cap (legacy / disabled)
	// Plan is the apps row's owning plan tier (issue #301, ADR-044).
	// Forwarded to WakeRequest.Plan — see WakeRequest for the contract.
	Plan api.Plan
	// ExportDir is non-empty for builder VMs. See WakeRequest.
	ExportDir string
	// SealedEnvEntries is forwarded to WakeRequest for staging onto drive1
	// (spec §11/G2). Empty slice = no secrets file written.
	SealedEnvEntries []SealedEnvEntry
	// APIEnvEntries is forwarded to WakeRequest for staging onto drive1
	// (issue #395 / ADR-045). Empty slice = no env.json file written.
	APIEnvEntries []APIEnvEntry
	// EgressAllowlist (ADR-031) — same shape as WakeRequest.
	EgressAllowlist []string
	// EgressPorts (ADR-361) — same shape as WakeRequest.
	EgressPorts []uint16
	// EgressRevision — same meaning as WakeRequest.EgressRevision.
	EgressRevision int64
	// PrivateNetworkCIDRs mirrors WakeRequest.PrivateNetworkCIDRs for callers
	// that invoke ColdBoot directly instead of using the scheduler wire.
	PrivateNetworkCIDRs         []string
	PrivateNetworkID            string
	PrivateNetworkAddress       string
	PrivateNetworkAllowedCIDRs  []string
	PrivateNetworkFirewallRules []api.PrivateNetworkFirewallRule
	// Quarantine (ADR-732) — same as WakeRequest. A fork whose capture is
	// unusable cold-boots; it must stay quarantined.
	Quarantine bool
	// Port (issue #460 / ADR-053, PR-C) — the per-deployment override
	// port forwarded verbatim to WakeRequest.Port. Production wiring
	// uses WakeRequest directly via the vmmdgrpc adapters
	// (pkg/vmmdgrpc/proto.go), so this field is currently exercised
	// only by unit tests (TestColdBootSuccessStampsInstancePort). Kept
	// for symmetry so the cold-boot public surface stays a complete
	// mirror of WakeRequest — a future caller that wants to invoke
	// ColdBoot without going through WakeRequest shouldn't have to
	// drop a field. Removing the field would silently break the
	// port-stamping test.
	Port int
	// HealthcheckPath (issue #460 / ADR-053, ADR-057 / PR-D) — the
	// per-deployment override readiness probe path forwarded verbatim
	// to WakeRequest.HealthcheckPath. Production wiring uses
	// WakeRequest directly via the vmmdgrpc adapters
	// (pkg/vmmdgrpc/proto.go), so this field is currently exercised
	// only by unit tests. Kept for symmetry so the cold-boot public
	// surface stays a complete mirror of WakeRequest — a future caller
	// that wants to invoke ColdBoot without going through WakeRequest
	// shouldn't have to drop a field.
	HealthcheckPath string
	// HealthcheckGRPC selects standard gRPC health.v1 Check readiness. An
	// empty service checks overall server health.
	HealthcheckGRPC        bool
	HealthcheckGRPCService string
	// ImageHealthcheckRequired requires a fresh guest command check before readiness (ADR-683).
	ImageHealthcheckRequired bool
	// StartupDeadlineS is the per-app readiness budget forwarded to
	// WakeRequest. 0 preserves the vmmd default for legacy callers.
	StartupDeadlineS int
	// DisableStartupCPUBoost is forwarded to WakeRequest.
	DisableStartupCPUBoost bool
	// CPUWeight and CPUUncapped are forwarded to WakeRequest
	// (ADR-20261109172421).
	CPUWeight   int
	CPUUncapped bool
	// ExecutionMode is forwarded to WakeRequest. Empty preserves legacy
	// characterization inference for direct callers predating ADR-137.
	ExecutionMode string
	// Runtime (issue #470 / PR #470-FU-B) — the runtime id forwarded
	// verbatim to WakeRequest.Runtime. Mirrors the WakeRequest
	// field's contract: empty = legacy wake (the framework-ready
	// receipt path tolerates empty and falls back to the "unknown"
	// histogram label).
	Runtime string
	// Sidecars (issue #463 / ADR-069 / PR-B) is the per-workload
	// sidecar wire forwarded to WakeRequest.Sidecars. Empty =
	// legacy single-workload path. See WakeRequest.Sidecars for
	// the contract. Same symmetry rationale as Port /
	// HealthcheckPath / EgressAllowlist above.
	Sidecars []WorkloadSpec
	// MainDependsOn is forwarded to the primary workload in the guest roster.
	MainDependsOn []api.WorkloadDependency
	// DeploymentID (issue #463 / ADR-069 / PR-B AC #1) is the
	// deployments.id UUID forwarded verbatim to WakeRequest.DeploymentID.
	// Mirrors the WakeRequest field's contract: empty = legacy
	// single-workload wake that doesn't carry a deployment_id on
	// the wire, and the sidecar-init-failed dispatch skips the
	// deploy-row flip on "". Same symmetry rationale as Port /
	// HealthcheckPath above.
	DeploymentID         string
	StaticEgressExcluded bool
}

// ColdBoot boots an instance from rootfs with no snapshot. It is Wake with a nil
// snapshot.
func (m *Manager) ColdBoot(ctx context.Context, req ColdBootRequest) (*Instance, error) {
	return m.Wake(ctx, WakeRequest{
		AppID: req.AppID, RehearsalRunID: req.RehearsalRunID,
		Instance: req.Instance, AccountID: req.AccountID,
		BaseKey: req.BaseKey, LayerKey: req.LayerKey,
		VcpuCount: req.VcpuCount, MemSizeMiB: req.MemSizeMiB, CPUMillicores: req.CPUMillicores,
		EgressMbit: req.EgressMbit, Snapshot: nil,
		ExportDir: req.ExportDir, SealedEnvEntries: req.SealedEnvEntries,
		APIEnvEntries:               req.APIEnvEntries,
		EgressAllowlist:             req.EgressAllowlist,
		EgressPorts:                 req.EgressPorts,
		EgressRevision:              req.EgressRevision,
		PrivateNetworkCIDRs:         req.PrivateNetworkCIDRs,
		PrivateNetworkAllowedCIDRs:  req.PrivateNetworkAllowedCIDRs,
		PrivateNetworkFirewallRules: req.PrivateNetworkFirewallRules,
		Quarantine:                  req.Quarantine,
		PrivateNetworkID:            req.PrivateNetworkID,
		PrivateNetworkAddress:       req.PrivateNetworkAddress,
		StaticEgressExcluded:        req.StaticEgressExcluded,
		Plan:                        req.Plan,
		Port:                        req.Port,
		// ADR-057 / PR-D: forward the per-deployment override
		// readiness probe path so Wake stamps it onto the live
		// Instance. Empty = legacy TCP-accept on :8080.
		HealthcheckPath:          req.HealthcheckPath,
		HealthcheckGRPC:          req.HealthcheckGRPC,
		HealthcheckGRPCService:   req.HealthcheckGRPCService,
		ImageHealthcheckRequired: req.ImageHealthcheckRequired,
		StartupDeadlineS:         req.StartupDeadlineS,
		DisableStartupCPUBoost:   req.DisableStartupCPUBoost,
		CPUWeight:                req.CPUWeight,
		CPUUncapped:              req.CPUUncapped,
		ExecutionMode:            req.ExecutionMode,
		// PR #470-FU-B: forward the runtime id so the framework-ready
		// receipt handler can label the warmup histogram. See
		// WakeRequest.Runtime for the contract.
		Runtime: req.Runtime,
		// Issue #463 / ADR-069 / PR-B: forward the per-workload
		// sidecar wire so Wake threads each entry into the
		// per-workload drive + cgroup + manifest stage. Empty
		// = legacy single-workload path.
		Sidecars:      req.Sidecars,
		MainDependsOn: req.MainDependsOn,
		// Issue #463 / ADR-069 / PR-B AC #1: forward the
		// deployment_id so Wake stamps it onto the live Instance
		// and the vsock DGRAM sidecar-init-failed dispatch can
		// flip the deployments row back to status='failed'.
		// Empty = legacy wake, dispatch no-ops.
		DeploymentID: req.DeploymentID,
	})
}

// jobKernelKey resolves the kernel a job VM boots. schedd names the
// version-only key storagekey.Kernel(fcVersion); this node may boot a
// content-addressed key instead (ADR-20261112030000 amendment 1), and a job
// must boot the same kernel as the node's app VMs, so that alias maps to the
// node's own key. Any other key (a test fixture, an operator pin) is kept.
func (m *Manager) jobKernelKey(requested string) string {
	if requested != "" && m.paths.Kernel != "" && m.fcVersion != "" &&
		requested == storagekey.Kernel(m.fcVersion) {
		return m.paths.Kernel
	}
	return requested
}

// BootJob (issue #1184 Workstream A / ADR-099) is the
// job-task sibling of ColdBoot. Allocates a slot, plumbs the
// netns, runs the vmmd-side cold-boot path (BootColdBootForJob +
// manifest staging), and returns the live Instance.
//
// Job VMs don't bind :8080 (no healthcheck), so Ready is stamped
// when Boot returns (SkipReady=true). schedd's Engine.WakeJob
// treats the returned Instance as the cue to JobTaskMarkClaimed
// and emit job.task.dispatched.
//
// Distinct from Wake: there's no snapshot-restore path for jobs
// (jobs are always cold-boot — a 350ms wake budget is meaningless
// for a 300s task). Distinct from ColdBoot: no LayerKey, no
// healthcheck, no characterize report, single command instead of
// a long-lived listener.
//
// DestroyWait is what the engine passes for the per-task cap + 90s
// grace; pass EffectiveDestroyWait(req.TaskTimeoutSec) at the call
// site.
func (m *Manager) BootJob(ctx context.Context, req JobBootRequest) (_ *Instance, err error) {
	if m.vmm == nil {
		return nil, fmt.Errorf("manager: BootJob: nil vmm")
	}
	// Unseal only inside vmmd. The scheduler-to-vmmd envelope carries
	// ciphertext; plaintext exists only long enough to stage the private
	// per-task secrets.env file before Firecracker starts.
	var secretsEnvJSON []byte
	if len(req.SealedEnvEntries) > 0 {
		secretsEnvJSON, _, err = m.prepareWakeFiles(ctx, WakeRequest{AppID: req.SecretsAppID, SealedEnvEntries: req.SealedEnvEntries, AccountID: req.AccountID})
		if err != nil {
			return nil, fmt.Errorf("manager: BootJob %s: prepare sealed env: %w", req.Instance, err)
		}
	}
	qualification, qualificationOnly := ctx.Value(nativeQualificationContextKey{}).(nativeQualificationRecord)
	if qualificationOnly && (qualification.Execution.InstanceID != req.Instance || qualification.Execution.NodeID != req.NodeID ||
		qualification.Execution.RAMMB != req.MemSizeMiB || qualification.Execution.Artifact.RootfsKey != req.ImageRef) {
		return nil, fmt.Errorf("manager: BootJob %s: qualification frame differs from job payload", req.Instance)
	}
	if m.nativeVMM() != nil && !req.Plan.Valid() {
		return nil, fmt.Errorf("boot job %s: invalid plan %q", req.Instance, req.Plan)
	}
	bootCtx, flight, err := m.beginInstanceBoot(ctx, req.Instance)
	if err != nil {
		return nil, err
	}
	var computeLease *localComputeLease
	defer func() {
		m.finishInstanceFlight(req.Instance, flight)
		m.finishFinancialComputeBoot(bootCtx, req.Instance, computeLease, err != nil)
	}()
	if err = bootCtx.Err(); err != nil {
		return nil, fmt.Errorf("manager: BootJob %s: cancelled before lease: %w", req.Instance, err)
	}
	// Before the lease and the network, as an app's are. The copy goes only
	// after the VM that had it open.
	defer func() {
		if err != nil {
			m.releaseJobVolumes(req)
		}
	}()
	volumes, err := m.acquireJobVolumes(bootCtx, req)
	if err != nil {
		return nil, fmt.Errorf("manager: BootJob %s: %w", req.Instance, err)
	}
	if !qualificationOnly && m.computeAuthority != nil {
		r := financial.ComputeRequest{AccountID: req.AccountID, JobRunID: req.RunID, JobTaskIndex: req.TaskIndex,
			InstanceID: req.Instance, NodeID: m.computeNode, Incarnation: m.computeIncarnation,
			AttemptID: financial.ComputeJobAttemptID(req.RunID, req.TaskIndex, req.LeaseToken),
			Fenced:    req.LeaseToken != "", BillableMB: api.BillableRAMMBWithSidecars(req.MemSizeMiB, nil)}
		computeLease, err = m.beginComputeRequest(bootCtx, r, flight)
		if err != nil {
			return nil, err
		}
	}
	lease, err := m.alloc.Acquire(req.Instance)
	if err != nil {
		return nil, fmt.Errorf("manager: BootJob %s: acquire lease: %w", req.Instance, err)
	}
	// Stamp the Plan (issue #301, ADR-044) so the downstream
	// Boot / Kill path computes the per-plan parent cgroup +
	// cpu.weight. Set BEFORE the netns build so a rejected wake
	// cleans up via the same defer that releases the slot.
	lease.Plan = req.Plan
	lease.IsBuilder = false
	m.stampCgroupParent(&lease)

	// Stamp the per-instance memory cap (CLAUDE.md §11
	// 'memory.max = plan + 8 MB'). Without this, l.MemoryMaxMiB
	// is zero → JailerSpec.MemoryMaxBytes=0 → vmm.go:2099
	// closure returns 0 → config.go:542 skips the --cgroup
	// memory.max arg entirely → the guest has no host memory
	// fence and can OOM-kill the box. CR-2 / code-review #2.
	// Mirrors manager.go:2581 in the Wake path.
	lease.MemoryMaxMiB = req.MemSizeMiB
	// A job's share of a busy host follows its memory, as an app
	// instance's does; its cpu.max stays one core (ADR-20261109172421).
	if req.MemSizeMiB > 0 {
		lease.CPUWeight = api.SizeCPUWeight(req.MemSizeMiB)
	}

	// Match the wake path's defer-and-unwind pattern: any error
	// after Acquire must release the slot AND tear down the netns.
	defer func() {
		if err != nil {
			// Drain whatever partial state we accumulated so a
			// rejected job boot doesn't leak a netns / cgroup.
			err = errors.Join(err, m.cleanup(context.WithoutCancel(ctx), lease, netns.NewConfig(
				lease.Instance, lease.Netns, lease.VethHost, lease.VethPeer, lease.HostIP,
			), nil))
		}
	}()

	// Plan validation (issue #301 / ADR-043). An empty / unknown
	// plan would land the VM under the wrong cgroup sub-slice
	// (or under none at all) and silently disable per-plan
	// cpu.weight + cpu.max enforcement. Mirror Wake's gate so a
	// job VM is rejected the same way.
	if !req.Plan.Valid() {
		return nil, fmt.Errorf("boot job %s: invalid plan %q (issue #301 / ADR-043)", req.Instance, req.Plan)
	}
	if err := m.prepareNativeLease(bootCtx, lease); err != nil {
		return nil, fmt.Errorf("manager: prepare native job ownership: %w", err)
	}
	if err = m.journalLease(lease); err != nil {
		return nil, err
	}

	// Plumb the netns (tap0, 10.0.0.2/30, NAT, jailer cgroup).
	// Same shape as Wake's netns setup — every VM gets one
	// (ADR-009, identical inner network world).
	nc := netns.NewConfig(lease.Instance, lease.Netns, lease.VethHost, lease.VethPeer, lease.HostIP)
	nc.PublicForwarding = m.nativeVMM() != nil
	computeLease.applyFinancialEgress(&nc)
	nc.TapUID = lease.UID
	// Job VMs run tenant code with the same network policy as app
	// instances: the plan's bandwidth cap, the conntrack cap and the
	// ADR-361 egress policy. Without the policy the always-declared
	// egress_ports set stays empty and fails closed, so a job could open
	// no outbound TCP at all.
	if lim, ok := api.LimitsFor(req.Plan); ok {
		nc.EgressMbit = lim.EgressMbit
	}
	nc.ConntrackCap = m.conntrackCap
	applyTenantEgressPolicy(&nc, req.Plan, nil)
	if qualificationOnly {
		// Qualification runs only through the node-local qualification proxy
		// and pinned DNS. It must never inherit customer tenant egress policy.
		nc = isolateQualificationJobNetwork(nc)
	}
	if err = m.setupNetwork(bootCtx, nc); err != nil {
		return nil, fmt.Errorf("manager: BootJob %s: network setup: %w", req.Instance, err)
	}
	publicTarget, err := m.capturePublicForwardTarget(bootCtx, nc)
	if err != nil {
		return nil, err
	}
	if err = bootCtx.Err(); err != nil {
		return nil, fmt.Errorf("manager: BootJob %s: cancelled before VMM boot: %w", req.Instance, err)
	}

	// Fire the cold-boot through the VMM. The vmm owns the
	// StorageBackend key materialisation + /etc/faas/job.json
	// manifest write; the manager just brokers the lease + netns
	// and stamps the live record.
	spec := JobColdBootSpec{
		KernelKey:      m.jobKernelKey(req.KernelKey),
		BaseKey:        req.BaseKey,
		ImageRef:       req.ImageRef,
		Command:        req.Command,
		Env:            req.Env,
		SecretsEnvJSON: secretsEnvJSON,
		VcpuCount:      req.VcpuCount,
		MemSizeMiB:     req.MemSizeMiB,
		Tap:            "tap0",
		TaskTimeoutSec: req.TaskTimeoutSec,
		// Prod hunt r87: the job's egress is DNS-gated like an app's,
		// so it needs the node resolver the app path stages.
		ServiceDiscoveryIP: jobServiceDiscoveryIP(nc, qualificationOnly),
		StartHeld:          req.StartHeld,
		LeaseToken:         req.LeaseToken,
		AccountID:          req.AccountID,
		RunID:              req.RunID,
		TaskIndex:          req.TaskIndex,
		Interactive:        req.Interactive,
		ImageProcess:       req.ImageProcess,
		ProcessUser:        req.ProcessUser,
		ProcessWorkdir:     req.ProcessWorkdir,
		Volumes:            volumes,
	}
	if err = m.vmm.BootColdBootForJob(bootCtx, lease, spec); err != nil {
		return nil, fmt.Errorf("manager: BootJob %s: vmm boot: %w", req.Instance, err)
	}

	// Stamp the live Instance. No readiness gating — the
	// supervisor exits as soon as the command exits, so the
	// "ready" window is from bootNoWait return to the job-exit
	// stream arrival. Mirrors the Wake path's struct literal at
	// vmm.go:3003.
	inst := &Instance{
		publicForwardTarget: publicTarget,
		Lease:               lease,
		Net:                 nc,
		Method:              WakeColdBoot, // jobs are always cold-boot
		adoptionVCPUs:       req.VcpuCount,
		adoptionMemSizeMiB:  req.MemSizeMiB,
		IsJob:               true,
		JobInteractive:      req.Interactive != nil,
		JobStartGateEnabled: req.StartHeld,
		QualificationOnly:   qualificationOnly,
		AppID:               qualification.Execution.AppID,
		DeploymentID:        qualification.Execution.DeploymentID,
		AccountID:           req.AccountID,
		Plan:                req.Plan,
		Port:                0,  // no listener port
		HealthcheckPath:     "", // no readiness probe
	}
	if err = m.stampNativeInstanceGeneration(inst); err != nil {
		return nil, fmt.Errorf("manager: BootJob %s: original launch identity: %w", req.Instance, err)
	}
	m.mu.Lock()
	if flight.cancelled || bootCtx.Err() != nil || m.instanceStops[req.Instance] != nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("manager: BootJob %s: cancelled before publication: %w", req.Instance, context.Canceled)
	}
	if qualificationOnly {
		m.qualificationInstances[req.Instance] = inst
	} else {
		m.live[req.Instance] = inst
		m.cidToID[GuestVsockCID(lease.Slot)] = req.Instance
	}
	m.mu.Unlock()
	if !qualificationOnly {
		m.markAdoptionDirty(req.Instance) // A job has no readiness: record it now.
	}
	// MarkInstanceFrameworkReady isn't called here — the
	// supervisor doesn't emit a framework-ready receipt. The
	// job exit frame is the only receipt.
	return inst, nil
}

// WaitJobExit (issue #1184 Workstream A / ADR-099) is the
// Manager-level thin wrapper around VMM.WaitJobExit. The Engine's
// HandleJobExit call site needs to block on the per-instance vsock
// STREAM until either the envelope arrives or the deadline elapses.
//
// On deadline elapse the engine treats the task as crashed and
// lets the stuck-task reaper take over (M6). On error return the
// caller logs at WARN and continues — the engine never wedges on
// a single failed wait.
//
// Pass deadline = EffectiveDestroyWait(req.TaskTimeoutSec) so the
// per-task wall-clock cap fits the listener window.
func (m *Manager) WaitJobExit(ctx context.Context, instance string, deadline time.Duration) (JobExitPayload, error) {
	if m.vmm == nil {
		return JobExitPayload{}, fmt.Errorf("manager: WaitJobExit: nil vmm")
	}
	m.mu.Lock()
	var recorded *JobExitPayload
	if inst := m.live[instance]; inst != nil && inst.jobExit != nil {
		v := *inst.jobExit
		recorded = &v
	}
	m.mu.Unlock()
	if recorded != nil {
		// Recorded by this vmmd's receiver or, for an adopted job, by the
		// predecessor's: the call is a retry after the first was cut short.
		return *recorded, nil
	}
	lease := Lease{Instance: instance, Slot: -1} // WaitJobExit ignores slot
	return m.vmm.WaitJobExit(ctx, lease, deadline)
}

// ReleaseJobStart opens the guest start gate only for a live Job whose cold
// boot explicitly requested a held start. The guest treats duplicate release
// frames as success, so a lost RPC acknowledgement is safe to retry.
func (m *Manager) ReleaseJobStart(ctx context.Context, instance string) error {
	if m == nil || instance == "" {
		return fmt.Errorf("manager: ReleaseJobStart: invalid manager or instance")
	}
	m.mu.Lock()
	inst := m.live[instance]
	if inst == nil {
		inst = m.qualificationInstances[instance]
	}
	if inst == nil {
		m.mu.Unlock()
		return fmt.Errorf("manager: ReleaseJobStart %s: not live", instance)
	}
	if !inst.IsJob || !inst.JobStartGateEnabled {
		m.mu.Unlock()
		return fmt.Errorf("manager: ReleaseJobStart %s: job start gate is not enabled", instance)
	}
	lease := inst.Lease
	m.mu.Unlock()
	releaser, ok := m.vmm.(interface {
		ReleaseJobStart(context.Context, Lease) error
	})
	if !ok {
		return fmt.Errorf("manager: ReleaseJobStart %s: VMM does not support held jobs", instance)
	}
	if err := releaser.ReleaseJobStart(ctx, lease); err != nil {
		return fmt.Errorf("manager: ReleaseJobStart %s: %w", instance, err)
	}
	return nil
}

// JobBootRequest is the Manager.BootJob payload. Mirrors JobVmmSpec
// in pkg/sched/jobs.go (the schedd-side wire) plus the Manager-side
// fields every Wake needs (Instance, NodeID, Plan).
//
// Kept separate from JobVmmSpec so schedd → vmmdgrpc → Manager
// translation is mechanical: pkg/vmmdgrpc/proto.go's JobColdBoot
// handler unpacks the proto, copies fields into JobBootRequest,
// and calls Manager.BootJob. The split also lets the Manager-side
// type add Manager-specific fields (Plan, NodeID) without
// re-exposing them to schedd.
type JobBootRequest struct {
	Instance  string
	AccountID string
	NodeID    string
	Plan      api.Plan
	RunID     string
	TaskIndex int
	ImageRef  string
	KernelKey string
	BaseKey   string
	Command   []string
	Env       map[string]string
	// SealedEnvEntries are selected ciphertext rows. They are opened only by
	// vmmd and are never copied into job/run records or the guest manifest.
	SealedEnvEntries []SealedEnvEntry
	// SecretsAppID is the app SealedEnvEntries belong to, which a remote
	// opener authorizes the node for.
	SecretsAppID   string
	VcpuCount      int
	MemSizeMiB     int
	TaskTimeoutSec int
	StartHeld      bool
	LeaseToken     string
	// Interactive holds the command until one client attaches (ADR-1330).
	Interactive *JobInteractive
	// ImageProcess, ProcessUser and ProcessWorkdir select the image's process
	// configuration and its overrides (ADR-1790).
	ImageProcess   bool
	ProcessUser    string
	ProcessWorkdir string
	// Volumes are the job's named volumes, in the order it attaches them
	// (ADR-20261228093500 §4).
	Volumes []JobVolume
}

// Wake prefers snapshot restore with cold-boot fallback. Failed attempts unwind;
// an unconfirmed process retirement keeps its reservation for a later stop.
func (m *Manager) Wake(ctx context.Context, req WakeRequest) (_ *Instance, err error) {
	return m.wake(ctx, req, nil)
}

// WakeWithNetworkReady is Wake with a host-side callback at the point where
// the isolated network namespace is usable. vmmd uses this optional seam to
// start its per-instance stream bridge while Firecracker restores the guest.
func (m *Manager) WakeWithNetworkReady(ctx context.Context, req WakeRequest, hook WakeNetworkReadyHook) (_ *Instance, err error) {
	return m.wake(ctx, req, hook)
}

func (m *Manager) wake(ctx context.Context, req WakeRequest, networkReady WakeNetworkReadyHook) (_ *Instance, err error) {
	coldStartupStarted := time.Now()
	m.mu.Lock()
	destination := m.functionMigrationDestinations[req.Instance]
	blockedDestination := destination != nil && !destination.published && (req.functionMigrationDestination == nil || !destination.grant.Equal(*req.functionMigrationDestination))
	m.mu.Unlock()
	if blockedDestination {
		return nil, runtimeadmission.ErrReplay
	}
	if err := m.applyRehearsalNetwork(ctx, &req); err != nil {
		return nil, err
	}
	if err := m.applyEnvironmentBranchEgress(ctx, &req); err != nil {
		return nil, err
	}
	qualificationOnly := false
	if permit, authorized := ctx.Value(nativeQualificationContextKey{}).(nativeQualificationRecord); authorized {
		if req.RehearsalRunID != "" {
			return nil, errors.New("rehearsal containment does not support qualification execution")
		}
		if permit.Execution.InstanceID != req.Instance {
			return nil, fmt.Errorf("wake %s: qualification execution identity differs", req.Instance)
		}
		req, err = isolateQualificationWakeRequest(req)
		if err != nil {
			return nil, err
		}
		qualificationOnly = true
	}
	req = quarantineWakeRequest(req)
	if m.nativeVMM() != nil && !req.Plan.Valid() {
		return nil, fmt.Errorf("wake %s: invalid plan %q", req.Instance, req.Plan)
	}
	if req.CPUWeight < 0 || req.CPUWeight > MaxCPUWeight {
		return nil, fmt.Errorf("wake %s: invalid cpu_weight %d (ADR-20261109172421)", req.Instance, req.CPUWeight)
	}
	ctx, flight, err := m.beginInstanceBoot(ctx, req.Instance)
	if err != nil {
		return nil, err
	}
	// Registered before all effect/cleanup defers, so stop joins the complete
	// unwind and cannot acknowledge absence before resources are released.
	var computeLease *localComputeLease
	defer func() {
		m.finishInstanceFlight(req.Instance, flight)
		m.finishFinancialComputeBoot(ctx, req.Instance, computeLease, err != nil)
	}()
	recorder, err := m.startRehearsalRecorder(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil && recorder != nil {
			m.stopRehearsalRecorder(req.Instance)
		}
	}()

	if req.admission == nil && (len(req.ArtifactSources) != 0 || req.SnapshotRestore != nil) {
		return nil, runtimeadmission.ErrInvalid
	}
	// Before the policy lock, the lease and the network: a download holds
	// up nothing but this wake.
	defer func() {
		if err != nil {
			m.volumeReads.Release(req.Instance)
		}
	}()
	if err := m.acquireReadVolumes(ctx, &req); err != nil {
		return nil, err
	}
	// Admitted wakes hold the same gate in their wrapper through native
	// receipt publication. Reacquiring it could deadlock behind a writer.
	if req.admission == nil {
		unlockPolicy, err := m.lockAppEgressPolicyForWake(ctx, req.AppID)
		if err != nil {
			return nil, err
		}
		defer unlockPolicy()
	}
	// Keep the accepted projection stable until publication. A wake prepared
	// before a live update must receive the node's newest complete projection.
	m.mu.Lock()
	if req.admission != nil {
		if err := m.checkAdmittedEgressLocked(req); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	} else if policy, ok := m.appEgressPolicies[req.AppID]; ok && !wakeEgressNewerThanCache(req, policy) {
		if err := validateAppEgressPolicyPlan(req.Plan, policy); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		req.EgressAllowlist = egressPrefixStrings(policy.allowlist)
		req.EgressPorts = append([]uint16{}, policy.ports...)
	} else if ok && len(req.EgressPorts) > req.Plan.EgressExtraPortsMax() {
		// The newer request replaces a cached policy that was plan-checked;
		// hold it to the same bound.
		m.mu.Unlock()
		return nil, fmt.Errorf("fcvm: app egress policy exceeds live workload plan")
	}
	m.mu.Unlock()

	if req.ExecutionOnly {
		integrationIDs, normalizeErr := api.NormalizeExecutionIntegrationIDs(req.ExecutionOutboundIntegrationIDs)
		if normalizeErr != nil {
			return nil, fmt.Errorf("wake %s: invalid execution outbound integration grants", req.Instance)
		}
		if len(integrationIDs) > 0 {
			leaseID, parseErr := uuid.Parse(req.ExecutionLeaseToken)
			if parseErr != nil {
				return nil, fmt.Errorf("wake %s: execution outbound grants require a valid lease fence", req.Instance)
			}
			req.ExecutionLeaseToken = leaseID.String()
		} else if req.ExecutionLeaseToken != "" {
			return nil, fmt.Errorf("wake %s: execution lease fence requires outbound integration grants", req.Instance)
		}
		req.ExecutionOutboundIntegrationIDs = integrationIDs
	} else if req.ExecutionLeaseToken != "" || len(req.ExecutionOutboundIntegrationIDs) != 0 {
		return nil, fmt.Errorf("wake %s: execution broker metadata requires execution-only mode", req.Instance)
	}
	if err := validateMainWorkloadDependencyTargets(req.MainDependsOn, req.Sidecars); err != nil {
		return nil, fmt.Errorf("wake %s: primary workload dependencies: %w", req.Instance, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("wake %s: cancelled before lease: %w", req.Instance, err)
	}
	if err := m.checkWakeAdmission(ctx, req); err != nil {
		return nil, fmt.Errorf("wake %s: %w", req.Instance, err)
	}
	computeLease, err = m.beginFinancialCompute(ctx, req, flight)
	if err != nil {
		return nil, err
	}
	fields, _ := wire.FromContext(ctx)
	wakeID := fields.WakeID
	fields.AppID = req.AppID
	if req.NodeID != "" {
		fields.NodeID = req.NodeID
	}
	ctx = wire.WithContext(ctx, fields)
	// Phase timing (see wakePhases). Reported on EVERY failure and on
	// successes slower than SlowWakeLogThreshold. The named `err`
	// return is what lets this defer distinguish the two.
	phases := newWakePhases()
	// ADR-225: start warming the snapshot's recorded working set before the
	// lease, network and restore gate so the reads overlap that work.
	var restorePrefetchBytes int64
	if req.Snapshot != nil {
		if p, ok := m.vmm.(restorePrefetcher); ok {
			restorePrefetchBytes = p.PrefetchRestore(req.Snapshot.StorageKey)
		}
	}
	defer func() {
		switch {
		case err != nil:
			m.log.Warn("fcvm: wake failed; phase breakdown",
				append([]any{"wake_id", wakeID, "instance", req.Instance, "err", err}, phases.attrs()...)...)
		case time.Since(phases.start) >= SlowWakeLogThreshold:
			m.log.Warn("fcvm: slow wake; phase breakdown",
				append([]any{"wake_id", wakeID, "instance", req.Instance,
					"threshold_ms", SlowWakeLogThreshold.Milliseconds()}, phases.attrs()...)...)
		}
	}()

	lease, preparedNetwork, err := m.acquireWakeNetwork(ctx, req, computeLease.egressFunded()) //nolint:contextcheck // Failed cache claims use bounded daemon-owned cleanup, independent of a canceled Wake RPC.
	if err != nil {
		return nil, wakeNotStarted(fmt.Errorf("wake %s: acquire lease: %w", req.Instance, err))
	}
	phases.mark("lease_acquire")
	// Stamp the Plan onto the Lease (issue #301, ADR-044) so the
	// downstream vmm.Boot/Restore/Kill/Destroy path can compute the
	// per-plan parent cgroup + cpu.weight without a separate map
	// lookup. Set BEFORE the validation loop so a rejected wake
	// cleans up via the same defer that releases the slot — the
	// Plan is allocator-side state and must follow the lease's
	// lifetime.
	lease.Plan = req.Plan
	lease.AccountID = req.AccountID
	if req.sandboxID != "" {
		lease.sandboxCLI = newSandboxCLIIdentity(req.sandboxID)
		lease.sandboxDocker = req.sandboxDocker && !req.networkless()
	}
	lease.agentRun = req.agentRunOnly && req.agentRunRelay != nil
	lease.Networkless = req.networkless()
	lease.AgentSized = req.sandboxNetwork != ""
	lease.SandboxManifest = req.sandboxManifest
	lease.AgentRunManifest = req.agentRunManifest
	lease.SandboxDockerBoot = req.sandboxDockerBoot
	lease.SandboxEgressTrustBoot = req.sandboxEgressTrustBoot
	lease.SandboxPrivateBoot = req.sandboxPrivateBoot
	lease.Quarantine = req.Quarantine && !req.ExecutionOnly
	if req.IdentityReload && !req.ExecutionOnly {
		lease.restoreIdentity = newRestoreIdentityExpectation()
	}
	lease.IsBuilder = req.ExportDir != ""
	if lease.IsBuilder {
		lease.cacheExportManifest = string(req.CacheExportManifest)
	}
	lease.buildMirrors = m.leaseBuildMirrors(req)
	m.stampCgroupParent(&lease)
	if parent := m.sandboxCgroupParent(req); parent != "" && !lease.IsBuilder {
		lease.cgroupParent = parent
	}
	if lease.IsBuilder && req.BorrowedBuilder {
		lease.cgroupParent = BorrowedBuilderCgroupParent
	}
	lease.BuildTimeoutSec = req.BuildTimeoutSec
	if lease.IsBuilder && lease.BuildTimeoutSec <= 0 {
		lease.BuildTimeoutSec = api.BuildTimeoutSeconds
	}
	lease.MemoryMaxMiB = wakeGuestMemoryMiB(req)
	lease.CPUMillicores = req.CPUMillicores
	lease.DisableStartupCPUBoost = req.DisableStartupCPUBoost
	lease.executionCPUBoost = req.executionCPUBoost
	lease.CPUWeight, lease.CPUUncapped = wakeLeaseCPU(req, lease.IsBuilder)
	lease.AppPort = req.Port
	m.mu.Lock()
	if m.waking == nil {
		m.waking = make(map[string]wakingInstance)
	}
	m.waking[req.Instance] = wakingInstance{deploymentID: req.DeploymentID, appID: req.AppID, accountID: req.AccountID,
		contained: req.RehearsalRunID != "", branchContained: req.environmentBranch != nil, qualification: qualificationOnly, restoreIdentity: lease.restoreIdentity}
	m.mu.Unlock()
	lease = m.beginProcessAttempt(lease)
	m.beginFunctionExecutionBoot(lease, req)
	// Any failure from this point — Plan validation, wire-side
	// allowlist checks, bringUp, cgroup write — must fully clean up.
	// Registering the cleanup BEFORE the validation loop is
	// load-bearing: the lease is acquired, so fail-closed early-return
	// paths otherwise leak the slot. The Plan validator sits BEFORE
	// bringUp so a wire call with an empty/unknown plan never boots
	// the VM under the legacy 2-level cgroup path (issue #301 /
	// ADR-043, PR #390 review finding #1).
	defer func() {
		if err != nil {
			cleanupNet := netns.NewConfig(lease.Instance, lease.Netns, lease.VethHost, lease.VethPeer, lease.HostIP)
			if req.PrivateNetworkID != "" && req.PrivateNetworkAddress != "" {
				cleanupNet.PrivateVethHost, cleanupNet.PrivateVethPeer = privateVethNames(lease.Slot)
				cleanupNet.PrivateNetworkID = req.PrivateNetworkID
				cleanupNet.PrivateNetworkAppID = req.AppID
				cleanupNet.PrivateNetworkAccountID = req.AccountID
			}
			if req.networkless() {
				cleanupNet = netns.Config{Instance: lease.Instance}
			}
			err = errors.Join(err, m.cleanup(context.WithoutCancel(ctx), lease, cleanupNet, nil))
		}
	}()
	if err := m.prepareNativeLease(ctx, lease); err != nil {
		return nil, fmt.Errorf("manager: prepare native wake ownership: %w", err)
	}
	nc := netns.NewConfig(lease.Instance, lease.Netns, lease.VethHost, lease.VethPeer, lease.HostIP)
	nc.PublicForwarding = m.nativeVMM() != nil
	if qualificationOnly {
		nc.QualificationOnly = true
		if err := validateQualificationHostBridge(nc.HostBridgeIP); err != nil {
			return nil, err
		}
	}
	if req.networkless() {
		// Keep the allocator-derived identity on Instance for diagnostics, but
		// never pass a tenant network plan to setup/teardown or host policy.
		nc = netns.Config{Instance: lease.Instance}
	}
	computeLease.applyFinancialEgress(&nc)
	nc.TapUID = lease.UID
	nc.EgressMbit = req.EgressMbit
	nc.GuestAppPort = req.Port
	// ADR-732: set before anything compares or renders nc, so a prepared
	// non-quarantined namespace is never reused for a fork.
	nc.Quarantine = req.Quarantine && !req.ExecutionOnly
	if req.PrivateNetworkID != "" && req.PrivateNetworkAddress != "" && !req.ExecutionOnly {
		if req.AccountID == "" {
			return nil, fmt.Errorf("wake %s: private network: account_id is required for Gregale fabric attachment", req.Instance)
		}
		if perr := api.ValidatePrivateNetworkIdentifier(req.PrivateNetworkID); perr != nil {
			return nil, fmt.Errorf("wake %s: private network: invalid network_id %q: %w", req.Instance, req.PrivateNetworkID, perr)
		}
		nc.PrivateNetworkBridge = privatenetwork.BridgeName(req.AccountID, req.PrivateNetworkID)
		nc.PrivateVethHost, nc.PrivateVethPeer = privateVethNames(lease.Slot)
	}
	// Plan validation (issue #301 / ADR-043). An empty / unknown plan
	// would land the VM under the wrong cgroup sub-slice (or under
	// none at all) and silently disable per-plan cpu.weight + cpu.max
	// enforcement. Validate AFTER the cleanup defer is registered so
	// the lease is released on reject — but BEFORE setupNetwork /
	// bringUp so the VM never reaches the wrong slice. PR #390
	// review finding #1 (correctness / ship-blocker).
	if !req.Plan.Valid() {
		err = fmt.Errorf("wake %s: invalid plan %q (issue #301 / ADR-043)", req.Instance, req.Plan)
		return nil, err
	}
	if req.ExecutionOnly && req.AppTaskOnly {
		err = fmt.Errorf("wake %s: execution-only and app-task-only modes are mutually exclusive", req.Instance)
		return nil, err
	}
	if req.ImageHealthcheckRequired && (req.ExportDir != "" || req.ExecutionOnly || req.AppTaskOnly) {
		return nil, fmt.Errorf("image healthcheck requires an application boot")
	}
	if req.KeepPaused && req.Snapshot == nil {
		err = fmt.Errorf("wake %s: keep_paused requires a snapshot", req.Instance)
		return nil, err
	}
	if !validCharacterizationExecutionMode(req.ExecutionMode) {
		err = fmt.Errorf("wake %s: invalid execution_mode %q (ADR-137)", req.Instance, req.ExecutionMode)
		return nil, err
	}
	if err = m.journalLease(lease); err != nil {
		return nil, err
	}
	// Prepare runtime files before any VMM boot path. The concrete JailerVMM
	// stages these bytes before releasing Firecracker's config FIFO; test VMMs
	// without the pre-boot marker keep the legacy post-ready staging hooks
	// below for compatibility.
	req.preparedSecretsEnvJSON, req.preparedAPIEnvJSON, err = m.prepareWakeFiles(ctx, req)
	if err != nil {
		err = fmt.Errorf("wake %s: prepare runtime env: %w", req.Instance, err)
		return nil, err
	}
	resumeIdentity := resumeIdentityFromAPIEnv(req.preparedAPIEnvJSON)
	ctx = withResumeIdentity(ctx, resumeIdentity)
	if err = m.prepareSidecarEnvFiles(ctx, &req); err != nil {
		err = fmt.Errorf("wake %s: prepare sidecar env: %w", req.Instance, err)
		return nil, err
	}
	// prepareWakeFiles + prepareSidecarEnvFiles together. Both touch
	// the layer/rootfs staging paths, so this is the phase that
	// absorbs a cold layer fetch.
	phases.mark("env_prepare")
	// Spec §7 conntrack cap (ADR-018 deferral). Platform-wide constant;
	// not propagated through vmmd gRPC because every instance sees the
	// same value (the failure mode is host-table exhaustion, shared).
	// netns.Config omits the rule when ConntrackCap <= 0 so a vmmd that
	// hasn't been rebuilt still wakes cleanly.
	nc.RehearsalRunID = req.RehearsalRunID
	nc.EnvironmentBranchContained = req.environmentBranch != nil
	nc.ConntrackCap = m.conntrackCap
	// ADR-361: default-deny guest egress (base ports + per-plan rate).
	switch {
	case req.sandboxNetwork == api.SandboxNetworkRegistries:
		if m.dnsGatingOff {
			return nil, fmt.Errorf("wake %s: sandbox registries egress needs DNS-gated egress, which this vmmd has switched off", req.Instance)
		}
		applySandboxRegistriesEgress(&nc, req.Plan)
	case req.sandboxNetwork == api.SandboxNetworkWeb:
		if err := m.sandboxWebEgressRefusal(); err != nil {
			return nil, fmt.Errorf("wake %s: %w", req.Instance, err)
		}
		applySandboxWebEgress(&nc, req.Plan)
		nc.SandboxUpload = req.sandboxUpload
		if err := applySandboxRuleSets(&nc, req.sandboxEgressAllow, req.sandboxEgressDeny); err != nil {
			return nil, fmt.Errorf("wake %s: %w", req.Instance, err)
		}
	case !req.ExecutionOnly:
		applyTenantEgressPolicy(&nc, req.Plan, req.EgressPorts)
		nc.DNSGated = nc.DNSGated && !m.dnsGatingOff
		nc.EgressCircuitEnabled = m.egressCircuitEnabled && req.AppID != ""
	}
	// ADR-031 + ADR-032 — translate the wire-level CIDR strings into
	// netip.Prefix once, here, so the nft renderer never touches
	// stringly-typed addresses. apid's PATCH handler already
	// ParsePrefix'd these on input and the apps.egress_allowlist
	// cidr[] TRIGGER (`apps_egress_allowlist_cidr`, migration 00033)
	// rejects families outside {4,6} and any /0, so a parse failure
	// at this layer means the wire contract is violated — fail fast
	// rather than silently emit a half-formed ruleset (a single bad
	// CIDR would otherwise crash nft). Defence in depth: wire-side
	// gate here too, so a wire-bypass (e.g. a vmmd that forgets to
	// re-validate) cannot smuggle a bad prefix past apid. ADR-032 —
	// the v4-only gate was removed; v4 + v6 are both allowed here.
	// Bits()==0 mirrors the apid gate so a wire-bypass cannot land a
	// /0 either. On reject the named-return `err` triggers the cleanup
	// defer registered above (release the slot).
	if len(req.EgressAllowlist) > 0 {
		nc.EgressAllowlist = make([]netip.Prefix, 0, len(req.EgressAllowlist))
		for _, c := range req.EgressAllowlist {
			prefix, perr := netip.ParsePrefix(c)
			if perr != nil {
				return nil, fmt.Errorf("wake %s: egress allowlist: invalid CIDR %q: %w", req.Instance, c, perr)
			}
			if prefix.Bits() == 0 {
				return nil, fmt.Errorf("wake %s: egress allowlist: rejected %q (masklen /0; ADR-032 non-/0 contract)", req.Instance, c)
			}
			nc.EgressAllowlist = append(nc.EgressAllowlist, prefix)
		}
	}
	// Private-network CIDRs are a separate, additive policy from the public
	// egress allowlist. The scheduler only forwards them for a connector-ready
	// attachment, but vmmd validates the wire again so a stale or malicious
	// caller cannot bypass the RFC1918 and Gregale-reserved-range checks.
	if len(req.PrivateNetworkCIDRs) > 0 && !req.ExecutionOnly {
		privateCIDRs, perr := api.ValidatePrivateNetworkCIDRs(req.PrivateNetworkCIDRs, api.PrivateNetworkAttachmentMaxCIDRs)
		if perr != nil {
			return nil, fmt.Errorf("wake %s: private network: %w", req.Instance, perr)
		}
		if req.PrivateNetworkAddress != "" {
			address, parseErr := netip.ParseAddr(req.PrivateNetworkAddress)
			if parseErr != nil {
				return nil, parseErr
			}
			privateCIDRs, perr = memberFirstPrivateNetworkCIDRs(privateCIDRs, address)
			if perr != nil {
				return nil, perr
			}
		}
		nc.PrivateNetworkCIDRs = privateCIDRs
		if len(req.PrivateNetworkAllowedCIDRs) > 0 {
			allowed, aerr := api.ValidatePrivateNetworkPolicyCIDRs(req.PrivateNetworkAllowedCIDRs, privateCIDRs)
			if aerr != nil {
				return nil, fmt.Errorf("wake %s: private network policy: %w", req.Instance, aerr)
			}
			nc.PrivateNetworkAllowedCIDRs = allowed
		}
		if len(req.PrivateNetworkFirewallRules) > 0 {
			validated, ferr := api.ValidatePrivateNetworkFirewallRules(req.PrivateNetworkFirewallRules, privateCIDRs[0])
			if ferr != nil {
				return nil, fmt.Errorf("wake %s: private network firewall: %w", req.Instance, ferr)
			}
			rules, ferr := toNetnsPrivateNetworkFirewallRules(validated)
			if ferr != nil {
				return nil, fmt.Errorf("wake %s: private network firewall: %w", req.Instance, ferr)
			}
			nc.PrivateNetworkFirewallRules = rules
		}
	}
	if req.PrivateNetworkAddress != "" && !req.ExecutionOnly {
		address, perr := netip.ParseAddr(req.PrivateNetworkAddress)
		if perr != nil || !address.Is4() {
			return nil, fmt.Errorf("wake %s: private network: invalid member address %q", req.Instance, req.PrivateNetworkAddress)
		}
		if len(nc.PrivateNetworkCIDRs) == 0 || !nc.PrivateNetworkCIDRs[0].Contains(address) {
			return nil, fmt.Errorf("wake %s: private network: member address %s is outside network CIDR", req.Instance, address)
		}
		nc.PrivateNetworkAddress = address
		nc.PrivateNetworkID, nc.PrivateNetworkAppID, nc.PrivateNetworkAccountID = req.PrivateNetworkID, req.AppID, req.AccountID
		if m.privateNetworkMemberSource != nil {
			identity, memberErr := m.privateNetworkMemberSource(ctx, PrivateNetworkMemberRequest{AccountID: req.AccountID, AppID: req.AppID, NetworkID: req.PrivateNetworkID, InstanceID: req.Instance, DeploymentID: req.DeploymentID, ExpectedService: address, RequireReady: true, Eligible: !qualificationOnly && !req.Quarantine && !req.StaticEgressExcluded})
			if memberErr != nil {
				return nil, fmt.Errorf("private network member: %w", memberErr)
			}
			if !identity.Address.Is4() || !nc.PrivateNetworkCIDRs[0].Contains(identity.Address) {
				return nil, errors.New("private member address outside network")
			}
			nc.PrivateNetworkAddress, nc.PrivateNetworkServiceAddress = identity.Address, identity.Service
		}
		if err := m.reservePrivateNetworkAddresses(nc, req.Instance); err != nil {
			return nil, err
		}
		nc.PrivateNetworkMTU = m.privateNetworkMTU()
	}
	if err := m.prepareStaticEgressWake(ctx, req, qualificationOnly); err != nil {
		return nil, fmt.Errorf("wake %s: %w", req.Instance, err)
	}
	// Native recovery serializes host helpers and image staging under one
	// owner. Starting network helpers alongside jail provisioning can leave a
	// helper in flight when image staging checks the owner's retired effects.
	// Complete the network before provisioning on native-owned VMs.
	_, overlapNetwork := m.vmm.(wakeNetworkJoiner)
	overlapNetwork = overlapNetwork && !req.networkless() && m.nativeVMM() == nil
	// The agent tunnel's checks, registration and host rules are part of the
	// VM's network: an overlapped wake runs them beside the namespace build
	// (wake_network.go), and the VMM joins both before it starts.
	undoAgentEgress := func() {}
	prepareAgentEgress := func() error {
		undo, err := m.prepareAgentEgressWake(ctx, req, lease)
		if err == nil {
			undoAgentEgress = undo
		}
		return err
	}
	defer func() {
		if err != nil {
			undoAgentEgress()
		}
	}()
	if !overlapNetwork {
		if err := prepareAgentEgress(); err != nil {
			return nil, fmt.Errorf("wake %s: %w", req.Instance, err)
		}
	}
	// Issue #679 / PR-A: cache the per-app slice BEFORE the
	// operator-bundle merge so SetEgressOperatorBundle can read
	// the authoritative per-app set on a subsequent bundle
	// reload. The merge happens after this snapshot; the
	// per-app cache is the only place the unaugmented slice
	// survives a SIGHUP-driven operator-bundle change.
	if req.AppID != "" && !qualificationOnly {
		m.perAppAllowlistMu.Lock()
		if m.perAppAllowlist == nil {
			m.perAppAllowlist = make(map[string][]netip.Prefix)
		}
		perAppSnapshot := make([]netip.Prefix, len(nc.EgressAllowlist))
		copy(perAppSnapshot, nc.EgressAllowlist)
		m.perAppAllowlist[req.AppID] = perAppSnapshot
		m.perAppAllowlistMu.Unlock()
	}

	if req.AppID != "" && !qualificationOnly && !req.Quarantine && !req.ExecutionOnly && !req.StaticEgressExcluded {
		m.perAppStaticIPMu.RLock()
		pinned := m.perAppStaticIP[req.AppID] != nil
		m.perAppStaticIPMu.RUnlock()
		if pinned && m.hostRenderer == nil {
			return nil, fmt.Errorf("wake %s: static egress requires the host policy renderer", req.Instance)
		}
		m.mu.Lock()
		if m.staticEgressStarting == nil {
			m.staticEgressStarting = make(map[string]netns.StaticEgressRule)
		}
		m.staticEgressStarting[req.Instance] = netns.StaticEgressRule{PerVMHostIP: lease.HostIP, AppID: req.AppID, AccountID: req.AccountID}
		m.mu.Unlock()
		defer func() {
			m.mu.Lock()
			delete(m.staticEgressStarting, req.Instance)
			m.mu.Unlock()
			if err != nil {
				_ = m.rebuildHostStaticEgressRules(context.WithoutCancel(ctx))
			}
		}()
		if pinned {
			if renderErr := m.rebuildHostStaticEgressRules(ctx); renderErr != nil {
				return nil, fmt.Errorf("wake %s: install static egress before boot: %w", req.Instance, renderErr)
			}
		}
	}
	// Issue #679 / PR-A: merge the operator-managed egress
	// bundle into the per-app slice before render. The bundle
	// is loaded at vmmd startup + SIGHUP-reload; nil/empty is
	// a no-op and matches pre-PR-A behaviour exactly. The
	// merge dedups across per-app + operator (an entry that's
	// already in the per-app set doesn't get a duplicate row
	// in the rendered anonymous daddr-set).
	// ADR-732: a fork gets no operator exceptions either. The quarantine
	// chains would drop them anyway; rendering none keeps the ruleset
	// honest about what the fork can reach.
	if !qualificationOnly && !req.Quarantine {
		nc.EgressAllowlist = m.mergeOperatorBundle(nc.EgressAllowlist)
	}
	// IPv6 is decided on the merged allowlist: an IPv4-only operator bundle
	// closes the ip6 family as surely as an IPv4-only app list.
	nc.IPv6 = m.tenantIPv6For(ctx, req) && !allowlistClosesIPv6(nc.EgressAllowlist) && m.ensureTenantIPv6Bridge(ctx)
	// A restore asks the guest to match the namespace's IPv6 and learns
	// whether it did (ADR-20261213134629 §8).
	wakeNet := &resumeNetwork{ipv6: nc.IPv6}
	ctx = withResumeNetwork(ctx, wakeNet)

	// ADR-098 C11: capture the per-boundary timings (netns+TAP /
	// restore / guest-ready) on a private struct that bringUp
	// mutates in-place. Stays on the stack — never crosses the
	// goroutine boundary. Restored onto inst immediately below.
	var timings bringUpTimings
	var method WakeMethod
	var publicTarget *netns.PublicForwardTarget

	// ADR-098 C11: capture the netns+TAP timing at the boundary
	// (issue #574). setupNetwork wraps netns creation + TAP setup
	// + veth pair wiring. Stays roughly constant per shape, so a
	// sudden spike is a host-level signal not a workload signal.
	phases.mark("pre_network")
	if nc.IPv6 && req.Snapshot == nil {
		m.watchGuestIPv6Boot(ctx, req.Instance, nc.Netns)
	}
	if overlapNetwork {
		// See wake_network.go: build the namespace while bringUp stages the
		// jail; the VMM joins it before startJailer.
		network := m.startWakeNetwork(ctx, nc, preparedNetwork, func() error {
			// Circuit policy must be installed before the guest can boot.
			return m.registerEgressCircuitNetwork(ctx, req.AppID, nc)
		}, prepareAgentEgress, func() {
			m.registerBootingEgressOwner(lease, nc, req, qualificationOnly)
			if networkReady != nil {
				networkReady(WakeNetworkReady{Instance: req.Instance, Netns: nc.Netns, JailUID: lease.UID})
			}
		})
		// Registered after the cleanup and agent egress defers, so it runs
		// first: neither races a network that is still being built.
		defer func() { _ = network.join() }()
		phases.mark("setup_network")
		timings.prepare = phases.prepareTimings()
		method, err = m.bringUp(withWakeNetwork(ctx, network), lease, nc, req, &timings)
		netErr := network.join()
		if agentEgressVM(req) && m.agentEgressOn() {
			phases.overlapped("agent_egress", network.agentDuration)
		}
		if network.agentErr != nil {
			return nil, fmt.Errorf("wake %s: %w", req.Instance, network.agentErr)
		}
		if netErr != nil {
			if m.wakeFailureMetrics != nil {
				m.wakeFailureMetrics.WakeFailure("", req.AppID, WakeReasonNetnsFail).Inc()
			}
			return nil, wakeNotStarted(fmt.Errorf("wake %s: network setup: %w", req.Instance, netErr))
		}
		timings.netnsTapMs = network.duration.Milliseconds()
		if m.preparedNetworks != nil {
			m.log.Info("wake network cache", "instance", req.Instance, "hit", network.hit)
			defer func() {
				if err == nil {
					if policy, ok := m.preparedPolicy(ctx, req); ok {
						m.preparedNetworks.observe(policy)
					}
				}
			}()
		}
	} else {
		netnsStart := time.Now()
		preparedHit := false
		var networkErr error
		if !req.networkless() {
			preparedHit, networkErr = m.setupWakeNetwork(ctx, nc, preparedNetwork)
			if networkErr == nil {
				networkErr = m.registerEgressCircuitNetwork(ctx, req.AppID, nc)
			}
		}
		err = networkErr
		if err != nil {
			// Issue #1059 / ADR-127: closed-reason counter on the
			// setupNetwork path. The error wrap "network setup: %w"
			// surfaces every netns / TAP / nft failure under one
			// umbrella, so per ADR §3 we hardcode reason="netns_fail"
			// rather than rely on inner-error typed-sentinel matching
			// (which would require pkg/netns/config.go callers to
			// wrap with %w ErrNetnsFail — a follow-up extension). The
			// reason literal is load-bearing for the §12
			// "vmmd_wake_failure_total" panel legend — operators
			// triaging a netns_fail spike do not need to know which
			// inner step (netns add, TAP create, nft apply) failed.
			// nil-safe: the receiver guards on m.wakeFailureMetrics.
			if m.wakeFailureMetrics != nil {
				m.wakeFailureMetrics.WakeFailure("", req.AppID, WakeReasonNetnsFail).Inc()
			}
			return nil, wakeNotStarted(fmt.Errorf("wake %s: network setup: %w", req.Instance, err))
		}
		timings.netnsTapMs = time.Since(netnsStart).Milliseconds()
		if !req.ExecutionOnly {
			publicTarget, err = m.capturePublicForwardTarget(ctx, nc)
			if err != nil {
				return nil, err
			}
		}
		m.registerBootingEgressOwner(lease, nc, req, qualificationOnly)
		if networkReady != nil && !req.ExecutionOnly {
			networkReady(WakeNetworkReady{Instance: req.Instance, Netns: nc.Netns, PublicTarget: publicTarget, JailUID: lease.UID})
		}
		if m.preparedNetworks != nil && !req.networkless() {
			m.log.Info("wake network cache", "instance", req.Instance, "hit", preparedHit)
			defer func() {
				if err == nil {
					if policy, ok := m.preparedPolicy(ctx, req); ok {
						m.preparedNetworks.observe(policy)
					}
				}
			}()
		}

		phases.mark("setup_network")
		timings.prepare = phases.prepareTimings()
		method, err = m.bringUp(ctx, lease, nc, req, &timings)
	}
	if err == nil && nc.IPv6 && req.Snapshot != nil && method == WakeColdBoot {
		m.watchGuestIPv6Boot(ctx, req.Instance, nc.Netns) // a restore fell back
	}
	// Restore fallback replaces the process while retaining its physical lease.
	// Receipt observation, later lifecycle calls and failed-boot cleanup must
	// carry the actual attempt used by the replacement cold boot.
	m.mu.Lock()
	lease.processGeneration = m.processGenerations[lease.Instance]
	lease.profileStartedAt = m.processStartedAt[lease.Instance]
	m.mu.Unlock()
	// Marked before the error check so a FAILED bringUp still reports
	// how long it burned — that is the phase most likely to hold a
	// hung Firecracker, and the one the defer most needs to name.
	phases.mark("bring_up")
	if err != nil {
		return nil, err
	}
	if method == WakeRestore && !req.KeepPaused {
		m.releaseInheritedConnections(ctx, lease, req.ExportDir != "" || lease.IsBuilder || req.ExecutionOnly || req.AppTaskOnly || qualificationOnly)
	}

	// Test VMMs retain the legacy observable staging hooks. Production
	// JailerVMM receives the prepared bytes through the boot spec and writes
	// them before Firecracker can execute guest-init.
	if !m.preparesWakeStateBeforeBoot() {
		if len(req.preparedSecretsEnvJSON) > 0 {
			if err := m.stageSecretsEnv(req.Instance, req.preparedSecretsEnvJSON); err != nil {
				return nil, fmt.Errorf("wake %s: stage secrets.env: %w", req.Instance, err)
			}
		}
		if len(req.preparedAPIEnvJSON) > 0 {
			if err := m.stageAPIEnv(req.Instance, req.preparedAPIEnvJSON); err != nil {
				return nil, fmt.Errorf("wake %s: stage api env: %w", req.Instance, err)
			}
		}
		for _, sc := range req.Sidecars {
			if len(sc.preparedEnvJSON) == 0 {
				continue
			}
			if err := m.vmm.StageWorkloadEnv(req.Instance, sc.Name, sc.preparedEnvJSON); err != nil {
				return nil, fmt.Errorf("wake %s: stage sidecar %s env: %w", req.Instance, sc.Name, err)
			}
		}
	}

	// Issue #463 / ADR-069 / PR-B: per-workload manifest staging.
	// Each sidecar drive (and the main drive1) gets a
	// /etc/faas/workload.json written with the workload's name,
	// type, ram_mb, port, and essential flag. Guest-init reads
	// these at boot to fork/exec the workload under the right
	// supervisor. The main drive's manifest is redundant with
	// the customer-supplied app.json (the legacy single-workload
	// path) but writing it makes guest-init's "all workloads are
	// uniform" code path identical for both shapes — there is
	// NO legacy fast path inside guest-init that skips the
	// manifest read when Workloads[0] is the only entry.
	//
	// Sidecar drive indices are 0-based; the drive slot
	// BuildColdBootConfig emits is fmt.Sprintf("%s%d",
	// DriveSidecarPrefix, idx) for the (idx+1)-th workload, so
	// index 0 in the sidecar slice = "layer-sidecar-0" in the
	// FC config. The in-chroot basename is the constant
	// sidecarDriveImageName(0) = "sidecar-0.ext4".
	if len(req.Sidecars) > 0 && !m.preparesWakeStateBeforeBoot() {
		// Main workload manifest on drive1.
		if err := m.vmm.StageWorkloadManifest(req.Instance, -1, WorkloadSpec{
			Name:  WorkloadNameMain,
			Type:  WorkloadNameMain,
			RamMB: req.MemSizeMiB,
			// The VM's parent cgroup is the authoritative app-wide CPU
			// ceiling. Leave the guest main-workload leaf unbounded so a
			// live increase is not masked by this boot-time copy.
			CPUMillicores: 0,
			Port:          req.Port,
			Essential:     true,
			DependsOn:     append([]api.WorkloadDependency(nil), req.MainDependsOn...),
		}); err != nil {
			return nil, fmt.Errorf("wake %s: stage main workload manifest: %w", req.Instance, err)
		}
		// Sidecar manifests, one per sidecar in stability order.
		for i, sc := range req.Sidecars {
			if err := m.vmm.StageWorkloadManifest(req.Instance, i, sc); err != nil {
				return nil, fmt.Errorf("wake %s: stage sidecar %d (%s) workload manifest: %w",
					req.Instance, i, sc.Name, err)
			}
		}
		// Deployment-level roster at /etc/faas/workloads.json on
		// drive1 (issue #463 / ADR-069 / PR-B). Guest-init's
		// runWorkloads orchestrator reads this file at boot to
		// discover the main workload's spec + the per-sidecar
		// array; without it, the orchestrator sees a "legacy
		// single-workload" shape and routes through runAppWithEnv
		// unchanged. Written AFTER per-drive manifests so any
		// partial-failure on those doesn't leave the orchestrator
		// with a roster pointing at non-existent drives.
		mainSpec := WorkloadSpec{
			Name: WorkloadNameMain, Type: WorkloadNameMain,
			RamMB: req.MemSizeMiB, CPUMillicores: 0, Port: req.Port,
			Essential: true,
			DependsOn: append([]api.WorkloadDependency(nil), req.MainDependsOn...),
		}
		if err := m.vmm.StageWorkloadRoster(req.Instance, mainSpec, req.Sidecars); err != nil {
			return nil, fmt.Errorf("wake %s: stage workload roster: %w", req.Instance, err)
		}
	}

	// cgroup fence (spec §4.4 / issue #301 / ADR-044) — written AFTER
	// bringUp returns because the scope is created by jailer during
	// Boot/Restore and does not exist before then. writePlanCgroup
	// writes BOTH memory.max (the per-VM + 8 MB fence) and cpu.max
	// (the per-plan quota: Free 100ms/100ms, Hobby 200ms/200ms, Pro
	// 500ms/500ms, Scale 1000ms/1000ms). Both writes are naturally
	// idempotent (cgroupv2 accepts an identical-value write as a no-op),
	// so snapshot-restore Wake does not need a reset. Failure routes
	// through the deferred cleanup path — the VM is already up, but
	// teardown kills it and releases the lease.
	if !m.preparesWakeStateBeforeBoot() {
		if lease.IsBuilder {
			err = writeBuildCgroup(builderCgroupParent(lease), req.Instance, req.MemSizeMiB)
		} else {
			err = writeLeaseCgroup(lease, wakeGuestMemoryMiB(req))
		}
		if err != nil {
			// Cgroup setup is a mandatory isolation boundary. The VM is already
			// up, but returning the error routes through Wake's deferred cleanup
			// so the instance cannot become reachable without its memory and CPU
			// fences. Local environments that cannot provide cgroup v2 must use
			// the existing fake VMM/unit-test path rather than weakening this
			// production invariant.
			// Issue #1059 / ADR-127: closed-reason counter. Hardcoded
			// reason="cgroup_fail" per ADR §3 — the wrap already names
			// the surface, and the §11 invariant "cgroups v2 with
			// memory.max = plan + 8 MB" makes any sustained
			// cgroup_fail rate an operator action item. nil-safe.
			if m.wakeFailureMetrics != nil {
				m.wakeFailureMetrics.WakeFailure("", req.AppID, WakeReasonCgroupFail).Inc()
			}
			return nil, fmt.Errorf("wake %s: cgroup fence: %w", req.Instance, err)
		}

		// Issue #463 / ADR-069 / PR-B: per-workload cgroup scopes. The
		// parent scope (writePlanCgroup above) holds the plan ceiling; we
		// carve one child scope per workload with memory.max = workload's
		// ram_mb. The host-side firecracker process stays in the parent
		// scope (jailer's --cgroup arg); the child scopes are defense-in-
		// depth leaves that the kernel cascade-removes when vmm.Kill
		// removes the parent. The PRIMARY OOM isolation happens inside
		// the guest (guest-init's per-workload cgroup partition); this
		// host-side layer is a second line of defense for the host's
		// firecracker process and a per-workload memory.failcnt triage
		// signal. Same "warn + continue" posture as writePlanCgroup
		// because the VM is already up and leaking a host-side cap is
		// strictly better than failing the wake.
		if len(req.Sidecars) > 0 {
			parentCgroup := vmCgroupParent(lease)
			parentScope := filepath.Join(cgroupRoot, parentCgroup, PerInstanceScope(req.Instance))
			// Main workload: matches the per-instance memory.max (the
			// customer pays for the plan RAM, not the +8 MB overhead).
			// The +8 MB lives on the parent scope and is shared across
			// all workload children.
			if wErr := writeWorkloadCgroup(parentScope, WorkloadNameMain, req.MemSizeMiB, req.CPUMillicores); wErr != nil {
				m.log.Warn("cgroup fence: writeWorkloadCgroup main failed, continuing",
					"instance", req.Instance, "err", wErr)
				// Issue #1059 / ADR-127: hardcoded reason="cgroup_fail"
				// on the per-workload cgroup warn-and-continue paths.
				// Same posture as writePlanCgroup above — leaks the
				// warn-and-continue through the metric so the
				// operator-facing surface can spot the sustained case
				// without grepping slog.
				if m.wakeFailureMetrics != nil {
					m.wakeFailureMetrics.WakeFailure("", req.AppID, WakeReasonCgroupFail).Inc()
				}
			}
			for _, sc := range req.Sidecars {
				if sc.RamMB == 0 && sc.CPUMillicores == 0 {
					continue
				}
				if wErr := writeWorkloadCgroup(parentScope, sc.Name, sc.RamMB, sc.CPUMillicores); wErr != nil {
					m.log.Warn("cgroup fence: writeWorkloadCgroup sidecar failed, continuing",
						"instance", req.Instance, "sidecar", sc.Name, "err", wErr)
					if m.wakeFailureMetrics != nil {
						m.wakeFailureMetrics.WakeFailure("", req.AppID, WakeReasonCgroupFail).Inc()
					}
				}
			}
		}
	}

	// ADR-051 Phase 4 / PR-D: retrieve the cold boot's characterization
	// receipt. Production JailerVMM starts and consumes this handshake while
	// racing boot readiness, then returns the cached result here. Other VMM
	// implementations may still receive it in this call. Missing reports retain
	// the scan-hint class; restore inherits the original cold-boot class.
	//
	// ADR-098 C11: stamp the GuestReadyMs = round-trip from wake RPC
	// return to the framework-ready DGRAM (issue #470 / PR #543).
	// The production receipt is normally cached by the time this call begins,
	// while cold_boot_ms includes the readiness/characterization race. Fake or
	// alternate VMMs can still expose remaining handshake latency here. Restore
	// reports 0 because restore_ms owns that phase.
	var report api.CharacterizationReport
	var guestReadyMs int64
	// Builder VMs do not emit the app readiness/characterization signals;
	// builderd owns completion by waiting for Destroy instead.
	if method == WakeColdBoot && req.ExportDir == "" && !req.ExecutionOnly && !req.AppTaskOnly {
		readyStart := time.Now()
		report, _ = m.vmm.WaitCharacterizationReport(ctx, lease, m.characterizationWait)
		guestReadyMs = time.Since(readyStart).Milliseconds()
		m.log.Info("wake: characterization report",
			"instance", req.Instance, "observed_class", report.ObservedClass,
			"observed_port", report.ObservedPort, "exit", report.ExitCode,
			"port_norm_mode", report.PortNormalizationMode)
	}
	executionID := ""
	if req.ExecutionOnly {
		executionID = req.Instance
	}
	if recorder != nil {
		if err = recorder.RecordBoot(ctx, method.String(), time.Since(coldStartupStarted).Milliseconds()); err != nil {
			return nil, fmt.Errorf("cold-start boot receipt: %w", err)
		}
	}
	inst := &Instance{
		functionDestination: m.functionDestinationForWake(req),
		publicForwardTarget: publicTarget,
		Lease:               lease, Net: nc, Method: method, wakeID: wakeID, resumeIdentity: resumeIdentity,
		// A cold boot's guest confirms through its console
		// (watchGuestIPv6Boot), a restore's through the resume hook.
		guestIPv6:     nc.IPv6 && wakeNet.guest.Load(),
		adoptionVCPUs: req.VcpuCount, adoptionMemSizeMiB: req.MemSizeMiB,
		ExecutionOnly: req.ExecutionOnly, executionTemplateOnly: req.executionTemplateOnly, DataRepairOnly: req.dataRepairOnly, AgentRunOnly: req.agentRunOnly, SandboxID: req.sandboxID, AgentRunRelay: req.agentRunRelay, AppTaskOnly: req.AppTaskOnly, QualificationOnly: qualificationOnly, Paused: req.KeepPaused, warmSpare: req.KeepPaused,
		ExecutionID:                     executionID,
		ExecutionLeaseToken:             req.ExecutionLeaseToken,
		ExecutionOutboundIntegrationIDs: append([]string(nil), req.ExecutionOutboundIntegrationIDs...),
		AppID:                           req.AppID, AccountID: req.AccountID, DeploymentID: req.DeploymentID,
		environmentBranch:      req.environmentBranch,
		webAllow:               slices.Clone(req.sandboxEgressAllow),
		webDeny:                slices.Clone(req.sandboxEgressDeny),
		traffic:                sandboxTrafficFromBoot(req),
		StaticEgressExcluded:   req.StaticEgressExcluded,
		PrivateNetworkExcluded: req.privateNetworkExcluded,
		WakeID:                 wakeID, NodeID: fields.NodeID,
		Plan: req.Plan, RequestConcurrency: req.RequestConcurrency, Port: req.Port, HealthcheckPath: req.HealthcheckPath, ProbeHost: req.ProbeHost, HealthcheckGRPC: req.HealthcheckGRPC,
		HealthcheckGRPCService:   req.HealthcheckGRPCService,
		RoutedPortRawTCP:         req.RoutedPortRawTCP,
		ImageHealthcheckRequired: req.ImageHealthcheckRequired,
		LivenessProbe:            append(json.RawMessage(nil), req.LivenessProbe...),
		ReadinessProbe:           append(json.RawMessage(nil), req.ReadinessProbe...),
		StartupDeadlineS:         req.StartupDeadlineS, WorkloadNames: workloadNamesFor(req.Sidecars),
		QuietPauseAfter:        quietPauseAfterFor(req, qualificationOnly),
		IdleLadderEligible:     idleLadderEligibleFor(req, qualificationOnly),
		IdleLadderGuardedPause: idleLadderGuardedPauseFor(req, qualificationOnly),
		AgentWaitPauseAfter:    agentWaitPauseAfterFor(req),
		ExecutionMode:          req.ExecutionMode,
		Characterization:       report, Runtime: req.Runtime,
		RestoreMs: timings.restoreMs, NetnsTapMs: timings.netnsTapMs, GuestReadyMs: guestReadyMs,
		RestoreError: timings.restoreError, RestoreFallbackReason: timings.restoreFallbackReason,
		BaseScanGrace: timings.baseScanGrace,
	}
	if oom, ok := m.vmm.(interface{ StartupOOMKilled(string) bool }); ok {
		inst.StartupOOM = oom.StartupOOMKilled(req.Instance)
	}
	if err = m.stampNativeInstanceGeneration(inst); err != nil {
		return nil, fmt.Errorf("wake %s: original launch identity: %w", req.Instance, err)
	}
	networkCtx, err := m.nativeInstanceNetworkContext(ctx, req.Instance, inst.nativeGeneration)
	if err != nil {
		return nil, fmt.Errorf("wake %s: network ownership: %w", req.Instance, err)
	}
	// ADR-098 C11: emit the three vmmd-side wake phases onto the
	// dedicated histogram. nil-receiver safe. RestoreMs is 0 on
	// cold boot (no /snapshot/load ran) — the histogram's
	// WithLabelValues will still register the series at 0
	// observations, which is the intended behaviour (a future
	// regression that hits a slow /snapshot/load will surface as
	// a populated restore_ms series, not a missing one).
	if m.wakePhaseMetrics != nil {
		m.wakePhaseMetrics.ObserveWakePhase("restore_ms", timings.restoreMs)
		m.wakePhaseMetrics.ObserveWakePhase("netns_tap_ms", timings.netnsTapMs)
		m.wakePhaseMetrics.ObserveWakePhase("guest_ready_ms", guestReadyMs)
		m.wakePhaseMetrics.ObserveWakePhase("scan_check_ms", timings.scanCheckMs)
		if method == WakeColdBoot {
			m.wakePhaseMetrics.ObserveWakePhase("cold_boot_ms", timings.coldBootMs)
		}
	}
	// Issue #1059 / ADR-127: per-box phase observe on the new
	// *_wake_latency_seconds{box, phase} histogram. The fleet
	// aggregate above (wakePhaseMetrics) is preserved for §12
	// dashboard back-compat; this sibling is the
	// operator-facing per-box view. The `box = "local"`
	// placeholder is replaced by a compute_nodes.id lookup
	// before the multi-host rollout — ADR-127 §3.4.
	// Times are observed as time.Duration so the histogram's
	// prometheus.DefBuckets bounds apply (the existing
	// fleet histogram uses ObserveMicroseconds so we
	// explicitly use seconds here to keep the two histograms
	// dimensionally aligned for the alert at
	// docs/runbooks/FaasColdBootRatioHigh.md).
	if m.wakeFailureMetrics != nil {
		m.wakeFailureMetrics.WakeLatency("local", "restore_ms").Observe(float64(timings.restoreMs) / 1000.0)
		m.wakeFailureMetrics.WakeLatency("local", "netns_tap_ms").Observe(float64(timings.netnsTapMs) / 1000.0)
		m.wakeFailureMetrics.WakeLatency("local", "guest_ready_ms").Observe(float64(guestReadyMs) / 1000.0)
		m.wakeFailureMetrics.WakeLatency("local", "scan_check_ms").Observe(float64(timings.scanCheckMs) / 1000.0)
		if method == WakeColdBoot {
			m.wakeFailureMetrics.WakeLatency("local", "cold_boot_ms").Observe(float64(timings.coldBootMs) / 1000.0)
		}
	}
	// tailSecondsAccum (issue #667 / ADR-078) starts at 0 on
	// every Wake; MarkInstanceTailTerminal accumulates into it
	// and the meterd Sampler reads+resets via
	// ReadAndResetTailSeconds once per minute. Zero is the
	// implicit default for an int64 field.
	// Capture the allowlist rule handles for the in-place patch
	// (PR-B, UpdateEgressAllowlist). The kernel assigns a handle
	// to every `nft add rule`; we re-list the chain with `-a` and
	// match on the iifname + daddr substring to record the
	// handle. Best-effort: a failure to capture (the chain
	// re-list exits non-zero if the netns was torn down
	// concurrently, or the substring doesn't match a renderer
	// invariant) leaves the handle at 0, which means the first
	// UpdateEgressAllowlist for this instance will `add` the new
	// rule alongside the prior one. The next patch will then
	// have the prior handle cached and can `delete` + `add` as
	// intended.
	var hV4, hV6 uint64
	var herr error
	if !req.ExecutionOnly {
		hV4, hV6, herr = m.captureAllowlistHandlesForWake(networkCtx, nc.Netns, nc.EgressAllowlist)
	}
	if herr != nil {
		if m.nativeVMM() != nil {
			return nil, fmt.Errorf("wake %s: allowlist capture ownership: %w", req.Instance, herr)
		}
		m.log.Debug("fcvm: Wake handle capture best-effort failed",
			"instance", req.Instance, "netns", nc.Netns, "err", herr)
	}
	inst.AllowlistHandleV4 = hV4
	inst.AllowlistHandleV6 = hV6
	var phV4, phV6 uint64
	if !req.ExecutionOnly {
		privateHandleCIDRs := nc.PrivateNetworkCIDRs
		if len(nc.PrivateNetworkAllowedCIDRs) > 0 {
			privateHandleCIDRs = nc.PrivateNetworkAllowedCIDRs
		}
		phV4, phV6, herr = m.capturePrivateNetworkHandlesForWake(networkCtx, nc.Netns, privateHandleCIDRs)
		if herr != nil && m.nativeVMM() != nil {
			return nil, fmt.Errorf("wake %s: private policy capture ownership: %w", req.Instance, herr)
		}
	}
	inst.PrivateNetworkHandleV4 = phV4
	inst.PrivateNetworkHandleV6 = phV6
	for {
		// A CPU policy can change while Wake is booting. Apply the latest
		// manager-side desired value before publication, then compare its
		// generation under the same lock used to publish into live. If a
		// change raced the cgroup write, loop and apply the newer value. If
		// it races publication instead, UpdateAppCPULimit sees this instance
		// in live and includes it in its fan-out.
		m.mu.Lock()
		policy, hasPolicy := m.appCPUPolicies[req.AppID]
		m.mu.Unlock()
		needsPolicyApply := lease.CPUMillicores != policy.cpuMillicores || hasWorkloadName(inst.WorkloadNames, WorkloadNameMain)
		if hasPolicy && !req.ExecutionOnly && needsPolicyApply {
			if err := m.applyAppCPULimit(ctx, inst, policy.cpuMillicores); err != nil {
				return nil, m.wakeStepError(lease, "apply current app CPU policy", err)
			}
			lease.CPUMillicores = policy.cpuMillicores
			inst.Lease.CPUMillicores = policy.cpuMillicores
		}

		m.mu.Lock()
		if flight.cancelled || ctx.Err() != nil || m.instanceStops[req.Instance] != nil {
			m.mu.Unlock()
			return nil, fmt.Errorf("wake %s: cancelled before publication: %w", req.Instance, context.Canceled)
		}
		currentPolicy, currentHasPolicy := m.appCPUPolicies[req.AppID]
		if flight.cancelled || ctx.Err() != nil {
			m.mu.Unlock()
			return nil, fmt.Errorf("wake %s: cancelled before publication: %w", req.Instance, context.Canceled)
		}
		if currentHasPolicy != hasPolicy || (hasPolicy && currentPolicy.revision != policy.revision) {
			m.mu.Unlock()
			continue
		}
		if exitCode, exited := m.pendingProcessExits[req.Instance]; exited {
			delete(m.pendingProcessExits, req.Instance)
			delete(m.waking, req.Instance)
			m.dropFunctionStartingLocked(req.Instance, inst.Lease.processGeneration)
			m.mu.Unlock()
			err = m.guestExitError(lease, exitCode, fmt.Errorf("wake %s: firecracker exited before lifecycle registration (exit code %d)", req.Instance, exitCode))
			return nil, err
		}
		delete(m.waking, req.Instance)
		m.adoptBootingEgressLocked(inst)
		m.agentEgressStartedLocked(inst)
		m.live[req.Instance] = inst
		m.recordProvenWorkerLocked(inst)
		if starting := m.functionStarting[req.Instance]; starting != nil && starting.Lease.processGeneration == inst.Lease.processGeneration {
			inst.functionExecutions = starting.functionExecutions
			delete(m.functionStarting, req.Instance)
		} else if starting != nil {
			m.dropFunctionStartingLocked(req.Instance, starting.Lease.processGeneration)
		}
		// Issue #470 / PR #470-FU-B: maintain the CID→instance
		// reverse index so the framework_ready DGRAM receipt path
		// can resolve the peer CID to a live Instance in O(1)
		// instead of a linear scan over the live map.
		m.cidToID[GuestVsockCID(inst.Lease.Slot)] = req.Instance
		if req.ExportDir != "" {
			m.exportDirs[req.Instance] = req.ExportDir
		}
		m.mu.Unlock()
		break
	}
	phases.mark("post_bring_up")
	// A static egress pin that landed during bring-up revoked only the VMs
	// already live; the pin is published before that scan, so this check
	// sees any pin the scan missed (ADR-20261213134629 §1).
	if nc.IPv6 && req.AppID != "" && m.appStaticEgressPinned(req.AppID) {
		m.revokeTenantIPv6(ctx, inst)
	}
	m.markAdoptionDirty(req.Instance)
	if !req.ExecutionOnly {
		_ = m.renderHostSMTPAllowlistRules(ctx, true)
		m.seedResolvedEgress(ctx, req.Instance)
	}
	phases.mark("host_policy")
	wakeAttrs := []any{
		"wake_id", wakeID, "instance", req.Instance, "method", method.String(),
		"uid", lease.UID, "host_ip", lease.HostIP.String(),
		"setup_network_ms", timings.netnsTapMs, "scan_check_ms", timings.scanCheckMs,
		"restore_ms", timings.restoreMs, "cold_boot_ms", timings.coldBootMs,
		"restore_prefetch_bytes", restorePrefetchBytes,
	}
	// ADR-510: the backing check runs inside bring_up but outside restore_ms
	// and cold_boot_ms; without it the gap between them was unattributed.
	wakeAttrs = append(wakeAttrs, timings.prepare.Backing.attrs()...)
	// Include every outer phase measurement on successes too. A
	// fallback can spend most of its wall time before Firecracker Boot (for
	// example materializing runtime files); reporting only cold_boot_ms hid
	// that gap behind a much larger total_ms in production.
	wakeAttrs = append(wakeAttrs, phases.attrs()...)
	m.log.Info("wake ok", wakeAttrs...)
	// Issue #554 / ADR-078 / PR review fix: start the per-instance
	// liveness probe loop after the live map insert so the cmd/vmmd
	// helper can read Lease.Slot via the same instance id. No-op
	// when the registry isn't wired (unit tests, default-local vmmd).
	// The Manager selects its daemon lifecycle context so the loop
	// survives the short-lived Wake RPC and exits with vmmd shutdown
	// or explicit instance teardown.
	if !req.ExecutionOnly && !req.AppTaskOnly && !lease.IsBuilder && !req.KeepPaused && req.functionMigrationDestination == nil {
		m.startLivenessLoop(ctx, req.Instance, lease.Slot, req.LivenessProbe)
		m.startReadinessLoop(ctx, req.Instance, lease.Slot, req.ReadinessProbe)
		m.startFrameworkReadyLoop(ctx, req.Instance)
	}
	if recorder != nil {
		recorder.Activate()
	}
	return inst, nil
}

// bringUp performs restore-or-cold-boot into an already-networked netns. A
// restore miss or failure is NOT terminal — it falls back to cold boot (ADR-005).
// The returned method is what actually happened: a restore that fell back reads
// WakeColdBoot, so schedd can mark the snapshot stale and schedule a re-snapshot.
// A non-nil error means even cold boot failed (a real wake failure).
//
// ADR-098 C11: timings (if non-nil) is the wake-phase scratchpad the
// caller allocates on the stack; bringUp writes restoreMs (and
// never guest-ready / netns — those are stamped at the surrounding
// boundaries inside Wake). The Wake caller reads back via timings
// when constructing the Instance. timings is optional for tests
// that wire bringUp directly without a Wake frame.
func (m *Manager) bringUp(ctx context.Context, lease Lease, nc netns.Config, req WakeRequest, timings *bringUpTimings) (WakeMethod, error) {
	serviceDiscoveryIP := ""
	if !req.networkless() && !lease.IsBuilder && nc.HostBridgeIP.IsValid() {
		serviceDiscoveryIP = nc.HostBridgeIP.String()
	}
	// issue #299: refuse to bring up an instance whose base ext4
	// staged with a fix-available CRITICAL Grype finding. Runs BEFORE the restore
	// decision tree because a scan refusal is a policy gate, not a
	// snapshot-cache decision (ADR-005 doesn't apply — we're not
	// failing to find a snapshot, we're refusing the boot on a
	// known-bad CVE). Returns *api.Problem with code = CodeScanCritical
	// on refusal; schedd surfaces it through the wake path (which is
	// why the function returns the Problem shape rather than a bare
	// error — the wake-error channel expects it). No-op when storage
	// is nil (unit tests that don't wire WithStorage continue to pass).
	scanCheckStartedAt := time.Now()
	scanGrace, scanErr := m.bringUpScanCheck(ctx, req.BaseKey)
	if timings != nil {
		timings.scanCheckMs = time.Since(scanCheckStartedAt).Milliseconds()
		timings.baseScanGrace = scanGrace
	}
	if scanErr != nil {
		return WakeColdBoot, scanErr
	}
	// ADR-733: a sealed crash capture restores or fails. Cold booting would
	// hand the caller a fresh instance that is not the capture. A sealed park
	// or warm snapshot (SealedCache, ADR-20261110210000 slice 3d-3) is cache
	// like any snapshot: one that cannot be opened cold boots (ADR-005).
	sealed := req.Snapshot != nil && len(req.Snapshot.SealedKey) > 0 && !req.Snapshot.SealedCache
	if req.Snapshot != nil && len(req.Snapshot.SealedKey) > 0 {
		if err := m.openSealedSnapshot(ctx, req.AppID, req.Snapshot); err != nil {
			if sealed {
				return WakeRestore, fmt.Errorf("sealed crash capture: %w", err)
			}
			m.log.Warn("sealed snapshot key not opened, cold booting instead of restoring",
				"instance", req.Instance, "storage_key", req.Snapshot.StorageKey, "err", err)
			if timings != nil {
				timings.restoreError = err.Error()
			}
			m.metrics.ObserveFallback()
			req.Snapshot.Stale = true
		}
	}
	restorable := (len(req.ArtifactSources) == 0 || req.SnapshotRestore != nil) && PlanWake(req.Snapshot, m.fcVersion) == WakeRestore && companionSnapshotMemoryMatches(req)
	// A paused wake is a restore contract, not an ordinary wake preference.
	// If the snapshot is stale, version-mismatched, incomplete, or has a
	// companion-memory shape that cannot be loaded, a cold boot would start a
	// running VM and violate the caller's explicit paused-state requirement.
	// Refuse before either VMM path starts; callers can reconcile or retry with
	// a compatible captured snapshot.
	if (req.KeepPaused || req.functionMigrationDestination != nil) && !restorable {
		return WakeRestore, fmt.Errorf("warm-pool paused restore requires a usable snapshot matching the requested memory shape")
	}
	if restorable {
		// ADR-510: never load a snapshot's RAM onto kernel/base images other
		// than the ones it was captured with. The refusal happens before any
		// VM process starts, so there is nothing to kill; the wake cold-boots
		// and schedd marks the snapshot stale.
		backing, refusal := m.checkSnapshotBacking(ctx, req.Snapshot, req.BaseKey)
		if timings != nil {
			timings.prepare.Backing = backing
		}
		if refusal != nil {
			if sealed {
				return WakeRestore, fmt.Errorf("sealed crash capture: %w", refusal)
			}
			if req.KeepPaused || req.functionMigrationDestination != nil {
				return WakeRestore, fmt.Errorf("warm-pool paused restore: %w", refusal)
			}
			m.log.Warn("snapshot backing images not verified, cold booting instead of restoring",
				"instance", req.Instance, "storage_key", req.Snapshot.StorageKey, "err", refusal)
			if timings != nil {
				timings.restoreError = refusal.Error()
				if RestoreFailureNodeLocal(refusal) {
					timings.restoreFallbackReason = RestoreFallbackNodeLocal
				}
			}
			m.metrics.ObserveFallback()
			if m.wakeFailureMetrics != nil {
				m.wakeFailureMetrics.WakeFailure("", req.AppID, ClassifyWakeError(refusal, WakeContext{Snapshot: req.Snapshot, FCVersion: m.fcVersion})).Inc()
			}
			restorable = false
		}
	}
	if sealed && !restorable {
		return WakeRestore, fmt.Errorf("sealed crash capture %s is not restorable on this node (fc_version %s)", req.Snapshot.CaptureID, m.fcVersion)
	}
	if restorable {
		rs := RestoreSpec{
			VMStatePath: req.Snapshot.VMStatePath,
			// #96 / ADR-025 axis 2: thread the canonical storage key the
			// scheduler populated into WakeRequest.Snapshot. The VMM
			// resolves it through the StorageBackend before staging.
			StorageKey: req.Snapshot.StorageKey,
			// #121 / ADR-025 axis 2 slice 4: thread the canonical
			// vmstate storage key when the engine populated it (remote
			// nodes). Default-local single-box leaves this empty so
			// the VMM falls back to RestoreSpec.VMStatePath above,
			// preserving the legacy host-path branch.
			VMStateStorageKey: req.Snapshot.VMStateStorageKey,
			Storage:           req.Snapshot.Storage,
			Tap:               nc.Tap,
			// The restored VM re-reads kernel + drives under the chroot
			// basenames; Park→Kill erased the previous chroot, so hand the
			// Manager.ColdBoot equivalents back to the VMM to re-stage.
			KernelKey: m.paths.Kernel,
			BaseKey:   req.BaseKey,
			LayerKey:  req.LayerKey,
			VCPUs:     req.VcpuCount,
			// ADR-022: same vsock device the cold-boot path attaches, derived
			// from the lease's slot so the guest's listener is reachable at a
			// globally unique guest_cid.
			VsockDevice: NewVsockDevice(lease.Slot),
			// Per-deployment readiness action. The HTTP path and gRPC
			// mode/service are forwarded together; both target :8080.
			HealthcheckPath:          req.HealthcheckPath,
			ProbeHost:                req.ProbeHost,
			HealthcheckGRPC:          req.HealthcheckGRPC,
			HealthcheckGRPCService:   req.HealthcheckGRPCService,
			ImageHealthcheckRequired: req.ImageHealthcheckRequired,
			StartupDeadlineS:         req.StartupDeadlineS,
			// One-shot guests use a vsock dispatch protocol rather than the app
			// HTTP listener. App tasks remain networked; executions do not.
			SkipReady:         req.ExportDir != "" || req.ExecutionOnly || req.AppTaskOnly,
			EphemeralWritable: req.ExportDir != "",
			// Issue #463 / ADR-069 / PR-B: per-workload drives
			// (main + sidecars). Empty = legacy single-workload
			// path. Non-empty → Restore stages one extra drive
			// per entry (read-only for sidecars, read-write for
			// the main workload's drive1). Additive per ADR-016.
			Workloads:           buildWorkloadsForRestore(req),
			SecretsEnvJSON:      req.preparedSecretsEnvJSON,
			APIEnvJSON:          req.preparedAPIEnvJSON,
			ServiceDiscoveryIP:  serviceDiscoveryIP,
			Networkless:         req.networkless(),
			KeepPaused:          req.KeepPaused,
			AgentInput:          req.agentRunOnly,
			InputKey:            req.agentRunInputKey,
			SandboxVolume:       req.sandboxVolume,
			SandboxNamedVolumes: req.sandboxNamedVolumes,
			SandboxLayerBytes:   req.sandboxLayerBytes,
			bootGrownLayer:      req.bootGrownLayer && req.sandboxLayerBytes > 0,
			sandboxTrackDirty:   req.sandboxTrackDirty,
		}
		if timings != nil {
			// ADR-192: hand the pre-restore Manager phases to the VMM so
			// wake.restore_breakdown can attribute them.
			rs.Prepare = timings.prepare
		}
		// ADR-098 C11: stamp the RestoreMs (issue #470 / PR #543).
		// vmm.Restore wraps /snapshot/load + waitReady for the
		// snapshot state machine. On a successful restore this is
		// the dominant sub-window of the §6.3 350 ms warm-wake
		// budget; surfacing it on its own histogram lets the §12
		// panel split restore slowness from guest-init slowness.
		// The duration is captured locally; the Wake() caller reads
		// it back via the optional bringUpTimings closure parameter
		// (defined on Wake — non-breaking on internal bringUp).
		restoreStart := time.Now()
		rErr := m.restoreWithAdmission(ctx, lease, nc, req, rs, serviceDiscoveryIP)
		if rErr == nil && timings != nil {
			timings.restoreMs = time.Since(restoreStart).Milliseconds()
		}
		if rErr == nil {
			m.rememberInstanceBacking(req.Instance, req.BaseKey)
			return WakeRestore, nil
		} else {
			if sealed {
				// ADR-733: a cold-booted instance would not be the capture.
				return WakeRestore, fmt.Errorf("sealed crash capture restore: %w", rErr)
			}
			if req.KeepPaused || req.functionMigrationDestination != nil {
				// A paused warm-pool entry must never silently turn into a
				// running cold boot. The scheduler can retry reconciliation;
				// returning the restore error preserves the paused-state
				// contract and lets the normal cleanup release the lease.
				return WakeRestore, fmt.Errorf("warm-pool paused restore: %w", rErr)
			}
			if errors.Is(rErr, errWakeNetwork) {
				// The overlapped wake network failed; a cold boot would
				// need the same namespace (wake_network.go).
				return WakeRestore, rErr
			}
			if errors.Is(rErr, ErrSandboxDiskLow) {
				// The node is below its sandbox free-disk floor: a cold boot
				// would stage the same drive and be refused again. The
				// snapshot is fine, so this is no restore failure; schedd
				// takes the capacity refusal elsewhere.
				return WakeRestore, rErr
			}
			// Fall back to cold boot into the same netns; kill any half-restored VM.
			// The wrapped rErr names the failure mode (vsock dial timeout vs
			// ack-nack vs /snapshot/load failure) so the operator doesn't have
			// to dig through vmm.go to find out why the resume hook fired.
			//
			// PR scale-out readiness (4-PR #2): the desired_/snapshot_
			// fc_version fields are the cross-node diagnostic for the day
			// a snapshot made on node A is loaded on node B. They reach
			// this Warn only when PlanWake returned WakeRestore (which
			// already passed Usable() — FCVersion was equal) AND Restore
			// failed; a pure version mismatch takes the cold-boot path
			// through BootColdBoot below without firing here.
			m.log.Warn("restore failed, falling back to cold boot",
				"instance", req.Instance,
				"err", rErr,
				"slot", lease.Slot,
				"desired_fc_version", m.fcVersion,
				"snapshot_fc_version", req.Snapshot.FCVersion)
			if timings != nil {
				timings.restoreError = rErr.Error()
				if errors.Is(rErr, ErrAfterRestoreHook) {
					timings.restoreFallbackReason = WakeReasonAfterRestoreFailed
				} else if RestoreFailureNodeLocal(rErr) {
					timings.restoreFallbackReason = RestoreFallbackNodeLocal
				}
			}
			m.metrics.ObserveFallback()
			// Issue #1059 / ADR-127: closed-reason counter on the
			// restore-fallback path. Classifies via the typed
			// sentinel + ENOSPC substring match. Note the counter
			// fires for EVERY restore failure regardless of
			// fallback success — operators triaging an
			// ObservedFallback hot-spot need the reason split, not
			// only the cold-boot-fallback rate. nil-safe.
			if m.wakeFailureMetrics != nil {
				reason := ClassifyWakeError(rErr, WakeContext{Snapshot: req.Snapshot, FCVersion: m.fcVersion})
				m.wakeFailureMetrics.WakeFailure("", req.AppID, reason).Inc()
			}
			if killErr := m.vmm.Kill(context.WithoutCancel(ctx), lease); killErr != nil {
				return WakeColdBoot, fmt.Errorf("wake %s: cannot clean failed restore before cold boot: %w", req.Instance, errors.Join(rErr, killErr))
			}
			if keeper, ok := m.vmm.(failedRestoreConsoleKeeper); ok {
				if kept, keepErr := keeper.PreserveFailedRestoreConsole(lease.Instance); keepErr == nil {
					m.log.Warn("fcvm: kept failed restore console", "instance", req.Instance, "path", kept)
				}
			}
			lease = m.beginProcessAttempt(lease)
			m.beginFunctionExecutionBoot(lease, req)
		}
	}

	spec := m.coldBootSpecForWake(nc, req, serviceDiscoveryIP)
	if timings != nil {
		// A check that refused the restore, or accepted one that then
		// failed, delayed this cold boot too.
		spec.Backing = timings.prepare.Backing
	}
	coldBootStartedAt := time.Now()
	coldBootErr := m.bootColdBootWithSources(ctx, lease, spec, req.ArtifactSources)
	if timings != nil {
		timings.coldBootMs = time.Since(coldBootStartedAt).Milliseconds()
	}
	if coldBootErr != nil {
		m.forgetProvenWorker(req.DeploymentID)
		// Issue #1059 / ADR-127: terminal cold-boot failure
		// counter. Distinct from the restore-fallback
		// IncrementAbove because BootColdBoot is reached only
		// after the restore path already failed and fell back
		// — a sustained terminal-cold-boot rate implies the
		// host can't cold-boot at all (lv-fc exhaustion,
		// kernel arg change, jailer chroot corruption). The
		// counter is incremented ONCE per cold-boot terminal,
		// not once per restore-fallback. The classifier gets
		// the same call shape (Snapshot may be nil here).
		if m.wakeFailureMetrics != nil {
			reason := ClassifyWakeError(coldBootErr, WakeContext{FCVersion: m.fcVersion})
			m.wakeFailureMetrics.WakeFailure("", req.AppID, reason).Inc()
		}
		return WakeColdBoot, fmt.Errorf("wake %s: cold boot: %w", req.Instance, coldBootErr)
	}
	m.rememberInstanceBacking(req.Instance, req.BaseKey)
	return WakeColdBoot, nil
}

// bringUpScanCheck — issue #299 admission seam: refuse to bring up
// an instance whose base ext4 staged with a fix-available CRITICAL Grype finding.
//
// Reads the scan sidecar at wire.ScanKeyForBaseKey(baseKey) and
// returns *api.Problem with code = api.CodeScanCritical if the
// fix-available CRITICAL count is greater than zero. This matches runtime-base
// publication's Grype --only-fixed gate while retaining total counts for
// visibility. The sidecar is written by imaged at base-stage time (see
// pkg/imaged/base_stage.go) in lock-step with the digest sidecar —
// a missing sidecar means the base was staged by an imaged that
// predates issue #299 OR the storage backend lost it (a real ops
// hazard); treat both as CRITICAL and refuse the boot. Fail-closed
// here mirrors the imaged-side fail-closed sidecar write
// (CRITICAL=9999 placeholder when Grype is missing) so a Grype
// absence on the imaged side propagates as a refusal on the vmmd
// side — never a silent admit.
//
// Returns nil when storage is nil (no scan check configured — the
// unit tests that don't wire WithStorage take this path). Returns
// nil on a scan sidecar with no fix-available CRITICAL findings; per-severity finding
// counts are forwarded to vmmd's imageScanMetrics counter via
// metricsImageScan so the §12 dashboard sees the per-image
// vulnerability posture, not just the gate result.
//
// Mirrors the cosign LocalVerifier.Verify read-side pattern at
// pkg/cosign/verifier.go:49-104 (StorageBackend.Get → parse → return
// typed error), but runs in vmmd per the issue's gate-placement
// decision rather than in schedd alongside the cosign verifier. The
// gate returns the same Problem shape schedd's engine.go:558-595
// emits (api.NewProblem with HTTP 503), so schedd can render the
// wake-error path with no extra translation layer.
type baseScanSidecar struct {
	Image                string         `json:"image"`
	Findings             map[string]int `json:"findings"`
	FixAvailableFindings map[string]int `json:"fix_available_findings"`
	// FixableCriticalSince is when a scan of this base generation first
	// found a fixable CRITICAL; it starts api.BaseScanCriticalBootGrace.
	// Absent (older imaged) means no grace.
	FixableCriticalSince *time.Time `json:"fixable_critical_since,omitempty"`
}

func (m *Manager) readBaseScan(ctx context.Context, scanKey string) (baseScanSidecar, error) {
	rc, err := m.storage.Get(ctx, scanKey)
	if err != nil {
		return baseScanSidecar{}, err
	}
	defer func() { _ = rc.Close() }()
	var scan baseScanSidecar
	if err := json.NewDecoder(rc).Decode(&scan); err != nil {
		return baseScanSidecar{}, err
	}
	return scan, nil
}

// ensureBaseGeneration adopts the configured generation of a runtime base
// group before admission. The marker makes the steady-state path a local file
// read; only a release reference change streams the base from shared storage.
// It adopts from the generation's own keys, which only releases configured for
// that generation write, and falls back to the legacy logical keys only when
// no release since ADR-20261026181418 published the generation. On
// production-us (2026-10-26) an rc.294 imaged restaged the logical key with
// its own generation after rc.296's pre-stage had published there, and every
// rc.296 cold boot on fsn-2 was refused from then on.
func (m *Manager) ensureBaseGeneration(ctx context.Context, baseKey, scanKey string) error {
	expected := m.baseGenerations[baseKey]
	if expected == "" {
		return nil
	}
	baseCache, baseCacheKey, err := storage.CacheBackendForKey(m.storage, baseKey)
	if err != nil || baseCache == nil {
		return err
	}
	if generation, ok, readErr := baseCache.CachedGeneration(baseCacheKey); readErr != nil {
		return readErr
	} else if ok && generation == expected {
		return nil
	}

	m.baseGenerationMu.Lock()
	defer m.baseGenerationMu.Unlock()
	if generation, ok, readErr := baseCache.CachedGeneration(baseCacheKey); readErr != nil {
		return readErr
	} else if ok && generation == expected {
		return nil
	}
	if m.log != nil {
		m.log.Info("runtime base cache generation refresh started", "base_key", baseKey, "generation", expected)
	}

	// The scan sidecar comes first: imaged publishes it after the base and
	// digest sidecar, so once it names expected the rest of the group is
	// complete. Pulling the large base before this check could otherwise race
	// a publication and combine the previous base with the new sidecars.
	logical, err := baseGroupCacheKeys(m.storage, baseCache, []string{scanKey, baseKey, baseKey + ".digest"})
	if err != nil {
		return err
	}
	generationKey := storagekey.BaseGeneration(baseKey, expected)
	published, err := baseGroupCacheKeys(m.storage, baseCache, []string{wire.ScanKeyForBaseKey(generationKey), generationKey, generationKey + ".digest"})
	if err != nil {
		return err
	}
	source := "generation"
	err = m.adoptBaseScan(ctx, baseCache, scanKey, logical[0], published[0], expected)
	if errors.Is(err, storage.ErrNotFound) {
		// No release since ADR-20261026181418 published this generation. A
		// release before it may have, under the logical keys, which any
		// release could overwrite: adopt them only while their scan names it.
		source, published = "legacy", logical
		err = m.adoptBaseScan(ctx, baseCache, scanKey, logical[0], logical[0], expected)
	}
	if err != nil {
		return err
	}
	for i := 1; i < len(logical); i++ {
		rc, refreshErr := baseCache.RefreshFrom(ctx, logical[i], published[i])
		if refreshErr != nil {
			return fmt.Errorf("refresh runtime base artifact %q: %w", published[i], refreshErr)
		}
		if closeErr := rc.Close(); closeErr != nil {
			return fmt.Errorf("close refreshed runtime base artifact %q: %w", published[i], closeErr)
		}
	}
	// The base marker is the commit record; marking the sidecars first keeps
	// the whole adopted group out of cache eviction, so a later read of the
	// scan never falls through to another release's publication.
	for _, key := range []string{logical[2], logical[0], logical[1]} {
		if err := baseCache.MarkGeneration(key, expected); err != nil {
			return fmt.Errorf("commit runtime base generation: %w", err)
		}
	}
	// ADR-510: identify the refreshed base now, while this admission is
	// already paying for the refresh, rather than in a later restore.
	if path, err := m.resolveBackingFile(baseKey); err == nil {
		if _, err := m.fileDigest(path); err != nil && m.log != nil {
			m.log.Warn("identify refreshed runtime base", "base_key", baseKey, "err", err)
		}
	}
	if m.log != nil {
		m.log.Info("runtime base cache generation refresh completed", "base_key", baseKey, "generation", expected, "source", source)
	}
	return nil
}

func (m *Manager) beginProcessAttempt(lease Lease) Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.processGenerations == nil {
		m.processGenerations = make(map[string]uint64)
	}
	if m.processStartedAt == nil {
		m.processStartedAt = make(map[string]time.Time)
	}
	m.nextProcessGeneration++
	lease.processGeneration = m.nextProcessGeneration
	lease.profileStartedAt = time.Now()
	m.processGenerations[lease.Instance] = lease.processGeneration
	m.processStartedAt[lease.Instance] = lease.profileStartedAt
	delete(m.pendingProcessExits, lease.Instance)
	return lease
}

func (m *Manager) bringUpScanCheck(ctx context.Context, baseKey string) (grace bool, err error) {
	if m.storage == nil {
		return false, nil
	}
	scanKey := wire.ScanKeyForBaseKey(baseKey)
	if err := m.ensureBaseGeneration(ctx, baseKey, scanKey); err != nil {
		m.imageScanMetrics.ObserveBaseScanRefusal(baseKey, "generation_unavailable")
		if m.log != nil {
			m.log.Warn("fcvm: runtime base could not adopt its configured generation", "base", baseKey, "err", err)
		}
		return false, api.NewProblem(http.StatusServiceUnavailable, api.CodeScanCritical,
			"runtime base generation unavailable",
			fmt.Sprintf("runtime base %q could not adopt its configured generation", baseKey))
	}
	scan, readErr := m.readBaseScan(ctx, scanKey)
	reason, gateErr := m.baseScanVerdict(baseKey, scanKey, scan, readErr)
	// The sidecar is read through this node's cache. Another node may since
	// have published a complete scan for the same base (H10-103 left a
	// refusal cached on fsn-3 after fsn-2 rewrote it), so a refusal is
	// re-checked once against the canonical copy before the boot fails.
	if gateErr != nil && m.scanRefresh.do(ctx, scanKey, time.Now(), func(ctx context.Context) bool {
		return m.refreshCachedScan(ctx, baseKey, scanKey)
	}) {
		scan, readErr = m.readBaseScan(ctx, scanKey)
		reason, gateErr = m.baseScanVerdict(baseKey, scanKey, scan, readErr)
	}
	if gateErr != nil {
		m.imageScanMetrics.ObserveBaseScanRefusal(baseKey, reason)
		return false, gateErr
	}
	if reason == baseScanGraceReason {
		m.imageScanMetrics.ObserveBaseScanGraceAdmit(baseKey)
		if m.log != nil {
			m.log.Warn("fcvm: booting a base with a fixable CRITICAL vulnerability inside its grace window",
				"base", baseKey, "critical_since", scan.FixableCriticalSince)
		}
		grace = true
	}
	// Forward per-severity finding counts to the vmmd Prometheus
	// counter. The image label is the OCI ref imaged wrote into
	// the sidecar (defensive empty-string fallback if absent —
	// imaged always populates it in production).
	for sev, n := range scan.Findings {
		m.metricsImageScan(scan.Image, sev, n)
	}
	return grace, nil
}

// baseScanVerdict applies the boot gate to one read of a base's scan sidecar.
// A refusal also returns its wire.BaseScanRefusalReasons reason.
// baseScanGraceReason is baseScanVerdict's reason for a fixable CRITICAL
// admitted inside api.BaseScanCriticalBootGrace.
const baseScanGraceReason = "critical_grace"

func (m *Manager) baseScanVerdict(baseKey, scanKey string, scan baseScanSidecar, readErr error) (string, error) {
	if readErr != nil {
		return "sidecar_missing", api.NewProblem(http.StatusServiceUnavailable, api.CodeScanCritical,
			"scan sidecar missing",
			fmt.Sprintf("scan sidecar missing for base %q at %q; refusing to boot un-scanned ext4 (issue #299)", baseKey, scanKey))
	}
	if expected := m.baseGenerations[baseKey]; expected != "" && !scanNamesConfiguredBase(scan.Image, expected) {
		return "generation_mismatch", api.NewProblem(http.StatusServiceUnavailable, api.CodeScanCritical,
			"scan sidecar generation mismatch",
			fmt.Sprintf("scan sidecar at %q names %q, want configured runtime base %q; refusing to boot (issue #299)", scanKey, scan.Image, expected))
	}
	if _, ok := scan.Findings["CRITICAL"]; !ok {
		return "incomplete", api.NewProblem(http.StatusServiceUnavailable, api.CodeScanCritical,
			"scan sidecar incomplete",
			fmt.Sprintf("scan sidecar at %q has no CRITICAL total; refusing to boot (issue #299)", scanKey))
	}
	gateFindings := scan.FixAvailableFindings
	if gateFindings == nil {
		// Legacy sidecars did not distinguish fixable findings. Preserve
		// their stricter behavior until imaged refreshes them rather than
		// silently weakening admission on an incomplete record.
		gateFindings = scan.Findings
	}
	n, ok := gateFindings["CRITICAL"]
	if !ok {
		return "incomplete", api.NewProblem(http.StatusServiceUnavailable, api.CodeScanCritical,
			"scan sidecar incomplete",
			fmt.Sprintf("scan sidecar at %q has no fix-available CRITICAL total; refusing to boot (issue #299)", scanKey))
	}
	if n > 0 && strings.HasPrefix(baseKey, storagekey.UpstreamBaseKeyPrefix) {
		// ADR-20261205152258: an upstream base is a public image the customer
		// built on, not a Gregale base. Its findings (and a failed scan) are
		// the customer's image's, which boot unrefused when the same bytes sit
		// in a full rootfs; the per-deploy scan reports them. The sidecar must
		// still exist and be complete, so an unscanned base never boots.
		return "", nil
	}
	if n >= wire.BaseScanFailedCount {
		// imaged's placeholder for a scan that failed, not findings (#5709:
		// customers read "9999 fix-available CRITICAL vulnerabilities").
		return "scan_failed", api.NewProblem(http.StatusServiceUnavailable, api.CodeScanCritical,
			api.ScanCriticalTitleScanUnavailable,
			fmt.Sprintf("Gregale could not finish the vulnerability scan of its base image %q, so Gregale will not start instances on it until the scan completes; this is a platform problem, not your code", baseKey))
	}
	if now := time.Now(); n > 0 && scan.FixableCriticalSince != nil && !scan.FixableCriticalSince.After(now) && now.Before(scan.FixableCriticalSince.Add(api.BaseScanCriticalBootGrace)) {
		// Keep serving apps on the base while a patched one is published
		// (deploy-path review P5). schedd refuses a new deployment's prime
		// that comes back with this grace flag.
		return baseScanGraceReason, nil
	}
	if n > 0 {
		// The deploy and wake errors carry this detail to the customer, who
		// cannot rebuild a Gregale runtime base: say whose problem it is.
		return "critical", api.NewProblem(http.StatusServiceUnavailable, api.CodeScanCritical,
			"Fixable CRITICAL vulnerability in base ext4",
			fmt.Sprintf("Gregale's base image %q has %d fix-available CRITICAL vulnerabilities, so Gregale will not start instances on it until a patched base is published; this is a platform problem, not your code", baseKey, n))
	}
	return "", nil
}

// refreshCachedScan replaces this node's cached copy of scanKey with the
// canonical object: for a generation-gated base, its generation's own scan,
// or the legacy logical scan when no release since ADR-20261026181418
// published the generation and the legacy scan still names it. It reports
// false when the key is not cache-backed or no such copy can be read, leaving
// the cached verdict in force.
func (m *Manager) refreshCachedScan(ctx context.Context, baseKey, scanKey string) bool {
	cache, rel, err := storage.CacheBackendForKey(m.storage, scanKey)
	if err != nil || cache == nil {
		return false
	}
	expected := m.baseGenerations[baseKey]
	if expected == "" {
		rc, err := cache.Refresh(ctx, rel)
		return err == nil && rc.Close() == nil
	}
	published, err := baseGroupCacheKeys(m.storage, cache, []string{wire.ScanKeyForBaseKey(storagekey.BaseGeneration(baseKey, expected))})
	if err != nil {
		return false
	}
	rc, err := cache.RefreshFrom(ctx, rel, published[0])
	if errors.Is(err, storage.ErrNotFound) && m.legacyScanNames(ctx, cache, rel, expected) {
		rc, err = cache.RefreshFrom(ctx, rel, rel)
	}
	return err == nil && rc.Close() == nil
}

// Park snapshots a running instance then destroys it, freeing all resident RAM
// (invariant §6.2-4: a parked app's cgroup is gone). The snapshot files are
// written to spec's paths. Returns the snapshot info for schedd/imaged to record.
func (m *Manager) Park(ctx context.Context, instance string, spec SnapshotSpec) (SnapshotInfo, error) {
	info, _, err := m.parkWithCleanupResult(ctx, instance, spec)
	return info, err
}

func (m *Manager) parkWithCleanupResult(ctx context.Context, instance string, spec SnapshotSpec) (SnapshotInfo, bool, error) {
	phases := newParkPhases(time.Now())
	info, cleaned, err := m.parkCapture(ctx, instance, spec, phases)
	phases.report(m.log, instance, err, time.Now())
	return info, cleaned, err
}

// parkCapture is parkWithCleanupResult's body; it marks each phase so a slow
// or failed capture names the step that took the time (prod hunt r72).
func (m *Manager) parkCapture(ctx context.Context, instance string, spec SnapshotSpec, phases *parkPhases) (SnapshotInfo, bool, error) {
	operationCtx, inst, spec, flight, err := m.beginSnapshotFlight(ctx, instance, spec, snapshotTerminal)
	phases.mark("flight", time.Now())
	if err != nil {
		return SnapshotInfo{}, false, fmt.Errorf("park %s: %w", instance, err)
	}
	defer m.finishInstanceFlight(instance, flight)
	if inst.AppTaskOnly {
		return SnapshotInfo{}, false, fmt.Errorf("park %s: app task instances cannot be snapshotted", instance)
	}
	if m.isFrozen(inst) {
		return SnapshotInfo{}, false, fmt.Errorf("park %s: %w", instance, ErrInstanceFrozen)
	}
	// Hold new forwards until teardown and let the ones already at the guest
	// finish before the pause (park_hold.go). Released after cleanup, so a
	// held forward finds the instance gone and is re-routed.
	defer m.holdForwardsForPark(inst)()
	if remaining := m.drainForwardsForPark(operationCtx, inst); remaining > 0 {
		m.log.Warn("park: forwards still in flight at the drain deadline", "instance", instance,
			"forwards", remaining, "drain_s", parkForwardDrainTimeout.Seconds())
	}
	phases.mark("drain", time.Now())
	m.mu.Lock()
	flight.parking = true
	m.mu.Unlock()
	defer m.beginAdoptionOp(instance, adoptionOpPark, spec.StorageKey, spec.VMStateStorageKey)()
	forwards := m.retireHTTPForwards(inst.Lease)
	// Snapshot only after the old bridges have stopped forwarding. Cleanup
	// remains owed even if the caller expires while waiting for that drain.
	if err := m.waitHTTPForwards(ctx, forwards); err != nil {
		destroyErr := m.Destroy(context.WithoutCancel(ctx), instance)
		return SnapshotInfo{}, destroyErr == nil, fmt.Errorf("park %s: drain forwarding: %w", instance, err)
	}
	phases.mark("forwards", time.Now())
	// Stop liveness before pausing/snapshotting. A parked VM is expected to
	// stop answering probes; leaving the loop active through Snapshot lets it
	// race this teardown and report a second failure for the same instance.
	m.DeleteLivenessConsecutiveFailures(instance)
	m.cancelLivenessLoop(instance)
	m.cancelReadinessLoop(instance)
	m.cancelFrameworkReadyLoop(instance)

	// ADR-20261110160000: the capturing guest is torn down right after the
	// snapshot. Reset its off-guest connections first so its peers free the
	// sessions now and every restore wakes with failed sockets, not live ones.
	m.releaseConnectionsBeforeCapture(operationCtx, inst)
	spec.nativeRuntime = m.nativeRuntimeCapture(operationCtx, inst, spec)
	phases.mark("prepare", time.Now())
	info, snapshotErr := m.vmm.Snapshot(operationCtx, inst.Lease, spec)
	info, snapshotErr = checkedNativeSnapshotResult(operationCtx, spec, info, snapshotErr)
	phases.mark("snapshot", time.Now())
	if snapshotErr != nil {
		snapshotErr = fmt.Errorf("snapshot: %w", snapshotErr)
	}
	if snapshotErr == nil && spec.captured != nil {
		spec.captured(operationCtx)
	}
	// Even a failed capture can leave a paused guest. Retain ownership if
	// teardown fails, and never report a successful park before releasing RAM.
	cleanupCtx := context.WithoutCancel(ctx)
	if spec.operatorGeneration != "" {
		var cancel context.CancelFunc
		cleanupCtx, cancel = context.WithTimeout(cleanupCtx, api.OperatorParkCleanupTimeout)
		defer cancel()
	}
	cleanupErr := m.cleanup(cleanupCtx, inst.Lease, inst.Net, inst.WorkloadNames)
	phases.mark("cleanup", time.Now())
	if err := errors.Join(snapshotErr, cleanupErr); err != nil {
		return SnapshotInfo{}, cleanupErr == nil, fmt.Errorf("park %s: %w", instance, err)
	}
	if spec.nativeRuntime == nil && !spec.diskOnly {
		// The native producer already published the backing object exclusively.
		// A sealed park (slice 3d-3) publishes its backing through the sealing
		// store too, as WarmSnapshot does.
		store := m.storage
		if spec.Storage != nil {
			store = spec.Storage
		}
		m.writeSnapshotBackingTo(context.WithoutCancel(ctx), store, instance, spec.StorageKey)
	}
	phases.mark("publish", time.Now())
	m.log.Info("parked", "instance", instance, "mem_bytes", info.MemBytes)
	return info, true, nil
}

// WarmSnapshot (issue #470 / PR #470-FU-A) is the warm-tier
// capture entry point. The flow:
//
//  1. Look up the live Instance by name (caller is the engine's
//     captureWarmSnapshotLocked; the instance is in RUNNING state
//     and the runner is alive and can keep serving requests across
//     the pause window).
//  2. Call vmm.SnapshotKeepAlive (pause + /snapshot/create), resuming
//     immediately after Firecracker finishes the local files and before
//     publishing mem + vmstate through the configured StorageBackend.
//  3. Verify the VM is resumed after publication. ResumeVM treats an
//     already-running VM as success. Manager.live[instance] + cidToID
//     stay intact; the warm path performs no teardown.
//  4. Return the SnapshotInfo the engine writes into the snapshots
//     row (tier='warm').
//
// Qualified Node capture instead keeps the guest paused through publication,
// then recovers all workers' resources under this flight. Failed or cancelled
// captures also recover; unconfirmed recovery seals admission and retires the
// physical VM (ADR-20261018030612).
//
// Ordinary failure path: any error from SnapshotKeepAlive OR ResumeVM is
// surfaced as-is. The engine's captureWarmSnapshotLocked decides
// whether to Destroy the VM and skip the init-tier capture (the
// locked decision in PR-A: yes, destroy on warm failure). The
// Manager itself does NOT touch m.live on the error path — the
// engine owns the destroy so the audit/state-machine transitions
// stay in one place.
func (m *Manager) WarmSnapshot(ctx context.Context, instance string, spec SnapshotSpec) (info SnapshotInfo, retErr error) {
	ctx, inst, spec, flight, err := m.beginSnapshotFlight(ctx, instance, spec, snapshotWarm)
	if err != nil {
		return SnapshotInfo{}, fmt.Errorf("warm_snapshot %s: %w", instance, err)
	}
	retire := false
	defer func() {
		if retire {
			m.failFunctionResources(inst)
		}
		m.finishInstanceFlight(instance, flight)
		// CaptureAdmitted owns an outer authority flight. It joins physical
		// teardown only after ending that flight; retiring here would wait on
		// our own caller. Failed execution admission stays sealed meanwhile.
		if retire && spec.admittedGrant == nil {
			retErr = errors.Join(retErr, m.retireFunctionExecutionOwner(context.WithoutCancel(ctx), inst))
		}
	}()
	if inst.AppTaskOnly {
		return SnapshotInfo{}, fmt.Errorf("warm_snapshot %s: app task instances cannot be snapshotted", instance)
	}
	if m.isFrozen(inst) {
		return SnapshotInfo{}, fmt.Errorf("warm_snapshot %s: %w", instance, ErrInstanceFrozen)
	}
	defer m.beginAdoptionOp(instance, adoptionOpWarmSnapshot, spec.StorageKey, spec.VMStateStorageKey)()
	if m.functionResourcesEnabled(inst) {
		info, err, retire = m.warmFunctionSnapshot(ctx, inst, spec, flight)
	} else {
		spec.nativeRuntime = m.nativeRuntimeCapture(ctx, inst, spec)
		info, err = m.warmSnapshotInstance(ctx, inst, spec)
	}
	if err != nil {
		return SnapshotInfo{}, err
	}
	if spec.nativeRuntime == nil {
		// The native producer already published the backing object exclusively.
		store := m.storage
		if spec.Storage != nil {
			store = spec.Storage
		}
		m.writeSnapshotBackingTo(ctx, store, instance, spec.StorageKey)
	}
	m.log.Info("warm_snapshot", "instance", instance, "mem_bytes", info.MemBytes)
	return info, nil
}

// The caller pins inst with a live flight through publication. Qualification
// capture also holds its original authority and requires a durable backing
// sidecar before recording completion.
func (m *Manager) warmSnapshotInstance(ctx context.Context, inst *Instance, spec SnapshotSpec) (SnapshotInfo, error) {
	instance := inst.Lease.Instance
	spec.ResumeBeforePublish = true
	restartProbes := m.pauseMeasuredSnapshotProbes(ctx, inst, spec)
	resumed := false
	defer func() { restartProbes(resumed) }()
	info, err := m.vmm.SnapshotKeepAlive(ctx, inst.Lease, spec)
	info, err = checkedNativeSnapshotResult(ctx, spec, info, err)
	if spec.nativeRuntime != nil {
		// The native producer owns its one-shot resume and never replays an
		// uncertain effect (ADR 20261022184951). A failed capture is not
		// resumed here; the engine destroys a VM whose warm capture failed.
		if err != nil {
			return SnapshotInfo{}, fmt.Errorf("warm_snapshot %s: snapshot: %w", instance, err)
		}
		resumed = true
		return info, ctx.Err()
	}
	if err != nil {
		// A failure before the early resume may leave the VM paused;
		// a publication failure occurs after it is already running.
		// ResumeVM is idempotent across both cases.
		if cancelled := ctx.Err(); cancelled != nil {
			return SnapshotInfo{}, errors.Join(err, cancelled)
		}
		if rerr := m.resumeWithRehearsalNetwork(ctx, inst); rerr != nil {
			return SnapshotInfo{}, fmt.Errorf("warm_snapshot %s: %w", instance, errors.Join(err, fmt.Errorf("resume after snapshot failure: %w", rerr)))
		}
		resumed = true
		return SnapshotInfo{}, fmt.Errorf("warm_snapshot %s: snapshot: %w", instance, err)
	}
	if err := ctx.Err(); err != nil {
		return SnapshotInfo{}, err
	}
	if err := m.resumeWithRehearsalNetwork(ctx, inst); err != nil {
		return SnapshotInfo{}, fmt.Errorf("warm_snapshot %s: resume: %w", instance, err)
	}
	if err := ctx.Err(); err != nil {
		return SnapshotInfo{}, err
	}
	resumed = true
	return info, nil
}

// WaitBuilderReady waits for the vmmd-owned builder handoff marker. It is an
// optional VMM capability so test VMMs and older embedders keep the existing
// interface while the builderd warm transport rolls out.
func (m *Manager) WaitBuilderReady(ctx context.Context, instance string, deadline time.Duration) (bool, int32, error) {
	if m == nil || m.vmm == nil {
		return false, 0, fmt.Errorf("wait builder ready %s: nil vmm", instance)
	}
	waiter, ok := m.vmm.(interface {
		WaitBuilderReady(context.Context, string, time.Duration) (bool, int32, error)
	})
	if !ok {
		return false, 0, fmt.Errorf("wait builder ready %s: unsupported", instance)
	}
	return waiter.WaitBuilderReady(ctx, instance, deadline)
}

// DeleteWarmSnapshot removes builder warm-tier storage objects. The VMM owns
// the configured StorageBackend, so builderd never reaches into vmmd's local
// cache or remote registry directly.
func (m *Manager) DeleteWarmSnapshot(ctx context.Context, storageKey, vmstateStorageKey string) error {
	if m == nil || m.vmm == nil {
		return fmt.Errorf("delete warm snapshot: nil vmm")
	}
	deleter, ok := m.vmm.(interface {
		DeleteWarmSnapshot(context.Context, string, string) error
	})
	if !ok {
		return fmt.Errorf("delete warm snapshot: unsupported")
	}
	return deleter.DeleteWarmSnapshot(ctx, storageKey, vmstateStorageKey)
}

// SnapshotKeepAlive pauses and snapshots a live instance without destroying
// its VM, for the cross-node migration prepare phase. Unlike WarmSnapshot,
// this method deliberately leaves the VM paused until ResumeVM or Destroy is
// called by the migration lease owner. Liveness is stopped while the guest is
// paused so the monitor cannot turn a successful handoff into a false failure.
// On a snapshot error the VM is resumed best-effort because no migration lease
// has been returned to the caller yet.
func (m *Manager) SnapshotKeepAlive(ctx context.Context, instance string, spec SnapshotSpec) (SnapshotInfo, error) {
	if m == nil {
		return SnapshotInfo{}, fmt.Errorf("snapshot_keep_alive %s: nil manager", instance)
	}
	ctx, inst, spec, flight, err := m.beginSnapshotFlight(ctx, instance, spec, snapshotMigration)
	if err != nil {
		return SnapshotInfo{}, fmt.Errorf("snapshot_keep_alive %s: %w", instance, err)
	}
	defer m.finishInstanceFlight(instance, flight)
	if err := m.checkFinancialComputeBypass(ctx, inst.AppID); err != nil {
		return SnapshotInfo{}, err
	}
	if inst.AppTaskOnly {
		return SnapshotInfo{}, fmt.Errorf("snapshot_keep_alive %s: app task instances cannot be snapshotted", instance)
	}
	defer m.beginAdoptionOp(instance, adoptionOpSnapshot, spec.StorageKey, spec.VMStateStorageKey)()
	if m.isFrozen(inst) {
		return SnapshotInfo{}, fmt.Errorf("snapshot_keep_alive %s: %w", instance, ErrInstanceFrozen)
	}
	if m.vmm == nil {
		return SnapshotInfo{}, fmt.Errorf("snapshot_keep_alive %s: nil vmm", instance)
	}
	forwards := m.retireHTTPForwards(inst.Lease)
	if err := m.waitHTTPForwards(ctx, forwards); err != nil {
		m.reopenHTTPForwards(inst)
		return SnapshotInfo{}, fmt.Errorf("snapshot_keep_alive %s: drain forwarding: %w", instance, err)
	}
	m.DeleteLivenessConsecutiveFailures(instance)
	m.cancelLivenessLoop(instance)
	m.cancelReadinessLoop(instance)
	m.cancelFrameworkReadyLoop(instance)
	info, err := m.vmm.SnapshotKeepAlive(ctx, inst.Lease, spec)
	info, err = checkedNativeSnapshotResult(ctx, spec, info, err)
	if err == nil {
		// The source stays paused for the lease owner. Record that before
		// the prepare answers: a successor that took the pause for a quiet
		// one would resume it beside the destination (adoption ADR §3).
		err = m.recordMigrationPause(instance, inst)
	}
	if err == nil {
		// The migration destination verifies this capture's backing identity
		// like any restore (ADR-510). Without it every live migration was
		// refused and cold-booted on the destination (H5-12).
		m.writeSnapshotBacking(ctx, instance, spec.StorageKey)
		return info, nil
	}
	// Preserve best-effort recovery after an expired RPC, but let Destroy
	// cancel and join that recovery through the same registered flight.
	resumeCtx, cancel := context.WithTimeout(flight.recoveryCtx, 5*time.Second)
	defer cancel()
	if cancelled := resumeCtx.Err(); cancelled != nil {
		return SnapshotInfo{}, errors.Join(err, cancelled)
	}
	resumeErr := m.resumeWithRehearsalNetwork(resumeCtx, inst) //nolint:contextcheck // The registered flight recovery context outlives the RPC and is cancelled and joined by Destroy.
	if resumeErr != nil {
		return SnapshotInfo{}, fmt.Errorf("snapshot_keep_alive %s: %w", instance,
			errors.Join(err, fmt.Errorf("resume after snapshot failure: %w", resumeErr)))
	}
	if cancelled := resumeCtx.Err(); cancelled != nil {
		return SnapshotInfo{}, errors.Join(err, cancelled)
	}
	m.reopenHTTPForwards(inst)
	m.startLivenessLoop(context.WithoutCancel(ctx), instance, inst.Lease.Slot, inst.LivenessProbe)
	m.startReadinessLoop(context.WithoutCancel(ctx), instance, inst.Lease.Slot, inst.ReadinessProbe)
	m.startFrameworkReadyLoop(context.WithoutCancel(ctx), instance)
	return SnapshotInfo{}, fmt.Errorf("snapshot_keep_alive %s: snapshot: %w", instance, err)
}

// TriggerExtensionHook forwards a host-initiated lifecycle notification to a
// live guest when the configured VMM supports the extension transport. It is
// an optional capability so older/test VMM implementations remain valid.
func (m *Manager) TriggerExtensionHook(ctx context.Context, instance, phase string, metadata map[string]string) error {
	if m == nil || m.vmm == nil {
		return fmt.Errorf("extension_hook %s: nil vmm", instance)
	}
	m.mu.Lock()
	inst, ok := m.live[instance]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("extension_hook %s: not live", instance)
	}
	hooker, ok := m.vmm.(interface {
		TriggerExtensionHook(context.Context, Lease, string, map[string]string) error
	})
	if !ok {
		return fmt.Errorf("extension_hook %s: unsupported", instance)
	}
	return hooker.TriggerExtensionHook(ctx, inst.Lease, phase, metadata)
}

// ImageHealthcheckRequiredFor reads the stored boot contract for warm-resume
// acknowledgement. A caller cannot upgrade an older instance by setting a flag.
func (m *Manager) ImageHealthcheckRequiredFor(instance string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.live[instance]
	return inst != nil && inst.ImageHealthcheckRequired
}

// ResumeVM resumes a migration-prepared instance and restarts its liveness
// monitor. It is idempotent at the VMM layer, which lets cancel and lease
// expiry safely race with a late acknowledgement.
func (m *Manager) ResumeVM(ctx context.Context, instance string) error {
	if m == nil {
		return fmt.Errorf("resume_vm %s: nil manager", instance)
	}
	ctx, inst, flight, err := m.beginLiveInstanceFlight(ctx, instance)
	if err != nil {
		return fmt.Errorf("resume_vm %s: %w", instance, err)
	}
	defer m.finishInstanceFlight(instance, flight)
	if err := m.checkLiveAdmission(ctx, inst); err != nil {
		return err
	}
	if inst.runtimeAdmissionReceipt.Binding.ProtocolVersion != 0 {
		return runtimeadmission.ErrUnavailable
	}
	if inst.AppTaskOnly {
		return fmt.Errorf("resume_vm %s: app task instances are never resumable", instance)
	}
	if m.vmm == nil {
		return fmt.Errorf("resume_vm %s: nil vmm", instance)
	}
	return m.resumeAndProbe(ctx, "resume_vm", inst, false)
}

// resumeAndProbe resumes a paused guest, runs the resume hook and image
// healthcheck its stored boot contract requires, and restarts its probes.
// runResumeHook also runs the resume hook, and with it the app's
// after_restore callback, when no healthcheck requires it. A resumed guest
// is no longer frozen (ADR-1151). The caller holds the instance flight.
func (m *Manager) resumeAndProbe(ctx context.Context, op string, inst *Instance, runResumeHook bool) error {
	instance := inst.Lease.Instance
	if err := m.resumeWithRehearsalNetwork(ctx, inst); err != nil {
		return fmt.Errorf("%s %s: %w", op, instance, err)
	}
	m.mu.Lock()
	wasSpare := inst.warmSpare
	inst.migrationPaused, inst.warmSpare = false, false
	m.mu.Unlock()
	m.clearFrozen(inst) // Rewrites the adoption block, clearing all three.
	// Once vmmd no longer reports the guest frozen, forwards go through its
	// bridges: reopen their frozen gates now, not after the resume hook and
	// healthcheck, or those seconds would refuse them as instance_frozen.
	m.reopenBridges(context.WithoutCancel(ctx), instance)

	if inst.ImageHealthcheckRequired {
		checker, ok := m.vmm.(interface {
			WaitImageHealthcheck(context.Context, Lease, int) error
		})
		if !ok {
			return fmt.Errorf("%s %s: image healthcheck capability unavailable", op, instance)
		}
		if err := m.resumeHookWithNetwork(ctx, inst, func(ctx context.Context) error {
			return m.vmm.TriggerResumeHook(withResumeIdentity(ctx, inst.resumeIdentity), inst.Lease, time.Now().UnixNano())
		}); err != nil {
			return fmt.Errorf("%s %s: resume hook: %w", op, instance, err)
		}
		if err := checker.WaitImageHealthcheck(ctx, inst.Lease, inst.StartupDeadlineS); err != nil {
			return err
		}
	} else if runResumeHook {
		if err := m.resumeHookWithNetwork(ctx, inst, func(ctx context.Context) error {
			return m.vmm.TriggerResumeHook(withResumeIdentity(ctx, inst.resumeIdentity), inst.Lease, time.Now().UnixNano())
		}); err != nil {
			return fmt.Errorf("%s %s: resume hook: %w", op, instance, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s %s: %w", op, instance, err)
	}
	if wasSpare {
		// A warm-pool spare was restored from a snapshot and kept paused; it
		// holds the capture's sockets (ADR-20261110160000).
		m.releaseInheritedConnections(ctx, inst.Lease, false)
	}
	m.reopenHTTPForwards(inst)
	m.startLivenessLoop(context.WithoutCancel(ctx), instance, inst.Lease.Slot, inst.LivenessProbe)
	m.startReadinessLoop(context.WithoutCancel(ctx), instance, inst.Lease.Slot, inst.ReadinessProbe)
	m.startFrameworkReadyLoop(context.WithoutCancel(ctx), instance)
	return nil
}

// Destroy stops an instance and releases all its resources. Idempotent: an
// unknown instance is a no-op (already gone). App-VM callers use this; builder
// VMs use DestroyWithExport to surface the build's exit code and copy out
// produced artifacts.
func (m *Manager) Destroy(ctx context.Context, instance string) error {
	_, err := m.DestroyWithExport(ctx, instance, "")
	return err
}

// SignalAndKill joins the original teardown result. Failed cleanup retains the
// complete resource identity, preventing a replacement or resumed guest.
func (m *Manager) SignalAndKill(ctx context.Context, instance string, signal syscall.Signal, grace time.Duration) (killSignalSent bool, exitCode int32, err error) {
	if builder, killed, code, interruptErr := m.interruptExportingBuilder(ctx, instance); builder {
		return killed, code, interruptErr
	}
	flight, owner, err := m.beginInstanceTeardown(ctx, instance, "")
	if err != nil {
		return false, 0, err
	}
	if !owner {
		return flight.killSignal, int32(flight.exitCode), flight.err
	}
	// A quiet-paused guest (ADR-1151) cannot act on the signal. The stop is
	// registered now, so the pause pass will not pause it again.
	m.quietResumeBestEffort(ctx, instance)
	interruptOnly := false
	defer func() { m.finishInstanceTeardown(instance, flight, int(exitCode), killSignalSent, interruptOnly, err) }()
	joinedOperation := m.hasInstanceOperation(instance)
	if err = m.joinForTeardown(ctx, instance); err != nil {
		return false, 0, err
	}
	if builder, killed, code, interruptErr := m.interruptExportingBuilder(ctx, instance); builder {
		interruptOnly = true
		return killed, code, interruptErr
	}
	inst := m.teardownIdentity(instance)
	if inst == nil {
		if m.nativeVMM() != nil {
			code, retireErr := m.retireUnknownNative(ctx, instance, "")
			return false, int32(code), retireErr
		}
		if joinedOperation {
			return false, 0, nil
		}
		return m.vmm.SignalAndKill(ctx, Lease{Instance: instance}, signal, grace)
	}
	m.retireHTTPForwards(inst.Lease)
	m.retainCleanup(inst.Lease, inst.Net, inst.WorkloadNames)
	// A completed teardown retires the record; a failed one keeps this
	// intent so a successor resumes it (adoption ADR §3).
	m.beginAdoptionOp(instance, adoptionOpStop)
	if signaler, supported := m.vmm.(interface {
		SignalJob(context.Context, Lease, syscall.Signal, time.Duration) (bool, int32, error)
	}); supported && stopSignalsGuest(inst, m.isFrozen(inst)) {
		killSignalSent, exitCode, err = signaler.SignalJob(ctx, inst.Lease, signal, grace)
	} else if m.isFrozen(inst) {
		// A frozen guest (ADR-1151) cannot act on a signal, so the grace
		// period would only delay the kill. Signal 0 with no grace is the
		// immediate SIGKILL.
		killSignalSent, exitCode, err = m.vmm.SignalAndKill(ctx, inst.Lease, 0, 0)
	} else {
		killSignalSent, exitCode, err = m.vmm.SignalAndKill(ctx, inst.Lease, signal, grace)
	}
	cleanupErr := m.cleanup(context.WithoutCancel(ctx), inst.Lease, inst.Net, inst.WorkloadNames)
	return killSignalSent, exitCode, errors.Join(err, cleanupErr)
}

// DestroyWithExport preserves the first teardown owner's export target and
// result for concurrent callers, while confirmed cleanup owns lease release.
func (m *Manager) DestroyWithExport(ctx context.Context, instance, exportDir string) (exitCode int, err error) {
	var flight *instanceTeardownFlight
	for {
		var owner bool
		flight, owner, err = m.beginInstanceTeardown(ctx, instance, exportDir)
		if err != nil {
			return 0, err
		}
		if owner {
			break
		}
		if flight.interruptOnly {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			continue
		}
		if flight.exportDir != exportDir {
			return 0, fmt.Errorf("manager: instance %s teardown export target differs", instance)
		}
		return flight.exitCode, flight.err
	}
	defer func() { m.finishInstanceTeardown(instance, flight, exitCode, false, false, err) }()
	return m.destroyWithReservation(ctx, context.WithoutCancel(ctx), instance, exportDir)
}

// The caller retains the teardown reservation through all physical checks.
func (m *Manager) destroyWithReservation(ctx, cleanupCtx context.Context, instance, exportDir string) (exitCode int, err error) {
	joinedOperation := m.hasInstanceOperation(instance)
	if err = m.joinForTeardown(ctx, instance); err != nil {
		return 0, err
	}
	inst := m.teardownIdentity(instance)
	if inst == nil {
		if m.nativeVMM() != nil {
			return m.retireUnknownNative(ctx, instance, exportDir)
		}
		if joinedOperation {
			return 0, nil
		}
		return m.vmm.DestroyWithExport(ctx, Lease{Instance: instance}, exportDir)
	}
	m.retireHTTPForwards(inst.Lease)
	// The VMM lets a builder run to its own exit (builderd waits for a build
	// with this call), so the guest keeps its DNS grants until it exits
	// (ADR-373). A retried teardown has no running guest to wait for.
	m.mu.Lock()
	inst.awaitingExit = (exportDir != "" || inst.Lease.IsBuilder) && m.pendingCleanup[instance] == nil
	m.mu.Unlock()
	m.retainCleanup(inst.Lease, inst.Net, inst.WorkloadNames)
	// A completed teardown retires the record; a failed one keeps this
	// intent so a successor resumes it (adoption ADR §3).
	m.beginAdoptionOp(instance, adoptionOpStop)
	m.releaseConnectionsBeforeDestroy(ctx, inst, exportDir)
	exitCode, destroyErr := m.vmm.DestroyWithExport(ctx, inst.Lease, exportDir)
	m.mu.Lock()
	inst.awaitingExit = false // Teardown proper refuses grants from here.
	m.mu.Unlock()
	cleanupErr := m.cleanup(cleanupCtx, inst.Lease, inst.Net, inst.WorkloadNames)
	if err = errors.Join(destroyErr, cleanupErr); err != nil {
		return exitCode, err
	}
	m.log.Info("destroyed", "instance", instance, "exit_code", exitCode)
	return exitCode, nil
}

// LiveCount reports how many instances the Manager currently tracks.
func (m *Manager) LiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.live)
}

// LiveInstances returns a snapshot copy of the Manager's live map,
// keyed by instance name. The returned map is a fresh copy taken
// under m.mu, so concurrent Destroy / Wake updates do not race the
// caller's iteration. Used by metal tests (issue #554 / ADR-069
// follow-up: pkg/fcvm/sidecar_metal_test.go) that need to look up a
// just-ColdBooted instance by name from outside the Manager's hot
// path; production code should prefer the targeted accessors
// (InstanceByCID, InstanceAppID, InstanceDeploymentIDAndAppID).
//
// Returns nil when no instances are live.
func (m *Manager) LiveInstances() map[string]*Instance {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.live) == 0 {
		return nil
	}
	out := make(map[string]*Instance, len(m.live))
	for id, inst := range m.live {
		out[id] = inst
	}
	return out
}

// AppInstanceIDs returns the ids of the ordinary app VMs this Manager runs.
// Builder, execution, app-task, qualification, job and warm-pool VMs settle
// through their own lifecycles and are left out. vmmd's live-VM reap uses it
// to find VMs that outlived their instance row (production-us hunt #9,
// H9-171).
func (m *Manager) AppInstanceIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.live))
	for id, inst := range m.live {
		if inst == nil || inst.Lease.IsBuilder || inst.ExecutionOnly || inst.AppTaskOnly ||
			inst.QualificationOnly || inst.IsJob || inst.Paused {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// LastLivenessDestroyAtForDeployment (issue #554 closure /
// ADR-078 cooldown gate, code review #725 finding F1) returns the
// most recent ReportLivenessFailed stamp for the named deployment,
// or the zero time if no destroy has been recorded. The cmd/vmmd
// liveness_recv loop reads this on every tick (keyed on the
// cold-boot replacement's deploymentID, which inherits across
// wakes because schedd threads it into the new Instance row at
// CreateInstance) and short-circuits fires within
// cfg.CooldownSeconds. The read is under m.mu; the stamp side is
// too (see ReportLivenessFailed). Returns zero time on a nil
// receiver or unknown deployment so the gate's bypass branch
// fires cleanly on cold-boot and on the legacy pre-PR-B path
// (no deployment_id on the wire).
//
// The previous design keyed on instanceID via the dying Instance's
// LastLivenessDestroyAt field. That was structurally broken in
// production: Park deletes the live-map entry, the cold-boot
// replacement carries a fresh zero-valued Instance{}, and the gate
// was a no-op. Keying on deploymentID survives the cold-boot
// because schedd's CreateInstance threads deploymentID into the
// new Instance row and Wake stamps it onto the live record at
// BringUp.
func (m *Manager) LastLivenessDestroyAtForDeployment(deploymentID string) time.Time {
	if m == nil || deploymentID == "" {
		return time.Time{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cooldownByDeployment[deploymentID]
}

// SetInstanceSidecarsForTest is a test-only seam that records the sidecars a
// RegisterInstanceForTest instance was booted with, so the cmd/vmmd guest
// event receiver tests can exercise InstanceSidecarOwner. Production code
// MUST NOT call this; Wake sets the names from the boot request.
func (m *Manager) SetInstanceSidecarsForTest(instanceID string, sidecars ...string) *Manager {
	if m == nil {
		return m
	}
	specs := make([]WorkloadSpec, 0, len(sidecars))
	for _, name := range sidecars {
		specs = append(specs, WorkloadSpec{Name: name})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst := m.live[instanceID]; inst != nil {
		inst.WorkloadNames = workloadNamesFor(specs)
	}
	return m
}

// RegisterInstanceForTest is a test-only seam that injects an
// instance into the live map so cooldown / liveness unit tests
// (cmd/vmmd/liveness_recv_test.go) can drive
// Manager.LastLivenessDestroyAtForDeployment without going through
// the full BringUp path. The BringUp path requires Runner + VMM +
// real netns which a unit test doesn't have. The function name is
// verbose on purpose — production code MUST NOT call this.
// Returns the manager for chaining.
//
// `deploymentID` is the deployments.id that the cold-boot
// replacement would inherit; the stamp lives at
// cooldownByDeployment[deploymentID], not on the Instance, so the
// stamp survives the test's Register→SetLivenessDestroy sequence
// even if the Instance is replaced. Empty deploymentID skips the
// stamp seam (legacy pre-PR-B path is also exempt). Two optional identity
// values set app_id and account_id for workload-identity receiver tests.
func (m *Manager) RegisterInstanceForTest(instanceID, deploymentID string, identity ...string) *Manager {
	if m == nil {
		return m
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.live == nil {
		m.live = map[string]*Instance{}
	}
	if m.cooldownByDeployment == nil {
		m.cooldownByDeployment = map[string]time.Time{}
	}
	if _, ok := m.live[instanceID]; !ok {
		m.live[instanceID] = &Instance{DeploymentID: deploymentID}
	} else if deploymentID != "" {
		// Update the DeploymentID on an existing entry so the
		// test-side stamp matches the test-side loop's read key.
		m.live[instanceID].DeploymentID = deploymentID
	}
	if len(identity) >= 2 {
		m.live[instanceID].AppID = identity[0]
		m.live[instanceID].AccountID = identity[1]
	}
	return m
}

// RegisterContainedInstanceForTest registers a live instance whose rehearsal
// containment is installed for runID. Test-only by naming convention.
func (m *Manager) RegisterContainedInstanceForTest(instanceID, deploymentID, appID, accountID, runID string) *Manager {
	m = m.RegisterInstanceForTest(instanceID, deploymentID, appID, accountID)
	if m == nil {
		return m
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.live[instanceID].Net.RehearsalRunID = runID
	return m
}

// SetLastLivenessDestroyAtForDeployment is a test-only seam that
// stamps Manager.cooldownByDeployment[deploymentID] = t. Mirrors
// the production ReportLivenessFailed side effect without driving
// the schedd relay. Test-only by naming convention. Empty
// deploymentID is a no-op so a test that forgets to register the
// deployment fails closed (no stamp → gate bypasses, no false
// short-circuit).
func (m *Manager) SetLastLivenessDestroyAtForDeployment(deploymentID string, t time.Time) {
	if m == nil || deploymentID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cooldownByDeployment == nil {
		m.cooldownByDeployment = map[string]time.Time{}
	}
	m.cooldownByDeployment[deploymentID] = t
}

// SnapshotLive returns a copy of the (instanceID, vethHost) map
// for every live instance. The vmmd network_poller (ADR-046)
// uses this to read the kernel byte counter for each instance
// without keeping its own mirror of `m.live` in sync — the
// returned map is a fresh copy taken under m.mu, so concurrent
// Destroy / Wake updates do not race the poller's iteration.
//
// Empty map (not nil) when no instances are live, matching the
// meter_egress_adapter's `for instID, veth := range snapshot`
// idiom. instanceIDs are the strings the schedd speaks; vethHosts
// are the host-side veth names the kernel counter lives under.
func (m *Manager) SnapshotLive() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.live))
	for id, inst := range m.live {
		if inst == nil {
			continue
		}
		out[id] = inst.Net.VethHost
	}
	return out
}

// SnapshotLiveHostIPs returns a copy of the instance-to-host-IP map used by
// compute-side conntrack attribution. The map is intentionally separate from
// SnapshotLive, whose values are veth names for byte telemetry.
func (m *Manager) SnapshotLiveHostIPs() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.live))
	for id, inst := range m.live {
		if inst == nil || !inst.Lease.HostIP.IsValid() {
			continue
		}
		out[id] = inst.Lease.HostIP.String()
	}
	return out
}

// LeasedCount reports how many allocator slots are held. After a clean teardown
// of everything, LiveCount and LeasedCount must both be zero — the leak check.
func (m *Manager) LeasedCount() int { return m.alloc.InUse() }

// ExportDirFor returns the host export dir registered for an instance at
// Wake/ColdBoot time (M6 builder VMs only). Returns "" for unknown or app VMs.
// The caller MUST treat the returned path as opaque — it's a host directory
// the goroutine that called Wake chose, and it survives only until the
// instance is removed (DestroyWithExport).
func (m *Manager) ExportDirFor(instance string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.exportDirs[instance]
}

// InstancePID delegates to the underlying VMM. M8 §11: the
// SeccompStatus gRPC handler reads /proc/<pid>/status to verify
// the jailer default seccomp filter is in place. The method is
// defined on the VMM interface itself (not as a Manager-owned
// lookup) because the PID is private to JailerVMM — propagating
// it through Manager would just bounce a return value. The
// Manager-to-VMM hop is one level of indirection, but it's the
// hop that keeps JailerVMM's bookkeeping internal.
func (m *Manager) InstancePID(instance string) (int, bool) {
	return m.vmm.InstancePID(instance)
}

// LogRing delegates to the underlying VMM (issue #254 / Move 4). The
// Manager-to-VMM hop is one level of indirection, same as InstancePID,
// because the ring is private to JailerVMM. Returns nil for instances
// that are not alive on this vmmd; the vmmdgrpc handler maps nil to
// NotFound without a separate liveness check.
func (m *Manager) LogRing(instance string) *logbuf.Ring {
	return m.vmm.LogRing(instance)
}

// BridgeCredential returns the unprivileged uid and gid an instance's bridge
// runs as (BridgeUIDForJailUID of its lease). ok is false for an instance
// that is not live, so a bridge is never started for a lease that has gone.
func (m *Manager) BridgeCredential(instance string) (uid, gid int, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, live := m.live[instance]
	if !live {
		return 0, 0, false
	}
	uid, ok = BridgeUIDForJailUID(inst.Lease.UID)
	if !ok {
		return 0, 0, false
	}
	return uid, uid, true
}

// NetnsFor returns the network namespace name (fc-<instance>) the
// Manager bound to this instance at Wake time, plus a boolean that
// reports whether the instance is currently live. Empty string +
// false for unknown instances. The vmmd ForwardHTTP handler
// (pkg/vmmdgrpc/forward.go, issue #98 / ADR-028) uses this to nsenter
// the per-instance netns and dial netns.GuestIP:netns.AppPort on the
// inner side. The boolean is the only race-free liveness signal:
// callers should not try to look the instance up in `m.live`
// directly because Destroy removes the entry.
func (m *Manager) NetnsFor(instance string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok {
		if inst = m.restoredQualificationTargetLocked(instance); inst == nil {
			return "", false
		}
	}
	return inst.Lease.Netns, true
}

// restoredQualificationTargetLocked returns a restored qualification target
// from the private registry. It stays out of the serving index, but its
// isolated smoke must reach it the way a source candidate's does (ADR
// 20261023093000). Held qualification Jobs stay unreachable. Caller holds m.mu.
func (m *Manager) restoredQualificationTargetLocked(instance string) *Instance {
	inst := m.qualificationInstances[instance]
	if inst == nil || !inst.QualificationOnly || inst.Method != WakeRestore || inst.IsJob {
		return nil
	}
	return inst
}

// operatorBundleSnapshot returns a copy of the current
// operator-bundle slice under the read lock so callers can
// safely merge it into a Wake or live-patch path without
// worrying about concurrent SetEgressOperatorBundle calls.
// Issue #679 / PR-A.
func (m *Manager) operatorBundleSnapshot() []netip.Prefix {
	m.operatorBundleMu.RLock()
	defer m.operatorBundleMu.RUnlock()
	if len(m.operatorBundle) == 0 {
		return nil
	}
	out := make([]netip.Prefix, len(m.operatorBundle))
	copy(out, m.operatorBundle)
	return out
}

// SetEgressOperatorBundle installs the operator-bundle CIDRs
// (issue #679 / PR-A) and patches every live netns whose
// effective allowlist differs. Thread-safe; briefly under
// m.mu to snapshot targets; release before nft exec. The
// patch reuses UpdateEgressAllowlist's per-netns argv builders
// + applyOneInstancePatch code path.
//
// cidrs MUST already be sorted + dedup'd — the loader
// (cmd/vmmd/egress_bundle.go::LoadEgressBundle) is
// responsible. Empty slice reverts each netns to its per-app
// slice (the merge becomes a no-op; if prior was merged, patch
// with just per-app). Operators can ALWAYS subtract reachability
// by editing the bundle file to remove a CIDR and SIGHUPing.
//
// The per-app slice is read from m.perAppAllowlist (the
// authoritative cache populated by Wake and UpdateEgressAllowlist
// BEFORE the operator-bundle merge). Reading from
// inst.Net.EgressAllowlist would re-merge the previous operator
// bundle on top of the new one — wrong — so the per-app cache is
// the only correct source. Apps that have never been seen by
// Wake (AppID == "" instances) are skipped; they don't have a
// per-app slice to merge with.
//
// nil-safe on m (a Manager constructed without ever calling
// SetEgressOperatorBundle takes the empty path → noop for
// empty input).
func (m *Manager) SetEgressOperatorBundle(cidrs []netip.Prefix) {
	m.operatorBundleMu.Lock()
	m.operatorBundle = cidrs
	m.operatorBundleMu.Unlock()

	// Snapshot application identities only. Each tenant projection is reread
	// after taking that app's gate so an intervening update cannot be undone.
	m.perAppAllowlistMu.RLock()
	appIDs := make([]string, 0, len(m.perAppAllowlist))
	for appID := range m.perAppAllowlist {
		appIDs = append(appIDs, appID)
	}
	m.perAppAllowlistMu.RUnlock()

	if len(appIDs) == 0 {
		return
	}
	for _, appID := range appIDs {
		if err := m.reapplyAppEgressOperatorBundle(context.Background(), appID); err != nil {
			m.log.Warn("fcvm: SetEgressOperatorBundle patch failed; live netns may be stale until next reconcile",
				"app_id", appID, "err", err)
		}
	}
}

// SetStaticEgressIPAliases (ADR-119) installs the operator-side
// alias set on br-tenants so the kernel accepts the customer's
// IP as a source on this host. The renderer emits the per-VM
// SNAT rule at Wake time and on UpdateStaticEgressIP; the alias
// is what makes the rule work end-to-end (the kernel rejects
// SNAT-to-an-unbound-IP at nft install time on most distros).
//
// The set is replaced wholesale: the diff between the incoming
// entries and the prior set drives `ip addr add` (new) and
// `ip addr del` (removed). An unchanged set is a no-op. The
// per-app pairing is logged at Debug so an operator can verify
// the SIGHUP reload.
//
// Idempotent: re-invoking with the same entries is a no-op. A
// call with no entries clears every alias (the "rotate to /0"
// path). Failures are Warned and the prior alias set stays
// live — a transient `ip addr` error never silently strips a
// customer's static IP.
//
// ADR-119 calls this out as the single-node v1 path: each
// control-plane node owns its own bridge. Multi-host placement
// pin is a follow-up ADR.
func (m *Manager) SetStaticEgressIPAliases(entries []StaticEgressIPEntry) {
	// Normalise: appID → IP map. The TOML loader already
	// enforces last-wins per app_id, so a plain copy is the
	// canonical shape.
	want := make(map[string]netip.Addr, len(entries))
	for _, e := range entries {
		want[e.AppID] = e.IP
	}

	m.staticEgressAliasesMu.Lock()
	m.staticEgressAliasesManaged = true
	defer m.staticEgressAliasesMu.Unlock()
	m.staticEgressAliasAccounts = make(map[string]string, len(entries))
	for _, e := range entries {
		m.staticEgressAliasAccounts[e.AppID] = e.AccountID
	}
	if m.staticEgressAliasIPs == nil {
		m.staticEgressAliasIPs = make(map[netip.Addr]bool)
	}
	aliasCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if m.captureRunner != nil {
		if output, err := m.captureRunner.RunCapture(aliasCtx, []string{"ip", "-o", "-4", "addr", "show", "dev", "br-tenants"}); err == nil {
			// Inventory is authoritative for our labeled addresses. This also
			// detects aliases removed externally while the desired grant is unchanged.
			m.staticEgressAliasIPs = managedStaticEgressAliases(output)
		} else {
			m.log.Warn("fcvm: inspect static egress aliases", "err", err)
		}
	}

	// Diff: which IPs need to be added, which need to be
	// removed. The per-app ID is informational only here — the
	// alias is on br-tenants (the bridge), not per-VM, so two
	// apps on the same IP would collide at the alias layer
	// anyway; the apid handler's cross-app quota of 1
	// (per-IP per-account) prevents that. The diff operates
	// on the IP set, not the (app, IP) pair.
	wantIPs := make(map[netip.Addr]struct{}, len(want))
	for _, ip := range want {
		wantIPs[ip] = struct{}{}
	}
	prevIPs := make(map[netip.Addr]struct{}, len(m.staticEgressAliasIPs))
	for ip := range m.staticEgressAliasIPs {
		prevIPs[ip] = struct{}{}
	}

	type op struct {
		ip   netip.Addr
		verb string // "add" or "del"
	}
	var ops []op
	for ip := range wantIPs {
		if _, had := prevIPs[ip]; !had {
			ops = append(ops, op{ip: ip, verb: "replace"})
		}
	}
	for ip := range prevIPs {
		if _, has := wantIPs[ip]; !has {
			ops = append(ops, op{ip: ip, verb: "del"})
		}
	}
	// Publish label/account changes even when the bridge IP set is unchanged.
	m.staticEgressAliases = want
	if len(ops) == 0 {
		return // no change
	}

	// Apply. Best-effort: each `ip addr` call is its own argv;
	// a failure on one surfaces as a Warn and we continue with
	// the remaining ops so a partial state is still better than
	// silently skipping everything.
	for _, o := range ops {
		argv := []string{"ip", "addr", o.verb, o.ip.String() + "/32", "dev", "br-tenants"}
		if o.verb != "del" {
			argv = append(argv, "label", staticEgressAliasLabel)
		}
		if err := m.run.Run(aliasCtx, argv); err != nil {
			m.log.Warn("fcvm: SetStaticEgressIPAliases ip addr failed",
				"verb", o.verb, "ip", o.ip.String(), "err", err)
			continue
		}
		if o.verb == "del" {
			delete(m.staticEgressAliasIPs, o.ip)
		} else {
			m.staticEgressAliasIPs[o.ip] = true
		}
		m.log.Debug("fcvm: SetStaticEgressIPAliases applied",
			"verb", o.verb, "ip", o.ip.String())
	}
}

// mergeOperatorBundle appends the operator bundle to the
// per-app slice and returns the union (sorted + dedup'd).
// The per-app slice is treated as authoritative for ordering;
// the operator bundle is appended then dedup'd against the
// combined set. nil/empty operator bundle returns the
// per-app slice unchanged.
//
// Issue #679 / PR-A.
func (m *Manager) mergeOperatorBundle(perApp []netip.Prefix) []netip.Prefix {
	bundle := m.operatorBundleSnapshot()
	if len(bundle) == 0 {
		return perApp
	}
	combined := make([]netip.Prefix, 0, len(perApp)+len(bundle))
	combined = append(combined, perApp...)
	combined = append(combined, bundle...)
	return dedupSortedPrefixes(combined)
}

// dedupSortedPrefixes removes duplicate netip.Prefix values
// from a slice that may not be sorted. Preserves first-seen
// order (per-app entries arrive first). /0 is filtered out
// defensively (loader already drops them, but a wire-bypass
// could smuggle a /0 — same non-/0 contract as the Wake-side
// parser at manager.go:1900-1912). Issue #679 / PR-A.
func dedupSortedPrefixes(in []netip.Prefix) []netip.Prefix {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]netip.Prefix, 0, len(in))
	for _, p := range in {
		if p.Bits() == 0 {
			continue
		}
		key := p.String()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, p)
	}
	return out
}

// UpdateEgressAllowlist (ADR-031 + ADR-033, tier-2 PR-B, Track B):
// walks Manager.live, and for each instance whose app_id matches
// the request, applies the new egress allowlist in-place via
// incremental nft patch — no netns teardown, no cold-wake tax
// on the next request. Per-family partition matches the renderer
// (prefix.Addr().Is4() → ip faas forward for v4, ip6 faas forward
// for v6).
//
// The patch strategy:
//
//  1. For each matching live instance, snapshot the cached
//     (Netns, priorEgressAllowlist, priorAllowlistHandleV4,
//     priorAllowlistHandleV6) under m.mu. Released before any
//     netns exec so Wake/Park/Destroy don't see a held Manager
//     lock.
//  2. Swap both families at their existing rule positions in one transaction.
//     Shape changes and unknown handles require a full policy reconstruction.
//  3. Publish each completed replica immediately. Uncertain writes or handle
//     capture failures clear handles so retries reconstruct the policy.
//
// Idempotency: identical allowlists with known handles skip nft. The next cold boot
// re-reads the column, so a snapshot-restore Wake always sees the
// current allowlist. Durable scheduler repair uses UpdateAppEgressPolicy,
// which also fences the physical CIDR/port projection by revision.
//
// Lock order:
//   - m.mu held briefly to snapshot targets and to update the
//     cached handles after a successful patch.
//   - m.mu released before any per-netns nft exec. The kernel
//     handles one atomic transaction for both families. App, circuit and
//     instance policy gates serialize other live policy writes.
//
// On an empty allowlist, the per-family add argv is skipped
// (matches the Wake contract for empty EgressAllowlist: no rule
// emitted, chain-policy stays accept). When the prior allowlist
// was non-empty, the prior rule's handle is still deleted so the
// netns returns to the empty-allowlist state.
func (m *Manager) applyAppCPULimit(ctx context.Context, inst *Instance, cpuMillicores int) error {
	updater, ok := m.vmm.(LiveAppCPULimitUpdater)
	if !ok {
		return fmt.Errorf("VMM does not support live CPU policy")
	}
	if err := updater.UpdateCPULimit(ctx, inst.Lease, cpuMillicores); err != nil {
		return err
	}
	if inst.Paused || !hasWorkloadName(inst.WorkloadNames, WorkloadNameMain) {
		return nil
	}
	guestUpdater, ok := m.vmm.(LiveAppWorkloadCPULimitUpdater)
	if !ok {
		return fmt.Errorf("VMM does not support live guest workload CPU policy")
	}
	return guestUpdater.UpdateAppWorkloadCPULimit(ctx, inst.Lease, cpuMillicores)
}

// wakeStepExitGrace bounds how long a failed post-boot wake step waits for
// the process watcher to report a Firecracker exit. A VM that died fails the
// step's vsock dial before the watcher has reaped it.
var (
	// Three seconds: a guest stopping right after readiness took longer than
	// one to be reaped, so its refused vsock dial read as an internal CPU
	// policy fault (deploy-path review P4, production h34b-comp 2026-11-12).
	wakeStepExitGrace = 3 * time.Second
	wakeStepExitPoll  = 20 * time.Millisecond
)

// wakeStepError reports a failed post-boot wake step. When Firecracker has
// exited, the exit is the cause and the step's error (typically a refused
// vsock dial) only a symptom, so the exit leads the message (Hunt 34 H34-35:
// a guest that stopped during boot read as an app CPU policy fault).
func (m *Manager) wakeStepError(lease Lease, step string, err error) error {
	instance := lease.Instance
	deadline := time.Now().Add(wakeStepExitGrace)
	for {
		m.mu.Lock()
		exitCode, exited := m.pendingProcessExits[instance]
		m.mu.Unlock()
		if exited {
			return m.guestExitError(lease, exitCode, fmt.Errorf("wake %s: firecracker exited during boot (exit code %d); %s then failed: %w", instance, exitCode, step, err))
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("wake %s: %s: %w", instance, step, err)
		}
		time.Sleep(wakeStepExitPoll)
	}
}

// guestStopExplainer names why a guest stopped during its wake from what its
// workloads printed (JailerVMM.ExplainGuestStop).
type guestStopExplainer interface {
	ExplainGuestStop(Lease) error
}

// guestExitError reports a Firecracker exit found after the guest passed
// readiness. A guest stops on its own when guest-init exits, most often
// because a supervised workload crash-looped, and the workload's output is
// what the deploy needs to show: an essential companion whose command failed
// stopped the guest just after the main workload became ready, and the
// deploy said only that a vsock dial was refused (Hunt 34 H34-35). The
// explainer's startup-crash problem carries that output to the caller; cause
// stays in the chain for the operator log. Only a clean Firecracker exit is
// the guest's own doing (guest-init's exit panics the kernel, which reboots,
// and Firecracker exits 0); a signal or error exit stays a platform failure.
func (m *Manager) guestExitError(lease Lease, exitCode int, cause error) error {
	explainer, ok := m.vmm.(guestStopExplainer)
	if !ok || exitCode != 0 {
		return cause
	}
	explained := explainer.ExplainGuestStop(lease)
	if explained == nil {
		return cause
	}
	return fmt.Errorf("%w: %w", cause, explained)
}

func hasWorkloadName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

// UpdateAppCPULimit applies the app's new CPU ceiling to every VM currently
// owned by this vmmd. The host cgroup is always updated; running multi-workload
// guests also acknowledge the matching in-guest main leaf update. Paused warm
// snapshots receive the host update now and reapply the desired policy during
// Wake before publication. A partial failure is retried by the durable policy
// reconciler.
func (m *Manager) UpdateAppCPULimit(ctx context.Context, appID string, revision int64, cpuMillicores int) error {
	if appID == "" {
		return fmt.Errorf("fcvm: UpdateAppCPULimit: empty app_id")
	}
	if revision <= 0 {
		return fmt.Errorf("fcvm: UpdateAppCPULimit: invalid revision %d", revision)
	}
	if !api.ValidAnyAppCPUCeilingMillicores(cpuMillicores) {
		return fmt.Errorf("fcvm: UpdateAppCPULimit: invalid cpu_millicores %d", cpuMillicores)
	}
	_, ok := m.vmm.(LiveAppCPULimitUpdater)
	if !ok {
		return fmt.Errorf("fcvm: UpdateAppCPULimit: VMM does not support live CPU policy")
	}
	// Keep successive policy updates ordered. Without this outer lock, a slow
	// write for revision N could land after a fast write for N+1 on the same
	// instance and leave the host enforcing an obsolete ceiling.
	m.appCPUPolicyUpdates.Lock()
	defer m.appCPUPolicyUpdates.Unlock()

	type target struct {
		instance string
		workload Instance
	}
	var targets []target
	m.mu.Lock()
	if m.appCPUPolicies == nil {
		m.appCPUPolicies = make(map[string]appCPUPolicy)
	}
	policy := m.appCPUPolicies[appID]
	if revision < policy.revision {
		m.mu.Unlock()
		return fmt.Errorf("fcvm: UpdateAppCPULimit: stale revision %d (current %d)", revision, policy.revision)
	}
	if revision == policy.revision && policy.revision > 0 && policy.cpuMillicores != cpuMillicores {
		m.mu.Unlock()
		return fmt.Errorf("fcvm: UpdateAppCPULimit: conflicting CPU quota for revision %d", revision)
	}
	if revision > policy.revision {
		policy.revision = revision
		policy.cpuMillicores = cpuMillicores
		m.appCPUPolicies[appID] = policy
	}
	for instance, live := range m.live {
		if live.AppID == appID && !live.ExecutionOnly && !live.IsJob {
			targets = append(targets, target{instance: instance, workload: *live})
		}
	}
	m.mu.Unlock()

	var applyErrors []error
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			applyErrors = append(applyErrors, err)
			break
		}
		if err := m.applyAppCPULimit(ctx, &target.workload, cpuMillicores); err != nil {
			applyErrors = append(applyErrors, fmt.Errorf("instance %s: %w", target.instance, err))
			continue
		}
		m.mu.Lock()
		if live := m.live[target.instance]; live != nil && live.AppID == appID {
			live.Lease.CPUMillicores = cpuMillicores
		}
		m.mu.Unlock()
	}
	return errors.Join(applyErrors...)
}

func (m *Manager) UpdateEgressAllowlist(ctx context.Context, appID string, allowlist []netip.Prefix) error {
	unlock, err := m.lockAppEgressPolicy(ctx, appID)
	if err != nil {
		return err
	}
	defer unlock()
	if m.hasRevisionedAppEgressPolicy(appID) {
		return fmt.Errorf("fcvm: legacy egress update cannot replace revisioned policy")
	}
	return m.updateEgressAllowlist(ctx, appID, allowlist)
}

func (m *Manager) updateEgressAllowlist(ctx context.Context, appID string, allowlist []netip.Prefix) error {
	if appID == "" {
		return fmt.Errorf("fcvm: UpdateEgressAllowlist: empty app_id")
	}
	// Issue #679 / PR-A: cache the per-app slice BEFORE the
	// operator-bundle merge so SetEgressOperatorBundle can read
	// the authoritative per-app set on a subsequent bundle
	// reload. Without this, the only place to recover the
	// per-app slice is inst.Net.EgressAllowlist, which is the
	// merged slice (Wake stamps it at line 1940) and would
	// re-merge the previous operator bundle on top of the new
	// one — operators could not subtract reachability.
	m.perAppAllowlistMu.Lock()
	if m.perAppAllowlist == nil {
		m.perAppAllowlist = make(map[string][]netip.Prefix)
	}
	cp := make([]netip.Prefix, len(allowlist))
	copy(cp, allowlist)
	m.perAppAllowlist[appID] = cp
	m.perAppAllowlistMu.Unlock()

	// Issue #679 / PR-A: merge the operator-managed egress
	// bundle into the per-app slice before the per-instance
	// argv build. The cached `prior` (read from
	// inst.Net.EgressAllowlist) is already the merged slice
	// (Wake stamps it), so the samePrefixSet fast-path
	// correctly compares merged-vs-merged below.
	allowlist = m.mergeOperatorBundle(allowlist)

	// Snapshot the targets + their cached handles under the
	// manager lock. Released before any netns exec. The full
	// netns.Config is captured so the renderer can produce
	// the same argv as at Wake (Tap name, etc., must match).
	type patchTarget struct {
		instance   *Instance
		generation string
		instanceID string
		netns      string
		net        netns.Config
		prior      []netip.Prefix
		handleV4   uint64
		handleV6   uint64
		uncertain  bool
	}
	var targets []patchTarget
	m.mu.Lock()
	for id, inst := range m.live {
		if inst.AppID != appID || inst.QualificationOnly {
			continue
		}
		prior := make([]netip.Prefix, len(inst.Net.EgressAllowlist))
		copy(prior, inst.Net.EgressAllowlist)
		targets = append(targets, patchTarget{
			instanceID: id, instance: inst, generation: inst.nativeGeneration,
			netns:     inst.Net.Netns,
			net:       inst.Net,
			prior:     prior,
			handleV4:  inst.AllowlistHandleV4,
			handleV6:  inst.AllowlistHandleV6,
			uncertain: inst.egressAllowlistUncertain,
		})
	}
	m.mu.Unlock()
	// An allowlist without an IPv6 prefix closes the ip6 family, which
	// drops silently: an AAAA-first client would wait for its connect
	// timeout. Such VMs lose IPv6 (ADR-20261213134629 §1) until their next
	// wake, which decides again.
	if allowlistClosesIPv6(allowlist) {
		for _, t := range targets {
			if t.net.IPv6 {
				m.revokeTenantIPv6(ctx, t.instance)
			}
		}
	}
	if len(targets) == 0 {
		return nil // no live instances for this app — idempotent
	}

	// Compute the new partition's argv via the per-instance
	// netns.Config (the live Tap name threads through so the
	// emitted `iifname "tap0"` matches what the Wake-time
	// rule installed).
	type newAllowlist struct {
		v4Argv []string
		v6Argv []string
	}
	build := func(t patchTarget) newAllowlist {
		nc := t.net
		nc.EgressAllowlist = allowlist
		nx := func(parts ...string) []string {
			return append([]string{"ip", "netns", "exec", t.netns, "nft"}, parts...)
		}
		return newAllowlist{
			v4Argv: nc.ForwardAllowlistRule(func(parts ...string) []string { return append([]string{}, nx(parts...)...) }),
			v6Argv: nc.ForwardAllowlistRule6(func(parts ...string) []string { return append([]string{}, nx(parts...)...) }),
		}
	}

	// Apply per-instance. A failure on any one surfaces to the
	// caller; the loop stops (the caller logs + retries on its
	// next reconcile). Both families commit together, and an uncertain
	// result clears handles so the retry reconstructs policy.
	for _, t := range targets {
		// Idempotent fast-path: if the prior allowlist is
		// set-equal to the new one, the live netns already
		// matches and the nft exec would be a no-op anyway
		// (delete-then-add the same rule). Skip both the
		// argv build and the nft exec — schedd's pg_notify
		// redelivery lands here on reconnect.
		if !t.uncertain && samePrefixSet(t.prior, allowlist) && !egressAllowlistNeedsReplacement(t.prior, allowlist, t.handleV4, t.handleV6) {
			continue
		}
		ctx, err := m.nativeInstanceNetworkContext(ctx, t.instanceID, t.generation)
		if err != nil {
			return err
		}
		if t.uncertain || egressAllowlistNeedsReplacement(t.prior, allowlist, t.handleV4, t.handleV6) {
			nc := t.net
			nc.EgressAllowlist = append([]netip.Prefix(nil), allowlist...)
			if err := m.replaceNetworkPolicy(ctx, t.instance, nc); err != nil {
				return fmt.Errorf("fcvm: replace egress policy app=%s netns=%s: %w", appID, t.netns, err)
			}
			m.mu.Lock()
			if inst := m.live[t.instanceID]; inst == t.instance {
				inst.Net.EgressAllowlist = nc.EgressAllowlist
				m.markAdoptionDirty(t.instanceID)
			}
			m.mu.Unlock()
			continue
		}
		next := build(t)
		newH, err := m.applyOneInstancePatch(ctx, t.instanceID, t.instance, t.netns, next.v4Argv, next.v6Argv, t.handleV4, t.handleV6)
		if err != nil {
			// The command may have committed before its error or handle-read
			// failure arrived. Rebuild on retry instead of reusing uncertain IDs.
			m.mu.Lock()
			if inst := m.live[t.instanceID]; inst == t.instance {
				inst.AllowlistHandleV4, inst.AllowlistHandleV6 = 0, 0
				inst.egressAllowlistUncertain = true
				m.markAdoptionDirty(t.instanceID)
			}
			m.mu.Unlock()
			return fmt.Errorf("fcvm: UpdateEgressAllowlist app=%s netns=%s: %w", appID, t.netns, err)
		}
		// Retain each completed replica immediately. A later replica's error
		// must not lose the handles installed on this one.
		m.mu.Lock()
		inst := m.live[t.instanceID]
		if inst == t.instance {
			inst.Net.EgressAllowlist = append([]netip.Prefix(nil), allowlist...)
			inst.AllowlistHandleV4, inst.AllowlistHandleV6 = newH.v4, newH.v6
			inst.egressAllowlistUncertain = false
			m.markAdoptionDirty(t.instanceID)
		}
		m.mu.Unlock()
	}
	// Keep the defense-in-depth host exception in sync with the live
	// per-netns allowlist. Port 25 remains denied by the host policy.
	return m.renderHostSMTPAllowlistRules(ctx, false)
}

// UpdatePrivateNetwork applies provider-verified destination CIDRs to every
// live instance of an app. The update is additive to public egress: only the
// explicit private accept rule and its bridge routes are changed. An empty
// slice removes private connectivity while leaving the netns intact.
func (m *Manager) UpdatePrivateNetwork(ctx context.Context, appID string, cidrs []netip.Prefix) error {
	return m.updatePrivateNetwork(ctx, appID, cidrs, nil, nil)
}

// UpdatePrivateNetworkWithPolicy applies an optional private-network
// allowlist atomically with the destination route update.
func (m *Manager) UpdatePrivateNetworkWithPolicy(ctx context.Context, appID string, cidrs, allowedCIDRs []netip.Prefix) error {
	return m.updatePrivateNetwork(ctx, appID, cidrs, allowedCIDRs, nil)
}

func (m *Manager) UpdatePrivateNetworkWithFirewall(ctx context.Context, appID string, cidrs, allowedCIDRs []netip.Prefix, rules []api.PrivateNetworkFirewallRule) error {
	return m.updatePrivateNetwork(ctx, appID, cidrs, allowedCIDRs, rules)
}

func (m *Manager) updatePrivateNetwork(ctx context.Context, appID string, cidrs, allowedCIDRs []netip.Prefix, firewallRules []api.PrivateNetworkFirewallRule) error {
	unlock, lockErr := m.lockAppEgressPolicy(ctx, appID)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	return m.updatePrivateNetworkForTargets(ctx, appID, cidrs, allowedCIDRs, firewallRules, nil)
}

// An attachment operation carries its original live target set through the
// final route/policy fan-out. A fresh snapshot could acquire a replacement VM.
func (m *Manager) updatePrivateNetworkForTargets(ctx context.Context, appID string, cidrs, allowedCIDRs []netip.Prefix, firewallRules []api.PrivateNetworkFirewallRule, originalTargets map[string]*Instance) error {
	if appID == "" {
		return fmt.Errorf("fcvm: UpdatePrivateNetwork: empty app_id")
	}
	if len(cidrs) > 0 {
		raw := make([]string, 0, len(cidrs))
		for _, p := range cidrs {
			raw = append(raw, p.String())
		}
		validated, err := api.ValidatePrivateNetworkCIDRs(raw, api.PrivateNetworkAttachmentMaxCIDRs)
		if err != nil {
			return fmt.Errorf("fcvm: UpdatePrivateNetwork app=%s: %w", appID, err)
		}
		cidrs = validated
	}
	if len(allowedCIDRs) > 0 {
		raw := make([]string, 0, len(allowedCIDRs))
		for _, p := range allowedCIDRs {
			raw = append(raw, p.String())
		}
		validated, err := api.ValidatePrivateNetworkPolicyCIDRs(raw, cidrs)
		if err != nil {
			return fmt.Errorf("fcvm: UpdatePrivateNetwork policy app=%s: %w", appID, err)
		}
		allowedCIDRs = validated
	}
	var renderedRules []netns.PrivateNetworkFirewallRule
	if len(firewallRules) > 0 {
		if len(cidrs) == 0 {
			return fmt.Errorf("fcvm: UpdatePrivateNetwork firewall rules require a destination CIDR")
		}
		validated, err := api.ValidatePrivateNetworkFirewallRules(firewallRules, cidrs[0])
		if err != nil {
			return fmt.Errorf("fcvm: UpdatePrivateNetwork firewall app=%s: %w", appID, err)
		}
		renderedRules, err = toNetnsPrivateNetworkFirewallRules(validated)
		if err != nil {
			return fmt.Errorf("fcvm: UpdatePrivateNetwork firewall app=%s: %w", appID, err)
		}
	}

	type target struct {
		instance    *Instance
		generation  string
		id, netns   string
		net         netns.Config
		prior       []netip.Prefix
		priorPolicy []netip.Prefix
		h4, h6      uint64
	}
	var targets []target
	m.mu.Lock()
	for id, inst := range m.live {
		if inst.AppID != appID || inst.QualificationOnly || inst.PrivateNetworkExcluded {
			continue
		}
		if originalTargets != nil && originalTargets[id] != inst {
			continue
		}
		prior := append([]netip.Prefix(nil), inst.Net.PrivateNetworkCIDRs...)
		priorPolicy := append([]netip.Prefix(nil), inst.Net.PrivateNetworkAllowedCIDRs...)
		targets = append(targets, target{instance: inst, generation: inst.nativeGeneration, id: id, netns: inst.Net.Netns, net: inst.Net, prior: prior, priorPolicy: priorPolicy, h4: inst.PrivateNetworkHandleV4, h6: inst.PrivateNetworkHandleV6})
	}
	m.mu.Unlock()
	if originalTargets != nil && len(targets) != len(originalTargets) {
		return errors.New("fcvm: private network original live targets changed")
	}
	if len(targets) == 0 {
		return nil
	}

	newHandles := make(map[string]struct{ h4, h6 uint64 }, len(targets))
	for _, t := range targets {
		checked := t.net
		if len(cidrs) == 0 {
			checked.PrivateVethHost, checked.PrivateVethPeer = "", ""
		}
		if err := errors.Join(m.checkOwnedNamespace(t.net.Netns), m.checkNetworkLinks(checked)); err != nil {
			return fmt.Errorf("fcvm: private network resource identity: %w", err)
		}
		if samePrefixSet(t.prior, cidrs) && samePrefixSet(t.priorPolicy, allowedCIDRs) && sameFirewallRules(t.net.PrivateNetworkFirewallRules, renderedRules) && (len(cidrs) != 0 || (t.net.PrivateVethHost == "" && m.privateNetworkMemberRelease == nil)) {
			newHandles[t.id] = struct{ h4, h6 uint64 }{t.h4, t.h6}
			continue
		}
		ctx, err := m.nativeInstanceNetworkContext(ctx, t.id, t.generation)
		if err != nil {
			return err
		}
		nc := t.net
		nc.PrivateNetworkCIDRs = cidrs
		nc.PrivateNetworkAllowedCIDRs = allowedCIDRs
		nc.PrivateNetworkFirewallRules = cloneNetnsPrivateNetworkFirewallRules(renderedRules)
		// Add routes first. The accept rule is still absent, so a partial
		// update cannot expose a newly requested destination.
		if err := m.runCommands(ctx, nc.PrivateNetworkRouteCommands()); err != nil {
			return fmt.Errorf("fcvm: UpdatePrivateNetwork app=%s netns=%s routes: %w", appID, t.netns, err)
		}
		if len(cidrs) == 0 && (t.net.PrivateVethHost != "" || m.privateNetworkMemberRelease != nil) {
			clean := nc
			clean.PrivateNetworkBridge = ""
			clean.PrivateVethHost, clean.PrivateVethPeer = "", ""
			clean.PrivateNetworkAddress = netip.Addr{}
			clean.PrivateNetworkServiceAddress = netip.Addr{}
			// Replace the complete policy in one nft transaction before removing
			// the link. A failed rebuild leaves the owned link available for retry.
			// Retain circuit denies while recreating their sets.
			if rebuildErr := m.replaceNetworkPolicy(ctx, t.instance, clean); rebuildErr != nil {
				return fmt.Errorf("fcvm: withdraw private policy app=%s netns=%s: %w", appID, t.netns, rebuildErr)
			}
			m.mu.Lock()
			if inst := m.live[t.id]; inst == t.instance {
				inst.PrivateNetworkHandleV4, inst.PrivateNetworkHandleV6 = 0, 0
			}
			m.mu.Unlock()
			link := t.net.PrivateVethHost
			if link == "" {
				link, _ = privateVethNames(t.instance.Lease.Slot)
			}
			if err := m.removeNetworkLink(ctx, t.net.Instance, link); err != nil {
				return fmt.Errorf("fcvm: private side-link removal: %w", err)
			}
			if err := m.releaseAllPrivateNetworkMembers(ctx, t.net, t.id); err != nil {
				return err
			}
			// Publish each detached target immediately: a later sibling failure
			// must not make retries fence this already-removed owned link as drift.
			m.mu.Lock()
			if inst := m.live[t.id]; inst == t.instance {
				inst.Net.PrivateNetworkCIDRs = nil
				inst.Net.PrivateNetworkAllowedCIDRs = nil
				inst.Net.PrivateNetworkFirewallRules = nil
				inst.Net.PrivateNetworkBridge = ""
				inst.Net.PrivateVethHost, inst.Net.PrivateVethPeer = "", ""
				inst.Net.PrivateNetworkAddress = netip.Addr{}
				inst.Net.PrivateNetworkServiceAddress = netip.Addr{}
				inst.Net.PrivateNetworkID, inst.Net.PrivateNetworkAppID, inst.Net.PrivateNetworkAccountID = "", "", ""
				m.markAdoptionDirty(t.id)
			}
			m.mu.Unlock()
			newHandles[t.id] = struct{ h4, h6 uint64 }{}
			continue
		}
		// Rebuild even legacy provider attachments: replacing one accept
		// handle leaves established flows authorized by conntrack.
		if err := m.replaceNetworkPolicy(ctx, t.instance, nc); err != nil {
			return fmt.Errorf("fcvm: UpdatePrivateNetwork app=%s netns=%s policy rebuild: %w", appID, t.netns, err)
		}
		for _, old := range t.prior {
			if containsPrefix(cidrs, old) {
				continue
			}
			if err := m.runNetworkCommand(ctx, []string{"ip", "netns", "exec", t.netns, "ip", "route", "del", old.String()}); err != nil {
				m.log.Warn("fcvm: private network stale route removal failed", "netns", t.netns, "prefix", old, "err", err)
			}
		}
		newHandles[t.id] = struct{ h4, h6 uint64 }{}
	}
	m.mu.Lock()
	for _, t := range targets {
		inst := m.live[t.id]
		if inst != t.instance {
			continue
		}
		nh, ok := newHandles[t.id]
		if !ok {
			continue
		}
		inst.Net.PrivateNetworkCIDRs = append([]netip.Prefix(nil), cidrs...)
		inst.Net.PrivateNetworkAllowedCIDRs = append([]netip.Prefix(nil), allowedCIDRs...)
		inst.Net.PrivateNetworkFirewallRules = cloneNetnsPrivateNetworkFirewallRules(renderedRules)
		if len(cidrs) == 0 && inst.Net.PrivateVethHost != "" {
			inst.Net.PrivateNetworkBridge = ""
			inst.Net.PrivateVethHost, inst.Net.PrivateVethPeer = "", ""
			inst.Net.PrivateNetworkAddress = netip.Addr{}
			inst.Net.PrivateNetworkServiceAddress = netip.Addr{}
			inst.Net.PrivateNetworkID, inst.Net.PrivateNetworkAppID, inst.Net.PrivateNetworkAccountID = "", "", ""
		}
		inst.PrivateNetworkHandleV4, inst.PrivateNetworkHandleV6 = nh.h4, nh.h6
		m.markAdoptionDirty(t.id)
	}
	m.mu.Unlock()
	return nil
}

// UpdatePrivateNetworkAttachment adds the Gregale-owned side-link to every
// live instance before applying the normal CIDR route/policy patch. Fresh
// wakes receive the same fields in WakeRequest; this method closes the gap for
// apps that become ready while already running.
func (m *Manager) UpdatePrivateNetworkAttachment(ctx context.Context, appID, networkID string, address netip.Addr, cidrs []netip.Prefix) error {
	return m.updatePrivateNetworkAttachment(ctx, appID, networkID, address, cidrs, nil, nil)
}

// UpdatePrivateNetworkAttachmentWithPolicy applies a Gregale side-link and
// its optional policy as one vmmd operation. A policy transition rebuilds the
// per-netns ruleset fail-closed before publishing the new cached state.
func (m *Manager) UpdatePrivateNetworkAttachmentWithPolicy(ctx context.Context, appID, networkID string, address netip.Addr, cidrs, allowedCIDRs []netip.Prefix) error {
	return m.updatePrivateNetworkAttachment(ctx, appID, networkID, address, cidrs, allowedCIDRs, nil)
}

func (m *Manager) UpdatePrivateNetworkAttachmentWithFirewall(ctx context.Context, appID, networkID string, address netip.Addr, cidrs, allowedCIDRs []netip.Prefix, rules []api.PrivateNetworkFirewallRule) error {
	return m.updatePrivateNetworkAttachment(ctx, appID, networkID, address, cidrs, allowedCIDRs, rules)
}

func (m *Manager) updatePrivateNetworkAttachment(ctx context.Context, appID, networkID string, address netip.Addr, cidrs, allowedCIDRs []netip.Prefix, firewallRules []api.PrivateNetworkFirewallRule) error {
	unlock, lockErr := m.lockAppEgressPolicy(ctx, appID)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	if appID == "" || networkID == "" || !address.IsValid() || !address.Is4() {
		return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment: invalid identity")
	}
	if err := api.ValidatePrivateNetworkIdentifier(networkID); err != nil {
		return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment: network_id: %w", err)
	}
	raw := make([]string, 0, len(cidrs))
	for _, p := range cidrs {
		raw = append(raw, p.String())
	}
	validated, err := api.ValidatePrivateNetworkCIDRs(raw, api.PrivateNetworkAttachmentMaxCIDRs)
	if err != nil {
		return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s: %w", appID, err)
	}
	cidrs, err = memberFirstPrivateNetworkCIDRs(validated, address)
	if err != nil {
		return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment: %w", err)
	}
	if len(allowedCIDRs) > 0 {
		rawAllowed := make([]string, 0, len(allowedCIDRs))
		for _, p := range allowedCIDRs {
			rawAllowed = append(rawAllowed, p.String())
		}
		allowedCIDRs, err = api.ValidatePrivateNetworkPolicyCIDRs(rawAllowed, cidrs)
		if err != nil {
			return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s policy: %w", appID, err)
		}
	}
	var renderedRules []netns.PrivateNetworkFirewallRule
	if len(firewallRules) > 0 {
		validatedRules, ruleErr := api.ValidatePrivateNetworkFirewallRules(firewallRules, cidrs[0])
		if ruleErr != nil {
			return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s firewall: %w", appID, ruleErr)
		}
		renderedRules, ruleErr = toNetnsPrivateNetworkFirewallRules(validatedRules)
		if ruleErr != nil {
			return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s firewall: %w", appID, ruleErr)
		}
	}
	type target struct {
		instance   *Instance
		generation string
		id         string
		account    string
		slot       int
		net        netns.Config
	}
	var targets []target
	m.mu.Lock()
	for id, inst := range m.live {
		if inst.AppID == appID && !inst.QualificationOnly && !inst.PrivateNetworkExcluded {
			targets = append(targets, target{instance: inst, generation: inst.nativeGeneration, id: id, account: inst.AccountID, slot: inst.Lease.Slot, net: inst.Net})
		}
	}
	m.mu.Unlock()
	for _, t := range targets {
		ctx, err := m.nativeInstanceNetworkContext(ctx, t.id, t.generation)
		if err != nil {
			return err
		}
		nc := t.net
		checked := nc
		if nc.PrivateNetworkBridge != privatenetwork.BridgeName(t.account, networkID) {
			checked.PrivateVethHost, checked.PrivateVethPeer = "", ""
		}
		if err := errors.Join(m.checkOwnedNamespace(nc.Netns), m.checkNetworkLinks(checked)); err != nil {
			return fmt.Errorf("fcvm: private attachment resource identity: %w", err)
		}
		if t.account == "" {
			return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s instance=%s: account identity is missing", appID, t.id)
		}
		memberAddress, serviceAddress := address, netip.Addr{}
		if m.privateNetworkMemberSource != nil {
			identity, memberErr := m.privateNetworkMemberSource(ctx, PrivateNetworkMemberRequest{AccountID: t.account, AppID: appID, NetworkID: networkID, InstanceID: t.id, DeploymentID: t.instance.DeploymentID, ExpectedService: address, Eligible: !t.instance.StaticEgressExcluded && !t.net.Quarantine})
			if memberErr != nil {
				return memberErr
			}
			memberAddress, serviceAddress = identity.Address, identity.Service
			if nc.PrivateNetworkID == networkID && !serviceAddress.IsValid() && !nc.PrivateNetworkServiceAddress.IsValid() && identity.WithdrawService.IsValid() {
				nc.PrivateNetworkServiceAddress = identity.WithdrawService
			}
		}
		desiredBridge := privatenetwork.BridgeName(t.account, networkID)
		nc.PrivateNetworkMTU = m.privateNetworkMTU()
		if nc.PrivateNetworkBridge == desiredBridge && nc.PrivateNetworkAddress == memberAddress && nc.PrivateVethHost != "" {
			if err := m.runCommands(ctx, nc.PrivateNetworkMTUCommands()); err != nil {
				return err
			}
			if nc.PrivateNetworkServiceAddress != serviceAddress {
				if err := m.changePrivateNetworkService(ctx, t.instance, nc, serviceAddress); err != nil {
					return err
				}
				nc.PrivateNetworkServiceAddress = serviceAddress
			}
			if t.net.PrivateNetworkMTU == nc.PrivateNetworkMTU && samePrefixSet(nc.PrivateNetworkAllowedCIDRs, allowedCIDRs) && sameFirewallRules(nc.PrivateNetworkFirewallRules, renderedRules) {
				continue
			}
			// Re-rendering the complete per-netns table is deliberately
			// fail-closed: policy is never widened if the replacement fails.
			nc.PrivateNetworkAllowedCIDRs = allowedCIDRs
			nc.PrivateNetworkFirewallRules = cloneNetnsPrivateNetworkFirewallRules(renderedRules)
			if err := m.replaceNetworkPolicy(ctx, t.instance, nc); err != nil {
				return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s instance=%s policy rebuild: %w", appID, t.id, err)
			}
			m.mu.Lock()
			if inst := m.live[t.id]; inst == t.instance {
				inst.Net.PrivateNetworkMTU = nc.PrivateNetworkMTU
				inst.Net.PrivateNetworkAllowedCIDRs = append([]netip.Prefix(nil), allowedCIDRs...)
				inst.Net.PrivateNetworkFirewallRules = cloneNetnsPrivateNetworkFirewallRules(renderedRules)
				inst.PrivateNetworkHandleV4, inst.PrivateNetworkHandleV6 = 0, 0
				m.markAdoptionDirty(t.id)
			}
			m.mu.Unlock()
			continue
		}
		if nc.PrivateVethHost != "" && (nc.PrivateNetworkBridge != desiredBridge || nc.PrivateNetworkAddress != memberAddress) {

			clean := nc
			clean.PrivateNetworkCIDRs = nil
			clean.PrivateNetworkAllowedCIDRs = nil
			clean.PrivateNetworkFirewallRules = nil
			clean.PrivateNetworkBridge = ""
			clean.PrivateVethHost, clean.PrivateVethPeer = "", ""
			clean.PrivateNetworkAddress = netip.Addr{}
			clean.PrivateNetworkServiceAddress = netip.Addr{}
			if err := m.replaceNetworkPolicy(ctx, t.instance, clean); err != nil {
				return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s instance=%s clear old private policy: %w", appID, t.id, err)
			}
			if err := m.removeNetworkLink(ctx, nc.Instance, nc.PrivateVethHost); err != nil {
				return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s instance=%s remove old side-link: %w", appID, t.id, err)
			}
			if err := m.releasePrivateNetworkMember(ctx, nc, t.id, false); err != nil {
				return err
			}
			nc = clean
			nc.PrivateNetworkID, nc.PrivateNetworkAppID, nc.PrivateNetworkAccountID = "", "", ""
			m.mu.Lock()
			if inst := m.live[t.id]; inst == t.instance {
				inst.Net = nc
				inst.PrivateNetworkHandleV4, inst.PrivateNetworkHandleV6 = 0, 0
				m.markAdoptionDirty(t.id)
			}
			m.mu.Unlock()
		}
		nc.PrivateNetworkBridge = desiredBridge
		nc.PrivateNetworkAddress = memberAddress
		nc.PrivateNetworkServiceAddress = serviceAddress
		nc.PrivateNetworkID, nc.PrivateNetworkAppID, nc.PrivateNetworkAccountID = networkID, appID, t.account
		if err := m.reservePrivateNetworkAddresses(nc, t.id); err != nil {
			return err
		}
		nc.PrivateNetworkCIDRs = cidrs
		nc.PrivateNetworkAllowedCIDRs = allowedCIDRs
		nc.PrivateNetworkFirewallRules = cloneNetnsPrivateNetworkFirewallRules(renderedRules)
		nc.PrivateVethHost, nc.PrivateVethPeer = privateVethNames(t.slot)
		if err := m.runJournalIPSetup(ctx, nc, nc.PrivateNetworkSetupCommands()); err != nil {
			err = errors.Join(err, m.rollbackPrivateNetworkAttachment(context.WithoutCancel(ctx), nc, t.id))
			return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s instance=%s side-link: %w", appID, t.id, err)
		}
		// A fresh side-link needs both directions of the complete policy. The
		// additive helper cannot safely position protocol rules relative to the
		// established/reply accept and lateral deny rules, so rebuild the table
		// fail-closed before publishing the link in the live instance state.
		if err := m.replaceNetworkPolicy(ctx, t.instance, nc); err != nil {
			err = errors.Join(err, m.rollbackPrivateNetworkAttachment(context.WithoutCancel(ctx), nc, t.id))
			return fmt.Errorf("fcvm: UpdatePrivateNetworkAttachment app=%s instance=%s private policy: %w", appID, t.id, err)
		}
		m.mu.Lock()
		if inst := m.live[t.id]; inst == t.instance {
			inst.Net.PrivateNetworkBridge = nc.PrivateNetworkBridge
			inst.Net.PrivateNetworkAddress = nc.PrivateNetworkAddress
			inst.Net.PrivateNetworkServiceAddress = nc.PrivateNetworkServiceAddress
			inst.Net.PrivateNetworkID, inst.Net.PrivateNetworkAppID, inst.Net.PrivateNetworkAccountID = nc.PrivateNetworkID, nc.PrivateNetworkAppID, nc.PrivateNetworkAccountID
			inst.Net.PrivateNetworkMTU = nc.PrivateNetworkMTU
			inst.Net.PrivateNetworkAllowedCIDRs = append([]netip.Prefix(nil), allowedCIDRs...)
			inst.Net.PrivateNetworkFirewallRules = cloneNetnsPrivateNetworkFirewallRules(renderedRules)
			inst.Net.PrivateVethHost, inst.Net.PrivateVethPeer = nc.PrivateVethHost, nc.PrivateVethPeer
			m.markAdoptionDirty(t.id)
		}
		m.mu.Unlock()
	}
	originalTargets := make(map[string]*Instance, len(targets))
	for _, t := range targets {
		originalTargets[t.id] = t.instance
	}
	return m.updatePrivateNetworkForTargets(ctx, appID, cidrs, allowedCIDRs, firewallRules, originalTargets)
}

func containsPrefix(prefixes []netip.Prefix, want netip.Prefix) bool {
	for _, p := range prefixes {
		if p == want {
			return true
		}
	}
	return false
}

// UpdateStaticEgressIP (ADR-119 redesign) is the gRPC handler
// invoked by schedd's pg_notify egress-drift subscriber when an
// app's `static_egress_ip` column changes. The per-VM patch path
// is gone (the per-netns SNAT is dead code — nftables NAT is
// first-match + terminal, so the broad MASQUERADE shadows any
// sibling SNAT). The host renderer is the new authority: this
// handler updates the per-app cache, then rebuilds the host
// renderer's StaticEgressRules list and triggers a reload.
//
// `ip == ""` is the "clear" path — the per-app cache entry is
// dropped and the host renderer rebuilds without that app's
// rule. A non-empty IP is validated here the same way Wake
// validates it (parse + IPv4 + canonical deny-set) so a
// malformed or reserved value cannot reach the host ruleset.
//
// Redelivery also replays the host policy: a previous reload may have
// failed after the desired pin was cached. Never acknowledge that failed
// projection merely because the desired address has not changed.
//
// A failed host-renderer reload returns an error so drift delivery can
// retry. Live-map changes and other policy updates also rebuild the
// projection. The renderer reload is
// gated through the staging-dir + atomic-replace pipeline in
// cmd/vmmd/egress_watcher.go (a failed Render does NOT break
// the live ruleset).
func (m *Manager) UpdateStaticEgressIP(ctx context.Context, accountID, appID string, ip string) error {
	if appID == "" {
		return fmt.Errorf("fcvm: UpdateStaticEgressIP: empty app_id")
	}
	var next *netip.Addr
	if ip != "" {
		parsed, err := netip.ParseAddr(ip)
		if err != nil {
			return fmt.Errorf("fcvm: UpdateStaticEgressIP app=%s: invalid dotted-quad %q: %w", appID, ip, err)
		}
		if !parsed.Is4() {
			return fmt.Errorf("fcvm: UpdateStaticEgressIP app=%s: rejected %q (IPv6 deferred)", appID, ip)
		}
		if err := api.ValidateStaticEgressIP(parsed); err != nil {
			return fmt.Errorf("fcvm: UpdateStaticEgressIP app=%s: rejected %q: %w", appID, ip, err)
		}
		next = &parsed
	}

	unlock, err := m.lockAppEgressPolicy(ctx, appID)
	if err != nil {
		return err
	}
	defer unlock()

	if m.staticEgressPolicySource != nil {
		current, sourceErr := m.staticEgressPolicySource(ctx, accountID, appID)
		if sourceErr != nil {
			return fmt.Errorf("read static egress intent: %w", sourceErr)
		}
		if !sameStaticEgressIP(current, next) {
			return errors.New("static egress policy changed; retry with current app intent")
		}
	}
	if err := m.applyStaticEgressIPLocked(ctx, accountID, appID, next, false); err != nil {
		return err
	}
	if next == nil {
		m.forgetClearedStaticEgressAccount(appID)
	}
	return nil
}

// Caller holds the exclusive app policy gate.
func (m *Manager) applyStaticEgressIPLocked(ctx context.Context, accountID, appID string, next *netip.Addr, blocked bool) error {
	m.rememberStaticEgressAccount(accountID, appID)
	if next != nil && !blocked {
		if err := m.ensureStaticEgressAlias(ctx, accountID, *next); err != nil {
			return err
		}
	}

	// ADR-119 redesign note: vmmd owns the per-VM host IP
	// reservation. The set path allocates from the dedicated
	// 10.200.0.0/16 pool (alloc.go::AcquireStaticEgressIP); the
	// clear path returns it (alloc.go::ReleaseStaticEgressIP).
	// The reservation authorizes future wakes. SNAT source matches come
	// from each live or starting VM's actual lease address.
	if next != nil && !blocked {
		if _, rerr := AcquireStaticEgressIP(accountID, appID, *next); rerr != nil {
			return fmt.Errorf("fcvm: UpdateStaticEgressIP app=%s: reserve per-VM host IP: %w", appID, rerr)
		}
	} else {
		if rerr := ReleaseStaticEgressIP(accountID, appID); rerr != nil {
			// Best-effort release — a release failure does
			// not block the cache clear. The reservation
			// will be re-released on the next reconcile
			// (vmmd restart walks alloc.go's reseed path).
			m.log.Warn("fcvm: UpdateStaticEgressIP release alloc failed", "app_id", appID, "err", rerr)
		}
	}

	// Update the per-app cache. Write the new value BEFORE the
	// host rebuild so the rebuild reads the consistent value
	// (matches the UpdateEgressAllowlist ordering invariant).
	m.perAppStaticIPMu.Lock()
	if blocked {
		if m.perAppStaticBlocked == nil {
			m.perAppStaticBlocked = make(map[string]bool)
		}
		m.perAppStaticBlocked[appID] = true
	} else {
		delete(m.perAppStaticBlocked, appID)
	}
	if m.perAppStaticIP == nil {
		m.perAppStaticIP = make(map[string]*netip.Addr)
	}
	if next != nil {
		ipCopy := *next
		m.perAppStaticIP[appID] = &ipCopy
	} else if !blocked {
		m.perAppStaticIP[appID] = nil
	}
	if m.perAppStaticAccounts == nil {
		m.perAppStaticAccounts = make(map[string]string)
	}
	m.perAppStaticAccounts[appID] = accountID
	m.perAppStaticIPMu.Unlock()

	// Rebuild using every live or starting VM's lease. Apps without a
	// source keep their desired pin for their next wake.
	var revoke []*Instance
	m.mu.Lock()
	for id, inst := range m.live {
		if inst.AppID == appID {
			m.markAdoptionDirty(id)
			if (next != nil || blocked) && inst.Net.IPv6 {
				revoke = append(revoke, inst)
			}
		}
	}
	m.mu.Unlock()
	// A pinned app's egress must leave from its static address, which is
	// IPv4 only: running VMs lose IPv6 now, not at their next wake
	// (ADR-20261213134629 §1).
	for _, inst := range revoke {
		m.revokeTenantIPv6(ctx, inst)
	}
	if err := m.rebuildHostStaticEgressRules(ctx); err != nil {
		return err
	}
	return nil
}

// applyOneInstancePatch swaps both address families in a single nft transaction.
// Rule positions are retained before the DNS and terminal drops. Any execution
// or capture failure invalidates cached handles in the caller so retries rebuild.
func (m *Manager) applyOneInstancePatch(
	ctx context.Context,
	instanceID string,
	inst *Instance,
	netnsName string,
	v4New, v6New []string,
	handleV4, handleV6 uint64,
) (struct{ v4, v6 uint64 }, error) {
	var zero struct{ v4, v6 uint64 }
	// Join DNS, circuit and cleanup effects in the same lock order used by a
	// full policy replacement. Teardown cannot recycle this namespace mid-write.
	m.egressCircuitMu.Lock()
	defer m.egressCircuitMu.Unlock()
	unlock := m.lockInstanceNetworkPolicy(inst)
	defer unlock()
	m.mu.Lock()
	current := m.live[instanceID] == inst && m.pendingCleanup[instanceID] == nil
	m.mu.Unlock()
	if !current {
		return zero, errors.New("fcvm: allowlist original live target changed")
	}
	// Caller already short-circuited the set-equal case via
	// samePrefixSet and routed changes that need a full rebuild away
	// (egressAllowlistNeedsReplacement), so every family here either has a
	// rule to rewrite or a rule to drop.
	nx := func(parts ...string) []string {
		return append([]string{"ip", "netns", "exec", netnsName, "nft"}, parts...)
	}
	// The accept rule is swapped at its position before the DNS gate, SMTP
	// and terminal allowlist drops; delete-then-add appended it after them
	// (H10-36). See swapRuleArgv for why it is not `nft replace rule`.
	// A family emptied while the other keeps entries is deleted: the
	// terminal drop then rightly blocks that family.
	var ops [][]string
	addFamily := func(nftFamily string, handle uint64, next []string) {
		if handle == 0 {
			return
		}
		h := fmt.Sprintf("%d", handle)
		if next == nil {
			ops = append(ops, nx("delete", "rule", nftFamily, "faas", "forward", "handle", h))
			return
		}
		ops = append(ops, swapRuleArgv(next, nftFamily, h))
	}
	addFamily("ip", handleV4, v4New)
	addFamily("ip6", handleV6, v6New)
	// Idempotent fast-path: nothing to do.
	if len(ops) == 0 {
		return zero, nil
	}

	// Both families commit together. A failed IPv6 operation cannot strand
	// IPv4 on a new handle while the cache still points to its deleted rule.
	if err := m.runAtomicNetworkPolicy(ctx, netnsName, ops); err != nil {
		return zero, fmt.Errorf("allowlist patch: %w", err)
	}

	// Handle capture: re-list the chain (when captureRunner is wired)
	// so the next patch targets the rule as the kernel now numbers it.
	// A deleted family has no accept rule left. With a nil capture runner,
	// the new identity is unknown and the next update rebuilds.
	cap, err := m.networkCaptureRunner(ctx)
	if err != nil {
		return zero, err
	}
	capture := func(family string, next []string) (uint64, error) {
		if next == nil {
			return 0, nil
		}
		if cap == nil {
			return 0, nil
		}
		h, err := listChainHandles(ctx, cap, netnsName, family, "faas", "forward")
		if err != nil {
			return 0, err
		}
		return h, nil
	}
	newH4, err := capture("ip", v4New)
	if err != nil {
		return zero, err
	}
	newH6, err := capture("ip6", v6New)
	if err != nil {
		return zero, err
	}
	return struct{ v4, v6 uint64 }{v4: newH4, v6: newH6}, nil
}

// egressAllowlistNeedsReplacement reports a live allowlist change that the
// in-place patch cannot apply: adding the first entries or clearing the
// list (the terminal allowlist drop exists only when entries do), or a
// family gaining entries with no rule of its own to rewrite in place.
func egressAllowlistNeedsReplacement(prior, next []netip.Prefix, handleV4, handleV6 uint64) bool {
	if (len(prior) == 0) != (len(next) == 0) {
		return true
	}
	for _, p := range next {
		if p.Addr().Is4() && handleV4 == 0 || !p.Addr().Is4() && handleV6 == 0 {
			return true
		}
	}
	return false
}

// swapRuleArgv turns a rendered `… nft add rule <family> faas forward
// <spec>` argv into one nft transaction, `… nft insert rule <family> faas
// forward handle <h> <spec> ; delete rule <family> faas forward handle <h>`:
// the new rule lands at the old one's position and the old one goes, or
// neither happens. `nft replace rule` would be the direct form, but nftables
// 1.0.9 (Ubuntu 24.04, production) aborts on replace with an anonymous set
// ("BUG: unhandled op 2 … interval_set_eval"), so every live allowlist edit
// failed on prod after rc.263 shipped H10-36.
func swapRuleArgv(addArgv []string, nftFamily, handle string) []string {
	prefix := []string{"add", "rule", nftFamily, "faas", "forward"}
	for i := 0; i+len(prefix) <= len(addArgv); i++ {
		if slices.Equal(addArgv[i:i+len(prefix)], prefix) {
			out := append([]string{}, addArgv[:i]...)
			out = append(out, "insert", "rule", nftFamily, "faas", "forward", "handle", handle)
			out = append(out, addArgv[i+len(prefix):]...)
			return append(out, ";", "delete", "rule", nftFamily, "faas", "forward", "handle", handle)
		}
	}
	return addArgv
}

// samePrefixSet compares two prefix slices for set equality.
// Order independent (the renderer's partition is by family, not
// by input order). Used by UpdateEgressAllowlist's idempotent
// fast-path.
func samePrefixSet(a, b []netip.Prefix) bool {
	if len(a) != len(b) {
		return false
	}
	used := make([]bool, len(b))
next:
	for _, pa := range a {
		for i, pb := range b {
			if used[i] {
				continue
			}
			if pa == pb {
				used[i] = true
				continue next
			}
		}
		return false
	}
	return true
}

func sameFirewallRules(a, b []netns.PrivateNetworkFirewallRule) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Direction != b[i].Direction || a[i].Protocol != b[i].Protocol || !samePrefixSet(a[i].CIDRs, b[i].CIDRs) || len(a[i].Ports) != len(b[i].Ports) {
			return false
		}
		for j := range a[i].Ports {
			if a[i].Ports[j] != b[i].Ports[j] {
				return false
			}
		}
	}
	return true
}

func cloneNetnsPrivateNetworkFirewallRules(in []netns.PrivateNetworkFirewallRule) []netns.PrivateNetworkFirewallRule {
	if len(in) == 0 {
		return nil
	}
	out := make([]netns.PrivateNetworkFirewallRule, len(in))
	for i, rule := range in {
		out[i] = rule
		out[i].CIDRs = append([]netip.Prefix(nil), rule.CIDRs...)
		out[i].Ports = append([]netns.PrivateNetworkFirewallPortRange(nil), rule.Ports...)
	}
	return out
}

func toNetnsPrivateNetworkFirewallRules(raw []api.PrivateNetworkFirewallRule) ([]netns.PrivateNetworkFirewallRule, error) {
	out := make([]netns.PrivateNetworkFirewallRule, 0, len(raw))
	for i, rule := range raw {
		converted := netns.PrivateNetworkFirewallRule{Direction: rule.Direction, Protocol: rule.Protocol}
		for _, value := range rule.CIDRs {
			prefix, err := netip.ParsePrefix(value)
			if err != nil {
				return nil, fmt.Errorf("rule %d CIDR %q: %w", i, value, err)
			}
			converted.CIDRs = append(converted.CIDRs, prefix.Masked())
		}
		for _, value := range rule.Ports {
			parts := strings.Split(value, "-")
			start, err := strconv.ParseUint(parts[0], 10, 16)
			if err != nil {
				return nil, fmt.Errorf("rule %d port %q: %w", i, value, err)
			}
			end := start
			if len(parts) == 2 {
				end, err = strconv.ParseUint(parts[1], 10, 16)
				if err != nil {
					return nil, fmt.Errorf("rule %d port %q: %w", i, value, err)
				}
			}
			converted.Ports = append(converted.Ports, netns.PrivateNetworkFirewallPortRange{Start: uint16(start), End: uint16(end)})
		}
		out = append(out, converted)
	}
	return out, nil
}

// setupNetwork realises the per-instance topology (veth/tap/addressing), applies
// the per-plan tc egress cap on the host-side veth, and then loads the
// nftables ruleset that publishes the guest and enforces the egress policy
// (§7/§11). Commands run in order, stopping at the first error; a failure
// leaves the caller's deferred cleanup to unwind everything (invariant §6.2-5).
// The DNAT rules must land before readiness is probed, so they run here, inside
// the setup phase, rather than after bringUp.
//
// Ordering matters on snapshot-restore Wake (the netns outlives the VM):
// each ruleset's reset (`tc qdisc del`, `nft delete table`) runs best-effort
// BEFORE its strict add, so the second `add` does not collide. Both resets
// exit non-zero on a fresh netns / brand-new veth; those failures are
// expected and logged at Debug.
func (m *Manager) setupNetwork(ctx context.Context, nc netns.Config) error {
	ctx, err := m.nativeNetworkContext(ctx, nc.Instance, "", nativeHostHelperEffect)
	if err != nil {
		return err
	}
	if err := m.validateNativeNetworkConfig(ctx, nc); err != nil {
		return err
	}
	if nc.PublicForwarding {
		m.retainPublicForwardHostPolicy()
		if err := m.runNftCommands(ctx, "", netns.PublicForwardPolicyCommands()); err != nil {
			return fmt.Errorf("public forward host generation guard: %w", err)
		}
	}
	if m.resourceJournal != nil {
		return m.setupJournalNetwork(ctx, nc)
	}
	// A crashed vmmd/jailer can leave a regular namespace marker behind even
	// after `ip netns del` reports an invalid peer. Clear that exact stale
	// marker before reusing the allocator-derived name; a real mounted netns
	// is still handled by iproute2, while only a regular file reaches the
	// filesystem fallback.
	if err := m.runNetworkCommand(ctx, []string{"ip", "netns", "del", nc.Netns}); err != nil {
		m.log.Debug("stale netns cleanup (best-effort)",
			"instance", nc.Instance, "netns", nc.Netns, "err", err)
	}
	if err := m.removeScopedStaleNetnsMarker(ctx, nc.Netns); err != nil {
		return err
	}
	if nc.VethHost != "" {
		if err := m.runNetworkCommand(ctx, []string{"ip", "link", "del", nc.VethHost}); err != nil {
			m.log.Debug("stale veth cleanup (best-effort)",
				"instance", nc.Instance, "veth", nc.VethHost, "err", err)
		}
	}
	if nc.PrivateVethHost != "" {
		if err := m.runNetworkCommand(ctx, []string{"ip", "link", "del", nc.PrivateVethHost}); err != nil {
			m.log.Debug("stale private veth cleanup (best-effort)",
				"instance", nc.Instance, "veth", nc.PrivateVethHost, "err", err)
		}
	}
	if err := m.runIPSetupCommands(ctx, nc.SetupCommands()); err != nil {
		return err
	}

	// SetupCommands strictly creates a new namespace and veth after the
	// stale-object cleanup above. Their old nft tables and qdisc cannot
	// belong to these new objects. If creation fails, stop before policy;
	// otherwise install the complete policy without resetting empty state.
	if nc.EgressMbit > 0 {
		if err := m.runCommands(ctx, nc.TcCommands()); err != nil {
			return fmt.Errorf("tc egress cap: %w", err)
		}
	}

	return m.runNftCommands(ctx, nc.Netns, nc.NftCommands())
}

// privateVethNames derives a bounded, slot-unique side-link pair. The
// allocator slot is already exclusive for the lifetime of a VM, so no global
// registry is needed and teardown can deterministically recover the root end.
func privateVethNames(slot int) (string, string) {
	return fmt.Sprintf("gpn-h%05d", slot), fmt.Sprintf("gpn-p%05d", slot)
}

// runNftCommands loads the per-instance ruleset through one nft process when
// the runner supports stdin. A default ruleset contains dozens of individual
// rules; spawning ip+nsenter+nft once per rule accounted for a measurable
// fraction of every restore despite the kernel work itself being tiny.
func (m *Manager) runNftCommands(ctx context.Context, netnsName string, cmds [][]string) error {
	runner, err := m.networkCommandRunner(ctx)
	if err != nil {
		return err
	}
	inputRunner, ok := runner.(InputRunner)
	if !ok && netnsName == "" {
		return errors.New("public forward host guard requires an atomic nft transaction")
	}
	if !ok || len(cmds) == 0 {
		return m.runCommands(ctx, cmds)
	}
	prefix := []string{"ip", "netns", "exec", netnsName, "nft"}
	if netnsName == "" {
		prefix = []string{"nft"}
	}
	var script strings.Builder
	for _, argv := range cmds {
		if len(argv) <= len(prefix) || !slices.Equal(argv[:len(prefix)], prefix) {
			return fmt.Errorf("unexpected nft command prefix: %v", argv)
		}
		script.WriteString(strings.Join(argv[len(prefix):], " "))
		script.WriteByte('\n')
	}
	batchArgv := append(append([]string{}, prefix...), "-f", "-")
	if err := inputRunner.RunInput(ctx, batchArgv, []byte(script.String())); err != nil {
		return fmt.Errorf("nft ruleset batch: %w", err)
	}
	return nil
}

// removeStaleNetnsMarker removes only a regular file in the iproute2 netns
// directory. It is a recovery path for a partially-created namespace marker;
// mounted namespaces and other filesystem objects are left to iproute2.
func removeStaleNetnsMarker(name string) {
	path := filepath.Join("/run/netns", name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	_ = os.Remove(path)
}

// runCommands runs each argv in order, stopping at the first error. The argv
// is included in the wrapped error so the failure is identifiable in logs.
func (m *Manager) runCommands(ctx context.Context, cmds [][]string) error {
	runner, err := m.networkCommandRunner(ctx)
	if err != nil {
		return err
	}
	for _, argv := range cmds {
		if err := runner.Run(ctx, argv); err != nil {
			return fmt.Errorf("%v: %w", argv, err)
		}
	}
	return nil
}

// CaptureRunner is the stdout-aware slice of the host command
// runner. The plain Runner interface only returns error; the
// in-place allowlist patch (PR-B) needs to read `nft -a list
// chain` output to resolve the kernel-assigned handle of the
// just-added rule. Production wires an adapter that wraps
// exec.CommandContext with CombinedOutput; unit tests stub
// through WithCaptureRunner. Nil is a valid value: the wake path
// then leaves AllowlistHandle{V4,V6} at 0. The next update reconstructs
// any family whose live rule identity cannot be established.
type CaptureRunner interface {
	RunCapture(ctx context.Context, argv []string) ([]byte, error)
}

// WithCaptureRunner installs the capture runner post-construction.
// Returns the receiver so cmd/vmmd can chain it on NewManager.
//
//	vmm := fcvm.NewManager(...).WithCaptureRunner(cap)
func (m *Manager) WithCaptureRunner(cap CaptureRunner) *Manager {
	m.captureRunner = cap
	return m
}

// captureAllowlistHandles (tier-2 PR-B, called from Wake after
// setupNetwork + runCommands(NftCommands)) reads the kernel-
// assigned nft handle of each per-family allowlist accept rule
// just emitted by the renderer. Best-effort: returns (0, 0, nil)
// when (a) the capture runner is nil, (b) the chain is empty
// (no rule was emitted — empty EgressAllowlist), or (c) the
// handle substring can't be matched against the renderer
// invariant. The metal test exercises the success path; the
// unit suite stubs the runner to verify the Wake path tolerates
// capture failure.
func (m *Manager) captureAllowlistHandles(ctx context.Context, netnsName string) (uint64, uint64, error) {
	cap, scopeErr := m.networkCaptureRunner(ctx)
	if scopeErr != nil {
		return 0, 0, scopeErr
	}
	if cap == nil {
		return 0, 0, nil
	}
	hV4, errV4 := listChainHandles(ctx, cap, netnsName, "ip", "faas", "forward")
	if errV4 != nil {
		return 0, 0, errV4
	}
	hV6, errV6 := listChainHandles(ctx, cap, netnsName, "ip6", "faas", "forward")
	if errV6 != nil {
		return 0, 0, errV6
	}
	return hV4, hV6, nil
}

// captureAllowlistHandlesForWake avoids nft list operations for families that
// cannot contain an allowlist rule. Config.NftCommands emits no rule when the
// effective allowlist is empty, and emits one rule only for each address family
// represented in the list. Keep the general captureAllowlistHandles method
// unchanged for live-patch paths, where a caller may need to inspect an
// already-rendered chain.
func (m *Manager) captureAllowlistHandlesForWake(ctx context.Context, netnsName string, allowlist []netip.Prefix) (uint64, uint64, error) {
	cap, scopeErr := m.networkCaptureRunner(ctx)
	if scopeErr != nil {
		return 0, 0, scopeErr
	}
	if cap == nil {
		return 0, 0, nil
	}
	var hasV4, hasV6 bool
	for _, prefix := range allowlist {
		switch {
		case prefix.Addr().Is4():
			hasV4 = true
		case prefix.Addr().Is6():
			hasV6 = true
		}
	}
	if !hasV4 && !hasV6 {
		return 0, 0, nil
	}

	var hV4, hV6 uint64
	if hasV4 {
		var err error
		hV4, err = listChainHandles(ctx, cap, netnsName, "ip", "faas", "forward")
		if err != nil {
			return 0, 0, err
		}
	}
	if hasV6 {
		var err error
		hV6, err = listChainHandles(ctx, cap, netnsName, "ip6", "faas", "forward")
		if err != nil {
			return 0, 0, err
		}
	}
	return hV4, hV6, nil
}

func (m *Manager) capturePrivateNetworkHandlesForWake(ctx context.Context, netnsName string, cidrs []netip.Prefix) (uint64, uint64, error) {
	cap, scopeErr := m.networkCaptureRunner(ctx)
	if scopeErr != nil {
		return 0, 0, scopeErr
	}
	if cap == nil || len(cidrs) == 0 {
		return 0, 0, nil
	}
	h4, err := listPrivateNetworkHandle(ctx, cap, netnsName, "ip", cidrs)
	if err != nil {
		return 0, 0, err
	}
	h6, err := listPrivateNetworkHandle(ctx, cap, netnsName, "ip6", cidrs)
	if err != nil {
		return 0, 0, err
	}
	return h4, h6, nil
}

// listChainHandles runs `ip netns exec <ns> nft -a list chain
// <family> faas forward` and returns the handle of the rule that
// matches the allowlist-renderer invariant
// `iifname "<tap>" <family> daddr { … } tcp dport != <blocked> accept`.
// Both the legacy port-25 guard and the current canonical blocked set qualify.
// Returns 0 when the rule is absent or ambiguous.
//
// The renderer always emits tap0 (identical in every netns per
// ADR-009) so the substring is well-defined. If a future renderer
// lets tap vary per instance, this helper needs to take the tap
// name as a parameter.
func listChainHandles(ctx context.Context, cap CaptureRunner, netnsName, family, table, chain string) (uint64, error) {
	argv := []string{"ip", "netns", "exec", netnsName, "nft", "-a", "-n", "list", "chain", family, table, chain}
	out, err := cap.RunCapture(ctx, argv)
	if err != nil {
		return 0, fmt.Errorf("nft -a list chain %s %s %s: %w", family, table, chain, err)
	}
	// Match the public CIDR exception, including its explicit SMTP exclusion.
	//
	// Output sample:
	//   chain forward {
	//    type filter hook forward priority 0; policy accept;
	//    iifname "tap0" ip daddr { 1.2.3.0/24 } tcp dport != 25 accept # handle 42
	//   }
	needleAllow := `iifname "tap0" ` + family + ` daddr`
	var matched uint64
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := strings.Join(strings.Fields(scanner.Text()), " ")
		// A legacy SMTP exclusion or the current blocked-port set identifies
		// the public CIDR exception. Private/database accepts cannot supply it.
		if !strings.Contains(line, needleAllow) || !publicAllowlistGuard(line) {
			continue
		}
		idx := strings.LastIndex(line, "# handle ")
		if idx < 0 {
			continue
		}
		tail := strings.TrimSpace(line[idx+len("# handle "):])
		// Strip trailing `}` if the chain closes on the same
		// physical line (some nft versions fold the closing brace).
		if i := strings.IndexAny(tail, " }"); i >= 0 {
			tail = tail[:i]
		}
		h, perr := strconv.ParseUint(tail, 10, 64)
		if perr != nil {
			continue
		}
		if matched != 0 {
			return 0, nil // Unknown/duplicate legacy rules require a full rebuild.
		}
		matched = h
	}
	// Only one public allowlist rule may identify this address family.
	return matched, nil
}

// Numeric listings make the current anonymous port set comparable to the
// renderer, while legacy port-25 rules remain identifiable during upgrades.
func publicAllowlistGuard(line string) bool {
	_, tail, ok := strings.Cut(line, " tcp dport != ")
	if !ok {
		return false
	}
	guard, _, ok := strings.Cut(tail, " accept # handle ")
	if !ok {
		return false
	}
	return guard == "25" || strings.ReplaceAll(guard, " ", "") == "{"+netns.AllowlistBlockedPortsSet()+"}"
}

// listPrivateNetworkHandle resolves the handle for a private-network accept
// rule by matching its family and every rendered CIDR. The public allowlist
// v4 rule contains a TCP-port expression, so excluding that shape prevents a
// private update from deleting the wrong rule.
func listPrivateNetworkHandle(ctx context.Context, cap CaptureRunner, netnsName, family string, prefixes []netip.Prefix) (uint64, error) {
	if cap == nil || len(prefixes) == 0 {
		return 0, nil
	}
	out, err := cap.RunCapture(ctx, []string{"ip", "netns", "exec", netnsName, "nft", "-a", "list", "chain", family, "faas", "forward"})
	if err != nil {
		return 0, err
	}
	needle := `iifname "tap0" ` + family + ` daddr`
	familyPrefixes := make([]netip.Prefix, 0, len(prefixes))
	for _, p := range prefixes {
		if p.Addr().Is4() == (family == "ip") {
			familyPrefixes = append(familyPrefixes, p)
		}
	}
	if len(familyPrefixes) == 0 {
		return 0, nil
	}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.Contains(line, needle) || strings.Contains(line, "tcp dport") {
			continue
		}
		matches := true
		for _, p := range familyPrefixes {
			if !strings.Contains(line, p.String()) {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		idx := strings.LastIndex(line, "# handle ")
		if idx < 0 {
			continue
		}
		tail := strings.TrimSpace(line[idx+len("# handle "):])
		if i := strings.IndexAny(tail, " }"); i >= 0 {
			tail = tail[:i]
		}
		h, parseErr := strconv.ParseUint(tail, 10, 64)
		if parseErr == nil {
			return h, nil
		}
	}
	return 0, nil
}

// Failed cleanup retains the exact incarnation and removes readiness authority.
func (m *Manager) retainUncertainInstance(inst *Instance) {
	m.mu.Lock()
	m.live[inst.Lease.Instance] = inst
	delete(m.cidToID, GuestVsockCID(inst.Lease.Slot))
	m.mu.Unlock()
}

// discard is an io.Writer sink for the nil-logger fallback.
type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// buildWorkloadsForColdBoot (issue #463 / ADR-069 / PR-B)
// assembles the per-workload drive slice cold-boot stages.
// Returns nil when WakeRequest.Sidecars is empty so BootColdBoot
// falls through to the legacy single-workload path (LayerKey);
// otherwise returns [main, sidecar-1, …, sidecar-N] where
// the main workload's StorageKey is taken from req.LayerKey.
//
// The drive-slot suffix uses DriveSidecarPrefix + index so
// guest-init's overlay assembly can key off it; the per-
// workload cgroup (PR-B's nested scope) uses WorkloadSpec.Name
// as the leaf directory under the instance cgroup.
func buildWorkloadsForColdBoot(req WakeRequest) []WorkloadSpec {
	if len(req.Sidecars) == 0 {
		return nil
	}
	// Reject any sidecar named "main" (PR-B review finding #3).
	// The "main" leaf is reserved for the main workload (Workloads[0]
	// below) — it doubles as the cgroup scope name under the
	// per-instance scope (writeWorkloadCgroup) and as the
	// guest-init orchestrator's filter key in runCharacterizationForSup
	// (only the main supervisor's PID drives bind detection). A
	// sidecar that shadows the name would either (a) collide on
	// the cgroup mkdir path or (b) silently take over the
	// characterize probe. apid's API gate (PR-A) blocks the same
	// name on POST, but this is the host-side defence-in-depth so
	// an older apid or a hand-crafted WakeRequest from a metal
	// test cannot bypass it. We skip the offending sidecar so a
	// single bad entry doesn't fail the whole deployment; the
	// apid gate's error message is the user-facing surface.
	out := make([]WorkloadSpec, 0, len(req.Sidecars))
	// Workloads[0] is always the main workload.
	out = append(out, WorkloadSpec{
		Name:       WorkloadNameMain,
		Type:       WorkloadNameMain,
		StorageKey: req.LayerKey,
		DriveID:    DriveLayerMain,
		RamMB:      req.MemSizeMiB,
		// The app-wide VM parent cgroup is authoritative for main-workload
		// CPU. A duplicate guest leaf ceiling would prevent live increases
		// from taking effect until the next Wake.
		CPUMillicores: 0,
		Port:          req.Port,
		Essential:     true,
		DependsOn:     append([]api.WorkloadDependency(nil), req.MainDependsOn...),
	})
	for _, sc := range req.Sidecars {
		if sc.Name == WorkloadNameMain {
			continue
		}
		out = append(out, WorkloadSpec{
			Name:            sc.Name,
			Type:            sc.Type,
			Image:           sc.Image,
			StorageKey:      sc.StorageKey,
			DriveID:         sc.DriveID, // imaged populated this on the wire
			RamMB:           sc.RamMB,
			CPUMillicores:   sc.CPUMillicores,
			ScratchMB:       sc.ScratchMB,
			DiskIOProfile:   sc.DiskIOProfile,
			Port:            sc.Port,
			Essential:       sc.Essential,
			StartupProbe:    cloneWorkloadProbe(sc.StartupProbe),
			LivenessProbe:   cloneWorkloadProbe(sc.LivenessProbe),
			ReadinessProbe:  cloneWorkloadProbe(sc.ReadinessProbe),
			Cmd:             append([]string(nil), sc.Cmd...),
			Entrypoint:      append([]string(nil), sc.Entrypoint...),
			DependsOn:       append([]api.WorkloadDependency(nil), sc.DependsOn...),
			SealedEnv:       append([]SealedEnvEntry(nil), sc.SealedEnv...),
			SealedSecrets:   append([]SealedEnvEntry(nil), sc.SealedSecrets...),
			GrantedEnvNames: append([]string(nil), sc.GrantedEnvNames...),
			preparedEnvJSON: append([]byte(nil), sc.preparedEnvJSON...),
		})
	}
	return out
}

func validateMainWorkloadDependencyTargets(dependencies []api.WorkloadDependency, sidecars []WorkloadSpec) error {
	if len(dependencies) > api.WorkloadDependencyCapMax {
		return fmt.Errorf("main has %d dependencies; max is %d", len(dependencies), api.WorkloadDependencyCapMax)
	}
	types := make(map[string]string, len(sidecars))
	for _, sidecar := range sidecars {
		types[sidecar.Name] = sidecar.Type
	}
	seen := make(map[string]struct{}, len(dependencies))
	for _, dependency := range dependencies {
		if _, duplicate := seen[dependency.Name]; duplicate {
			return fmt.Errorf("main depends on %q more than once", dependency.Name)
		}
		seen[dependency.Name] = struct{}{}
		typeName, exists := types[dependency.Name]
		if !exists {
			return fmt.Errorf("main depends on unknown workload %q", dependency.Name)
		}
		if typeName != string(api.SidecarTypeSidecar) {
			return fmt.Errorf("main dependency %q must target a long-running sidecar", dependency.Name)
		}
		switch dependency.Condition {
		case "", api.WorkloadDependencyStarted, api.WorkloadDependencyHealthy, api.WorkloadDependencyCompletedSuccessfully:
		default:
			return fmt.Errorf("main dependency %q has invalid condition %q", dependency.Name, dependency.Condition)
		}
	}
	return nil
}

func cloneWorkloadProbe(in *api.SidecarProbe) *api.SidecarProbe {
	if in == nil {
		return nil
	}
	out := *in
	out.Test = append([]string(nil), in.Test...)
	if in.Exec != nil {
		execProbe := *in.Exec
		execProbe.Command = append([]string(nil), in.Exec.Command...)
		out.Exec = &execProbe
	}
	if in.HTTPGet != nil {
		httpProbe := *in.HTTPGet
		out.HTTPGet = &httpProbe
	}
	if in.TCPSocket != nil {
		tcpProbe := *in.TCPSocket
		out.TCPSocket = &tcpProbe
	}
	if in.GRPC != nil {
		grpcProbe := *in.GRPC
		out.GRPC = &grpcProbe
	}
	return &out
}

// buildWorkloadsForRestore is the wake-restore twin of
// buildWorkloadsForColdBoot (issue #463 / ADR-069 / PR-B).
// The cold-boot helper derives Workloads from req.LayerKey +
// req.Sidecars; the restore twin must use the SAME shape so
// the per-workload drive ordering matches across first-boot
// and every subsequent wake. Future restore-side state
// (snapshot hash, etc.) should be threaded here when PR-C
// wires the snapshot-blob-per-workload invariant.
func buildWorkloadsForRestore(req WakeRequest) []WorkloadSpec {
	return buildWorkloadsForColdBoot(req)
}

// workloadNamesFor (issue #463 / ADR-069 / PR-B) returns the
// child-scope names that writeWorkloadCgroup populates under
// the per-instance scope at Wake time. Returns nil (= legacy
// single-workload path) when Sidecars is empty so the deferred
// child-scope removal in cleanup is a no-op for pre-PR-B
// callers. The ordering is "main" first, then sidecars in
// req.Sidecars order; this matches the deduping order in
// buildWorkloadsForColdBoot so the two helper outputs stay
// in lockstep.
func workloadNamesFor(sidecars []WorkloadSpec) []string {
	if len(sidecars) == 0 {
		return nil
	}
	out := make([]string, 0, len(sidecars))
	out = append(out, WorkloadNameMain)
	for _, sc := range sidecars {
		out = append(out, sc.Name)
	}
	return out
}

// layerKeyForColdBoot (issue #463 / ADR-069 / PR-B) returns the
// LayerKey to stamp on the ColdBootSpec. Empty when Workloads
// is non-empty so the spec's "LayerKey must be empty when
// Workloads is set" Validate check accepts it; non-empty on
// the legacy single-workload path so the BootColdBoot branch
// that resolves spec.LayerKey runs unchanged. The two are
// mutually exclusive — never both populated.
func layerKeyForColdBoot(req WakeRequest) string {
	if len(req.Sidecars) > 0 {
		return ""
	}
	if req.sandboxColdLayerKey != "" {
		return req.sandboxColdLayerKey
	}
	return req.LayerKey
}

// UpdateEgressPorts replaces the extra egress ports (ADR-361) on every live
// instance of appID: the per-instance egress_ports set is swapped in one nft
// transaction per instance. New wakes read the ports from their request.
// Instances whose set already matches are skipped.
func (m *Manager) UpdateEgressPorts(ctx context.Context, appID string, extra []uint16) error {
	unlock, err := m.lockAppEgressPolicy(ctx, appID)
	if err != nil {
		return err
	}
	defer unlock()
	if m.hasRevisionedAppEgressPolicy(appID) {
		return fmt.Errorf("fcvm: legacy egress ports update cannot replace revisioned policy")
	}
	return m.updateEgressPorts(ctx, appID, extra)
}

func (m *Manager) updateEgressPorts(ctx context.Context, appID string, extra []uint16) error {
	if appID == "" {
		return fmt.Errorf("fcvm: UpdateEgressPorts: empty app_id")
	}
	type target struct {
		instance   *Instance
		generation string
		id         string
		nc         netns.Config
	}
	var targets []target
	m.mu.Lock()
	for id, inst := range m.live {
		if inst.AppID != appID || inst.QualificationOnly || inst.Net.Netns == "" {
			continue
		}
		ports := tenantEgressPorts(inst.Plan, extra)
		if !inst.egressPortsUncertain && slices.Equal(inst.Net.EgressPorts, ports) {
			continue
		}
		nc := inst.Net
		nc.EgressPorts = ports
		targets = append(targets, target{instance: inst, generation: inst.nativeGeneration, id: id, nc: nc})
	}
	m.mu.Unlock()
	var errs []error
	for _, t := range targets {
		ctx, err := m.nativeInstanceNetworkContext(ctx, t.id, t.generation)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := m.runNftCommands(ctx, t.nc.Netns, t.nc.EgressPortsUpdateCommands()); err != nil {
			m.mu.Lock()
			if inst := m.live[t.id]; inst == t.instance {
				inst.egressPortsUncertain = true
			}
			m.mu.Unlock()
			errs = append(errs, fmt.Errorf("fcvm: update egress ports for %s: %w", t.id, err))
			continue
		}
		m.mu.Lock()
		if inst := m.live[t.id]; inst == t.instance {
			inst.Net.EgressPorts = t.nc.EgressPorts
			inst.egressPortsUncertain = false
		}
		m.mu.Unlock()
	}
	return errors.Join(errs...)
}

// wakeGuestMemoryMiB matches scheduler admission and billing: main RAM plus
// explicitly allocated companion RAM. The host adds its overhead separately.
func wakeGuestMemoryMiB(req WakeRequest) int {
	companionRAM := make([]int, len(req.Sidecars))
	for i, workload := range req.Sidecars {
		companionRAM[i] = workload.RamMB
	}
	return api.BillableRAMMBWithSidecars(req.MemSizeMiB, companionRAM) - api.PerVMOverheadMB
}

// Older companion snapshots contain only the main app's physical RAM.
// A snapshot cannot grow RAM on restore; unknown or different logical memory
// lengths must use the cold fallback. Single-workload compatibility is retained.
func companionSnapshotMemoryMatches(req WakeRequest) bool {
	if len(req.Sidecars) == 0 {
		return true
	}
	return req.Snapshot != nil && req.Snapshot.MemBytes == int64(wakeGuestMemoryMiB(req))<<20
}
