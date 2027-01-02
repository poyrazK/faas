// vmmclient.go — schedd's typed wrapper over the generated vmmd gRPC client
// (ADR-014 names this "pkg/sched grpcclient that wraps a vmmd connection").
// schedd is the caller that resolves an app into vmmd's flat AppSpec and drives
// the microVM lifecycle; vmmd stays stateless about app config.
//
// The wrapper does two jobs the raw generated client doesn't:
//   - hides vmmdpb from the rest of pkg/sched (callers pass plain Go structs);
//   - re-lifts vmmd's gRPC error envelope back into *api.Problem via
//     pkg/grpcerr so a wake denial keeps its stable RFC 7807 code all the way
//     out to the gateway (ADR-013).

package sched

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/overlay"
	"github.com/onebox-faas/faas/pkg/qualificationwire"
	"github.com/onebox-faas/faas/pkg/runtimeadmission"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// VMM is the slice of vmmd schedd depends on. Defined as an interface so the
// engine (engine.go, PR2) and its tests can substitute a fake vmmd without a
// real socket — mirrors pkg/vmmdgrpc.VmmdAPI on the server side.
type VMM interface {
	CreateColdBoot(ctx context.Context, instance string, app AppSpec) (*WakeOutcome, error)
	CreateFromSnapshot(ctx context.Context, instance string, app AppSpec, snap SnapshotRef) (*WakeOutcome, error)
	// PauseAndSnapshot (issue #121 / ADR-025 axis 2 slice 4) takes
	// the vmstate_storage_key as a third string alongside vmstatePath
	// and storageKey. The empty string means "single-box default-local
	// uses the legacy host vmstate_path"; a populated value means
	// "vmmd publishes via the configured StorageBackend".
	PauseAndSnapshot(ctx context.Context, instance, vmstatePath, storageKey, vmstateStorageKey string, beforeCheckpoint bool) (SnapshotBytes, error)
	// WarmSnapshot (issue #470 / PR #470-FU-A) is the warm-tier
	// twin of PauseAndSnapshot. Storage key args are required
	// (warm captures are storage-backend-only). Returns the
	// snapshot byte counts so the engine can stamp the rows on
	// the snapshots table. The vmmdgrpc.WarmSnapshot handler
	// returns NotFound when the instance is unknown — the
	// engine treats that as a "VM already gone" failure and
	// destroys the live entry instead of writing a warm row.
	WarmSnapshot(ctx context.Context, instance, storageKey, vmstateStorageKey string) (SnapshotBytes, error)
	// FrameworkReady (issue #470 / PR #470-FU-B) is the vmmd-side
	// receipt of the guest-init "framework ready" vsock DGRAM
	// signal (port 1027, msg=4). cmd/vmmd's DGRAM host recv loop
	// calls this with the instance id and the optional warmup_ms
	// payload. The handler stamps the per-instance
	// `framework_ready_at` clock on the live Instance and observes
	// the vmmd_guest_framework_warmup_seconds histogram. Returns
	// gRPC NotFound when the instance is unknown; the cmd/vmmd
	// listener treats that as a clean warn-level event (a DGRAM
	// racing a wake-park cycle is expected during instance churn).
	FrameworkReady(ctx context.Context, instance string, warmupMs int64) error
	Destroy(ctx context.Context, instance string) error
	// StopInstance (M-2 / ADR-138 §Decision 1) is the graceful
	// signal-grace-SIGKILL sequence. Distinct from Destroy (a hard
	// SIGKILL). Engine.StopInstance (commit 6) dispatches per
	// Instance.ExecutionMode: worker/job → StopInstance;
	// request/service → existing snapshotAndPark/Destroy path.
	// signal is a POSIX signal number (0 = use manifest StopSignal,
	// defaulting to SIGTERM). graceSeconds is the upper bound on
	// clean-shutdown wait; 0 = immediate SIGKILL (the legacy
	// Destroy shape, preserved for compatibility).
	StopInstance(ctx context.Context, instance string, signal int32, graceSeconds int32) (*StopInstanceOutcome, error)
	// Ping is the wire-level liveness probe (issue #97 / ADR-025
	// axis 3, PR #114). schedd's heartbeat loop calls this every
	// HeartbeatInterval on every active compute_node; a non-error
	// round-trip proves both gRPC socket reachability and that
	// vmmd is responsive enough to schedule the handler. The
	// returned FcVersion lets schedd's admin surface show
	// per-node FC versions without a separate Stats call.
	Ping(ctx context.Context) (*PingOutcome, error)
	// Stats (issue #170 / PR-A, observability slice) returns the
	// per-instance liveness + cgroup view that the schedd poller
	// feeds into pkg/sched/instancestats. Optional pointers
	// (ResidentBytes, CPUPct) decode the proto wrapper types —
	// nil means "no data this sample", which the reader maps to
	// Unknown (see docs/adr/032-instance-metrics-cardinality-rollups.md).
	Stats(ctx context.Context) (*StatsSnapshot, error)
	// Close releases the underlying transport. Issue #120: the
	// heartbeat goroutine dials fresh per tick and relies on this
	// to keep its conn churn bounded (no goroutine/conn leak).
	Close() error
	// UpdateEgressAllowlist (ADR-031 + ADR-033, tier-2 PR-B) pushes
	// a fresh per-app egress allowlist into vmmd's live-instance
	// map without tearing the netns down. RoutedVMM routes by
	// nodeID; the per-node VMMClient forwards over gRPC via the
	// vmmdpb.UpdateEgressAllowlist RPC. vmmd is idempotent (set-
	// equal allowlist is a no-op) so a redelivered event is
	// safe. Errors surface as the gRPC status (Unavailable /
	// Internal) — the egress_drift subscriber logs and drops.
	// egressPorts (ADR-361) are the app's declared extra egress ports; they
	// always travel with the allowlist so one revision converges both.
	UpdateEgressAllowlist(ctx context.Context, appID string, allowlist []netip.Prefix, egressPorts []int) error
	// UpdateStaticEgressIP (ADR-119) pushes a fresh per-app
	// static egress IP into vmmd's live-instance map without
	// tearing the netns down. The wire is the vmmdpb
	// .UpdateStaticEgressIP RPC. ip="" = clear the pin
	// (DELETE wire shape). Idempotent: a re-pushed identical
	// IP is a no-op. Errors surface as the gRPC status
	// (Unavailable / Internal) — the egress_drift subscriber
	// logs and drops. Mirrors UpdateEgressAllowlist's
	// contract above.
	UpdateStaticEgressIP(ctx context.Context, accountID, appID string, ip string) error
	// Logs (issue #254 / Move 4) opens a server-streaming handle
	// on the per-instance ring buffer at vmmd. The returned
	// LogStream is the typed view of vmmdpb.Vmmd_LogsClient; the
	// caller drives it in a loop until EOF (clean) or error.
	//
	// since_seq is the per-instance replay cursor (≥0). 0 = tail
	// from now; pass the last-seen seq+1 to resume after a
	// reconnect. Negative values are clamped to 0 — vmmd's
	// Snapshot filters by Seq >= sinceSeq, so a negative cursor
	// is meaningless and the dial site normalises it.
	//
	// The returned LogStream is alive until the caller closes it
	// via the gRPC closer or the context cancels. RoutedVMM routes
	// by nodeID; the per-node VMMClient forwards over gRPC via
	// the vmmdpb.Logs RPC. vmmd returns codes.NotFound when the
	// instance is not live on this node — the caller (apid) maps
	// that to its own 404 problem.
	// since_written_at (issue #517 / PR-B acceptance #3) is the
	// host-side WrittenAt lower bound on the replay page. Wire
	// is additive per ADR-016; the zero-time value is the
	// "no bound" sentinel and is skipped on the wire.
	// follow controls whether vmmd remains subscribed after the
	// replay page; false is the one-shot CLI mode.
	Logs(ctx context.Context, instance string, sinceSeq int64, sinceWrittenAt time.Time, follow bool) (LogStream, error)
	// PrepareLiveMigration (Tier A5 / ADR-066) is Phase 1 of the
	// four-phase cross-node live-instance handoff. The caller
	// (schedd's migration_handoff.go) dials the DYING vmmd and
	// asks it to pause the running VM + write a snapshot to the
	// canonical storage key. Returns the snapshot storage keys
	// + the lease_token the dying vmmd minted (used as the
	// conditional-UPDATE predicate at Phase 3). The
	// fromNodeID arg is the dying node — required for the
	// router to dial, ignored by VMMClient which is already
	// targeted at construction.
	PrepareLiveMigration(ctx context.Context, fromNodeID, instanceID, snapshotStorageKey string) (LiveMigrationPrepare, error)
	// AdoptMigratedInstance (Tier A5 / ADR-066) is Phase 2. The
	// caller dials the NEW owner vmmd (newOwnerNodeID) and
	// asks it to restore the snapshot the dying vmmd wrote at
	// Phase 1.
	AdoptMigratedInstance(ctx context.Context, newOwnerNodeID, instanceID string, app AppSpec, memKey, vmstateKey, leaseToken string) (LiveMigrationAdopt, error)
	// AcknowledgeMigration (Tier A5 / ADR-066) is Phase 3.5. The
	// caller dials the DYING vmmd (dyingNodeID) and tells it
	// "Phase 3 committed; destroy the paused VM". Idempotent.
	AcknowledgeMigration(ctx context.Context, dyingNodeID, instanceID, leaseToken string) error
	// CancelLiveMigration (Tier A5 / ADR-066) is Phase 4. The
	// caller dials the DYING vmmd (dyingNodeID) and tells it
	// "abort — resume the paused VM". Idempotent on an
	// already-resumed VM.
	CancelLiveMigration(ctx context.Context, dyingNodeID, instanceID, leaseToken string) error
}

// ExecutionVMM is the optional post-restore execution capability. It is kept
// outside VMM so existing lifecycle fakes and older vmmd nodes remain source
// compatible while the capability is rolled out independently.
type ExecutionVMM interface {
	ExecuteExecution(context.Context, string, executionproto.Request) (executionproto.Result, error)
}

// ExecutionOutputVMM is the optional live-output capability. It is kept
// separate from ExecutionVMM so mixed-version nodes can continue using the
// unary execution path.
type ExecutionOutputVMM interface {
	ExecuteExecutionWithOutput(context.Context, string, executionproto.Request, executionproto.OutputReceiver) (executionproto.Result, error)
}

// ExecutionRestoreVMM is the optional capability that creates a fresh,
// networkless execution VM. Kept separate from ExecutionVMM so old nodes and
// test doubles can negotiate the post-restore surface independently.
type ExecutionRestoreVMM interface {
	RestoreExecution(context.Context, ExecutionRestoreRequest) (*ExecutionRestoreOutcome, error)
}

type ExecutionRestoreOutcome struct {
	Instance        string
	LeaseUID        int
	Method          fcvm.WakeMethod
	RequestedMethod fcvm.WakeMethod
}

// RestoreExecution creates the fresh execution VM and returns only its
// lifecycle identity. The caller must subsequently use ExecuteExecution for
// source/input delivery; this RPC never carries either field.
func (c *VMMClient) RestoreExecution(ctx context.Context, req ExecutionRestoreRequest) (*ExecutionRestoreOutcome, error) {
	integrationIDs, err := api.NormalizeExecutionIntegrationIDs(req.OutboundIntegrationIDs)
	if err != nil {
		return nil, fmt.Errorf("sched: invalid execution outbound integration grants")
	}
	if len(integrationIDs) > 0 {
		leaseID, err := uuid.Parse(req.LeaseToken)
		if err != nil {
			return nil, fmt.Errorf("sched: execution outbound grants require a valid lease fence")
		}
		req.LeaseToken = leaseID.String()
	} else if req.LeaseToken != "" {
		return nil, fmt.Errorf("sched: execution lease fence requires outbound integration grants")
	}
	egressAllow, err := executionEgressAllow(req)
	if err != nil {
		return nil, err
	}
	fields, _ := wire.FromContext(ctx)
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	wireReq := &vmmdpb.RestoreExecutionRequest{
		EgressAllow: egressAllow,
		Instance:    req.ID, AccountId: req.AccountID, Plan: string(req.Plan),
		Runtime: string(req.Runtime), KernelKey: req.KernelKey, BaseKey: req.BaseKey,
		LayerKey: req.LayerKey, VcpuCount: int32(req.VcpuCount),
		MemSizeMib: int32(req.MemSizeMiB), CpuMillicores: int32(req.CPUMillicores),
		StartupCpuBoost: req.StartupCPUBoost,
		EphemeralDiskMb: int32(req.Limits.EphemeralDiskMB),
	}
	if len(integrationIDs) > 0 {
		wireReq.LeaseToken = req.LeaseToken
		wireReq.OutboundIntegrationIds = integrationIDs
	}
	if req.Snapshot.StorageKey != "" || req.Snapshot.VMStateStorageKey != "" || req.Snapshot.VMStatePath != "" {
		wireReq.Snapshot = &vmmdpb.SnapshotRef{
			DeploymentId: req.Snapshot.DeploymentID, VmstatePath: req.Snapshot.VMStatePath,
			FcVersion: req.Snapshot.FCVersion, StorageKey: req.Snapshot.StorageKey,
			VmstateStorageKey: req.Snapshot.VMStateStorageKey, Networkless: len(egressAllow) == 0,
			MemBytes: req.Snapshot.MemBytes,
		}
	}
	// A restarted daemon can leave the cached channel in transient failure.
	// Queue this first send within the existing RPC deadline; do not retry an
	// RPC that returns an uncertain result after it reached the server.
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, wire.DefaultGRPCDeadline())
		defer cancel()
	}
	resp, err := c.cli.RestoreExecution(ctx, wireReq, grpc.WaitForReady(true))
	if len(egressAllow) > 0 && wireReq.GetSnapshot() != nil && status.Code(err) == codes.InvalidArgument {
		// A vmmd from before networked templates refuses names with a snapshot
		// while reading the request, before it starts anything. The template is
		// only a cache (ADR-005): cold boot, as that release always does.
		wireReq.Snapshot = nil
		resp, err = c.cli.RestoreExecution(ctx, wireReq, grpc.WaitForReady(true))
	}
	if err != nil {
		return nil, liftErr(err)
	}
	if len(egressAllow) > 0 && !resp.GetEgressApplied() {
		// A vmmd from before allowlists booted a guest without a network.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wire.DefaultGRPCDeadline())
		defer cancel()
		return nil, errors.Join(errors.New("sched: vmmd did not apply the execution's network allowlist"), c.Destroy(cleanupCtx, req.ID))
	}
	return &ExecutionRestoreOutcome{Instance: resp.GetInstance(), LeaseUID: int(resp.GetLeaseUid()), Method: fcvm.WakeMethod(resp.GetMethod()), RequestedMethod: fcvm.WakeMethod(resp.GetRequestedMethod())}, nil
}

