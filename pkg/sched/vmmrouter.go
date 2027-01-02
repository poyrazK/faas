// vmmrouter.go — schedd's per-compute-node VMM dial cache (issue #97 /
// ADR-025 axis 3, slice 2/3).
//
// schedd is single-leader CP (ADR-025): one process owns placement. With
// N compute_nodes, the leader needs to dial vmmd on each node's target
// URL — unix:///run/faas/vmmd.sock on the legacy default-local node,
// tcp://… on the next cluster node, and so on. The dial is a gRPC
// connection (per-target resource) that we want to amortise across the
// many wakes of a busy box.
//
// VMMRouter is the dial-once-per-target cache. Concurrent dials for the
// same target are serialised by the cache mutex; concurrent dials for
// different targets race freely (different target = different connection
// = different file descriptor). The router implements the same four
// RPCs as VMM but each method takes a nodeID first arg, so the Engine
// can route without per-node shim methods.
//
// The Engine's vmm field changes from VMM (single-box, single client)
// to RoutedVMM (multi-node). RoutedVMM satisfies the same surface as
// VMM (every method exists), but the Engine's callsites must pass the
// chosen node's ID on every call. That makes the routing intent
// explicit at the call site and keeps the router's interface narrow.

//go:generate not used — the router is hand-wired.

package sched

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"sync"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wakeownershipwire"
	"github.com/onebox-faas/faas/pkg/wire"
)

// RoutedVMM is the multi-node vmmd surface schedd's engine consumes.
// Each method takes nodeID as the first argument so the router can
// forward to the right per-target vmmd connection.
//
// The 10-method surface mirrors VMM verbatim (CreateColdBoot,
// CreateFromSnapshot, PauseAndSnapshot, Destroy, Ping, Stats,
// plus the Tier A5 four-phase migration set: PrepareLiveMigration,
// AdoptMigratedInstance, AcknowledgeMigration,
// CancelLiveMigration). The router's implementation looks up the
// per-node client by ID, dials on first use, and forwards. If the
// ID has no row in the cache and the router can't dial (e.g. an
// operator typo in target_url), the call returns a *api.Problem
// with Code=Capacity — the same code the ledger uses for "no
// headroom" so the gateway's 503 mapping is consistent.
type RoutedVMM interface {
	CreateColdBoot(ctx context.Context, nodeID, instance string, app AppSpec) (*WakeOutcome, error)
	CreateFromSnapshot(ctx context.Context, nodeID, instance string, app AppSpec, snap SnapshotRef) (*WakeOutcome, error)
	// PauseAndSnapshot (issue #121 / ADR-025 axis 2 slice 4) takes
	// vmstateStorageKey as a third string alongside vmstatePath and
	// storageKey. Default-local schedd sends the empty value so vmmd's
	// host-path branch is taken bit-for-bit; remote-node schedd sends
	// state.SnapVMStateKey(deploymentID).
	PauseAndSnapshot(ctx context.Context, nodeID, instance, vmstatePath, storageKey, vmstateStorageKey string, beforeCheckpoint bool) (SnapshotBytes, error)
	// WarmSnapshot (issue #470 / PR #470-FU-A) is the warm-tier
	// twin of PauseAndSnapshot. Always storage-backend-only
	// (warm captures have no legacy host-path fallback). The
	// router resolves the per-node vmmd by nodeID and forwards
	// to VMMClient.WarmSnapshot. Returns Capacity on an unknown
	// nodeID to keep the failure semantics consistent with the
	// rest of the routed surface.
	WarmSnapshot(ctx context.Context, nodeID, instance, storageKey, vmstateStorageKey string) (SnapshotBytes, error)
	// FrameworkReady (issue #470 / PR #470-FU-B) is the vmmd-side
	// receipt of the guest-init "framework ready" vsock DGRAM
	// signal (port 1027). Schedd itself doesn't call this — the
	// cmd/vmmd DGRAM host recv loop does — but the routed
	// interface keeps it on the same surface as the other vmmd
	// RPCs so a future test or a multi-node vmmd mesh can wire
	// it through the router's per-node dial table. The default
	// router implementation forwards to cli.FrameworkReady.
	FrameworkReady(ctx context.Context, nodeID, instance string, warmupMs int64) error
	Destroy(ctx context.Context, nodeID, instance string) error
	// StopInstanceOnNode (M-2 / ADR-138 §Decision 1) is the
	// graceful signal-grace-SIGKILL sequence, routed by nodeID.
	// Named with OnNode suffix so test fakes that satisfy both
	// VMM (the per-target client) and RoutedVMM (the multi-node
	// router) can keep the VMM-shape StopInstance without
	// inserting a nodeID arg that VMM doesn't have. The
	// per-node VMM client forwards to vmmdpb.StopInstance;
	// signal+graceSeconds wire shape is identical.
	StopInstanceOnNode(ctx context.Context, nodeID, instance string, signal int32, graceSeconds int32) (*StopInstanceOutcome, error)
	// Ping is the wire-level liveness probe (issue #97 / ADR-025
	// axis 3, PR #114). schedd's heartbeat loop calls this every
	// HeartbeatInterval on every active compute_node; a non-error
	// round-trip proves both gRPC socket reachability and that
	// vmmd is responsive enough to schedule the handler. Like
	// the other five methods, the router resolves the per-node
	// client by nodeID first (dial-once-per-target), then
	// forwards. Returns *api.Problem Capacity on an unknown
	// nodeID (no target_url to dial).
	Ping(ctx context.Context, nodeID string) (*PingOutcome, error)
	// PrepareLiveMigration (Tier A5 / ADR-066) is Phase 1 of the
	// four-phase cross-node live-instance handoff. Dials the
	// DYING vmmd (the nodeID argument is the dying node). Returns
	// the snapshot storage keys + the per-migration lease_token
	// the dying vmmd minted. The instance is left paused on the
	// dying node; Phase 4 (CancelLiveMigration) resumes it on
	// a rollback.
	PrepareLiveMigration(ctx context.Context, dyingNodeID, instanceID, snapshotStorageKey string) (LiveMigrationPrepare, error)
	// AdoptMigratedInstance (Tier A5 / ADR-066) is Phase 2. Dials
	// the NEW owner vmmd (nodeID is the new owner). Restores the
	// snapshot the dying vmmd wrote at Phase 1 and returns the
	// new instance's network identifiers.
	AdoptMigratedInstance(ctx context.Context, newOwnerNodeID, instanceID string, app AppSpec, memKey, vmstateKey, leaseToken string) (LiveMigrationAdopt, error)
	// AcknowledgeMigration (Tier A5 / ADR-066) is Phase 3.5.
	// Dials the DYING vmmd and tells it "Phase 3 committed;
	// destroy the paused VM". Idempotent.
	AcknowledgeMigration(ctx context.Context, dyingNodeID, instanceID, leaseToken string) error
	// CancelLiveMigration (Tier A5 / ADR-066) is Phase 4.
	// Dials the DYING vmmd and tells it "abort — resume the
	// paused VM". Idempotent on an already-resumed VM.
	CancelLiveMigration(ctx context.Context, dyingNodeID, instanceID, leaseToken string) error
	// Stats (issue #170 / PR-A, observability slice) forwards to the
	// per-node VMM and decodes the typed wrapper. Same nodeID
	// resolution path as the lifecycle RPCs; partial per-node failure
	// is the poller's problem to handle (log + skip, never abort).
	Stats(ctx context.Context, nodeID string) (*StatsSnapshot, error)

	// UpdateEgressAllowlist (ADR-031 + ADR-033, tier-2 PR-B) pushes
	// a fresh per-app egress allowlist into vmmd's live-instance
	// map without tearing the netns down. The egress_drift
	// subscriber invokes this on every pg_notify app_changed
	// payload with kind="updated"; the router resolves the
	// per-node vmmd client by nodeID (the node the live instance
	// actually lives on) and forwards the call. Idempotent on
	// the vmmd side (set-equal allowlist is a no-op). Returns
	// *api.Problem Capacity on an unknown nodeID (no target_url
	// to dial), or the wrapped gRPC error / vmmd-typed problem
	// on patch failure.
	UpdateEgressAllowlist(ctx context.Context, nodeID, appID string, allowlist []netip.Prefix, egressPorts []int) error
	// UpdateStaticEgressIP (ADR-119) pushes a fresh per-app
	// static egress IP into vmmd's live-instance map. The
	// router resolves the per-node vmmd by nodeID and
	// forwards to VMMClient.UpdateStaticEgressIP. ip=""
	// clears the per-app pin (mirrors the DELETE wire
	// shape). Idempotent on the vmmd side (set-equal IP is
	// a no-op). Returns *api.Problem Capacity on an unknown
	// nodeID (no target_url to dial), or the wrapped gRPC
	// error / vmmd-typed problem on patch failure. Mirrors
	// UpdateEgressAllowlist's contract above.
	UpdateStaticEgressIP(ctx context.Context, nodeID, accountID, appID string, ip string) error
	// Logs (issue #254 / Move 4) opens a server-streaming handle
	// on the per-instance ring buffer on the vmmd that owns the
	// instance. The returned LogStream is the typed view of
	// vmmdpb.Vmmd_LogsClient — the caller drives it in a loop
	// until EOF or error. Returns *api.Problem Capacity on an
	// unknown nodeID; codes.NotFound from vmmd surfaces as
	// the gRPC status (the schedd-side handler lifts it to the
	// apid-facing 404).
	// sinceWrittenAt (issue #517 / PR-B acceptance #3) is the
	// host-side WrittenAt lower bound on the replay page; the
	// zero-time value is the "no bound" sentinel and is skipped
	// on the wire. Wire is additive per ADR-016. follow controls
	// whether vmmd remains subscribed after replay; false is the
	// one-shot CLI mode.
	Logs(ctx context.Context, nodeID, instance string, sinceSeq int64, sinceWrittenAt time.Time, follow bool) (LogStream, error)
}

