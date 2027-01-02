// Package vmmdgrpc turns pkg/fcvm.Manager into the gRPC service defined in
// api/proto/onebox/faas/vmmd/v1. Handlers stay thin — each one wraps a single
// Manager call and translates its result into the proto envelope. The wire
// shape is fixed by ADR-013/014/016; this file does not invent fields.
//
// Every handler ≤ 50 lines per spec §Conventions line 472. Anything bigger
// gets extracted to proto.go (type adapters) or stats.go (Stats workload).

package vmmdgrpc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/fcvm/activity"
	"github.com/onebox-faas/faas/pkg/fcvm/cpustats"
	"github.com/onebox-faas/faas/pkg/fcvm/leakcheck"
	"github.com/onebox-faas/faas/pkg/fcvm/logbuf"
	"github.com/onebox-faas/faas/pkg/fcvm/netstats"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/leaser"
	"github.com/onebox-faas/faas/pkg/privatenetwork"
	"github.com/onebox-faas/faas/pkg/sched/flowcount"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/vmmdmount"
	"github.com/onebox-faas/faas/pkg/whycopy"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// VmmdAPI is the slice of pkg/fcvm.Manager that the handlers need. Defined
// here (not imported) so the unit tests can pass a fake without depending
// on the firecracker side effects.
type VmmdAPI interface {
	Wake(ctx context.Context, req fcvm.WakeRequest) (*fcvm.Instance, error)
	Park(ctx context.Context, instance string, spec fcvm.SnapshotSpec) (fcvm.SnapshotInfo, error)
	Destroy(ctx context.Context, instance string) error
	DestroyWithExport(ctx context.Context, instance, exportDir string) (int, error)
	LiveCount() int
	LeasedCount() int
	// NetnsFor is the issue #98 / ADR-028 + ADR-047 bridge: the
	// ForwardHTTPStream handler needs the per-instance netns name
	// (fc-<instance>) to nsenter before dialing
	// netns.GuestIP:netns.AppPort. Defined here (not in
	// pkg/vmmdgrpc/forward.go) so the Server struct's interface
	// check catches a Manager wiring gap at compile time.
	NetnsFor(instance string) (string, bool)
	// UpdateEgressAllowlist (ADR-031 + ADR-033, tier-2 PR-B) walks
	// the live-instance map and applies the new per-app egress
	// allowlist in-place via incremental nft patch. Idempotent: an
	// empty allowlist flips the chain policy back to accept; an
	// allowlist equal to the cached prior one is a no-op. schedd
	// invokes this from the egress-drift subscriber
	// (pkg/sched/egress_drift.go) on every pg_notify app_changed
	// payload with kind="updated".
	UpdateEgressAllowlist(ctx context.Context, appID string, allowlist []netip.Prefix) error
	// InstancePID (M8 §11 — seccomp assertion) returns the host PID
	// of the running jailer child for instance, or (0, false) if
	// the instance is not currently alive. The SeccompStatus gRPC
	// handler reads /proc/<pid>/status to verify the jailer default
	// seccomp filter is in place. Defined on VmmdAPI (not on
	// pkg/fcvm.Manager) so the handler reads through the narrow
	// seam the Manager already exposes — no new Manager method.
	InstancePID(instance string) (int, bool)
	// LogRing (issue #254 / Move 4) returns the per-instance ring
	// buffer of stdout/stderr lines the ringWriter in pkg/fcvm/vmm.go
	// is filling from firecracker's own stdout. nil when the instance
	// is not alive on this vmmd (the Logs handler maps nil to NotFound).
	LogRing(instance string) *logbuf.Ring
	// MountParentExt4 (ADR-053) loopback-mounts the parent base ext4
	// identified by `storageKey` read-only and returns the absolute
	// host path of the mountpoint. vmmd is the only root component
	// (spec §11); imaged (User=faas-imaged, NoNewPrivileges=yes)
	// cannot mount on its own. Returns ErrNotFound when the storage
	// key isn't published (imaged's parent must already be staged via
	// EnsureBases before any child re-stage fires this).
	MountParentExt4(ctx context.Context, storageKey string) (string, error)
	// MaterializeParentExt4 copies a parent ext4 tree into a shared staging
	// directory while the root-owned vmmd process can still see its mount.
	MaterializeParentExt4(ctx context.Context, storageKey, targetDir string) error
	// UmountParentExt4 (ADR-053) releases a mount MountParentExt4
	// previously returned. Idempotent on unknown mountpoints so
	// imaged's defer-after-error pattern is safe.
	UmountParentExt4(ctx context.Context, mountpoint string) error
	// MountOverlayParent (ADR-075 / DEPLOY-1) issues an overlayfs
	// mount on behalf of imaged. lowerdir is a path under
	// /srv/fc/parent/ that MountParentExt4 returned; upperdir,
	// workdir, and merged are paths under
	// /dev/shm/faas-base-staging/. The mount satisfies the
	// kernel's overlayfs tmpfile contract (host /tmp is ext4
	// and cannot host the workdir's atomic rename cycle). This
	// RPC replaces the unix.Mount(2) syscall that used to live
	// in pkg/imaged under AmbientCapabilities=cap_sys_admin —
	// the architectural violation DEPLOY-1 erases.
	MountOverlayParent(ctx context.Context, lowerdir, upperdir, workdir, merged string) error
	// UmountOverlayParent (ADR-075 / DEPLOY-1) releases an
	// overlay mount MountOverlayParent previously returned.
	// Idempotent on unknown mountpoints so imaged's
	// defer-after-error pattern is safe.
	UmountOverlayParent(ctx context.Context, merged string) error
	// MarkInstanceFrameworkReady (issue #470 / PR #470-FU-B)
	// stamps the per-instance `framework_ready_at` clock on the
	// live Instance, observes the
	// vmmd_guest_framework_warmup_seconds histogram (if wired),
	// and returns the values the gRPC handler needs to publish
	// back to schedd (instance id + app id + runtime). Returns
	// (false, "", "", nil) when the instance is unknown — the wire
	// RPC translates that to a NotFound gRPC code so a stale
	// DGRAM receipt from a guest that's already gone is a clean,
	// observable error rather than a silent success.
	MarkInstanceFrameworkReady(ctx context.Context, instance string, warmupMs int64) (stamped bool, appID, runtime string, err error)
	// WarmSnapshot (issue #470 / PR #470-FU-A) is the warm-tier
	// capture entry point. See Manager.WarmSnapshot for the
	// full contract. The handler is intentionally narrow — it
	// just lifts the wire fields into a SnapshotSpec and
	// translates the Manager error into an Internal gRPC code
	// (the engine's captureWarmSnapshotLocked decides whether
	// to Destroy the VM on failure).
	WarmSnapshot(ctx context.Context, instance string, spec fcvm.SnapshotSpec) (fcvm.SnapshotInfo, error)
	// SignalAndKill (M-2 / ADR-138 §Decision 1) is the
	// graceful signal-then-grace-then-SIGKILL stop sequence.
	// signal is the POSIX signal number to send (0 = use
	// manifest StopSignal, defaulting to SIGTERM). grace is
	// the upper bound on clean-shutdown wait. Returns
	// (killSignalSent, exitCode, err); killSignalSent=true
	// means the grace window expired and vmmd escalated to
	// SIGKILL. The gRPC handler lifts these into the
	// StopInstanceResponse envelope. Unknown instances
	// return (false, 0, nil) so the gRPC surface is
	// idempotent — same shape as Destroy.
	SignalAndKill(ctx context.Context, instance string, signal int32, graceSeconds int32) (killSignalSent bool, exitCode int32, err error)
}

// wakeNetworkReadyVMM is the optional fast-wake seam implemented by
// fcvm.Manager. Test doubles and alternate VMMs can keep implementing VmmdAPI;
// they fall back to the ordinary Wake call without bridge prewarming.
type wakeNetworkReadyVMM interface {
	WakeWithNetworkReady(context.Context, fcvm.WakeRequest, fcvm.WakeNetworkReadyHook) (*fcvm.Instance, error)
}

// JobVMMAPI is the optional job-task slice of fcvm.Manager. It is deliberately
// separate from VmmdAPI so existing vmmd test fakes and non-job integrations
// do not need to grow job-specific methods.
type JobVMMAPI interface {
	BootJob(context.Context, fcvm.JobBootRequest) (*fcvm.Instance, error)
	WaitJobExit(context.Context, string, time.Duration) (fcvm.JobExitPayload, error)
}

type JobStartVMMAPI interface {
	ReleaseJobStart(context.Context, string) error
}

// ExecutionVMMAPI is the optional post-restore execution surface. Keeping it
// separate from VmmdAPI preserves compatibility with older vmmd fakes and
// makes capability negotiation explicit: a node without a configured
// execution dialer returns Unimplemented before it sees caller source.
type ExecutionVMMAPI interface {
	ExecuteExecution(context.Context, string, executionproto.Request) (executionproto.Result, error)
}

// ExecutionOutputVMMAPI is the optional live-output capability. It is kept
// separate from ExecutionVMMAPI so older vmmd fakes and mixed-version nodes
// can continue serving the unary execution RPC.
type ExecutionOutputVMMAPI interface {
	ExecuteExecutionWithOutput(context.Context, string, executionproto.Request, executionproto.OutputReceiver) (executionproto.Result, error)
}

// ExecutionBrokerVMMAPI is the optional full-duplex guest broker capability.
// Keeping it separate preserves compatibility for vmmd instances that have
// not yet enabled managed Runs integrations.
type ExecutionBrokerVMMAPI interface {
	ExecuteExecutionWithBroker(context.Context, string, executionproto.Request, executionproto.OutputReceiver, executionproto.OutboundCallFunc) (executionproto.Result, error)
}

type ExecutionIdentityAPI interface {
	ExecutionOutboundIdentity(instance, integrationID string) (accountID, executionID, leaseToken string, err error)
}

// ExecutionRestoreVMMAPI is the dedicated pre-dispatch capability. It is
// separate from ExecuteExecution so a node cannot receive caller source until
// it has returned a fresh execution-only VM.
type ExecutionRestoreVMMAPI interface {
	WakeExecution(context.Context, fcvm.ExecutionWakeRequest) (*fcvm.Instance, error)
}

// AppTaskVMMAPI is the one-shot deployment command capability. It remains
// optional so an older compute node fails closed before receiving a command.
type AppTaskVMMAPI interface {
	ExecuteAppTask(context.Context, string, apptaskproto.Request) (apptaskproto.Result, error)
}

// AppTaskOutputVMMAPI adds bounded live output without widening the unary
// capability required by mixed-version nodes and lightweight test fakes.
type AppTaskOutputVMMAPI interface {
	ExecuteAppTaskWithOutput(context.Context, string, apptaskproto.Request, apptaskproto.OutputReceiver) (apptaskproto.Result, error)
}

// AppTaskInteractiveVMMAPI runs an interactive app-task session (ADR-1037)
// whose input and output belong to one attached client.
type AppTaskInteractiveVMMAPI interface {
	ExecuteInteractiveAppTask(context.Context, string, apptaskproto.Request, <-chan apptaskproto.InputEvent, apptaskproto.OutputReceiver) (apptaskproto.Result, error)
}

// JobInteractiveVMMAPI runs ADR-1330's attached session against a live
// interactive job guest without tearing the VM down.
type JobInteractiveVMMAPI interface {
	ExecuteInteractiveJob(context.Context, string, apptaskproto.Request, <-chan apptaskproto.InputEvent, apptaskproto.OutputReceiver) (apptaskproto.Result, error)
}

// AppTaskRestoreVMMAPI is deliberately command-free. A successful return is
// the scheduler's proof that a fresh app-task-only guest exists.
type AppTaskRestoreVMMAPI interface {
	WakeAppTask(context.Context, fcvm.AppTaskWakeRequest) (*fcvm.Instance, error)
}

// extensionHookVMM is the optional host→guest lifecycle notification seam.
// Keeping it out of VmmdAPI lets mixed-version vmmd nodes and lightweight
// test doubles continue serving all existing RPCs.
type extensionHookVMM interface {
	TriggerExtensionHook(context.Context, string, string, map[string]string) error
}

// flowCounter is the compute-side conntrack seam. Keeping it local to the
// gRPC package avoids widening VmmdAPI (and every test fake) while allowing
// production to inject flowcount.Reader and tests to inject a tiny fake.
type flowCounter interface {
	Warm(context.Context, []state.Instance) error
	Open(context.Context, string) (int64, error)
}

// flowSnapshotter is the optional detail surface implemented by
// flowcount.Reader. Keeping it separate from flowCounter lets older test
// doubles and alternate readers continue to provide only OpenConns.
type flowSnapshotter interface {
	Snapshot(context.Context, string) ([]flowcount.FlowSummary, error)
}