// executionEgressAllow is the network allowlist to send for req, or nil for a
// Run without a network. The mode and the names must agree, and a snapshot must
// be of the same kind of machine (ADR-20261224160000 amendment 1).
func executionEgressAllow(req ExecutionRestoreRequest) ([]string, error) {
	hasSnapshot := req.Snapshot.StorageKey != "" || req.Snapshot.VMStateStorageKey != "" || req.Snapshot.VMStatePath != ""
	if req.NetworkMode != api.ExecutionNetworkAllowlist {
		if len(req.NetworkAllow) > 0 {
			return nil, errors.New("sched: execution network names require the allowlist mode")
		}
		if hasSnapshot && !req.Snapshot.Networkless {
			return nil, errors.New("sched: an execution without a network cannot restore a networked snapshot")
		}
		return nil, nil
	}
	if hasSnapshot && req.Snapshot.Networkless {
		return nil, errors.New("sched: an allowlist execution cannot restore a networkless snapshot")
	}
	allow, err := api.NormalizeExecutionNetworkAllow(req.NetworkAllow)
	if err != nil {
		return nil, fmt.Errorf("sched: execution network: %w", err)
	}
	return allow, nil
}

// LogReceiver is the per-instance callback the vmmd Logs RPC hands
// each frame to. It returns a non-nil error to abort the stream;
// the vmmd handler surfaces that error over the gRPC trailer.
// A nil return tells the stream to keep delivering the next frame.
//
// The callback is invoked synchronously from the vmmdclient's
// reader goroutine; long-running work inside the callback will
// stall backpressure on the matching vmmd Logs stream. The
// production caller (pkg/scheddgrpc.Server.StreamAppLogs) renders
// each frame to a proto and forwards it onto the caller's gRPC
// stream — that work is bounded by the per-frame size.
type LogReceiver func(seq int64, stream, line string, writtenAt time.Time) error

// LogStream is the typed handle on a vmmd Logs RPC. The caller
// drives the stream by calling Recv in a loop until it returns
// io.EOF (the ring closed / the instance died) or a non-EOF error
// (the dial failed, the context was cancelled, etc).
//
// The production schedd-side caller (pkg/scheddgrpc.Server.StreamAppLogs)
// wraps a LogStream in a goroutine per live instance and merges
// the per-instance frames into the caller's gRPC stream.
type LogStream interface {
	// Recv blocks until the next frame is available or the
	// stream ends. Returns io.EOF on a clean shutdown.
	Recv() (LogLine, error)
}

// LogLine is the typed view of one vmmd Logs(frame). Decoupled
// from vmmdpb so the VMM interface + tests don't import the proto.
//
// IsGap (issue #517 / PR-B acceptance #4) is true only on the
// synthetic "cursor fell below the ring's high-water mark" frame
// emitted by vmmdgrpc.Logs. Pre-PR-B callers ignore it; the false
// value preserves the Move 4 contract.
//
// GapToWrittenAt is meaningful only when IsGap is true; it
// carries the host-side ingest time of the OLDEST line the ring
// currently retains so upstream consumers can render a
// meaningful "you missed lines whose newest retained time is X"
// message.
//
// GapReason names the bound that triggered the gap; meaningful
// only when IsGap is true. vmmdgrpc.Logs sets it to
// "seq_below_retained" when the caller's since_seq cursor is older
// than the ring's lowest retained seq, or "since_below_retained"
// when the caller's since_written_at cursor is older than the
// ring's oldest retained line. Empty on line frames.
type LogLine struct {
	Seq            int64
	Stream         string
	Line           string
	Level          string
	WrittenAt      time.Time
	IsGap          bool
	GapToWrittenAt time.Time
	GapReason      string
}

// PingOutcome is the sched-side view of vmmdpb.PingResponse.
// Decoupled from the proto so the engine + heartbeat loop never
// import pkg/api/proto — same shape, plain time.Time for the
// server-stamped timestamp.
type PingOutcome struct {
	FcVersion  string
	ServerTime time.Time
	// BaseGenerations is vmmd's report on each configured runtime base
	// (ADR-20261022184531). Empty from a vmmd that predates the report.
	BaseGenerations []BaseGenerationReadiness
}

// StatsSnapshot is the typed wrapper over vmmdpb.StatsResponse.
// Decoupled from the proto so the schedd-side instancestats
// package never imports pkg/api/proto. Aggregates stay on the
// outer struct (LiveCount, LeasedCount, TotalResidentBytes);
// per-instance rows are in VMInstanceStat.
//
// Issue #170 / PR-A: TotalResidentBytes and each VMInstanceStat's
// ResidentBytes / CPUPct are *int64 / *float64 (not scalars) because
// the wire distinguishes "absent" (first sample, non-Linux,
// transient cgroup miss) from "real 0". The instancestats poller
// treats absent as Unknown and excludes it from the
// {app,node}-rolled-up Prometheus series until two valid samples
// are observed.
type StatsSnapshot struct {
	LiveCount          int32
	LeasedCount        int32
	TotalResidentBytes *int64
	// InstanceBridgeResidentBytes is the node's instance bridge units'
	// memory (connection-survival ADR §2); nil when vmmd reports none.
	InstanceBridgeResidentBytes *int64
	// CPUPressure is the node's CPU pressure readings (ADR 20261030100950);
	// nil unless vmmd reported both.
	CPUPressure *NodeCPUPressure
	Instances   []VMInstanceStat
	SampledAt   time.Time
}

// VMInstanceStat is the sched-side view of vmmdpb.InstanceStats —
// one per live VM the queried vmmd owns. InflightRequests,
// LastRequestAt, and RequestCountTotal are populated by the vmmd
// ActivityTracker when available; older vmmds may still return the
// zero / absent shape and the poller falls back to durable state for
// the timestamp.
type VMInstanceStat struct {
	InstanceID    string
	LeaseUID      int32
	HostIP        string
	ResidentBytes *int64
	// ChargeBytes is the VM's guest memory without host page cache
	// (ADR-20261205174347 §4); nil from an older vmmd.
	ChargeBytes       *int64
	DiskUsedBytes     *int64
	DiskCapacityBytes *int64
	// EgressNewDestinationsPerMin / EgressNewDestinationsLimitPerMin are the
	// ADR-361 fan-out sample (nil until vmmd observed a window) and the
	// instance plan's ceiling (0 = none).
	EgressNewDestinationsPerMin      *int64
	EgressNewDestinationsLimitPerMin int64
	// EgressFloodDropsPerMin / EgressFloodDropsLimitPerMin are the ADR-361
	// decision 9 flood sample and ceiling.
	EgressFloodDropsPerMin      *int64
	EgressFloodDropsLimitPerMin int64
	CPUPct                      *float64
	// CPUSeconds is the cumulative CPU-seconds reading from
	// vmmd's cpustats cache (issue #279 / PR-B). nil on the
	// wire when the cache has no baseline for the instance
	// (first sample, regression, or non-Linux host). schedd
	// maps nil → Unknown / NaN on the wire row and
	// instancestats.InstanceStat.
	CPUSeconds *float64
	// CpuThrottledSeconds (issue #301 / ADR-043) is the
	// cumulative CPU-throttled-seconds reading from vmmd's
	// cpustats cache. Same nil-contract as CPUSeconds — nil
	// on the wire when the cache has no baseline for the
	// instance; schedd decodes non-nil into wire.InstanceStatRow.
	// ThrottledUsec and feeds the per-(account_id, app_id)
	// vmmd_cpu_throttle_seconds_total counter via
	// wire.OpsMetrics.ReplaceInstanceStats.
	CpuThrottledSeconds *float64
	// NetTxBytes (ADR-046, step 7) is the per-tick byte
	// delta on root-side vethHost.rx_bytes from vmmd's
	// netstats cache. nil on the wire when the cache has
	// no baseline for the instance (first sample /
	// regression / netstats cache miss); schedd decodes
	// non-nil into instancestats.InstanceStat.TXBytes and
	// stamps TX=Valid. Only meterd's SampleAndRoll reads
	// the row (pkg/meter/sampler.go, PR-2 fold-in).
	NetTxBytes *int64
	// NetRxBytes (ADR-048) is the per-tick byte delta on
	// root-side vethHost.tx_bytes — mirror of NetTxBytes on
	// the root→guest (= ingress) direction. Same nil-on-wire
	// contract as NetTxBytes; vmmd ships a wrapper only when
	// the netstats.Cache has a Valid reading for both
	// directions. The wire field awaits make proto regen on
	// the vmmd side; today the field stays nil end-to-end
	// (the poller stamps RX=Unknown, the meterd sampler
	// writes 0 to net_rx_bytes — safe under additive-merge).
	NetRxBytes *int64
	// InternalTxBytes (billing review R8-2) is the cumulative part of
	// NetTxBytes the guest sent to internal destinations; nil until vmmd's
	// per-namespace poll has read the instance.
	InternalTxBytes  *int64
	InflightRequests int64
	// QuietPaused (ADR-1151): vmmd holds the instance paused between requests.
	QuietPaused bool
	// IdleLadderLevel (ADR-20261107122928): the idle ladder level vmmd holds
	// a quiet-paused instance at (1 quiet pause, 2 freeze); 0 otherwise.
	IdleLadderLevel int32
	// Frozen (ADR-1151): vmmd holds the instance frozen in place.
	Frozen bool
	// QuietPause is the quiet pause record for the pause ledger
	// (ADR-20261023171905).
	QuietPause    QuietPauseRecord
	LastRequestAt time.Time
	// RequestCountTotal is vmmd's cumulative ForwardHTTP count for this
	// instance. It is optional because older vmmds do not emit it and the
	// counter resets when vmmd or the instance is recreated.
	RequestCountTotal *int64
}