// PausedRestoreVMM is the additive warm-pool capability. It deliberately
// remains separate from RoutedVMM so existing test doubles and older vmmd
// nodes are not forced to implement a new method before the reconciler rolls
// out.
type PausedRestoreVMM interface {
	CreatePausedFromSnapshot(ctx context.Context, nodeID, instance string, app AppSpec, snap SnapshotRef) (*WakeOutcome, error)
}

// WarmResumeVMM is the additive warm-pool promotion capability. It remains
// separate from RoutedVMM so older vmmd clients and test doubles can continue
// serving the existing lifecycle surface during a rolling upgrade.
type WarmResumeVMM interface {
	ResumeWarmInstance(ctx context.Context, nodeID, instance string) error
}

// FrozenVMM is the additive frozen-tier capability (ADR-1151): freeze an idle
// instance in place and thaw it after admission. Separate from RoutedVMM so
// older vmmd clients and test doubles keep serving the existing lifecycle
// surface; a node whose client lacks it answers 501 CodeNotImplemented.
type FrozenVMM interface {
	FreezeInstance(ctx context.Context, nodeID, instance string, reclaim bool) (FreezeReport, error)
	ThawInstance(ctx context.Context, nodeID, instance string, req ThawRequest) (ThawResult, error)
}

// ThawRequest is the work schedd asks an in-place thaw to run before it
// returns (ADR-1151).
type ThawRequest struct {
	// ImageHealthcheckRequired runs the image healthcheck the deployment
	// requires, as a warm-pool resume does.
	ImageHealthcheckRequired bool
	// RunAfterRestore runs the guest's resume hook, and with it the app's
	// after_restore callback, as a snapshot restore does.
	RunAfterRestore bool
}

// ThawResult is the work vmmd confirmed the thaw ran. A vmmd that predates a
// ThawRequest field leaves its confirmation false.
type ThawResult struct {
	HealthcheckVerified bool
	AfterRestoreRan     bool
}

// DialFunc is the factory VMMRouter uses to open a per-target VMM
// client. cmd/schedd wires the production sched.DialVMMContext;
// tests inject a recording stub so they don't need a real socket.
type DialFunc func(ctx context.Context, target string, tlsCfg *tls.Config) (VMM, error)

// LiveMigrationPrepare is the typed return for RoutedVMM::
// PrepareLiveMigration. Mirrors vmmdpb.PrepareLiveMigrationResponse
// field-for-field; the typed view lets the migration handoff
// orchestrator (pkg/sched/migration_handoff.go) carry the
// snapshot storage keys + the lease_token without a proto
// dependency in its signature.
type LiveMigrationPrepare struct {
	MemStorageKey     string
	VMStateStorageKey string
	LeaseToken        string
	FCVersion         string
}

// LiveMigrationAdopt is the typed return for RoutedVMM::
// AdoptMigratedInstance. Mirrors vmmdpb.AdoptMigratedInstanceResponse;
// Destination network identifiers and the actual boot-path acknowledgement
// are committed together with the instance's new ownership.
type LiveMigrationAdopt struct {
	HostIP   string
	Netns    string
	GuestUID int
	Method   vmmdpb.WakeMethod
	WakeID   string
}

// VMMRouter is the dial-once-per-target cache that satisfies
// RoutedVMM. The cache key is the nodeID string (every node has a
// stable UUID; the target_url it dials is the corresponding
// compute_nodes.target_url). The dial closure resolves the target
// URL on demand from the cached (nodeID, targetURL) map — the
// router never re-asks the Store mid-flight because the
// (nodeID, targetURL) tuple is fixed at startup via
// ActiveComputeNodes.
type VMMRouter struct {
	// notices retries a create on a node whose vmmd is restarting under a
	// planned notice instead of failing it (vmmd restart adoption ADR §3).
	notices *RestartNotices
	// secretGrants grants a peer the app's secrets before an instance of
	// it is placed there (ADR-20261110210000 §3). nil grants nothing.
	secretGrants     *SecretGrantor
	computeAuthority state.FinancialComputeStore
	mu               sync.Mutex
	cache            map[string]VMM    // nodeID -> dialed client (targetURL stored separately for the dial path)
	targets          map[string]string // nodeID -> target_url (filled at construction; lookup before dial)
	// names maps nodeID -> compute_nodes.name, the CN each dial requires of
	// the vmmd leaf it reaches (ADR-20261108124106).
	names map[string]string
	dial  DialFunc
	tls   *tls.Config
	// outboundRelay is the schedd-local path to outboundd. It is attached to
	// every per-node execution stream and never travels to vmmd or the guest.
	outboundRelay     ExecutionOutboundRelay
	wakeDispatch      func(context.Context, string, string, string, string, string) error
	wakePrepare       func(context.Context, string, string, string, string, string) (*state.ProjectEnvironmentCloneWakeDispatch, error)
	migrationResume   func(context.Context, string, string, string) error
	migrationAdoption func(context.Context, string, string, string, string, string, string, string) error
}

// NewVMMRouter builds a router pre-populated with the (nodeID →
// target_url) map from the active compute_nodes. The dial happens
// lazily on the first RPC for a given nodeID, so a slow / dead
// vmmd target never blocks startup.
//
// An empty activeNodes slice is allowed; the router is then a no-op
// (every method returns ErrCapacity). cmd/schedd's startup reads
// ActiveComputeNodes and passes the slice here; tests that don't
// care about the dial surface pass an empty slice and inject a
// fake via SetClient (used by vmmrouter_test.go).
func NewVMMRouter(activeNodes []ComputeNodeInfo, dial DialFunc, tlsCfg *tls.Config) *VMMRouter {
	r := &VMMRouter{
		cache:   map[string]VMM{},
		targets: map[string]string{},
		names:   map[string]string{},
		dial:    dial,
		tls:     tlsCfg,
	}
	for _, n := range activeNodes {
		r.targets[n.ID] = n.TargetURL
		r.names[n.ID] = n.Name
	}
	return r
}