// Server implements vmmdpb.VmmdServer.
type Server struct {
	// borrowed is elastic builder slots' vmmd half (ADR-20261118154632);
	// nil runs no borrowed builders. See WithBorrowedBuilders.
	borrowed *BorrowedBuilders

	parkStore     state.OperatorParkStore
	parkNodeID    string
	restartStore  state.OperatorRestartStore
	restartNodeID string
	vmmdpb.UnimplementedVmmdServer

	// appTaskAttach pairs interactive app tasks with their attached client
	// (ADR-1037). The zero value is ready to use.
	appTaskAttach appTaskAttachRegistry
	// resolvedEgressRefusals rate-limits the refused DNS grant log
	// (ADR-373). The zero value is ready to use.
	resolvedEgressRefusals refusalLog
	// hostCPU is the host CPU busy window Stats reports (ADR 20261030100950).
	// The zero value is ready to use.
	hostCPU hostCPUSampler
	// executions counts the code runs a stopping vmmd waits for.
	executions executionDrain
	// sandboxRuns tracks the calls of each sandbox session VM RunSandbox
	// keeps (ADR-20261027090013 §5), keyed by instance. The zero value is
	// ready to use.
	sandboxRuns sync.Map
	// sandboxDetached holds the persistent session VMs whose stream ended
	// without a close or a pause, by instance, until a reattach takes one
	// over or its grace ends (ADR-20261122132055 §7).
	sandboxDetached sync.Map
	// sandboxActivityOwners names, by instance, the session VM whose
	// activity tracker entry it is (a *sandboxActivityOwner); an instance
	// name is the sandbox's, so a resumed session reuses it.
	// sandboxActivityMu makes a claim and its Begin, or an owner check and
	// its Forget, one step: an old VM's cleanup never forgets the entry of a
	// newer VM that is still starting.
	sandboxActivityOwners sync.Map
	sandboxActivityMu     sync.Mutex
	// sandboxDetachMu guards sandboxStopping against a detach in flight: a
	// stopping vmmd keeps no VM for a reattach (ADR-20261122132055 §7).
	sandboxDetachMu sync.Mutex
	sandboxStopping bool
	// sandboxAdopt: see WithSandboxAdoption.
	sandboxAdopt bool
	// sandboxReattachGrace is how long a detached VM waits; zero is
	// api.SandboxReattachGraceSec. Tests shorten it.
	sandboxReattachGrace time.Duration
	// sandboxUsageEvery is how often RunSandbox reports a session's usage;
	// zero is api.SandboxUsageReportSec. Tests shorten it.
	sandboxUsageEvery time.Duration
	// sandboxStorage keeps persisted sandbox workspaces (ADR-20261027090013
	// step 7); nil persists none. See WithSandboxWorkspaces.
	sandboxStorage storage.StorageBackend
	// sandboxVolumes keeps persistent sessions' workspace volumes
	// (ADR-20261122132055 §4); nil refuses sessions with one.
	sandboxVolumes *fcvm.SandboxVolumes
	// namedBackupEvery is WithSandboxVolumeBackupEvery's.
	namedBackupEvery time.Duration
	// namedVolumeReads counts the VMs reading each materialised named
	// volume version (ADR-20261209094558 §2.4).
	namedVolumeReads materialised
	// volumeWrite holds a token while uploaded files are written into a
	// volume: one at a time on a node.
	volumeWrite chan struct{}
	// captureCopies holds a token per CopySandboxCapture that runs.
	captureCopies        chan struct{}
	executionFileStorage storage.StorageBackend

	vmm VmmdAPI
	ops *wire.OpsMetrics
	// agentRunsEnabled gates RunAgent (ADR-20261027090010 §1: off by default).
	agentRunsEnabled bool
	// sandboxFreezeReclaim squeezes and compresses an idle sandbox session
	// on its freeze (ADR-20261205174347 §5: off by default).
	sandboxFreezeReclaim bool
	// compressing is set while a frozen session gets an extra compression
	// pass: one at a time on a node, so sessions taken over together after a
	// restart do not take the control plane's CPU (amendment 7).
	compressing atomic.Bool
	// sandboxReclaimWatermarkPct gates that reclaim on the tenant slice's
	// charged memory reaching this share of sandboxReclaimCeilingBytes
	// (ADR-20261205174347 amendment 3); 0 reclaims on every freeze.
	sandboxReclaimWatermarkPct int
	// sandboxFreezeDropCaches drops a session guest's page cache before
	// that squeeze (ADR-20261205174347 amendment 5: off by default).
	sandboxFreezeDropCaches    bool
	sandboxReclaimCeilingBytes int64
	fcVer                      string
	log                        *slog.Logger
	// baseReadiness answers Ping's base generation report (ADR-20261022184531).
	baseReadiness *CachedBaseGenerationReadiness
	// diverged (ADR-740) lists instances that were served a developer live
	// patch; their snapshot captures are refused. nil disables the guard.
	diverged *DivergedInstances
	// adoptionReportOn and adoptionReport serve AdoptionReport (vmmd
	// restart adoption ADR §3); see WithAdoptionReport.
	adoptionReportOn bool
	adoptionReport   *AdoptionReport
	// events (issue #517 / PR-C / ADR-064) is the wake-timeline
	// fan-out. vmmd is the corroborating-observation source for
	// wake.boot_observed at the gRPC server boundary and
	// the canonical emit site for wake.readiness_200 (the first
	// 2xx probe). nil opts out (pre-PR-C fixtures).
	events *events.Platform
	// cpuCache holds the per-instance rate + accumulator used by
	// Stats() to populate cpu_pct and cpu_seconds on the wire
	// (issue #279, PR-B). The cache is fed by a small sample loop
	// in cmd/vmmd; nil-safe so unit tests that don't care about
	// CPU can pass nil to NewWithCPU.
	cpuCache *cpustats.Cache
	// sandboxDeadGuestKill ends the VM process of a session whose guest
	// stopped answering (sandboxGuestMissed); off, vmmd only logs it.
	sandboxDeadGuestKill bool
	// sandboxStatsEvery is the session stats sampling interval;
	// api.SandboxStatsSampleSec when zero. Tests shorten it.
	sandboxStatsEvery time.Duration
	// netCache holds the per-instance byte counter cache used by
	// Stats() to populate net_tx_bytes on the wire (ADR-046,
	// step 7). The cache is fed by cmd/vmmd/network_poller.go
	// on a 250 ms tick; nil-safe so tests that don't care about
	// egress can pass nil to NewWithCPUAndNet. Wire unit is
	// interface bytes (includes Ethernet framing) — the same
	// kernel counter the per-plan tc tbf qdisc reads.
	netCache *netstats.Cache
	// activity (PR-B, issue #462) holds the per-instance
	// in-flight ForwardHTTP request counter used by Stats()
	// to populate inflight_requests and last_request_at on
	// the wire. The cache is fed by ForwardHTTP's Begin/End
	// defer pair (forward.go) and consumed here in
	// buildInstanceStatsRow. nil-safe so unit tests that
	// don't assert inflight can pass nil to the lower
	// constructors; production cmd/vmmd uses
	// NewWithCPUAndNetAndActivity.
	activity *activity.ActivityTracker
	// inflightTraces holds each in-flight HTTP forward's traceparent for
	// InflightRequestTrace (ADR-1138).
	inflightTraces inflightTraces
	// invokeHooks skips per-request invoke events for instances whose guest
	// has no extension endpoint (ADR-20261025150000) while
	// invokeHookBackoffOn is set (vmmd invoke_hook_backoff, default off).
	invokeHooks         invokeHookBackoff
	invokeHookBackoffOn bool
	// edgeHeaderSecrets opens sealed edge-rule request headers
	// (ADR-20261110210000 slice 3i); nil refuses forwards that name one.
	edgeHeaderSecrets EdgeHeaderSecretOpener
	// consumerTickets issues fetch-mode consumer credential tickets
	// (ADR-20261206150000 §5); nil refuses forwards that need one.
	consumerTickets *ConsumerCredentialTickets
	// bridgeStreamHeadroom is vmmd's bridge_stream_headroom switch
	// (ADR-20261026120000); every stream bridge manager takes it.
	bridgeStreamHeadroom bool
	// streamBridgeGOMAXPROCS and streamBridgeGOGC are vmmd's
	// stream_bridge_gomaxprocs and stream_bridge_gogc; 0 keeps Go's default.
	streamBridgeGOMAXPROCS, streamBridgeGOGC int
	// identitySigner mints execution-only assertions for the scheduler's
	// outbound relay. Tokens are sent only over the vmmd↔schedd stream.
	identitySigner *workloadidentity.Signer
	// flowCounter samples conntrack on the compute host. Stats includes the
	// resulting count in the existing persistent capacity telemetry stream so
	// schedd's reaper does not query a remote node or misclassify a live flow.
	flowCounter flowCounter
	// migrations (Tier A5 / ADR-066) tracks in-flight
	// Phase 1 → Phase 5 leases. The dying vmmd mints a
	// lease at PrepareLiveMigration; the new owner vmmd
	// validates it at AdoptMigratedInstance; the dying
	// vmmd clears it on AcknowledgeMigration /
	// CancelLiveMigration. nil-safe — handlers treat a
	// nil tracker as "not wired" and return a typed
	// codes.Unavailable, except for the idempotent
	// Phase 4 / 5 ack paths which succeed.
	migrations *migrationTracker
	// migrationStore is the durable instance-row view used by the
	// destination Adopt handler and by lease expiry reconciliation.
	// The source tracker is intentionally still authoritative for
	// Ack/Cancel: after a successful commit the database row no
	// longer has state='migrating', but the source still owns the
	// paused VM until Ack destroys it.
	migrationStore state.Store
	// migrationLeases is the optional durable source-side lease record. The
	// in-memory tracker remains the hot cache for paused-VM handles; this store
	// survives vmmd restarts and supplies those handles to Ack/Cancel/expiry.
	migrationLeases         state.MigrationLeaseStore
	migrationAdmissions     state.MigrationAdmissionStore
	migrationAdmissionAfter string // owned by LeaseExpiryLoop
	migrationSources        state.MigrationSourceStore
	migrationSourceAfter    string // owned by LeaseExpiryLoop
	// dedicatedEgressCheck confirms a session's dedicated egress address is
	// its account's on this node (ADR-20261220090000 §5); nil refuses
	// every dedicated session.
	dedicatedEgressCheck func(ctx context.Context, accountID string, ip netip.Addr) error
	// nodeID is this vmmd's registered compute-node identity. Lease
	// expiry uses it to distinguish a source VM that still belongs
	// here from a row already committed to a peer; without that
	// distinction it could either strand a paused source or resume
	// a VM after ownership moved away.
	nodeID string
	// qualificationNodeID is the durable local compute identity used by the
	// attempt-aware qualification RPCs. A legacy single-box vmmd can use its
	// seeded default-local row without enabling multi-node migration paths.
	qualificationNodeID           string
	managedPostgresDrainAuthority state.ManagedPostgresDrainAuthority
	// streamBridges owns the reusable v2 bridge process and H2C transport for
	// each live instance. It is lazy so tests and legacy/v1 traffic pay no
	// startup cost until the optimized path is actually used.
	streamBridges *streamBridgeManager
	// forwardSessions lets instance teardown end the instance's open
	// WebSocket and private TCP forward streams (H9-129).
	forwardSessions forwardSessions
	// databases runs database VMs on database nodes (ADR-1027). nil keeps
	// the database RPCs UNIMPLEMENTED.
	databases DatabaseRuntime
	// databasePeers carries standbys' replication streams between
	// database nodes (database_replication.go).
	databasePeers databasePeers
}

// New wires the server. ops may be nil (noop metrics), log may be nil
// (slog default).
func New(vmm VmmdAPI, ops *wire.OpsMetrics, fcVer string, log *slog.Logger) *Server {
	return NewWithCPUAndNet(vmm, ops, fcVer, log, nil, nil)
}

// NewWithCPU is New plus an explicit CPU cache handle. Pass nil for
// the cache to keep the legacy behaviour (cpu_pct / cpu_seconds
// always absent on the wire); production cmd/vmmd passes
// cpustats.NewWithDefaults(). Net cache stays nil — callers that
// need it use NewWithCPUAndNet directly.
func NewWithCPU(vmm VmmdAPI, ops *wire.OpsMetrics, fcVer string, log *slog.Logger, cpu *cpustats.Cache) *Server {
	return NewWithCPUAndNet(vmm, ops, fcVer, log, cpu, nil)
}

// NewWithCPUAndNet wires both caches. ADR-046 (step 7) — net
// must be passed by cmd/vmmd's wiring (netstats.NewWithDefaults()
// from cmd/vmmd/main.go); nil is the safe default for unit tests
// that don't assert egress bytes.
func NewWithCPUAndNet(vmm VmmdAPI, ops *wire.OpsMetrics, fcVer string, log *slog.Logger, cpu *cpustats.Cache, net *netstats.Cache) *Server {
	return NewWithCPUAndNetAndActivity(vmm, ops, fcVer, log, cpu, net, nil)
}

// NewWithCPUAndNetAndActivity (PR-B, issue #462) wires all
// three caches. act must be passed by cmd/vmmd's wiring
// (activity.NewWithDefaults()); nil is the safe default for
// unit tests that don't assert inflight — Stats leaves
// InflightRequests at the zero default and LastRequestAt
// nil when act is nil, which matches the pre-PR-B wire
// shape and the schedd poller's additive-merge assumption.
//
// TODO (follow-up): collapse New/NewWithCPU/NewWithCPUAndNet/
// NewWithCPUAndNetAndActivity into a single Options-struct
// constructor. Tracked but not worth the call-site churn in
// PR-B.
func NewWithCPUAndNetAndActivity(vmm VmmdAPI, ops *wire.OpsMetrics, fcVer string, log *slog.Logger, cpu *cpustats.Cache, net *netstats.Cache, act *activity.ActivityTracker) *Server {
	if log == nil {
		log = slog.Default()
	}
	if ops == nil {
		// Use a fresh registry with a no-op prefix; observe still records but
		// never exported. Tests that don't assert metrics use this path.
		ops = wire.NewOpsMetrics("vmmd_test")
	}
	s := &Server{vmm: vmm, ops: ops, fcVer: fcVer, log: log, cpuCache: cpu, netCache: net, activity: act, migrations: newMigrationTracker(), streamBridges: newStreamBridgeManager(log),
		captureCopies: make(chan struct{}, api.SandboxCaptureCopiesMax)}
	if j, ok := vmm.(instanceBridgeJournal); ok {
		s.streamBridges.journal = j
	}
	return s
}

// WithEvents (issue #517 / PR-C / ADR-064) wires the wake-timeline
// fan-out (pkg/events.Platform) on the gRPC server. vmmd is the
// corroborating-observation source for wake.boot_observed
// at the gRPC server boundary and the canonical emit site for
// wake.readiness_200 (the first 2xx probe). Returns the receiver
// to match the fluent setter pattern; nil opts out (pre-PR-C
// fixtures).
func (s *Server) WithEvents(p *events.Platform) *Server {
	s.events = p
	return s
}

// WithMigrationStore wires the durable instance-row view required by
// cross-node migration adoption and lease-expiry cleanup. It is optional so
// legacy/unit-test server fixtures can continue to exercise token tracking
// without a database.
func (s *Server) WithMigrationStore(store state.Store) *Server {
	if s != nil {
		s.migrationStore = store
		s.migrationAdmissions, _ = store.(state.MigrationAdmissionStore)
		s.migrationSources, _ = store.(state.MigrationSourceStore)
		s.migrationLeases = nil
		if leases, ok := store.(state.MigrationLeaseStore); ok {
			s.migrationLeases = leases
		}
	}
	return s
}

// WithNodeID wires the local compute-node identity used by migration
// lease-expiry reconciliation. It is optional for legacy single-box and
// unit-test fixtures that do not have a compute_nodes row.
// WithDivergedInstances shares the ADR-740 live-patch registry with the
// runtime-config receiver so snapshot captures can refuse patched instances.
func (s *Server) WithDivergedInstances(diverged *DivergedInstances) *Server {
	if s != nil {
		s.diverged = diverged
	}
	return s
}

func (s *Server) WithNodeID(nodeID string) *Server {
	if s != nil {
		s.nodeID = strings.TrimSpace(nodeID)
	}
	return s
}

// WithQualificationNodeID binds private qualification RPCs to the local
// compute row, including the seeded default-local row in single-box mode.
func (s *Server) WithQualificationNodeID(nodeID string) *Server {
	if s != nil {
		s.qualificationNodeID = strings.TrimSpace(nodeID)
	}
	return s
}

// WithExecutionIdentitySigner enables the host-only Runs outbound identity
// minting path. A nil signer leaves broker RPCs unavailable.
func (s *Server) WithExecutionIdentitySigner(signer *workloadidentity.Signer) *Server {
	if s != nil {
		s.identitySigner = signer
	}
	return s
}

// MigrationLeaser exposes the server's migration lease authority through the
// common lease interface. Durable storage is preferred when configured so
// callers retain lease state across vmmd restarts; the hot tracker remains the
// compatibility fallback for in-memory/unit-test fixtures.
func (s *Server) MigrationLeaser() leaser.Leaser[any] {
	if s == nil {
		return nil
	}
	if s.migrationLeases != nil {
		return NewPGMigrationLeaser(s.migrationLeases, nil)
	}
	if s.migrations == nil {
		return nil
	}
	return NewMigrationLeaser(s.migrations)
}

// WithBridgeStreamHeadroom turns on the ADR-20261026120000 bridge
// settings for the bridges this server starts from now on.
func (s *Server) WithBridgeStreamHeadroom(on bool) *Server {
	if s != nil {
		s.bridgeStreamHeadroom = on
		if s.streamBridges != nil {
			s.streamBridges.headroom.Store(on)
		}
	}
	return s
}

// WithStreamBridgeGoRuntime sets GOMAXPROCS and GOGC for the stream bridges
// this server starts from now on; 0 keeps Go's default for that setting.
func (s *Server) WithStreamBridgeGoRuntime(gomaxprocs, gogc int) *Server {
	if s != nil {
		s.streamBridgeGOMAXPROCS, s.streamBridgeGOGC = gomaxprocs, gogc
		if s.streamBridges != nil {
			s.streamBridges.setGoRuntime(gomaxprocs, gogc)
		}
	}
	return s
}

// newBridgeManager builds a stream bridge manager carrying this server's
// bridge settings.
func (s *Server) newBridgeManager() *streamBridgeManager {
	m := newStreamBridgeManager(s.log)
	m.headroom.Store(s.bridgeStreamHeadroom)
	m.setGoRuntime(s.streamBridgeGOMAXPROCS, s.streamBridgeGOGC)
	return m
}

// WithInvokeHookBackoff turns on the ADR-20261025150000 backoff: an instance
// whose guest answered that no extension endpoint is listening gets no
// per-request invoke events for extension.InvokeUnavailableBackoff.
func (s *Server) WithInvokeHookBackoff(on bool) *Server {
	if s != nil {
		s.invokeHookBackoffOn = on
	}
	return s
}

// WithFlowCounter wires the compute-side conntrack reader used by Stats.
// Keeping this fluent and optional preserves non-Linux/unit-test behavior.
func (s *Server) WithFlowCounter(counter flowCounter) *Server {
	if s != nil {
		s.flowCounter = counter
	}
	return s
}