// AppSpec is the flat set of fields vmmd needs to boot an instance (ADR-014).
// schedd fills it from its Postgres view of the app + deployment.
//
// Issue #96 / ADR-025 axis 2 / PR #116: BaseKey / LayerKey are the
// StorageBackend keys (not host paths) the wake wire carries. vmmd
// resolves them locally via Storage.Get before staging the chroot.
// The local StorageBackend's Get maps keys to the same files the
// legacy BasePath / LayerPath fields used, so single-box behaviour is
// preserved. BasePath / LayerPath were removed cleanly (internal-only
// consumers, no wire-compat shim).
//
// SealedEnv carries the per-key ciphertext rows from `app_secrets` (spec
// §11/G2). schedd is the only writer that can load these rows (apid writes
// intent, schedd reads to drive wakes). Empty slice = no secrets file
// written; vmmd treats nil and empty as equivalent.
//
// APIEnv (issue #395 / ADR-045) carries the per-key plaintext rows from
// `app_envs`. Distinct from SealedEnv because the values are not sealed
// (env vars are non-sensitive runtime config by contract). Empty slice =
// no env.json file written; vmmd treats nil and empty as equivalent.
// Precedence at the guest layer is "secrets > api_env > manifest_env >
// os.environ".
//
// EgressAllowlist (ADR-031) carries the per-app outbound IP allowlist —
// CIDR strings (e.g. "1.2.3.0/24"), parsed upstream by apid on PUT/PATCH
// and re-validated by the apps.egress_allowlist cidr[] CHECK (v4-only).
// Empty slice = no allowlist rule emitted in the per-netns forward chain
// (current behaviour preserved).
type AppSpec struct {
	RehearsalRunID string
	// EnvironmentBranchContained asks for the contained environment branch
	// profile (ADR-20261031193635); the runtime must acknowledge it.
	EnvironmentBranchContained bool
	// Migration evidence stays in schedd; no receipt values enter the protobuf
	// envelope. The flat APIEnv/sealed inputs already carry the boot payload.
	migrationRuntime     *migrationRuntimeInputs
	migrationAdmissionID string
	// WakeID preserves an existing VM lifetime through migration or pool restore metadata.
	// It is control-plane identity, independent of the guest AppSpec proto.
	WakeID        string
	BaseKey       string // drive0 base rootfs StorageBackend key (e.g. "base/runtime-node22.ext4")
	LayerKey      string // drive1 per-app layer StorageBackend key (e.g. "apps/<slug>/<depID>.ext4")
	VCPUCount     int32  // 2, or 4 for Scale
	MemSizeMiB    int32  // plan RAM; the slice fences at +8 MiB (pkg/api/limits.go)
	CPUMillicores int32  // sustained cgroup CPU allowance; 250, 500, or 1000
	EgressMbit    int32  // per-plan tc cap (pkg/api/limits.EgressMbit); 0 = no cap
	// CPUWeight and CPUUncapped carry CPU that follows instance size
	// (ADR-20261109172421, Engine.appCPUWeight): the instance's cpu.weight,
	// and no quota while CPUMillicores is the app default. Zero and false
	// keep the plan's weight and quota.
	CPUWeight   int32
	CPUUncapped bool
	// RequestConcurrency is vmmd's HTTP admission limit for the instance
	// (ADR-20261101215228, vmmRequestConcurrency); 0 keeps the plan bound.
	RequestConcurrency int32
	// StartupDeadlineS is the plan-resolved readiness budget. 0 preserves the
	// vmmd default for legacy callers.
	StartupDeadlineS int32
	// DisableStartupCPUBoost opts out of the temporary startup CPU allowance.
	// False preserves boost behavior for legacy callers.
	DisableStartupCPUBoost bool
	// ExecutionMode constrains vmmd's characterization result. Empty preserves
	// legacy inference for callers predating ADR-137.
	ExecutionMode string
	// WorkerPushDelivery marks a worker-mode app with a push queue binding;
	// vmmd accepts its private HTTP delivery listener at startup.
	WorkerPushDelivery bool
	// Plan and AccountID are request-level admission context. Keeping them
	// with the flat spec makes deploy prime and ordinary wakes carry the same
	// cgroup and metrics identity to vmmd.
	Plan      api.Plan
	AccountID string
	// AppID and DeploymentID are carried separately from the boot shape so
	// vmmd can retain the same instance identity and deployment correlation
	// during migration adoption.
	AppID        string
	DeploymentID string
	// FCVersion is the version that produced a migration snapshot. It is
	// carried at the migration envelope as well as the typed scheduler value;
	// ordinary wakes leave it empty.
	FCVersion       string
	SealedEnv       []fcvm.SealedEnvEntry
	APIEnv          []fcvm.APIEnvEntry // issue #395 / ADR-045: plaintext per-app env
	EgressAllowlist []string           // ADR-031 + ADR-032; v4 or v6 CIDRs; empty = no allowlist rule. The renderer partitions by family.
	EgressPorts     []int              // ADR-361; the app's declared extra TCP egress ports on top of 80/443.
	// EgressRevision is apps.egress_allowlist_revision for EgressAllowlist and
	// EgressPorts (read in the same row). vmmd prefers this request's policy
	// over its cached app policy when the revision is newer; 0 = unknown.
	EgressRevision int64
	// Quarantine (ADR-732) asks vmmd for a production-fork network: no
	// guest-originated flow, inbound only from the platform veth. Only
	// the fork coordinator sets it.
	Quarantine bool
	// IdentityReload (ADR-20261031193635) restores an environment branch
	// from its parent's credential-free capture: vmmd has the guest reload
	// the branch's identity through after_restore and checks its digest.
	IdentityReload bool
	// PrivateNetworkCIDRs are provider-verified VPC destinations. They are
	// additive to EgressAllowlist and only reach vmmd when the attachment is
	// ready; vmmd validates them again before programming the netns.
	PrivateNetworkCIDRs []string
	// PrivateNetworkID and PrivateNetworkAddress identify the ready
	// Gregale-owned attachment. vmmd derives the node-local gpn-* bridge from
	// the account+network pair and uses the stable address for private NAT.
	PrivateNetworkID      string
	PrivateNetworkAddress string
	// PrivateNetworkAllowedCIDRs is the optional private-network security
	// policy. Empty preserves the legacy allow-all attachment behavior.
	PrivateNetworkAllowedCIDRs []string
	// PrivateNetworkFirewallRules carries the reusable network-level protocol/
	// port allowlist. Empty preserves CIDR-only behavior.
	PrivateNetworkFirewallRules []api.PrivateNetworkFirewallRule
	// Sidecars carries the deployment's immutable sidecar layer handles and
	// per-workload policy. Image defaults and command metadata are baked into
	// each sidecar layer; sealed deployment env overrides travel separately in
	// the sidecar spec and are opened only by vmmd into the instance upper.
	Sidecars []fcvm.WorkloadSpec
	// MainDependsOn carries the deployment's primary-workload startup gates.
	// The guest roster combines these with sidecar dependencies before launch.
	MainDependsOn []api.WorkloadDependency
	// Port (issue #460 / ADR-053 §Decision 1, PR-C) is the per-deployment
	// override port the customer's app binds inside the guest. 0 = legacy
	// 8080 (netns.AppPort default at the vmmd wire boundary). The host's
	// waitReady + DNAT stay fixed on 8080 (ADR-009 +
	// guest/init/portnorm_linux.go); only vmmd's ForwardHTTP bridge uses
	// this port to dial the guest.
	Port int
	// HealthcheckPath is the HTTP readiness path; the separate gRPC
	// fields below select standard health.v1 Check. An empty path and
	// disabled gRPC preserve legacy TCP readiness. Both probe modes
	// target <HostIP>:8080 (ADR-009/portnorm).
	HealthcheckPath string
	// ProbeHost (ADR-20261119140000) is the Host header vmmd's readiness and
	// prime GETs send: the app's public host. Empty keeps the legacy probe.
	ProbeHost string
	// HealthcheckGRPC selects standard gRPC health.v1 Check readiness.
	// Empty HealthcheckGRPCService checks overall server health.
	HealthcheckGRPC        bool
	HealthcheckGRPCService string
	// RoutedPortRawTCP marks TCP readiness on a declared raw TCP listener;
	// vmmd then runs no plan-default HTTP liveness probe (ADR-079
	// amendment 1).
	RoutedPortRawTCP bool
	// ImageHealthcheckRequired requires a fresh guest command check before readiness (ADR-683).
	ImageHealthcheckRequired bool
	// ReadinessProbeJSON carries the optional continuous primary-app
	// readiness policy. It is separate from HealthcheckPath/GRPC, which
	// only gate startup admission.
	ReadinessProbeJSON string
	// LivenessProbeJSON carries the deployment's primary-app liveness_probe
	// override (ADR-078). Empty keeps the plan defaults.
	LivenessProbeJSON string
	// QuietPauseAfterMS asks vmmd to pause the instance's vCPUs between
	// requests (ADR-1151); 0 keeps it running. See quietPauseAfterMS.
	QuietPauseAfterMS int64
	// IdleLadderEligible marks a request-serving workload the pause tiers
	// may pause, whatever its declared pause (pauseTierWorkload). vmmd's
	// idle_ladder observe mode measures it (ADR-20261107122928).
	IdleLadderEligible bool
	// IdleLadderGuardedPause lets vmmd quiet-pause a request-serving app that
	// declared no pause behind the idle ladder's activity guard
	// (idleLadderGuardedPause, ADR-20261107122928 §6).
	IdleLadderGuardedPause bool
	// Runtime (issue #470 / PR #470-FU-B) is the runner id inside
	// the guest (e.g. "node22", "python312"). vmmd stamps it on
	// the live Instance so the framework_ready DGRAM receipt
	// path can label vmmd_guest_framework_warmup_seconds by
	// runner. Bounded cardinality (≤5 runner ids today; the
	// runner set is guest-init build-time). Empty falls back to
	// "unknown" in the histogram observer. The vmmd AppSpec
	// field is required by CreateColdBoot and CreateFromSnapshot
	// for parity with app_id; an empty value is a contract
	// violation surfaced as InvalidArgument.
	Runtime string
	// AppProtocol selects the guest wire protocol. It crosses the wake wire so
	// vmmd can prestart the persistent bridge with the same framing that the
	// gateway will request. Empty preserves the legacy HTTP/1 default.
	AppProtocol string
	// StaticEgressIP (ADR-119) is the customer-supplied IPv4
	// (BYOIP, Scale-only) the host MASQUERADE-sibling rule
	// rewrites tenant source traffic to. Empty = no static
	// pin (default behaviour preserved); non-empty → vmmd
	// sets netns.Config.AccountStaticIP from this value so
	// the per-netns renderer emits a sibling SNAT rule.
	// v4-only in v1; the DB family=4 CHECK
	// (apps_static_egress_ip_family_check) prevents IPv6
	// from reaching here. Plan-gated upstream by
	// pkg/api/limits.go::Plan.StaticEgressIPAllowed.
	// Additive per ADR-016.
	StaticEgressIP       string
	StaticEgressExcluded bool
	// Volumes are the named volume versions the deployment reads, in drive
	// order (ADR-20261228093500).
	Volumes []agentstore.DeploymentVolume
}

// SnapshotRef points at the snapshot to restore from and the Firecracker
// version it was made with (ADR-005 pinning). An empty ref means cold boot.
//
// #96 / ADR-025 axis 2: StorageKey is the canonical storage key the VMM
// pulls the mem blob from (e.g. "snap/<deploymentID>/mem"). vmmd's
// StorageBackend resolves the bytes through the configured driver into a
// tmp staging path before firing the FC restore. MemPath is gone — the
// deprecation window expired with #96 slice 3.
//
// #121 / ADR-025 axis 2 slice 4: VMStateStorageKey is the canonical
// storage key the VMM pulls the vmstate blob from
// (e.g. "snap/<deploymentID>/vmstate"). When non-empty, vmmd's
// StorageBackend resolves the bytes through the configured driver;
// when empty (default-local), the VMM falls back to VMStatePath (the
// legacy host-path branch the engine reconstructs deterministically on
// wake). The two locators are inclusive in principle but the engine
// only populates one for a given wake: empty for default-local, the
// canonical key for remote nodes. Cold-boot-fallback still requires
// StorageKey (mem F-1 contract).
// Networkless is reserved for the runtime snapshot catalog and is only
// serialized by RestoreExecution; ordinary app wakes leave it false.
type SnapshotRef struct {
	// Storage-owned capture reference; never inferred from a caller label.
	ApplicationStandardCaptureToken string
	DeploymentID                    string
	VMStatePath                     string
	FCVersion                       string
	StorageKey                      string
	// VMStateStorageKey is the canonical StorageBackend key for the
	// vmstate blob (issue #121 / ADR-025 axis 2 slice 4). Empty on
	// default-local; populated on remote compute nodes.
	VMStateStorageKey string
	Networkless       bool
	// MemBytes is the snapshot's recorded guest memory length; vmmd needs it
	// to restore companion snapshots.
	MemBytes int64
	// CaptureID and SealedKey mark an ADR-733 crash capture vmmd sealed at
	// the source; the restoring vmmd opens the key and decrypts it. The key
	// is held as a string so SnapshotRef stays comparable.
	CaptureID string
	SealedKey string
	// SealedCache marks a sealed park or warm snapshot (ADR-20261110210000
	// slice 3d-3): unlike a crash capture it is cache, so vmmd cold boots
	// when it cannot restore it.
	SealedCache bool
}

// SnapshotBytes is the size accounting returned by PauseAndSnapshot; schedd
// records it on the snapshot row (fleet-size telemetry, spec §12).
type SnapshotBytes struct {
	MemBytes     int64
	VMStateBytes int64
	StoredBytes  int64
	Capture      runtimeadmission.SnapshotCapture
	CaptureToken string
	// SealedKey is the capture key of a snapshot vmmd sealed at the source
	// (ADR-20261110210000 slice 3d-3), sealed to the capture recipient and
	// bound to SealCaptureID. Both are empty for a plaintext capture.
	SealedKey     []byte
	SealCaptureID string
}

// WakeOutcome is the decoded result of a vmmd wake. Method reports what vmmd
// actually did; RequestedMethod is what schedd asked for (a restore that fell
// back to cold boot per ADR-005 reads Method=WAKE_COLD_BOOT here).
//
// ADR-051 Phase 4 / PR-D: Characterization carries the
// guest-init characterization report vmmd received during a cold
// boot. Empty on restore (the warm wake inherits the class from the
// apps row) and empty on cold-boot timeouts (engine falls back to
// the scan-hint class). The struct payload decodes via
// json.Unmarshal into pkg/api.CharacterizationReport on the engine
// side; we keep the wire shape as a structpb.Struct here so the
// proto side stays narrow.
type WakeOutcome struct {
	RehearsalRunID string
	// EnvironmentBranchContained: the runtime installed the contained
	// environment branch profile (ADR-20261031193635).
	EnvironmentBranchContained bool
	// BaseScanGrace: vmmd booted this instance only inside the grace that
	// keeps apps already serving on a base waking after a scan found a
	// fixable CRITICAL in it (api.BaseScanCriticalBootGrace).
	BaseScanGrace bool
	// Populated only by CreateAdmittedRuntime after exact receipt validation.
	RuntimeAdmissionReceipt *runtimeadmission.Receipt

	Instance              string
	LeaseUID              int32
	HostIP                string
	Netns                 string
	VethHost              string
	VethPeer              string
	Method                vmmdpb.WakeMethod
	RequestedMethod       vmmdpb.WakeMethod
	RestoreFallbackReason string
	Characterization      api.CharacterizationReport
	// StartupOOM: vmmd saw the app run out of memory before the wake
	// returned (vmmd WakeResponse.startup_oom).
	StartupOOM bool
}

// StopInstanceOutcome (M-2 / ADR-138 §Decision 1) is the vmmd-side
// result of the StopInstance RPC. Engine.StopInstance (commit 6)
// reads KillSignalSent to decide whether the workload exited
// cleanly within the grace window (clean_exit lifecycle_failure_reason)
// or whether vmmd had to escalate to SIGKILL after the grace period
// elapsed (killed_after_grace — surfaced as a future taxonomy
// addition; for M-2 the engine simply logs and continues).
type StopInstanceOutcome struct {
	Instance       string
	ExitCode       int32
	KillSignalSent bool
}

// VMMClient is the production VMM: a gRPC connection to vmmd's unix socket.
type VMMClient struct {
	conn *grpc.ClientConn
	cli  vmmdpb.VmmdClient
}

// compile-time assertion that the client satisfies the interface the engine
// consumes.
var _ VMM = (*VMMClient)(nil)

// DialVMM opens a lazy gRPC connection to vmmd's unix socket (ADR-015: the
// socket's 0660/group-`faas` DAC is the only auth for v1.0, so the transport is
// insecure credentials over a trusted local socket). The connection dials on
// first RPC; DialVMM never blocks on vmmd being up.
//
// Per-call deadlines (spec §6.1, commit 1) live at the engine call site,
// not in this client. Each vmmd RPC has a different spec budget (5s for
// WAKING, 30s for COLD_BOOTING, 10s for Destroy) and the engine wraps
// the call with the appropriate context.WithTimeout; centralising
// deadlines here would either over-budget (every RPC gets the largest
// budget) or under-budget (every RPC gets the smallest). Leave the
// client transport-only.
//
// Legacy entrypoint kept for source compatibility with existing
// callers and tests; production code should call DialVMMContext so the
// caller's context controls the dial.
func DialVMM(socketPath string) (*VMMClient, error) {
	return DialVMMContext(context.Background(), socketPath, nil)
}

// DialVMMContext opens a lazy gRPC connection to vmmd. tlsCfg is
// required for tcp/dns targets (issue #95); nil tlsCfg is fine for the
// single-box unix default. Issue #120: the dial routes through
// pkg/overlay so the cross-box dial primitive lives in one place.
// wire.DialNode is the underlying transport; overlay.DialNode
// is the per-compute-node wrapper that ADR-025 axis 3 promises.
//
// The router keeps one connection per node for as long as the node keeps its
// address, so the connection itself must notice a machine that vanished and
// find it again soon after it is back: DialNode, not gRPC's defaults, which
// wait up to two minutes between attempts.
func DialVMMContext(ctx context.Context, target string, tlsCfg *tls.Config) (*VMMClient, error) {
	if target == "" {
		return nil, errors.New("sched: empty vmmd target")
	}
	conn, err := overlay.DialNode(ctx, overlay.New(target), tlsCfg)
	if err != nil {
		return nil, fmt.Errorf("sched: dial vmmd %q: %w", target, err)
	}
	return &VMMClient{conn: conn, cli: vmmdpb.NewVmmdClient(conn)}, nil
}

// NewVMMClient wraps an already-dialed connection (used by bufconn tests).
func NewVMMClient(conn *grpc.ClientConn) *VMMClient {
	return &VMMClient{conn: conn, cli: vmmdpb.NewVmmdClient(conn)}
}