// WithExecutionOutboundRelay wires the host-only Runs broker to outboundd.
// The relay may be nil in tests or deployments with the feature disabled;
// an execution that attempts an outbound call then fails closed.
func (r *VMMRouter) WithExecutionOutboundRelay(relay ExecutionOutboundRelay) *VMMRouter {
	if r != nil {
		r.outboundRelay = relay
	}
	return r
}

// WithCloneWakeDispatchRecorder installs the durable ordinary-wake admission gate.
// Production wires PgStore; configure it before serving scheduler requests.
func (r *VMMRouter) WithCloneWakeDispatchRecorder(record func(context.Context, string, string, string, string, string) error) *VMMRouter {
	r.wakeDispatch = record
	return r
}

// A separate private capability prevents older clients from silently dropping
// tagged ownership. Production clients remain unsupported until native binding.
type checkpointWakeOwnershipVMM interface {
	CheckCheckpointWakeOwnershipSupport(context.Context) error
}

func (r *VMMRouter) checkCheckpointWakeOwnershipSupport(ctx context.Context, cli VMM) error {
	if r.wakePrepare == nil {
		return nil
	}
	capable, ok := cli.(checkpointWakeOwnershipVMM)
	if !ok {
		return fmt.Errorf("checkpoint wake ownership: client is unsupported: %w", state.ErrConflict)
	}
	return capable.CheckCheckpointWakeOwnershipSupport(ctx)
}

// WithCloneWakeDispatchPreparer opts into original ownership transport. Do not
// enable production until vmmd durably binds and fences this incoming protocol.
// This replaces the recorder for admission; it must not record the same wake twice.
func (r *VMMRouter) WithCloneWakeDispatchPreparer(prepare func(context.Context, string, string, string, string, string) (*state.ProjectEnvironmentCloneWakeDispatch, error)) *VMMRouter {
	r.wakePrepare = prepare
	return r
}

func (r *VMMRouter) prepareCloneWakeDispatch(ctx context.Context, nodeID, instance string, app AppSpec, method string) (context.Context, error) {
	if r.wakePrepare != nil {
		frame, err := r.wakePrepare(ctx, instance, app.AppID, app.DeploymentID, nodeID, method)
		if err != nil {
			return nil, fmt.Errorf("prepare wake ownership: %w", err)
		}
		if frame == nil {
			return ctx, nil
		}
		if frame.InstanceID != instance || frame.AppID != app.AppID || frame.DeploymentID != app.DeploymentID || frame.NodeID != nodeID || frame.Method != method {
			return nil, fmt.Errorf("prepare wake ownership: original dispatch changed: %w", state.ErrConflict)
		}
		return wakeownershipwire.Outgoing(ctx, *frame)
	}
	if r.wakeDispatch != nil {
		if err := r.wakeDispatch(ctx, instance, app.AppID, app.DeploymentID, nodeID, method); err != nil {
			return nil, err
		}
	}
	return ctx, nil
}

// WithCloneMigrationAdoptionRecorder installs durable destination dispatch admission.
// Production wires PgStore before serving migration requests.
func (r *VMMRouter) WithCloneMigrationAdoptionRecorder(record func(context.Context, string, string, string, string, string, string, string) error) *VMMRouter {
	r.migrationAdoption = record
	return r
}

// WithCloneMigrationResumeRecorder installs source cancel/resume dispatch admission.
// Production wires PgStore before serving migration requests.
func (r *VMMRouter) WithCloneMigrationResumeRecorder(record func(context.Context, string, string, string) error) *VMMRouter {
	r.migrationResume = record
	return r
}

// ComputeNodeInfo is the slim subset of state.ComputeNode the
// router needs at startup. Decoupling from state.ComputeNode keeps
// the router testable without importing pkg/state (which pulls in
// pgx, etc., via the Store interface). cmd/schedd projects the
// ActiveComputeNodes slice into this shape; tests pass literals.
type ComputeNodeInfo struct {
	ID string
	// Name is compute_nodes.name: a TLS dial to this node accepts only a
	// vmmd leaf whose CN is Name (ADR-20261108124106).
	Name      string
	TargetURL string
}

// SetClient installs a pre-dialed VMM for a given nodeID. Test-only
// seam; production code goes through the dial closure set at
// NewVMMRouter time. Calling SetClient on a node the router has
// already dialed replaces the cached client (tests that want to
// reset state between subtests use this).
// WithRestartNotices retries creates through a planned vmmd restart.
func (r *VMMRouter) WithRestartNotices(n *RestartNotices) *VMMRouter {
	r.notices = n
	return r
}

// WithSecretGrantor makes every create on another node first grant that
// node the app's secrets (ADR-20261110210000 §3 slice 3c-2).
func (r *VMMRouter) WithSecretGrantor(g *SecretGrantor) *VMMRouter {
	r.secretGrants = g
	return r
}

// NodeName returns the compute_nodes.name the router dials nodeID's vmmd as.
func (r *VMMRouter) NodeName(nodeID string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	name, ok := r.names[nodeID]
	return name, ok && name != ""
}

func (r *VMMRouter) SetClient(nodeID string, c VMM) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache[nodeID] = c
}

// Client returns the cached VMM for nodeID. Returns nil if the
// router has not yet dialled it. Tests use this to assert cache
// state without exposing internals.
func (r *VMMRouter) Client(nodeID string) VMM {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cache[nodeID]
}

// routerCloseGrace is how long an evicted vmmd client stays open before
// Refresh closes it, so an RPC already in flight can finish.
//
// Sized above the longest per-call budget the engine hands out. The
// longest is the snapshot capture, SnapshotCaptureBudget at the largest
// plan RAM and app layer — a Scale park uploads both — plus headroom for
// the dial and response. Anything shorter reintroduces the bug for the
// calls most expensive to lose.
var routerCloseGrace = SnapshotCaptureBudget(maxPlanRAMMB(), int64(maxPlanAppLayerMB())<<20) + 30*time.Second

// maxPlanRAMMB is the largest per-instance RAM any plan allows. Derived
// from the limits table rather than hardcoded so a future plan with more
// memory widens the grace automatically instead of silently shortening
// it relative to the budget.
func maxPlanRAMMB() int {
	max := 0
	for _, plan := range api.Plans {
		if limits, ok := api.LimitsFor(plan); ok && limits.RAMMB > max {
			max = limits.RAMMB
		}
	}
	return max
}

// maxPlanAppLayerMB is the largest app layer any plan allows, for the same
// reason as maxPlanRAMMB: a capture publishes the layer's private clone.
func maxPlanAppLayerMB() int {
	max := 0
	for _, plan := range api.Plans {
		if limits, ok := api.LimitsFor(plan); ok && limits.AppLayerMaxMB > max {
			max = limits.AppLayerMaxMB
		}
	}
	return max
}

// Refresh (Tier A3) updates the in-memory target_url from the live
// compute_nodes row and, when the target or the node's name changed,
// drops the dialed client; the next resolveFor lazy-dials against the
// fresh URL. Called by the router_watcher on every compute_node_changed
// pg_notify payload.
//
// Most of those payloads change neither: a node under CPU pressure writes
// cpu_pressure_until every 15 s. Its client stays. Dropping it closed the
// connection routerCloseGrace later and cut every stream still open on it,
// so no agent run outlived about five minutes on a busy node. gRPC reconnects
// a broken connection by itself.
//
// targetURL is the canonical compute_nodes.target_url at notify
// time. Pass an empty string when the row is no longer in the
// table — Refresh writes targets[nodeID]="" so resolveFor returns
// its normal ErrCapacity (no stale dial against an old URL).
//
// Concurrent resolves in flight when Refresh lands keep the client
// they already hold (Close is a best-effort tear-down; the caller
// will see the new URL on the next RPC and re-dial anyway).
func (r *VMMRouter) Refresh(nodeID, targetURL string) {
	r.mu.Lock()
	name := r.names[nodeID]
	r.mu.Unlock()
	r.RefreshNode(nodeID, targetURL, name)
}