// emitBootObserved (issue #517 / PR-C / ADR-064) is the
// vmmd-side wake.boot_observed event. Schedd is the canonical
// source (the engine emits the row at the Phase 3 entry); vmmd's
// observation is corroborating evidence that the boot RPC
// actually entered the FC bring-up path on this vmmd instance.
// The wake_id is recovered from the wire envelope (PR-A), which
// schedd stamped on the bootCtx before dialing vmmd. nil events
// opts out (pre-PR-C fixtures).
func (s *Server) emitBootObserved(ctx context.Context, instanceID, method string) {
	if s.events == nil {
		return
	}
	var wakeID, appID string
	if fields, ok := wire.FromContext(ctx); ok {
		wakeID = fields.WakeID
		appID = fields.AppID
	}
	observedAt := time.Now().UTC()
	s.events.EmitAsync(ctx, events.BootObserved{
		EmitAt:     observedAt,
		WakeID:     wakeID,
		AppID:      appID,
		InstanceID: instanceID,
		NodeID:     s.nodeID,
		Method:     method,
		ObservedAt: observedAt,
	})
}

// ForgetCPU drops the cache baseline for an instance. Called from
// the Destroy path so the cache does not grow unbounded across the
// vmmd process lifetime. Safe on a nil receiver / nil cache.
func (s *Server) ForgetCPU(instance string) {
	if s == nil || s.cpuCache == nil {
		return
	}
	s.cpuCache.Forget(instance)
}

// ForgetNet drops the netstats cache baseline for an instance.
// ADR-046 (step 7): parallel to ForgetCPU. Called from the Destroy
// path so the cache map does not grow unbounded across the vmmd
// process lifetime. Safe on a nil receiver / nil cache.
func (s *Server) ForgetNet(instance string) {
	if s == nil || s.netCache == nil {
		return
	}
	s.netCache.Forget(instance)
}

// ForgetActivity drops the activity tracker entry for an
// instance. PR-B (issue #462): parallel to ForgetCPU/ForgetNet.
// Called from the Destroy path so the activity map does not
// grow unbounded across the vmmd process lifetime. A leaked
// Begin-without-End on a destroyed instance is recovered here,
// not on the End call (which is the last-resort cleanup
// documented in pkg/fcvm/activity/doc.go).
func (s *Server) ForgetActivity(instance string) {
	if s == nil || s.activity == nil {
		return
	}
	s.streamBridges.takeActivityHold(instance)
	s.activity.Forget(instance)
}

// incWakeFailure (issue #1059 / ADR-127) bumps the vmmd
// wake-failure counter on the gRPC parse-failure paths only.
// Manager.Wake already increments the counter at every internal
// failure site (see pkg/fcvm/manager.go hook sites: netns_fail,
// cgroup_fail, restore-fallback, cold-boot terminal); the gRPC
// side only adds increments for envelope-validation failures
// that never reach Manager. This avoids double-counting on the
// Manager-failure path (the wire surface would otherwise emit
// for every internal hook site's reason, fragmenting the series
// across (gRPC, Manager) origins).
//
// box is hardcoded to "local" per ADR §3.4 — single-control-plane
// placeholder, replaced by compute_nodes.id in the Tier A
// multi-host rollout.
//
// reason is the closed-vocabulary reason string from
// pkg/wire/metrics.go's wakeFailureReasons set; the call sites
// pass hardcoded literals per the ADR §3 "call site hardcodes
// the literal" rule, never a bare-string derived from the
// wrapped error.
//
// The app value passed to WakeFailure is the empty string here:
// the gRPC proto (CreateFromSnapshotRequest / CreateColdBootRequest)
// does NOT carry an app_id at the wire level — only an AppSpec
// (the runtime shape: base_key, layer_key, vcpu_count, mem_size_mib).
// The app identifier lives on the WakeRequest the schedd-side
// derives from the gRPC envelope; that's where the per-app
// WakeFailure increment lands (pkg/fcvm/manager.go — the 6
// wake-failure hook sites threaded with req.AppID in commit 4
// of the platform-observability mega-PR). The gRPC parse-failure
// path therefore collapses to labelAppUnknown ("") via the
// appLabelSet admission, which is observable distinctly from a
// real app slug that hit the admission cap (otherAppLabel).
func (s *Server) incWakeFailure(_ context.Context, reason string) {
	if s == nil || s.ops == nil {
		return
	}
	s.ops.WakeFailure("", "", reason).Inc()
}

func newWakeSpan(ctx context.Context, operation string, req fcvm.WakeRequest) (context.Context, oteltrace.Span) {
	attrs := []attribute.KeyValue{
		attribute.String("operation", operation),
		attribute.String("app_id", req.AppID),
		attribute.String("instance_id", req.Instance),
		attribute.String("deployment_id", req.DeploymentID),
		attribute.String("runtime", req.Runtime),
	}
	if fields, ok := wire.FromContext(ctx); ok && fields.WakeID != "" {
		attrs = append(attrs, attribute.String("wake_id", fields.WakeID))
	}
	return pkgtrace.StartSpan(ctx, "vmmd.wake", attrs...)
}

func finishWakeSpan(span oteltrace.Span, err error) {
	if err != nil {
		span.SetAttributes(attribute.String("outcome", "error"))
		span.RecordError(err)
	} else {
		span.SetAttributes(attribute.String("outcome", "ok"))
	}
	span.End()
}

// Register binds s to a gRPC server.
func (s *Server) Register(g *grpc.Server) {
	vmmdpb.RegisterVmmdServer(g, s)
}

// Close releases reusable bridge processes and their unix-socket transports.
// vmmd calls this during graceful shutdown; keeping it explicit also makes
// the child lifecycle testable without relying on parent-death signals.
func (s *Server) Close(ctx context.Context) error {
	if s == nil || s.streamBridges == nil {
		return nil
	}
	return s.streamBridges.close(ctx)
}

// CreateFromSnapshot wires the snapshot-restore path. Falls back to cold
// boot inside Manager.Wake — the response's `method` reports what
// actually happened. ADR-005 is enforced one layer down.
func (s *Server) CreateFromSnapshot(ctx context.Context, req *vmmdpb.CreateFromSnapshotRequest) (*vmmdpb.WakeResponse, error) {
	const op = "CreateFromSnapshot"
	ctx = withIncomingCorrelation(ctx)
	start := time.Now()
	wr, err := toWakeRequest(ctx, req)
	if err != nil {
		s.ops.Observe(op, time.Since(start), err)
		// Issue #1059 / ADR-127: emit the wake-failure counter on
		// the parse-failure path ONLY (the Manager.Wake path
		// below already increments via its hook sites — adding
		// a second increment here would double-count). The
		// parse-failure path is the wired call from schedd that
		// fails envelope validation before vmmd ever sees the
		// instance; reason="snapshot_restore_err" is the ADR §3
		// hardcoded literal for the gRPC surface because the
		// envelope shape mirrors the snapshot-restore request
		// (the cold-boot endpoint is a sibling).
		s.incWakeFailure(ctx, "snapshot_restore_err")
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	wr.NodeID = s.nodeID
	wakeCtx, wakeSpan := newWakeSpan(ctx, "restore", wr)
	// issue #517 / PR-C / ADR-064 — emit wake.boot_observed at
	// the gRPC server boundary. Schedd is the canonical emit site;
	// this vmmd-side event is a corroborating observation that
	// the boot RPC actually entered the FC bring-up path. Both
	// rows share the wake_id from the wire envelope (PR-A) so
	// the customer-facing timeline endpoint can join them.
	s.emitBootObserved(wakeCtx, req.GetInstance(), "restore")
	inst, err := s.wakeWithBridgePrewarm(wakeCtx, wr, req.GetApp().GetAppProtocol())
	finishWakeSpan(wakeSpan, err)
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		return nil, wakeStatus(err)
	}
	if inst.Method == fcvm.WakeColdBoot && inst.RestoreError != "" {
		s.log.Warn("vmmd: restore fell back to cold boot", "instance", req.GetInstance(), "err", inst.RestoreError)
	}
	return wakeResponseFromInstance(req.GetInstance(), wr, inst, vmmdpb.WakeMethod_WAKE_RESTORE), nil
}

// wakeWithBridgePrewarm starts the persistent stream bridge as soon as the
// instance netns exists. Firecracker restore, the resume hook, and readiness
// continue in parallel, so the first customer request does not pay the bridge
// process/socket startup. Both rollback switches retain the previous path.
func (s *Server) wakeWithBridgePrewarm(ctx context.Context, wr fcvm.WakeRequest, appProtocol string) (*fcvm.Instance, error) {
	fastVMM, ok := s.vmm.(wakeNetworkReadyVMM)
	if !ok || currentStreamBridgeVersion() != "v2" || !persistentStreamBridgeEnabled() {
		return s.vmm.Wake(ctx, wr)
	}
	if s.streamBridges == nil {
		s.streamBridges = s.newBridgeManager()
	}
	inst, err := fastVMM.WakeWithNetworkReady(ctx, wr, func(ready fcvm.WakeNetworkReady) {
		s.prewarmStreamBridge(withPublicTarget(ctx, ready.PublicTarget), &vmmdpb.ForwardHTTPRequestInit{
			Instance:    ready.Instance,
			Port:        uint32(wr.Port),
			AppProtocol: appProtocol,
		}, ready)
	})
	if err != nil {
		s.forgetForwarding(ctx, wr.Instance)
	}
	return inst, err
}

// CreateColdBoot primes an instance for the deploy-pipeline first-boot
// path (no snapshot).
func (s *Server) CreateColdBoot(ctx context.Context, req *vmmdpb.CreateColdBootRequest) (*vmmdpb.WakeResponse, error) {
	const op = "CreateColdBoot"
	ctx = withIncomingCorrelation(ctx)
	start := time.Now()
	if req.GetBuild().GetBorrowed() && !s.borrowed.Supported() {
		// builderd asks only after Ping said yes; the flag or the slice may
		// have gone since. Refuse rather than run it in faas-cp-build.slice,
		// whose 5 GiB fence a second builder can overrun (ADR-20261118154632).
		err := status.Error(codes.FailedPrecondition, "this vmmd runs no borrowed builders: builder_elastic_slots is off or faas-borrowed.slice is missing")
		s.ops.Observe(op, time.Since(start), err)
		return nil, err
	}
	wr, err := toColdBootRequest(ctx, req)
	if err != nil {
		s.ops.Observe(op, time.Since(start), err)
		// Issue #1059 / ADR-127: parse-failure path on the
		// cold-boot endpoint. Hardcoded reason="mem_backend_err"
		// per ADR §3 — the cold-boot envelope carries the
		// mem-file locator so a parse failure is functionally
		// "I couldn't read the mem backend descriptor" even
		// though today the only backend_type is "File". When
		// hugetlbfs lands (Issue future), this counter
		// already exists for the new failure mode without
		// requiring a label-value migration.
		s.incWakeFailure(ctx, "mem_backend_err")
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	wr.NodeID = s.nodeID
	wakeCtx, wakeSpan := newWakeSpan(ctx, "cold_boot", wr)
	// issue #517 / PR-C / ADR-064 — emit wake.boot_observed at
	// the gRPC server boundary. Same canonical-site pairing as
	// CreateFromSnapshot: schedd is the source of truth, vmmd's
	// observation is corroborating evidence.
	s.emitBootObserved(wakeCtx, req.GetInstance(), "cold_boot")
	inst, err := s.vmm.Wake(wakeCtx, wr)
	finishWakeSpan(wakeSpan, err)
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		s.log.Error("vmmd: cold boot failed", "instance", req.GetInstance(), "err", err.Error())
		return nil, wakeStatus(err)
	}
	return wakeResponseFromInstance(req.GetInstance(), wr, inst, vmmdpb.WakeMethod_WAKE_COLD_BOOT), nil
}

// JobColdBoot starts a job-task VM through the optional Manager job surface.
func (s *Server) JobColdBoot(ctx context.Context, req *vmmdpb.JobColdBootRequest) (*vmmdpb.JobColdBootResponse, error) {
	return s.jobColdBoot(ctx, req, false)
}

func (s *Server) JobColdBootHeld(ctx context.Context, req *vmmdpb.JobColdBootRequest) (*vmmdpb.JobColdBootResponse, error) {
	return s.jobColdBoot(ctx, req, true)
}