// Close releases the underlying connection.
func (c *VMMClient) Close() error {
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *VMMClient) CreateColdBoot(ctx context.Context, instance string, app AppSpec) (*WakeOutcome, error) {
	if err := c.requireImageHealthcheckSupport(ctx, app); err != nil {
		return nil, err
	}
	if err := c.requireSecretAliasSupport(ctx, app); err != nil {
		return nil, err
	}
	if err := c.requireAppVolumeSupport(ctx, app); err != nil {
		return nil, err
	}
	// issue #517: lift correlation fields (wake_id, app_id, etc.)
	// from the engine's bootCtx onto both the gRPC outbound
	// metadata (for vmmd's slog correlation) and the proto
	// field (for codegen-visible contracts). The metadata reader
	// in vmmdgrpc.Logs consults MD as the runtime source; the
	// proto field is the documentation seam.
	fields, _ := wire.FromContext(ctx)
	// A boot without wake correlation (the deploy prime) still names its
	// app, deployment and instance: vmmd reads the deployment from this
	// metadata, records a worker deployment as proven by it (ADR-20261018101500)
	// and lets the booting guest register its secret-reload process (ADR-508).
	// Wake events stay keyed on the wake id, which is not filled in here.
	if fields.AppID == "" {
		fields.AppID = app.AppID
	}
	if fields.DeploymentID == "" {
		fields.DeploymentID = app.DeploymentID
	}
	if fields.InstanceID == "" {
		fields.InstanceID = instance
	}
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	boot := c.cli.CreateColdBoot
	if app.RehearsalRunID != "" {
		boot = c.cli.CreateRehearsalColdBoot
	}
	resp, err := boot(ctx, &vmmdpb.CreateColdBootRequest{
		Instance:  instance,
		App:       app.toProto(),
		Plan:      string(app.Plan),
		AccountId: app.AccountID,
		WakeId:    fields.WakeID,
	})
	if err != nil {
		return nil, liftErr(err)
	}
	if err := c.confirmRehearsalNetwork(ctx, app, instance, resp); err != nil {
		return nil, err
	}
	if err := c.confirmEnvironmentBranchContainment(ctx, app, instance, resp); err != nil {
		return nil, err
	}
	if err := c.confirmSecretAliasSupport(ctx, app, instance, resp.GetSupportsSecretAliases()); err != nil {
		return nil, err
	}
	if err := c.confirmImageHealthcheck(ctx, app, instance, resp, false); err != nil {
		return nil, err
	}
	return outcomeFromProto(resp), nil
}

// JobColdBoot starts one claimed job task through vmmd. The job path is kept
// separate from AppSpec because it has no readiness probe or snapshot shape.
func (c *VMMClient) JobColdBoot(ctx context.Context, spec JobVmmSpec) (JobVmmResult, error) {
	var execution *vmmdpb.EnvironmentQualificationExecution
	if spec.QualificationExecution != nil {
		encoded, err := qualificationwire.ExecutionToProto(*spec.QualificationExecution)
		if err != nil {
			return JobVmmResult{}, err
		}
		execution = encoded
		ctx, err = qualificationOutgoing(ctx, *spec.QualificationExecution)
		if err != nil {
			return JobVmmResult{}, err
		}
	} else {
		fields, _ := wire.FromContext(ctx)
		ctx = wire.WithCorrelationOutgoing(ctx, fields)
	}
	request := &vmmdpb.JobColdBootRequest{
		Instance:               spec.InstanceID,
		AccountId:              spec.AccountID,
		NodeId:                 spec.NodeID,
		Plan:                   string(spec.Plan),
		RunId:                  spec.RunID,
		TaskIndex:              int32(spec.TaskIndex),
		ImageRef:               spec.ImageRef,
		KernelKey:              spec.KernelKey,
		BaseKey:                spec.BaseKey,
		Command:                append([]string(nil), spec.Command...),
		Env:                    spec.Env,
		VcpuCount:              int32(spec.VcpuCount),
		MemSizeMib:             int32(spec.RAMMB),
		TaskTimeoutSec:         int32(spec.TaskTimeoutSec),
		LeaseToken:             spec.LeaseToken,
		QualificationExecution: execution,
		SealedEnv:              sealedSecretsToProto(spec.SealedEnvEntries),
		Volumes:                jobVolumesToProto(spec.Volumes),
		SecretsAppId:           spec.SecretsAppID,
	}
	request.ImageProcess, request.ProcessUser, request.ProcessWorkdir = spec.ImageProcess, spec.ProcessUser, spec.ProcessWorkdir
	if in := spec.Interactive; in != nil {
		request.Interactive = &vmmdpb.JobInteractiveAttach{Tty: in.TTY,
			AttachTokenSha256: append([]byte(nil), in.TokenSHA256...), AttachTimeoutSeconds: int32(in.AttachTimeoutSec)}
	}
	var resp *vmmdpb.JobColdBootResponse
	var err error
	if spec.StartHeld {
		resp, err = c.cli.JobColdBootHeld(ctx, request)
	} else {
		resp, err = c.cli.JobColdBoot(ctx, request)
	}
	if err != nil {
		return JobVmmResult{}, liftErr(err)
	}
	if resp.GetStartHeld() != spec.StartHeld {
		return JobVmmResult{}, fmt.Errorf("sched: vmmd job held-start contract mismatch: requested=%t returned=%t", spec.StartHeld, resp.GetStartHeld())
	}
	return JobVmmResult{InstanceID: resp.GetInstance(), NodeID: resp.GetNodeId(), Netns: resp.GetNetns(),
		HostIP: resp.GetHostIp(), GuestUID: int(resp.GetGuestUid()), StartHeld: resp.GetStartHeld(),
		Interactive: resp.GetInteractive(), ImageProcess: resp.GetImageProcess()}, nil
}

func sealedSecretsToProto(entries []fcvm.SealedEnvEntry) []*vmmdpb.SealedSecret {
	if len(entries) == 0 {
		return nil
	}
	out := make([]*vmmdpb.SealedSecret, 0, len(entries))
	for _, entry := range entries {
		out = append(out, &vmmdpb.SealedSecret{Key: entry.Key, Ciphertext: entry.Ciphertext, SourceKey: entry.SourceKey, SecretScope: entry.Scope})
	}
	return out
}

func (c *VMMClient) ReleaseJobStart(ctx context.Context, spec JobStartSpec) error {
	fields, _ := wire.FromContext(ctx)
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	resp, err := c.cli.ReleaseJobStart(ctx, &vmmdpb.ReleaseJobStartRequest{Instance: spec.InstanceID})
	if err != nil {
		return liftErr(err)
	}
	if resp.GetInstance() != spec.InstanceID || !resp.GetReleased() {
		return fmt.Errorf("sched: vmmd job start release contract mismatch")
	}
	return nil
}

// ExecuteExecution sends one request to an already restored disposable VM.
// The vmmd side owns teardown; this wrapper only carries the bounded result
// back into the scheduler's execution protocol type.
func (c *VMMClient) ExecuteExecution(ctx context.Context, instance string, req executionproto.Request) (executionproto.Result, error) {
	var zero executionproto.Result
	if c == nil || c.cli == nil {
		return zero, errors.New("sched: nil vmmd execution client")
	}
	fields, _ := wire.FromContext(ctx)
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	resp, err := c.cli.ExecuteExecution(ctx, &vmmdpb.ExecuteExecutionRequest{
		Profile:             string(req.Profile),
		Instance:            instance,
		Version:             uint32(req.Version),
		ExecutionId:         req.ExecutionID,
		Runtime:             string(req.Runtime),
		Source:              req.Source,
		Entrypoint:          req.Entrypoint,
		Files:               executionFilesToProto(req.Files),
		OutputFiles:         append([]string(nil), req.OutputFiles...),
		Input:               append([]byte(nil), req.Input...),
		EnvironmentId:       req.EnvironmentID,
		ExecutionClass:      string(req.Class),
		TimeoutMs:           int32(req.TimeoutMS),
		MaxOutputBytes:      int32(req.MaxOutput),
		NetworkMode:         string(req.NetworkMode),
		OutboundEnabled:     req.OutboundEnabled,
		PrivateFileManifest: executionFileManifestBytes(req), MaxArtifactBytes: req.MaxArtifactBytes,
	}, grpc.MaxCallRecvMsgSize(executionproto.MaxFrameBytes))
	if err != nil {
		return zero, liftErr(err)
	}
	return executionResultFromResponse(resp), nil
}

// ExecuteExecutionWithOutput sends one request over vmmd's additive
// server-streaming RPC and forwards each bounded output chunk to receive.
// Older vmmd nodes return Unimplemented; callers can fall back to the unary
// ExecuteExecution method without changing the execution contract.
func (c *VMMClient) ExecuteExecutionWithOutput(ctx context.Context, instance string, req executionproto.Request, receive executionproto.OutputReceiver) (executionproto.Result, error) {
	var zero executionproto.Result
	if c == nil || c.cli == nil {
		return zero, errors.New("sched: nil vmmd execution client")
	}
	fields, _ := wire.FromContext(ctx)
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	call := c.cli.ExecuteExecutionStream
	if req.UsesFileTransport() {
		call = c.cli.ExecuteExecutionFiles
	}
	stream, err := call(ctx, &vmmdpb.ExecuteExecutionRequest{
		Profile:             string(req.Profile),
		Instance:            instance,
		Version:             uint32(req.Version),
		ExecutionId:         req.ExecutionID,
		Runtime:             string(req.Runtime),
		Source:              req.Source,
		Entrypoint:          req.Entrypoint,
		Files:               executionFilesToProto(req.Files),
		OutputFiles:         append([]string(nil), req.OutputFiles...),
		Input:               append([]byte(nil), req.Input...),
		EnvironmentId:       req.EnvironmentID,
		ExecutionClass:      string(req.Class),
		TimeoutMs:           int32(req.TimeoutMS),
		MaxOutputBytes:      int32(req.MaxOutput),
		NetworkMode:         string(req.NetworkMode),
		OutboundEnabled:     req.OutboundEnabled,
		PrivateFileManifest: executionFileManifestBytes(req), MaxArtifactBytes: req.MaxArtifactBytes,
	}, grpc.MaxCallRecvMsgSize(executionproto.MaxFrameBytes))
	if err != nil {
		return zero, liftErr(err)
	}
	var result executionproto.Result
	for {
		event, recvErr := stream.Recv()
		if errors.Is(recvErr, io.EOF) {
			return zero, errors.New("sched: execution stream ended before terminal result")
		}
		if recvErr != nil {
			return zero, liftErr(recvErr)
		}
		if event == nil {
			return zero, errors.New("sched: execution stream returned a nil event")
		}
		if output := event.GetOutput(); output != nil {
			streamName := output.GetStream()
			if streamName != "stdout" && streamName != "stderr" {
				return zero, errors.New("sched: execution stream returned an invalid output stream")
			}
			chunk := output.GetChunk()
			if len(result.Stdout)+len(result.Stderr)+len(chunk) > req.MaxOutput {
				return zero, executionproto.ErrOutputLimitExceeded
			}
			if streamName == "stdout" {
				result.Stdout = append(result.Stdout, chunk...)
			} else {
				result.Stderr = append(result.Stderr, chunk...)
			}
			if receive != nil {
				if err := receive(ctx, streamName, chunk); err != nil {
					return zero, err
				}
			}
			continue
		}
		if terminal := event.GetTerminal(); terminal != nil {
			result = mergeExecutionResponse(result, terminal)
			if err := result.Validate(req.MaxOutput); err != nil {
				return zero, err
			}
			return result, nil
		}
		return zero, errors.New("sched: execution stream returned an empty event")
	}
}

// ExecuteExecutionWithBroker uses vmmd's full-duplex Runs stream. Assertions
// are passed directly to the configured host relay and never copied into the
// execution response or guest protocol.
func (c *VMMClient) ExecuteExecutionWithBroker(ctx context.Context, instance string, req executionproto.Request, receive executionproto.OutputReceiver, relay ExecutionOutboundRelay) (executionproto.Result, error) {
	var zero executionproto.Result
	if c == nil || c.cli == nil {
		return zero, errors.New("sched: nil vmmd execution client")
	}
	if !req.OutboundEnabled {
		return zero, errors.New("sched: outbound broker stream requires an explicit Runs integration grant")
	}
	fields, _ := wire.FromContext(ctx)
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	stream, err := c.cli.ExecuteExecutionBrokerStream(ctx, grpc.MaxCallRecvMsgSize(executionproto.MaxFrameBytes), grpc.MaxCallSendMsgSize(executionproto.MaxFrameBytes))
	if err != nil {
		return zero, liftErr(err)
	}
	defer func() { _ = stream.CloseSend() }()
	start := &vmmdpb.ExecuteExecutionRequest{
		Profile: string(req.Profile), Instance: instance, Version: uint32(req.Version),
		ExecutionId: req.ExecutionID, Runtime: string(req.Runtime), Source: req.Source,
		Entrypoint: req.Entrypoint, Files: executionFilesToProto(req.Files),
		OutputFiles: append([]string(nil), req.OutputFiles...), Input: append([]byte(nil), req.Input...),
		EnvironmentId: req.EnvironmentID, ExecutionClass: string(req.Class), TimeoutMs: int32(req.TimeoutMS), MaxOutputBytes: int32(req.MaxOutput), NetworkMode: string(req.NetworkMode),
		OutboundEnabled:     req.OutboundEnabled,
		PrivateFileManifest: executionFileManifestBytes(req), MaxArtifactBytes: req.MaxArtifactBytes,
	}
	if err := stream.Send(&vmmdpb.ExecuteExecutionBrokerRequest{Frame: &vmmdpb.ExecuteExecutionBrokerRequest_Start{Start: start}}); err != nil {
		return zero, liftErr(err)
	}
	var result executionproto.Result
	for {
		event, recvErr := stream.Recv()
		if errors.Is(recvErr, io.EOF) {
			return zero, errors.New("sched: execution broker stream ended before terminal result")
		}
		if recvErr != nil {
			return zero, liftErr(recvErr)
		}
		if event == nil {
			return zero, errors.New("sched: execution broker stream returned a nil event")
		}
		switch frame := event.GetFrame().(type) {
		case *vmmdpb.ExecuteExecutionBrokerEvent_Output:
			output := frame.Output
			streamName := output.GetStream()
			if streamName != "stdout" && streamName != "stderr" {
				return zero, errors.New("sched: execution broker stream returned an invalid output stream")
			}
			chunk := output.GetChunk()
			if len(result.Stdout)+len(result.Stderr)+len(chunk) > req.MaxOutput {
				return zero, executionproto.ErrOutputLimitExceeded
			}
			if streamName == "stdout" {
				result.Stdout = append(result.Stdout, chunk...)
			} else {
				result.Stderr = append(result.Stderr, chunk...)
			}
			if receive != nil {
				if err := receive(ctx, streamName, chunk); err != nil {
					return zero, err
				}
			}
		case *vmmdpb.ExecuteExecutionBrokerEvent_OutboundCall:
			call := frame.OutboundCall
			if relay == nil || call.GetExecutionIdentity() == "" {
				return zero, errors.New("sched: execution outbound relay is not configured")
			}
			request := executionproto.OutboundRequest{
				ID: call.GetId(), IntegrationID: call.GetIntegrationId(), Method: call.GetMethod(),
				Path: call.GetPath(), Body: append([]byte(nil), call.GetBody()...),
			}
			if err := request.Validate(); err != nil {
				return zero, errors.New("sched: vmmd sent an invalid outbound call")
			}
			response, callErr := relay.Call(ctx, request, call.GetExecutionIdentity())
			if callErr != nil {
				return zero, callErr
			}
			if response.ID == 0 {
				response.ID = request.ID
			}
			if response.ID != request.ID || response.Validate() != nil {
				return zero, errors.New("sched: outbound relay returned an invalid response")
			}
			if err := stream.Send(&vmmdpb.ExecuteExecutionBrokerRequest{Frame: &vmmdpb.ExecuteExecutionBrokerRequest_OutboundResponse{
				OutboundResponse: &vmmdpb.ExecuteExecutionOutboundResponse{
					Id: response.ID, Status: int32(response.Status), Headers: cloneOutboundHeaders(response.Headers), Body: append([]byte(nil), response.Body...),
				},
			}}); err != nil {
				return zero, liftErr(err)
			}
		case *vmmdpb.ExecuteExecutionBrokerEvent_Terminal:
			result = mergeExecutionResponse(result, frame.Terminal)
			if err := result.Validate(req.MaxOutput); err != nil {
				return zero, err
			}
			return result, nil
		default:
			return zero, errors.New("sched: execution broker stream returned an empty event")
		}
	}
}