// RefreshNode is Refresh that also records the node's compute_nodes.name,
// which every later dial to nodeID requires of the vmmd leaf
// (ADR-20261108124106).
func (r *VMMRouter) RefreshNode(nodeID, targetURL, name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if target, known := r.targets[nodeID]; known && target == targetURL && r.names[nodeID] == name {
		return
	}
	r.names[nodeID] = name
	if cli, ok := r.cache[nodeID]; ok && cli != nil {
		delete(r.cache, nodeID)
		// Evict now, close LATER. Closing a grpc.ClientConn cancels
		// every RPC in flight on it with
		//   "rpc error: code = Canceled desc = grpc: the client
		//    connection is closing"
		// so an immediate Close here destroyed any long-running call
		// that happened to be mid-flight.
		//
		// The comment above used to claim in-flight resolves "keep the
		// client they already hold". They do hold the pointer — but the
		// connection under it is already gone, so the RPC dies anyway.
		//
		// That was not theoretical. PauseAndSnapshot runs for tens of
		// seconds (a Scale park uploads ~1 GB to ghcr.io), while
		// compute_node_changed fires on every heartbeat-driven
		// re-registration and on any operator UPDATE of the row. On
		// 2026-09-04 an undisturbed prime died at 36s of a 195s budget
		// with precisely that gRPC error, so no deployment could reach
		// `live`.
		//
		// Deferring the close lets in-flight RPCs drain while new ones
		// immediately get a freshly dialled client from the empty cache
		// slot. The delay is bounded and the connection is always
		// closed, so this does not leak.
		go func(c any) {
			timer := time.NewTimer(routerCloseGrace)
			defer timer.Stop()
			<-timer.C
			if closer, ok := c.(io.Closer); ok {
				_ = closer.Close()
			}
		}(cli)
	}
	// targets[nodeID] is written unconditionally — even when
	// targetURL == "" — so the unknown-node path (resolveFor's
	// `if !ok` branch) is reachable on the next dial for a
	// soft-deleted node, and a hard delete avoids a stale-dial
	// retry against an old URL.
	r.targets[nodeID] = targetURL
}

// resolveFor returns the dialed VMM for nodeID, dialing on first use. Dials
// race freely. A lost race (another goroutine dialed the same node meanwhile)
// closes our client and returns the cached one, so nothing leaks. A dial that
// the node's target or name outran is closed and made again: RefreshNode
// leaves the client of an unchanged node alone, so caching one for an old
// address would keep the node out of reach.
func (r *VMMRouter) resolveFor(ctx context.Context, nodeID string) (VMM, error) {
	for {
		r.mu.Lock()
		cached := r.cache[nodeID]
		target, name := r.targets[nodeID], r.names[nodeID]
		r.mu.Unlock()
		if cached != nil {
			return cached, nil
		}
		// An empty target_url is the same as "row gone" for the
		// resolveFor path: resolveFor's contract is to dial vmmd
		// against a real URL. A blank URL would silently re-dial
		// against today's default (`unix://` of the empty path) and
		// either succeed (a real socket at the OS-default path) or
		// fail with a confusing connection-refused error. Tier A3's
		// Refresh writes "" precisely so resolveFor returns ErrCapacity
		// here — the gateway's 503 mapping is consistent.
		if target == "" {
			return nil, api.ErrCapacity(fmt.Sprintf(
				"vmm router: no target_url for node_id %q (compute_nodes row missing or target_url empty)", nodeID))
		}
		if r.dial == nil {
			return nil, errors.New("vmm router: nil dial closure (constructor not called)")
		}
		// The dial accepts only the leaf of the node it means to reach; the
		// target_url alone is a row compute nodes can write (ADR-20261108124106).
		cli, err := r.dial(ctx, target, wire.ExpectPeerCN(r.tls, name))
		if err != nil {
			return nil, routerDialError{fmt.Errorf("vmm router: dial %s: %w", target, err)}
		}
		if kept := r.keepDialed(nodeID, target, name, cli); kept != nil {
			return kept, nil
		}
	}
}

// keepDialed caches cli, dialed for target and name, and returns the node's
// client: the one cached meanwhile, if any, or nil when the node has moved.
func (r *VMMRouter) keepDialed(nodeID, target, name string, cli VMM) VMM {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.cache[nodeID]
	if kept == nil && r.targets[nodeID] == target && r.names[nodeID] == name {
		r.cache[nodeID] = cli
		return cli
	}
	if closer, ok := cli.(io.Closer); ok {
		_ = closer.Close()
	}
	return kept
}

// CreateColdBoot implements RoutedVMM.
func (r *VMMRouter) CreateColdBoot(ctx context.Context, nodeID, instance string, app AppSpec) (*WakeOutcome, error) {
	if err := r.checkFinancialComputeOwner(ctx, nodeID, app); err != nil {
		return nil, err
	}
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	if err = r.checkCheckpointWakeOwnershipSupport(ctx, cli); err != nil {
		return nil, err
	}
	r.secretGrants.Ensure(ctx, nodeID, app.AppID)
	ctx, err = r.prepareCloneWakeDispatch(ctx, nodeID, instance, app, "cold_boot")
	if err != nil {
		return nil, err
	}
	return withRestartNoticeRetry(ctx, r.notices, nodeID, func() (*WakeOutcome, error) { return cli.CreateColdBoot(ctx, instance, app) })
}

type executionVMMClient interface {
	ExecuteExecution(context.Context, string, executionproto.Request) (executionproto.Result, error)
}

type executionOutputVMMClient interface {
	ExecuteExecutionWithOutput(context.Context, string, executionproto.Request, executionproto.OutputReceiver) (executionproto.Result, error)
}

type executionRestoreVMMClient interface {
	RestoreExecution(context.Context, ExecutionRestoreRequest) (*ExecutionRestoreOutcome, error)
}

type appTaskVMMClient interface {
	ExecuteAppTask(context.Context, string, apptaskproto.Request) (apptaskproto.Result, error)
}

type appTaskOutputVMMClient interface {
	ExecuteAppTaskWithOutput(context.Context, string, apptaskproto.Request, apptaskproto.OutputReceiver) (apptaskproto.Result, error)
}

type appTaskInteractiveVMMClient interface {
	ExecuteInteractiveAppTask(context.Context, string, apptaskproto.Request, AppTaskAttachSpec) (apptaskproto.Result, error)
}

type appTaskRestoreVMMClient interface {
	RestoreAppTask(context.Context, AppTaskRestoreSpec) (*AppTaskRestoreOutcome, error)
}

// ExecuteExecution routes the post-restore one-shot exchange to the node
// owning the disposable VM. The capability is optional so a mixed-version
// cluster can continue serving ordinary app wakes while execution support is
// rolled out node by node.
func (r *VMMRouter) ExecuteExecution(ctx context.Context, nodeID, instance string, req executionproto.Request) (executionproto.Result, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return executionproto.Result{}, err
	}
	executionClient, ok := cli.(executionVMMClient)
	if !ok {
		return executionproto.Result{}, api.NewProblem(501, api.CodeNotImplemented,
			"Execution unavailable", "vmmd client does not support disposable executions")
	}
	return executionClient.ExecuteExecution(ctx, instance, req)
}

// ExecuteExecutionWithOutput routes the live-output exchange to the node
// owning the disposable VM. Older nodes may not implement the additive stream
// and return an Unimplemented problem for the caller to fall back to unary.
func (r *VMMRouter) ExecuteExecutionWithOutput(ctx context.Context, nodeID, instance string, req executionproto.Request, receive executionproto.OutputReceiver) (executionproto.Result, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return executionproto.Result{}, err
	}
	executionClient, ok := cli.(executionOutputVMMClient)
	if !ok {
		return executionproto.Result{}, api.NewProblem(501, api.CodeNotImplemented,
			"Execution streaming unavailable", "vmmd client does not support live disposable execution output")
	}
	return executionClient.ExecuteExecutionWithOutput(ctx, instance, req, receive)
}