func (s *Server) jobColdBoot(ctx context.Context, req *vmmdpb.JobColdBootRequest, startHeld bool) (*vmmdpb.JobColdBootResponse, error) {
	op := "JobColdBoot"
	if startHeld {
		op = "JobColdBootHeld"
	}
	start := time.Now()
	jobVMM, ok := s.vmm.(JobVMMAPI)
	if !ok {
		err := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Job execution unavailable", "vmmd job execution is not configured")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	boot, err := jobBootRequestFromProto(req)
	if err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	boot.StartHeld = startHeld
	var interactiveVMM JobInteractiveVMMAPI
	var attach *pendingAppTaskAttach
	if boot.Interactive != nil {
		interactiveVMM, attach, err = s.registerInteractiveJob(req, startHeld)
		if err != nil {
			s.ops.Observe(op, time.Since(start), err)
			return nil, err
		}
	}
	var inst *fcvm.Instance
	if req.GetQualificationExecution() != nil {
		qualifier, supported := s.vmm.(environmentQualificationJobVMMAPI)
		if !supported {
			err = state.ErrConflict
		} else {
			ctx = withIncomingCorrelation(ctx)
			var frame state.EnvironmentQualificationExecution
			frame, err = s.qualificationFrame(ctx, req.GetQualificationExecution())
			if err == nil {
				inst, err = qualifier.BootEnvironmentQualificationJob(ctx, frame, boot)
			}
		}
	} else {
		inst, err = jobVMM.BootJob(ctx, boot)
	}
	s.ops.Observe(op, time.Since(start), err)
	var problem *api.Problem
	if err != nil {
		s.log.Error("vmmd: job cold boot failed", "instance", req.GetInstance(),
			"run", req.GetRunId(), "task", req.GetTaskIndex(), "err", err.Error())
		problem = toProblem(err)
	} else {
		problem = jobBootContractProblem(inst, startHeld)
	}
	if problem != nil {
		if attach != nil {
			s.appTaskAttach.unregister(req.GetInstance(), attach)
		}
		return nil, grpcerr.ToStatus(problem)
	}
	if attach != nil {
		go s.serveInteractiveJob(context.WithoutCancel(ctx), interactiveVMM, req.GetInstance(), attach, boot.Interactive, boot.TaskTimeoutSec)
	}
	return &vmmdpb.JobColdBootResponse{
		Instance:     inst.Lease.Instance,
		NodeId:       boot.NodeID,
		Netns:        inst.Lease.Netns,
		HostIp:       inst.Lease.HostIP.String(),
		GuestUid:     int32(inst.Lease.UID),
		StartHeld:    startHeld,
		Interactive:  attach != nil,
		ImageProcess: boot.ImageProcess,
	}, nil
}

// jobBootContractProblem rejects a booted job instance that lacks what schedd
// needs to publish it.
func jobBootContractProblem(inst *fcvm.Instance, startHeld bool) *api.Problem {
	switch {
	case inst == nil:
		return api.NewProblem(int(codes.Internal), api.CodeInternal,
			"Job boot failed", "vmmd returned an empty instance")
	case inst.Lease.Netns == "" || !inst.Lease.HostIP.Is4() || inst.Lease.UID <= 0 ||
		int64(int32(inst.Lease.UID)) != int64(inst.Lease.UID):
		return api.NewProblem(int(codes.Internal), api.CodeInternal,
			"Job boot failed", "vmmd returned an incomplete runtime identity")
	case inst.JobStartGateEnabled != startHeld:
		return api.NewProblem(int(codes.Internal), api.CodeInternal,
			"Job boot failed", "vmmd did not honor the requested held-start contract")
	}
	return nil
}

// registerInteractiveJob checks that this vmmd can serve ADR-1330's session
// and registers the instance's rendezvous before the VM boots. Errors are
// gRPC statuses: a duplicate registration is AlreadyExists, which a Problem's
// validation code would flatten to InvalidArgument.
func (s *Server) registerInteractiveJob(req *vmmdpb.JobColdBootRequest, startHeld bool) (JobInteractiveVMMAPI, *pendingAppTaskAttach, error) {
	jobVMM, ok := s.vmm.(JobInteractiveVMMAPI)
	if !ok {
		return nil, nil, grpcerr.ToStatus(api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Interactive jobs unavailable", "vmmd interactive job sessions are not configured"))
	}
	if startHeld || req.GetQualificationExecution() != nil {
		return nil, nil, grpcerr.ToStatus(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid interactive job", "an interactive job cannot be start-held or a qualification attempt"))
	}
	entry, err := s.appTaskAttach.register(req.GetInstance(), req.GetInteractive().GetAttachTokenSha256())
	if err != nil {
		code := codes.InvalidArgument
		if errors.Is(err, errAppTaskAttachDuplicate) {
			code = codes.AlreadyExists
		}
		return nil, nil, status.Error(code, err.Error())
	}
	return jobVMM, entry, nil
}

func (s *Server) ReleaseJobStart(ctx context.Context, req *vmmdpb.ReleaseJobStartRequest) (*vmmdpb.ReleaseJobStartResponse, error) {
	if req == nil || req.GetInstance() == "" {
		return nil, grpcerr.ToStatus(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid job start release", "instance is required"))
	}
	releaser, ok := s.vmm.(JobStartVMMAPI)
	if !ok {
		return nil, grpcerr.ToStatus(api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Held job start unavailable", "vmmd job start gate is not configured"))
	}
	if err := releaser.ReleaseJobStart(ctx, req.GetInstance()); err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return &vmmdpb.ReleaseJobStartResponse{Instance: req.GetInstance(), Released: true}, nil
}

// ExecuteExecution sends one validated payload to an already restored
// disposable VM. Manager owns the final teardown, including netns, cgroup,
// lease, and live-map cleanup, before this handler returns.
func (s *Server) ExecuteExecution(ctx context.Context, req *vmmdpb.ExecuteExecutionRequest) (*vmmdpb.ExecuteExecutionResponse, error) {
	defer s.executions.begin()()
	s.executions.settled(req.GetInstance())
	const op = "ExecuteExecution"
	start := time.Now()
	executionVMM, ok := s.vmm.(ExecutionVMMAPI)
	if !ok {
		err := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Execution unavailable", "vmmd execution is not configured")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	wireReq, err := executionRequestFromProto(req)
	if err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	if wireReq.UsesFileTransport() {
		return nil, status.Error(codes.InvalidArgument, "stored files require ExecuteExecutionFiles or the broker stream")
	}
	result, err := executionVMM.ExecuteExecution(ctx, req.GetInstance(), wireReq)
	if err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(executionProblem(err))
	}
	if err := result.Validate(wireReq.MaxOutput); err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(api.NewProblem(int(codes.Internal), api.CodeInternal,
			"Execution protocol failed", "vmmd received an invalid terminal result"))
	}
	s.ops.Observe(op, time.Since(start), nil)
	return executionResponseFromResult(wireReq.ExecutionID, result), nil
}

// RestoreExecution creates one fresh execution VM, networkless unless the
// request names hosts it may reach (ADR-20261224160000). The request is
// payload-free; source and input are delivered only by ExecuteExecution after
// this handler returns successfully.
func (s *Server) RestoreExecution(ctx context.Context, req *vmmdpb.RestoreExecutionRequest) (*vmmdpb.RestoreExecutionResponse, error) {
	restored, refused := s.executions.admit(ctx)
	if refused != nil {
		return nil, refused
	}
	defer restored()
	const op = "RestoreExecution"
	start := time.Now()
	executionVMM, ok := s.vmm.(ExecutionRestoreVMMAPI)
	if !ok {
		err := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Execution unavailable", "vmmd execution restore is not configured")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	wakeReq, err := executionWakeRequestFromProto(req)
	if err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	inst, err := executionVMM.WakeExecution(ctx, wakeReq)
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		// This envelope is payload-free. Keep the operator's preparation cause
		// before schedd turns it into the bounded public restore_failed result.
		s.log.Warn("vmmd: execution restore failed", "instance", wakeReq.Instance, "err", err)
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	if inst == nil {
		err := api.NewProblem(int(codes.Internal), api.CodeInternal,
			"Execution restore failed", "vmmd returned an empty instance")
		return nil, grpcerr.ToStatus(err)
	}
	s.executions.ready(inst.Lease.Instance)
	return &vmmdpb.RestoreExecutionResponse{
		Instance:        inst.Lease.Instance,
		LeaseUid:        int32(inst.Lease.UID),
		Method:          wakeMethodFrom(inst.Method),
		RequestedMethod: wakeMethodFrom(fcvm.PlanWake(wakeReq.Snapshot, s.fcVer)),
		EgressApplied:   len(wakeReq.EgressAllow) > 0 && inst.Net.SandboxWeb,
	}, nil
}

// WaitJobExit waits for the guest supervisor's terminal job receipt. The
// scheduler's context carries the task-specific deadline; the fallback keeps
// direct callers from accidentally creating an unbounded wait.
func (s *Server) WaitJobExit(ctx context.Context, req *vmmdpb.WaitJobExitRequest) (*vmmdpb.JobExitResponse, error) {
	const op = "WaitJobExit"
	start := time.Now()
	jobVMM, ok := s.vmm.(JobVMMAPI)
	if !ok {
		err := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Job execution unavailable", "vmmd job execution is not configured")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	if req.GetInstance() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid job exit request", "instance is required")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	deadline := fcvm.JobDestroyWaitDefault
	if until, ok := ctx.Deadline(); ok {
		deadline = time.Until(until)
		if deadline <= 0 {
			err := api.NewProblem(int(codes.DeadlineExceeded), api.CodeInternal,
				"Job exit wait timed out", "job exit deadline elapsed")
			s.ops.Observe(op, time.Since(start), err)
			return nil, grpcerr.ToStatus(err)
		}
	}
	payload, err := jobVMM.WaitJobExit(ctx, req.GetInstance(), deadline)
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return &vmmdpb.JobExitResponse{
		ExitCode:           payload.ExitCode,
		ErrorClass:         payload.ErrorClass,
		Signal:             payload.Signal,
		FinishedAtUnixNano: payload.FinishedAtUnixNano,
		LeaseToken:         payload.LeaseToken,
		OutputManifestJson: string(payload.OutputManifest),
	}, nil
}

// PauseAndSnapshot parks an instance, writing its full snapshot. Destroy
// happens inside Manager.Park.
//
// #96 / ADR-025 axis 2: mem + vmstate are both routed through the
// configured StorageBackend. vmmd allocates staging tmps internally
// (SnapshotSpec.StageMemPath), the mem blob is published at the
// canonical StorageKey, and the vmstate blob is published at the
// canonical VMStateStorageKey when one is supplied. Either vmstate
// locator (legacy VMStatePath or new VMStateStorageKey) is acceptable
// to keep default-local single-box behaviour bit-for-bit: the engine
// (pkg/sched/engine.go) sends the empty key for default-local so the
// legacy host-path branch is taken. The two locators are NOT mutually
// exclusive — a remote caller may populate both and the storage key
// is authoritative; VmstatePath is logged-only metadata when the
// storage key is non-empty.
func (s *Server) PauseAndSnapshot(ctx context.Context, req *vmmdpb.PauseAndSnapshotRequest) (*vmmdpb.SnapshotResponse, error) {
	const op = "PauseAndSnapshot"
	start := time.Now()
	// Mem storage_key stays required (F-1 contract, #96 slice 3). Vmstate
	// is acceptable via either vmstate_storage_key (new, ADR-025 axis 2
	// slice 4) or vmstate_path (legacy host path, single-box default).
	// Neither vmstate field set together is rejected so an operator who
	// forgets both gets a clear error naming both field names.
	if req.GetStorageKey() == "" || (req.GetVmstateStorageKey() == "" && req.GetVmstatePath() == "") {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing paths",
			"storage_key is required; at least one of vmstate_storage_key or vmstate_path must be set").
			WithDocs(wire.DocsBaseURL + "/vmmd#pause")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	if err := s.snapshotKeysOwned(req.GetInstance(), req.GetStorageKey(), req.GetVmstateStorageKey()); err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, err
	}
	if s.diverged.Has(req.GetInstance()) {
		// The caller expects the VM to be gone after PauseAndSnapshot; destroy
		// it instead of capturing a snapshot of patched, non-artifact source.
		err := s.destroyDiverged(ctx, req.GetInstance())
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	spec := fcvm.SnapshotSpec{
		VMStatePath:       req.GetVmstatePath(),
		StorageKey:        req.GetStorageKey(),
		VMStateStorageKey: req.GetVmstateStorageKey(),
		BeforeCheckpoint:  req.GetBeforeCheckpoint(),
	}
	var sealedKey []byte
	if captureID := req.GetSealCaptureId(); captureID != "" {
		store, sealed, problem := s.sealParkCapture(captureID, req)
		if problem != nil {
			s.ops.Observe(op, time.Since(start), problem)
			return nil, grpcerr.ToStatus(problem)
		}
		spec.Storage, sealedKey = store, sealed
	}
	info, err := s.vmm.Park(ctx, req.GetInstance(), spec)
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		s.log.Error("vmmd: snapshot failed", "instance", req.GetInstance(), "err", err.Error())
		return nil, grpcerr.ToStatus(storageSafeProblem(err))
	}
	s.forgetForwarding(ctx, req.GetInstance())
	return &vmmdpb.SnapshotResponse{
		MemBytes:                  info.MemBytes,
		VmstateBytes:              info.VMStateBytes,
		StoredBytes:               info.StoredBytes,
		BeforeCheckpointCompleted: req.GetBeforeCheckpoint(),
		SealedKey:                 sealedKey,
		Capture:                   info.Capture.ToProto(),
	}, nil
}

// sealParkCapture (ADR-20261110210000 slice 3d-3) returns the encrypting
// storage for a sealed park capture. The capture id must be the token of the
// mem storage key, because restore opens the key by that id, and both halves
// must go through the storage backend: a host-path vmstate would land in
// plaintext.
func (s *Server) sealParkCapture(captureID string, req *vmmdpb.PauseAndSnapshotRequest) (storage.StorageBackend, []byte, *api.Problem) {
	refuse := func(detail string) *api.Problem {
		return api.NewProblem(int(codes.FailedPrecondition), api.CodeValidation,
			"Cannot seal snapshot", detail).WithDocs(wire.DocsBaseURL + "/vmmd#pause")
	}
	token, ok := state.SnapshotCaptureToken(req.GetStorageKey())
	if !ok || token != captureID {
		return nil, nil, refuse("seal_capture_id must be the capture token of storage_key")
	}
	if req.GetVmstateStorageKey() == "" || req.GetVmstatePath() != "" {
		return nil, nil, refuse("a sealed snapshot needs vmstate_storage_key and no vmstate_path")
	}
	store, sealed, err := s.sealCaptureStorage(captureID)
	if err != nil {
		return nil, nil, refuse(err.Error())
	}
	return store, sealed, nil
}

// WarmSnapshot (issue #470 / PR #470-FU-A) is the warm-tier twin
// of PauseAndSnapshot. The handler validates the wire instance
// id + both storage keys (warm captures always publish through
// the configured StorageBackend — there is no legacy host-path
// fallback for the warm tier). Manager.WarmSnapshot does the
// pause + /snapshot/create + storage publish + VM resume in
// one atomic sequence; the engine's captureWarmSnapshotLocked
// (pkg/sched/engine.go) is the only entry point. On failure the
// error bubbles up as Internal — the engine's failure path
// fires m.Destroy + transitions the instance to STOPPED with
// reason "warm_snapshot_failed" (see ADR-055).
//
// The handler is a thin pass-through to Manager.WarmSnapshot.
// All side effects (CID/lease tracking, ring buffer, audit) live
// one layer down on the Manager.
func (s *Server) WarmSnapshot(ctx context.Context, req *vmmdpb.WarmSnapshotRequest) (*vmmdpb.SnapshotResponse, error) {
	const op = "WarmSnapshot"
	start := time.Now()
	if req.GetInstance() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing instance",
			"instance is required on WarmSnapshot").
			WithDocs(wire.DocsBaseURL + "/vmmd#warm-snapshot")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	if req.GetStorageKey() == "" || req.GetVmstateStorageKey() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing storage keys",
			"storage_key and vmstate_storage_key are required on WarmSnapshot (warm captures are storage-backend-only)").
			WithDocs(wire.DocsBaseURL + "/vmmd#warm-snapshot")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	if err := s.snapshotKeysOwned(req.GetInstance(), req.GetStorageKey(), req.GetVmstateStorageKey()); err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, err
	}
	if s.diverged.Has(req.GetInstance()) {
		// Refuse before pausing. The scheduler's warm-capture failure path
		// destroys the VM, and the next wake restores the unpatched artifact.
		err := devSourceDivergedProblem(req.GetInstance())
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	spec := fcvm.SnapshotSpec{
		StorageKey:        req.GetStorageKey(),
		VMStateStorageKey: req.GetVmstateStorageKey(),
	}
	var sealedKey []byte
	if captureID := req.GetSealCaptureId(); captureID != "" {
		store, sealed, err := s.sealCaptureStorage(captureID)
		if err != nil {
			s.ops.Observe(op, time.Since(start), err)
			return nil, grpcerr.ToStatus(api.NewProblem(int(codes.FailedPrecondition), api.CodeValidation,
				"Cannot seal crash capture", err.Error()).WithDocs(wire.DocsBaseURL + "/vmmd#warm-snapshot"))
		}
		spec.Storage, sealedKey = store, sealed
	}
	info, err := s.vmm.WarmSnapshot(ctx, req.GetInstance(), spec)
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		s.log.Error("vmmd: warm snapshot failed", "instance", req.GetInstance(), "err", err.Error())
		return nil, grpcerr.ToStatus(storageSafeProblem(err))
	}
	return &vmmdpb.SnapshotResponse{
		MemBytes:     info.MemBytes,
		VmstateBytes: info.VMStateBytes,
		StoredBytes:  info.StoredBytes,
		SealedKey:    sealedKey,
		Capture:      info.Capture.ToProto(),
	}, nil
}

// captureSealer is the optional ADR-733 capability of the VMM: a backend
// that publishes a crash capture only as encrypted twins.
type captureSealer interface {
	SealCaptureStorage(captureID string) (storage.StorageBackend, []byte, error)
}

func (s *Server) sealCaptureStorage(captureID string) (storage.StorageBackend, []byte, error) {
	sealer, ok := s.vmm.(captureSealer)
	if !ok {
		return nil, nil, errors.New("this vmmd cannot encrypt crash captures")
	}
	return sealer.SealCaptureStorage(captureID)
}

// ResumeWarmInstance resumes a paused warm-pool VM in place. The scheduler
// owns the durable state transition and admission-ledger promotion; vmmd only
// resumes Firecracker and restores its liveness bookkeeping.
func (s *Server) ResumeWarmInstance(ctx context.Context, req *vmmdpb.ResumeWarmInstanceRequest) (*vmmdpb.ResumeWarmInstanceResponse, error) {
	const op = "ResumeWarmInstance"
	start := time.Now()
	if req.GetInstance() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing instance", "instance is required on ResumeWarmInstance")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	resumer, ok := s.vmm.(interface {
		ResumeVM(context.Context, string) error
	})
	if !ok {
		err := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Warm-pool resume unavailable", "vmmd does not expose in-place resume")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	if req.GetImageHealthcheckRequired() {
		if p := s.imageHealthcheckContractProblem(req.GetInstance()); p != nil {
			return nil, grpcerr.ToStatus(p)
		}
	}
	err := resumer.ResumeVM(ctx, req.GetInstance())
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return &vmmdpb.ResumeWarmInstanceResponse{Instance: req.GetInstance(), ImageHealthcheckVerified: req.GetImageHealthcheckRequired(), SupportsImageHealthcheckMonitoring: true}, nil
}

// imageHealthcheckContractProblem refuses a resume that asks for a fresh
// image healthcheck of an instance whose stored boot contract does not
// require one. A caller cannot upgrade an older instance by setting a flag.
func (s *Server) imageHealthcheckContractProblem(instance string) *api.Problem {
	reader, ok := s.vmm.(interface {
		ImageHealthcheckRequiredFor(string) bool
	})
	if !ok {
		return api.NewProblem(409, api.CodeValidation, "Image healthcheck contract unavailable", "vmmd cannot verify the stored instance contract")
	}
	if !reader.ImageHealthcheckRequiredFor(instance) {
		return api.NewProblem(409, api.CodeValidation, "Image healthcheck contract missing", "the instance was not created with required image healthcheck readiness")
	}
	return nil
}