func executionResultFromResponse(resp *vmmdpb.ExecuteExecutionResponse) executionproto.Result {
	return mergeExecutionResponse(executionproto.Result{}, resp)
}

func mergeExecutionResponse(result executionproto.Result, resp *vmmdpb.ExecuteExecutionResponse) executionproto.Result {
	result.Status = api.ExecutionStatus(resp.GetStatus())
	for _, artifact := range resp.GetArtifacts() {
		result.Artifacts = append(result.Artifacts, api.ExecutionArtifact{Name: artifact.GetName(), SizeBytes: int(artifact.GetSizeBytes()), SHA256: artifact.GetSha256(), Content: append([]byte{}, artifact.GetContent()...), FileID: artifact.GetFileId()})
	}
	result.Result = append([]byte(nil), resp.GetResult()...)
	result.OutputTruncated = resp.GetOutputTruncated()
	result.FailureCode = resp.GetFailureCode()
	result.FailureMessage = resp.GetFailureMessage()
	result.Stdout = append(result.Stdout, resp.GetStdout()...)
	result.Stderr = append(result.Stderr, resp.GetStderr()...)
	result.Usage = api.ExecutionUsage{
		WallTimeMS:   resp.GetWallTimeMs(),
		CPUTimeMS:    resp.GetCpuTimeMs(),
		PeakMemoryMB: int(resp.GetPeakMemoryMb()),
	}
	if exitCode := resp.GetExitCode(); exitCode != nil {
		value := int(exitCode.GetValue())
		result.ExitCode = &value
	}
	return result
}

// WaitJobExit waits for the guest supervisor's terminal receipt. The caller
// owns the task deadline on ctx; vmmd also applies its own bounded fallback.
func (c *VMMClient) WaitJobExit(ctx context.Context, spec JobExitSpec) (JobExitResult, error) {
	resp, err := c.cli.WaitJobExit(ctx, &vmmdpb.WaitJobExitRequest{Instance: spec.InstanceID})
	if err != nil {
		return JobExitResult{}, liftErr(err)
	}
	return JobExitResult{
		ExitCode:           int(resp.GetExitCode()),
		ErrorClass:         resp.GetErrorClass(),
		Signal:             int(resp.GetSignal()),
		FinishedAtUnixNano: resp.GetFinishedAtUnixNano(),
		LeaseToken:         resp.GetLeaseToken(),
		OutputManifest:     json.RawMessage(resp.GetOutputManifestJson()),
	}, nil
}

func (c *VMMClient) CreateFromSnapshot(ctx context.Context, instance string, app AppSpec, snap SnapshotRef) (*WakeOutcome, error) {
	return c.createFromSnapshot(ctx, instance, app, snap, false)
}

// CreatePausedFromSnapshot restores a snapshot into vmmd's resident warm pool
// without resuming guest execution. It is an additive capability so older
// scheduler fakes and vmmd nodes can continue serving ordinary wakes.
func (c *VMMClient) CreatePausedFromSnapshot(ctx context.Context, instance string, app AppSpec, snap SnapshotRef) (*WakeOutcome, error) {
	return c.createFromSnapshot(ctx, instance, app, snap, true)
}

func (c *VMMClient) createFromSnapshot(ctx context.Context, instance string, app AppSpec, snap SnapshotRef, keepPaused bool) (*WakeOutcome, error) {
	if err := c.requireImageHealthcheckSupport(ctx, app); err != nil {
		return nil, err
	}
	if err := c.requireSecretAliasSupport(ctx, app); err != nil {
		return nil, err
	}
	if err := c.requireAppVolumeSupport(ctx, app); err != nil {
		return nil, err
	}
	// issue #517: see CreateColdBoot above for the rationale.
	fields, _ := wire.FromContext(ctx)
	if keepPaused && app.WakeID != "" {
		fields.WakeID, fields.AppID, fields.InstanceID, fields.DeploymentID = app.WakeID, app.AppID, instance, app.DeploymentID
	}
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	boot := c.cli.CreateFromSnapshot
	if app.RehearsalRunID != "" {
		boot = c.cli.CreateRehearsalFromSnapshot
	}
	resp, err := boot(ctx, &vmmdpb.CreateFromSnapshotRequest{
		Instance:  instance,
		App:       app.toProto(),
		Plan:      string(app.Plan),
		AccountId: app.AccountID,
		Snapshot: &vmmdpb.SnapshotRef{
			DeploymentId:      snap.DeploymentID,
			VmstatePath:       snap.VMStatePath,
			FcVersion:         snap.FCVersion,
			StorageKey:        snap.StorageKey,
			VmstateStorageKey: snap.VMStateStorageKey,
			Networkless:       snap.Networkless,
			MemBytes:          snap.MemBytes,
			CaptureId:         snap.CaptureID,
			SealedKey:         []byte(snap.SealedKey),
			SealedCache:       snap.SealedCache,
		},
		WakeId:     fields.WakeID,
		KeepPaused: keepPaused,
	})
	if err != nil {
		return nil, liftErr(err)
	}
	if err := c.confirmRehearsalNetwork(ctx, app, instance, resp); err != nil {
		return nil, err
	}
	if err := c.confirmEnvironmentBranchContainment(ctx, app, instance, resp); err != nil {
		return nil, err
	}
	if err := c.confirmSecretAliasSupport(ctx, app, instance, resp.GetSupportsSecretAliases()); err != nil {
		return nil, err
	}
	if err := c.confirmImageHealthcheck(ctx, app, instance, resp, keepPaused); err != nil {
		return nil, err
	}
	return outcomeFromProto(resp), nil
}

func (c *VMMClient) PauseAndSnapshot(ctx context.Context, instance, vmstatePath, storageKey, vmstateStorageKey string, beforeCheckpoint bool) (SnapshotBytes, error) {
	resp, err := c.cli.PauseAndSnapshot(ctx, &vmmdpb.PauseAndSnapshotRequest{
		Instance:          instance,
		VmstatePath:       vmstatePath,
		StorageKey:        storageKey,
		VmstateStorageKey: vmstateStorageKey,
		BeforeCheckpoint:  beforeCheckpoint,
	})
	if err != nil {
		return SnapshotBytes{}, liftErr(err)
	}
	if beforeCheckpoint && !resp.GetBeforeCheckpointCompleted() {
		return SnapshotBytes{}, fmt.Errorf("vmmd did not confirm before_checkpoint callback")
	}
	return snapshotBytesFromProto(resp, instance, storageKey, vmstateStorageKey)
}

// PauseAndSnapshotSealed is PauseAndSnapshot for a snapshot sealed at the
// source (ADR-20261110210000 slice 3d-3): vmmd publishes only encrypted twins
// and returns the capture key sealed to the capture recipient. captureID is
// the capture token of storageKey.
func (c *VMMClient) PauseAndSnapshotSealed(ctx context.Context, instance, storageKey, vmstateStorageKey string, beforeCheckpoint bool, captureID string) (SnapshotBytes, error) {
	resp, err := c.cli.PauseAndSnapshot(ctx, &vmmdpb.PauseAndSnapshotRequest{
		Instance:          instance,
		StorageKey:        storageKey,
		VmstateStorageKey: vmstateStorageKey,
		BeforeCheckpoint:  beforeCheckpoint,
		SealCaptureId:     captureID,
	})
	if err != nil {
		return SnapshotBytes{}, liftErr(err)
	}
	if beforeCheckpoint && !resp.GetBeforeCheckpointCompleted() {
		return SnapshotBytes{}, fmt.Errorf("vmmd did not confirm before_checkpoint callback")
	}
	if len(resp.GetSealedKey()) == 0 {
		// An older vmmd ignored seal_capture_id and published plaintext.
		return SnapshotBytes{}, errors.New("sched: vmmd did not seal the snapshot")
	}
	b, err := snapshotBytesFromProto(resp, instance, storageKey, vmstateStorageKey)
	if err != nil {
		return SnapshotBytes{}, err
	}
	b.SealedKey, b.SealCaptureID = resp.GetSealedKey(), captureID
	return b, nil
}

// WarmSnapshot (issue #470 / PR #470-FU-A) wraps the new
// vmmdgrpc.WarmSnapshot RPC. Forwards over gRPC to the
// generated client and lifts the typed response into
// SnapshotBytes. The instance + storage keys are required fields
// — see vmmdgrpc.server.WarmSnapshot for the wire validation.
func (c *VMMClient) WarmSnapshot(ctx context.Context, instance, storageKey, vmstateStorageKey string) (SnapshotBytes, error) {
	resp, err := c.cli.WarmSnapshot(ctx, &vmmdpb.WarmSnapshotRequest{
		Instance:          instance,
		StorageKey:        storageKey,
		VmstateStorageKey: vmstateStorageKey,
	})
	if err != nil {
		return SnapshotBytes{}, liftErr(err)
	}
	return snapshotBytesFromProto(resp, instance, storageKey, vmstateStorageKey)
}

func snapshotBytesFromProto(resp *vmmdpb.SnapshotResponse, instance, storageKey, vmstateStorageKey string) (SnapshotBytes, error) {
	capture, err := runtimeadmission.CheckSnapshotResponse(resp, instance, storageKey, vmstateStorageKey)
	if err != nil {
		return SnapshotBytes{}, fmt.Errorf("vmmd returned invalid native snapshot evidence: %w", err)
	}
	return SnapshotBytes{MemBytes: resp.MemBytes, VMStateBytes: resp.VmstateBytes, StoredBytes: resp.StoredBytes, Capture: capture}, nil
}

// WarmSnapshotSealed is WarmSnapshot for an ADR-733 crash capture on a
// remote backend: vmmd publishes only encrypted twins and returns the
// capture key sealed to the fleet recipient.
func (c *VMMClient) WarmSnapshotSealed(ctx context.Context, instance, storageKey, vmstateStorageKey, captureID string) (SnapshotBytes, []byte, error) {
	resp, err := c.cli.WarmSnapshot(ctx, &vmmdpb.WarmSnapshotRequest{
		Instance:          instance,
		StorageKey:        storageKey,
		VmstateStorageKey: vmstateStorageKey,
		SealCaptureId:     captureID,
	})
	if err != nil {
		return SnapshotBytes{}, nil, liftErr(err)
	}
	if len(resp.GetSealedKey()) == 0 {
		// An older vmmd ignored seal_capture_id and published plaintext.
		return SnapshotBytes{}, nil, errors.New("sched: vmmd did not seal the crash capture")
	}
	return SnapshotBytes{MemBytes: resp.GetMemBytes(), VMStateBytes: resp.GetVmstateBytes(), StoredBytes: resp.GetStoredBytes()}, resp.GetSealedKey(), nil
}

// ResumeWarmInstance wraps the additive vmmd RPC used when the scheduler
// promotes a paused warm-pool row into serving capacity.
func (c *VMMClient) ResumeWarmInstance(ctx context.Context, instance string) error {
	if _, err := c.cli.ResumeWarmInstance(ctx, &vmmdpb.ResumeWarmInstanceRequest{Instance: instance}); err != nil {
		return liftErr(err)
	}
	return nil
}

// FreezeReport is vmmd's account of one freeze (ADR-1151): how long the
// pause and the optional memory reclaim took, and the VM cgroup's resident
// bytes before and after reclaim (equal without reclaim, zero when vmmd could
// not read the cgroup or the instance was already frozen).
type FreezeReport struct {
	Pause               time.Duration
	Reclaim             time.Duration
	ResidentBytesBefore int64
	ResidentBytesAfter  int64
}

// FreezeInstance wraps vmmd's FreezeInstance RPC (ADR-1151). reclaim asks
// vmmd to also reclaim the VM's memory; ADR-1151 sets it only under memory
// pressure. vmmd refuses an ineligible instance (instance_not_freezable) or
// one serving a request (instance_busy) with FailedPrecondition.
func (c *VMMClient) FreezeInstance(ctx context.Context, instance string, reclaim bool) (FreezeReport, error) {
	resp, err := c.cli.FreezeInstance(ctx, &vmmdpb.FreezeInstanceRequest{Instance: instance, Reclaim: reclaim})
	if err != nil {
		return FreezeReport{}, liftErr(err)
	}
	return FreezeReport{
		Pause:               time.Duration(resp.GetPauseMicros()) * time.Microsecond,
		Reclaim:             time.Duration(resp.GetReclaimMicros()) * time.Microsecond,
		ResidentBytesBefore: resp.GetResidentBytesBefore(),
		ResidentBytesAfter:  resp.GetResidentBytesAfter(),
	}, nil
}

// ThawInstance wraps vmmd's ThawInstance RPC (ADR-1151). The result reports
// the work vmmd confirmed; a caller must not route to a thaw that did not
// confirm the work it asked for.
func (c *VMMClient) ThawInstance(ctx context.Context, instance string, req ThawRequest) (ThawResult, error) {
	resp, err := c.cli.ThawInstance(ctx, &vmmdpb.ThawInstanceRequest{
		Instance:                 instance,
		ImageHealthcheckRequired: req.ImageHealthcheckRequired,
		RunAfterRestore:          req.RunAfterRestore,
	})
	if err != nil {
		return ThawResult{}, liftErr(err)
	}
	return ThawResult{HealthcheckVerified: resp.GetImageHealthcheckVerified(), AfterRestoreRan: resp.GetAfterRestoreRan()}, nil
}

// FrameworkReady implements VMM. The wire RPC's NotFound return
// (instance not live on this vmmd) is lifted to a structured gRPC
// status error so the cmd/vmmd DGRAM listener can classify it as
// "expected" (a stale DGRAM racing a wake-park cycle) and log at
// Warn instead of Error. Other errors are returned verbatim.
func (c *VMMClient) FrameworkReady(ctx context.Context, instance string, warmupMs int64) error {
	if _, err := c.cli.FrameworkReady(ctx, &vmmdpb.FrameworkReadyRequest{
		Instance: instance,
		WarmupMs: warmupMs,
	}); err != nil {
		return liftErr(err)
	}
	return nil
}