// ExecuteExecutionWithBroker routes the full-duplex execution stream to the
// node that owns the VM while keeping the outbound relay in schedd.
func (r *VMMRouter) ExecuteExecutionWithBroker(ctx context.Context, nodeID, instance string, req executionproto.Request, receive executionproto.OutputReceiver) (executionproto.Result, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return executionproto.Result{}, err
	}
	executionClient, ok := cli.(interface {
		ExecuteExecutionWithBroker(context.Context, string, executionproto.Request, executionproto.OutputReceiver, ExecutionOutboundRelay) (executionproto.Result, error)
	})
	if !ok {
		return executionproto.Result{}, api.NewProblem(501, api.CodeNotImplemented,
			"Execution broker unavailable", "vmmd client does not support the Runs outbound broker")
	}
	return executionClient.ExecuteExecutionWithBroker(ctx, instance, req, receive, r.outboundRelay)
}

// RestoreExecution routes the payload-free disposable-VM constructor. The
// node is selected before any source/input is available, and the optional
// capability keeps mixed-version clusters fail-closed.
func (r *VMMRouter) RestoreExecution(ctx context.Context, nodeID string, req ExecutionRestoreRequest) (*ExecutionRestoreOutcome, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	restoreClient, ok := cli.(executionRestoreVMMClient)
	if !ok {
		return nil, api.NewProblem(501, api.CodeNotImplemented,
			"Execution unavailable", "vmmd client does not support disposable VM restore")
	}
	// A claim can beat the notice by a moment. No customer code has reached the
	// VM yet, so the restore may be repeated.
	return withRestartNoticeRetry(ctx, r.notices, nodeID, func() (*ExecutionRestoreOutcome, error) {
		return restoreClient.RestoreExecution(ctx, req)
	})
}

// RestoreAppTask routes the command-free app runtime envelope to one node.
func (r *VMMRouter) RestoreAppTask(ctx context.Context, nodeID string, spec AppTaskRestoreSpec) (*AppTaskRestoreOutcome, error) {
	if err := r.checkFinancialComputeOwner(ctx, nodeID, spec.App); err != nil {
		return nil, err
	}
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	restoreClient, ok := cli.(appTaskRestoreVMMClient)
	if !ok {
		return nil, api.NewProblem(501, api.CodeNotImplemented,
			"App tasks unavailable", "vmmd client does not support app task restore")
	}
	r.secretGrants.Ensure(ctx, nodeID, spec.App.AppID)
	return restoreClient.RestoreAppTask(ctx, spec)
}

// ExecuteAppTask routes one post-fence command to its restored VM.
func (r *VMMRouter) ExecuteAppTask(ctx context.Context, nodeID, instance string, req apptaskproto.Request) (apptaskproto.Result, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return apptaskproto.Result{}, err
	}
	taskClient, ok := cli.(appTaskVMMClient)
	if !ok {
		return apptaskproto.Result{}, api.NewProblem(501, api.CodeNotImplemented,
			"App tasks unavailable", "vmmd client does not support app task execution")
	}
	return taskClient.ExecuteAppTask(ctx, instance, req)
}

// ExecuteAppTaskWithOutput uses the additive streaming transport when the
// selected node supports it.
func (r *VMMRouter) ExecuteAppTaskWithOutput(ctx context.Context, nodeID, instance string, req apptaskproto.Request, receive apptaskproto.OutputReceiver) (apptaskproto.Result, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return apptaskproto.Result{}, err
	}
	taskClient, ok := cli.(appTaskOutputVMMClient)
	if !ok {
		return apptaskproto.Result{}, api.NewProblem(501, api.CodeNotImplemented,
			"App task streaming unavailable", "vmmd client does not support app task output streaming")
	}
	return taskClient.ExecuteAppTaskWithOutput(ctx, instance, req, receive)
}

// ExecuteInteractiveAppTask routes an interactive app task (ADR-1037) to the
// node owning its VM; vmmd waits there for the attached client.
func (r *VMMRouter) ExecuteInteractiveAppTask(ctx context.Context, nodeID, instance string, req apptaskproto.Request, attach AppTaskAttachSpec) (apptaskproto.Result, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return apptaskproto.Result{}, err
	}
	taskClient, ok := cli.(appTaskInteractiveVMMClient)
	if !ok {
		return apptaskproto.Result{}, api.NewProblem(501, api.CodeNotImplemented,
			"Interactive app tasks unavailable", "vmmd client does not support interactive app tasks")
	}
	return taskClient.ExecuteInteractiveAppTask(ctx, instance, req, attach)
}

type jobVMMClient interface {
	JobColdBoot(context.Context, JobVmmSpec) (JobVmmResult, error)
	WaitJobExit(context.Context, JobExitSpec) (JobExitResult, error)
}

type heldJobVMMClient interface {
	ReleaseJobStart(context.Context, JobStartSpec) error
}

// JobColdBoot routes a claimed job task to its owning vmmd. Job RPCs are
// optional on the per-node client interface so older test doubles and nodes
// can continue serving the ordinary VM lifecycle surface.
func (r *VMMRouter) JobColdBoot(ctx context.Context, spec JobVmmSpec) (JobVmmResult, error) {
	if err := r.checkFinancialComputeOwnerForScope(ctx, spec.NodeID, spec.AccountID, "job:"+spec.JobID); err != nil {
		return JobVmmResult{}, err
	}
	cli, err := r.resolveFor(ctx, spec.NodeID)
	if err != nil {
		return JobVmmResult{}, err
	}
	jobClient, ok := cli.(jobVMMClient)
	if !ok {
		return JobVmmResult{}, api.NewProblem(501, api.CodeNotImplemented,
			"Job execution unavailable", "vmmd client does not support jobs")
	}
	if spec.StartHeld {
		if _, ok := cli.(heldJobVMMClient); !ok {
			return JobVmmResult{}, api.NewProblem(501, api.CodeNotImplemented,
				"Held job start unavailable", "vmmd client does not support held job start release")
		}
	}
	if len(spec.SealedEnvEntries) > 0 {
		r.secretGrants.Ensure(ctx, spec.NodeID, spec.SecretsAppID)
	}
	return jobClient.JobColdBoot(ctx, spec)
}

// WaitJobExit routes the exit wait to the same vmmd that owns the task VM.
// A wait the node's planned vmmd restart cut short is made again against the
// successor, which adopted the job and kept its exit (vmmd restart adoption
// ADR, workload kinds).
func (r *VMMRouter) WaitJobExit(ctx context.Context, spec JobExitSpec) (JobExitResult, error) {
	cli, err := r.resolveFor(ctx, spec.NodeID)
	if err != nil {
		return JobExitResult{}, err
	}
	jobClient, ok := cli.(jobVMMClient)
	if !ok {
		return JobExitResult{}, api.NewProblem(501, api.CodeNotImplemented,
			"Job execution unavailable", "vmmd client does not support jobs")
	}
	return withRestartNoticeRetry(ctx, r.notices, spec.NodeID, func() (JobExitResult, error) { return jobClient.WaitJobExit(ctx, spec) })
}

func (r *VMMRouter) ReleaseJobStart(ctx context.Context, spec JobStartSpec) error {
	cli, err := r.resolveFor(ctx, spec.NodeID)
	if err != nil {
		return err
	}
	releaser, ok := cli.(heldJobVMMClient)
	if !ok {
		return api.NewProblem(501, api.CodeNotImplemented,
			"Held job start unavailable", "vmmd client does not support held job start")
	}
	// The guest treats a repeated release as success, so a release the
	// node's planned restart cut short is safe to make again.
	_, err = withRestartNoticeRetry(ctx, r.notices, spec.NodeID, func() (struct{}, error) { return struct{}{}, releaser.ReleaseJobStart(ctx, spec) })
	return err
}