// WaitBuilderReady exposes the vmmd-owned serial handoff to builderd. The
// handler stays optional at the Manager/VMM seam so older test doubles can
// continue serving the rest of the vmmd API while the warm path rolls out.
func (s *Server) WaitBuilderReady(ctx context.Context, req *vmmdpb.WaitBuilderReadyRequest) (*vmmdpb.WaitBuilderReadyResponse, error) {
	const op = "WaitBuilderReady"
	start := time.Now()
	if req.GetInstance() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing instance", "instance is required on WaitBuilderReady")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	waiter, ok := s.vmm.(interface {
		WaitBuilderReady(context.Context, string, time.Duration) (bool, int32, error)
	})
	if !ok {
		err := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Builder warm handoff unavailable", "vmmd does not expose builder readiness")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	deadline := time.Duration(0)
	if until, ok := ctx.Deadline(); ok {
		deadline = time.Until(until)
	}
	ready, exitCode, err := waiter.WaitBuilderReady(ctx, req.GetInstance(), deadline)
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return &vmmdpb.WaitBuilderReadyResponse{
		Instance: req.GetInstance(),
		Ready:    ready,
		ExitCode: exitCode,
	}, nil
}

// DeleteWarmSnapshot removes the storage objects owned by one builder warm
// slot. The backing store remains behind vmmd so this operation works for both
// local and remote StorageBackend implementations.
func (s *Server) DeleteWarmSnapshot(ctx context.Context, req *vmmdpb.DeleteWarmSnapshotRequest) (*vmmdpb.DeleteWarmSnapshotResponse, error) {
	const op = "DeleteWarmSnapshot"
	start := time.Now()
	if req.GetStorageKey() == "" || req.GetVmstateStorageKey() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing storage keys", "storage_key and vmstate_storage_key are required on DeleteWarmSnapshot")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	deleter, ok := s.vmm.(interface {
		DeleteWarmSnapshot(context.Context, string, string) error
	})
	if !ok {
		err := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Builder warm cleanup unavailable", "vmmd does not expose warm snapshot cleanup")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	err := deleter.DeleteWarmSnapshot(ctx, req.GetStorageKey(), req.GetVmstateStorageKey())
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return &vmmdpb.DeleteWarmSnapshotResponse{Deleted: true}, nil
}

// RetireNativeRuntimeSnapshotObject removes one object of a native runtime
// capture on imaged's behalf (ADR 20261022184951 amendment 1). imaged owns
// the collection decision; vmmd, the tree's only writer, does the removal.
func (s *Server) RetireNativeRuntimeSnapshotObject(ctx context.Context, req *vmmdpb.RetireNativeRuntimeSnapshotObjectRequest) (*vmmdpb.RetireNativeRuntimeSnapshotObjectResponse, error) {
	const op = "RetireNativeRuntimeSnapshotObject"
	start := time.Now()
	retirer, ok := s.vmm.(interface {
		RetireNativeRuntimeSnapshotObject(context.Context, string) error
	})
	if !ok {
		err := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Native runtime snapshot retirement unavailable", "vmmd does not expose native runtime snapshot retirement")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	err := retirer.RetireNativeRuntimeSnapshotObject(ctx, req.GetStorageKey())
	s.ops.Observe(op, time.Since(start), err)
	switch {
	case err == nil:
		return &vmmdpb.RetireNativeRuntimeSnapshotObjectResponse{}, nil
	case errors.Is(err, storage.ErrInvalidKey):
		return nil, grpcerr.ToStatus(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Not a native runtime snapshot object", err.Error()))
	case errors.Is(err, fcvm.ErrNativeRuntimeSnapshotRootUnset):
		// To imaged this vmmd is one without the RPC: keep the row, retry.
		return nil, grpcerr.ToStatus(api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Native runtime snapshot root unavailable", err.Error()))
	default:
		return nil, grpcerr.ToStatus(toProblem(err))
	}
}

// FrameworkReady is the vmmd-side receipt of the guest-init "framework
// ready" vsock DGRAM (port 1027, msg=4) signal (issue #470, PR
// #470-FU-B). The handler:
//
//  1. Validates the wire instance id is non-empty.
//  2. Calls Manager.MarkInstanceFrameworkReady which stamps the
//     per-instance `framework_ready_at` clock on the live Instance
//     and observes the vmmd_guest_framework_warmup_seconds histogram.
//  3. Returns NotFound when the instance is unknown (the DGRAM
//     listener in cmd/vmmd may have stale packets in flight for an
//     instance that was already destroyed via a parallel wake-park
//     cycle — surfaces the situation observably instead of silently
//     dropping it).
//
// The handler is idempotent: re-stamping on every subsequent signal
// is the intended behavior (the engine's captureWarmSnapshot
// explicitly resets the column to NULL at the start of each
// warm-capture cycle so a stale stamp can't leak across cycles).
// Back-pressure is intentionally absent — DGRAM is fire-and-forget
// by analogy with the stateless-advisory port 1025 path; a missed
// DGRAM means the engine's warm-capture wait times out and falls
// through to init-tier (correctness-preserving).
func (s *Server) FrameworkReady(ctx context.Context, req *vmmdpb.FrameworkReadyRequest) (*vmmdpb.FrameworkReadyResponse, error) {
	const op = "FrameworkReady"
	start := time.Now()
	if req.GetInstance() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing instance",
			"instance is required on FrameworkReady").
			WithDocs(wire.DocsBaseURL + "/vmmd#framework_ready")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	stamped, appID, runtime, err := s.vmm.MarkInstanceFrameworkReady(ctx, req.GetInstance(), req.GetWarmupMs())
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	if !stamped {
		err := api.NewProblem(int(codes.NotFound), api.CodeNotFound,
			"Instance not live",
			"framework_ready receipt for an instance that is not live on this vmmd").
			WithDocs(wire.DocsBaseURL + "/vmmd#framework_ready")
		return nil, grpcerr.ToStatus(err)
	}
	// Issue #470 / PR C / ADR-074: observe the wall-clock guest-init
	// duration. The warmup ms surfaced by guest-init is the authoritative
	// in-guest timer (boot clock from VM start to framework_ready send);
	// the server-side elapsed is the additional round-trip from DGRAM recv
	// to stamp commit. We observe warmup_ms because it's the
	// operator-facing measurement ("how long did my app take to reach
	// ready"). Bucket set is spec §6.3 verbatim. s.ops is the canonical
	// OpsMetrics handle; nil-safe via the accessor.
	if s.ops != nil {
		s.ops.GuestInitDuration(appID, runtime).Observe(float64(req.GetWarmupMs()) / 1000.0)
	}
	// Surface appID + runtime into the structured log so the
	// Prometheus exemplar downstream picks them up. We don't
	// currently ship them on the wire (the response is empty by
	// design — the engine reads the SQL column directly) but the
	// log line is the audit trail for "which vmmd saw which signal
	// for which app".
	s.log.Info("framework_ready stamped",
		"instance", req.GetInstance(),
		"app_id", appID,
		"runtime", runtime,
		"warmup_ms", req.GetWarmupMs())
	return &vmmdpb.FrameworkReadyResponse{}, nil
}

// Destroy tears down an instance. Idempotent for unknown instances. The
// optional ExportDir (passed via CreateColdBoot.BuildSpec and remembered by
// vmmd) triggers a build-aware teardown: vmmd waits for the in-VM build to
// exit, captures the exit code, and copies /build/out/* + build-done.json
// into ExportDir before releasing the chroot. The response carries the exit
// code on the wire so builderd can classify (FailureUserError / OOM / Timeout).
//
// The CPU cache baseline is dropped on every successful destroy (and on
// not-found, which is idempotent) so the cache does not grow
// unbounded across the vmmd process lifetime. issue #279.
func (s *Server) Destroy(ctx context.Context, req *vmmdpb.DestroyRequest) (*vmmdpb.DestroyResponse, error) {
	const op = "Destroy"
	ctx = withIncomingCorrelation(ctx)
	start := time.Now()
	exportDir := s.exportDirFor(req.GetInstance())
	var code int
	var err error
	if req.GetRehearsalColdPreparationId() != "" && req.GetRehearsalWorkerFaultId() != "" {
		return nil, status.Error(codes.InvalidArgument, "one rehearsal retirement authority is required")
	}
	if prep := req.GetRehearsalColdPreparationId(); prep != "" {
		owner, ok := s.vmm.(interface {
			RetireRehearsalCold(context.Context, string, string) error
		})
		if !ok {
			err = status.Error(codes.Unimplemented, "cold-start rehearsal retirement unavailable")
			s.ops.Observe(op, time.Since(start), err)
			return nil, err
		}
		err = owner.RetireRehearsalCold(ctx, req.GetInstance(), prep)
	} else if fault := req.GetRehearsalWorkerFaultId(); fault != "" {
		terminator, ok := s.vmm.(interface {
			TerminateRehearsalWorker(context.Context, string, string) error
		})
		if !ok {
			err = status.Error(codes.Unimplemented, "rehearsal worker termination unavailable")
			s.ops.Observe(op, time.Since(start), err)
			return nil, err
		}
		err = terminator.TerminateRehearsalWorker(ctx, req.GetInstance(), fault)
	} else {
		code, err = s.vmm.DestroyWithExport(ctx, req.GetInstance(), exportDir)
	}
	if err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	s.executions.settled(req.GetInstance())
	s.forgetForwarding(ctx, req.GetInstance())
	s.ForgetCPU(req.GetInstance())
	s.ForgetNet(req.GetInstance())
	s.ForgetActivity(req.GetInstance())
	s.diverged.Forget(req.GetInstance())
	s.ops.Observe(op, time.Since(start), nil)
	return &vmmdpb.DestroyResponse{
		Instance: req.GetInstance(), ExitCode: int32(code),
		RehearsalWorkerFaultId: req.GetRehearsalWorkerFaultId(), RehearsalColdPreparationId: req.GetRehearsalColdPreparationId(),
		PreemptedForTenants: s.borrowed.TakePreempted(req.GetInstance()),
	}, nil
}

// StopInstance (M-2 / ADR-138 §Decision 1) is the graceful
// signal-then-grace-then-SIGKILL stop sequence. Distinct from
// Destroy (a hard SIGKILL). Engine.StopInstance (commit 6)
// dispatches per Instance.ExecutionMode: worker/job → StopInstance
// with the manifest's StopSignal + StopGracePeriod; request/service
// → existing snapshotAndPark/Destroy path.
//
// signal is the POSIX signal number to send (0 = use manifest
// StopSignal, defaulting to SIGTERM). graceSeconds is the upper
// bound on clean-shutdown wait (0 = immediate SIGKILL, the legacy
// Destroy shape). The response carries the captured exit code and
// killSignalSent=true iff the grace window expired and vmmd had to
// escalate. The CPU cache baseline is dropped on every successful
// stop (and on not-found, idempotent) so the cache does not grow
// unbounded — same shape as Destroy.
func (s *Server) StopInstance(ctx context.Context, req *vmmdpb.StopInstanceRequest) (*vmmdpb.StopInstanceResponse, error) {
	const op = "StopInstance"
	start := time.Now()
	killSignalSent, exitCode, err := s.vmm.SignalAndKill(ctx, req.GetInstance(), req.GetSignal(), req.GetGracePeriodS())
	if err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	s.forgetForwarding(ctx, req.GetInstance())
	s.ForgetCPU(req.GetInstance())
	s.ForgetNet(req.GetInstance())
	s.ForgetActivity(req.GetInstance())
	s.ops.Observe(op, time.Since(start), nil)
	return &vmmdpb.StopInstanceResponse{
		Instance:       req.GetInstance(),
		ExitCode:       exitCode,
		KillSignalSent: killSignalSent,
	}, nil
}

// exportDirFor asks the Manager whether the instance was registered as a
// builder VM at cold-boot. App VMs return "" (so the gRPC Destroy stays
// backwards-compatible — same teardown behaviour as before M6).
func (s *Server) exportDirFor(instance string) string {
	if getter, ok := s.vmm.(interface {
		ExportDirFor(string) string
	}); ok {
		return getter.ExportDirFor(instance)
	}
	return ""
}

// Heartbeat answers the presence ping from schedd's heartbeat
// goroutine (issue #98 / ADR-028). The direction is reversed from
// the vmmd-pushes design because schedd is the admission authority
// and shouldn't trust inbound traffic from a box it may have already
// drained — the heartbeat lives on the schedd side and just proves
// "this vmmd is reachable over the overlay right now". Returning a
// non-Unavailable gRPC code is what schedd counts as liveness.
func (s *Server) Heartbeat(ctx context.Context, _ *vmmdpb.HeartbeatRequest) (*vmmdpb.HeartbeatResponse, error) {
	const op = "Heartbeat"
	start := time.Now()
	s.ops.Observe(op, time.Since(start), nil)
	return &vmmdpb.HeartbeatResponse{}, nil
}

// Stats returns Manager's view: live/leased counts and per-instance
// resident bytes sourced from cgroup memory.current.
//
// # CPU fields
//
// cpu_pct and cpu_seconds are populated from the cpustats cache
// (issue #279 / PR-B). The cache is fed by a 250 ms sample loop in
// cmd/vmmd that reads cgroupstats.Reader.Sample per instance; the
// Stats handler just looks up the cached rate. A nil cache (tests
// that don't wire the cache) returns the legacy behaviour:
// both fields absent on the wire.
//
// A baseline not yet established for an instance also leaves the
// fields absent — schedd stamps Unknown and the {app,node} rollup
// excludes the row, exactly as the cgroupstats docs require.
func (s *Server) Stats(ctx context.Context, _ *vmmdpb.StatsRequest) (*vmmdpb.StatsResponse, error) {
	const op = "Stats"
	start := time.Now()
	defer func() { s.ops.Observe(op, time.Since(start), nil) }()

	resp := &vmmdpb.StatsResponse{
		LiveCount:   int32(s.vmm.LiveCount()),
		LeasedCount: int32(s.vmm.LeasedCount()),
	}
	s.setCPUPressureReadings(resp, time.Now())

	// ADR-20261205174347 §4: charge is guest memory without host page cache.
	resident, charge, ok := leakcheck.TenantMemory()
	if !ok {
		// Non-Linux host (dev). Unset rather than zero — DistinctValue
		// semantics let dashboards distinguish "no data" from "0".
		resp.TotalResidentBytes = nil
		return resp, nil
	}

	var total int64
	flowTelemetry := s.flowTelemetry(ctx)
	openConns := flowTelemetry.openConns
	emitFlowSummarySpan(ctx, flowTelemetry.summaries)
	resp.Instances = make([]*vmmdpb.InstanceStats, 0, len(resident))
	for inst, b := range resident {
		total += b
		row := buildInstanceStatsRow(inst, b, s.cpuCache, s.netCache, s.activity, s.ops)
		if c, ok := charge[inst]; ok {
			row.ChargeBytes = wrapperspb.Int64(c)
		}
		s.addQuietPauseState(row)
		s.addFrozenState(row)
		s.addVMMStats(row, inst)
		row.OpenConns = openConns[inst]
		if _, measured := openConns[inst]; flowTelemetry.wired && !measured {
			// conntrack could not be read for this instance: tell schedd the
			// zero is not real rather than let it look idle.
			row.OpenConnsUnavailable = true
		}
		if inbound, ok := flowTelemetry.inboundConns[inst]; ok {
			row.OpenInboundConns = wrapperspb.Int64(inbound)
		}
		row.EgressCircuitEnforcement = s.egressCircuitEnforcement(inst)
		row.HttpAdmissionEnforcement = s.httpAdmissionEnforcement(inst)
		row.FlowSummaries = flowSummariesToProto(flowTelemetry.summaries[inst])
		resp.Instances = append(resp.Instances, row)
	}
	resp.TotalResidentBytes = wrapperspb.Int64(total)
	if InstanceBridgeUnitsEnabled() {
		if b, ok := instanceBridgeResidentBytes(); ok {
			resp.InstanceBridgeResidentBytes = wrapperspb.Int64(b)
		}
	}
	return resp, nil
}

// addVMMStats adds the figures the VMM keeps per instance: its disk usage,
// egress fan-out and internal egress bytes, each when the VMM reports it.
func (s *Server) addVMMStats(row *vmmdpb.InstanceStats, inst string) {
	if provider, ok := s.vmm.(interface {
		DiskUsage(string) (fcvm.DiskUsage, bool)
	}); ok {
		if usage, present := provider.DiskUsage(inst); present {
			row.DiskUsedBytes = wrapperspb.Int64(usage.UsedBytes)
			row.DiskCapacityBytes = wrapperspb.Int64(usage.CapacityBytes)
		}
	}
	if provider, ok := s.vmm.(interface {
		EgressFanout(string) (fcvm.EgressFanout, bool)
	}); ok {
		if fanout, present := provider.EgressFanout(inst); present {
			row.EgressNewDestinationsPerMin = wrapperspb.Int64(fanout.NewDestinationsPerMinute)
			row.EgressNewDestinationsLimitPerMin = fanout.Limit
			row.EgressFloodDropsPerMin = wrapperspb.Int64(fanout.FloodDropsPerMinute)
			row.EgressFloodDropsLimitPerMin = fanout.FloodLimit
		}
	}
	if provider, ok := s.vmm.(interface {
		InternalEgressBytes(string) (uint64, bool)
	}); ok {
		if internal, present := provider.InternalEgressBytes(inst); present {
			row.InternalTxBytes = wrapperspb.Int64(int64(min(internal, uint64(1<<62))))
		}
	}
}

// openConns performs one bulk conntrack walk for the current live set and
// attributes the result to instance IDs. Errors are fail-open: a missing
// conntrack binary or transient kernel read must not make Stats unavailable.
func (s *Server) openConns(ctx context.Context) map[string]int64 {
	return s.flowTelemetry(ctx).openConns
}

type flowTelemetrySnapshot struct {
	// wired reports that this vmmd has a conntrack reader and host IPs, so
	// an instance missing from openConns was not measured (the read or its
	// lookup failed, or it has no host IP yet) rather than idle.
	wired     bool
	openConns map[string]int64
	// inboundConns holds the flows a peer opened toward each instance. An
	// instance is absent when the reader cannot split directions or its
	// lookup failed, so Stats leaves open_inbound_conns unset.
	inboundConns map[string]int64
	summaries    map[string][]flowcount.FlowSummary
}

// flowTelemetry performs one conntrack warm and serves both the legacy
// OpenConns count and the optional bounded endpoint summaries from that same
// snapshot. A summary failure is isolated to detail; the existing connection
// count remains available.
func (s *Server) flowTelemetry(ctx context.Context) flowTelemetrySnapshot {
	if s == nil || s.flowCounter == nil {
		return flowTelemetrySnapshot{}
	}
	provider, ok := s.vmm.(interface{ SnapshotLiveHostIPs() map[string]string })
	if !ok {
		return flowTelemetrySnapshot{}
	}
	hosts := provider.SnapshotLiveHostIPs()
	if len(hosts) == 0 {
		return flowTelemetrySnapshot{wired: true, openConns: map[string]int64{}, inboundConns: map[string]int64{}, summaries: map[string][]flowcount.FlowSummary{}}
	}
	instances := make([]state.Instance, 0, len(hosts))
	for id, hostIP := range hosts {
		instances = append(instances, state.Instance{ID: id, HostIP: hostIP})
	}
	if err := s.flowCounter.Warm(ctx, instances); err != nil {
		if s.log != nil {
			s.log.Warn("vmmd: conntrack snapshot failed; open connections reported unavailable", "err", err)
		}
		return flowTelemetrySnapshot{wired: true}
	}
	counts := make(map[string]int64, len(hosts))
	for id := range hosts {
		value, err := s.flowCounter.Open(ctx, id)
		if err != nil {
			if s.log != nil {
				s.log.Warn("vmmd: conntrack instance lookup failed", "instance", id, "err", err)
			}
			continue
		}
		counts[id] = value
	}
	inbound := make(map[string]int64)
	if counter, ok := s.flowCounter.(flowcount.InboundCounter); ok {
		for id := range counts {
			value, err := counter.OpenInbound(ctx, id)
			if err != nil {
				if s.log != nil {
					s.log.Warn("vmmd: conntrack inbound lookup failed", "instance", id, "err", err)
				}
				continue
			}
			inbound[id] = value
		}
	}

	summaries := make(map[string][]flowcount.FlowSummary)
	if snapshotter, ok := s.flowCounter.(flowSnapshotter); ok {
		for id := range hosts {
			rows, err := snapshotter.Snapshot(ctx, id)
			if err != nil {
				if s.log != nil {
					s.log.Warn("vmmd: conntrack flow summary lookup failed", "instance", id, "err", err)
				}
				continue
			}
			if len(rows) > 0 {
				summaries[id] = rows
			}
		}
	}
	return flowTelemetrySnapshot{wired: true, openConns: counts, inboundConns: inbound, summaries: summaries}
}

// buildInstanceStatsRow assembles one wire row from the per-instance
// resident bytes plus the CPU + netstats cache lookups. Pulled out of
// the Stats handler so the per-row wire shape can be unit-tested on
// a non-Linux host (issue #279 / PR-B / ADR-046 — without this seam
// the schedd-side and downstream consumers cannot verify the byte
// counter actually reaches the wire).
//
// Wire semantics:
//
//   - ResidentBytes: always populated when leakcheck reports the
//     instance (the caller guarantees it).
//   - CpuPct / CpuSeconds / CpuThrottledSeconds: wrappers, absent
//     on baseline / cgroup regression — schedd stamps Unknown and
//     the {app,node} rollup excludes the row (cpustats regression
//     contract, ADR-039 §3.1).
//   - NetTxBytes (ADR-046, step 7): per-tick byte delta on root-side
//     vethHost.rx_bytes from vmmd's netstats cache. Same wrapper
//     semantics as cpu_pct (absent = baseline / veth recreation).
//     schedd sums across the 250 ms window into per-(instance,
//     minute) accumulator and exposes via pkg/scheddgrpc.
//     ListInstanceStats as a uint64 byte counter; meterd's
//     SampleAndRoll appends to usage_minutes.net_tx_bytes.
//
// The CPU `Lookup` and the netstats `Lookup` are O(1) under their
// own mutexes and never block on sysfs I/O — the sample loop in
// cmd/vmmd owns the disk reads. The per-row CPU collect duration is
// observed separately on `vmmd_stats_cpu_collect_seconds` so the
// hot path can be graphed in isolation from the rest of the Stats
// RPC.
func buildInstanceStatsRow(
	instance string,
	resident int64,
	cpuCache *cpustats.Cache,
	netCache *netstats.Cache,
	activityCache *activity.ActivityTracker,
	ops *wire.OpsMetrics,
) *vmmdpb.InstanceStats {
	row := &vmmdpb.InstanceStats{
		Instance:      instance,
		ResidentBytes: wrapperspb.Int64(resident),
	}
	if cpuCache != nil {
		cpuStart := time.Now()
		if reading, ok := cpuCache.Lookup(instance); ok && reading.Valid {
			row.CpuPct = wrapperspb.Double(reading.CPUPct)
			row.CpuSeconds = wrapperspb.Double(reading.CPUSeconds)
			// PR-D (issue #301, ADR-044): the
			// cumulative throttled-seconds reading.
			// Source: same Reading as cpu_seconds,
			// driven by the same regression contract
			// (absent on baseline / cgroup
			// recreation). The Prometheus rollup
			// lives in pkg/wire/topn_app.go
			// (topAppSet admission, cap=100) — the
			// wire shape stays per-instance and
			// the {account_id, app_id} cardinality
			// stays bounded.
			row.CpuThrottledSeconds = wrapperspb.Double(reading.ThrottledSeconds)
		}
		if h := ops.CPUStatsCollectDuration(); h != nil {
			h.Observe(time.Since(cpuStart).Seconds())
		}
	}
	if netCache != nil {
		if nReading, nok := netCache.Lookup(instance); nok && nReading.Valid {
			// Send cumulative counters. meterd samples far less often
			// than vmmd's network poller, so sending only the latest
			// 250 ms delta silently discarded almost all traffic.
			row.NetTxBytes = wrapperspb.Int64(int64(nReading.CumulativeBytes))
			row.NetRxBytes = wrapperspb.Int64(int64(nReading.IngressCumulativeBytes))
		}
	}
	// PR-B (issue #462): in-flight ForwardHTTP request
	// counter and last-observed moment. The wire field
	// InflightRequests is a bare int64 (no wrapper — see
	// api/proto/onebox/faas/vmmd/v1/vmmd.pb.go:1243);
	// zero is a valid "idle" reading the schedd poller
	// already handles. LastRequestAt is a pointer so nil
	// means "no request observed yet on this instance" —
	// the poller falls back to state.Instance.LastRequestAt
	// in that case (vmmd.pb.go:1245-1247).
	if activityCache != nil {
		if inflight, ok := activityCache.Inflight(instance); ok {
			row.InflightRequests = inflight
		}
		if lastAt, ok := activityCache.LastAt(instance); ok {
			row.LastRequestAt = timestamppb.New(lastAt)
		}
		if total, ok := activityCache.Total(instance); ok {
			// The activity tracker is the source of truth for the
			// topology-independent scale signal. Keep it optional so
			// older/non-production test constructors retain the
			// pre-tracker wire shape.
			row.RequestCountTotal = wrapperspb.Int64(int64(total))
		}
	}
	return row
}

// Ping is a wire-only liveness probe (issue #97 / ADR-025 axis 3,
// PR #114). Returns the vmmd process's Firecracker version + the
// server-side timestamp at the moment the handler ran. schedd's
// heartbeat loop calls this on every active compute_node every
// HeartbeatInterval (default 30s); a successful round-trip proves
// both gRPC socket reachability and that vmmd's goroutine
// scheduler is responsive enough to schedule this handler. Idempotent
// + side-effect free; no backing Manager call.
func (s *Server) Ping(ctx context.Context, _ *vmmdpb.PingRequest) (*vmmdpb.PingResponse, error) {
	const op = "Ping"
	start := time.Now()
	defer func() { s.ops.Observe(op, time.Since(start), nil) }()
	_, appVolumes := s.appVolumes()
	resp := &vmmdpb.PingResponse{
		SupportsAppVolumes:                 appVolumes,
		FcVersion:                          s.fcVer,
		ServerTime:                         timestamppb.Now(),
		SupportsSecretAliases:              true,
		SupportsImageHealthcheck:           true,
		SupportsImageHealthcheckMonitoring: true,
		SupportsBorrowedBuilders:           s.borrowed.Supported(),
		SupportsCacheExportStaging:         true,
	}
	// ADR-20261022184531: schedd's heartbeat marks a node that cannot adopt
	// its configured base generation degraded. The report is cached; Ping
	// never waits for shared storage.
	for _, base := range s.baseReadiness.Report(ctx) {
		resp.BaseGenerations = append(resp.BaseGenerations, &vmmdpb.BaseGenerationReadiness{
			BaseKey: base.BaseKey, Generation: base.Generation, Adoptable: base.Adoptable, Reason: base.Reason,
		})
	}
	return resp, nil
}

// UpdateEgressAllowlist (ADR-031 + ADR-033, tier-2 PR-B) walks the
// vmmd's live-instance map and applies the new per-app egress
// allowlist in-place via incremental nft patch (Manager.UpdateEgressAllowlist).
// Empty allowlist = clear the rule and let chain-policy default
// accept do its work. Idempotent on a redelivered identical
// allowlist (no-op). Schedd invokes this from the egress-drift
// subscriber on every pg_notify app_changed payload with
// kind="updated"; failures bubble up as Unavailable so schedd
// logs + retries on its next reconcile.
func (s *Server) UpdateEgressAllowlist(ctx context.Context, req *vmmdpb.UpdateEgressAllowlistRequest) (*vmmdpb.UpdateEgressAllowlistAck, error) {
	const op = "UpdateEgressAllowlist"
	start := time.Now()
	defer func() { s.ops.Observe(op, time.Since(start), nil) }()
	if req.GetAppId() == "" {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Missing app_id", "app_id is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#update-egress-allowlist")))
	}
	allowlist, err := toEgressAllowlist(req.GetEgressAllowlist())
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	if err := s.vmm.UpdateEgressAllowlist(ctx, req.GetAppId(), allowlist); err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	// ADR-361: the same revision carries the app's extra egress ports. The
	// presence flag keeps an older schedd, which never sends ports, from
	// clearing them during a rolling release.
	if req.GetEgressPortsSet() {
		updater, ok := s.vmm.(interface {
			UpdateEgressPorts(ctx context.Context, appID string, extra []uint16) error
		})
		if !ok {
			return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
				"Egress ports unavailable", "this vmmd cannot update egress ports on live instances").
				WithDocs(wire.DocsBaseURL + "/vmmd#update-egress-allowlist")))
		}
		if err := updater.UpdateEgressPorts(ctx, req.GetAppId(), egressPortsFromWire(req.GetEgressPorts())); err != nil {
			return nil, grpcerr.ToStatus(toProblem(err))
		}
	}
	return &vmmdpb.UpdateEgressAllowlistAck{}, nil
}