func (c *VMMClient) Destroy(ctx context.Context, instance string) error {
	fields, _ := wire.FromContext(ctx)
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	// The idempotent stop must reach the successor even while a cached
	// channel reconnects after daemon death. Keep the caller's cleanup budget.
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, wire.DefaultGRPCDeadline())
		defer cancel()
	}
	if _, err := c.cli.Destroy(ctx, &vmmdpb.DestroyRequest{Instance: instance}, grpc.WaitForReady(true)); err != nil {
		return liftErr(err)
	}
	return nil
}

// StopInstance implements VMM (M-2 / ADR-138 §Decision 1). Wire is
// the vmmdpb.StopInstance RPC (regenerated in commit 5). The signal
// value is a POSIX signal number (0 = use manifest StopSignal,
// defaulting to SIGTERM); grace is the upper bound on clean-shutdown
// wait in seconds (0 = immediate SIGKILL, the legacy Destroy shape).
// Returns the vmmd-side StopInstanceOutcome so Engine.StopInstance
// (commit 6) can decide whether to record lifecycle_failure_reason
// = clean_exit vs killed_after_grace.
func (c *VMMClient) StopInstance(ctx context.Context, instance string, signal int32, graceSeconds int32) (*StopInstanceOutcome, error) {
	resp, err := c.cli.StopInstance(ctx, &vmmdpb.StopInstanceRequest{
		Instance:     instance,
		Signal:       signal,
		GracePeriodS: graceSeconds,
	})
	if err != nil {
		return nil, liftErr(err)
	}
	return &StopInstanceOutcome{
		Instance:       resp.Instance,
		ExitCode:       resp.ExitCode,
		KillSignalSent: resp.KillSignalSent,
	}, nil
}

// UpdateEgressAllowlist implements VMM. The wire is a repeated
// string of CIDR literals; vmmd partitions by family. Empty
// list is valid (clears the per-app rule on vmmd's side, flips
// the chain policy back to accept). The call is best-effort: a
// gRPC Unavailable / Internal surfaces as a typed error; the
// caller (egress_drift subscriber) logs and drops so a single
// bad patch never blocks the loop. Idempotent on the vmmd side
// — redelivered identical allowlist is a no-op (set-equal
// short-circuit).
func (c *VMMClient) UpdateEgressAllowlist(ctx context.Context, appID string, allowlist []netip.Prefix, egressPorts []int) error {
	// netip.Prefix → wire string round-trip. Use prefix.String()
	// for canonical form (Masked() already applied at parse time
	// upstream in apid's validateUpdateApp, so the renderer's
	// partition by prefix.Addr().Is4() works unchanged). Nil
	// allowlist → nil slice on the wire (vmmd treats nil and
	// empty identically: clear the rule).
	ss := make([]string, 0, len(allowlist))
	for _, p := range allowlist {
		ss = append(ss, p.String())
	}
	if _, err := c.cli.UpdateEgressAllowlist(ctx, &vmmdpb.UpdateEgressAllowlistRequest{
		AppId:           appID,
		EgressAllowlist: ss,
		EgressPorts:     egressPortsToWire(egressPorts),
		EgressPortsSet:  true,
	}); err != nil {
		return liftErr(err)
	}
	return nil
}

// UpdateAppEgressPolicy sends a complete revisioned projection. An old node
// refuses the distinct RPC, and a missing or mismatched acknowledgment fails.
func (c *VMMClient) UpdateAppEgressPolicy(ctx context.Context, appID string, revision int64, allowlist []netip.Prefix, ports []int) error {
	wirePorts := make([]uint32, len(ports))
	for i, port := range ports {
		if _, forbidden := api.TenantEgressForbiddenPort(port); port < 1 || port > 65535 || forbidden {
			return fmt.Errorf("invalid revisioned egress policy port")
		}
		wirePorts[i] = uint32(port)
	}
	ss := make([]string, len(allowlist))
	for i, prefix := range allowlist {
		ss[i] = prefix.String()
	}
	ack, err := c.cli.UpdateAppEgressPolicy(ctx, &vmmdpb.UpdateAppEgressPolicyRequest{AppId: appID, Revision: revision, EgressAllowlist: ss, EgressPorts: wirePorts})
	if err != nil {
		return liftErr(err)
	}
	if ack.GetRevision() != revision {
		return fmt.Errorf("vmmd egress acknowledgment does not match requested revision")
	}
	return nil
}

// UpdateAppCPULimit pushes a validated, complete app CPU quota to vmmd. The
// gRPC operation updates live host cgroups without guest restart; RAM and vCPU
// topology remain cold-boot attributes.
func (c *VMMClient) UpdateAppCPULimit(ctx context.Context, appID string, revision int64, cpuMillicores int) error {
	if _, err := c.cli.UpdateAppCPULimit(ctx, &vmmdpb.UpdateAppCPULimitRequest{
		AppId:         appID,
		CpuMillicores: int32(cpuMillicores),
		Revision:      revision,
	}); err != nil {
		return liftErr(err)
	}
	return nil
}

// UpdatePrivateNetwork applies the provider-verified private destination set
// to all live instances of an app on this vmmd.
func (c *VMMClient) UpdatePrivateNetwork(ctx context.Context, appID string, cidrs []netip.Prefix) error {
	return c.updatePrivateNetwork(ctx, appID, "", netip.Addr{}, cidrs, nil, nil)
}

func (c *VMMClient) UpdatePrivateNetworkWithPolicy(ctx context.Context, appID string, cidrs, allowedCIDRs []netip.Prefix) error {
	return c.updatePrivateNetwork(ctx, appID, "", netip.Addr{}, cidrs, allowedCIDRs, nil)
}

func (c *VMMClient) UpdatePrivateNetworkWithFirewall(ctx context.Context, appID string, cidrs, allowedCIDRs []netip.Prefix, rules []api.PrivateNetworkFirewallRule) error {
	return c.updatePrivateNetwork(ctx, appID, "", netip.Addr{}, cidrs, allowedCIDRs, rules)
}

func (c *VMMClient) UpdatePrivateNetworkAttachment(ctx context.Context, appID, networkID string, address netip.Addr, cidrs []netip.Prefix) error {
	return c.updatePrivateNetwork(ctx, appID, networkID, address, cidrs, nil, nil)
}

// UpdatePrivateNetworkAttachmentWithPolicy applies the private side-link and
// its optional allowlist in one vmmd request. The additive method keeps older
// scheduler fakes and rolling vmmd clients source-compatible.
func (c *VMMClient) UpdatePrivateNetworkAttachmentWithPolicy(ctx context.Context, appID, networkID string, address netip.Addr, cidrs, allowedCIDRs []netip.Prefix) error {
	return c.updatePrivateNetwork(ctx, appID, networkID, address, cidrs, allowedCIDRs, nil)
}

func (c *VMMClient) UpdatePrivateNetworkAttachmentWithFirewall(ctx context.Context, appID, networkID string, address netip.Addr, cidrs, allowedCIDRs []netip.Prefix, rules []api.PrivateNetworkFirewallRule) error {
	return c.updatePrivateNetwork(ctx, appID, networkID, address, cidrs, allowedCIDRs, rules)
}

func (c *VMMClient) updatePrivateNetwork(ctx context.Context, appID, networkID string, address netip.Addr, cidrs, allowedCIDRs []netip.Prefix, rules []api.PrivateNetworkFirewallRule) error {
	ss := make([]string, 0, len(cidrs))
	for _, p := range cidrs {
		ss = append(ss, p.String())
	}
	req := &vmmdpb.UpdatePrivateNetworkRequest{
		AppId: appID, PrivateNetworkCidrs: ss, PrivateNetworkId: networkID,
	}
	for _, p := range allowedCIDRs {
		req.PrivateNetworkAllowedCidrs = append(req.PrivateNetworkAllowedCidrs, p.String())
	}
	for _, rule := range rules {
		req.PrivateNetworkFirewallRules = append(req.PrivateNetworkFirewallRules, &vmmdpb.PrivateNetworkFirewallRule{
			Direction: rule.Direction, Protocol: rule.Protocol,
			Cidrs: append([]string(nil), rule.CIDRs...), Ports: append([]string(nil), rule.Ports...),
		})
	}
	if address.IsValid() {
		req.PrivateNetworkAddress = address.String()
	}
	if _, err := c.cli.UpdatePrivateNetwork(ctx, req); err != nil {
		return liftErr(err)
	}
	return nil
}

// ReconcilePrivateNetworkFabric prepares the node-local Gregale network
// bridge. The vmmd owns the privileged host mutation; schedd only forwards
// the validated, provider-neutral identity.
func (c *VMMClient) ReconcilePrivateNetworkFabric(ctx context.Context, accountID, networkID, region string, cidr netip.Prefix) error {
	return c.reconcilePrivateNetworkFabric(ctx, accountID, networkID, region, cidr, nil, false)
}

// ReconcilePrivateNetworkFabricWithPeers applies the authoritative regional
// peer roster supplied by schedd. The legacy method above leaves this field
// unset so older callers continue using vmmd's startup-configured peers.
func (c *VMMClient) ReconcilePrivateNetworkFabricWithPeers(ctx context.Context, accountID, networkID, region string, cidr netip.Prefix, peers []netip.Addr) error {
	return c.reconcilePrivateNetworkFabric(ctx, accountID, networkID, region, cidr, peers, true)
}

// RemovePrivateNetworkFabric tears down the node-local Gregale network
// bridge. The vmmd operation is idempotent so a replayed delete notification
// is safe during scheduler or node recovery.
func (c *VMMClient) RemovePrivateNetworkFabric(ctx context.Context, accountID, networkID, region string, cidr netip.Prefix) error {
	ack, err := c.cli.RemovePrivateNetworkFabric(ctx, &vmmdpb.RemovePrivateNetworkFabricRequest{
		AccountId: accountID,
		NetworkId: networkID,
		Region:    region,
		Cidr:      cidr.String(),
	})
	if err != nil {
		return liftErr(err)
	}
	if ack == nil {
		return fmt.Errorf("vmmd remove private network fabric: empty acknowledgement")
	}
	return nil
}

func (c *VMMClient) reconcilePrivateNetworkFabric(ctx context.Context, accountID, networkID, region string, cidr netip.Prefix, peers []netip.Addr, managed bool) error {
	peerStrings := make([]string, 0, len(peers))
	for _, peer := range peers {
		peerStrings = append(peerStrings, peer.String())
	}
	ack, err := c.cli.ReconcilePrivateNetworkFabric(ctx, &vmmdpb.ReconcilePrivateNetworkFabricRequest{
		AccountId:              accountID,
		NetworkId:              networkID,
		Region:                 region,
		Cidr:                   cidr.String(),
		TransportPeerAddresses: peerStrings,
		TransportPeersManaged:  managed,
	})
	if err != nil {
		return liftErr(err)
	}
	if ack.GetReadinessSupported() && !ack.GetReady() {
		detail := strings.TrimSpace(ack.GetDetail())
		if detail == "" {
			detail = "vmmd fabric readiness probe reported not ready"
		}
		return fmt.Errorf("private network fabric not ready: %s", detail)
	}
	return nil
}

// UpdateStaticEgressIP implements VMM (ADR-119). The wire is
// the customer-supplied IPv4 (dotted-quad); empty string is
// valid (clears the per-app pin on vmmd's side, removes the
// MASQUERADE-sibling rule). The call is best-effort: a gRPC
// Unavailable / Internal surfaces as a typed error; the caller
// (egress_drift subscriber) logs and drops so a single bad
// patch never blocks the loop. Idempotent on the vmmd side —
// redelivered identical IP is a no-op (set-equal short-circuit
// — see netns.Config.AccountStaticIP equality check).
func (c *VMMClient) UpdateStaticEgressIP(ctx context.Context, accountID, appID string, ip string) error {
	if _, err := c.cli.UpdateStaticEgressIP(ctx, &vmmdpb.UpdateStaticEgressIPRequest{
		AppId:          appID,
		StaticEgressIp: ip,
	}); err != nil {
		return liftErr(err)
	}
	return nil
}

// Logs implements VMM (issue #254 / Move 4, issue #517 / PR-B).
// The returned LogStream is a thin wrapper over vmmdpb.Vmmd_LogsClient
// that decouples the VMM interface from the proto: every caller in
// pkg/sched works in the typed LogLine shape (no proto import).
//
// sinceSeq is clamped to ≥0 here so downstream callers never have
// to repeat the check; vmmd's Snapshot filters by Seq >= sinceSeq
// and a negative cursor is meaningless (it would replay from
// the oldest snapshot).
//
// sinceWrittenAt (issue #517 / PR-B acceptance #3) is the host-
// side WrittenAt lower bound on the replay page; the zero-time
// value is the "no bound" sentinel and is skipped on the wire.
func (c *VMMClient) Logs(ctx context.Context, instance string, sinceSeq int64, sinceWrittenAt time.Time, follow bool) (LogStream, error) {
	if sinceSeq < 0 {
		sinceSeq = 0
	}
	// issue #517: lift correlation fields onto the outbound gRPC
	// metadata + the new wake_id proto field. The runtime source
	// for vmmd's slog correlation is the MD; the proto field is
	// documentation / future-validation.
	fields, _ := wire.FromContext(ctx)
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	req := &vmmdpb.LogsRequest{
		Instance: instance,
		SinceSeq: sinceSeq,
		WakeId:   fields.WakeID,
		Follow:   &follow,
	}
	if !sinceWrittenAt.IsZero() {
		req.SinceWrittenAt = timestamppb.New(sinceWrittenAt)
	}
	cli, err := c.cli.Logs(ctx, req)
	if err != nil {
		return nil, liftErr(err)
	}
	return &grpcLogStream{cli: cli}, nil
}

// grpcLogStream adapts vmmdpb.Vmmd_LogsClient to the pkg/sched LogStream
// interface. The wrapper exists for two reasons:
//   - decouple the VMM interface from the proto package so engine +
//     tests don't import vmmdpb (mirrors the rest of vmmclient.go)
//   - bound the typed LogLine surface to the four fields the
//     schedd-side caller actually needs
type grpcLogStream struct {
	cli vmmdpb.Vmmd_LogsClient
}