// CreateFromSnapshot implements RoutedVMM.
func (r *VMMRouter) CreateFromSnapshot(ctx context.Context, nodeID, instance string, app AppSpec, snap SnapshotRef) (*WakeOutcome, error) {
	if err := r.checkFinancialComputeOwner(ctx, nodeID, app); err != nil {
		return nil, err
	}
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	if snap.DeploymentID != app.DeploymentID && (r.wakeDispatch != nil || r.wakePrepare != nil) {
		return nil, fmt.Errorf("wake snapshot deployment ownership changed")
	}
	if err = r.checkCheckpointWakeOwnershipSupport(ctx, cli); err != nil {
		return nil, err
	}
	r.secretGrants.Ensure(ctx, nodeID, app.AppID)
	ctx, err = r.prepareCloneWakeDispatch(ctx, nodeID, instance, app, "restore")
	if err != nil {
		return nil, err
	}
	return withRestartNoticeRetry(ctx, r.notices, nodeID, func() (*WakeOutcome, error) { return cli.CreateFromSnapshot(ctx, instance, app, snap) })
}

// CreatePausedFromSnapshot implements the additive warm-pool capability.
func (r *VMMRouter) CreatePausedFromSnapshot(ctx context.Context, nodeID, instance string, app AppSpec, snap SnapshotRef) (*WakeOutcome, error) {
	if err := r.checkFinancialComputeOwner(ctx, nodeID, app); err != nil {
		return nil, err
	}
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	paused, ok := cli.(interface {
		CreatePausedFromSnapshot(context.Context, string, AppSpec, SnapshotRef) (*WakeOutcome, error)
	})
	if !ok {
		return nil, api.NewProblem(501, api.CodeNotImplemented,
			"Warm-pool restore unavailable", "vmmd client does not support paused snapshot restore")
	}
	if snap.DeploymentID != app.DeploymentID && (r.wakeDispatch != nil || r.wakePrepare != nil) {
		return nil, fmt.Errorf("wake snapshot deployment ownership changed")
	}
	if err = r.checkCheckpointWakeOwnershipSupport(ctx, cli); err != nil {
		return nil, err
	}
	r.secretGrants.Ensure(ctx, nodeID, app.AppID)
	ctx, err = r.prepareCloneWakeDispatch(ctx, nodeID, instance, app, "restore")
	if err != nil {
		return nil, err
	}
	return withRestartNoticeRetry(ctx, r.notices, nodeID, func() (*WakeOutcome, error) {
		return paused.CreatePausedFromSnapshot(ctx, instance, app, snap)
	})
}

// PauseAndSnapshot implements RoutedVMM.
func (r *VMMRouter) PauseAndSnapshot(ctx context.Context, nodeID, instance, vmstatePath, storageKey, vmstateStorageKey string, beforeCheckpoint bool) (SnapshotBytes, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return SnapshotBytes{}, err
	}
	return cli.PauseAndSnapshot(ctx, instance, vmstatePath, storageKey, vmstateStorageKey, beforeCheckpoint)
}

// WarmSnapshot implements RoutedVMM (issue #470 / PR #470-FU-A).
// Resolves the per-node client by nodeID and forwards to
// VMMClient.WarmSnapshot. Returns Capacity on an unknown nodeID
// (same as PauseAndSnapshot).
func (r *VMMRouter) WarmSnapshot(ctx context.Context, nodeID, instance, storageKey, vmstateStorageKey string) (SnapshotBytes, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return SnapshotBytes{}, err
	}
	return cli.WarmSnapshot(ctx, instance, storageKey, vmstateStorageKey)
}

// WarmSnapshotSealed forwards an ADR-733 sealed crash capture to the node's
// vmmd client.
func (r *VMMRouter) WarmSnapshotSealed(ctx context.Context, nodeID, instance, storageKey, vmstateStorageKey, captureID string) (SnapshotBytes, []byte, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return SnapshotBytes{}, nil, err
	}
	sealer, ok := cli.(interface {
		WarmSnapshotSealed(context.Context, string, string, string, string) (SnapshotBytes, []byte, error)
	})
	if !ok {
		return SnapshotBytes{}, nil, api.NewProblem(501, api.CodeNotImplemented,
			"Sealed capture unavailable", "vmmd client does not support sealed crash captures")
	}
	return sealer.WarmSnapshotSealed(ctx, instance, storageKey, vmstateStorageKey, captureID)
}

// PauseAndSnapshotSealed forwards a park capture sealed at the source
// (ADR-20261110210000 slice 3d-3) to the node's vmmd client.
func (r *VMMRouter) PauseAndSnapshotSealed(ctx context.Context, nodeID, instance, storageKey, vmstateStorageKey string, beforeCheckpoint bool, captureID string) (SnapshotBytes, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return SnapshotBytes{}, err
	}
	sealer, ok := cli.(interface {
		PauseAndSnapshotSealed(context.Context, string, string, string, bool, string) (SnapshotBytes, error)
	})
	if !ok {
		return SnapshotBytes{}, api.NewProblem(501, api.CodeNotImplemented,
			"Sealed snapshot unavailable", "vmmd client does not support sealed snapshots")
	}
	return sealer.PauseAndSnapshotSealed(ctx, instance, storageKey, vmstateStorageKey, beforeCheckpoint, captureID)
}

// ResumeWarmInstance resumes a paused warm-pool VM in place. The scheduler
// commits the durable WARM -> RUNNING transition separately; this RPC only
// forwards the vmmd-side Firecracker resume operation.
func (r *VMMRouter) ResumeWarmInstance(ctx context.Context, nodeID, instance string) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	resumer, ok := cli.(interface {
		ResumeWarmInstance(context.Context, string) error
	})
	if !ok {
		return api.NewProblem(501, api.CodeNotImplemented,
			"Warm-pool resume unavailable", "vmmd client does not support warm-pool resume")
	}
	return resumer.ResumeWarmInstance(ctx, instance)
}

func (r *VMMRouter) ResumeWarmInstanceWithImageHealthcheck(ctx context.Context, nodeID, instance string) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	resumer, ok := cli.(interface {
		ResumeWarmInstanceWithImageHealthcheck(context.Context, string) error
	})
	if !ok {
		return errors.New("sched: warm resume cannot enforce image healthcheck")
	}
	return resumer.ResumeWarmInstanceWithImageHealthcheck(ctx, instance)
}

// FreezeInstance implements FrozenVMM (ADR-1151). The scheduler commits the
// durable RUNNING -> FROZEN transition separately; this only forwards the
// vmmd-side pause.
func (r *VMMRouter) FreezeInstance(ctx context.Context, nodeID, instance string, reclaim bool) (FreezeReport, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return FreezeReport{}, err
	}
	f, ok := cli.(interface {
		FreezeInstance(context.Context, string, bool) (FreezeReport, error)
	})
	if !ok {
		return FreezeReport{}, api.NewProblem(501, api.CodeNotImplemented,
			"Freeze unavailable", "vmmd client does not support in-place freeze")
	}
	return f.FreezeInstance(ctx, instance, reclaim)
}

// ThawInstance implements FrozenVMM (ADR-1151). The scheduler admits the thaw
// and commits FROZEN -> RUNNING separately; this only forwards the vmmd-side
// resume.
func (r *VMMRouter) ThawInstance(ctx context.Context, nodeID, instance string, req ThawRequest) (ThawResult, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return ThawResult{}, err
	}
	t, ok := cli.(interface {
		ThawInstance(context.Context, string, ThawRequest) (ThawResult, error)
	})
	if !ok {
		return ThawResult{}, api.NewProblem(501, api.CodeNotImplemented,
			"Thaw unavailable", "vmmd client does not support in-place thaw")
	}
	return t.ThawInstance(ctx, instance, req)
}