// UpdateAppCPULimit pushes the complete per-app CPU ceiling into vmmd's live
// Firecracker cgroups. The operation is intentionally separate from network
// policy: unlike guest memory/vCPU topology, the host cgroup quota is mutable
// while the guest continues serving traffic.
func (s *Server) UpdateAppCPULimit(ctx context.Context, req *vmmdpb.UpdateAppCPULimitRequest) (*vmmdpb.UpdateAppCPULimitAck, error) {
	const op = "UpdateAppCPULimit"
	start := time.Now()
	defer func() { s.ops.Observe(op, time.Since(start), nil) }()
	if req.GetAppId() == "" {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing app_id", "app_id is required").WithDocs(wire.DocsBaseURL + "/vmmd#update-app-cpu-limit")))
	}
	if !api.ValidAnyAppCPUCeilingMillicores(int(req.GetCpuMillicores())) {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid CPU limit", "cpu_millicores must be 250, 500, or a whole number of cores up to a plan's burst ceiling").WithDocs(wire.DocsBaseURL + "/vmmd#update-app-cpu-limit")))
	}
	if req.GetRevision() <= 0 {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid policy revision", "revision must be a positive integer").WithDocs(wire.DocsBaseURL + "/vmmd#update-app-cpu-limit")))
	}
	updater, ok := s.vmm.(interface {
		UpdateAppCPULimit(context.Context, string, int64, int) error
	})
	if !ok {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unimplemented), api.CodeCapacity,
			"Live CPU policy unavailable", "this vmmd does not support in-place app CPU policy")))
	}
	if err := updater.UpdateAppCPULimit(ctx, req.GetAppId(), req.GetRevision(), int(req.GetCpuMillicores())); err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return &vmmdpb.UpdateAppCPULimitAck{}, nil
}