// Recv blocks until the next frame is available or the stream ends.
// A clean vmmd-side shutdown (ring closed, ctx cancelled) surfaces
// as io.EOF; any other failure is the gRPC status lifted via
// grpcerr. The proto's timestamp fields are decoded back to time.Time
// so callers never see a *timestamppb.Timestamp.
//
// On a gap frame (issue #517 / PR-B acceptance #4) the line-frame
// fields (Seq/Stream/Line/WrittenAt) are zero and IsGap is true.
// GapToWrittenAt carries the ring's head-line WrittenAt and
// GapReason names the bound that triggered the gap, so the upstream
// consumer can surface a meaningful diagnostic without guessing.
func (s *grpcLogStream) Recv() (LogLine, error) {
	resp, err := s.cli.Recv()
	if err != nil {
		return LogLine{}, err
	}
	line := LogLine{
		Seq:       resp.GetSeq(),
		Stream:    resp.GetStream(),
		Line:      resp.GetLine(),
		Level:     resp.GetLevel(),
		IsGap:     resp.GetIsGap(),
		GapReason: resp.GetGapReason(),
	}
	if t := resp.GetWrittenAt(); t != nil {
		line.WrittenAt = t.AsTime()
	}
	if t := resp.GetGapToWrittenAt(); t != nil {
		line.GapToWrittenAt = t.AsTime()
	}
	return line, nil
}

// PrepareLiveMigration implements VMM (Tier A5 / ADR-066).
// Phase 1 of the four-phase handoff. The caller is schedd's
// migration_handoff.go; the dial target is the DYING vmmd.
// Forwards over gRPC to vmmdpb.Vmmd_PrepareLiveMigration and
// lifts the typed response into LiveMigrationPrepare. A non-OK
// gRPC status surfaces via liftErr (typed *api.Problem if vmmd
// emitted one, raw gRPC status otherwise).
func (c *VMMClient) PrepareLiveMigration(ctx context.Context, _, instanceID, snapshotStorageKey string) (LiveMigrationPrepare, error) {
	resp, err := c.cli.PrepareLiveMigration(ctx, &vmmdpb.PrepareLiveMigrationRequest{
		InstanceId:         instanceID,
		SnapshotStorageKey: snapshotStorageKey,
	})
	if err != nil {
		return LiveMigrationPrepare{}, liftErr(err)
	}
	return LiveMigrationPrepare{
		MemStorageKey:     resp.GetMemStorageKey(),
		VMStateStorageKey: resp.GetVmstateStorageKey(),
		LeaseToken:        resp.GetLeaseToken(),
		FCVersion:         resp.GetFcVersion(),
	}, nil
}

// AdoptMigratedInstance implements VMM (Tier A5 / ADR-066).
// Phase 2 of the four-phase handoff. The dial target is the NEW
// owner vmmd; the call restores the snapshot the dying vmmd
// wrote at Phase 1 and returns the new instance's network
// identifiers.
func (c *VMMClient) AdoptMigratedInstance(ctx context.Context, _, instanceID string, app AppSpec, memKey, vmstateKey, leaseToken string) (LiveMigrationAdopt, error) {
	if err := c.requireImageHealthcheckSupport(ctx, app); err != nil {
		return LiveMigrationAdopt{}, err
	}
	if err := c.requireSecretAliasSupport(ctx, app); err != nil {
		return LiveMigrationAdopt{}, err
	}
	fields, _ := wire.FromContext(ctx)
	fields.WakeID, fields.AppID, fields.InstanceID, fields.DeploymentID = app.WakeID, app.AppID, instanceID, app.DeploymentID
	if app.migrationRuntime != nil {
		fields.WakeID = app.migrationRuntime.WakeID
	}
	// The destination's boot emits wake timeline events, which vmmd rejects
	// without the app identity (H5-18: every migration lost its readiness and
	// boot breakdown rows).
	if fields.AppID == "" {
		fields.AppID = app.AppID
	}
	if fields.DeploymentID == "" {
		fields.DeploymentID = app.DeploymentID
	}
	if fields.InstanceID == "" {
		fields.InstanceID = instanceID
	}
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	resp, err := c.cli.AdoptMigratedInstance(ctx, migrationAdoptionRequest(ctx, instanceID, app, memKey, vmstateKey, leaseToken))
	if err != nil {
		return LiveMigrationAdopt{}, liftErr(err)
	}
	if app.migrationAdmissionID != "" {
		if resp.GetAdmissionId() != app.migrationAdmissionID || resp.GetWakeId() != fields.WakeID || appNeedsSecretAliasSupport(app) && !resp.GetSupportsSecretAliases() || app.ImageHealthcheckRequired && (!resp.GetImageHealthcheckVerified() || !resp.GetSupportsImageHealthcheckMonitoring()) {
			return LiveMigrationAdopt{}, fmt.Errorf("migration adoption did not acknowledge its durable authority: %w", state.ErrMigrationAdoptionUnresolved)
		}
	} else {
		if err := c.confirmSecretAliasSupport(ctx, app, instanceID, resp.GetSupportsSecretAliases()); err != nil {
			return LiveMigrationAdopt{}, err
		}
		if app.ImageHealthcheckRequired && (!resp.GetImageHealthcheckVerified() || !resp.GetSupportsImageHealthcheckMonitoring()) {
			return LiveMigrationAdopt{}, c.rejectUnverifiedImageHealthcheck(ctx, instanceID)
		}
	}

	return LiveMigrationAdopt{
		HostIP:   resp.GetHostIp(),
		Netns:    resp.GetNetns(),
		GuestUID: int(resp.GetGuestUid()),
		Method:   resp.GetMethod(),
		WakeID:   resp.GetWakeId(),
	}, nil
}

// AcknowledgeMigration implements VMM (Tier A5 / ADR-066).
// Phase 3.5 of the four-phase handoff. The dial target is the
// DYING vmmd; the call tells it "Phase 3 committed, destroy the
// paused VM". Idempotent.
func (c *VMMClient) AcknowledgeMigration(ctx context.Context, _, instanceID, leaseToken string) error {
	if _, err := c.cli.AcknowledgeMigration(ctx, &vmmdpb.AcknowledgeMigrationRequest{
		InstanceId: instanceID,
		LeaseToken: leaseToken,
	}); err != nil {
		return liftErr(err)
	}
	return nil
}

// CancelLiveMigration implements VMM (Tier A5 / ADR-066).
// Phase 4 of the four-phase handoff. The dial target is the
// DYING vmmd; the call tells it "abort — resume the paused VM".
// Idempotent on an already-resumed VM.
func (c *VMMClient) CancelLiveMigration(ctx context.Context, _, instanceID, leaseToken string) error {
	if _, err := c.cli.CancelLiveMigration(ctx, &vmmdpb.CancelLiveMigrationRequest{
		InstanceId: instanceID,
		LeaseToken: leaseToken,
	}); err != nil {
		return liftErr(err)
	}
	return nil
}

// CancelFunctionMigrationSource preserves the physical rollback outcome.
func (c *VMMClient) CancelFunctionMigrationSource(ctx context.Context, _ string, id, token string) (bool, error) {
	response, err := c.cli.CancelLiveMigration(ctx, &vmmdpb.CancelLiveMigrationRequest{InstanceId: id, LeaseToken: token})
	if err != nil {
		return false, liftErr(err)
	}
	if response.GetSourceProtocolVersion() != fcvm.FunctionMigrationSourceProtocolVersion {
		return false, state.ErrMigrationCommitUnresolved
	}
	return response.GetSourceRetired(), nil
}

// Ping implements VMM. Wire-level liveness probe (issue #97 /
// ADR-025 axis 3, PR #114); see RoutedVMM.Ping for the contract.
func (c *VMMClient) Ping(ctx context.Context) (*PingOutcome, error) {
	resp, err := c.cli.Ping(ctx, &vmmdpb.PingRequest{})
	if err != nil {
		return nil, liftErr(err)
	}
	out := &PingOutcome{FcVersion: resp.GetFcVersion()}
	if t := resp.GetServerTime(); t != nil {
		out.ServerTime = t.AsTime()
	}
	for _, base := range resp.GetBaseGenerations() {
		out.BaseGenerations = append(out.BaseGenerations, BaseGenerationReadiness{
			BaseKey: base.GetBaseKey(), Generation: base.GetGeneration(),
			Adoptable: base.GetAdoptable(), Reason: base.GetReason(),
		})
	}
	return out, nil
}

// Stats implements VMM (issue #170 / PR-A, observability slice).
// Decodes the proto wrappers for TotalResidentBytes / ResidentBytes /
// CPUPct so the schedd poller can distinguish "absent" from "real
// 0". Empty InstanceStats rows are returned as the empty
// VMInstanceStat{} value (all-zero fields) — the reader filters
// those by InstanceID == "" rather than via a typed wrapper.
func (c *VMMClient) Stats(ctx context.Context) (*StatsSnapshot, error) {
	resp, err := c.cli.Stats(ctx, &vmmdpb.StatsRequest{})
	if err != nil {
		return nil, liftErr(err)
	}
	out := &StatsSnapshot{
		LiveCount:   resp.GetLiveCount(),
		LeasedCount: resp.GetLeasedCount(),
	}
	if v := resp.GetTotalResidentBytes(); v != nil {
		b := v.GetValue()
		out.TotalResidentBytes = &b
	}
	if v := resp.GetInstanceBridgeResidentBytes(); v != nil {
		b := v.GetValue()
		out.InstanceBridgeResidentBytes = &b
	}
	if p, b := resp.GetTenantCpuPressureSomeAvg10(), resp.GetHostCpuBusyPercent(); p != nil && b != nil {
		out.CPUPressure = &NodeCPUPressure{SomeAvg10: p.GetValue(), BusyPercent: b.GetValue()}
	}
	for _, in := range resp.GetInstances() {
		row := vmInstanceStatFromProto(in)
		if row.InstanceID == "" {
			// Defensive: an empty row would silently look like a
			// real instance with empty fields. The proto should not
			// emit those, but if a vmmd regression does, drop it.
			continue
		}
		out.Instances = append(out.Instances, row)
	}
	return out, nil
}

// vmInstanceStatFromProto decodes one vmmdpb.InstanceStats row into
// the typed wrapper. Pointer fields are nil when the proto wrapper
// is absent (the caller maps that to Unknown). InflightRequests,
// LastRequestAt, and RequestCountTotal are optional activity signals;
// the poller treats absent values as "no signal yet" and falls back
// to state.Instance.LastRequestAt for the timestamp.
func vmInstanceStatFromProto(in *vmmdpb.InstanceStats) VMInstanceStat {
	row := VMInstanceStat{
		InstanceID:       in.GetInstance(),
		LeaseUID:         in.GetLeaseUid(),
		HostIP:           in.GetHostIp(),
		InflightRequests: in.GetInflightRequests(),
		QuietPaused:      in.GetQuietPaused(),
		IdleLadderLevel:  in.GetIdleLadderLevel(),
		Frozen:           in.GetFrozen(),
		QuietPause: QuietPauseRecordFromProto(in.GetQuietPausedSince(),
			in.GetQuietLastPauseStartedAt(), in.GetQuietLastPauseEndedAt(), in.GetQuietPausedNsTotal()),
	}
	if v := in.GetResidentBytes(); v != nil {
		b := v.GetValue()
		row.ResidentBytes = &b
	}
	if v := in.GetChargeBytes(); v != nil {
		b := v.GetValue()
		row.ChargeBytes = &b
	}
	if v := in.GetDiskUsedBytes(); v != nil {
		b := v.GetValue()
		row.DiskUsedBytes = &b
	}
	if v := in.GetDiskCapacityBytes(); v != nil {
		b := v.GetValue()
		row.DiskCapacityBytes = &b
	}
	if v := in.GetEgressNewDestinationsPerMin(); v != nil {
		b := v.GetValue()
		row.EgressNewDestinationsPerMin = &b
	}
	row.EgressNewDestinationsLimitPerMin = in.GetEgressNewDestinationsLimitPerMin()
	if v := in.GetEgressFloodDropsPerMin(); v != nil {
		b := v.GetValue()
		row.EgressFloodDropsPerMin = &b
	}
	row.EgressFloodDropsLimitPerMin = in.GetEgressFloodDropsLimitPerMin()
	if v := in.GetCpuPct(); v != nil {
		c := v.GetValue()
		row.CPUPct = &c
	}
	if v := in.GetCpuSeconds(); v != nil {
		s := v.GetValue()
		row.CPUSeconds = &s
	}
	if v := in.GetCpuThrottledSeconds(); v != nil {
		s := v.GetValue()
		row.CpuThrottledSeconds = &s
	}
	if v := in.GetNetTxBytes(); v != nil {
		b := v.GetValue()
		row.NetTxBytes = &b
	}
	if v := in.GetNetRxBytes(); v != nil {
		b := v.GetValue()
		row.NetRxBytes = &b
	}
	if v := in.GetInternalTxBytes(); v != nil {
		b := v.GetValue()
		row.InternalTxBytes = &b
	}
	if v := in.GetRequestCountTotal(); v != nil {
		c := v.GetValue()
		row.RequestCountTotal = &c
	}
	if t := in.GetLastRequestAt(); t != nil {
		row.LastRequestAt = t.AsTime()
	}
	return row
}