// Destroy implements RoutedVMM.
func (r *VMMRouter) Destroy(ctx context.Context, nodeID, instance string) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	// Destroy is idempotent, so one the node's planned vmmd restart cut short
	// is made again against the successor: an app task or execution whose
	// teardown would otherwise withhold its terminal acknowledgement, or a
	// guest the successor already killed or never adopted.
	_, err = withRestartNoticeRetry(ctx, r.notices, nodeID, func() (struct{}, error) { return struct{}{}, cli.Destroy(ctx, instance) })
	return err
}

// StopInstanceOnNode (M-2 / ADR-138 §Decision 1) implements
// RoutedVMM. Same resolveFor path as Destroy — dial-once-per-target,
// the per-node VMMClient owns the gRPC socket and the vmmdpb proto
// envelope. The returned outcome carries (ExitCode, KillSignalSent)
// for the engine's audit-row stamping.
func (r *VMMRouter) StopInstanceOnNode(ctx context.Context, nodeID, instance string, signal int32, graceSeconds int32) (*StopInstanceOutcome, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	return cli.StopInstance(ctx, instance, signal, graceSeconds)
}

// FrameworkReady implements RoutedVMM. Pure pass-through to the
// per-node client's FrameworkReady RPC; the router does not cache
// (the cmd/vmmd DGRAM host recv loop calls this on every signal, so
// the per-receipt dial overhead is amortized by the per-node
// connection pool in resolveFor).
func (r *VMMRouter) FrameworkReady(ctx context.Context, nodeID, instance string, warmupMs int64) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	return cli.FrameworkReady(ctx, instance, warmupMs)
}

// Ping implements RoutedVMM (issue #97 / ADR-025 axis 3, PR #114).
// Forwards to the per-node VMM client via the same resolveFor path
// the lifecycle RPCs use; dial-once-per-target semantics carry over
// (a successful CreateColdBoot earlier means Ping reuses the same
// connection, no extra dial). On unknown nodeID, returns the
// router's *api.Problem Capacity — the heartbeat loop treats that
// as "no client" and marks the row inactive.
func (r *VMMRouter) Ping(ctx context.Context, nodeID string) (*PingOutcome, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	return cli.Ping(ctx)
}

// Stats implements RoutedVMM (issue #170 / PR-A, observability
// slice). Same resolveFor path as Ping / Destroy. Per-node dial
// failures surface here as *api.Problem Capacity, which the
// instancestats poller logs and skips over (partial snapshots
// preferred to aborting the whole sweep).
func (r *VMMRouter) Stats(ctx context.Context, nodeID string) (*StatsSnapshot, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	return cli.Stats(ctx)
}

// PrepareLiveMigration (Tier A5 / ADR-066) routes Phase 1 to
// the DYING vmmd (the dyingNodeID argument). Same resolveFor
// path as the lifecycle RPCs — dial-once-per-target semantics
// carry over. On unknown nodeID, returns the router's
// *api.Problem Capacity — the migration_handoff orchestrator
// treats that as a transient peer failure and retries on the
// next compute_node_changed re-fire (the lease is bounded by
// MigrateLiveLeaseSeconds from pkg/api/limits.go).
func (r *VMMRouter) PrepareLiveMigration(ctx context.Context, dyingNodeID, instanceID, snapshotStorageKey string) (LiveMigrationPrepare, error) {
	cli, err := r.resolveFor(ctx, dyingNodeID)
	if err != nil {
		return LiveMigrationPrepare{}, err
	}
	return cli.PrepareLiveMigration(ctx, dyingNodeID, instanceID, snapshotStorageKey)
}

// AdoptMigratedInstance (Tier A5 / ADR-066) routes Phase 2 to
// the NEW owner vmmd. Same resolveFor pattern. A dial failure
// on the new owner surfaces as *api.Problem Capacity — the
// orchestrator cancels the handoff at Phase 4 in that case
// (the dying vmmd is told to resume the paused VM).
func (r *VMMRouter) AdoptMigratedInstance(ctx context.Context, newOwnerNodeID, instanceID string, app AppSpec, memKey, vmstateKey, leaseToken string) (LiveMigrationAdopt, error) {
	cli, err := r.resolveFor(ctx, newOwnerNodeID)
	if err != nil {
		return LiveMigrationAdopt{}, err
	}
	if r.migrationAdoption != nil {
		if err := r.migrationAdoption(ctx, instanceID, app.AppID, app.DeploymentID, newOwnerNodeID, memKey, vmstateKey, leaseToken); err != nil {
			return LiveMigrationAdopt{}, err
		}
	}
	r.secretGrants.Ensure(ctx, newOwnerNodeID, app.AppID)
	return cli.AdoptMigratedInstance(ctx, newOwnerNodeID, instanceID, app, memKey, vmstateKey, leaseToken)
}

// AcknowledgeMigration (Tier A5 / ADR-066) routes Phase 3.5
// to the DYING vmmd. Best-effort — a non-OK status here is
// logged but does not block the migration (Phase 3 has already
// committed). The dying vmmd will eventually destroy the
// paused VM on its own lease-expiry timeout; the ack is just
// a "you can free the netns now" hint.
func (r *VMMRouter) AcknowledgeMigration(ctx context.Context, dyingNodeID, instanceID, leaseToken string) error {
	cli, err := r.resolveFor(ctx, dyingNodeID)
	if err != nil {
		return err
	}
	return cli.AcknowledgeMigration(ctx, dyingNodeID, instanceID, leaseToken)
}

// CancelLiveMigration (Tier A5 / ADR-066) routes Phase 4 to
// the DYING vmmd. Idempotent on an already-resumed VM. A
// non-OK status here is logged but does not block the rollback
// (the row is already in 'parked' via Store.CancelInstanceMigration
// at Phase 4).
func (r *VMMRouter) CancelLiveMigration(ctx context.Context, dyingNodeID, instanceID, leaseToken string) error {
	cli, err := r.resolveFor(ctx, dyingNodeID)
	if err != nil {
		return err
	}
	if r.migrationResume != nil {
		if err := r.migrationResume(ctx, instanceID, dyingNodeID, leaseToken); err != nil {
			return err
		}
	}
	return cli.CancelLiveMigration(ctx, dyingNodeID, instanceID, leaseToken)
}

func (r *VMMRouter) CancelFunctionMigrationSource(ctx context.Context, node, id, token string) (bool, error) {
	client, err := r.resolveFor(ctx, node)
	if err != nil {
		return false, err
	}
	qualified, ok := client.(functionMigrationCanceller)
	if !ok {
		return false, state.ErrMigrationCommitUnresolved
	}
	if r.migrationResume != nil {
		if err := r.migrationResume(ctx, id, node, token); err != nil {
			return false, err
		}
	}
	return qualified.CancelFunctionMigrationSource(ctx, node, id, token)
}

// UpdateEgressAllowlist (ADR-031 + ADR-033, tier-2 PR-B) routes the
// patch to the vmmd that owns the live instance. The egress_drift
// subscriber hands us a single (appID, allowlist) pair; we resolve
// the per-node client by nodeID and forward. Per-node vmmd fans
// out to its own live-instance map. Errors from vmmd bubble up
// (gRPC status / typed problem); the subscriber logs + drops so a
// bad patch never blocks the loop — the next reconcile on the
// next event (or a watchdog-driven Park + ColdBoot) re-syncs.
func (r *VMMRouter) UpdateEgressAllowlist(ctx context.Context, nodeID, appID string, allowlist []netip.Prefix, egressPorts []int) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	return cli.UpdateEgressAllowlist(ctx, appID, allowlist, egressPorts)
}

// UpdateAppEgressPolicy routes a complete policy without falling back to an
// unrevisioned update on nodes that cannot fence physical writes.
func (r *VMMRouter) UpdateAppEgressPolicy(ctx context.Context, nodeID, appID string, revision int64, allowlist []netip.Prefix, ports []int) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	updater, ok := cli.(interface {
		UpdateAppEgressPolicy(context.Context, string, int64, []netip.Prefix, []int) error
	})
	if !ok {
		return fmt.Errorf("vmm router: revisioned egress unsupported by node %q", nodeID)
	}
	return updater.UpdateAppEgressPolicy(ctx, appID, revision, allowlist, ports)
}