func (s *Server) UpdatePrivateNetwork(ctx context.Context, req *vmmdpb.UpdatePrivateNetworkRequest) (*vmmdpb.UpdatePrivateNetworkAck, error) {
	const op = "UpdatePrivateNetwork"
	start := time.Now()
	defer func() { s.ops.Observe(op, time.Since(start), nil) }()
	if req.GetAppId() == "" {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Missing app_id", "app_id is required").WithDocs(wire.DocsBaseURL + "/vmmd#update-private-network")))
	}
	updater, ok := s.vmm.(interface {
		UpdatePrivateNetwork(context.Context, string, []netip.Prefix) error
	})
	if !ok {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unavailable), "private_network_unavailable", "Private network updates unavailable", "vmmd private-network live update is not wired")))
	}
	cidrs, err := toPrivateNetworkCIDRs(req.GetPrivateNetworkCidrs())
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	firewallRules, firewallErr := toPrivateNetworkFirewallRules(req.GetPrivateNetworkFirewallRules(), cidrs, req.GetPrivateNetworkAddress())
	if firewallErr != nil {
		return nil, grpcerr.ToStatus(toProblem(firewallErr))
	}
	if req.GetPrivateNetworkId() != "" || req.GetPrivateNetworkAddress() != "" {
		allowedCIDRs, policyErr := toPrivateNetworkCIDRs(req.GetPrivateNetworkAllowedCidrs())
		if policyErr != nil {
			return nil, grpcerr.ToStatus(toProblem(policyErr))
		}
		if len(firewallRules) > 0 {
			policyUpdater, ok := s.vmm.(interface {
				UpdatePrivateNetworkAttachmentWithFirewall(context.Context, string, string, netip.Addr, []netip.Prefix, []netip.Prefix, []api.PrivateNetworkFirewallRule) error
			})
			if !ok {
				return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unavailable), "private_network_unavailable", "Private network firewall updates unavailable", "vmmd private-network firewall live update is not wired")))
			}
			address, parseErr := netip.ParseAddr(req.GetPrivateNetworkAddress())
			if parseErr != nil || !address.Is4() {
				return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid private network address", "private_network_address must be an IPv4 address")))
			}
			if err := policyUpdater.UpdatePrivateNetworkAttachmentWithFirewall(ctx, req.GetAppId(), req.GetPrivateNetworkId(), address, cidrs, allowedCIDRs, firewallRules); err != nil {
				return nil, grpcerr.ToStatus(toProblem(err))
			}
			return &vmmdpb.UpdatePrivateNetworkAck{}, nil
		}
		if len(allowedCIDRs) > 0 {
			policyUpdater, ok := s.vmm.(interface {
				UpdatePrivateNetworkAttachmentWithPolicy(context.Context, string, string, netip.Addr, []netip.Prefix, []netip.Prefix) error
			})
			if !ok {
				return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unavailable), "private_network_unavailable", "Private network policy updates unavailable", "vmmd private-network policy live update is not wired")))
			}
			address, parseErr := netip.ParseAddr(req.GetPrivateNetworkAddress())
			if parseErr != nil || !address.Is4() {
				return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid private network address", "private_network_address must be an IPv4 address")))
			}
			if err := policyUpdater.UpdatePrivateNetworkAttachmentWithPolicy(ctx, req.GetAppId(), req.GetPrivateNetworkId(), address, cidrs, allowedCIDRs); err != nil {
				return nil, grpcerr.ToStatus(toProblem(err))
			}
			return &vmmdpb.UpdatePrivateNetworkAck{}, nil
		}
		attachmentUpdater, ok := s.vmm.(interface {
			UpdatePrivateNetworkAttachment(context.Context, string, string, netip.Addr, []netip.Prefix) error
		})
		if !ok {
			return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unavailable), "private_network_unavailable", "Private network attachment updates unavailable", "vmmd private-network attachment live update is not wired")))
		}
		address, parseErr := netip.ParseAddr(req.GetPrivateNetworkAddress())
		if parseErr != nil || !address.Is4() {
			return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid private network address", "private_network_address must be an IPv4 address")))
		}
		if err := attachmentUpdater.UpdatePrivateNetworkAttachment(ctx, req.GetAppId(), req.GetPrivateNetworkId(), address, cidrs); err != nil {
			return nil, grpcerr.ToStatus(toProblem(err))
		}
		return &vmmdpb.UpdatePrivateNetworkAck{}, nil
	}
	allowedCIDRs, policyErr := toPrivateNetworkCIDRs(req.GetPrivateNetworkAllowedCidrs())
	if policyErr != nil {
		return nil, grpcerr.ToStatus(toProblem(policyErr))
	}
	if len(firewallRules) > 0 {
		policyUpdater, ok := s.vmm.(interface {
			UpdatePrivateNetworkWithFirewall(context.Context, string, []netip.Prefix, []netip.Prefix, []api.PrivateNetworkFirewallRule) error
		})
		if !ok {
			return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unavailable), "private_network_unavailable", "Private network firewall updates unavailable", "vmmd private-network firewall live update is not wired")))
		}
		if err := policyUpdater.UpdatePrivateNetworkWithFirewall(ctx, req.GetAppId(), cidrs, allowedCIDRs, firewallRules); err != nil {
			return nil, grpcerr.ToStatus(toProblem(err))
		}
		return &vmmdpb.UpdatePrivateNetworkAck{}, nil
	}
	if len(allowedCIDRs) > 0 {
		policyUpdater, ok := s.vmm.(interface {
			UpdatePrivateNetworkWithPolicy(context.Context, string, []netip.Prefix, []netip.Prefix) error
		})
		if !ok {
			return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unavailable), "private_network_unavailable", "Private network policy updates unavailable", "vmmd private-network policy live update is not wired")))
		}
		if err := policyUpdater.UpdatePrivateNetworkWithPolicy(ctx, req.GetAppId(), cidrs, allowedCIDRs); err != nil {
			return nil, grpcerr.ToStatus(toProblem(err))
		}
		return &vmmdpb.UpdatePrivateNetworkAck{}, nil
	}
	if err := updater.UpdatePrivateNetwork(ctx, req.GetAppId(), cidrs); err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return &vmmdpb.UpdatePrivateNetworkAck{}, nil
}

// ReconcilePrivateNetworkFabric creates or refreshes the node-local bridge
// for a Gregale-owned network. It is separate from the app route update: a
// network can be prepared before its first workload is attached, and a bridge
// failure keeps the attachment fail-closed.
func (s *Server) ReconcilePrivateNetworkFabric(ctx context.Context, req *vmmdpb.ReconcilePrivateNetworkFabricRequest) (*vmmdpb.ReconcilePrivateNetworkFabricAck, error) {
	const op = "ReconcilePrivateNetworkFabric"
	start := time.Now()
	defer func() { s.ops.Observe(op, time.Since(start), nil) }()
	if req.GetAccountId() == "" || req.GetNetworkId() == "" {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Missing network identity", "account_id and network_id are required").WithDocs(wire.DocsBaseURL + "/vmmd#reconcile-private-network-fabric")))
	}
	prefix, err := api.ValidatePrivateNetworkCIDR(req.GetCidr())
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	if req.GetTransportPeersManaged() {
		fabricator, ok := s.vmm.(interface {
			ReconcilePrivateNetworkFabricWithPeers(context.Context, string, string, string, netip.Prefix, []netip.Addr) error
		})
		if !ok {
			return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unavailable), "private_network_transport_unavailable", "Private network transport unavailable", "vmmd private-network transport convergence is not wired")))
		}
		peers := make([]netip.Addr, 0, len(req.GetTransportPeerAddresses()))
		for _, raw := range req.GetTransportPeerAddresses() {
			peer, parseErr := netip.ParseAddr(strings.TrimSpace(raw))
			if parseErr != nil || !peer.Is4() {
				return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid transport peer", "transport_peer_addresses must contain IPv4 addresses")))
			}
			peers = append(peers, peer)
		}
		if err := fabricator.ReconcilePrivateNetworkFabricWithPeers(ctx, req.GetAccountId(), req.GetNetworkId(), req.GetRegion(), prefix, peers); err != nil {
			return nil, grpcerr.ToStatus(toProblem(err))
		}
		return s.privateNetworkFabricAck(ctx, req, peers, true)
	}
	fabricator, ok := s.vmm.(interface {
		ReconcilePrivateNetworkFabric(context.Context, string, string, string, netip.Prefix) error
	})
	if !ok {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unavailable), "private_network_fabric_unavailable", "Private network fabric unavailable", "vmmd private-network fabric is not wired")))
	}
	if err := fabricator.ReconcilePrivateNetworkFabric(ctx, req.GetAccountId(), req.GetNetworkId(), req.GetRegion(), prefix); err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return s.privateNetworkFabricAck(ctx, req, nil, false)
}

// RemovePrivateNetworkFabric tears down the node-local bridge and optional
// transport link after a Gregale-owned network has been deleted from durable
// state. The Manager operation is idempotent so the durable delete
// notification can be replayed until every active node acknowledges cleanup.
func (s *Server) RemovePrivateNetworkFabric(ctx context.Context, req *vmmdpb.RemovePrivateNetworkFabricRequest) (*vmmdpb.RemovePrivateNetworkFabricAck, error) {
	const op = "RemovePrivateNetworkFabric"
	start := time.Now()
	defer func() { s.ops.Observe(op, time.Since(start), nil) }()
	if req.GetAccountId() == "" || req.GetNetworkId() == "" {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Missing network identity", "account_id and network_id are required").WithDocs(wire.DocsBaseURL + "/vmmd#remove-private-network-fabric")))
	}
	prefix, err := api.ValidatePrivateNetworkCIDR(req.GetCidr())
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	remover, ok := s.vmm.(interface {
		RemovePrivateNetworkFabric(context.Context, string, string, string, netip.Prefix) error
	})
	if !ok {
		return nil, grpcerr.ToStatus(toProblem(api.NewProblem(int(codes.Unavailable), "private_network_fabric_unavailable", "Private network fabric unavailable", "vmmd private-network fabric teardown is not wired")))
	}
	if err := remover.RemovePrivateNetworkFabric(ctx, req.GetAccountId(), req.GetNetworkId(), req.GetRegion(), prefix); err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return &vmmdpb.RemovePrivateNetworkFabricAck{}, nil
}

func (s *Server) privateNetworkFabricAck(ctx context.Context, req *vmmdpb.ReconcilePrivateNetworkFabricRequest, peers []netip.Addr, peersManaged bool) (*vmmdpb.ReconcilePrivateNetworkFabricAck, error) {
	ack := &vmmdpb.ReconcilePrivateNetworkFabricAck{}
	checker, ok := s.vmm.(interface {
		CheckPrivateNetworkFabric(context.Context, string, string, string, netip.Prefix, []netip.Addr, bool) (privatenetwork.FabricReadiness, error)
	})
	if !ok {
		return ack, nil
	}
	prefix, err := api.ValidatePrivateNetworkCIDR(req.GetCidr())
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	readiness, err := checker.CheckPrivateNetworkFabric(ctx, req.GetAccountId(), req.GetNetworkId(), req.GetRegion(), prefix, peers, peersManaged)
	if err != nil {
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	ack.ReadinessSupported = readiness.Supported
	ack.Ready = readiness.Ready
	ack.Detail = readiness.Detail
	for _, peer := range readiness.ExpectedPeerAddresses {
		ack.ExpectedPeerAddresses = append(ack.ExpectedPeerAddresses, peer.String())
	}
	for _, peer := range readiness.ObservedPeerAddresses {
		ack.ObservedPeerAddresses = append(ack.ObservedPeerAddresses, peer.String())
	}
	return ack, nil
}

// SeccompStatus (M8 §11) reports the kernel seccomp state of the
// jailer child backing instance. Sequence:
//  1. Resolve the running jailer PID via VmmdAPI.InstancePID.
//     Unknown instance → NotFound (the e2e tripwire wants "no
//     instance" to be visible on the wire, not silently absorbed).
//  2. Read /proc/<pid>/status from the vmmd process (the test
//     reads again from the e2e process; both should agree because
//     they read the same kernel state — the tripwire is about the
//     value, not the reader).
//  3. Parse the `Seccomp:` and `Seccomp_filters:` lines (kernel
//     text format; the kernel writes them in this order). Map
//     0/1/2 to "disabled"/"strict"/"filter" (the kernel's own
//     mode names).
//
// Empty instance is InvalidArgument — distinguishes "operator
// forgot the field" from "operator named a dead instance" so the
// gRPC code surfaces the diagnosis. The handler does not call
// into Manager (seccomp is a per-process kernel attribute, not a
// Manager concern); the wire is the only contract.
func (s *Server) SeccompStatus(ctx context.Context, req *vmmdpb.SeccompStatusRequest) (*vmmdpb.SeccompStatusResponse, error) {
	const op = "SeccompStatus"
	start := time.Now()
	defer func() { s.ops.Observe(op, time.Since(start), nil) }()

	if req.GetInstance() == "" {
		return nil, grpcerr.ToStatus(api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Missing instance", "instance is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#seccomp"))
	}
	pid, ok := s.vmm.InstancePID(req.GetInstance())
	if !ok {
		return nil, grpcerr.ToStatus(api.NewProblem(int(codes.NotFound),
			api.CodeNotFound, "Instance not alive", fmt.Sprintf("instance %q is not alive on this vmmd", req.GetInstance())).
			WithDocs(wire.DocsBaseURL + "/vmmd#seccomp"))
	}

	mode, filterLen, err := readSeccompStatus(pid)
	if err != nil {
		// Don't fail the gRPC call with Internal — the e2e needs
		// the wire to be OK so the response carries the
		// diagnostic message. The presence of Error is the
		// failure signal the test asserts on.
		return &vmmdpb.SeccompStatusResponse{
			Instance: req.GetInstance(),
			Pid:      int32(pid),
			Mode:     "unknown",
			Error:    err.Error(),
		}, nil
	}
	return &vmmdpb.SeccompStatusResponse{
		Instance:  req.GetInstance(),
		Pid:       int32(pid),
		Mode:      mode,
		FilterLen: filterLen,
	}, nil
}

// MountParentExt4ReadOnly (ADR-053) is the staging-only path
// that lets imaged compose the per-runtime base ext4 from a
// shared debian:12-slim parent. The handler validates the
// storage key against the configured StorageBackend, stages
// the bytes into /srv/fc/parent/faas-parent-src-* (cmd/vmmd
// bootstraps the directory with mode 0750 root:faas so the
// imaged-side MkdirBaseStaging-style operations can read
// through the resulting loopback mount), loopback-mounts
// read-only under /srv/fc/parent/faas-parent-mnt-*, and
// registers the mountpoint in vmmdmount.Registry for sweep-on-
// SIGTERM + 30-minute orphan sweep.
//
// Validation chain:
//  1. Empty storage_key → InvalidArgument.
//  2. Non-parent storage_key → InvalidArgument (allow-list —
//     a misbehaving caller or a leaked token from another
//     `faas`-group member cannot read arbitrary storage bytes
//     through vmmd's loopback mount; the allow-list is the
//     host-arch + sibling-arch set from storagekey.IsParentBase).
//  3. vmm.MountParentExt4 returns vmmdmount.ErrNotFound →
//     NotFound (the storage backend has no such key — the
//     load-bearing wire code for imaged's pre-staging checks).
//  4. Any other error → Internal.
//
// imaged's defer-after-error pattern relies on UmountParentExt4
// being idempotent so the parent is always released — see
// MountParentRegistry.
func (s *Server) MountParentExt4ReadOnly(ctx context.Context, req *vmmdpb.MountParentExt4ReadOnlyRequest) (*vmmdpb.MountParentExt4ReadOnlyResponse, error) {
	const op = "MountParentExt4ReadOnly"
	start := time.Now()
	if req.GetStorageKey() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing storage_key", "storage_key is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#mount-parent-ext4")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	// Allow-list check (review finding #4): only the canonical
	// parent-base storage keys may be loopback-mounted. The set
	// is per-arch (host + sibling for heterogenous clusters);
	// see storagekey.IsParentBase.
	if !storagekey.IsParentBase(req.GetStorageKey()) {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"storage_key not in allow-list",
			"only the canonical parent base ext4 key may be mounted").
			WithDocs(wire.DocsBaseURL + "/vmmd#mount-parent-ext4")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	mp, err := s.vmm.MountParentExt4(ctx, req.GetStorageKey())
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		// Storage-miss → NotFound (load-bearing mapping for
		// imaged's pre-staging checks). Anything else falls
		// through to the default Internal mapping via
		// toProblem.
		if errors.Is(err, vmmdmount.ErrNotFound) {
			p := api.NewProblem(int(codes.NotFound), api.CodeNotFound,
				"storage_key not found",
				"no artifact under that key in the configured storage backend").
				WithDocs(wire.DocsBaseURL + "/vmmd#mount-parent-ext4")
			s.ops.Observe(op, time.Since(start), p)
			return nil, grpcerr.ToStatus(p)
		}
		return nil, parentMountStatus(err)
	}
	return &vmmdpb.MountParentExt4ReadOnlyResponse{Mountpoint: mp}, nil
}

// MaterializeParentExt4 copies a parent tree into imaged's shared staging
// directory. vmmd owns the short-lived loopback mount; the caller receives
// ordinary files, so the handoff is not dependent on mount-namespace sharing.
func (s *Server) MaterializeParentExt4(ctx context.Context, req *vmmdpb.MaterializeParentExt4Request) (*vmmdpb.MaterializeParentExt4Response, error) {
	const op = "MaterializeParentExt4"
	start := time.Now()
	if req.GetStorageKey() == "" || req.GetTargetDir() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing materialize path", "storage_key and target_dir are required").
			WithDocs(wire.DocsBaseURL + "/vmmd#materialize-parent-ext4")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	if !storagekey.IsParentBase(req.GetStorageKey()) {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"storage_key not in allow-list",
			"only the canonical parent base ext4 key may be materialized").
			WithDocs(wire.DocsBaseURL + "/vmmd#materialize-parent-ext4")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	err := s.vmm.MaterializeParentExt4(ctx, req.GetStorageKey(), req.GetTargetDir())
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		if errors.Is(err, vmmdmount.ErrNotFound) {
			p := api.NewProblem(int(codes.NotFound), api.CodeNotFound,
				"storage_key not found", "no parent artifact exists under that key").
				WithDocs(wire.DocsBaseURL + "/vmmd#materialize-parent-ext4")
			return nil, grpcerr.ToStatus(p)
		}
		if errors.Is(err, vmmdmount.ErrInvalidOverlayPath) {
			p := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
				"target_dir outside staging root",
				"target_dir must be under /dev/shm/faas-base-staging/").
				WithDocs(wire.DocsBaseURL + "/vmmd#materialize-parent-ext4")
			return nil, grpcerr.ToStatus(p)
		}
		return nil, parentMountStatus(err)
	}
	return &vmmdpb.MaterializeParentExt4Response{}, nil
}