func (a AppSpec) toProto() *vmmdpb.AppSpec {
	sealed := make([]*vmmdpb.SealedSecret, 0, len(a.SealedEnv))
	for _, e := range a.SealedEnv {
		sealed = append(sealed, &vmmdpb.SealedSecret{
			Key:         e.Key,
			Ciphertext:  e.Ciphertext,
			SourceKey:   e.SourceKey,
			SecretScope: e.Scope,
		})
	}
	// Issue #395 / ADR-045: plaintext api_env mirror.
	apiEnv := make([]*vmmdpb.APIEnvEntry, 0, len(a.APIEnv))
	for _, e := range a.APIEnv {
		apiEnv = append(apiEnv, &vmmdpb.APIEnvEntry{
			Key:   e.Key,
			Value: e.Value,
		})
	}
	mainDependsOn := make([]*vmmdpb.WorkloadDependency, 0, len(a.MainDependsOn))
	for _, dep := range a.MainDependsOn {
		mainDependsOn = append(mainDependsOn, &vmmdpb.WorkloadDependency{
			Name: dep.Name, Condition: string(dep.Condition),
		})
	}
	sidecars := make([]*vmmdpb.SidecarSpec, 0, len(a.Sidecars))
	for _, sc := range a.Sidecars {
		sealedSidecarEnv := make([]*vmmdpb.SealedSecret, 0, len(sc.SealedEnv))
		for _, entry := range sc.SealedEnv {
			sealedSidecarEnv = append(sealedSidecarEnv, &vmmdpb.SealedSecret{
				Key:        entry.Key,
				Ciphertext: entry.Ciphertext,
				SourceKey:  entry.SourceKey,
			})
		}
		sealedSidecarSecrets := make([]*vmmdpb.SealedSecret, 0, len(sc.SealedSecrets))
		for _, entry := range sc.SealedSecrets {
			sealedSidecarSecrets = append(sealedSidecarSecrets, &vmmdpb.SealedSecret{
				Key:         entry.Key,
				Ciphertext:  entry.Ciphertext,
				SourceKey:   entry.SourceKey,
				SecretScope: entry.Scope,
			})
		}
		dependsOn := make([]*vmmdpb.WorkloadDependency, 0, len(sc.DependsOn))
		for _, dep := range sc.DependsOn {
			dependsOn = append(dependsOn, &vmmdpb.WorkloadDependency{
				Name:      dep.Name,
				Condition: string(dep.Condition),
			})
		}
		startupProbe := sidecarProbeToProto(sc.StartupProbe)
		livenessProbe := sidecarProbeToProto(sc.LivenessProbe)
		readinessProbe := sidecarProbeToProto(sc.ReadinessProbe)
		// Preserve the original flat startup fields for old vmmd binaries
		// during a rolling upgrade. New vmmd reads the typed message above.
		var startupProbeTest []string
		var startupProbeIntervalS, startupProbeTimeoutS, startupProbeRetries, startupProbeStartPeriodS int32
		if sc.StartupProbe != nil && len(sc.StartupProbe.Test) > 0 {
			startupProbeTest = append([]string(nil), sc.StartupProbe.Test...)
			startupProbeIntervalS = int32(sc.StartupProbe.IntervalS)
			startupProbeTimeoutS = int32(sc.StartupProbe.TimeoutS)
			startupProbeRetries = int32(sc.StartupProbe.Retries)
			startupProbeStartPeriodS = int32(sc.StartupProbe.StartPeriodS)
		}
		sidecars = append(sidecars, &vmmdpb.SidecarSpec{
			Name:                     sc.Name,
			Type:                     sc.Type,
			Image:                    sc.Image,
			RamMb:                    int32(sc.RamMB),
			CpuMillicores:            int32(sc.CPUMillicores),
			ScratchMb:                int32(sc.ScratchMB),
			DiskIoProfile:            sc.DiskIOProfile,
			Port:                     uint32(sc.Port),
			Essential:                sc.Essential,
			StorageKey:               sc.StorageKey,
			DriveSlot:                sc.DriveID,
			SealedEnv:                sealedSidecarEnv,
			SealedSecrets:            sealedSidecarSecrets,
			DependsOn:                dependsOn,
			StartupProbeTest:         startupProbeTest,
			StartupProbeIntervalS:    startupProbeIntervalS,
			StartupProbeTimeoutS:     startupProbeTimeoutS,
			StartupProbeRetries:      startupProbeRetries,
			StartupProbeStartPeriodS: startupProbeStartPeriodS,
			StartupProbe:             startupProbe,
			LivenessProbe:            livenessProbe,
			ReadinessProbe:           readinessProbe,
		})
	}
	out := &vmmdpb.AppSpec{
		RehearsalRunId:             a.RehearsalRunID,
		BaseKey:                    a.BaseKey,
		LayerKey:                   a.LayerKey,
		VcpuCount:                  a.VCPUCount,
		MemSizeMib:                 a.MemSizeMiB,
		CpuMillicores:              a.CPUMillicores,
		CpuWeight:                  a.CPUWeight,
		CpuUncapped:                a.CPUUncapped,
		RequestConcurrency:         a.RequestConcurrency,
		EgressMbit:                 a.EgressMbit,
		AppId:                      a.AppID,
		SealedEnv:                  sealed,
		ApiEnv:                     apiEnv,
		Sidecars:                   sidecars,
		MainDependsOn:              mainDependsOn,
		EgressAllowlist:            a.EgressAllowlist,
		EgressPorts:                egressPortsToWire(a.EgressPorts),
		EgressRevision:             a.EgressRevision,
		Quarantine:                 a.Quarantine,
		IdentityReload:             a.IdentityReload,
		EnvironmentBranchContained: a.EnvironmentBranchContained,
		Port:                       uint32(a.Port),
		// Per-deployment HTTP readiness path, paired with the gRPC
		// mode/service fields above.
		HealthcheckPath:          a.HealthcheckPath,
		ProbeHost:                a.ProbeHost,
		HealthcheckGrpc:          a.HealthcheckGRPC,
		HealthcheckGrpcService:   a.HealthcheckGRPCService,
		RoutedPortRawTcp:         a.RoutedPortRawTCP,
		ImageHealthcheckRequired: a.ImageHealthcheckRequired,
		ReadinessProbeJson:       a.ReadinessProbeJSON,
		LivenessProbeJson:        a.LivenessProbeJSON,
		QuietPauseAfterMs:        a.QuietPauseAfterMS,
		IdleLadderEligible:       a.IdleLadderEligible,
		IdleLadderGuardedPause:   a.IdleLadderGuardedPause,
		// Issue #470 / PR #470-FU-B: per-deployment runner id
		// (e.g. "node22"). vmmd stamps it on the live Instance
		// so the framework_ready DGRAM receipt path can label
		// vmmd_guest_framework_warmup_seconds by runner. The
		// sched sources it from the apps row at Wake time;
		// see pkg/sched/engine.go's wake path that fills
		// AppSpec.Runtime. Empty falls back to "unknown" in
		// the histogram observer.
		Runtime:     a.Runtime,
		AppProtocol: a.AppProtocol,
		// ADR-119: customer-supplied static egress IPv4
		// (BYOIP, Scale-only). Empty = no static pin
		// (default behaviour preserved). vmmd sets
		// netns.Config.AccountStaticIP from this value
		// so the per-netns renderer emits a sibling
		// SNAT rule in the postrouting chain AFTER
		// the default MASQUERADE.
		StaticEgressIp:             a.StaticEgressIP,
		StaticEgressExcluded:       a.StaticEgressExcluded,
		StartupDeadlineS:           a.StartupDeadlineS,
		DisableStartupCpuBoost:     a.DisableStartupCPUBoost,
		ExecutionMode:              a.ExecutionMode,
		WorkerPushDelivery:         a.WorkerPushDelivery,
		PrivateNetworkCidrs:        a.PrivateNetworkCIDRs,
		PrivateNetworkId:           a.PrivateNetworkID,
		PrivateNetworkAddress:      a.PrivateNetworkAddress,
		PrivateNetworkAllowedCidrs: a.PrivateNetworkAllowedCIDRs,
		Volumes:                    appVolumesToProto(a.Volumes),
	}
	for _, rule := range a.PrivateNetworkFirewallRules {
		out.PrivateNetworkFirewallRules = append(out.PrivateNetworkFirewallRules, &vmmdpb.PrivateNetworkFirewallRule{
			Direction: rule.Direction, Protocol: rule.Protocol,
			Cidrs: append([]string(nil), rule.CIDRs...), Ports: append([]string(nil), rule.Ports...),
		})
	}
	return out
}

func sidecarProbeToProto(in *api.SidecarProbe) *vmmdpb.SidecarProbeSpec {
	if in == nil {
		return nil
	}
	out := &vmmdpb.SidecarProbeSpec{
		Test:             append([]string(nil), in.Test...),
		PeriodS:          int32(in.PeriodS),
		IntervalS:        int32(in.IntervalS),
		TimeoutS:         int32(in.TimeoutS),
		FailureThreshold: int32(in.FailureThreshold),
		SuccessThreshold: int32(in.SuccessThreshold),
		InitialDelayS:    int32(in.InitialDelayS),
		Retries:          int32(in.Retries),
		StartPeriodS:     int32(in.StartPeriodS),
	}
	switch {
	case len(in.Test) > 0 && in.Test[0] == "NONE":
		out.ProbeType = "none"
	case in.Exec != nil:
		out.ProbeType = "exec"
		out.Command = append([]string(nil), in.Exec.Command...)
	case in.HTTPGet != nil:
		out.ProbeType = "http"
		out.Path = in.HTTPGet.Path
		out.Port = uint32(in.HTTPGet.Port)
	case in.TCPSocket != nil:
		out.ProbeType = "tcp"
		out.Port = uint32(in.TCPSocket.Port)
	case in.GRPC != nil:
		out.ProbeType = "grpc"
		out.Port = uint32(in.GRPC.Port)
		out.GrpcService = in.GRPC.Service
	case len(in.Test) > 0:
		out.ProbeType = "exec"
	}
	return out
}

func outcomeFromProto(r *vmmdpb.WakeResponse) *WakeOutcome {
	o := &WakeOutcome{
		RehearsalRunID:             r.GetRehearsalRunId(),
		EnvironmentBranchContained: r.GetEnvironmentBranchContained(),
		Instance:                   r.GetInstance(),
		LeaseUID:                   r.GetLeaseUid(),
		HostIP:                     r.GetHostIp(),
		Netns:                      r.GetNetns(),
		VethHost:                   r.GetVethHost(),
		VethPeer:                   r.GetVethPeer(),
		Method:                     r.GetMethod(),
		RequestedMethod:            r.GetRequestedMethod(),
		RestoreFallbackReason:      r.GetRestoreFallbackReason(),
		BaseScanGrace:              r.GetBaseScanGrace(),
		StartupOOM:                 r.GetStartupOom(),
	}
	// ADR-051 PR-D: decode the optional characterization struct
	// back into pkg/api.CharacterizationReport. Empty struct =
	// restore or cold-boot timeout — caller distinguishes via Method.
	if s := r.GetCharacterization(); s != nil {
		o.Characterization = characterizationFromStruct(s)
	}
	return o
}

// characterizationFromStruct decodes a google.protobuf.Struct
// payload back into pkg/api.CharacterizationReport. Used only when
// the wire field is populated; the empty struct is the contract
// for "no observation" (warm wake / cold-boot timeout).
func characterizationFromStruct(s *structpb.Struct) api.CharacterizationReport {
	if s == nil {
		return api.CharacterizationReport{}
	}
	m := s.AsMap()
	r := api.CharacterizationReport{}
	if v, ok := m["observed_class"].(string); ok {
		r.ObservedClass = v
	}
	if v, ok := m["observed_port"].(float64); ok {
		r.ObservedPort = int(v)
	}
	if v, ok := m["exit_code"].(float64); ok {
		r.ExitCode = int(v)
	}
	if v, ok := m["outbound_count"].(float64); ok {
		r.OutboundCount = int(v)
	}
	if v, ok := m["log_tail"].(string); ok {
		r.LogTail = v
	}
	if v, ok := m["port_norm_mode"].(string); ok {
		r.PortNormalizationMode = v
	}
	// ADR-122 §D2 — endpoint discovery. Mirrors the vmmdgrpc
	// emit shape (proto.go). The OpenAPIDoc field arrives as a
	// string (the JSON body the structpb path base64-encodes from
	// the []byte). Old reports without the field are unmarshalled
	// to the zero value (no doc captured).
	if v, ok := m["openapi_doc"].(string); ok {
		r.OpenAPIDoc = []byte(v)
	}
	if v, ok := m["openapi_doc_truncated"].(bool); ok {
		r.OpenAPIDocTruncated = v
	}
	if v, ok := m["listening_addrs"].([]any); ok {
		for _, a := range v {
			if sa, ok := a.(string); ok {
				r.ListeningAddrs = append(r.ListeningAddrs, sa)
			}
		}
	}
	return r
}

// liftErr converts a vmmd gRPC error back into the platform's *api.Problem so
// its stable Code + Limit/Observed survive to the gateway. Errors that aren't
// status-shaped (e.g. a dial failure) pass through unchanged.
func liftErr(err error) error {
	if p, ok := grpcerr.FromStatus(err); ok && p != nil {
		if p.Code == api.CodeDatabaseCutoverFenced {
			return errors.Join(p, state.ErrManagedPostgresAdmissionFenced)
		}
		if stage, _ := grpcerr.MetadataValue(err, grpcerr.MetadataWakeStage); stage == grpcerr.WakeStagePreStart {
			return vmmWakeNotStartedError{p}
		}
		return p
	}
	return err
}

// ErrVMMWakeNotStarted marks a vmmd wake failure that happened before the VM
// started (wake_stage=pre_start, ADR-20261022184531): the node, not the app,
// failed, so the wake may be placed on another node and the failure counts
// against this one. schedd never forwards the marker; callers see the
// Problem unchanged.
var ErrVMMWakeNotStarted = errors.New("sched: vmmd wake failed before the VM started")

type vmmWakeNotStartedError struct{ problem *api.Problem }

func (e vmmWakeNotStartedError) Error() string { return e.problem.Error() }
func (e vmmWakeNotStartedError) Unwrap() []error {
	return []error{e.problem, ErrVMMWakeNotStarted}
}

// egressPortsToWire converts an app's extra egress ports to the proto shape.
// Out-of-range values are dropped; apid and the column CHECK already refuse
// them, and vmmd validates again.
func egressPortsToWire(ports []int) []uint32 {
	out := make([]uint32, 0, len(ports))
	for _, p := range ports {
		if p >= 1 && p <= 65535 {
			out = append(out, uint32(p))
		}
	}
	return out
}

func executionFilesToProto(files []api.ExecutionFile) []*vmmdpb.ExecutionSourceFile {
	result := make([]*vmmdpb.ExecutionSourceFile, 0, len(files))
	for _, file := range files {
		result = append(result, &vmmdpb.ExecutionSourceFile{Path: file.Path, Content: append([]byte{}, file.Content...)})
	}
	return result
}

// Older vmmd processes ignore additive fields. Refuse alias boots before an
// RPC can report readiness while staging only the envelope's original name.
func appNeedsSecretAliasSupport(app AppSpec) bool {
	for _, entry := range app.SealedEnv {
		if entry.SourceKey != "" {
			return true
		}
	}
	for _, sc := range app.Sidecars {
		for _, entry := range sc.SealedSecrets {
			if entry.SourceKey != "" {
				return true
			}
		}
	}
	return false
}

func (c *VMMClient) requireSecretAliasSupport(ctx context.Context, app AppSpec) error {
	if !appNeedsSecretAliasSupport(app) {
		return nil
	}
	response, err := c.cli.Ping(ctx, &vmmdpb.PingRequest{})
	if err != nil {
		return fmt.Errorf("sched: verify vmmd secret alias support: %w", liftErr(err))
	}
	if !response.GetSupportsSecretAliases() {
		return errors.New("sched: vmmd does not support secret aliases")
	}
	return nil
}

// Fence a process replacement between Ping and boot. An older serving handler
// cannot acknowledge the additive response field; its VM is never published.
func (c *VMMClient) confirmSecretAliasSupport(ctx context.Context, app AppSpec, instance string, supported bool) error {
	if !appNeedsSecretAliasSupport(app) || supported {
		return nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.VMMSecretAliasCleanupTimeout)
	defer cancel()
	_, cleanupErr := c.cli.Destroy(cleanupCtx, &vmmdpb.DestroyRequest{Instance: instance})
	return errors.Join(errors.New("sched: vmmd boot did not acknowledge secret alias support"), cleanupErr)
}

func executionFileManifestBytes(req executionproto.Request) []byte {
	if req.Manifest == nil {
		return nil
	}
	data, _ := json.Marshal(req.Manifest)
	return data
}