// UpdateAppCPULimit routes a live app CPU policy to the owning vmmd. Kept
// outside RoutedVMM so existing scheduler lifecycle fakes remain source
// compatible; the durable CPU-policy subscriber opts into this capability.
func (r *VMMRouter) UpdateAppCPULimit(ctx context.Context, nodeID, appID string, revision int64, cpuMillicores int) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	updater, ok := cli.(interface {
		UpdateAppCPULimit(context.Context, string, int64, int) error
	})
	if !ok {
		return fmt.Errorf("vmm router: app CPU policy update unsupported by node %q", nodeID)
	}
	return updater.UpdateAppCPULimit(ctx, appID, revision, cpuMillicores)
}

// UpdatePrivateNetwork routes a provider-verified private-network update to
// the vmmd owning the live instance. Kept outside RoutedVMM for compatibility
// with existing scheduler fakes; callers opt into this additive capability via
// the narrow PrivateNetworkRouter interface.
func (r *VMMRouter) UpdatePrivateNetwork(ctx context.Context, nodeID, appID string, cidrs []netip.Prefix) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	updater, ok := cli.(interface {
		UpdatePrivateNetwork(context.Context, string, []netip.Prefix) error
	})
	if !ok {
		return fmt.Errorf("vmm router: private network update unsupported by node %q", nodeID)
	}
	return updater.UpdatePrivateNetwork(ctx, appID, cidrs)
}

func (r *VMMRouter) UpdatePrivateNetworkWithPolicy(ctx context.Context, nodeID, appID string, cidrs, allowedCIDRs []netip.Prefix) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	updater, ok := cli.(interface {
		UpdatePrivateNetworkWithPolicy(context.Context, string, []netip.Prefix, []netip.Prefix) error
	})
	if !ok {
		return fmt.Errorf("vmm router: private network policy update unsupported by node %q", nodeID)
	}
	return updater.UpdatePrivateNetworkWithPolicy(ctx, appID, cidrs, allowedCIDRs)
}

// UpdatePrivateNetworkAttachment is the Gregale-owned live dataplane update.
// It carries the network/member identity needed to add or remove the private
// side-link without recycling the guest.
func (r *VMMRouter) UpdatePrivateNetworkAttachment(ctx context.Context, nodeID, appID, networkID string, address netip.Addr, cidrs []netip.Prefix) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	updater, ok := cli.(interface {
		UpdatePrivateNetworkAttachment(context.Context, string, string, netip.Addr, []netip.Prefix) error
	})
	if !ok {
		return fmt.Errorf("vmm router: private network attachment update unsupported by node %q", nodeID)
	}
	return updater.UpdatePrivateNetworkAttachment(ctx, appID, networkID, address, cidrs)
}

// UpdatePrivateNetworkAttachmentWithPolicy is the additive policy-aware
// sibling. Nodes that have not rolled out the extension are rejected by the
// caller rather than silently widening a requested policy.
func (r *VMMRouter) UpdatePrivateNetworkAttachmentWithPolicy(ctx context.Context, nodeID, appID, networkID string, address netip.Addr, cidrs, allowedCIDRs []netip.Prefix) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	updater, ok := cli.(interface {
		UpdatePrivateNetworkAttachmentWithPolicy(context.Context, string, string, netip.Addr, []netip.Prefix, []netip.Prefix) error
	})
	if !ok {
		return fmt.Errorf("vmm router: private network policy update unsupported by node %q", nodeID)
	}
	return updater.UpdatePrivateNetworkAttachmentWithPolicy(ctx, appID, networkID, address, cidrs, allowedCIDRs)
}

// ReconcilePrivateNetworkFabric routes the node-local Gregale bridge
// preparation to one compute node. It remains an additive capability so
// existing RoutedVMM test doubles do not need a new method.
func (r *VMMRouter) ReconcilePrivateNetworkFabric(ctx context.Context, nodeID, accountID, networkID, region string, cidr netip.Prefix) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	fabricator, ok := cli.(interface {
		ReconcilePrivateNetworkFabric(context.Context, string, string, string, netip.Prefix) error
	})
	if !ok {
		return fmt.Errorf("vmm router: private network fabric unsupported by node %q", nodeID)
	}
	return fabricator.ReconcilePrivateNetworkFabric(ctx, accountID, networkID, region, cidr)
}

// ReconcilePrivateNetworkFabricWithPeers routes the authoritative regional
// transport roster to one vmmd. It is optional so older node clients and test
// doubles can continue serving the node-local bridge path.
func (r *VMMRouter) ReconcilePrivateNetworkFabricWithPeers(ctx context.Context, nodeID, accountID, networkID, region string, cidr netip.Prefix, peers []netip.Addr) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	fabricator, ok := cli.(interface {
		ReconcilePrivateNetworkFabricWithPeers(context.Context, string, string, string, netip.Prefix, []netip.Addr) error
	})
	if !ok {
		return fmt.Errorf("vmm router: private network transport convergence unsupported by node %q", nodeID)
	}
	return fabricator.ReconcilePrivateNetworkFabricWithPeers(ctx, accountID, networkID, region, cidr, peers)
}

// RemovePrivateNetworkFabric routes the idempotent node-local fabric teardown
// to one compute node after the durable network row has been deleted.
func (r *VMMRouter) RemovePrivateNetworkFabric(ctx context.Context, nodeID, accountID, networkID, region string, cidr netip.Prefix) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	remover, ok := cli.(interface {
		RemovePrivateNetworkFabric(context.Context, string, string, string, netip.Prefix) error
	})
	if !ok {
		return fmt.Errorf("vmm router: private network fabric teardown unsupported by node %q", nodeID)
	}
	return remover.RemovePrivateNetworkFabric(ctx, accountID, networkID, region, cidr)
}

// UpdateStaticEgressIP (ADR-119) routes the patch to the
// vmmd that owns the live instance. The egress_drift
// subscriber hands us a single (appID, ip) pair; we
// resolve the per-node client by nodeID and forward.
// ip="" clears the per-app pin. Errors from vmmd bubble
// up; the subscriber logs + drops so a bad patch never
// blocks the loop. Mirrors UpdateEgressAllowlist's
// contract above.
func (r *VMMRouter) UpdateStaticEgressIP(ctx context.Context, nodeID, accountID, appID string, ip string) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	return cli.UpdateStaticEgressIP(ctx, accountID, appID, ip)
}

// Logs (issue #254 / Move 4, issue #517 / PR-B acceptance #3 +
// #4) routes the per-instance log stream to the vmmd that owns
// the instance. Returns *api.Problem Capacity on an unknown
// nodeID; gRPC-side failures (vmmd dial issue, codes.NotFound
// when the instance is parked) bubble up as typed errors the
// schedd-side handler decides to lift or map.
//
// sinceWrittenAt (issue #517 / PR-B) is the host-side WrittenAt
// lower bound on the replay page; the zero value means no
// bound. Forwarded verbatim — the wire is additive per ADR-016.
func (r *VMMRouter) Logs(ctx context.Context, nodeID, instance string, sinceSeq int64, sinceWrittenAt time.Time, follow bool) (LogStream, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	return cli.Logs(ctx, instance, sinceSeq, sinceWrittenAt, follow)
}

// Compile-time assertion: VMMRouter satisfies the engine-facing
// RoutedVMM interface. A regression that drops a method signature
// fails the build here, before it surfaces as a runtime nil-method
// panic in the wake loop.
var _ RoutedVMM = (*VMMRouter)(nil)

// VMMRouter carries the frozen-tier capability (ADR-1151), and so does the
// per-node client it forwards to.
var (
	_ FrozenVMM = (*VMMRouter)(nil)
	_           = interface {
		FreezeInstance(context.Context, string, bool) (FreezeReport, error)
		ThawInstance(context.Context, string, ThawRequest) (ThawResult, error)
	}((*VMMClient)(nil))
)