// UmountParentExt4 (ADR-053) releases a parent mount the
// previous handler returned. Empty mountpoint → InvalidArgument;
// unknown mountpoint → InvalidArgument (NOT NotFound) so
// imaged's defer-after-error is idempotent on a never-issued or
// already-released path; the asymmetry with MountParentExt4ReadOnly's
// NotFound is intentional and load-bearing. Real umount errors
// surface as Internal so imaged's log surfaces the cause.
func (s *Server) UmountParentExt4(ctx context.Context, req *vmmdpb.UmountParentExt4Request) (*vmmdpb.UmountParentExt4Response, error) {
	const op = "UmountParentExt4"
	start := time.Now()
	if req.GetMountpoint() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing mountpoint", "mountpoint is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#umount-parent-ext4")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	if err := s.vmm.UmountParentExt4(ctx, req.GetMountpoint()); err != nil {
		s.ops.Observe(op, time.Since(start), err)
		return nil, parentMountStatus(err)
	}
	s.ops.Observe(op, time.Since(start), nil)
	return &vmmdpb.UmountParentExt4Response{}, nil
}

// MountOverlayParent (ADR-075 / DEPLOY-1) is the staging path
// imaged uses to compose the per-runtime base ext4 from a shared
// parent. The handler validates all four paths (any empty path
// is InvalidArgument) and forwards to vmm.VmmdAPI.MountOverlayParent.
//
// The path-prefix validation (lowerdir under /srv/fc/parent/,
// upper/work/merged under /dev/shm/faas-base-staging/) lives in
// vmmdmount.MountOverlayParent — the handler's only structural
// check is "no empty path" so a malformed gRPC request surfaces
// as a 400 with no vmmd-side mount attempt.
//
// Real errors from the syscall surface as Internal; imaged's
// log surfaces the cause. The ErrInvalidOverlayPath sentinel
// is lifted to InvalidArgument so a misbehaving imaged can't
// pass /etc or /var/lib/faas as one of the paths and get a
// silent mount fail — the gRPC code is the wire signal.
func (s *Server) MountOverlayParent(ctx context.Context, req *vmmdpb.MountOverlayParentRequest) (*vmmdpb.MountOverlayParentResponse, error) {
	const op = "MountOverlayParent"
	start := time.Now()
	if req.GetLowerdir() == "" || req.GetUpperdir() == "" ||
		req.GetWorkdir() == "" || req.GetMerged() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing path",
			"lowerdir, upperdir, workdir, and merged are all required").
			WithDocs(wire.DocsBaseURL + "/vmmd#mount-overlay-parent")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	err := s.vmm.MountOverlayParent(ctx,
		req.GetLowerdir(), req.GetUpperdir(),
		req.GetWorkdir(), req.GetMerged())
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		if errors.Is(err, vmmdmount.ErrInvalidOverlayPath) {
			p := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
				"overlay path outside allowed prefixes",
				"lowerdir must be under /srv/fc/parent/; upper/work/merged must be under /dev/shm/faas-base-staging/").
				WithDocs(wire.DocsBaseURL + "/vmmd#mount-overlay-parent")
			s.ops.Observe(op, time.Since(start), p)
			return nil, grpcerr.ToStatus(p)
		}
		return nil, parentMountStatus(err)
	}
	return &vmmdpb.MountOverlayParentResponse{}, nil
}

// UmountOverlayParent (ADR-075 / DEPLOY-1) is the idempotent
// release path. Empty merged → InvalidArgument; unknown merged
// → InvalidArgument (NOT NotFound) for the same reason as
// UmountParentExt4 (imaged's defer-after-error must be safe).
func (s *Server) UmountOverlayParent(ctx context.Context, req *vmmdpb.UmountOverlayParentRequest) (*vmmdpb.UmountOverlayParentResponse, error) {
	const op = "UmountOverlayParent"
	start := time.Now()
	if req.GetMerged() == "" {
		err := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Missing merged", "merged is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#umount-overlay-parent")
		s.ops.Observe(op, time.Since(start), err)
		return nil, grpcerr.ToStatus(err)
	}
	err := s.vmm.UmountOverlayParent(ctx, req.GetMerged())
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		if errors.Is(err, vmmdmount.ErrUnknownMountpoint) {
			// Idempotent on unknown: imaged's defer-after-error
			// may call here after a partial Mount or after the
			// registry has already swept the entry. Lift to a
			// benign InvalidArgument so the wire response is
			// observable in imaged's log but not a deployment
			// blocker.
			return &vmmdpb.UmountOverlayParentResponse{}, nil
		}
		return nil, parentMountStatus(err)
	}
	return &vmmdpb.UmountOverlayParentResponse{}, nil
}

// readSeccompStatus parses /proc/<pid>/status and returns (mode, filterLen, err).
// Mode is the human-readable equivalent of the kernel's Seccomp integer
// ("disabled" / "strict" / "filter"). filterLen is the number of distinct
// BPF filter programs attached to the process (the `Seccomp_filters:` line).
// An error means the file couldn't be read or the kernel didn't write the
// expected lines — the handler maps that to Error="…" in the response.
func readSeccompStatus(pid int) (string, int32, error) {
	// /proc/<pid>/status is a kernel-managed procfs path — not a
	// customer-supplied path — so the openCustomerFile symlink/
	// non-regular guard doesn't apply. The lint forbidigo rule
	// catches every bare os.Open as a tripwire for the customer-
	// path case; this is the documented exception.
	//
	//nolint:forbidigo // vetted kernel-ABI path, see comment above
	f, err := os.Open(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return "", 0, fmt.Errorf("open /proc/%d/status: %w", pid, err)
	}
	defer func() { _ = f.Close() }()
	mode, filterLen, err := ParseSeccompLines(f)
	if err != nil {
		return "", 0, fmt.Errorf("parse /proc/%d/status: %w", pid, err)
	}
	return mode, filterLen, nil
}

// ParseSeccompLines is the Read-from-text twin of readSeccompStatus.
// Exported so the in-process test (seccomp_test.go) AND the
// cross-process e2e (cmd/e2e/sec11_seccomp_e2e_test.go) both
// pin the kernel-ABI parser without spinning up a real
// /proc/<pid>/status. The two callers MUST stay in sync with
// production — a duplicated parser silently drifts when the
// kernel format changes, and the cross-process test would then
// disagree with vmmd's view. Single source of truth lives here.
func ParseSeccompLines(r io.Reader) (string, int32, error) {
	var mode string
	var filterLen int32
	haveMode, haveFilter := false, false
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "Seccomp:"):
			// Line format: "Seccomp:         2" (kernel pads with spaces).
			fields := strings.Fields(line)
			if len(fields) < 2 {
				return "", 0, fmt.Errorf("malformed Seccomp line: %q", line)
			}
			n, err := strconv.Atoi(fields[1])
			if err != nil {
				return "", 0, fmt.Errorf("parse Seccomp value %q: %w", fields[1], err)
			}
			switch n {
			case 0:
				mode = "disabled"
			case 1:
				mode = "strict"
			case 2:
				mode = "filter"
			default:
				return "", 0, fmt.Errorf("unknown Seccomp value %d", n)
			}
			haveMode = true
		case strings.HasPrefix(line, "Seccomp_filters:"):
			// Line format: "Seccomp_filters: 1" (kernel writes this
			// only when Seccomp is 2; missing line is fine if the
			// mode is 0/1).
			fields := strings.Fields(line)
			if len(fields) < 2 {
				return "", 0, fmt.Errorf("malformed Seccomp_filters line: %q", line)
			}
			n, err := strconv.Atoi(fields[1])
			if err != nil {
				return "", 0, fmt.Errorf("parse Seccomp_filters value %q: %w", fields[1], err)
			}
			// Bound-check before narrowing to int32. The kernel reports
			// the number of distinct BPF filter programs attached; in
			// practice this is 1 (the jailer's policy). A value that
			// doesn't fit in int32 is either a kernel bug or a forged
			// /proc — fail loud rather than silently truncate.
			if n > math.MaxInt32 {
				return "", 0, fmt.Errorf("seccomp_filters value %d overflows int32", n)
			}
			//nolint:gosec // G109 — bounds-checked above against math.MaxInt32
			filterLen = int32(n)
			haveFilter = true
		}
		if haveMode && haveFilter {
			break
		}
	}
	if err := sc.Err(); err != nil {
		return "", 0, fmt.Errorf("scan: %w", err)
	}
	if !haveMode {
		return "", 0, fmt.Errorf("no Seccomp line (kernel too old?)")
	}
	return mode, filterLen, nil
}

// wakeStatus is a wake RPC's error status. A failure before the VM started
// carries wake_stage=pre_start beside the Problem (ADR-20261022184531), so
// schedd may place the wake on another node; the Problem itself is
// unchanged.
func wakeStatus(err error) error {
	if errors.Is(err, fcvm.ErrWakeNotStarted) {
		return grpcerr.ToStatusWithMetadata(storageSafeProblem(err), map[string]string{grpcerr.MetadataWakeStage: grpcerr.WakeStagePreStart})
	}
	return grpcerr.ToStatus(storageSafeProblem(err))
}

// storageSafeProblem is toProblem without an object store's own error text,
// which schedd stores on the deployment the customer reads. The code stays
// the catch-all one, so schedd retries and places as before; callers log err.
func storageSafeProblem(err error) *api.Problem {
	p := toProblem(err)
	if p != nil && p.Code == "internal" && storage.IsBackendError(err) {
		return api.NewProblem(p.Status, p.Code, p.Title, whycopy.ArtifactStorageFailedDetail)
	}
	return p
}

// toProblem lifts a plain error to *api.Problem if it isn't one already.
// A rejected customer callback gets a closed code and safe description;
// other Manager errors retain the generic Internal envelope.
func toProblem(err error) *api.Problem {
	if err == nil {
		return nil
	}
	if errors.Is(err, fcvm.ErrFunctionWarmCapture) {
		return api.NewProblem(500, api.CodeInternal,
			"Function warm capture failed", "function checkpoint or resource recovery did not complete; retire the source VM before replacing it")
	}
	if errors.Is(err, financial.ErrComputeUnavailable) || errors.Is(err, financial.ErrComputeFence) {
		return api.NewProblem(503, "financial_compute_unavailable", "Compute admission unavailable", "The VM compute authority or stable execution attempt could not be verified.")
	}
	if errors.Is(err, financial.ErrComputeBudget) {
		return api.NewProblem(402, "financial_budget_held", "Compute budget held", "The workload cannot reserve its next compute execution window.")
	}

	if errors.Is(err, fcvm.ErrCredentialBrokerUnsupported) {
		return api.NewProblem(409, api.CodeSandboxCredentialBrokerUnsupported,
			"Credential broker unavailable", "the node could not broker the session's credentials")
	}
	if de := (*fcvm.SandboxDockerError)(nil); errors.As(err, &de) {
		return api.NewProblem(409, api.CodeSandboxDockerUnavailable, "Docker unavailable", de.Detail)
	}
	if pe := (*fcvm.SandboxPrivateError)(nil); errors.As(err, &pe) {
		return api.NewProblem(409, api.CodeSandboxPrivateUnavailable, "Private access unavailable", pe.Detail)
	}
	if errors.Is(err, fcvm.ErrDedicatedEgressUnavailable) {
		return api.NewProblem(503, api.CodeCapacity,
			"Dedicated egress unavailable", "the node could not send the session from its dedicated egress address")
	}
	if errors.Is(err, fcvm.ErrEgressProxyUnavailable) {
		return api.NewProblem(409, api.CodeSandboxEgressProxyUnavailable,
			"Egress proxy unavailable", "the node could not send the session through its egress proxy")
	}
	if errors.Is(err, fcvm.ErrAppAdmissionFenced) {
		return api.NewProblem(409, api.CodeDatabaseCutoverFenced,
			"Database cutover in progress", "app admission is fenced for a managed PostgreSQL cutover")
	}
	if errors.Is(err, fcvm.ErrAppAdmissionUnavailable) {
		return api.NewProblem(503, api.CodeAppAdmissionUnavailable,
			"App admission unavailable", "vmmd could not verify durable app admission")
	}
	if errors.Is(err, fcvm.ErrNotFreezable) {
		return api.NewProblem(409, api.CodeInstanceNotFreezable,
			"Instance cannot be frozen", err.Error())
	}
	if errors.Is(err, fcvm.ErrSandboxDiskLow) {
		return api.NewProblem(503, api.CodeCapacity,
			"Node disk low", "this node's sandbox disk is below its free-space floor (sandbox_node_min_free_disk_gb)")
	}
	if errors.Is(err, fcvm.ErrSandboxVolumeDiskFull) {
		return api.NewProblem(503, api.CodeCapacity,
			api.NodeVolumeDiskFullTitle, "this node has no disk left for the volumes (sandbox_volume_node_budget_gb)")
	}
	if errors.Is(err, fcvm.ErrVolumeReadCacheFull) {
		// Not CodeCapacity: schedd parks an idle app for that, which frees
		// memory and no volume disk.
		return api.NewProblem(503, api.CodeInternal,
			api.NodeVolumeDiskFullTitle, "this node has no disk left for the volumes (sandbox_volume_node_budget_gb)")
	}
	if errors.Is(err, fcvm.ErrInstanceBusy) {
		return api.NewProblem(409, api.CodeInstanceBusy,
			"Instance busy", "the instance is serving a request, stream or session; it keeps running")
	}
	if errors.Is(err, fcvm.ErrInstanceFrozen) {
		return api.NewProblem(409, api.CodeFrozenInstanceRefused,
			"Instance frozen", "the instance is frozen; thaw or destroy it instead")
	}
	if errors.Is(err, fcvm.ErrCompressUnavailable) {
		return api.NewProblem(409, api.CodeFrozenCompressUnavailable,
			"Compression unavailable", "this host has no memory-only swap to compress a frozen instance into")
	}
	if errors.Is(err, fcvm.ErrBeforeCheckpointFailed) {
		return api.NewProblem(422, api.CodeBeforeCheckpointFailed,
			"Before checkpoint callback failed",
			"the guest could not complete the configured callback before snapshot capture")
	}
	if p := api.AsProblem(err); p != nil {
		return p
	}
	return api.NewProblem(int(codes.Internal), "internal",
		"vmmd operation failed", err.Error())
}

// executionProblem maps internal execution failures to a fixed, caller-safe
// envelope. Guest error strings may contain source snippets or host paths, so
// they never cross this boundary verbatim.
func executionProblem(err error) *api.Problem {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, fcvm.ErrExecutionInstanceNotFound):
		return api.NewProblem(int(codes.NotFound), api.CodeNotFound,
			"Execution instance not found", "the disposable execution instance is no longer live")
	case errors.Is(err, fcvm.ErrExecutionNotConfigured):
		return api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented,
			"Execution unavailable", "vmmd execution is not configured")
	case errors.Is(err, executionproto.ErrOutboundNotAuthorized):
		return api.NewProblem(int(codes.PermissionDenied), api.CodeForbidden,
			"Outbound integration unavailable", "this Run is not authorized for the requested outbound integration")
	case errors.Is(err, executionproto.ErrInvalidRequest):
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid execution request", "request failed guest-boundary validation")
	case errors.Is(err, context.DeadlineExceeded):
		return api.NewProblem(int(codes.DeadlineExceeded), api.CodeInternal,
			"Execution timed out", "the execution deadline elapsed")
	default:
		return api.NewProblem(int(codes.Internal), api.CodeInternal,
			"Execution failed", "the isolated execution could not be completed")
	}
}

// unused import guard.
var _ = fmt.Sprintf
